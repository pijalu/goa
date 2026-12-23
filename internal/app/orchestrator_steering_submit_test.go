// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/tui"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

type steerSubmitFixture struct {
	app    *App
	sc     *uiScenario
	rt     *orchestrator.Runtime
	pool   *orchestrator.BoundedAgentPool
	orchH  *orchestrator.AgentHandle
	execH  *orchestrator.AgentHandle
	active *orchestrator.ActiveRuntime
	view   *orchpanel.MultiAgentView
}

func newSteerSubmitRuntime(t *testing.T) (*orchestrator.Runtime, *orchestrator.BoundedAgentPool) {
	t.Helper()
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
		h.Run = func(_ context.Context, _ string) error { return nil }
		return h, nil
	})
	rt, err := orchestrator.NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	return rt, pool
}

func mustAcquireSteerHandle(t *testing.T, pool *orchestrator.BoundedAgentPool, role string) *orchestrator.AgentHandle {
	t.Helper()
	h, err := pool.Acquire(context.Background(), role, orchestrator.AcquireOptions{})
	if err != nil {
		t.Fatalf("pool.Acquire(%q): %v", role, err)
	}
	t.Cleanup(func() { pool.Release(h) })
	return h
}

func newSteerViewWithAgents(handles ...*orchestrator.AgentHandle) *orchpanel.MultiAgentView {
	v := orchpanel.NewMultiAgentView("orchestration")
	v.ApplyEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvSourceStarted, Meta: map[string]string{"objective": "obj"}})
	for _, h := range handles {
		v.ApplyEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: h.ID, Role: h.Role})
	}
	return v
}

func newSteerSubmitFixture(t *testing.T) *steerSubmitFixture {
	t.Helper()
	sc := newUIScenario(t, 120, 40)
	subs := sc.app.subs
	subs.inputEditor = sc.editor
	subs.projectDir = t.TempDir()
	subs.goalManager = newTestGoalManager()

	rt, pool := newSteerSubmitRuntime(t)
	orchH := mustAcquireSteerHandle(t, pool, "orchestrator")
	execH := mustAcquireSteerHandle(t, pool, "executor")
	active := orchestrator.NewActiveRuntime()
	active.Set(rt)
	subs.orchActive = active
	view := newSteerViewWithAgents(orchH, execH)
	subs.agentView = view

	return &steerSubmitFixture{
		app: sc.app, sc: sc, rt: rt, pool: pool,
		orchH: orchH, execH: execH, active: active, view: view,
	}
}

func handleSteeringLen(h *orchestrator.AgentHandle) int {
	if h == nil || h.Steering == nil {
		return 0
	}
	return h.Steering.Len()
}

func drainHandleSteering(h *orchestrator.AgentHandle) []string {
	if h == nil || h.Steering == nil {
		return nil
	}
	return h.Steering.Flush()
}

func installMainCaptureAgent(t *testing.T, subs *subsystems) (*goalSteeringCaptureProvider, <-chan struct{}) {
	t.Helper()
	p := &goalSteeringCaptureProvider{api: goalSteeringAPI("steer-post-run-main")}
	firstStream := make(chan struct{})
	p.onFirstStream = func() { close(firstStream) }
	provider.RegisterApiProvider(p)
	model := goalSteeringModel(p.api)
	am := core.NewAgentManager(subs.cfg, nil, nil, nil, subs.events, t.TempDir())
	if _, err := am.StartSession(model, provider.StreamOptions{}, "sys", nil, subs.cfg); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	subs.agentMgr = am
	return p, firstStream
}

// --- maybeSteerOrchestrator verbatim typed delivery ---

