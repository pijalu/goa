// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/tui"
)

const appIncidentObjective = "Review documentation to ensure correctness / ease to understand"
const appIncidentSteerText = "focus on the website hosted on github"

// incidentGoalEventPublisher is a non-blocking goal event publisher.
type incidentGoalEventPublisher struct{}

func (incidentGoalEventPublisher) Publish(_ *goal.GoalSnapshot, _ *goal.GoalChange) {}

// incidentRuntimeBuilder builds a real orchestrator.Runtime + pool + file EventStore
// (mirroring OrchestratorAdapter.NewRuntime) whose handles simulate the exact
// incident model turns: coordinator delegates executor on turn 1 and accrues
// non-zero usage; executor accrues non-zero tokens, runs a bash tool call and
// blocks until ctx cancellation.
type incidentRuntimeBuilder struct {
	mu         sync.Mutex
	rt         *orchestrator.Runtime
	store      *orchestrator.FileEventStore
	execStart  chan struct{}
	execOnce   sync.Once
	coordTurns atomic.Int32
}

func (b *incidentRuntimeBuilder) NewRuntime(oCfg config.OrchestratorConfig, rootDir string) (*orchestrator.Runtime, error) {
	var rt *orchestrator.Runtime
	factory := func(role, model string, _ orchestrator.AcquireOptions) (*orchestrator.AgentHandle, error) {
		h := orchestrator.NewAgentHandle("", role, model)
		if role == "executor" {
			h.Run = b.executorRun(h, &rt)
		} else {
			h.Run = b.coordinatorRun(h, &rt)
		}
		return h, nil
	}
	bounded := orchestrator.NewBoundedAgentPool(oCfg, factory)
	runID := internal.PrefixedHexID("run", 4)
	store := orchestrator.NewFileEventStore(rootDir, runID)
	var err error
	rt, err = orchestrator.NewRuntime(oCfg, bounded, store, rootDir)
	if err != nil {
		return nil, err
	}
	rt.SetIDGenerator(func() string { return runID })
	b.mu.Lock()
	b.rt = rt
	b.store = store
	b.mu.Unlock()
	return rt, nil
}

func (b *incidentRuntimeBuilder) executorRun(h *orchestrator.AgentHandle, rtRef **orchestrator.Runtime) func(context.Context, string) error {
	return func(ctx context.Context, _ string) error {
		h.Stats.AddUsage(80, 20, 0, 0)
		(*rtRef).RecordAgentToolCall(h, "bash", "sleep 30", "bash-call-1", false)
		b.execOnce.Do(func() { close(b.execStart) })
		<-ctx.Done()
		return ctx.Err()
	}
}

