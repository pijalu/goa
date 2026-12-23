// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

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
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/tui"
)

const incidentObjective = "Review documentation to ensure correctness / ease to understand"

// incidentInputTerminal is a minimal tui.Terminal for driving a real tui.TUI engine's input
// callback with raw Kitty bytes.
type incidentInputTerminal struct {
	mu      sync.Mutex
	onInput func(string)
}

func (m *incidentInputTerminal) Start(onInput func(string), _ func()) {
	m.mu.Lock()
	m.onInput = onInput
	m.mu.Unlock()
}
func (m *incidentInputTerminal) Stop()                       {}
func (m *incidentInputTerminal) Write(p []byte) (int, error) { return len(p), nil }
func (m *incidentInputTerminal) WriteString(string)          {}
func (m *incidentInputTerminal) Size() (int, int)            { return 153, 45 }
func (m *incidentInputTerminal) SetRaw() (func(), error)     { return func() {}, nil }
func (m *incidentInputTerminal) HideCursor()                 {}
func (m *incidentInputTerminal) ShowCursor()                 {}
func (m *incidentInputTerminal) ClearScreen()                {}
func (m *incidentInputTerminal) SetTitle(string)             {}

func (m *incidentInputTerminal) feed(raw string) {
	m.mu.Lock()
	cb := m.onInput
	m.mu.Unlock()
	if cb == nil {
		return
	}
	sb := tui.NewStdinBuffer()
	for _, ev := range sb.Process([]byte(raw)) {
		cb(ev)
	}
}

func (m *incidentInputTerminal) typeText(s string) {
	for i := 0; i < len(s); i++ {
		m.feed(string([]byte{s[i]}))
	}
}

type incidentGoalPublisher struct {
	updates chan goal.GoalSnapshot
}

func (p *incidentGoalPublisher) Publish(snap *goal.GoalSnapshot, _ *goal.GoalChange) {
	if snap == nil {
		return
	}
	select {
	case p.updates <- *snap:
	default:
	}
}

type incidentHarness struct {
	t         *testing.T
	mode      *goal.GoalMode
	goalPath  string
	goalID    string
	rt        *orchestrator.Runtime
	pool      *orchestrator.BoundedAgentPool
	engine    *tui.TUI
	term      *incidentInputTerminal
	ed        *tui.Editor
	chrome    *tui.SteeringChrome
	status    *tui.StatusMsg
	pub       *incidentGoalPublisher
	execStart chan struct{}
	execOnce  sync.Once

	execH     *orchestrator.AgentHandle // written before close(execStart)
	coordRuns atomic.Int32
	escCalls  atomic.Int32
}

func newIncidentHarness(t *testing.T) *incidentHarness {
	t.Helper()
	inc := &incidentHarness{
		t:         t,
		pub:       &incidentGoalPublisher{updates: make(chan goal.GoalSnapshot, 64)},
		execStart: make(chan struct{}),
		term:      &incidentInputTerminal{},
		chrome:    tui.NewSteeringChrome(),
		status:    tui.NewStatusMsg(),
	}
	goalDir := filepath.Join(t.TempDir(), "goals")
	if err := os.MkdirAll(goalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	inc.goalPath = filepath.Join(goalDir, "goal-events.jsonl")
	inc.mode = goal.NewGoalMode(goal.NewFileEventStore(inc.goalPath), inc.pub, nil, nil)

	cfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "m"},
			"executor":     {Model: "m"},
		},
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: 8},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub"},
	}
	pool := orchestrator.NewBoundedAgentPool(cfg, func(role, model string, _ orchestrator.AcquireOptions) (*orchestrator.AgentHandle, error) {
		h := orchestrator.NewAgentHandle("", role, model)
		if role == "executor" {
			h.Run = inc.executorRun(h)
		} else {
			h.Run = inc.coordinatorRun(h)
		}
		return h, nil
	})
	inc.pool = pool
	rt, err := orchestrator.NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	inc.rt = rt
	t.Cleanup(func() { rt.Cancel(); inc.engine.Stop() })

	// Production binding path (commands.BindGoalToRuntime → real goalModeBinder).
	if err := BindGoalToRuntime(rt, inc.mode, incidentObjective, "honest.yak", ""); err != nil {
		t.Fatalf("BindGoalToRuntime: %v", err)
	}
	g := inc.mode.GetActiveGoal()
	if g == nil || g.Status != goal.GoalActive || g.ManagedBy != "orchestrator" {
		t.Fatalf("setup: expected active orchestrator-managed goal, got %+v", g)
	}
	inc.goalID = g.GoalID
	if _, ok := NewGoalBinder(inc.mode).(*goalModeBinder); !ok {
		t.Fatal("setup: NewGoalBinder did not construct real goalModeBinder")
	}

	inc.engine = tui.NewTUI(inc.term)
	if err := inc.engine.Start(); err != nil {
		t.Fatalf("engine.Start: %v", err)
	}
	inc.ed = tui.NewEditor()
	inc.ed.SetTUI(inc.engine)
	inc.engine.AddChild(inc.ed)
	inc.engine.SetFocus(inc.ed)
	inc.status.SetTUI(inc.engine)
	inc.ed.OnEscape = inc.hardStopEsc
	return inc
}

