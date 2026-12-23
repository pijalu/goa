// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/tui"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

const orchestrationStopFlashText = "orchestration stop requested (Esc)"

// scriptedInputTerminal captures the engine's input callback so tests can push raw
// terminal bytes through the real StdinBuffer -> TUI.handleKey pipeline.
type scriptedInputTerminal struct {
	*testTerminal
	mu      sync.Mutex
	onInput func(string)
	writes  []string
}

func (m *scriptedInputTerminal) Start(onInput func(string), onResize func()) {
	m.mu.Lock()
	m.onInput = onInput
	m.mu.Unlock()
}

// Write and WriteString override testTerminal with mutex-guarded buffering so
// a live renderLoop goroutine never races with TermEmulator replay reads.
func (m *scriptedInputTerminal) Write(p []byte) (int, error) {
	m.mu.Lock()
	m.writes = append(m.writes, string(p))
	m.mu.Unlock()
	return len(p), nil
}

func (m *scriptedInputTerminal) WriteString(s string) {
	m.mu.Lock()
	m.writes = append(m.writes, s)
	m.mu.Unlock()
}

// termRows replays every byte written to the terminal through tui.TermEmulator.
func (m *scriptedInputTerminal) termRows(h, w int) []string {
	m.mu.Lock()
	buf := append([]string(nil), m.writes...)
	m.mu.Unlock()
	emu := tui.NewTermEmulator(h, w)
	for _, b := range buf {
		emu.Process(b)
	}
	rows := make([]string, 0, h)
	for r := 0; r < h; r++ {
		rows = append(rows, emu.Visible(r))
	}
	return rows
}

func (m *scriptedInputTerminal) feed(raw string) {
	m.mu.Lock()
	cb := m.onInput
	m.mu.Unlock()
	sb := tui.NewStdinBuffer()
	for _, ev := range sb.Process([]byte(raw)) {
		cb(ev)
	}
}

func newScenarioWithScriptedInput(t *testing.T, w, h int) (*uiScenario, *scriptedInputTerminal) {
	t.Helper()
	term := &scriptedInputTerminal{testTerminal: &testTerminal{w: w, h: h}}
	sc := newUIScenarioTerm(t, term, w, h)
	sc.app.subs.inputEditor = sc.editor
	if sc.app.subs.agentMgr == nil {
		sc.app.subs.agentMgr = core.NewAgentManager(&config.Config{}, nil, nil, nil, event.MakeBus(16, 16, 16, 16), t.TempDir())
	}
	if sc.app.subs.agentMgr.SteeringQueue() == nil {
		sc.app.subs.agentMgr.SetSteeringQueue(core.NewSteeringQueue())
	}
	sc.editor.OnEscape = func() { sc.app.handleEscape() }
	return sc, term
}

func countOrchestrationStopFlashes(chat *tui.ChatViewport) int {
	n := 0
	for _, m := range chat.Conversation.Snapshot() {
		n += strings.Count(m.Text, orchestrationStopFlashText)
	}
	return n
}

type blockingRunHandle struct {
	rt      *orchestrator.Runtime
	handles func() []*orchestrator.AgentHandle
	release func()
}

func newBlockingTestRuntime(t *testing.T, onCancel func(ctx context.Context)) *blockingRunHandle {
	t.Helper()
	cfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "m"},
			"executor":     {Model: "m"},
		},
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: 4},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "fanout"},
	}
	var mu sync.Mutex
	var handles []*orchestrator.AgentHandle
	entered := make(chan struct{})
	var once sync.Once
	pool := orchestrator.NewBoundedAgentPool(cfg, func(role, model string, _ orchestrator.AcquireOptions) (*orchestrator.AgentHandle, error) {
		h := orchestrator.NewAgentHandle("", role, model)
		h.Run = func(ctx context.Context, _ string) error {
			once.Do(func() { close(entered) })
			<-ctx.Done()
			if onCancel != nil {
				onCancel(ctx)
			}
			return ctx.Err()
		}
		mu.Lock()
		handles = append(handles, h)
		mu.Unlock()
		return h, nil
	})
	rt, err := orchestrator.NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	releaseCh := make(chan struct{})
	var relOnce sync.Once
	release := func() { relOnce.Do(func() { close(releaseCh) }) }
	t.Cleanup(func() {
		release()
		rt.Cancel()
	})
	go rt.Run(context.Background(), "objective")
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("orchestrator handles never entered Run")
	}
	return &blockingRunHandle{
		rt: rt,
		handles: func() []*orchestrator.AgentHandle {
			mu.Lock()
			defer mu.Unlock()
			return append([]*orchestrator.AgentHandle(nil), handles...)
		},
		release: release,
	}
}