func testSteerOrchBroadcastVerbatim(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	text := "focus on website, message=ignore docs, objective=bad = value"
	fx.view.SetSteerTarget("all")

	got := fx.app.maybeSteerOrchestrator(fx.sc.engine, fx.sc.chat, text)
	if !got {
		t.Fatal("maybeSteerOrchestrator returned false for live run, want true")
	}
	for _, tc := range []struct {
		name string
		h    *orchestrator.AgentHandle
	}{{"orchestrator", fx.orchH}, {"executor", fx.execH}} {
		q := drainHandleSteering(tc.h)
		if len(q) != 1 || q[0] != text {
			t.Errorf("%s steering queue = %q, want exact [%q]", tc.name, q, text)
		}
	}
	msgs := fx.app.subs.steeringChrome.Messages()
	if len(msgs) != 1 || msgs[0] != text {
		t.Errorf("steeringChrome.Messages() = %q, want one bubble [%q]", msgs, text)
	}
}

func testSteerOrchSpecialistNotHijackedByIDText(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	text := "focus on api, id=orchestrator-1, message=wrong, id2=x=y, objective=z"
	fx.view.SetSteerTarget(fx.execH.ID)

	got := fx.app.maybeSteerOrchestrator(fx.sc.engine, fx.sc.chat, text)
	if !got {
		t.Fatal("maybeSteerOrchestrator returned false for live specialist target, want true")
	}
	q := drainHandleSteering(fx.execH)
	if len(q) != 1 || q[0] != text {
		t.Errorf("specialist steering queue = %q, want exact [%q]", q, text)
	}
	if orchQ := drainHandleSteering(fx.orchH); len(orchQ) != 0 {
		t.Errorf("orchestrator handle received hijacked steering %q, want none", orchQ)
	}
	msgs := fx.app.subs.steeringChrome.Messages()
	if len(msgs) != 1 || msgs[0] != text {
		t.Errorf("steeringChrome.Messages() = %q, want one bubble [%q]", msgs, text)
	}
}

func testSteerOrchCoordinatorAgentIDTarget(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	text := "coordinate carefully, keep commas = fine"
	fx.view.SetSteerTarget(fx.orchH.ID)

	got := fx.app.maybeSteerOrchestrator(fx.sc.engine, fx.sc.chat, text)
	if !got {
		t.Fatal("maybeSteerOrchestrator returned false for orchestrator-1 target, want true")
	}
	q := drainHandleSteering(fx.orchH)
	if len(q) != 1 || q[0] != text {
		t.Errorf("coordinator steering queue = %q, want exact [%q]", q, text)
	}
	if exQ := drainHandleSteering(fx.execH); len(exQ) != 0 {
		t.Errorf("specialist received coordinator-targeted steering %q", exQ)
	}
	msgs := fx.app.subs.steeringChrome.Messages()
	if len(msgs) != 1 || msgs[0] != text {
		t.Errorf("steeringChrome.Messages() = %q, want one bubble [%q]", msgs, text)
	}
}

func testSteerOrchBubbleMatchesDrainedTrim(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	text := "  focus on ui, message=literal = 1  "
	want := strings.TrimSpace(text)

	got := fx.app.maybeSteerOrchestrator(fx.sc.engine, fx.sc.chat, text)
	if !got {
		t.Fatal("maybeSteerOrchestrator returned false, want true")
	}
	// Mid-turn SteeringSource drain trims text before emitting steering_drained;
	// bubble and queued text must match that exact string so RemoveMatching clears it.
	q := drainHandleSteering(fx.execH)
	if len(q) != 1 || q[0] != want {
		t.Errorf("handle steering queue = %q, want [%q]", q, want)
	}
	msgs := fx.app.subs.steeringChrome.Messages()
	if len(msgs) != 1 || msgs[0] != want {
		t.Errorf("steeringChrome.Messages() = %q, want [%q] (matching drained text)", msgs, want)
	}
}

func TestMaybeSteerOrchestrator_VerbatimTypedDelivery(t *testing.T) {
	t.Run("broadcast preserves commas and key=value text", testSteerOrchBroadcastVerbatim)
	t.Run("specialist target not hijacked by id= in text", testSteerOrchSpecialistNotHijackedByIDText)
	t.Run("orchestrator-1 picker target steers coordinator only", testSteerOrchCoordinatorAgentIDTarget)
	t.Run("bubble text matches drained text trimming", testSteerOrchBubbleMatchesDrainedTrim)
}

