// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/webui"
)

func TestResumeCLIFlagParsingAndHelpGroup(t *testing.T) {
	fs := flag.NewFlagSet("goa-test", flag.ContinueOnError)
	defs := defineRuntimeFlags(fs)
	if err := fs.Parse([]string{"--resume"}); err != nil {
		t.Fatalf("Parse(--resume): %v", err)
	}
	if got := defs.collectInto(fs).Resume; !got {
		t.Error("RuntimeOptions.Resume = false after --resume, want true")
	}

	fs2 := flag.NewFlagSet("goa-test-default", flag.ContinueOnError)
	defs2 := defineRuntimeFlags(fs2)
	if err := fs2.Parse(nil); err != nil {
		t.Fatalf("Parse(empty): %v", err)
	}
	if got := defs2.collectInto(fs2).Resume; got {
		t.Error("RuntimeOptions.Resume = true by default, want false")
	}

	if cliFlags().fs.Lookup("resume") == nil {
		t.Fatal("--resume is not registered in live CLI flag set")
	}
	count := 0
	for _, g := range flagGroups {
		for _, name := range g.Flags {
			if name == "resume" {
				count++
			}
		}
	}
	if count != 1 {
		t.Errorf("--resume appears %d times in flagGroups, want exactly 1", count)
	}
	if !strings.Contains(cliShortUsage, "--resume") {
		t.Error("cliShortUsage does not mention --resume")
	}
	if !strings.Contains(cliOptionsSection(), "--resume") {
		t.Error("generated CLI options section does not mention --resume")
	}
}

func TestRuntimeOptionsValidate_ResumeModes(t *testing.T) {
	cases := []struct {
		name    string
		opts    RuntimeOptions
		wantErr bool
	}{
		{"interactive TUI resume", RuntimeOptions{Resume: true}, false},
		{"headless prompt resume", RuntimeOptions{Resume: true, PromptArg: "hi"}, false},
		{"headless prompt-file resume", RuntimeOptions{Resume: true, PromptFile: "prompt.md"}, false},
		{"headless goal prompt resume", RuntimeOptions{Resume: true, PromptArg: "goal", Goal: true}, false},
		{"web server resume", RuntimeOptions{Resume: true, Server: true}, false},
		{"supervisor resume", RuntimeOptions{Resume: true, Server: true, ServerProjectsRoot: "/tmp"}, false},
		{"reject orchestrate", RuntimeOptions{Resume: true, Orchestrate: "run-1"}, true},
		{"reject acp", RuntimeOptions{Resume: true, ACP: true}, true},
		{"reject dream", RuntimeOptions{Resume: true, Dream: true}, true},
		{"reject dream-apply", RuntimeOptions{Resume: true, DreamApply: true}, true},
		{"reject check-update", RuntimeOptions{Resume: true, CheckUpdate: true}, true},
		{"reject perf-load", RuntimeOptions{Resume: true, PerfLoad: true}, true},
		{"reject export-output", RuntimeOptions{Resume: true, ExportOutput: "out.zip"}, true},
		{"reject export-session", RuntimeOptions{Resume: true, ExportSession: "sess-1"}, true},
		{"reject include-global-log", RuntimeOptions{Resume: true, IncludeGlobalLog: true}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.opts.Validate()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Validate(%+v) = nil, want incompatibility error", tc.opts)
				}
				if !strings.Contains(err.Error(), "--resume") {
					t.Errorf("error %q should name --resume", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate(%+v) = %v, want nil", tc.opts, err)
			}
		})
	}
}

func TestSupervisorServerArgsForwardsResume(t *testing.T) {
	got := supervisorServerArgs(RuntimeOptions{Resume: true, ServerReadOnly: true})
	want := []string{"--server-read-only", "--resume"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("supervisorServerArgs with Resume = %v, want %v", got, want)
	}
}

