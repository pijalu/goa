// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
)

func hubSteerTestConfig(roles map[string]config.OrchestratorRole) config.OrchestratorConfig {
	return config.OrchestratorConfig{
		Roles:    roles,
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: 8},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub"},
	}
}

func plainSteerHandleFactory(role, model string, _ AcquireOptions) (*AgentHandle, error) {
	return NewAgentHandle("", role, model), nil
}

func newSteerTestRuntime(t *testing.T, cfg config.OrchestratorConfig, factory func(string, string, AcquireOptions) (*AgentHandle, error)) *Runtime {
	t.Helper()
	if factory == nil {
		factory = plainSteerHandleFactory
	}
	pool := NewBoundedAgentPool(cfg, factory)
	rt, err := NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	return rt
}

func orchInboxLen(r *Runtime) int {
	r.orchSteerMu.Lock()
	defer r.orchSteerMu.Unlock()
	return len(r.orchSteer)
}

func appendOrchInbox(r *Runtime, texts ...string) {
	r.orchSteerMu.Lock()
	r.orchSteer = append(r.orchSteer, texts...)
	r.orchSteerMu.Unlock()
}

func nextSteerEvent(t *testing.T, ch <-chan Event, want EventType, timeout time.Duration) Event {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("event bus closed before %s event", want)
			}
			if ev.Type == want {
				return ev
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for %s event", want)
		}
	}
}

func recvSteerPrompt(t *testing.T, ch <-chan string, timeout time.Duration) string {
	t.Helper()
	select {
	case s := <-ch:
		return s
	case <-time.After(timeout):
		t.Fatalf("timed out after %s waiting for coordinator prompt", timeout)
		return ""
	}
}

func countStrings(items []string, needle string) int {
	n := 0
	for _, s := range items {
		if s == needle {
			n++
		}
	}
	return n
}

// canonicalAskProbe drives an ask_user on turn 1 (and optionally on turn 2) and
// records every prompt seen by the coordinator handle after RunTurn's steering
// prepend. Synchronization is purely channel/event based (no sleeps).
type canonicalAskProbe struct {
	rt        *Runtime
	coordRole string
	turns     atomic.Int32
	turnCh    chan string
	secondAsk bool
}

func (p *canonicalAskProbe) factory(role, model string, _ AcquireOptions) (*AgentHandle, error) {
	h := NewAgentHandle("", role, model)
	if role == p.coordRole {
		h.Run = p.coordRun
	}
	return h, nil
}

func (p *canonicalAskProbe) coordRun(_ context.Context, prompt string) error {
	n := p.turns.Add(1)
	p.turnCh <- prompt
	switch n {
	case 1:
		p.rt.AskUser("which database?")
	case 2:
		if p.secondAsk {
			p.rt.AskUser("which language?")
		}
	}
	return nil
}

func TestRuntime_SteerOrchestrator_DeliveredExactlyOnce(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
	})
	probe := &canonicalAskProbe{coordRole: "orchestrator", turnCh: make(chan string, 16)}
	rt := newSteerTestRuntime(t, cfg, probe.factory)
	probe.rt = rt

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runDone := make(chan error, 1)
	go func() { runDone <- rt.Run(ctx, "build service") }()

	evCh := rt.Events()
	nextSteerEvent(t, evCh, EventLoopState, 2*time.Second)
	p1 := recvSteerPrompt(t, probe.turnCh, time.Second)
	if strings.TrimSpace(p1) == "" {
		t.Fatal("empty kickoff prompt")
	}

	if !rt.SteerOrchestrator("focus on postgres") {
		t.Fatal("SteerOrchestrator returned false for paused loop with live coordinator")
	}
	p2 := recvSteerPrompt(t, probe.turnCh, time.Second)
	if got := strings.Count(p2, "focus on postgres"); got != 1 {
		t.Errorf("steering text count in next coordinator prompt = %d, want exactly 1 (prompt=%q)", got, p2)
	}

	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("rt.Run returned %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("rt.Run did not finish after steering answer")
	}

	steeredEvents := 0
	for ev := range evCh {
		if ev.Type == EventAgentSteered {
			if text, _ := ev.Payload["text"].(string); text == "focus on postgres" {
				steeredEvents++
			}
		}
	}
	if steeredEvents != 1 {
		t.Errorf("EventAgentSteered count for accepted steer = %d, want exactly 1", steeredEvents)
	}
}

func TestRuntime_SteerOrchestrator_ReturnValueMatchesStorage(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"inactive_without_live_coordinator_rejected_cleanly", testSteerStorageRejectedWhenInactive},
		{"active_with_live_coordinator_stores_once_on_handle", testSteerStorageLiveCoordinatorOnce},
		{"active_without_live_handle_buffers_loop_inbox", testSteerStorageLoopInboxDeliverable},
	}
	for _, tc := range tests {
		t.Run(tc.name, tc.fn)
	}
}