// --- Live-run gate & post-run non-swallowing ---

func testSteerOrchNilRuntimeReturnsFalse(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	fx.active.Set(nil)
	fx.sc.editor.SetTitle("steer all")

	got := fx.app.maybeSteerOrchestrator(fx.sc.engine, fx.sc.chat, "hello, world")
	if got {
		t.Error("maybeSteerOrchestrator returned true with nil rt in holder, want false")
	}
	if fx.app.subs.steeringChrome.HasPending() {
		t.Error("bubble added for non-live run with nil rt")
	}
	if gotTitle := fx.sc.editor.Title(); gotTitle != "" {
		t.Errorf("editor title = %q after nil-rt steer attempt, want empty reset", gotTitle)
	}
}

func testSteerOrchClosedRuntimeReturnsFalse(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	finishedRt := newFinishedTestRuntime(t)
	fx.active.Set(finishedRt) // holder still points at finished rt while view still Active() && !Finished()
	fx.sc.editor.SetTitle("steer all")

	got := fx.app.maybeSteerOrchestrator(fx.sc.engine, fx.sc.chat, "still here, keep this")
	if got {
		t.Error("maybeSteerOrchestrator returned true with closed Done(), want false")
	}
	if fx.app.subs.steeringChrome.HasPending() {
		t.Error("bubble added for finished runtime")
	}
	if gotTitle := fx.sc.editor.Title(); gotTitle != "" {
		t.Errorf("editor title = %q for finished rt, want empty", gotTitle)
	}
	if n := handleSteeringLen(fx.orchH) + handleSteeringLen(fx.execH); n != 0 {
		t.Errorf("handles received %d steering items for finished rt, want 0", n)
	}
}

func testSteerOrchFinishedViewReturnsFalse(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	fx.view.ApplyEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvSourceFinished, Status: "ok"})
	if !fx.view.Active() || !fx.view.Finished() {
		t.Fatalf("test setup: want Active() && Finished(), got Active=%v Finished=%v", fx.view.Active(), fx.view.Finished())
	}
	fx.sc.editor.SetTitle("steer all")

	got := fx.app.maybeSteerOrchestrator(fx.sc.engine, fx.sc.chat, "after finish, prompt")
	if got {
		t.Error("maybeSteerOrchestrator returned true with Finished() view, want false")
	}
	if fx.app.subs.steeringChrome.HasPending() {
		t.Error("bubble added for Finished() view")
	}
	if gotTitle := fx.sc.editor.Title(); gotTitle != "" {
		t.Errorf("editor title = %q for Finished() view, want empty", gotTitle)
	}
}

func testSteerOrchInactiveOrNilViewReturnsFalse(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	fx.sc.editor.SetTitle("steer all")
	fx.app.subs.agentView = orchpanel.NewMultiAgentView("orchestration") // no tabs -> !Active()
	if fx.app.maybeSteerOrchestrator(fx.sc.engine, fx.sc.chat, "hi") {
		t.Error("returned true for inactive view")
	}
	fx.app.subs.agentView = nil
	if fx.app.maybeSteerOrchestrator(fx.sc.engine, fx.sc.chat, "hi") {
		t.Error("returned true for nil view")
	}
	if fx.app.subs.steeringChrome.HasPending() {
		t.Error("bubble added for nil/inactive view")
	}
}

func submitPostRunAndAwaitMain(t *testing.T, fx *steerSubmitFixture) (string, bool) {
	t.Helper()
	prov, firstStream := installMainCaptureAgent(t, fx.app.subs)
	fx.sc.editor.SetTitle("steer all")
	submit := fx.app.makeSubmitHandler(fx.sc.engine, fx.sc.chat)
	submit("normal follow-up prompt, message=keep")

	select {
	case <-firstStream:
	case <-time.After(2 * time.Second):
		t.Fatal("main model never received post-run prompt (swallowed)")
	}
	return prov.lastRequestLastUserText(), fx.app.subs.steeringChrome.HasPending()
}