func (b *incidentRuntimeBuilder) coordinatorRun(h *orchestrator.AgentHandle, rtRef **orchestrator.Runtime) func(context.Context, string) error {
	return func(ctx context.Context, _ string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if b.coordTurns.Add(1) == 1 {
			h.Stats.AddUsage(20, 5, 0, 0)
			_, err := (*rtRef).DelegateAsync(ctx, "executor", "Review documentation", orchestrator.AcquireOptions{})
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}
}

type appIncidentHarness struct {
	t        *testing.T
	sc       *uiScenario
	term     *scriptedInputTerminal
	gm       *goal.GoalMode
	goalPath string
	builder  *incidentRuntimeBuilder
	cmd      *commands.OrchestrateCommand
	cctx     core.Context
	rt       *orchestrator.Runtime
	escCount *atomic.Int32
}

// TestOrchestrateEscapeGoalIncidentCrashRepro reproduces bug 3 end-to-end on
// production App handlers: real /orchestrate command → BindGoalToRuntime (real
// GoalMode + goalModeBinder) → real forwarder/chat readers on RunLoops →
// external pause ("Paused after agent resume") with non-zero tokens and
// steering bubble → Kitty Esc press ESC[27u + release ESC[27;1:3u.
func TestOrchestrateEscapeGoalIncidentCrashRepro(t *testing.T) {
	t.Run("external pause Kitty press release stays alive and clean", runFullAppIncidentRepro)
}

func runFullAppIncidentRepro(t *testing.T) {
	t.Helper()
	inc := newAppIncidentHarness(t)
	launchIncidentOrchestration(t, inc)
	waitPreEscActive(t, inc)
	setupPreEscChrome(t, inc)
	assertPreEscTerminalScreen(t, inc)
	pauseBoundGoalExternally(t, inc)

	inc.term.feed("\x1b[27u")
	inc.term.feed("\x1b[27;1:3u")

	waitPostEscSettled(t, inc)
	assertEngineAliveAfterCancel(t, inc)
	assertPostEscTerminalScreen(t, inc)
	assertEditorUsableAfterEsc(t, inc)
	assertDurableRunEventsCancelled(t, inc)
	assertManagedGoalClearedAfterCancel(t, inc)
}

func newAppIncidentHarness(t *testing.T) *appIncidentHarness {
	t.Helper()
	t.Setenv("GOA_HOME", t.TempDir())
	sc, term := newScenarioWithScriptedInput(t, 153, 45)
	configureIncidentSubsystems(t, sc)

	goalDir := filepath.Join(t.TempDir(), "goals")
	if err := os.MkdirAll(goalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	goalPath := filepath.Join(goalDir, "goal-events.jsonl")
	gm := goal.NewGoalMode(goal.NewFileEventStore(goalPath), incidentGoalEventPublisher{}, nil, nil)

	builder := &incidentRuntimeBuilder{execStart: make(chan struct{})}
	cmd := &commands.OrchestrateCommand{
		Builder:  builder,
		Active:   orchestrator.NewActiveRuntime(),
		RootDir:  filepath.Join(t.TempDir(), "orchestrator"),
		GoalMode: gm,
	}
	sc.app.subs.orchActive = cmd.Active

	escCounter := &atomic.Int32{}
	prevEsc := sc.editor.OnEscape
	sc.editor.OnEscape = func() {
		escCounter.Add(1)
		prevEsc()
	}

	cctx := coreContextForCommand(sc.app.subs, sc.app)
	cctx.SelectOptionFunc = nil
	cctx.ShowInputFunc = nil
	cctx.OutputBuffer = &strings.Builder{}

	inc := &appIncidentHarness{
		t: t, sc: sc, term: term, gm: gm, goalPath: goalPath,
		builder: builder, cmd: cmd, cctx: cctx, escCount: escCounter,
	}
	sc.engine.ApplySync(func() { sc.chat.AddUserMessage("Run orchestration to review documentation") })
	sc.engine.RunLoops()
	done := sc.app.setupEventHandlers(sc.engine, sc.chat, sc.editor)
	t.Cleanup(func() {
		close(done)
		if rt := cmd.Active.Get(); rt != nil {
			rt.Cancel()
		}
	})
	return inc
}

func configureIncidentSubsystems(t *testing.T, sc *uiScenario) {
	subs := sc.app.subs
	subs.agentStreams = newAgentStreamRegistry()
	subs.projectDir = t.TempDir()
	subs.cfg.ActiveProvider = "p1"
	subs.cfg.ActiveModel = "m1"
	subs.cfg.Providers = []config.ProviderConfig{{ID: "p1"}}
	subs.cfg.Models = []config.ModelConfig{{ID: "m1", ProviderID: "p1", Model: "wire-m1"}}
	subs.cfg.Orchestrator = config.OrchestratorConfig{
		DefaultTemplate: "review",
		Templates: map[string]config.OrchestratorTemplate{
			"review": {
				Topology: "hub",
				Roles: map[string]config.OrchestratorRole{
					"orchestrator": {Model: "m1", Provider: "p1"},
					"executor":     {Model: "m1", Provider: "p1"},
				},
			},
		},
	}
}

func launchIncidentOrchestration(t *testing.T, inc *appIncidentHarness) {
	t.Helper()
	args := []string{"new", "template=review", "name=honest.yak", "objective=" + appIncidentObjective}
	if err := inc.cmd.Run(inc.cctx, args); err != nil {
		t.Fatalf("OrchestrateCommand.Run(new): %v", err)
	}
	g := inc.gm.GetActiveGoal()
	if g == nil || g.Status != goal.GoalActive || g.ManagedBy != "orchestrator" {
		t.Fatalf("expected active orchestrator-managed goal after cmd.Run, got %+v", g)
	}
}

func pumpUntilCondition(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		runtime.Gosched()
	}
}

func waitPreEscActive(t *testing.T, inc *appIncidentHarness) {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case <-inc.builder.execStart:
	case <-timer.C:
		t.Fatal("executor never entered Run before Esc")
	}
	inc.rt = inc.builder.rt
	pumpUntilCondition(t, "pre-Esc active UI (tokens, spinner, steer all title, lifecycle chat)", func() bool {
		g := inc.gm.GetActiveGoal()
		tokensOk := g != nil && g.TokensUsed > 0
		uiOk := false
		inc.sc.engine.ApplySync(func() {
			uiOk = preEscUIReady(inc)
		})
		return tokensOk && uiOk
	})
}