func testSteerStorageRejectedWhenInactive(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
		"executor":     {Model: "m"},
	})
	rt := newSteerTestRuntime(t, cfg, nil)
	execH, err := rt.pool.Acquire(context.Background(), "executor", AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire executor: %v", err)
	}
	defer rt.pool.Release(execH)

	if ok := rt.SteerOrchestrator("must not be queued"); ok {
		t.Error("SteerOrchestrator returned true with inactive loop and no live coordinator")
	}
	if got := orchInboxLen(rt); got != 0 {
		t.Errorf("r.orchSteer len after rejected steer = %d, want 0 (no mutation on false)", got)
	}
	if got := execH.Steering.Len(); got != 0 {
		t.Errorf("specialist handle Steering len = %d, want 0", got)
	}
}

func testSteerStorageLiveCoordinatorOnce(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
		"executor":     {Model: "m"},
	})
	rt := newSteerTestRuntime(t, cfg, nil)
	orchH, err := rt.pool.Acquire(context.Background(), "orchestrator", AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire orchestrator: %v", err)
	}
	defer rt.pool.Release(orchH)
	execH, err := rt.pool.Acquire(context.Background(), "executor", AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire executor: %v", err)
	}
	defer rt.pool.Release(execH)

	rt.loopMu.Lock()
	rt.loopActive = true
	rt.loopMu.Unlock()
	defer func() {
		rt.loopMu.Lock()
		rt.loopActive = false
		rt.loopMu.Unlock()
	}()

	if ok := rt.SteerOrchestrator("single copy"); !ok {
		t.Fatal("SteerOrchestrator returned false with live coordinator handle")
	}
	if got := orchInboxLen(rt); got != 0 {
		t.Errorf("r.orchSteer len = %d, want 0 (must not duplicate handle queue)", got)
	}
	if got := orchH.Steering.Len(); got != 1 {
		t.Errorf("live coordinator Steering len = %d, want 1", got)
	}
	if got := execH.Steering.Len(); got != 0 {
		t.Errorf("unrelated specialist Steering len = %d, want 0", got)
	}
}

func testSteerStorageLoopInboxDeliverable(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
	})
	rt := newSteerTestRuntime(t, cfg, nil)
	rt.loopMu.Lock()
	rt.loopActive = true
	rt.loopMu.Unlock()
	defer func() {
		rt.loopMu.Lock()
		rt.loopActive = false
		rt.loopMu.Unlock()
	}()

	if ok := rt.SteerOrchestrator("deferred answer"); !ok {
		t.Fatal("SteerOrchestrator returned false with active loop and no live handle")
	}
	if got := orchInboxLen(rt); got != 1 {
		t.Fatalf("r.orchSteer len = %d, want 1", got)
	}
	h := NewAgentHandle("orchestrator-1", "orchestrator", "m")
	rt.drainOrchestratorSteering(h)
	if got := h.DrainSteering(); countStrings(got, "deferred answer") != 1 || len(got) != 1 {
		t.Errorf("drained steering = %v, want exactly [deferred answer]", got)
	}
	if got := orchInboxLen(rt); got != 0 {
		t.Errorf("r.orchSteer len after drain = %d, want 0", got)
	}
}

// delegationSteerProbe delegates one blocking specialist on coordinator turn 1.
// Subsequent coordinator turns record their prompt and return plain text so the
// loop must still account for any specialists still in flight.
type delegationSteerProbe struct {
	rt          *Runtime
	specH       *AgentHandle
	specStarted chan struct{}
	specRelease chan struct{}
	specCancel  chan struct{}
	delegated   chan struct{}
	releaseOnce sync.Once
	coordTurns  atomic.Int32
	turnCh      chan string
}

func newDelegationSteerProbe() *delegationSteerProbe {
	return &delegationSteerProbe{
		specStarted: make(chan struct{}),
		specRelease: make(chan struct{}),
		specCancel:  make(chan struct{}),
		delegated:   make(chan struct{}),
		turnCh:      make(chan string, 16),
	}
}

func (p *delegationSteerProbe) release() {
	p.releaseOnce.Do(func() { close(p.specRelease) })
}

func (p *delegationSteerProbe) factory(role, model string, _ AcquireOptions) (*AgentHandle, error) {
	h := NewAgentHandle("", role, model)
	if role == "executor" {
		p.specH = h
		h.Run = p.execRun
	} else {
		h.Run = p.coordRun
	}
	return h, nil
}

func (p *delegationSteerProbe) coordRun(ctx context.Context, prompt string) error {
	n := p.coordTurns.Add(1)
	p.turnCh <- prompt
	if n == 1 {
		if _, err := p.rt.DelegateAsync(ctx, "executor", "long task", AcquireOptions{}); err != nil {
			return err
		}
		close(p.delegated)
	}
	return nil
}

func (p *delegationSteerProbe) execRun(ctx context.Context, _ string) error {
	close(p.specStarted)
	select {
	case <-p.specRelease:
		p.rt.RecordAgentMessage(p.specH, "executor finished work")
		return nil
	case <-ctx.Done():
		close(p.specCancel)
		return ctx.Err()
	}
}