func testPostRunSubmitFinishedRtReachesMain(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	finishedRt := newFinishedTestRuntime(t)
	fx.active.Set(finishedRt) // holder not yet cleared, Done() closed, view attached Active() && !Finished()

	gotText, hasBubble := submitPostRunAndAwaitMain(t, fx)
	if gotText != "normal follow-up prompt, message=keep" {
		t.Errorf("main model last user text = %q, want exact post-run prompt", gotText)
	}
	if hasBubble {
		t.Error("steering bubble shown for post-run normal prompt")
	}
	if gotTitle := fx.sc.editor.Title(); gotTitle != "" {
		t.Errorf("editor title after post-run submit = %q, want empty (no steer divider)", gotTitle)
	}
}

func testPostRunSubmitClearedHolderReachesMain(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	finishedRt := newFinishedTestRuntime(t)
	fx.active.Set(finishedRt)
	fx.active.Clear(finishedRt) // holder cleared (Get() nil), view still attached Active()

	gotText, hasBubble := submitPostRunAndAwaitMain(t, fx)
	if gotText != "normal follow-up prompt, message=keep" {
		t.Errorf("main model last user text = %q, want exact post-run prompt", gotText)
	}
	if hasBubble {
		t.Error("steering bubble shown for post-run normal prompt after Clear")
	}
	if gotTitle := fx.sc.editor.Title(); gotTitle != "" {
		t.Errorf("editor title after post-run submit = %q, want empty", gotTitle)
	}
}

func TestMaybeSteerOrchestrator_LiveRunGate(t *testing.T) {
	t.Run("nil runtime in holder returns false and resets prompt", testSteerOrchNilRuntimeReturnsFalse)
	t.Run("closed Done runtime with attached view returns false", testSteerOrchClosedRuntimeReturnsFalse)
	t.Run("Finished view with live runtime returns false", testSteerOrchFinishedViewReturnsFalse)
	t.Run("inactive or nil view returns false", testSteerOrchInactiveOrNilViewReturnsFalse)
	t.Run("post-run prompt with commas reaches main model (Done closed)", testPostRunSubmitFinishedRtReachesMain)
	t.Run("post-run prompt with commas reaches main model (holder cleared)", testPostRunSubmitClearedHolderReachesMain)
}

// --- Failure path ---

func testSteerOrchFailureRestoresEditorAndFlashes(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	fx.view.SetSteerTarget("missing-agent-9")
	text := "keep my exact text, message=untouched id=missing-agent-9"
	fx.sc.editor.SetText("")

	got := fx.app.maybeSteerOrchestrator(fx.sc.engine, fx.sc.chat, text)
	if !got {
		t.Error("failed steer must return true (explicit failed steer consumed, not sent to main agent)")
	}
	if gotText := fx.sc.editor.Text(); gotText != text {
		t.Errorf("editor text after failed steer = %q, want restored %q", gotText, text)
	}
	if fx.app.subs.steeringChrome.HasPending() {
		t.Errorf("bubble must NOT be added on failed steer; Messages()=%q", fx.app.subs.steeringChrome.Messages())
	}
	wantErr := `no live agent with id "missing-agent-9"`
	if !chatContainsText(fx.sc.chat, wantErr) {
		t.Errorf("chat missing error flash %q; snapshot has:\n%s", wantErr, chatSnapshotText(fx.sc.chat))
	}
	if n := handleSteeringLen(fx.orchH) + handleSteeringLen(fx.execH); n != 0 {
		t.Errorf("handles received %d items on failed steer, want 0", n)
	}
}

func chatSnapshotText(chat *tui.ChatViewport) string {
	var b strings.Builder
	for _, m := range chat.Conversation.Snapshot() {
		b.WriteString(m.Text)
		b.WriteByte('\n')
	}
	return b.String()
}

