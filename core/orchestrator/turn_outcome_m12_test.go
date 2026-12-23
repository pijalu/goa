// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
)

// m12GoalBinder is a concurrency-safe GoalBinder stub with injectable hooks.
// Hooks are invoked outside mu so a panicking hook never leaves mu locked.
type m12GoalBinder struct {
	mu        sync.Mutex
	deltas    []int
	blocks    []string
	completes []string

	recordFn   func(int) (bool, error)
	completeFn func(string) error
	blockFn    func(string) error
}

func (b *m12GoalBinder) Create(string, int) (string, error) { return "goal-m12", nil }
func (b *m12GoalBinder) CreateWithName(string, string, int) (string, error) {
	return "goal-m12", nil
}

func (b *m12GoalBinder) RecordTokens(delta int) (bool, error) {
	b.mu.Lock()
	b.deltas = append(b.deltas, delta)
	b.mu.Unlock()
	if b.recordFn != nil {
		return b.recordFn(delta)
	}
	return false, nil
}

func (b *m12GoalBinder) Complete(reason string) error {
	b.mu.Lock()
	b.completes = append(b.completes, reason)
	b.mu.Unlock()
	if b.completeFn != nil {
		return b.completeFn(reason)
	}
	return nil
}

func (b *m12GoalBinder) Block(reason string) error {
	b.mu.Lock()
	b.blocks = append(b.blocks, reason)
	b.mu.Unlock()
	if b.blockFn != nil {
		return b.blockFn(reason)
	}
	return nil
}

func (b *m12GoalBinder) Delete(string) error { return nil }

func (b *m12GoalBinder) deltasSnapshot() []int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]int(nil), b.deltas...)
}

func (b *m12GoalBinder) deltaSum() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	sum := 0
	for _, d := range b.deltas {
		sum += d
	}
	return sum
}

func (b *m12GoalBinder) lastBlock() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.blocks) == 0 {
		return ""
	}
	return b.blocks[len(b.blocks)-1]
}

func newM12Runtime(t *testing.T, topology string, roles map[string]config.OrchestratorRole, maxTotal int, factory AgentFactory) (*Runtime, *BoundedAgentPool) {
	t.Helper()
	cfg := config.OrchestratorConfig{
		Roles:    roles,
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: maxTotal},
		Defaults: config.OrchestratorDefaultsConfig{Topology: topology},
	}
	pool := NewBoundedAgentPool(cfg, factory)
	rt, err := NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	t.Cleanup(rt.Stop)
	return rt, pool
}

func m12SingleRole(role string) map[string]config.OrchestratorRole {
	return map[string]config.OrchestratorRole{role: {Model: "m"}}
}

func m12DrainSub(ch <-chan Event) []Event {
	var out []Event
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, ev)
		default:
			return out
		}
	}
}

func m12AgentFinished(evts []Event, role string) []Event {
	var out []Event
	for _, ev := range evts {
		if ev.Type == EventAgentFinished && (role == "" || ev.Role == role) {
			out = append(out, ev)
		}
	}
	return out
}

func m12RunFinished(evts []Event) map[string]any {
	for _, ev := range evts {
		if ev.Type == EventRunFinished {
			return ev.Payload
		}
	}
	return nil
}

func m12Str(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func m12Bool(m map[string]any, key string) bool {
	b, _ := m[key].(bool)
	return b
}

func m12PendingLen(r *Runtime) int {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	return len(r.pending)
}

func waitM12Pending(t *testing.T, rt *Runtime) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := rt.WaitForDelegationsContext(ctx); err != nil {
		t.Fatalf("WaitForDelegationsContext returned %v (leaked pending entry?)", err)
	}
}

// assertM12CancelledTurn checks the shared cancelled outcome contract.
func assertM12CancelledTurn(t *testing.T, rt *Runtime, h *AgentHandle, role string, err error, sub <-chan Event) {
	t.Helper()
	if !errors.Is(err, context.Canceled) {
		t.Errorf("turn err = %v, want context.Canceled", err)
	}
	if st := h.Stats.Snapshot().Status; st != AgentCancelled {
		t.Errorf("handle status = %q, want %q", st, AgentCancelled)
	}
	fin := m12AgentFinished(m12DrainSub(sub), role)
	if len(fin) != 1 {
		t.Fatalf("agent_finished count = %d, want 1 (events: %+v)", len(fin), fin)
	}
	if got := m12Str(fin[0].Payload, "outcome"); got != "cancelled" {
		t.Errorf("agent_finished outcome = %q, want cancelled (payload: %+v)", got, fin[0].Payload)
	}
	if msg := rt.MessageFor(role); strings.Contains(msg, "DELEGATION FAILED") {
		t.Errorf("cancelled turn recorded %q", msg)
	}
}

