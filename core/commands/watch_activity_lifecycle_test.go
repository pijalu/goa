// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"context"
	"testing"
	"time"

	"github.com/pijalu/goa/core/orchestrator"
)

func runWatchActivityDirect(t *testing.T, rt *orchestrator.Runtime, events <-chan orchestrator.Event, activityTimeout time.Duration, deadline time.Time) (context.Context, context.CancelFunc, <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchActivity(ctx, cancel, rt, events, activityTimeout, deadline)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("watchActivity goroutine did not exit during cleanup")
		}
	})
	return ctx, cancel, done
}

func testWatchDirectStallUnsubscribesBeforeCancel(t *testing.T) {
	rt := newWatchActivityRuntime(t)
	events := rt.Subscribe()
	ctx, _, done := runWatchActivityDirect(t, rt, events, 40*time.Millisecond, time.Now().Add(time.Second))

	select {
	case <-ctx.Done():
	case <-time.After(1 * time.Second):
		t.Fatal("watchActivity did not cancel on inactivity")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watchActivity did not return after cancelling ctx")
	}
	if got := rt.SubscriberCount(); got != 0 {
		t.Errorf("SubscriberCount after direct watchActivity exit = %d, want 0", got)
	}
	// Unsubscribe closes events channel (observable from commands package).
	if _, ok := <-events; ok {
		t.Errorf("events channel still open after watchActivity Unsubscribe")
	}
	if ctx.Err() != context.Canceled {
		t.Errorf("ctx.Err() = %v, want context.Canceled", ctx.Err())
	}
}

func testWatchDirectClosedEventsOkGuardNoSpin(t *testing.T) {
	rt := newWatchActivityRuntime(t)
	events := rt.Subscribe()
	// Close the subscription channel while rt.Done() is still OPEN (mirrors closeBus
	// running before closeDone in Run teardown). watchActivity must exit via ok guard
	// (not spin on closed sub and not hang on rt.Done()). closeBus closing all subs
	// is covered in package orchestrator's TestRuntimeCloseBus_SubscriberLifecycle.
	select {
	case <-rt.Done():
		t.Fatal("precondition failed: rt.Done() unexpectedly already closed")
	default:
	}
	ctx, _, done := runWatchActivityDirect(t, rt, events, time.Second, time.Now().Add(time.Second))
	rt.Unsubscribe(events)

	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("watchActivity did not exit on closed sub channel (missing ok guard causes spin)")
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Error("watchActivity did not cancel ctx on exit")
	}
	if got := rt.SubscriberCount(); got != 0 {
		t.Errorf("SubscriberCount after sub close exit = %d, want 0", got)
	}
}

func testWatchDirectLastActivityExtendsLifeAtomically(t *testing.T) {
	rt := newWatchActivityRuntime(t)
	events := rt.Subscribe()
	// activityTimeout 30ms (tick 7.5ms); emit every 6ms for 6 ticks (36ms > 30ms):
	// a non-resetting timer would cancel at 30ms, atomic lastActivity must not.
	ctx, _, done := runWatchActivityDirect(t, rt, events, 30*time.Millisecond, time.Now().Add(5*time.Second))

	h := &orchestrator.AgentHandle{ID: "coder-1", Role: "coder"}
	emitTicker := time.NewTicker(6 * time.Millisecond)
	defer emitTicker.Stop()
	for i := 0; i < 6; i++ {
		select {
		case <-emitTicker.C:
			rt.RecordAgentToolCall(h, "bash", "{}", "c-live", true)
		case <-ctx.Done():
			t.Fatalf("context cancelled at tick %d despite ongoing activity (want reset via lastActivity)", i)
		}
	}
	// Immediately after last activity, still within timeout window → alive.
	select {
	case <-ctx.Done():
		t.Fatal("context cancelled right after activity event")
	default:
	}
	// Now stop emitting and expect stall cancellation within timeout + slack.
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("context never cancelled after events stopped (stall detection broken)")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watchActivity goroutine did not exit after stall cancel")
	}
	if got := rt.SubscriberCount(); got != 0 {
		t.Errorf("SubscriberCount after stall exit = %d, want 0", got)
	}
}

func testWatchDirectConcurrentEmitAndCancelRaceFree(t *testing.T) {
	rt := newWatchActivityRuntime(t)
	events := rt.Subscribe()
	// Small activity timeout + concurrent producers + external cancel → stress atomics + Unsubscribe race.
	_, cancel, done := runWatchActivityDirect(t, rt, events, 30*time.Millisecond, time.Now().Add(5*time.Second))

	producerDone := make(chan struct{})
	go func() {
		defer close(producerDone)
		h := &orchestrator.AgentHandle{ID: "coder-1", Role: "coder"}
		for i := 0; i < 300; i++ {
			rt.RecordAgentToolCall(h, "bash", "{}", "c-live", true)
		}
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watchActivity hung on external ctx cancel")
	}
	<-producerDone
	if got := rt.SubscriberCount(); got != 0 {
		t.Errorf("SubscriberCount after cancel race = %d, want 0", got)
	}
}

func TestWatchActivity_LifecycleContracts(t *testing.T) {
	t.Run("stall_unsubscribes_before_cancel", testWatchDirectStallUnsubscribesBeforeCancel)
	t.Run("closed_events_ok_guard_no_spin", testWatchDirectClosedEventsOkGuardNoSpin)
	t.Run("last_activity_extends_life_atomically", testWatchDirectLastActivityExtendsLifeAtomically)
	t.Run("concurrent_emit_and_cancel_race_free", testWatchDirectConcurrentEmitAndCancelRaceFree)
}