func startDelegationSteerProbe(t *testing.T) (*Runtime, *delegationSteerProbe, <-chan error) {
	t.Helper()
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
		"executor":     {Model: "m"},
	})
	p := newDelegationSteerProbe()
	rt := newSteerTestRuntime(t, cfg, p.factory)
	p.rt = rt

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	runDone := make(chan error, 1)
	go func() { runDone <- rt.Run(ctx, "ship feature") }()

	select {
	case <-p.delegated:
	case <-time.After(2 * time.Second):
		t.Fatal("coordinator never delegated specialist")
	}
	select {
	case <-p.specStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("specialist never started")
	}
	_ = recvSteerPrompt(t, p.turnCh, time.Second) // turn 1 kickoff prompt
	return rt, p, runDone
}

func TestRuntime_DelegationWaitSteerWake(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"steer_orchestrator_wakes_without_cancelling_specialist", testDelegationSteerOrchestratorWakes},
		{"steer_all_wakes_without_cancelling_specialist", testDelegationSteerAllWakes},
		{"steer_agent_does_not_wake_delegation_wait", testDelegationSteerAgentDoesNotWake},
	}
	for _, tc := range tests {
		t.Run(tc.name, tc.fn)
	}
}

func steerOrchReturnsTrue(rt *Runtime, text string) bool { return rt.SteerOrchestrator(text) }

func steerAllReturnsTrue(rt *Runtime, text string) bool {
	rt.SteerAll(text)
	return true
}

func testDelegationSteerOrchestratorWakes(t *testing.T) {
	runDelegationSteerWakeCase(t, "re-plan now", steerOrchReturnsTrue)
}

func testDelegationSteerAllWakes(t *testing.T) {
	runDelegationSteerWakeCase(t, "re-plan broadcast", steerAllReturnsTrue)
}

func runDelegationSteerWakeCase(t *testing.T, steerText string, steerFn func(*Runtime, string) bool) {
	t.Helper()
	rt, p, runDone := startDelegationSteerProbe(t)
	defer p.release()

	assertSteeredTurnKeepsSpecialistAlive(t, rt, p, steerText, steerFn)

	// Specialist is still running: release it now and verify the coordinator
	// observes its completion once, with no pending leak or spin.
	p.release()
	assertSpecialistCompletionTurn(t, p)
	assertRunDoneWithin(t, runDone, 2*time.Second, "rt.Run did not finish after specialist completion")
	assertExecutorOKFinishCount(t, rt, 1)
}

func assertSteeredTurnKeepsSpecialistAlive(t *testing.T, rt *Runtime, p *delegationSteerProbe, steerText string, steerFn func(*Runtime, string) bool) {
	t.Helper()
	if !steerFn(rt, steerText) {
		t.Fatalf("steer (%q) reported not accepted", steerText)
	}
	p2 := recvSteerPrompt(t, p.turnCh, time.Second)
	if got := strings.Count(p2, steerText); got != 1 {
		t.Errorf("steering text count in steered coordinator turn = %d, want 1 (prompt=%q)", got, p2)
	}
	select {
	case <-p.specCancel:
		t.Fatal("specialist ctx was cancelled by steering wake")
	default:
	}
}

func assertSpecialistCompletionTurn(t *testing.T, p *delegationSteerProbe) {
	t.Helper()
	p3 := recvSteerPrompt(t, p.turnCh, 2*time.Second)
	if !strings.Contains(p3, "executor finished work") {
		t.Errorf("coordinator turn after specialist completion missing specialist report: %q", p3)
	}
}

func assertRunDoneWithin(t *testing.T, runDone <-chan error, timeout time.Duration, timeoutMsg string) {
	t.Helper()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("rt.Run returned %v, want nil", err)
		}
	case <-time.After(timeout):
		t.Fatal(timeoutMsg)
	}
}

func assertExecutorOKFinishCount(t *testing.T, rt *Runtime, want int) {
	t.Helper()
	okFinishes := 0
	for ev := range rt.Events() {
		if ev.Type != EventAgentFinished || ev.Role != "executor" {
			continue
		}
		if outcome, _ := ev.Payload["outcome"].(string); outcome == "ok" {
			okFinishes++
		}
	}
	if okFinishes != want {
		t.Errorf("executor outcome:ok agent_finished count = %d, want %d", okFinishes, want)
	}
}

func testDelegationSteerAgentDoesNotWake(t *testing.T) {
	rt, p, runDone := startDelegationSteerProbe(t)
	defer p.release()

	if !rt.SteerAgent(p.specH.ID, "focus spec only") {
		t.Fatal("SteerAgent failed on live specialist")
	}
	select {
	case p2 := <-p.turnCh:
		t.Fatalf("SteerAgent unexpectedly woke delegation wait with prompt %q", p2)
	case <-time.After(30 * time.Millisecond):
	}
	if got := p.specH.Steering.Len(); got != 1 {
		t.Errorf("specialist handle Steering len = %d, want 1", got)
	}

	p.release()
	p2 := recvSteerPrompt(t, p.turnCh, 2*time.Second)
	if !strings.Contains(p2, "executor finished work") {
		t.Errorf("coordinator synthesis prompt missing specialist report: %q", p2)
	}
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("rt.Run returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("rt.Run did not finish")
	}
}

