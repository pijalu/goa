// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
)

func newLeftoverSteerRuntime(t *testing.T, loopActive bool) *Runtime {
	t.Helper()
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
		"executor":     {Model: "m"},
	})
	rt := newSteerTestRuntime(t, cfg, plainSteerHandleFactory)
	rt.loopMu.Lock()
	rt.loopActive = loopActive
	rt.loopMu.Unlock()
	t.Cleanup(func() { rt.Stop() })
	return rt
}

func orchInboxSnapshotLeftover(r *Runtime) []string {
	r.orchSteerMu.Lock()
	defer r.orchSteerMu.Unlock()
	return append([]string(nil), r.orchSteer...)
}

func drainBufferedOrchCoreEvents(ch <-chan Event) []Event {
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

func countOrchEventsByType(events []Event, typ EventType) int {
	n := 0
	for _, ev := range events {
		if ev.Type == typ {
			n++
		}
	}
	return n
}

func countSteeredPayload(events []Event, texts ...string) int {
	want := map[string]int{}
	for _, s := range texts {
		want[s]++
	}
	n := 0
	for _, ev := range events {
		if ev.Type != EventAgentSteered {
			continue
		}
		text, _ := ev.Payload["text"].(string)
		if want[text] > 0 {
			want[text]--
			n++
		}
	}
	return n
}

func TestRunDelegateTurn_LeftoverSteeringRequeuedOnSuccessNotCancel(t *testing.T) {
	t.Run("non_cancel_requeues_leftovers_once", testLeftoverRequeueNonCancelOnce)
	t.Run("non_cancel_crash_still_requeues_leftover", testLeftoverRequeueNonCancelCrash)
	t.Run("context_cancel_with_run_error_not_requeued", testLeftoverRequeueCancelError)
	t.Run("context_cancel_with_nil_run_error_not_requeued", testLeftoverRequeueCancelNilRunErr)
	t.Run("loop_inactive_does_not_orphan_in_inbox", testLeftoverRequeueLoopInactive)
}

func testLeftoverRequeueNonCancelOnce(t *testing.T) {
	rt := newLeftoverSteerRuntime(t, true)
	sub := rt.Subscribe()
	ctx := context.Background()
	h, err := rt.pool.Acquire(ctx, "executor", AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	defer rt.pool.Release(h)

	h.Steer("early steer")
	var promptSeen string
	h.Run = func(_ context.Context, prompt string) error {
		promptSeen = prompt
		h.Steer("late steer one")
		h.Steer("late steer two")
		h.AppendMessage("specialist ok")
		return nil
	}

	msg, err := rt.runDelegateTurn(ctx, h, "base task")
	if err != nil {
		t.Fatalf("runDelegateTurn err = %v, want nil", err)
	}
	if msg != "specialist ok" {
		t.Errorf("msg = %q, want %q", msg, "specialist ok")
	}
	if !strings.Contains(promptSeen, "early steer") {
		t.Errorf("RunTurn did not flush pre-turn steering into prompt: %q", promptSeen)
	}
	if left := h.DrainSteering(); len(left) != 0 {
		t.Errorf("specialist handle still holds leftover steering after requeue: %v", left)
	}
	gotInbox := orchInboxSnapshotLeftover(rt)
	wantInbox := []string{"late steer one", "late steer two"}
	if !reflect.DeepEqual(gotInbox, wantInbox) {
		t.Errorf("coordinator inbox after non-cancel leftover requeue = %v, want %v", gotInbox, wantInbox)
	}
	if n := len(rt.steerWake); n != 1 {
		t.Errorf("steerWake pending tokens = %d, want 1 (signalSteerWake called once after requeue)", n)
	}
	assertLeftoverMovedToCoordinatorOnce(t, rt, sub)
}

func assertLeftoverMovedToCoordinatorOnce(t *testing.T, rt *Runtime, sub <-chan Event) {
	t.Helper()
	rt.drainSteerWake()
	coord := NewAgentHandle("orchestrator-1", rt.coordinatorRole(), "m")
	rt.drainOrchestratorSteering(coord)
	if got, want := coord.DrainSteering(), []string{"late steer one", "late steer two"}; !reflect.DeepEqual(got, want) {
		t.Errorf("coordinator handle steering after drainOrchestratorSteering = %v, want %v", got, want)
	}
	if got := orchInboxLen(rt); got != 0 {
		t.Errorf("loop inbox len after drain = %d, want 0", got)
	}
	// A second boundary drain must not re-emit or duplicate already-moved items.
	rt.drainOrchestratorSteering(coord)
	events := drainBufferedOrchCoreEvents(sub)
	if n := countSteeredPayload(events, "late steer one", "late steer two"); n != 2 {
		t.Errorf("EventAgentSteered count for requeued items = %d, want exactly 2 (events: %+v)", n, events)
	}
	if n := countOrchEventsByType(events, EventAgentSteered); n != 2 {
		t.Errorf("total EventAgentSteered count = %d, want 2 (early steer was consumed into prompt, not re-emitted)", n)
	}
}

func testLeftoverRequeueNonCancelCrash(t *testing.T) {
	rt := newLeftoverSteerRuntime(t, true)
	sub := rt.Subscribe()
	ctx := context.Background()
	h := NewAgentHandle("executor-9", "executor", "m")
	h.Run = func(_ context.Context, _ string) error {
		h.Steer("crash leftover steer")
		return errors.New("provider stream exploded")
	}

	_, err := rt.runDelegateTurn(ctx, h, "task")
	if err == nil {
		t.Fatal("runDelegateTurn error = nil, want non-nil for crashed turn")
	}
	if got, want := orchInboxSnapshotLeftover(rt), []string{"crash leftover steer"}; !reflect.DeepEqual(got, want) {
		t.Errorf("non-cancel crash leftover inbox = %v, want %v", got, want)
	}
	events := drainBufferedOrchCoreEvents(sub)
	foundCrashed := false
	for _, ev := range events {
		if ev.Type == EventAgentFinished {
			outcome, _ := ev.Payload["outcome"].(string)
			if outcome != "crashed" {
				t.Errorf("agent_finished outcome = %q, want crashed (M1.2 outcome order undisturbed)", outcome)
			}
			foundCrashed = true
		}
	}
	if !foundCrashed {
		t.Error("no EventAgentFinished emitted for crashed turn")
	}
}

func testLeftoverRequeueCancelError(t *testing.T) {
	rt := newLeftoverSteerRuntime(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := NewAgentHandle("executor-10", "executor", "m")
	h.Run = func(_ context.Context, _ string) error {
		h.Steer("cancel leftover steer")
		cancel()
		return context.Canceled
	}

	_, err := rt.runDelegateTurn(ctx, h, "task")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("runDelegateTurn err = %v, want wrapped context.Canceled", err)
	}
	assertNoLeftoverRequeuedOnCancel(t, rt)
	if st := h.Stats.Snapshot().Status; st != AgentCancelled {
		t.Errorf("handle status = %q, want %q", st, AgentCancelled)
	}
}

func testLeftoverRequeueCancelNilRunErr(t *testing.T) {
	rt := newLeftoverSteerRuntime(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := NewAgentHandle("executor-11", "executor", "m")
	h.Run = func(_ context.Context, _ string) error {
		h.Steer("cancel nil-err leftover")
		cancel()
		return nil
	}

	_, _ = rt.runDelegateTurn(ctx, h, "task")
	assertNoLeftoverRequeuedOnCancel(t, rt)
}

func assertNoLeftoverRequeuedOnCancel(t *testing.T, rt *Runtime) {
	t.Helper()
	if got := orchInboxSnapshotLeftover(rt); len(got) != 0 {
		t.Errorf("r.orchSteer on cancel = %v, want empty (never requeue on cancel)", got)
	}
	if n := len(rt.steerWake); n != 0 {
		t.Errorf("steerWake tokens on cancel = %d, want 0", n)
	}
}

func testLeftoverRequeueLoopInactive(t *testing.T) {
	rt := newLeftoverSteerRuntime(t, false)
	ctx := context.Background()
	h := NewAgentHandle("executor-12", "executor", "m")
	h.Run = func(_ context.Context, _ string) error {
		h.Steer("idle leftover")
		return nil
	}

	if _, err := rt.runDelegateTurn(ctx, h, "task"); err != nil {
		t.Fatalf("runDelegateTurn err = %v, want nil", err)
	}
	assertNoLeftoverRequeuedOnCancel(t, rt)
}

// TestRuntime_LeftoverDelegateSteeringReachesNextCoordinatorPrompt proves the
// full loop path: steering left in a specialist's queue after its final stream
// window reaches the very next coordinator RunTurn prompt exactly once and the
// loop still terminates cleanly.
func TestRuntime_LeftoverDelegateSteeringReachesNextCoordinatorPrompt(t *testing.T) {
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
		"executor":     {Model: "m"},
	})
	coordPrompts := make(chan string, 8)
	var rt *Runtime
	factory := func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		if role == "executor" {
			h.Run = func(_ context.Context, _ string) error {
				// Steering arrives in the final stream window: after RunTurn's
				// pre-run flush and after any mid-turn SteeringSource drain.
				h.Steer("late window steer")
				h.AppendMessage("STATUS: PASS\nexecutor finished")
				return nil
			}
			return h, nil
		}
		turn := 0
		h.Run = func(ctx context.Context, prompt string) error {
			turn++
			coordPrompts <- prompt
			if turn == 1 {
				_, err := rt.DelegateAsync(ctx, "executor", "specialist work", AcquireOptions{})
				return err
			}
			return nil
		}
		return h, nil
	}
	pool := NewBoundedAgentPool(cfg, factory)
	var err error
	rt, err = NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() {
		runDone <- rt.Run(ctx, "ship feature")
		close(runDone)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-runDone:
		case <-time.After(2 * time.Second):
		}
	})

	_ = recvSteerPrompt(t, coordPrompts, 2*time.Second)
	nextPrompt := recvSteerPrompt(t, coordPrompts, 2*time.Second)
	if n := strings.Count(nextPrompt, "late window steer"); n != 1 {
		t.Errorf("next coordinator Run prompt contains leftover steering %d times, want exactly 1:\n%s", n, nextPrompt)
	}
	select {
	case runErr := <-runDone:
		if runErr != nil {
			t.Errorf("rt.Run err = %v, want nil", runErr)
		}
	case <-time.After(2 * time.Second):
		t.Error("rt.Run did not finish after leftover-steered coordinator reply (loop orphaned or spinning)")
	}
}