// --- runDelegateTurn cancel-before-accounting ---

func TestRunDelegateTurnCancelFirstAccounting(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"cancel_record_tokens_error", testM12DelegateCancelRecordErr},
		{"cancel_over_budget", testM12DelegateCancelOverBudget},
		{"non_cancel_over_budget_still_blocks", testM12DelegateNonCancelOver},
		{"non_cancel_record_error_still_blocks", testM12DelegateNonCancelRecordErr},
		{"cancel_panic_overrides_cancel_outcome", testM12DelegatePanicOverridesCancel},
	}
	for _, tc := range tests {
		t.Run(tc.name, tc.fn)
	}
}

func m12DelegateRTWithBinder(t *testing.T, gb GoalBinder) (*Runtime, *AgentHandle, <-chan Event) {
	t.Helper()
	h := NewAgentHandle("executor-1", "executor", "m")
	rt, _ := newM12Runtime(t, "fanout", m12SingleRole("executor"), 2, func(_, _ string, _ AcquireOptions) (*AgentHandle, error) {
		return h, nil
	})
	if gb != nil {
		rt.SetGoalBinder(gb)
	}
	sub := rt.Subscribe()
	return rt, h, sub
}

func testM12DelegateCancelRecordErr(t *testing.T) {
	gb := &m12GoalBinder{recordFn: func(int) (bool, error) { return true, errors.New("budget store error") }}
	rt, h, sub := m12DelegateRTWithBinder(t, gb)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.Run = func(ctx context.Context, _ string) error {
		h.Stats.AddUsage(30, 20, 0, 0)
		return ctx.Err()
	}

	_, err := rt.runDelegateTurn(ctx, h, "task")
	assertM12CancelledTurn(t, rt, h, "executor", err, sub)
	if got := gb.deltaSum(); got != 50 {
		t.Errorf("best-effort cancel accrual sum = %d, want 50 (tokens were consumed)", got)
	}
}

func testM12DelegateCancelOverBudget(t *testing.T) {
	gb := &m12GoalBinder{recordFn: func(int) (bool, error) { return true, nil }}
	rt, h, sub := m12DelegateRTWithBinder(t, gb)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.Run = func(ctx context.Context, _ string) error {
		h.Stats.AddUsage(30, 20, 0, 0)
		return ctx.Err()
	}

	_, err := rt.runDelegateTurn(ctx, h, "task")
	assertM12CancelledTurn(t, rt, h, "executor", err, sub)
	if got := gb.deltaSum(); got != 50 {
		t.Errorf("best-effort cancel accrual sum = %d, want 50", got)
	}
}

func testM12DelegateNonCancelOver(t *testing.T) {
	gb := &m12GoalBinder{recordFn: func(int) (bool, error) { return true, nil }}
	rt, h, sub := m12DelegateRTWithBinder(t, gb)
	h.Run = func(context.Context, string) error {
		h.Stats.AddUsage(30, 20, 0, 0)
		return nil
	}

	_, err := rt.runDelegateTurn(context.Background(), h, "task")
	if err == nil || !strings.Contains(err.Error(), "aggregate token budget exhausted") {
		t.Errorf("non-cancel over-budget err = %v, want budget exhaustion", err)
	}
	if st := h.Stats.Snapshot().Status; st != AgentCrashed {
		t.Errorf("status = %q, want %q", st, AgentCrashed)
	}
	fin := m12AgentFinished(m12DrainSub(sub), "executor")
	if len(fin) != 1 || m12Str(fin[0].Payload, "outcome") != "blocked" {
		t.Errorf("expected one blocked agent_finished, got %+v", fin)
	}
}