func TestResumeKeepModelOverride(t *testing.T) {
	t.Run("flags only", func(t *testing.T) {
		t.Setenv("GOA_MODEL", "")
		t.Setenv("GOA_PROVIDER", "")
		if resumeKeepModel(map[string]string{}) {
			t.Error("empty flags and env should not keep model")
		}
		if !resumeKeepModel(map[string]string{"model": "custom"}) {
			t.Error("--model flag should set resumeKeepModel")
		}
		if !resumeKeepModel(map[string]string{"provider": "openai"}) {
			t.Error("--provider flag should set resumeKeepModel")
		}
	})
	t.Run("env only", func(t *testing.T) {
		t.Setenv("GOA_MODEL", "env-model")
		t.Setenv("GOA_PROVIDER", "")
		if !resumeKeepModel(nil) {
			t.Error("GOA_MODEL should set resumeKeepModel")
		}
		t.Setenv("GOA_MODEL", "")
		t.Setenv("GOA_PROVIDER", "env-provider")
		if !resumeKeepModel(nil) {
			t.Error("GOA_PROVIDER should set resumeKeepModel")
		}
	})
}

// --- Shared fixtures for startup resume integration tests ---

var resumeAPIDSeq atomic.Int64

type resumeTestConfig struct {
	cfg    *config.Config
	loader *config.CascadeLoader
	api    provider.Api
}

func newResumeTestConfig(t *testing.T, projectDir string) resumeTestConfig {
	t.Helper()
	loader := config.NewCascadeLoader(projectDir, "", nil)
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("load default config: %v", err)
	}
	api := provider.Api(fmt.Sprintf("resume-test-api-%d", resumeAPIDSeq.Add(1)))
	cfg.FirstRun = false
	cfg.Providers = []config.ProviderConfig{
		{ID: "prov-a", Name: "Prov A", API: string(api), Endpoint: "https://prov-a.invalid/v1", APIKey: "test-a"},
		{ID: "prov-b", Name: "Prov B", API: string(api), Endpoint: "https://prov-b.invalid/v1", APIKey: "test-b"},
	}
	cfg.Models = []config.ModelConfig{
		{ID: "model-a", ProviderID: "prov-a", Model: "model-a", API: string(api)},
		{ID: "model-b", ProviderID: "prov-b", Model: "model-b", API: string(api)},
	}
	cfg.ActiveProvider = "prov-b"
	cfg.ActiveModel = "model-b"
	return resumeTestConfig{cfg: cfg, loader: loader, api: api}
}

func seedResumeSessionAt(t *testing.T, projectDir, name string, mtime time.Time, inputs []string, events ...agentic.OutputEvent) {
	t.Helper()
	goaDir := filepath.Join(projectDir, ".goa")
	ss := core.NewSessionStore(goaDir)
	if got := ss.StartSessionWithID(name); got != name {
		t.Fatalf("StartSessionWithID = %q", got)
	}
	for _, ev := range events {
		ss.WriteEvent(ev)
	}
	if err := ss.Close(); err != nil {
		t.Fatalf("close seed session %s: %v", name, err)
	}
	path := filepath.Join(goaDir, "sessions", name+".jsonl")
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatalf("chtimes %s: %v", path, err)
	}
	for _, in := range inputs {
		if err := ss.RecordInput(name, in); err != nil {
			t.Fatalf("RecordInput: %v", err)
		}
	}
}

func chatHistoryContains(h []agentic.Message, needle string) bool {
	for _, m := range h {
		if strings.Contains(m.Content, needle) {
			return true
		}
	}
	return false
}

func runResumeChatUntilWebReady(t *testing.T, subs *subsystems, opts RuntimeOptions) (*App, func()) {
	t.Helper()
	subs.opts = opts
	subs.noPlugins = true
	subs.terminal = webui.NewVirtualTerminal(100, 30)
	subs.webReady = make(chan struct{})
	subs.cfgReport = &config.LoadReport{}
	t.Cleanup(func() {
		_ = subs.agentMgr.StopSession()
		_ = subs.sessionStore.Close()
	})

	app := New(subs)
	ctx, cancelCtx := context.WithCancel(context.Background())
	retCh := make(chan bool, 1)
	go func() { retCh <- app.RunChatContext(ctx) }()

	select {
	case <-subs.webReady:
	case <-time.After(10 * time.Second):
		cancelCtx()
		t.Fatal("webReady did not close in time")
	}

	var cleanupOnce sync.Once
	stop := func() {
		cleanupOnce.Do(func() {
			cancelCtx()
			select {
			case <-retCh:
			case <-time.After(5 * time.Second):
				t.Error("RunChatContext did not shut down after cancel")
			}
		})
	}
	t.Cleanup(stop)
	return app, stop
}