func newFinishedTestRuntime(t *testing.T) *orchestrator.Runtime {
	t.Helper()
	cfg := config.OrchestratorConfig{
		Roles:    map[string]config.OrchestratorRole{"executor": {Model: "m"}},
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: 2},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "fanout"},
	}
	pool := orchestrator.NewBoundedAgentPool(cfg, func(role, model string, _ orchestrator.AcquireOptions) (*orchestrator.AgentHandle, error) {
		h := orchestrator.NewAgentHandle("", role, model)
		h.Run = func(_ context.Context, _ string) error { return nil }
		return h, nil
	})
	rt, err := orchestrator.NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	go rt.Run(context.Background(), "quick")
	select {
	case <-rt.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("quick fanout run never finished")
	}
	return rt
}

func TestKittyEscPressReleaseRouting(t *testing.T) {
	sc, term := newScenarioWithScriptedInput(t, 100, 30)
	var escapes atomic.Int32
	prev := sc.editor.OnEscape
	sc.editor.OnEscape = func() {
		escapes.Add(1)
		prev()
	}

	term.feed("\x1b[27u")
	if got := escapes.Load(); got != 1 {
		t.Fatalf("Kitty Esc press \\x1b[27u fired OnEscape %d times, want 1", got)
	}
	term.feed("\x1b[27;1:3u")
	if got := escapes.Load(); got != 1 {
		t.Fatalf("Kitty Esc release \\x1b[27;1:3u fired OnEscape (total %d, want still 1)", got)
	}
}

func TestRestoreSteeringAltE(t *testing.T) {
	t.Run("chrome-only bubble restored on Alt+E", testAltEChromeOnly)
	t.Run("main queue plus chrome dedup appended to draft", testAltEDedupDraft)
	t.Run("non-AltE unconditional chrome clear via Esc", testRestoreSteeringNonAltE)
}

func newAltESteeringSetup(t *testing.T, draft string) (*App, *subsystems, *tui.SteeringChrome) {
	t.Helper()
	app, subs := testAppWithAgent(t)
	sq := core.NewSteeringQueue()
	subs.agentMgr.SetSteeringQueue(sq)
	subs.inputEditor = tui.NewEditor()
	if draft != "" {
		subs.inputEditor.SetText(draft)
	}
	sc := tui.NewSteeringChrome()
	subs.steeringChrome = sc
	return app, subs, sc
}

func testAltEChromeOnly(t *testing.T) {
	app, subs, sc := newAltESteeringSetup(t, "draft")
	sc.Add("focus on the website hosted on github")

	app.handleEditSteering(tui.NewTUI(&testTerminal{w: 80, h: 24}), tui.NewChatViewport())

	if got := subs.inputEditor.Text(); got != "draft\n\nfocus on the website hosted on github" {
		t.Errorf("Alt+E editor text = %q, want chrome bubble appended to draft", got)
	}
	if sc.HasPending() || len(sc.Render(80)) != 0 {
		t.Errorf("Alt+E must clear steeringChrome unconditionally (HasPending=%v)", sc.HasPending())
	}
}

func testAltEDedupDraft(t *testing.T) {
	app, subs, sc := newAltESteeringSetup(t, "draft")
	subs.agentMgr.SteeringQueue().Append("main steer")
	sc.Add("main steer")
	sc.Add("orch bubble")

	app.handleEditSteering(tui.NewTUI(&testTerminal{w: 80, h: 24}), tui.NewChatViewport())

	if got := subs.inputEditor.Text(); got != "draft\n\nmain steer\n\norch bubble" {
		t.Errorf("Alt+E editor text = %q, want %q (dedup main queue vs chrome, order preserved)", got, "draft\n\nmain steer\n\norch bubble")
	}
	if sq := subs.agentMgr.SteeringQueue(); sq.Len() != 0 {
		t.Errorf("main steering queue not flushed: len=%d", sq.Len())
	}
	if sc.HasPending() {
		t.Error("steeringChrome still pending after Alt+E")
	}
}