func preEscUIReady(inc *appIncidentHarness) bool {
	subs := inc.sc.app.subs
	if subs.agentView == nil || subs.agentView.Finished() {
		return false
	}
	if !strings.Contains(subs.statusMsg.Text(), "executor tool calling: bash") {
		return false
	}
	if inc.sc.editor.Title() != "steer all" {
		return false
	}
	return chatContainsText(inc.sc.chat, "■ executor") || chatContainsText(inc.sc.chat, "orchestration honest.yak started")
}

func setupPreEscChrome(t *testing.T, inc *appIncidentHarness) {
	t.Helper()
	inc.rt.SteerAll(appIncidentSteerText)
	inc.sc.engine.ApplySync(func() {
		inc.sc.app.subs.goalBubble.SetSnapshot(inc.gm.GetActiveGoal())
		inc.sc.app.subs.steeringChrome.Add(appIncidentSteerText)
	})
	inc.sc.engine.ApplySync(func() {
		if !inc.sc.app.subs.steeringChrome.HasPending() {
			t.Error("steeringChrome not pending before Esc")
		}
		if len(inc.sc.app.subs.goalBubble.Render(153)) == 0 {
			t.Error("goal bubble must render before Esc")
		}
	})
}

func renderAndCaptureIncidentStage(inc *appIncidentHarness, label string) (tui.AgentFrame, []string) {
	inc.sc.engine.RenderNow()
	frame := inc.sc.engine.AgentFrame()
	inc.sc.film.Capture(label, frame, "")
	return frame, inc.term.termRows(45, 153)
}

func joinScreenRows(rows []string) string { return strings.Join(rows, "\n") }

func assertPreEscTerminalScreen(t *testing.T, inc *appIncidentHarness) {
	t.Helper()
	f1, rows := renderAndCaptureIncidentStage(inc, "before-esc-active-bubble")
	termText := joinScreenRows(rows)
	frameText := joinScreenRows(f1.Visible)
	for _, want := range []string{
		"executor tool calling: bash",
		"◈ [honest.yak]",
		"Review documentation",
		"focus on the website hosted on github",
		"(alt+e to edit)",
		"steer all",
	} {
		if !strings.Contains(termText, want) {
			t.Errorf("pre-Esc TermEmulator missing %q:\n%s", want, termText)
		}
		if !strings.Contains(frameText, want) {
			t.Errorf("pre-Esc AgentFrame missing %q:\n%s", want, f1.Dump())
		}
	}
}