func TestRunChatContext_ResumeStartupRestoresBeforeWebReady(t *testing.T) {
	projectDir := t.TempDir()
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	seedResumeSessionAt(t, projectDir, "sess-old", base, nil,
		agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.User, Text: "OLD_SESSION_ONLY_MARK"},
		agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.Assistant, Text: "old answer"},
	)
	seedResumeSessionAt(t, projectDir, "sess-latest", base.Add(10*time.Minute), []string{"prior editor input"},
		core.ModelSelectedMarker(core.ModelMarkerSourceStart, "prov-a", "model-a"),
		agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.User, Text: "RESUME_USER_MARK"},
		agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.Assistant, Text: "RESUME_ASSISTANT_MARK"},
		agentic.OutputEvent{Type: agentic.EventEnd},
	)
	// Newer startup file with no conversation content must be skipped.
	seedResumeSessionAt(t, projectDir, "sess-empty-newest", base.Add(20*time.Minute), nil,
		core.ModelSelectedMarker(core.ModelMarkerSourceStart, "prov-b", "model-b"),
	)

	tc := newResumeTestConfig(t, projectDir)
	opts := RuntimeOptions{Server: true, ServerUI: "chat", Resume: true, NoPlugins: true, NoMemory: true}
	provider.RegisterApiProvider(&capturingResumeProvider{api: tc.api})
	subs := InitSubsystems(tc.cfg, tc.loader, projectDir, opts)
	app, stop := runResumeChatUntilWebReady(t, subs, opts)
	defer stop()

	// Everything checked here must already hold the instant webReady opens.
	if got := subs.sessionStore.SessionID(); got != "sess-latest" {
		t.Errorf("session ID at webReady = %q, want sess-latest", got)
	}
	agent := subs.agentMgr.CurrentAgent()
	if agent == nil {
		t.Fatal("agent is nil at webReady")
	}
	if got := agent.StreamOptions().SessionID; got != "sess-latest" {
		t.Errorf("agent StreamOptions.SessionID = %q, want sess-latest", got)
	}
	if h := agent.GetHistory(); !chatHistoryContains(h, "RESUME_USER_MARK") || !chatHistoryContains(h, "RESUME_ASSISTANT_MARK") {
		t.Errorf("agent history at webReady missing prior turns")
	}

	rt := subs.chatRT
	if rt == nil || rt.proj == nil {
		t.Fatal("chat runtime or projector nil at webReady")
	}
	snap := rt.proj.Snapshot()
	var projected strings.Builder
	for _, item := range snap.Items {
		projected.WriteString(item.Markdown)
		projected.WriteByte('\n')
	}
	if !strings.Contains(projected.String(), "RESUME_ASSISTANT_MARK") {
		p := projected.String()
		t.Errorf("projector snapshot at webReady missing restored transcript:\n%.800s", p)
	}
	if strings.Contains(projected.String(), "OLD_SESSION_ONLY_MARK") {
		t.Errorf("projector snapshot contains older session instead of latest")
	}
	if got := rt.proj.LiveSessionID(); got != "sess-latest" {
		t.Errorf("projector LiveSessionID = %q, want sess-latest", got)
	}

	// Editor input history carries combined session history once startup history load settles.
	if app.historyLoadDone != nil {
		select {
		case <-app.historyLoadDone:
		case <-time.After(3 * time.Second):
			t.Fatal("background history load never finished")
		}
	}
	var edHist []string
	subs.tuiEngine.ApplySync(func() {
		if inp := subs.getInput(); inp != nil {
			edHist = inp.GetHistory()
		}
	})
	if !strings.Contains(strings.Join(edHist, "\n"), "prior editor input") {
		t.Errorf("editor input history = %q, want restored session input history", edHist)
	}
}