func testRestoreSteeringNonAltE(t *testing.T) {
	app, subs, sc := newAltESteeringSetup(t, "draft")
	sc.Add("orch-only bubble")

	app.handleEscape()

	if sc.HasPending() || len(sc.Render(80)) != 0 {
		t.Errorf("Esc must clear steeringChrome unconditionally even when main queue empty")
	}
	if got := subs.inputEditor.Text(); got != "draft" {
		t.Errorf("Esc must not push discarded orchestrator bubble text into editor: got %q, want draft %q", got, "draft")
	}
}

func TestHandleEscapeChromeSteerAndLiveness(t *testing.T) {
	t.Run("Esc clears runtime steering and restores main queue only", testEscClearsRuntimeSteering)
	t.Run("Esc on finished runtime shows no stop flash", testEscFinishedRuntimeNoFlash)
	t.Run("repeated Esc while stopping flashes once", testEscRepeatedOnceFlash)
}

func testEscClearsRuntimeSteering(t *testing.T) {
	sc, term := newScenarioWithScriptedInput(t, 100, 30)
	rh, handles, release := setupSteeredBlockingRuntimeForEsc(t, sc)

	term.feed("\x1b[27u")
	term.feed("\x1b[27;1:3u")

	assertEscClearedSteeringQueues(t, sc, handles)
	assertEscStopFlashAndEngineAlive(t, sc, rh, release)
}

func setupSteeredBlockingRuntimeForEsc(t *testing.T, sc *uiScenario) (*blockingRunHandle, []*orchestrator.AgentHandle, func()) {
	t.Helper()
	releaseCh := make(chan struct{})
	var relOnce sync.Once
	release := func() { relOnce.Do(func() { close(releaseCh) }) }
	rh := newBlockingTestRuntime(t, func(_ context.Context) { <-releaseCh })
	t.Cleanup(release)
	t.Cleanup(rh.release)
	sc.app.subs.orchActive = orchestrator.NewActiveRuntime()
	sc.app.subs.orchActive.Set(rh.rt)

	handles := rh.handles()
	if len(handles) == 0 {
		t.Fatal("no live handles created")
	}
	rh.rt.SteerAll("queued orch steering")
	if !anyHandleSteeringQueued(handles) {
		t.Fatal("setup: SteerAll did not queue steering on any live handle")
	}
	sc.app.subs.agentMgr.SteeringQueue().Append("main item")
	sc.app.subs.steeringChrome.Add("main item")
	sc.app.subs.steeringChrome.Add("queued orch steering")
	return rh, handles, release
}

func anyHandleSteeringQueued(handles []*orchestrator.AgentHandle) bool {
	for _, h := range handles {
		if h.Steering.Len() > 0 {
			return true
		}
	}
	return false
}

func assertEscClearedSteeringQueues(t *testing.T, sc *uiScenario, handles []*orchestrator.AgentHandle) {
	t.Helper()
	if sc.app.subs.steeringChrome.HasPending() {
		t.Error("steeringChrome still has pending bubble after Esc")
	}
	if got := sc.editor.Text(); got != "main item" {
		t.Errorf("editor after Esc = %q, want %q", got, "main item")
	}
	for i, h := range handles {
		if h.Steering.Len() != 0 {
			t.Errorf("live handle %d steering queue not cleared by Esc (len=%d)", i, h.Steering.Len())
		}
	}
}

func assertEscStopFlashAndEngineAlive(t *testing.T, sc *uiScenario, rh *blockingRunHandle, release func()) {
	t.Helper()
	release()
	rh.release()
	select {
	case <-rh.rt.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("rt.Done() not closed within 2s after Kitty Esc")
	}
	if countOrchestrationStopFlashes(sc.chat) != 1 {
		t.Errorf("stop flash count = %d, want 1", countOrchestrationStopFlashes(sc.chat))
	}
	select {
	case <-sc.engine.Stopped():
		t.Fatal("engine.Stopped() closed by Esc — goa must stay alive")
	default:
	}
}

func testEscFinishedRuntimeNoFlash(t *testing.T) {
	sc, term := newScenarioWithScriptedInput(t, 100, 30)
	sc.app.subs.orchActive = orchestrator.NewActiveRuntime()
	rt := newFinishedTestRuntime(t)
	sc.app.subs.orchActive.Set(rt)

	term.feed("\x1b[27u")
	term.feed("\x1b[27;1:3u")

	if got := countOrchestrationStopFlashes(sc.chat); got != 0 {
		t.Errorf("Esc on finished runtime flashed stop message %d times, want 0", got)
	}
	select {
	case <-sc.engine.Stopped():
		t.Fatal("engine stopped on idle Esc")
	default:
	}
}