func pauseBoundGoalExternally(t *testing.T, inc *appIncidentHarness) {
	t.Helper()
	reason := "Paused after agent resume"
	snap, err := inc.gm.PauseGoal(goal.GoalReasonInput{Reason: &reason}, goal.GoalActorRuntime)
	if err != nil {
		t.Fatalf("external PauseGoal: %v", err)
	}
	if snap.Status != goal.GoalPaused || snap.TokensUsed == 0 {
		t.Fatalf("expected paused goal with non-zero TokensUsed, got status=%v tokens=%d", snap.Status, snap.TokensUsed)
	}
	g := inc.gm.GetGoal().Goal
	if g == nil || g.TerminalReason == nil || *g.TerminalReason != reason {
		t.Fatalf("goal TerminalReason = %+v, want %q", g, reason)
	}
	b, err := os.ReadFile(inc.goalPath)
	if err != nil {
		t.Fatalf("read goal-events.jsonl: %v", err)
	}
	if !strings.Contains(string(b), reason) {
		t.Fatalf("goal-events.jsonl missing pause reason %q", reason)
	}
}

func waitPostEscSettled(t *testing.T, inc *appIncidentHarness) {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-inc.rt.Done():
	case <-timer.C:
		t.Fatal("rt.Done() did not close within 2s after Kitty Esc press")
	}
	pumpUntilCondition(t, "post-Esc cancelled chat lines and clean chrome", func() bool {
		doneUI := false
		inc.sc.engine.ApplySync(func() {
			doneUI = postEscUISettled(inc)
		})
		return doneUI
	})
	if got := inc.escCount.Load(); got != 1 {
		t.Fatalf("Kitty Esc press + release fired OnEscape %d times, want exactly 1", got)
	}
}

func postEscUISettled(inc *appIncidentHarness) bool {
	return postEscChromeIdle(inc) && postEscViewAndToolsSettled(inc) && postEscCancelledMessagesPresent(inc)
}

func postEscChromeIdle(inc *appIncidentHarness) bool {
	a := inc.sc.app
	subs := a.subs
	if a.orchStopping.Load() {
		return false
	}
	if subs.steeringChrome.HasPending() || len(subs.steeringChrome.Render(153)) != 0 {
		return false
	}
	return inc.sc.editor.Title() == "" && !subs.statusMsg.IsVisible() && subs.statusMsg.Text() == ""
}

func postEscViewAndToolsSettled(inc *appIncidentHarness) bool {
	subs := inc.sc.app.subs
	if subs.agentView == nil || !subs.agentView.Finished() || subs.agentView.Failed() {
		return false
	}
	tc := lastTool(inc.sc.chat)
	return tc != nil && tc.Status() == tui.ToolError
}

func postEscCancelledMessagesPresent(inc *appIncidentHarness) bool {
	wantRun := "orchestration " + inc.rt.NameOrID() + " cancelled"
	return chatContainsText(inc.sc.chat, "■ executor cancelled") && chatContainsText(inc.sc.chat, wantRun)
}

func chatContainsText(chat *tui.ChatViewport, substr string) bool {
	for _, m := range chat.Conversation.Snapshot() {
		if strings.Contains(m.Text, substr) {
			return true
		}
	}
	return false
}

func assertEngineAliveAfterCancel(t *testing.T, inc *appIncidentHarness) {
	t.Helper()
	timer := time.NewTimer(300 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-inc.sc.engine.Stopped():
		t.Fatal("engine.Stopped() closed during 300ms post-cancel window — goa exited!")
	case <-timer.C:
	}
}