func TestRunChatContext_ResumeStartupNoSessionStartsFreshWithNotice(t *testing.T) {
	projectDir := t.TempDir()
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	seedResumeSessionAt(t, projectDir, "empty-only", base, nil,
		core.ModelSelectedMarker(core.ModelMarkerSourceStart, "prov-b", "model-b"),
	)

	tc := newResumeTestConfig(t, projectDir)
	provider.RegisterApiProvider(&capturingResumeProvider{api: tc.api})
	opts := RuntimeOptions{Server: true, ServerUI: "chat", Resume: true, NoPlugins: true, NoMemory: true}
	subs := InitSubsystems(tc.cfg, tc.loader, projectDir, opts)
	_, stop := runResumeChatUntilWebReady(t, subs, opts)
	defer stop()

	gotID := subs.sessionStore.SessionID()
	if gotID == "" || gotID == "empty-only" {
		t.Fatalf("session ID = %q, want fresh non-empty session ID distinct from empty-only", gotID)
	}
	var rendered []string
	subs.tuiEngine.ApplySync(func() {
		rendered = subs.chat.Render(100)
	})
	if !strings.Contains(strings.Join(rendered, "\n"), "No previous session") {
		t.Errorf("fresh session view missing 'No previous session' notice:\n%s", strings.Join(rendered, "\n"))
	}
	if h := subs.agentMgr.CurrentAgent().GetHistory(); chatHistoryContains(h, "RESUME_ASSISTANT_MARK") {
		t.Errorf("unexpected restored history in fresh session")
	}
}

func TestRunContext_ResumeStartupInTerminalTUI(t *testing.T) {
	projectDir := t.TempDir()
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	seedResumeSessionAt(t, projectDir, "tui-prior", base, []string{"tui prior input"},
		core.ModelSelectedMarker(core.ModelMarkerSourceStart, "prov-a", "model-a"),
		agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.User, Text: "TUI_PRIOR_USER_MARK"},
		agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.Assistant, Text: "TUI_RESUME_MARK"},
		agentic.OutputEvent{Type: agentic.EventEnd},
	)

	rc := newResumeTestConfig(t, projectDir)
	provider.RegisterApiProvider(&capturingResumeProvider{api: rc.api})
	opts := RuntimeOptions{Resume: true, NoPlugins: true, NoMemory: true}
	subs := InitSubsystems(rc.cfg, rc.loader, projectDir, opts)
	term := &recordingTerminal{testTerminal: testTerminal{w: 100, h: 30}}
	subs.terminal = term
	subs.noPlugins = true
	subs.cfgReport = &config.LoadReport{}
	subs.webReady = make(chan struct{})
	t.Cleanup(func() {
		_ = subs.agentMgr.StopSession()
		_ = subs.sessionStore.Close()
	})

	app := New(subs)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	retCh := make(chan bool, 1)
	go func() { retCh <- app.RunContext(ctx) }()

	// markWebReady closes after initSessionCommon (and startup resume) completes;
	// channel close gives happens-before for all fields set during startup.
	select {
	case <-subs.webReady:
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("terminal TUI never reached webReady")
	}
	if got := subs.sessionStore.SessionID(); got != "tui-prior" {
		cancel()
		<-retCh
		t.Fatalf("TUI session ID at webReady = %q, want tui-prior", got)
	}
	agent := subs.agentMgr.CurrentAgent()
	if agent == nil || !chatHistoryContains(agent.GetHistory(), "TUI_PRIOR_USER_MARK") || !chatHistoryContains(agent.GetHistory(), "TUI_RESUME_MARK") {
		t.Errorf("TUI agent history missing resumed turns")
	}
	var rendered string
	subs.tuiEngine.ApplySync(func() {
		rendered = strings.Join(subs.chat.Render(100), "\n")
	})
	if !strings.Contains(rendered, "TUI_RESUME_MARK") {
		t.Errorf("TUI transcript missing restored assistant reply:\n%.800s", rendered)
	}
	if !strings.Contains(rendered, "Resumed session tui-prior") {
		t.Errorf("TUI missing resume confirmation notice:\n%.800s", rendered)
	}

	cancel()
	select {
	case relaunch := <-retCh:
		if relaunch {
			t.Error("cancelled TUI reported relaunch")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("RunContext did not return after cancel")
	}
	if got := term.stops.Load(); got != 1 {
		t.Errorf("terminal Stop count = %d, want 1", got)
	}
}