func TestRuntime_LoopDrainsInboxSteeringAfterDelegations(t *testing.T) {
	rt, p, runDone := startDelegationSteerProbe(t)
	defer p.release()

	// Simulate loop-inbox steering buffered while delegation wait is active.
	appendOrchInbox(rt, "inbox-during-delegation")
	p.release()

	p2 := recvSteerPrompt(t, p.turnCh, 2*time.Second)
	if got := strings.Count(p2, "inbox-during-delegation"); got != 1 {
		t.Errorf("post-delegation coordinator prompt steering count = %d, want 1 (prompt=%q)", got, p2)
	}
	if got := orchInboxLen(rt); got != 0 {
		t.Errorf("r.orchSteer stranded after loop turn boundary: len=%d, want 0", got)
	}
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("rt.Run returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("rt.Run did not finish")
	}
}

func TestRuntime_WaitForUserAnswer_NoTruncateNoStaleSkip(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"queued_inbox_not_truncated_or_autoskipped", testWaitUserAnswerPreservesInboxNoAutoSkip},
		{"second_ask_user_blocks_after_first_answer", testSecondAskUserBlocksWithoutNewInput},
		{"mid_turn_steer_does_not_preskip_later_ask_user", testMidTurnSteerDoesNotSkipLaterAskUser},
	}
	for _, tc := range tests {
		t.Run(tc.name, tc.fn)
	}
}

func newPausedTestRuntime(t *testing.T) (*Runtime, context.Context, context.CancelFunc) {
	t.Helper()
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
	})
	rt := newSteerTestRuntime(t, cfg, nil)
	rt.loopMu.Lock()
	rt.loopActive = true
	rt.loopMu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		rt.ClearSteering()
		rt.loopMu.Lock()
		rt.loopActive = false
		rt.pendingUser = false
		rt.loopMu.Unlock()
	})
	return rt, ctx, cancel
}

func testWaitUserAnswerPreservesInboxNoAutoSkip(t *testing.T) {
	rt, ctx, _ := newPausedTestRuntime(t)
	rt.AskUser("q1")
	appendOrchInbox(rt, "inbox-preserved")

	done := make(chan error, 1)
	go func() { done <- rt.waitForUserAnswer(ctx) }()

	returnedEarly := false
	select {
	case err := <-done:
		returnedEarly = true
		t.Errorf("waitForUserAnswer auto-skipped on leftover r.orchSteer (err=%v) before any resume signal", err)
	case <-time.After(30 * time.Millisecond):
	}
	if got := orchInboxLen(rt); got == 0 {
		t.Error("waitForUserAnswer truncated/dropped r.orchSteer before delivering it")
	}

	if !returnedEarly {
		if !rt.SteerOrchestrator("real answer") {
			t.Error("SteerOrchestrator returned false on active paused loop")
		}
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("waitForUserAnswer err = %v, want nil after resume", err)
			}
		case <-time.After(time.Second):
			t.Fatal("waitForUserAnswer did not unblock on SteerOrchestrator")
		}
	} else {
		rt.SteerOrchestrator("real answer")
	}

	h := NewAgentHandle("orchestrator-1", "orchestrator", "m")
	rt.drainOrchestratorSteering(h)
	got := h.DrainSteering()
	if n := countStrings(got, "inbox-preserved"); n != 1 {
		t.Errorf("inbox-preserved delivered count = %d (drained=%v), want 1 (no drop, no duplicate)", n, got)
	}
	if n := countStrings(got, "real answer"); n != 1 {
		t.Errorf("real answer delivered count = %d (drained=%v), want 1", n, got)
	}
}