func testSteerOrchCoordinatorUnavailableError(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	// Loop is not active (Run never started) and coordinator handle released -> SteerOrchestrator false.
	fx.pool.Release(fx.orchH)
	fx.view.SetSteerTarget("orchestrator")
	text := "please re-plan, now"

	got := fx.app.maybeSteerOrchestrator(fx.sc.engine, fx.sc.chat, text)
	if !got {
		t.Error("returned false for failed coordinator steer on live rt, want true")
	}
	if fx.app.subs.steeringChrome.HasPending() {
		t.Error("bubble added when coordinator steering failed")
	}
	if gotText := fx.sc.editor.Text(); gotText != text {
		t.Errorf("editor text = %q, want restored %q", gotText, text)
	}
	if !chatContainsText(fx.sc.chat, "no orchestrator agent is live right now") {
		t.Errorf("missing coordinator error flash; chat:\n%s", chatSnapshotText(fx.sc.chat))
	}
}

func TestMaybeSteerOrchestrator_FailureHandling(t *testing.T) {
	t.Run("unknown specialist restores text, flashes error, adds no bubble", testSteerOrchFailureRestoresEditorAndFlashes)
	t.Run("unavailable coordinator restores text, flashes error, adds no bubble", testSteerOrchCoordinatorUnavailableError)
}

// --- updateOrchInputPrompt live-run gate ---

func testPromptGateLiveRunShowsSteerTitle(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	fx.sc.editor.SetTitle("")
	fx.app.updateOrchInputPrompt()
	if got := fx.sc.editor.Title(); got != "steer all" {
		t.Errorf("live default prompt = %q, want 'steer all'", got)
	}
	fx.view.SetSteerTarget(fx.execH.ID)
	fx.app.updateOrchInputPrompt()
	if got := fx.sc.editor.Title(); got != "steer executor" {
		t.Errorf("live specialist prompt = %q, want 'steer executor'", got)
	}
}

func testPromptGateNilHolderClearsTitle(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	fx.app.subs.orchActive = nil
	fx.sc.editor.SetTitle("steer all")
	fx.app.updateOrchInputPrompt()
	if got := fx.sc.editor.Title(); got != "" {
		t.Errorf("nil holder title = %q, want empty", got)
	}
}

func testPromptGateNilRuntimeClearsTitle(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	fx.active.Set(nil)
	fx.sc.editor.SetTitle("steer all")
	fx.app.updateOrchInputPrompt()
	if got := fx.sc.editor.Title(); got != "" {
		t.Errorf("nil rt title = %q, want empty", got)
	}
}

func testPromptGateClosedDoneClearsTitle(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	fx.active.Set(newFinishedTestRuntime(t))
	fx.sc.editor.SetTitle("steer all")
	fx.app.updateOrchInputPrompt()
	if got := fx.sc.editor.Title(); got != "" {
		t.Errorf("closed Done() rt title = %q, want empty even while view !Finished()", got)
	}
}

func testPromptGateFinishedViewClearsTitle(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	fx.view.ApplyEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvSourceFinished, Status: "ok"})
	fx.sc.editor.SetTitle("steer all")
	fx.app.updateOrchInputPrompt()
	if got := fx.sc.editor.Title(); got != "" {
		t.Errorf("Finished() view title = %q, want empty", got)
	}
}

func testPromptGatePendingMainInputPreserved(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	fx.sc.app.pendingInput = &inputRequest{}
	fx.sc.editor.SetTitle("goal objective")
	fx.app.updateOrchInputPrompt()
	if got := fx.sc.editor.Title(); got != "goal objective" {
		t.Errorf("pendingInput title = %q, want preserved 'goal objective'", got)
	}
}

func TestUpdateOrchInputPrompt_LiveRunGate(t *testing.T) {
	t.Run("live run shows steer prompt", testPromptGateLiveRunShowsSteerTitle)
	t.Run("nil holder clears title", testPromptGateNilHolderClearsTitle)
	t.Run("nil runtime clears title", testPromptGateNilRuntimeClearsTitle)
	t.Run("closed Done clears title even when view not finished", testPromptGateClosedDoneClearsTitle)
	t.Run("Finished view clears title", testPromptGateFinishedViewClearsTitle)
	t.Run("pending main input title preserved", testPromptGatePendingMainInputPreserved)
}