func (inc *incidentHarness) coordinatorRun(h *orchestrator.AgentHandle) func(context.Context, string) error {
	return func(ctx context.Context, _ string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if inc.coordRuns.Add(1) == 1 {
			h.Stats.AddUsage(20, 5, 0, 0)
			_, err := inc.rt.DelegateAsync(ctx, "executor", "Review documentation", orchestrator.AcquireOptions{})
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}
}

func (inc *incidentHarness) executorRun(h *orchestrator.AgentHandle) func(context.Context, string) error {
	return func(ctx context.Context, _ string) error {
		// Non-zero executor tokens accrued mid-turn (TokensIn=80, TokensOut=20).
		h.Stats.AddUsage(80, 20, 0, 0)
		inc.execH = h
		inc.rt.RecordAgentToolCall(h, "bash", "sleep 30", "bash-call-1", false)
		inc.execOnce.Do(func() { close(inc.execStart) })
		<-ctx.Done()
		return ctx.Err()
	}
}

// hardStopEsc mirrors App.handleEscape's orchestrator hard-stop contract at the
// command layer (App itself cannot be imported from package commands without
// an import cycle; full App.handleEscape is exercised in internal/app tests).
func (inc *incidentHarness) hardStopEsc() {
	inc.escCalls.Add(1)
	inc.rt.Cancel()
	inc.rt.ClearSteering()
	inc.chrome.Clear()
	inc.status.Clear()
	inc.ed.SetTitle("")
}

func waitChannelClosedWithTimeout(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
		t.Fatalf("timed out (2s) waiting for %s", what)
	}
}

func TestOrchestrateCancelGoalIncidentIntegration(t *testing.T) {
	t.Run("external pause incident cancel stays alive", runIncidentExternalPause)
	t.Run("external clear before Esc cancel stays alive", runIncidentExternalClear)
	t.Run("external replacement before Esc never touches unrelated goal", runIncidentExternalReplace)
	t.Run("active goal cancel finalization race 50 iterations", runIncidentActiveGoalRace50Iterations)
}

func runIncidentExternalPause(t *testing.T) {
	inc := newIncidentHarness(t)
	startIncidentRunAndSteer(t, inc)

	reason := "Paused after agent resume"
	if _, err := inc.mode.PauseGoal(goal.GoalReasonInput{Reason: &reason}, goal.GoalActorRuntime); err != nil {
		t.Fatalf("external PauseGoal: %v", err)
	}
	assertPausedWithResumeReason(t, inc)
	assertGoalEventsContain(t, inc.goalPath, "Paused after agent resume")

	finishIncidentEscCycle(t, inc, "pause", "")
}