func testM12DelegateNonCancelRecordErr(t *testing.T) {
	gb := &m12GoalBinder{recordFn: func(int) (bool, error) { return false, errors.New("store down") }}
	rt, h, sub := m12DelegateRTWithBinder(t, gb)
	h.Run = func(context.Context, string) error {
		h.Stats.AddUsage(10, 5, 0, 0)
		return nil
	}

	_, err := rt.runDelegateTurn(context.Background(), h, "task")
	if err == nil || !strings.Contains(err.Error(), "goal token accounting: store down") {
		t.Errorf("non-cancel accounting err = %v", err)
	}
	fin := m12AgentFinished(m12DrainSub(sub), "executor")
	if len(fin) != 1 || m12Str(fin[0].Payload, "outcome") != "blocked" {
		t.Errorf("expected one blocked agent_finished, got %+v", fin)
	}
}

func testM12DelegatePanicOverridesCancel(t *testing.T) {
	gb := &m12GoalBinder{}
	rt, h, sub := m12DelegateRTWithBinder(t, gb)
	ctx, cancel := context.WithCancel(context.Background())
	h.Run = func(context.Context, string) error {
		cancel()
		panic("delegate panic during cancel unwind")
	}

	_, err := rt.runDelegateTurn(ctx, h, "task")
	if err == nil || !strings.Contains(err.Error(), "delegate panic during cancel unwind") {
		t.Errorf("panic err = %v, want panic message surfaced", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Errorf("TurnPanicError reported as context.Canceled: %v", err)
	}
	if st := h.Stats.Snapshot().Status; st != AgentCrashed {
		t.Errorf("status = %q, want %q (panics are defects, not user cancels)", st, AgentCrashed)
	}
	fin := m12AgentFinished(m12DrainSub(sub), "executor")
	if len(fin) != 1 || m12Str(fin[0].Payload, "outcome") != "crashed" {
		t.Errorf("expected one crashed agent_finished, got %+v", fin)
	}
}

// --- runTurnFinished cancel-before-accounting ---

func TestRunTurnFinishedCancelFirstAccounting(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"cancel_record_tokens_error_uses_delta", testM12TurnFinishedCancelRecordErr},
		{"cancel_over_budget", testM12TurnFinishedCancelOver},
		{"non_cancel_over_budget_still_blocks", testM12TurnFinishedNonCancelOver},
		{"cancel_panic_overrides_cancel_outcome", testM12TurnFinishedPanicOverridesCancel},
	}
	for _, tc := range tests {
		t.Run(tc.name, tc.fn)
	}
}

func testM12TurnFinishedCancelRecordErr(t *testing.T) {
	gb := &m12GoalBinder{recordFn: func(int) (bool, error) { return true, errors.New("budget store error") }}
	rt, h, sub := m12DelegateRTWithBinder(t, gb)
	h.Stats.AddUsage(30, 20, 0, 0) // cumulative total 50; tokensBefore 20 => delta 30
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	total, err := rt.runTurnFinished(ctx, h, 20, context.Canceled)
	if total != 50 {
		t.Errorf("total = %d, want 50", total)
	}
	assertM12CancelledTurn(t, rt, h, "executor", err, sub)
	deltas := gb.deltasSnapshot()
	if len(deltas) != 1 || deltas[0] != 30 {
		t.Errorf("best-effort accrual deltas = %v, want [30] (turn delta only)", deltas)
	}
}