// TestReplaySnapshot_IgnoresSteeringDrainedEvents pins run_snapshot.go safety:
// drained-steering consumption notifications never alter PendingSteering or
// assistant Messages on replay, and EventAgentSteered keeps its durable enqueue
// semantics.
func TestReplaySnapshot_IgnoresSteeringDrainedEvents(t *testing.T) {
	store := NewFileEventStore(t.TempDir(), "run-drain-guard")
	defer store.Close()

	events := []Event{
		{Type: EventRunStarted, RunID: "run-drain-guard", Payload: map[string]any{"topology": "hub", "objective": "o"}},
		{Type: EventAgentStarted, RunID: "run-drain-guard", AgentID: "e-1", Role: "executor", Model: "m"},
		{Type: EventAgentSteered, RunID: "run-drain-guard", AgentID: "e-1", Role: "executor", Payload: map[string]any{"from": "user", "text": "steer text"}},
		{Type: EventAgentSteeringDrained, RunID: "run-drain-guard", AgentID: "e-1", Role: "executor", Payload: map[string]any{"text": "steer text"}},
	}
	for _, ev := range events {
		if err := store.Append(ev); err != nil {
			t.Fatalf("Append(%s): %v", ev.Type, err)
		}
	}

	snap, err := ReplaySnapshot(store)
	if err != nil {
		t.Fatalf("ReplaySnapshot: %v", err)
	}
	a := snap.Agents["e-1"]
	if a == nil {
		t.Fatal("replayed snapshot missing agent e-1")
	}
	if !reflect.DeepEqual(a.PendingSteering, []string{"steer text"}) {
		t.Errorf("PendingSteering = %v, want [steer text] (unchanged enqueue semantics)", a.PendingSteering)
	}
	if len(a.Messages) != 0 {
		t.Errorf("replayed Messages = %v, want empty (drained steering is not assistant message)", a.Messages)
	}
}