func testEscRepeatedOnceFlash(t *testing.T) {
	sc, _ := newScenarioWithScriptedInput(t, 100, 30)
	cancelSeen := make(chan struct{})
	var cancelOnce sync.Once
	releaseCh := make(chan struct{})
	var relOnce sync.Once
	release := func() { relOnce.Do(func() { close(releaseCh) }) }
	defer release()
	rh := newBlockingTestRuntime(t, func(_ context.Context) {
		cancelOnce.Do(func() { close(cancelSeen) })
		<-releaseCh
	})
	defer rh.release()
	sc.app.subs.orchActive = orchestrator.NewActiveRuntime()
	sc.app.subs.orchActive.Set(rh.rt)

	sc.app.handleEscape()
	select {
	case <-cancelSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("runtime did not observe first Esc cancel")
	}
	if got := countOrchestrationStopFlashes(sc.chat); got != 1 {
		t.Fatalf("first Esc flash count = %d, want 1", got)
	}

	// Second Esc while still stopping (rt.Done() still open, handle held on
	// releaseCh) must not re-flash.
	select {
	case <-rh.rt.Done():
		t.Fatal("rt.Done() closed while handle still blocked on releaseCh")
	default:
	}
	sc.app.handleEscape()
	if got := countOrchestrationStopFlashes(sc.chat); got != 1 {
		t.Errorf("second Esc while still stopping flashed again (count=%d, want 1)", got)
	}
}

type fakeDoneOrchSource struct {
	sub  chan orchestrator.Event
	done chan struct{}
}

func (s *fakeDoneOrchSource) Subscribe() <-chan orchestrator.Event { return s.sub }
func (s *fakeDoneOrchSource) Done() <-chan struct{}                { return s.done }

func TestForwarderAndStreamsFinishCleanup(t *testing.T) {
	t.Run("applySourceFinished plus prompt update clears title and spinner", testSourceFinishedClearsTitle)
	t.Run("drainOrchView consumes queued events before exiting on src.Done", testDrainOrchViewDrainsBeforeExit)
	t.Run("agentFinished clears idle spinner and late chunks never resurrect", testAgentFinishAndLateChunks)
}

func newOrchViewCleanupApp(t *testing.T) (*App, *tui.Editor) {
	t.Helper()
	subs := testSubsystems()
	inp := tui.NewEditor()
	subs.inputEditor = inp
	subs.agentView = orchpanel.NewMultiAgentView("orchestration")
	subs.agentStreams = newAgentStreamRegistry()
	subs.statusMsg.Clear()
	// updateOrchInputPrompt only shows a steer title for a live runtime; give
	// this live-run chrome test a real running (open Done()) runtime holder so
	// the pre-finish setup exercises the live path, then run_finished clears it.
	rt, _ := newSteerSubmitRuntime(t)
	subs.orchActive = orchestrator.NewActiveRuntime()
	subs.orchActive.Set(rt)
	return &App{subs: subs}, inp
}

func testSourceFinishedClearsTitle(t *testing.T) {
	a, inp := newOrchViewCleanupApp(t)
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvSourceStarted, Meta: map[string]string{"objective": "obj"}})
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: "exec-1", Role: "executor"})
	a.updateOrchInputPrompt()
	if inp.Title() != "steer all" {
		t.Fatalf("setup: expected steer all title, got %q", inp.Title())
	}
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentToolCall, AgentID: "exec-1", Role: "executor", Tool: "bash", ToolInput: "sleep 30"})
	if !strings.Contains(a.subs.statusMsg.Text(), "tool calling: bash") {
		t.Fatalf("setup: expected bash tool spinner, got %q", a.subs.statusMsg.Text())
	}

	a.applyOrchViewSourceEvent(orchestrator.Event{
		Type:    orchestrator.EventRunFinished,
		Payload: map[string]any{"ok": false, "cancelled": true},
	})
	// Trailing agent_stats emitted after run_finished must not re-show title.
	a.applyOrchViewSourceEvent(orchestrator.Event{
		Type:    orchestrator.EventAgentStats,
		Role:    "executor",
		AgentID: "exec-1",
		Payload: map[string]any{"tokens_in": 10, "tokens_out": 5},
	})

	if a.subs.statusMsg.IsVisible() || a.subs.statusMsg.Text() != "" {
		t.Errorf("status spinner still visible after source finished: %q", a.subs.statusMsg.Text())
	}
	if inp.Title() != "" {
		t.Errorf("editor title = %q after run cancelled, want empty (no lingering steer all)", inp.Title())
	}
}