func testM12TurnFinishedCancelOver(t *testing.T) {
	gb := &m12GoalBinder{recordFn: func(int) (bool, error) { return true, nil }}
	rt, h, sub := m12DelegateRTWithBinder(t, gb)
	h.Stats.AddUsage(20, 10, 0, 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	total, err := rt.runTurnFinished(ctx, h, 0, context.Canceled)
	if total != 30 {
		t.Errorf("total = %d, want 30", total)
	}
	assertM12CancelledTurn(t, rt, h, "executor", err, sub)
}

func testM12TurnFinishedNonCancelOver(t *testing.T) {
	gb := &m12GoalBinder{recordFn: func(int) (bool, error) { return true, nil }}
	rt, h, sub := m12DelegateRTWithBinder(t, gb)
	h.Stats.AddUsage(20, 10, 0, 0)

	_, err := rt.runTurnFinished(context.Background(), h, 0, nil)
	if err == nil || !strings.Contains(err.Error(), "aggregate token budget exhausted") {
		t.Errorf("err = %v, want budget exhausted", err)
	}
	fin := m12AgentFinished(m12DrainSub(sub), "executor")
	if len(fin) != 1 || m12Str(fin[0].Payload, "outcome") != "blocked" {
		t.Errorf("expected one blocked agent_finished, got %+v", fin)
	}
}

func testM12TurnFinishedPanicOverridesCancel(t *testing.T) {
	gb := &m12GoalBinder{}
	rt, h, sub := m12DelegateRTWithBinder(t, gb)
	ctx, cancel := context.WithCancel(context.Background())
	h.Run = func(context.Context, string) error {
		cancel()
		panic("runTurnFinished panic during cancel")
	}

	_, err := rt.runTurn(ctx, h, "task", 0)
	if err == nil || !strings.Contains(err.Error(), "runTurnFinished panic during cancel") {
		t.Errorf("panic err = %v, want panic message surfaced", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Errorf("TurnPanicError reported as context.Canceled: %v", err)
	}
	if st := h.Stats.Snapshot().Status; st != AgentCrashed {
		t.Errorf("status = %q, want %q", st, AgentCrashed)
	}
	fin := m12AgentFinished(m12DrainSub(sub), "executor")
	if len(fin) != 1 || m12Str(fin[0].Payload, "outcome") != "crashed" {
		t.Errorf("expected one crashed agent_finished, got %+v", fin)
	}
}

// --- Full runtime fanout cancel with non-zero tokens + accounting error ---

func TestRuntime_CancelWithNonZeroTokensAndAccountingErrorRunCancelled(t *testing.T) {
	started := make(chan struct{})
	var handle *AgentHandle
	rt, pool := newM12Runtime(t, "fanout", m12SingleRole("executor"), 4, func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		h.Run = func(ctx context.Context, _ string) error {
			h.Stats.AddUsage(40, 10, 0, 0)
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}
		handle = h
		return h, nil
	})
	gb := &m12GoalBinder{recordFn: func(int) (bool, error) { return true, errors.New("budget store error") }}
	rt.SetGoalBinder(gb)
	sub := rt.Subscribe()

	runDone := make(chan error, 1)
	go func() { runDone <- rt.Run(context.Background(), "objective") }()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("executor did not start")
	}
	rt.Cancel()

	var runErr error
	select {
	case runErr = <-runDone:
	case <-time.After(time.Second):
		t.Fatal("Run did not return after Cancel")
	}
	assertM12CancelledFanoutRun(t, rt, pool, handle, gb, runErr, sub)
}

func assertM12CancelledFanoutRun(t *testing.T, rt *Runtime, pool *BoundedAgentPool, handle *AgentHandle, gb *m12GoalBinder, runErr error, sub <-chan Event) {
	t.Helper()
	if !errors.Is(runErr, context.Canceled) {
		t.Errorf("Run err = %v, want context.Canceled", runErr)
	}
	select {
	case <-rt.Done():
	default:
		t.Error("rt.Done() not closed after Run returned")
	}
	if st := handle.Stats.Snapshot().Status; st != AgentCancelled {
		t.Errorf("executor status = %q, want %q", st, AgentCancelled)
	}
	assertM12CancelledFanoutEvents(t, rt, m12DrainSub(sub))
	assertM12CancelledFanoutGoal(t, pool, gb)
}

func assertM12CancelledFanoutEvents(t *testing.T, rt *Runtime, evts []Event) {
	t.Helper()
	rf := m12RunFinished(evts)
	if rf == nil || !m12Bool(rf, "cancelled") || m12Bool(rf, "ok") {
		t.Errorf("EventRunFinished = %+v, want cancelled:true ok:false", rf)
	}
	fin := m12AgentFinished(evts, "executor")
	if len(fin) != 1 || m12Str(fin[0].Payload, "outcome") != "cancelled" {
		t.Errorf("executor agent_finished = %+v, want exactly one outcome:cancelled", fin)
	}
	if msg := rt.MessageFor("executor"); strings.Contains(msg, "DELEGATION FAILED") {
		t.Errorf("executor recorded %q on cancel", msg)
	}
}

func assertM12CancelledFanoutGoal(t *testing.T, pool *BoundedAgentPool, gb *m12GoalBinder) {
	t.Helper()
	if got := gb.deltaSum(); got != 50 {
		t.Errorf("best-effort cancel accrual sum = %d, want 50", got)
	}
	if got := gb.lastBlock(); got != "cancelled by user" {
		t.Errorf("finalizeGoal Block reason = %q, want %q", got, "cancelled by user")
	}
	if total, _ := pool.Counts(); total != 0 {
		t.Errorf("pool live total = %d, want 0", total)
	}
}

