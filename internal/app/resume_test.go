// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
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
	"github.com/stretchr/testify/require"
)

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
	require.NoError(t, err)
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
	require.Equal(t, name, ss.StartSessionWithID(name))
	for _, ev := range events {
		ss.WriteEvent(ev)
	}
	require.NoError(t, ss.Close(), "close seed session %s", name)
	require.NoError(t, os.Chtimes(filepath.Join(goaDir, "sessions", name+".jsonl"), mtime, mtime))
	for _, in := range inputs {
		require.NoError(t, ss.RecordInput(name, in))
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

func startResumeChatApp(t *testing.T, subs *subsystems, opts RuntimeOptions) (*App, func()) {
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
	waitChanSignal(t, subs.webReady, 10*time.Second, "webReady must close", cancelCtx)

	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancelCtx()
			waitChanSignal(t, retCh, 5*time.Second, "RunChatContext must exit after cancel", nil)
		})
	}
	t.Cleanup(stop)
	return app, stop
}

func waitChanSignal[T any](t *testing.T, ch <-chan T, d time.Duration, msg string, onTimeout func()) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(d):
		if onTimeout != nil {
			onTimeout()
		}
		t.Fatal(msg)
	}
}

func projectorMarkdownOnLoop(subs *subsystems) string {
	snap := subs.chatRT.proj.Snapshot()
	var b strings.Builder
	for _, item := range snap.Items {
		b.WriteString(item.Markdown)
		b.WriteByte('\n')
	}
	return b.String()
}

func editorHistoryOnLoop(subs *subsystems) []string {
	var hist []string
	subs.tuiEngine.ApplySync(func() {
		if inp := subs.getInput(); inp != nil {
			hist = inp.GetHistory()
		}
	})
	return hist
}

func renderedChatOnLoop(subs *subsystems) string {
	var out string
	subs.tuiEngine.ApplySync(func() {
		out = strings.Join(subs.chat.Render(100), "\n")
	})
	return out
}

func seedTwoProjectSessionsForResume(t *testing.T, projectDir string) {
	t.Helper()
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
}

func TestRunChatContext_ResumeStartupRestoresBeforeWebReady(t *testing.T) {
	projectDir := t.TempDir()
	seedTwoProjectSessionsForResume(t, projectDir)

	tc := newResumeTestConfig(t, projectDir)
	provider.RegisterApiProvider(&capturingResumeProvider{api: tc.api})
	opts := RuntimeOptions{Server: true, ServerUI: "chat", Resume: true, NoPlugins: true, NoMemory: true}
	subs := InitSubsystems(tc.cfg, tc.loader, projectDir, opts)
	app, stop := startResumeChatApp(t, subs, opts)
	defer stop()

	// Everything checked here already holds the instant webReady opens.
	require.Equal(t, "sess-latest", subs.sessionStore.SessionID())
	agent := subs.agentMgr.CurrentAgent()
	require.NotNil(t, agent)
	require.Equal(t, "sess-latest", agent.StreamOptions().SessionID)
	hist := agent.GetHistory()
	require.True(t, chatHistoryContains(hist, "RESUME_USER_MARK"), "agent history missing prior user turn")
	require.True(t, chatHistoryContains(hist, "RESUME_ASSISTANT_MARK"), "agent history missing prior assistant turn")

	rt := subs.chatRT
	require.NotNil(t, rt)
	require.NotNil(t, rt.proj)
	projected := projectorMarkdownOnLoop(subs)
	require.Contains(t, projected, "RESUME_ASSISTANT_MARK")
	require.NotContains(t, projected, "OLD_SESSION_ONLY_MARK")
	require.Equal(t, "sess-latest", rt.proj.LiveSessionID())

	// Editor input history carries combined session history once startup history load settles.
	if app.historyLoadDone != nil {
		waitChanSignal(t, app.historyLoadDone, 3*time.Second, "background history load must finish", nil)
	}
	require.Contains(t, strings.Join(editorHistoryOnLoop(subs), "\n"), "prior editor input")
}

func TestRunChatContext_ResumeStartupNoSessionStartsFreshWithNotice(t *testing.T) {
	projectDir := t.TempDir()
	seedResumeSessionAt(t, projectDir, "empty-only", time.Now().Add(-time.Hour), nil,
		core.ModelSelectedMarker(core.ModelMarkerSourceStart, "prov-b", "model-b"),
	)

	tc := newResumeTestConfig(t, projectDir)
	provider.RegisterApiProvider(&capturingResumeProvider{api: tc.api})
	opts := RuntimeOptions{Server: true, ServerUI: "chat", Resume: true, NoPlugins: true, NoMemory: true}
	subs := InitSubsystems(tc.cfg, tc.loader, projectDir, opts)
	_, stop := startResumeChatApp(t, subs, opts)
	defer stop()

	gotID := subs.sessionStore.SessionID()
	require.NotEmpty(t, gotID)
	require.NotEqual(t, "empty-only", gotID)
	require.Contains(t, renderedChatOnLoop(subs), "No previous session")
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

	// markWebReady closes after initSessionCommon (and startup resume) completes.
	waitChanSignal(t, subs.webReady, 10*time.Second, "terminal TUI must reach webReady", cancel)
	require.Equal(t, "tui-prior", subs.sessionStore.SessionID())

	agent := subs.agentMgr.CurrentAgent()
	require.NotNil(t, agent)
	require.True(t, chatHistoryContains(agent.GetHistory(), "TUI_PRIOR_USER_MARK"))
	require.True(t, chatHistoryContains(agent.GetHistory(), "TUI_RESUME_MARK"))
	rendered := renderedChatOnLoop(subs)
	require.Contains(t, rendered, "TUI_RESUME_MARK")
	require.Contains(t, rendered, "Resumed session tui-prior")

	cancel()
	select {
	case relaunch := <-retCh:
		require.False(t, relaunch, "cancelled TUI must not report relaunch")
	case <-time.After(10 * time.Second):
		t.Fatal("RunContext must return after cancel")
	}
	require.EqualValues(t, 1, term.stops.Load())
}

func TestResumeLastSessionInteractive_StoreErrorNotice(t *testing.T) {
	subs := testSubsystems()
	goaDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(goaDir, "sessions"), []byte("blocker"), 0o644))
	subs.sessionStore = core.NewSessionStore(goaDir)
	a := New(subs)
	a.resumeLastSessionInteractive(subs.chat)
	require.Contains(t, strings.Join(subs.chat.Render(100), "\n"), "Could not list sessions to resume")

	_, _, err := latestSessionName(&subsystems{})
	require.Error(t, err)
}