func runIncidentExternalClear(t *testing.T) {
	inc := newIncidentHarness(t)
	startIncidentRunAndSteer(t, inc)
	if _, err := inc.mode.CancelGoal(goal.GoalActorRuntime); err != nil {
		t.Fatalf("external CancelGoal: %v", err)
	}
	finishIncidentEscCycle(t, inc, "clear", "")
}

func runIncidentExternalReplace(t *testing.T) {
	inc := newIncidentHarness(t)
	startIncidentRunAndSteer(t, inc)
	snap, err := inc.mode.CreateGoal(goal.CreateGoalInput{
		Objective: "unrelated user goal", Name: "other.goal", Replace: true,
	}, goal.GoalActorUser)
	if err != nil {
		t.Fatalf("external CreateGoal replace: %v", err)
	}
	finishIncidentEscCycle(t, inc, "replace", snap.GoalID)
}

func runIncidentActiveGoalRace50Iterations(t *testing.T) {
	for i := 0; i < 50; i++ {
		runActiveGoalCancelIteration(t, i)
	}
}

func runActiveGoalCancelIteration(t *testing.T, iter int) {
	inc := newIncidentHarness(t)
	sub := inc.rt.Subscribe()
	go func() { _ = inc.rt.Run(context.Background(), incidentObjective) }()
	waitChannelClosedWithTimeout(t, inc.execStart, "executor Run start (iteration)")
	waitCoordinatorDoneAndExecutorBashTool(t, sub)
	// Non-zero tokens on executor before cancel: emit live stats via delegate path
	// by letting cancel unwind call runDelegateTurnTracked's EventAgentStats.
	inc.rt.Cancel()
	waitChannelClosedWithTimeout(t, inc.rt.Done(), fmt.Sprintf("rt.Done() iteration %d", iter))
	evs := drainRuntimeBusEvents(inc.rt)
	sum := summarizeIncidentEvents(evs, inc.execH.ID)
	if sum.execCancelled != 1 || sum.execWrong != 0 || !sum.runCancelled {
		t.Fatalf("iteration %d: bad cancel outcomes: %+v", iter, sum)
	}
	if g := inc.mode.GetGoal().Goal; g != nil {
		t.Fatalf("iteration %d: goal not cleared once cleanly: %+v", iter, g)
	}
	if total, _ := inc.pool.Counts(); total != 0 {
		t.Fatalf("iteration %d: pool not drained: total=%d", iter, total)
	}
	inc.engine.Stop()
}

func startIncidentRunAndSteer(t *testing.T, inc *incidentHarness) {
	t.Helper()
	sub := inc.rt.Subscribe()
	go func() { _ = inc.rt.Run(context.Background(), incidentObjective) }()
	waitChannelClosedWithTimeout(t, inc.execStart, "executor Run start (non-zero tokens + bash tool call)")
	waitCoordinatorDoneAndExecutorBashTool(t, sub)

	// Queue steering in runtime AND on the steering bubble chrome (exact screenshot).
	rt := inc.rt
	rt.SteerAll("focus on the website hosted on github")
	inc.chrome.Add("focus on the website hosted on github")
	inc.ed.SetTitle("steer all")
	inc.status.Show("executor tool calling: bash")

	if inc.execH == nil || inc.execH.Steering.Len() == 0 {
		t.Fatal("setup: SteerAll must enqueue steering on live executor handle")
	}
	if len(inc.chrome.Render(153)) == 0 || !inc.chrome.HasPending() {
		t.Fatal("setup: steering bubble chrome must render before Esc")
	}
	if inc.ed.Title() != "steer all" || !inc.status.IsVisible() {
		t.Fatal("setup: steer all title and executor spinner must be present before Esc")
	}
	select {
	case <-rt.Done():
		t.Fatal("setup: runtime finished before Esc")
	default:
	}
}

type incidentPreEscProgress struct {
	sawCoordDone bool
	sawBash      bool
}