func testSecondAskUserBlocksWithoutNewInput(t *testing.T) {
	rt, ctx, cancel := newPausedTestRuntime(t)
	evCh := rt.Events()

	rt.AskUser("first?")
	done1 := make(chan error, 1)
	go func() { done1 <- rt.waitForUserAnswer(ctx) }()
	nextSteerEvent(t, evCh, EventLoopState, time.Second)
	if !rt.SteerOrchestrator("answer-1") {
		t.Fatal("first SteerOrchestrator rejected")
	}
	select {
	case err := <-done1:
		if err != nil {
			t.Fatalf("first waitForUserAnswer err = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("first waitForUserAnswer did not wake")
	}

	h := NewAgentHandle("orchestrator-1", "orchestrator", "m")
	rt.drainOrchestratorSteering(h)
	_ = h.DrainSteering()

	rt.AskUser("second?")
	done2 := make(chan error, 1)
	go func() { done2 <- rt.waitForUserAnswer(ctx) }()

	skipped := false
	select {
	case err := <-done2:
		skipped = true
		t.Errorf("second ask_user auto-skipped without new input (err=%v)", err)
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	if !skipped {
		select {
		case err := <-done2:
			if err == nil {
				t.Error("cancelled second waitForUserAnswer returned nil error")
			}
		case <-time.After(time.Second):
			t.Error("second waitForUserAnswer did not exit on ctx cancel")
		}
	}
}

func testMidTurnSteerDoesNotSkipLaterAskUser(t *testing.T) {
	rt, ctx, cancel := newPausedTestRuntime(t)

	// Steering arrives while NOT in a user pause (loop mid-turn).
	if !rt.SteerOrchestrator("mid-turn note") {
		t.Fatal("mid-turn SteerOrchestrator rejected on active loop")
	}

	rt.AskUser("question after steer?")
	done := make(chan error, 1)
	go func() { done <- rt.waitForUserAnswer(ctx) }()

	skipped := false
	select {
	case err := <-done:
		skipped = true
		t.Errorf("ask_user auto-skipped from pre-existing mid-turn steering (err=%v)", err)
	case <-time.After(50 * time.Millisecond):
	}
	if got := orchInboxLen(rt); got == 0 {
		t.Errorf("pre-existing mid-turn steering was dropped from queues (len=%d)", got)
	}

	if !skipped {
		rt.SteerOrchestrator("fresh answer")
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("resumed waitForUserAnswer err = %v", err)
			}
		case <-time.After(time.Second):
			t.Error("waitForUserAnswer did not resume on fresh answer")
		}
	}
	cancel()
}

func drainSteerWakeChan(r *Runtime) {
	for {
		select {
		case <-r.steerWake:
		default:
			return
		}
	}
}

func pendingDoneChan(r *Runtime) chan struct{} {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	return r.pendingDone
}

func TestRuntime_SteerWakeSignalCoalescesAndDoesNotBlock(t *testing.T) {
	t.Run("burst_coalesces_to_one_cap1_token_nonblocking", testSteerWakeCoalescing)
	t.Run("steer_methods_signal_wake", testSteerMethodsSignalWake)
	t.Run("signal_survives_consumption", testSteerWakeSurvivesConsumption)
}

func testSteerWakeCoalescing(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{"orchestrator": {Model: "m"}})
	rt := newSteerTestRuntime(t, cfg, nil)
	if rt.steerWake == nil || cap(rt.steerWake) != 1 {
		t.Fatalf("steerWake must be non-nil cap-1 channel (cap=%d)", cap(rt.steerWake))
	}

	burstDone := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 100; i++ {
					rt.signalSteerWake()
				}
			}()
		}
		wg.Wait()
		close(burstDone)
	}()
	select {
	case <-burstDone:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("signalSteerWake blocked during burst (must be non-blocking select-default)")
	}
	if got := len(rt.steerWake); got != 1 {
		t.Errorf("len(steerWake) after 800 concurrent signals = %d, want coalesced 1", got)
	}
}

func testSteerMethodsSignalWake(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
		"executor":     {Model: "m"},
	})
	rt := newSteerTestRuntime(t, cfg, nil)
	orchH, err := rt.pool.Acquire(context.Background(), "orchestrator", AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire orchestrator: %v", err)
	}
	defer rt.pool.Release(orchH)

	drainSteerWakeChan(rt)
	rt.SteerAll("broadcast wake")
	if got := len(rt.steerWake); got != 1 {
		t.Errorf("len(steerWake) after SteerAll = %d, want 1", got)
	}

	drainSteerWakeChan(rt)
	if !rt.SteerOrchestrator("orch wake") {
		t.Fatal("SteerOrchestrator returned false")
	}
	if got := len(rt.steerWake); got != 1 {
		t.Errorf("len(steerWake) after SteerOrchestrator = %d, want 1", got)
	}
}

func testSteerWakeSurvivesConsumption(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{"orchestrator": {Model: "m"}})
	rt := newSteerTestRuntime(t, cfg, nil)
	rt.signalSteerWake()
	select {
	case <-rt.steerWake:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("first wake token missing")
	}
	rt.signalSteerWake()
	select {
	case <-rt.steerWake:
	default:
		t.Fatal("wake token missing after consuming prior token and signalling again")
	}
}

func TestRuntime_WaitForUserAnswer_DrainsStaleSteerWake(t *testing.T) {
	t.Run("steer_answer_during_wait_leaves_no_stale_steer_wake_token", testStaleSteerWakeConsumedAfterChannelAnswer)
	t.Run("answer_before_wait_leaves_no_stale_steer_wake_token", testStaleSteerWakeConsumedOnEarlyAnswer)
	t.Run("loop_exit_clears_pending_wake_token", testLoopExitClearsSteerWake)
}