func TestResumeLastSessionInteractive_StoreErrorNotice(t *testing.T) {
	subs := testSubsystems()
	goaDir := t.TempDir()
	// sessions path is a regular file so LatestSession fails to read the directory.
	if err := os.WriteFile(filepath.Join(goaDir, "sessions"), []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}
	subs.sessionStore = core.NewSessionStore(goaDir)
	a := New(subs)
	a.resumeLastSessionInteractive(subs.chat)
	if !containsRendered(subs.chat, "Could not list sessions to resume") {
		t.Errorf("expected store error resume notice, got: %v", subs.chat.Render(100))
	}
	if _, _, err := latestSessionName(&subsystems{}); err == nil {
		t.Error("latestSessionName with nil session store should return error")
	}
}

// --- Headless --resume tests ---

type capturedResumeStream struct {
	messages  []provider.Message
	sessionID string
	baseURL   string
	modelID   string
}

type capturingResumeProvider struct {
	api provider.Api

	mu    sync.Mutex
	calls []capturedResumeStream
}

func (p *capturingResumeProvider) API() provider.Api { return p.api }

func (p *capturingResumeProvider) Stream(model provider.Model, ctx provider.Context, opts provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	msgs := append([]provider.Message(nil), ctx.Messages...)
	p.mu.Lock()
	p.calls = append(p.calls, capturedResumeStream{
		messages:  msgs,
		sessionID: opts.SessionID,
		baseURL:   model.BaseURL,
		modelID:   model.ID,
	})
	p.mu.Unlock()

	result := provider.NewAssistantMessageEventStream(64)
	go func() {
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextStart, ContentIndex: 0})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: "mock resume reply"})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextEnd, ContentIndex: 0, Content: "mock resume reply"})
		result.End(&provider.AssistantMessage{
			Content:    []provider.ContentBlock{{Type: provider.ContentBlockText, Text: "mock resume reply"}},
			StopReason: provider.StopReasonEndTurn,
		})
	}()
	return result, nil
}

func (p *capturingResumeProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, ctx, provider.BuildSimpleOptions(model, opts))
}

func (p *capturingResumeProvider) snapshotCalls() []capturedResumeStream {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]capturedResumeStream(nil), p.calls...)
}

func (c capturedResumeStream) text(t *testing.T) string {
	t.Helper()
	b, err := json.Marshal(c.messages)
	if err != nil {
		t.Fatalf("marshal request messages: %v", err)
	}
	return string(b)
}