// --- DelegateAsync panic containment + deferred untrack/pool release ---

func TestRuntime_DelegateAsyncPanicSurvivesAndUntracks(t *testing.T) {
	var handles []*AgentHandle
	var panicsLeft atomic.Int32
	panicsLeft.Store(1)
	rt, pool := newM12Runtime(t, "hub", map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
		"executor":     {Model: "m"},
	}, 1, func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		h.Run = func(context.Context, string) error {
			if panicsLeft.Add(-1) == 0 {
				panic("executor kaboom")
			}
			h.AppendMessage("recovered ok")
			return nil
		}
		handles = append(handles, h)
		return h, nil
	})
	sub := rt.Subscribe()

	if _, err := rt.DelegateAsync(context.Background(), "executor", "task 1", AcquireOptions{}); err != nil {
		t.Fatalf("DelegateAsync 1: %v", err)
	}
	waitM12Pending(t, rt)

	assertM12FirstAsyncPanicOutcome(t, rt, pool, handles[0], sub)
	assertM12AsyncDelegateReusableAfterPanic(t, rt, sub)
}

func assertM12FirstAsyncPanicOutcome(t *testing.T, rt *Runtime, pool *BoundedAgentPool, h0 *AgentHandle, sub <-chan Event) {
	t.Helper()
	// untrackPending runs after pool.Release and after terminal agent_finished:
	// once WaitForDelegationsContext returns, pool and agent_finished are settled.
	if total, _ := pool.Counts(); total != 0 {
		t.Errorf("pool total after panic = %d, want 0", total)
	}
	if n := m12PendingLen(rt); n != 0 {
		t.Errorf("pending map entries after panic = %d, want 0", n)
	}
	fin1 := m12AgentFinished(m12DrainSub(sub), "executor")
	if len(fin1) != 1 {
		t.Fatalf("agent_finished after panic count = %d, want exactly 1", len(fin1))
	}
	if m12Str(fin1[0].Payload, "outcome") != "crashed" || !strings.Contains(m12Str(fin1[0].Payload, "error"), "kaboom") {
		t.Errorf("agent_finished payload = %+v, want outcome crashed with kaboom", fin1[0].Payload)
	}
	if st := h0.Stats.Snapshot().Status; st != AgentCrashed {
		t.Errorf("handle 1 status = %q, want %q", st, AgentCrashed)
	}
}

func assertM12AsyncDelegateReusableAfterPanic(t *testing.T, rt *Runtime, sub <-chan Event) {
	t.Helper()
	pool := rt.Pool()
	if _, err := rt.DelegateAsync(context.Background(), "executor", "task 2", AcquireOptions{}); err != nil {
		t.Fatalf("DelegateAsync 2 after panic: %v", err)
	}
	waitM12Pending(t, rt)
	rt.WaitForDelegations()
	fin2 := m12AgentFinished(m12DrainSub(sub), "executor")
	if len(fin2) != 1 || m12Str(fin2[0].Payload, "outcome") != "ok" {
		t.Errorf("second delegation agent_finished = %+v, want one ok", fin2)
	}
	if total, _ := pool.Counts(); total != 0 {
		t.Errorf("pool total after second delegation = %d, want 0", total)
	}
}

func TestRuntime_DelegateAsyncOuterBookkeepingPanicStillUntracksAndFinishesOnce(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"record_tokens_panic_before_finish", testM12AsyncRecordTokensPanic},
		{"store_append_panic_on_agent_finished", testM12AsyncStoreAppendPanicOnFinish},
	}
	for _, tc := range tests {
		t.Run(tc.name, tc.fn)
	}
}