func testStaleSteerWakeConsumedAfterChannelAnswer(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{"orchestrator": {Model: "m"}})
	rt := newSteerTestRuntime(t, cfg, nil)
	orchH, err := rt.pool.Acquire(context.Background(), "orchestrator", AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire orchestrator: %v", err)
	}
	defer rt.pool.Release(orchH)

	rt.AskUser("which database?")
	waitDone := make(chan error, 1)
	go func() { waitDone <- rt.waitForUserAnswer(context.Background()) }()

	// Close-based resumeCh broadcast wakes waitForUserAnswer whether it has
	// already reached select or not, so no sleep is needed to order the steer.
	if !rt.SteerOrchestrator("postgres") {
		t.Fatal("SteerOrchestrator returned false for live coordinator during ask_user")
	}
	select {
	case err := <-waitDone:
		if err != nil {
			t.Fatalf("waitForUserAnswer returned error: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("waitForUserAnswer did not wake on steering answer")
	}
	if len(rt.steerWake) != 0 {
		t.Errorf("stale steerWake token left after consuming ask_user answer (len=%d, want 0): next delegation wait would spuriously wake", len(rt.steerWake))
	}
	if got := orchH.Steering.Flush(); countStrings(got, "postgres") != 1 {
		t.Errorf("steering answer not preserved intact on coordinator handle queue: %v", got)
	}

	// A subsequent delegation wait with tracked specialists must NOT wake on a
	// stale token from the consumed answer; it blocks until real completion.
	rt.trackPending("exec-after-answer")
	defer rt.untrackPending("exec-after-answer")
	reWait := make(chan bool, 1)
	go func() { reWait <- rt.waitForDelegationsOrSteer(context.Background()) }()
	select {
	case v := <-reWait:
		t.Fatalf("delegation wait woke spuriously (%v) from stale ask_user steerWake token", v)
	case <-time.After(20 * time.Millisecond):
	}
}

func testStaleSteerWakeConsumedOnEarlyAnswer(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
		"executor":     {Model: "m"},
	})
	rt := newSteerTestRuntime(t, cfg, nil)
	orchH, err := rt.pool.Acquire(context.Background(), "orchestrator", AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire orchestrator: %v", err)
	}
	defer rt.pool.Release(orchH)

	rt.AskUser("which language?")
	rt.SteerAll("use Go") // arrives between AskUser and waitForUserAnswer (userAnswerReady)
	if err := rt.waitForUserAnswer(context.Background()); err != nil {
		t.Fatalf("waitForUserAnswer early-answer path returned error: %v", err)
	}
	if len(rt.steerWake) != 0 {
		t.Errorf("stale steerWake token left after userAnswerReady consumption (len=%d, want 0)", len(rt.steerWake))
	}
	if got := orchH.Steering.Flush(); countStrings(got, "use Go") != 1 {
		t.Errorf("SteerAll broadcast answer not preserved intact on coordinator handle queue: %v", got)
	}
}

func testLoopExitClearsSteerWake(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{"orchestrator": {Model: "m"}})
	rt := newSteerTestRuntime(t, cfg, nil)
	rt.signalSteerWake()
	appendOrchInbox(rt, "leftover inbox")
	rt.resetOrchestratorLoopState()
	if len(rt.steerWake) != 0 {
		t.Errorf("loop exit left %d steerWake tokens, want 0", len(rt.steerWake))
	}
	if orchInboxLen(rt) != 0 {
		t.Errorf("loop exit left %d inbox items, want 0", orchInboxLen(rt))
	}
}

func TestRuntime_ClearSteering_DrainsSteerWakeAndQueues(t *testing.T) {
	t.Run("clears_all_queues_and_steer_wake_after_done_closed", testClearSteeringAfterDone)
	t.Run("concurrent_steer_and_clear_wake_race_clean", testClearSteeringWakeConcurrent)
}

func testClearSteeringAfterDone(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
		"executor":     {Model: "m"},
	})
	rt := newSteerTestRuntime(t, cfg, nil)
	orchH, err := rt.pool.Acquire(context.Background(), "orchestrator", AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire orchestrator: %v", err)
	}
	defer rt.pool.Release(orchH)
	execH, err := rt.pool.Acquire(context.Background(), "executor", AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire executor: %v", err)
	}
	defer rt.pool.Release(execH)

	rt.closeDone()
	select {
	case <-rt.Done():
	default:
		t.Fatal("precondition: Done() not closed")
	}

	appendOrchInbox(rt, "inbox item")
	rt.SteerAgent(execH.ID, "agent item")
	rt.SteerAll("broadcast item")
	rt.signalSteerWake()
	if len(rt.steerWake) == 0 || orchInboxLen(rt) == 0 || execH.Steering.Len() == 0 {
		t.Fatal("precondition: queues and steerWake should be non-empty before ClearSteering")
	}

	rt.ClearSteering()
	rt.ClearSteering() // idempotent
	if got := len(rt.steerWake); got != 0 {
		t.Errorf("len(steerWake) after ClearSteering = %d, want 0", got)
	}
	if got := orchInboxLen(rt); got != 0 {
		t.Errorf("r.orchSteer len after ClearSteering = %d, want 0", got)
	}
	if got := orchH.Steering.Len(); got != 0 {
		t.Errorf("coordinator Steering len after ClearSteering = %d, want 0", got)
	}
	if got := execH.Steering.Len(); got != 0 {
		t.Errorf("executor Steering len after ClearSteering = %d, want 0", got)
	}
	var nilRT *Runtime
	nilRT.ClearSteering() // nil-safe
}