func TestHeadlessApp_ResumeRestoresContextBeforePrompt(t *testing.T) {
	cases := []struct {
		name             string
		keepModel        bool
		wantHostFragment string
		wantProviderID   string
	}{
		{"adopts recorded model by default", false, "prov-a.invalid", "prov-a"},
		{"explicit model override kept", true, "prov-b.invalid", "prov-b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			projectDir := t.TempDir()
			base := time.Now().Add(-time.Hour).Truncate(time.Second)
			seedResumeSessionAt(t, projectDir, "headless-prior", base, nil,
				core.ModelSelectedMarker(core.ModelMarkerSourceStart, "prov-a", "model-a"),
				agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.User, Text: "EARLIERUSERQMARK"},
				agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.Assistant, Text: "EARLIERASSISTANTAMARK"},
				agentic.OutputEvent{Type: agentic.EventEnd},
			)

			rc := newResumeTestConfig(t, projectDir)
			mp := &capturingResumeProvider{api: rc.api}
			provider.RegisterApiProvider(mp)

			opts := RuntimeOptions{Resume: true, ResumeKeepModel: tc.keepModel, PromptArg: "NEWPROMPTMARK", Plain: true}
			subs := InitSubsystems(rc.cfg, rc.loader, projectDir, opts)
			t.Cleanup(func() {
				_ = subs.agentMgr.StopSession()
				_ = subs.sessionStore.Close()
			})

			var out, notice bytes.Buffer
			app := NewHeadlessApp(subs, opts, newPlainRenderer(&out), autoConfirmStrategy{})
			app.noticeWriter = &notice
			code := app.Run()
			if code != headlessExitOK {
				t.Fatalf("headless Run exit = %d, want 0; output:\n%s", code, out.String())
			}

			calls := mp.snapshotCalls()
			if len(calls) == 0 {
				t.Fatal("provider received no stream calls, want 1")
			}
			first := calls[0]
			reqText := first.text(t)
			iQ := strings.Index(reqText, "EARLIERUSERQMARK")
			iA := strings.Index(reqText, "EARLIERASSISTANTAMARK")
			iNew := strings.Index(reqText, "NEWPROMPTMARK")
			if iQ < 0 || iA < 0 || iNew < 0 || iQ > iNew || iA > iNew {
				t.Errorf("restored history not present before new prompt (q=%d a=%d new=%d)", iQ, iA, iNew)
			}
			if first.sessionID != "headless-prior" {
				t.Errorf("provider StreamOptions.SessionID = %q, want headless-prior", first.sessionID)
			}
			if got := subs.sessionStore.SessionID(); got != "headless-prior" {
				t.Errorf("store SessionID after run = %q, want headless-prior", got)
			}
			if !strings.Contains(first.baseURL, tc.wantHostFragment) {
				t.Errorf("request model base URL = %q, want host %q", first.baseURL, tc.wantHostFragment)
			}
			pCfg, _ := subs.providerMgr.Active()
			if pCfg == nil || pCfg.ID != tc.wantProviderID {
				t.Errorf("provider manager active = %+v, want %s", pCfg, tc.wantProviderID)
			}
			if strings.Contains(out.String(), "EARLIERASSISTANTAMARK") {
				t.Errorf("headless output replayed prior transcript instead of only new turn:\n%s", out.String())
			}
			if !strings.Contains(notice.String(), "headless-prior") {
				t.Errorf("resume notice = %q, want resumed session ID headless-prior", notice.String())
			}
		})
	}
}

func TestHeadlessApp_ResumeNoPriorSessionFailsWithoutCallingModel(t *testing.T) {
	projectDir := t.TempDir()
	seedResumeSessionAt(t, projectDir, "empty-startup", time.Now(), nil,
		core.ModelSelectedMarker(core.ModelMarkerSourceStart, "prov-b", "model-b"),
	)

	rc := newResumeTestConfig(t, projectDir)
	mp := &capturingResumeProvider{api: rc.api}
	provider.RegisterApiProvider(mp)

	opts := RuntimeOptions{Resume: true, PromptArg: "prompt that must never reach model", Plain: true}
	subs := InitSubsystems(rc.cfg, rc.loader, projectDir, opts)
	t.Cleanup(func() {
		_ = subs.agentMgr.StopSession()
		_ = subs.sessionStore.Close()
	})

	var out bytes.Buffer
	app := NewHeadlessApp(subs, opts, newPlainRenderer(&out), autoConfirmStrategy{})
	code := app.Run()
	if code != headlessExitConfigError {
		t.Fatalf("exit code = %d, want headlessExitConfigError (%d); out=%s", code, headlessExitConfigError, out.String())
	}
	if got := len(mp.snapshotCalls()); got != 0 {
		t.Errorf("provider Stream calls = %d, want 0 when nothing to resume", got)
	}
	if !strings.Contains(strings.ToLower(out.String()), "no previous session") {
		t.Errorf("error output should explain no previous session was found, got:\n%s", out.String())
	}
	if strings.Contains(out.String(), "mock resume reply") {
		t.Errorf("model reply emitted despite resume failure: %s", out.String())
	}
}