func (p *incidentPreEscProgress) done() bool {
	return p.sawCoordDone && p.sawBash
}

func (p *incidentPreEscProgress) observe(ev orchestrator.Event) {
	if ev.Type == orchestrator.EventAgentFinished && ev.Role == "orchestrator" {
		p.sawCoordDone = true
	}
	if incidentIsExecBashToolCall(ev) {
		p.sawBash = true
	}
}

func incidentIsExecBashToolCall(ev orchestrator.Event) bool {
	if ev.Type != orchestrator.EventAgentToolCall || ev.Role != "executor" {
		return false
	}
	tool, _ := ev.Payload["tool"].(string)
	return tool == "bash"
}

func waitCoordinatorDoneAndExecutorBashTool(t *testing.T, sub <-chan orchestrator.Event) {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	var prog incidentPreEscProgress
	for !prog.done() {
		select {
		case ev := <-sub:
			prog.observe(ev)
		case <-timer.C:
			t.Fatalf("timed out waiting for pre-Esc events (coordDone=%v bash=%v)", prog.sawCoordDone, prog.sawBash)
		}
	}
}

func assertPausedWithResumeReason(t *testing.T, inc *incidentHarness) {
	t.Helper()
	g := inc.mode.GetGoal().Goal
	if g == nil || g.Status != goal.GoalPaused || g.GoalID != inc.goalID {
		t.Fatalf("expected paused bound goal %s, got %+v", inc.goalID, g)
	}
	if g.TerminalReason == nil || *g.TerminalReason != "Paused after agent resume" {
		t.Fatalf("expected pause reason 'Paused after agent resume', got %+v", g.TerminalReason)
	}
	if inc.mode.GetActiveGoal() != nil {
		t.Fatal("GetActiveGoal should be nil while goal paused")
	}
}

func assertGoalEventsContain(t *testing.T, path, substr string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read goal-events.jsonl: %v", err)
	}
	if !strings.Contains(string(b), substr) {
		t.Fatalf("goal-events.jsonl missing %q:\n%s", substr, b)
	}
}

func finishIncidentEscCycle(t *testing.T, inc *incidentHarness, changeMode, otherGoalID string) {
	t.Helper()
	inc.term.feed("\x1b[27u")     // Kitty Esc press
	inc.term.feed("\x1b[27;1:3u") // Kitty Esc release (must be ignored)

	if got := inc.escCalls.Load(); got != 1 {
		t.Fatalf("Kitty Esc press+release triggered OnEscape %d times, want exactly 1", got)
	}
	waitChannelClosedWithTimeout(t, inc.rt.Done(), "rt.Done() after Esc cancel")
	runsAtDone := inc.coordRuns.Load()

	// engine.Stopped() must NOT close across the 300ms post-cancel settle window.
	timer := time.NewTimer(300 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-inc.engine.Stopped():
		t.Fatal("engine.Stopped() closed during 300ms post-cancel window — goa exited!")
	case <-timer.C:
	}

	assertIncidentChromeCleared(t, inc)
	assertIncidentEditorAlive(t, inc)
	evs := drainRuntimeBusEvents(inc.rt)
	assertIncidentCancelledEvents(t, evs, inc.execH.ID)
	assertIncidentRuntimeSettled(t, inc, evs, runsAtDone)
	assertIncidentGoalOutcome(t, inc, changeMode, otherGoalID)
}

func assertIncidentChromeCleared(t *testing.T, inc *incidentHarness) {
	t.Helper()
	if inc.chrome.HasPending() || len(inc.chrome.Render(153)) != 0 {
		t.Error("steeringChrome bubble still rendered after Esc cancel")
	}
	if inc.ed.Title() != "" {
		t.Errorf("editor title = %q after Esc cancel, want empty", inc.ed.Title())
	}
	if inc.status.IsVisible() || inc.status.Text() != "" {
		t.Errorf("status spinner still visible after Esc cancel: %q", inc.status.Text())
	}
	if inc.execH != nil && inc.execH.Steering.Len() != 0 {
		t.Errorf("executor handle steering queue len = %d after Esc, want 0 (ClearSteering)", inc.execH.Steering.Len())
	}
}