// --- Esc / Alt+E contract with live orchestrator queues ---

func testAltEOrchestratorBubbleContractIntact(t *testing.T) {
	fx := newSteerSubmitFixture(t)
	sq := core.NewSteeringQueue()
	sq.Append("main queued steer")
	am := core.NewAgentManager(&config.Config{}, nil, nil, nil, fx.app.subs.events, t.TempDir())
	am.SetSteeringQueue(sq)
	fx.app.subs.agentMgr = am

	fx.app.subs.steeringChrome.Add("orch bubble steer")
	fx.sc.editor.SetText("existing draft")

	fx.app.handleEditSteering(fx.sc.engine, fx.sc.chat)

	gotText := fx.sc.editor.Text()
	for _, want := range []string{"existing draft", "main queued steer", "orch bubble steer"} {
		if !strings.Contains(gotText, want) {
			t.Errorf("Alt+E restored editor text %q missing %q", gotText, want)
		}
	}
	if fx.app.subs.steeringChrome.HasPending() {
		t.Error("Alt+E did not clear steeringChrome")
	}
	if sq.Len() != 0 {
		t.Errorf("Alt+E left %d items in main steering queue, want 0", sq.Len())
	}
	if !orchRuntimeRunning(fx.rt) {
		t.Error("Alt+E must NOT cancel the orchestration runtime")
	}
	select {
	case <-fx.sc.engine.Stopped():
		t.Error("Alt+E must not stop the TUI engine")
	default:
	}
}

func testEscDropsOrchQueuesKeepsMainAndGoatAlive(t *testing.T) {
	bh := newBlockingTestRuntime(t, nil)
	sc, _ := newScenarioWithScriptedInput(t, 120, 36)
	subs := sc.app.subs
	subs.orchActive = orchestrator.NewActiveRuntime()
	subs.orchActive.Set(bh.rt)

	handles := bh.handles()
	if len(handles) == 0 {
		t.Fatal("expected live handles from blocking test runtime")
	}
	subs.agentView = newSteerViewWithAgents(handles...)
	subs.steeringChrome.Clear()

	// Queue orchestrator steering directly on live runtime + chrome bubble.
	bh.rt.SteerAll("orchestrator queued steering")
	subs.steeringChrome.Add("orchestrator queued steering")
	queuedBefore := 0
	for _, h := range handles {
		queuedBefore += handleSteeringLen(h)
	}
	if queuedBefore == 0 {
		t.Fatal("setup: expected queued orchestrator steering on live handles")
	}

	// Main queue steering should be restored on Esc, not dropped.
	sq := subs.agentMgr.SteeringQueue()
	sq.Append("main queued steering")
	subs.steeringChrome.Add("main queued steering")

	sc.app.handleEscape()

	for _, h := range handles {
		if n := handleSteeringLen(h); n != 0 {
			t.Errorf("after Esc handle %s steering Len = %d, want 0", h.ID, n)
		}
	}
	if subs.steeringChrome.HasPending() {
		t.Error("after Esc steeringChrome still has pending bubbles")
	}
	select {
	case <-bh.rt.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("rt.Done() did not close after Esc cancel")
	}
	gotText := sc.editor.Text()
	if !strings.Contains(gotText, "main queued steering") {
		t.Errorf("Esc did not restore main steering to editor; editor=%q", gotText)
	}
	if strings.Contains(gotText, "orchestrator queued steering") {
		t.Errorf("Esc restored dropped orchestrator steering into editor; editor=%q", gotText)
	}
	select {
	case <-sc.engine.Stopped():
		t.Fatal("Esc stopped the TUI engine — goa exited!")
	default:
	}
}

func TestOrchestratorSteering_EscapeAndAltEContract(t *testing.T) {
	t.Run("Alt+E restores orch chrome bubbles and main queue without cancelling", testAltEOrchestratorBubbleContractIntact)
	t.Run("Esc drops orch queues and bubbles, restores main, goa alive", testEscDropsOrchQueuesKeepsMainAndGoatAlive)
}