func testClearSteeringWakeConcurrent(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
		"executor":     {Model: "m"},
	})
	rt := newSteerTestRuntime(t, cfg, nil)
	orchH, err := rt.pool.Acquire(context.Background(), "orchestrator", AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire orchestrator: %v", err)
	}
	defer rt.pool.Release(orchH)

	rt.loopMu.Lock()
	rt.loopActive = true
	rt.loopMu.Unlock()
	defer func() {
		rt.loopMu.Lock()
		rt.loopActive = false
		rt.loopMu.Unlock()
	}()

	start := make(chan struct{})
	var producers sync.WaitGroup
	for w := 0; w < 6; w++ {
		producers.Add(1)
		go func(id int) {
			defer producers.Done()
			<-start
			for i := 0; i < 50; i++ {
				rt.SteerOrchestrator("orch steer")
				rt.signalSteerWake()
				if id%2 == 0 {
					rt.SteerAll("all steer")
				}
			}
		}(w)
	}
	var clearers sync.WaitGroup
	for c := 0; c < 3; c++ {
		clearers.Add(1)
		go func() {
			defer clearers.Done()
			<-start
			for i := 0; i < 30; i++ {
				rt.ClearSteering()
			}
		}()
	}
	close(start)
	producers.Wait()
	clearers.Wait()

	rt.ClearSteering()
	if len(rt.steerWake) != 0 || orchInboxLen(rt) != 0 || orchH.Steering.Len() != 0 {
		t.Errorf("final ClearSteering left queues non-empty: wake=%d inbox=%d handle=%d",
			len(rt.steerWake), orchInboxLen(rt), orchH.Steering.Len())
	}
}

func TestRuntime_WaitForDelegationsOrSteer_NonCancellingWakeAndReWait(t *testing.T) {
	t.Run("steer_wake_returns_true_keeps_pending_and_rewaits", testWaitDelegationsSteerReWait)
	t.Run("sequential_delegation_waves_never_spin_on_stale_done", testWaitDelegationsWavesNoSpin)
	t.Run("ctx_cancel_returns_false_and_keeps_pending_until_untrack", testWaitDelegationsCancelStillWins)
}

func testWaitDelegationsSteerReWait(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{"executor": {Model: "m"}})
	rt := newSteerTestRuntime(t, cfg, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rt.trackPending("exec-1")
	doneCh := pendingDoneChan(rt)
	if doneCh == nil {
		t.Fatal("pendingDone nil after trackPending")
	}

	first := startDelegationWait(rt, ctx)
	assertBoolChanNotReady(t, first, "waitForDelegationsOrSteer returned before any steer or completion")

	rt.signalSteerWake()
	assertBoolChanValue(t, first, true, time.Second, "waitForDelegationsOrSteer did not wake on steer signal")
	assertPendingStillTrackedOpen(t, rt, ctx, doneCh)

	// Re-wait must block (not spin on stale tokens/closed channels) until completion.
	second := startDelegationWait(rt, ctx)
	select {
	case v := <-second:
		t.Fatalf("re-wait returned %v immediately instead of blocking on pending delegation", v)
	case <-time.After(30 * time.Millisecond):
	}

	rt.untrackPending("exec-1")
	assertBoolChanValue(t, second, false, time.Second, "re-wait did not wake when pending delegation finished")
	if pendingDoneChan(rt) != nil {
		t.Error("pendingDone should be nil once pending is empty")
	}
}

func startDelegationWait(rt *Runtime, ctx context.Context) <-chan bool {
	ch := make(chan bool, 1)
	go func() { ch <- rt.waitForDelegationsOrSteer(ctx) }()
	return ch
}

func assertBoolChanNotReady(t *testing.T, ch <-chan bool, msg string) {
	t.Helper()
	select {
	case v := <-ch:
		t.Fatalf("%s (got %v)", msg, v)
	default:
	}
}

func assertBoolChanValue(t *testing.T, ch <-chan bool, want bool, timeout time.Duration, timeoutMsg string) {
	t.Helper()
	select {
	case got := <-ch:
		if got != want {
			t.Errorf("wait result = %v, want %v", got, want)
		}
	case <-time.After(timeout):
		t.Fatal(timeoutMsg)
	}
}

func assertPendingStillTrackedOpen(t *testing.T, rt *Runtime, ctx context.Context, doneCh chan struct{}) {
	t.Helper()
	if ctx.Err() != nil {
		t.Errorf("steering wake cancelled context: %v", ctx.Err())
	}
	if pendingDoneChan(rt) != doneCh {
		t.Error("pendingDone replaced/orphaned while delegation still pending")
	}
	select {
	case <-doneCh:
		t.Fatal("pendingDone closed while delegation still pending")
	default:
	}
}