func assertPostEscTerminalScreen(t *testing.T, inc *appIncidentHarness) {
	t.Helper()
	f2, rows := renderAndCaptureIncidentStage(inc, "after-esc-cancelled")
	termText := joinScreenRows(rows)
	frameText := joinScreenRows(f2.Visible)
	wantRun := "orchestration " + inc.rt.NameOrID() + " cancelled"
	for _, want := range []string{"■ executor cancelled", wantRun} {
		if !strings.Contains(termText, want) {
			t.Errorf("post-Esc TermEmulator missing cancelled outcome %q:\n%s", want, termText)
		}
		if !strings.Contains(frameText, want) {
			t.Errorf("post-Esc AgentFrame missing cancelled outcome %q:\n%s", want, f2.Dump())
		}
	}
	for _, forbidden := range []string{
		"✎ focus on the website hosted on github",
		appIncidentSteerText,
		"(alt+e to edit)",
		"steer all",
		"executor tool calling: bash",
		"tool calling: bash",
		"panic:",
		"goroutine ",
	} {
		if strings.Contains(termText, forbidden) {
			t.Errorf("post-Esc TermEmulator still contains forbidden %q:\n%s", forbidden, termText)
		}
		if strings.Contains(frameText, forbidden) {
			t.Errorf("post-Esc AgentFrame still contains forbidden %q:\n%s", forbidden, f2.Dump())
		}
	}
	if !strings.Contains(termText, "✗") {
		t.Errorf("post-Esc TermEmulator missing ✗ interrupted tool marker:\n%s", termText)
	}
}

func assertEditorUsableAfterEsc(t *testing.T, inc *appIncidentHarness) {
	t.Helper()
	submitted := make(chan string, 1)
	inc.sc.engine.ApplySync(func() {
		inc.sc.editor.SetOnSubmit(func(s string) { submitted <- s })
	})
	for _, r := range "after esc" {
		inc.term.feed(string(r))
	}
	pumpUntilCondition(t, "editor text 'after esc'", func() bool {
		eq := false
		inc.sc.engine.ApplySync(func() { eq = inc.sc.editor.Text() == "after esc" })
		return eq
	})
	_, rows := renderAndCaptureIncidentStage(inc, "after-esc-editor-typed")
	if !linesContain(rows, "after esc") {
		t.Fatalf("TermEmulator prompt missing typed %q after Esc:\n%s", "after esc", joinScreenRows(rows))
	}
	inc.term.feed("\r")
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case got := <-submitted:
		if got != "after esc" {
			t.Errorf("OnSubmit got %q, want %q", got, "after esc")
		}
	case <-timer.C:
		t.Fatal("OnSubmit did not fire after typing and pressing Enter post-Esc")
	}
}

func assertDurableRunEventsCancelled(t *testing.T, inc *appIncidentHarness) {
	t.Helper()
	if _, err := os.Stat(inc.builder.store.Path()); err != nil {
		t.Fatalf("events.jsonl missing at %s: %v", inc.builder.store.Path(), err)
	}
	evs, err := inc.builder.store.Replay()
	if err != nil {
		t.Fatalf("store.Replay: %v", err)
	}
	sawRunCancel, sawExecCancel := false, false
	for _, ev := range evs {
		switch ev.Type {
		case orchestrator.EventRunFinished:
			c, _ := ev.Payload["cancelled"].(bool)
			okFlag, _ := ev.Payload["ok"].(bool)
			sawRunCancel = sawRunCancel || (c && !okFlag)
		case orchestrator.EventAgentFinished:
			if ev.Role == "executor" {
				out, _ := ev.Payload["outcome"].(string)
				sawExecCancel = sawExecCancel || out == "cancelled"
			}
		}
	}
	if !sawRunCancel || !sawExecCancel {
		t.Errorf("events.jsonl outcomes: runCancelled=%v execCancelled=%v (want both true)", sawRunCancel, sawExecCancel)
	}
}

func assertManagedGoalClearedAfterCancel(t *testing.T, inc *appIncidentHarness) {
	t.Helper()
	// Managed orchestrator goal: cancel finalization Block → Delete →
	// CancelGoalByID clears it without panicking or resurrecting as active.
	if g := inc.gm.GetGoal().Goal; g != nil {
		t.Fatalf("managed goal should be cleared after cancel, got %+v (%s)", g, fmt.Sprint(g.Status))
	}
}