func assertIncidentEditorAlive(t *testing.T, inc *incidentHarness) {
	t.Helper()
	submitted := make(chan string, 1)
	inc.ed.SetOnSubmit(func(s string) { submitted <- s })
	inc.term.typeText("after esc")
	if got := inc.ed.Text(); got != "after esc" {
		t.Fatalf("editor text after typing post-Esc = %q, want %q", got, "after esc")
	}
	inc.term.feed("\r")
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case got := <-submitted:
		if got != "after esc" {
			t.Errorf("OnSubmit payload = %q, want %q", got, "after esc")
		}
	case <-timer.C:
		t.Fatal("OnSubmit did not fire after typing post-Esc")
	}
}

func drainRuntimeBusEvents(rt *orchestrator.Runtime) []orchestrator.Event {
	var out []orchestrator.Event
	for ev := range rt.Events() {
		out = append(out, ev)
	}
	return out
}

type incidentEventSummary struct {
	runFinished     int
	runCancelled    bool
	execFinished    int
	execCancelled   int
	execWrong       int
	execNonZeroStat bool
	execBashTool    bool
}

func (s *incidentEventSummary) addRunFinished(ev orchestrator.Event) {
	s.runFinished++
	okFlag, _ := ev.Payload["ok"].(bool)
	cFlag, _ := ev.Payload["cancelled"].(bool)
	if cFlag && !okFlag {
		s.runCancelled = true
	}
}

func (s *incidentEventSummary) addAgentFinished(ev orchestrator.Event, execID string) {
	if ev.AgentID != execID && ev.Role != "executor" {
		return
	}
	s.execFinished++
	outcome, _ := ev.Payload["outcome"].(string)
	if outcome == "cancelled" {
		s.execCancelled++
	} else {
		s.execWrong++
	}
}

func incidentTokenCount(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	default:
		return 0
	}
}

func (s *incidentEventSummary) addAgentStats(ev orchestrator.Event) {
	if ev.Role != "executor" {
		return
	}
	inTok := incidentTokenCount(ev.Payload["tokens_in"])
	outTok := incidentTokenCount(ev.Payload["tokens_out"])
	if inTok+outTok > 0 {
		s.execNonZeroStat = true
	}
}

func (s *incidentEventSummary) addEvent(ev orchestrator.Event, execID string) {
	switch ev.Type {
	case orchestrator.EventRunFinished:
		s.addRunFinished(ev)
	case orchestrator.EventAgentFinished:
		s.addAgentFinished(ev, execID)
	case orchestrator.EventAgentStats:
		s.addAgentStats(ev)
	case orchestrator.EventAgentToolCall:
		if incidentIsExecBashToolCall(ev) {
			s.execBashTool = true
		}
	}
}

func summarizeIncidentEvents(evs []orchestrator.Event, execID string) incidentEventSummary {
	var s incidentEventSummary
	for _, ev := range evs {
		s.addEvent(ev, execID)
	}
	return s
}

func assertIncidentCancelledEvents(t *testing.T, evs []orchestrator.Event, execID string) {
	t.Helper()
	sum := summarizeIncidentEvents(evs, execID)
	if sum.runFinished != 1 || !sum.runCancelled {
		t.Errorf("run_finished count=%d cancelled=%v, want count=1 cancelled:true, ok:false", sum.runFinished, sum.runCancelled)
	}
	if sum.execFinished != 1 || sum.execCancelled != 1 || sum.execWrong != 0 {
		t.Errorf("executor agent_finished total=%d cancelled=%d wrong=%d, want exactly 1 cancelled", sum.execFinished, sum.execCancelled, sum.execWrong)
	}
	if !sum.execNonZeroStat {
		t.Error("missing non-zero executor agent_stats (tokens_in+tokens_out > 0) on cancel path")
	}
	if !sum.execBashTool {
		t.Error("missing executor EventAgentToolCall for bash")
	}
}