func testWaitDelegationsWavesNoSpin(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{"executor": {Model: "m"}})
	rt := newSteerTestRuntime(t, cfg, nil)
	ctx := context.Background()

	for wave := 0; wave < 3; wave++ {
		rt.trackPending("wave-item")
		doneCh := pendingDoneChan(rt)
		if doneCh == nil {
			t.Fatalf("wave %d: pendingDone nil", wave)
		}
		ret := make(chan bool, 1)
		go func() { ret <- rt.waitForDelegationsOrSteer(ctx) }()
		select {
		case v := <-ret:
			t.Fatalf("wave %d: wait returned %v immediately (stale closed pendingDone spin?)", wave, v)
		case <-time.After(10 * time.Millisecond):
		}
		rt.untrackPending("wave-item")
		select {
		case v := <-ret:
			if v {
				t.Errorf("wave %d: steered=true on completion", wave)
			}
		case <-time.After(time.Second):
			t.Fatalf("wave %d: wait did not complete", wave)
		}
		select {
		case <-doneCh:
		default:
			t.Errorf("wave %d: old pendingDone channel not closed after untrack to zero", wave)
		}
	}
}

func testWaitDelegationsCancelStillWins(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{"executor": {Model: "m"}})
	rt := newSteerTestRuntime(t, cfg, nil)
	ctx, cancel := context.WithCancel(context.Background())

	rt.trackPending("slow-spec")
	defer rt.untrackPending("slow-spec")
	cancel()

	ret := make(chan bool, 1)
	go func() { ret <- rt.waitForDelegationsOrSteer(ctx) }()
	select {
	case steered := <-ret:
		if steered {
			t.Error("ctx cancellation reported steered=true")
		}
	case <-time.After(time.Second):
		t.Fatal("waitForDelegationsOrSteer did not unblock on ctx cancellation")
	}
	rt.pendingMu.Lock()
	_, stillTracked := rt.pending["slow-spec"]
	rt.pendingMu.Unlock()
	if !stillTracked {
		t.Error("ctx cancellation untracked pending delegation (would leak/orphan worker tracking)")
	}
}

func TestRuntime_ResolveSteerTarget(t *testing.T) {
	t.Run("default_coordinator_role", testResolveSteerTargetDefaultRole)
	t.Run("custom_entry_role", testResolveSteerTargetCustomEntryRole)
}

func testResolveSteerTargetDefaultRole(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
		"executor":     {Model: "m"},
	})
	rt := newSteerTestRuntime(t, cfg, nil)
	orchH, err := rt.pool.Acquire(context.Background(), "orchestrator", AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire orchestrator: %v", err)
	}
	defer rt.pool.Release(orchH)
	execH, err := rt.pool.Acquire(context.Background(), "executor", AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire executor: %v", err)
	}
	defer rt.pool.Release(execH)

	assertResolveTable(t, rt.ResolveSteerTarget, map[string]string{
		"":             "all",
		"all":          "all",
		"ALL":          "all",
		"orchestrator": "orchestrator",
		"ORCH":         "orchestrator",
		orchH.ID:       "orchestrator",
		execH.ID:       execH.ID,
		"ghost-9":      "ghost-9",
	})
	if orchH.ID != "orchestrator-1" {
		t.Errorf("first coordinator handle ID = %q, want orchestrator-1", orchH.ID)
	}
}

func testResolveSteerTargetCustomEntryRole(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{
		"entry":    {Model: "m"},
		"executor": {Model: "m"},
	})
	cfg.Defaults.EntryRole = "entry"
	rt := newSteerTestRuntime(t, cfg, nil)
	entryH, err := rt.pool.Acquire(context.Background(), "entry", AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire entry: %v", err)
	}
	defer rt.pool.Release(entryH)
	execH, err := rt.pool.Acquire(context.Background(), "executor", AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire executor: %v", err)
	}
	defer rt.pool.Release(execH)

	if got := rt.coordinatorRole(); got != "entry" {
		t.Fatalf("coordinatorRole = %q, want entry", got)
	}
	assertResolveTable(t, rt.ResolveSteerTarget, map[string]string{
		"":             "all",
		"all":          "all",
		"orchestrator": "orchestrator",
		"orch":         "orchestrator",
		"entry":        "orchestrator",
		"ENTRY":        "orchestrator",
		entryH.ID:      "orchestrator",
		execH.ID:       execH.ID,
		// An ID belonging to a non-coordinator role is not coordinator-routed:
		"orchestrator-99": "orchestrator-99",
	})
}

func assertResolveTable(t *testing.T, resolve func(string) string, want map[string]string) {
	t.Helper()
	for in, w := range want {
		if got := resolve(in); got != w {
			t.Errorf("ResolveSteerTarget(%q) = %q, want %q", in, got, w)
		}
	}
}