func testDrainOrchViewDrainsBeforeExit(t *testing.T) {
	for i := 0; i < 25; i++ {
		a, inp := newOrchViewCleanupApp(t)
		src := &fakeDoneOrchSource{sub: make(chan orchestrator.Event, 64), done: make(chan struct{})}
		src.sub <- orchestrator.Event{Type: orchestrator.EventRunStarted, Payload: map[string]any{"objective": "obj"}}
		src.sub <- orchestrator.Event{Type: orchestrator.EventAgentStarted, Role: "executor", AgentID: "exec-1", Payload: map[string]any{}}
		src.sub <- orchestrator.Event{Type: orchestrator.EventAgentToolCall, Role: "executor", AgentID: "exec-1", Payload: map[string]any{"tool": "bash", "input": "sleep 30", "call_id": "c1"}}
		src.sub <- orchestrator.Event{Type: orchestrator.EventAgentFinished, Role: "executor", AgentID: "exec-1", Payload: map[string]any{"outcome": "cancelled"}}
		src.sub <- orchestrator.Event{Type: orchestrator.EventRunFinished, Payload: map[string]any{"ok": false, "cancelled": true}}
		// Simulate src.Done() closing after events were fanned out into the
		// never-closed Subscribe() channel buffer.
		close(src.done)
		appDone := make(chan struct{})

		finished := make(chan struct{})
		go func() {
			defer close(finished)
			a.drainOrchView(appDone, src)
		}()
		select {
		case <-finished:
		case <-time.After(2 * time.Second):
			close(appDone)
			t.Fatal("drainOrchView did not return after src.Done()")
		}

		if len(src.sub) != 0 || !a.subs.agentView.Finished() {
			t.Fatalf("iter %d: drainOrchView exited early on src.Done() leaving %d unread events (view finished=%v)",
				i, len(src.sub), a.subs.agentView.Finished())
		}
		if a.subs.statusMsg.IsVisible() || inp.Title() != "" {
			t.Fatalf("iter %d: post-drain spinner=%q title=%q, want both empty", i, a.subs.statusMsg.Text(), inp.Title())
		}
	}
}

func testAgentFinishAndLateChunks(t *testing.T) {
	a, inp := newOrchViewCleanupApp(t)
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: "exec-1", Role: "executor"})
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentToolCall, AgentID: "exec-1", Role: "executor", Tool: "bash", ToolInput: "sleep 30"})
	if a.subs.statusMsg.Text() == "" {
		t.Fatal("setup: spinner expected")
	}
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentFinished, AgentID: "exec-1", Role: "executor", Status: "cancelled"})
	if a.subs.statusMsg.IsVisible() {
		t.Errorf("status spinner still showing %q after agent_finished with no other active agents", a.subs.statusMsg.Text())
	}

	// Second agent never receives agent_finished (dropped by lossy fanout);
	// run finishes, then late chunks for that agent must not re-show spinner.
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: "exec-2", Role: "executor"})
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentToolCall, AgentID: "exec-2", Role: "executor", Tool: "bash", ToolInput: "sleep 30"})
	a.applyOrchViewSourceEvent(orchestrator.Event{Type: orchestrator.EventRunFinished, Payload: map[string]any{"ok": false, "cancelled": true}})

	a.applyOrchViewSourceEvent(orchestrator.Event{Type: orchestrator.EventAgentToolCall, AgentID: "exec-2", Role: "executor", Payload: map[string]any{"tool": "bash", "input": "sleep 30"}})
	a.applyOrchViewSourceEvent(orchestrator.Event{Type: orchestrator.EventAgentThinking, AgentID: "exec-2", Role: "executor", Payload: map[string]any{"text": "late"}})
	a.applyOrchViewSourceEvent(orchestrator.Event{Type: orchestrator.EventAgentMessage, AgentID: "exec-2", Role: "executor", Payload: map[string]any{"text": "late"}})

	if a.subs.statusMsg.IsVisible() {
		t.Errorf("late chunk resurrected spinner after run finished: %q", a.subs.statusMsg.Text())
	}
	if inp.Title() != "" {
		t.Errorf("late event resurrected editor title %q", inp.Title())
	}
}