func assertIncidentRuntimeSettled(t *testing.T, inc *incidentHarness, evs []orchestrator.Event, runsAtDone int32) {
	t.Helper()
	// Steering wake semantics: SteerAll before Esc now wakes delegation wait and
	// may run one pre-cancel steered coordinator turn (delivering the steering
	// instead of starving it until run end). The hard-stop invariant is:
	// (1) bounded turn count (initial delegate turn + at most one steer-wake turn),
	// (2) zero new coordinator turns after cancellation/Done(), and
	// (3) clean terminal outcomes only (never crashed / never after run_finished).
	if now := inc.coordRuns.Load(); now != runsAtDone {
		t.Errorf("coordinator started %d turns AFTER cancellation (runsAtDone=%d, now=%d)", now-runsAtDone, runsAtDone, now)
	}
	if runsAtDone < 1 || runsAtDone > 2 {
		t.Errorf("coordinator Run called %d times up to Done, want 1 (initial turn) or at most 2 (+SteerAll steer turn)", runsAtDone)
	}
	assertIncidentCoordinatorFinishesClean(t, evs)
	if total, _ := inc.pool.Counts(); total != 0 || len(inc.pool.Live()) != 0 {
		t.Errorf("pool not drained: total=%d live=%d", total, len(inc.pool.Live()))
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := inc.rt.WaitForDelegationsContext(ctx); err != nil {
		t.Errorf("WaitForDelegationsContext did not return cleanly (leaked pending?): %v", err)
	}
	for _, role := range []string{"executor", "orchestrator"} {
		if msg := inc.rt.MessageFor(role); strings.Contains(msg, "DELEGATION FAILED") {
			t.Errorf("role %s recorded DELEGATION FAILED on cancel: %q", role, msg)
		}
	}
}

func assertIncidentCoordinatorFinishesClean(t *testing.T, evs []orchestrator.Event) {
	t.Helper()
	runFinishedIdx := -1
	coordFinishes := 0
	for i, ev := range evs {
		if ev.Type == orchestrator.EventRunFinished {
			runFinishedIdx = i
		}
		if ev.Type != orchestrator.EventAgentFinished || ev.Role != "orchestrator" {
			continue
		}
		coordFinishes++
		outcome, _ := ev.Payload["outcome"].(string)
		if outcome != "ok" && outcome != "cancelled" {
			t.Errorf("coordinator agent_finished outcome = %q, want ok or cancelled (never crashed/blocked)", outcome)
		}
		if runFinishedIdx >= 0 && i > runFinishedIdx {
			t.Errorf("coordinator agent_finished emitted AFTER run_finished (idx=%d > %d)", i, runFinishedIdx)
		}
	}
	if coordFinishes < 1 || coordFinishes > 2 {
		t.Errorf("coordinator agent_finished count = %d, want 1 or 2 (one per started turn, none lost)", coordFinishes)
	}
}

func assertIncidentGoalOutcome(t *testing.T, inc *incidentHarness, changeMode, otherGoalID string) {
	t.Helper()
	switch changeMode {
	case "pause":
		// Managed goal: finalizeGoal Block → Delete → CancelGoalByID clears it
		// (even though externally paused), never resurrecting it as active.
		if g := inc.mode.GetGoal().Goal; g != nil {
			t.Errorf("managed goal should be cleared after cancel abort finalization, got %+v", g)
		}
	case "clear":
		if inc.mode.GetGoal().Goal != nil {
			t.Errorf("externally cleared goal resurrected after cancel: %+v", inc.mode.GetGoal().Goal)
		}
	case "replace":
		active := inc.mode.GetActiveGoal()
		if active == nil || active.GoalID != otherGoalID {
			t.Errorf("unrelated replacement goal touched by orchestrator cancel: got %+v, want goalB %s active", active, otherGoalID)
		}
	}
}