func testM12AsyncRecordTokensPanic(t *testing.T) {
	rt, pool := newM12Runtime(t, "fanout", m12SingleRole("executor"), 2, func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		h.Run = func(context.Context, string) error {
			h.Stats.AddUsage(10, 5, 0, 0)
			return nil
		}
		return h, nil
	})
	rt.SetGoalBinder(&m12GoalBinder{recordFn: func(int) (bool, error) { panic("record tokens boom") }})
	sub := rt.Subscribe()

	if _, err := rt.DelegateAsync(context.Background(), "executor", "task", AcquireOptions{}); err != nil {
		t.Fatalf("DelegateAsync: %v", err)
	}
	waitM12Pending(t, rt)

	if total, _ := pool.Counts(); total != 0 {
		t.Errorf("pool total = %d, want 0", total)
	}
	if n := m12PendingLen(rt); n != 0 {
		t.Errorf("pending entries = %d, want 0", n)
	}
	fin := m12AgentFinished(m12DrainSub(sub), "executor")
	if len(fin) != 1 {
		t.Fatalf("agent_finished count = %d, want 1", len(fin))
	}
	errText := m12Str(fin[0].Payload, "error")
	if m12Str(fin[0].Payload, "outcome") != "crashed" || !strings.Contains(errText, "worker panic") || !strings.Contains(errText, "record tokens boom") {
		t.Errorf("agent_finished payload = %+v, want outcome crashed with worker panic message", fin[0].Payload)
	}
}

type m12FinishPanicStore struct {
	finishedAppends atomic.Int32
}

func (s *m12FinishPanicStore) Append(evt Event) error {
	if evt.Type == EventAgentFinished {
		s.finishedAppends.Add(1)
		panic("store append panic on agent_finished")
	}
	return nil
}

func (s *m12FinishPanicStore) Replay() ([]Event, error) { return nil, nil }
func (s *m12FinishPanicStore) Path() string             { return "" }

func testM12AsyncStoreAppendPanicOnFinish(t *testing.T) {
	rt, pool := newM12Runtime(t, "fanout", m12SingleRole("executor"), 2, func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		h.Run = func(context.Context, string) error { return nil }
		return h, nil
	})
	// Store set directly with nil sink so emit calls store.Append synchronously
	// on the delegate goroutine (exercises outer bookkeeping panic boundary).
	store := &m12FinishPanicStore{}
	rt.store = store
	sub := rt.Subscribe()

	if _, err := rt.DelegateAsync(context.Background(), "executor", "task", AcquireOptions{}); err != nil {
		t.Fatalf("DelegateAsync: %v", err)
	}
	waitM12Pending(t, rt)

	if total, _ := pool.Counts(); total != 0 {
		t.Errorf("pool total = %d, want 0", total)
	}
	if n := m12PendingLen(rt); n != 0 {
		t.Errorf("pending entries = %d, want 0", n)
	}
	// Terminal emit was already marked before r.emit; outer recover must never
	// emit a duplicate agent_finished. (Because store.Append panicked before
	// emitLive, zero events reach live subscribers — live count must be <=1.)
	if got := store.finishedAppends.Load(); got != 1 {
		t.Errorf("store EventAgentFinished append attempts = %d, want 1 (no duplicate emit)", got)
	}
	liveFin := m12AgentFinished(m12DrainSub(sub), "executor")
	if len(liveFin) > 1 {
		t.Errorf("live agent_finished count = %d, want <=1", len(liveFin))
	}
}

// --- runFanout worker panic containment ---

func TestRuntime_RunFanoutPanicContainment(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"worker_bookkeeping_panic_recovers_and_other_branch_completes", testM12FanoutBookkeepingPanic},
		{"handle_panic_branch_crashed_others_ok", testM12FanoutHandlePanic},
	}
	for _, tc := range tests {
		t.Run(tc.name, tc.fn)
	}
}

func testM12FanoutBookkeepingPanic(t *testing.T) {
	roles := map[string]config.OrchestratorRole{
		"coder":    {Model: "m"},
		"reviewer": {Model: "m"},
	}
	rt, pool := newM12Runtime(t, "fanout", roles, 4, func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		h.Run = func(context.Context, string) error {
			if role == "coder" {
				h.Stats.AddUsage(30, 20, 0, 0)
			} else {
				h.Stats.AddUsage(1, 1, 0, 0)
			}
			return nil
		}
		return h, nil
	})
	gb := &m12GoalBinder{recordFn: func(delta int) (bool, error) {
		if delta == 50 {
			panic("fanout coder accrual boom")
		}
		return false, nil
	}}
	rt.SetGoalBinder(gb)
	sub := rt.Subscribe()

	err := rt.Run(context.Background(), "objective")
	if err == nil || !strings.Contains(err.Error(), "fanout coder accrual boom") {
		t.Errorf("Run err = %v, want worker panic error recorded in fanout result", err)
	}
	if total, _ := pool.Counts(); total != 0 {
		t.Errorf("pool total = %d, want 0", total)
	}
	select {
	case <-rt.Done():
	default:
		t.Error("rt.Done() not closed")
	}
	evts := m12DrainSub(sub)
	rf := m12RunFinished(evts)
	if rf == nil || m12Bool(rf, "ok") || m12Bool(rf, "cancelled") {
		t.Errorf("EventRunFinished = %+v, want ok:false cancelled:false", rf)
	}
	revFin := m12AgentFinished(evts, "reviewer")
	if len(revFin) != 1 || m12Str(revFin[0].Payload, "outcome") != "ok" {
		t.Errorf("reviewer agent_finished = %+v, want one ok (other branch unaffected)", revFin)
	}
}

func testM12FanoutHandlePanic(t *testing.T) {
	roles := map[string]config.OrchestratorRole{
		"coder":    {Model: "m"},
		"reviewer": {Model: "m"},
	}
	handlesCh := make(chan *AgentHandle, 2)
	rt, pool := newM12Runtime(t, "fanout", roles, 4, func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		h.Run = func(context.Context, string) error {
			if role == "coder" {
				panic("coder kaboom")
			}
			return nil
		}
		handlesCh <- h
		return h, nil
	})
	sub := rt.Subscribe()

	err := rt.Run(context.Background(), "objective")
	close(handlesCh)
	statusByRole := map[string]AgentStatus{}
	for h := range handlesCh {
		statusByRole[h.Role] = h.Stats.Snapshot().Status
	}
	if statusByRole["coder"] != AgentCrashed || statusByRole["reviewer"] != AgentFinished {
		t.Errorf("handle statuses = %v, want coder crashed and reviewer finished", statusByRole)
	}
	if err == nil || !strings.Contains(err.Error(), "coder kaboom") {
		t.Errorf("Run err = %v, want coder panic error", err)
	}
	if total, _ := pool.Counts(); total != 0 {
		t.Errorf("pool total = %d, want 0", total)
	}
	evts := m12DrainSub(sub)
	coderFin := m12AgentFinished(evts, "coder")
	if len(coderFin) != 1 || m12Str(coderFin[0].Payload, "outcome") != "crashed" {
		t.Errorf("coder agent_finished = %+v, want one crashed", coderFin)
	}
	revFin := m12AgentFinished(evts, "reviewer")
	if len(revFin) != 1 || m12Str(revFin[0].Payload, "outcome") != "ok" {
		t.Errorf("reviewer agent_finished = %+v, want one ok", revFin)
	}
}

// --- closeDone once + guaranteed on Run panic ---

func TestRuntime_CloseDoneOnceAndOnPanic(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"close_done_idempotent_concurrent", testM12CloseDoneIdempotent},
		{"run_panic_still_closes_done", testM12CloseDoneOnRunPanic},
	}
	for _, tc := range tests {
		t.Run(tc.name, tc.fn)
	}
}

func testM12CloseDoneIdempotent(t *testing.T) {
	rt, _ := newM12Runtime(t, "fanout", m12SingleRole("executor"), 1, nil)
	rt.closeDone()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rt.closeDone()
		}()
	}
	wg.Wait()
	select {
	case <-rt.Done():
	default:
		t.Fatal("Done() not closed after closeDone()")
	}
}

func testM12CloseDoneOnRunPanic(t *testing.T) {
	rt, _ := newM12Runtime(t, "fanout", m12SingleRole("executor"), 2, func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		h.Run = func(context.Context, string) error { return nil }
		return h, nil
	})
	rt.SetGoalBinder(&m12GoalBinder{completeFn: func(string) error { panic("complete panic inside Run") }})

	runExited := make(chan struct{})
	go func() {
		defer close(runExited)
		defer func() { _ = recover() }()
		_ = rt.Run(context.Background(), "objective")
	}()
	select {
	case <-runExited:
	case <-time.After(time.Second):
		t.Fatal("Run did not unwind")
	}

	select {
	case <-rt.Done():
	case <-time.After(200 * time.Millisecond):
		t.Error("Done() not closed after Run panic (waiters on rt.Done() would hang)")
	}
}
