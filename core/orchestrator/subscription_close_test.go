// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
)

func newSubTestRuntime(t *testing.T) *Runtime {
	t.Helper()
	cfg := config.OrchestratorConfig{Roles: map[string]config.OrchestratorRole{"coder": {Model: "m"}}}
	rt, err := NewRuntime(cfg, NewBoundedAgentPool(cfg, nopFactory()), nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rt.SetIDGenerator(func() string { return "run-sub-close" })
	t.Cleanup(rt.Stop)
	return rt
}

// drainUntilClosed reads ch until it is closed (ok == false), returning all
// received events and whether closure was observed before the timeout.
func drainUntilClosed(ch <-chan Event, timeout time.Duration) ([]Event, bool) {
	var out []Event
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return out, true
			}
			out = append(out, ev)
		case <-timer.C:
			return out, false
		}
	}
}

func countType(events []Event, typ EventType) int {
	n := 0
	for _, ev := range events {
		if ev.Type == typ {
			n++
		}
	}
	return n
}

func testCloseBusClosesAllSubsAfterFanout(t *testing.T) {
	rt := newSubTestRuntime(t)
	sub1 := rt.Subscribe()
	sub2 := rt.Subscribe()

	// Final fanout immediately before closeBus (mirrors run_finished in Run).
	rt.emitLive(Event{Type: EventRunFinished, RunID: "run-sub-close", Payload: map[string]any{"ok": true}})
	rt.closeBus()
	rt.closeBus() // idempotent

	got1, closed1 := drainUntilClosed(sub1, 500*time.Millisecond)
	got2, closed2 := drainUntilClosed(sub2, 500*time.Millisecond)
	if !closed1 || !closed2 {
		t.Errorf("closeBus did not close all subscriber channels (sub1 closed=%v, sub2 closed=%v)", closed1, closed2)
	}
	if countType(got1, EventRunFinished) != 1 || countType(got2, EventRunFinished) != 1 {
		t.Errorf("subscribers did not receive final fanout before close: sub1 run_finished=%d sub2 run_finished=%d", countType(got1, EventRunFinished), countType(got2, EventRunFinished))
	}
	if len(got1) > 0 && got1[0].Type != EventRunFinished {
		t.Errorf("run_finished was not delivered before close: first event = %v", got1[0].Type)
	}
	if len(rt.subs) != 0 {
		t.Errorf("len(r.subs) = %d after closeBus, want 0", len(rt.subs))
	}
}

func testSubscribeAfterCloseBusIsClosedAndUnregistered(t *testing.T) {
	rt := newSubTestRuntime(t)
	rt.closeBus()
	sub := rt.Subscribe()
	_, closed := drainUntilClosed(sub, 200*time.Millisecond)
	if !closed {
		t.Errorf("Subscribe() after closeBus returned an open channel; want already-closed")
	}
	if len(rt.subs) != 0 {
		t.Errorf("len(r.subs) = %d after post-close Subscribe, want 0", len(rt.subs))
	}
}

func testRunTeardownClosesSubsBeforeDone(t *testing.T) {
	cfg := config.OrchestratorConfig{
		Roles:    map[string]config.OrchestratorRole{"coder": {Model: "m"}},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "fanout"},
	}
	var rptr *Runtime
	fac2 := func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("coder-1", role, model)
		h.Run = func(_ context.Context, _ string) error {
			rptr.RecordAgentThinking(h, "thinking tail")
			rptr.RecordAgentMessage(h, "answer tail")
			return nil
		}
		return h, nil
	}
	pool := NewBoundedAgentPool(cfg, fac2)
	rt, err := NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rptr = rt
	defer rt.Stop()

	sub := rt.Subscribe()
	if err := rt.Run(context.Background(), "objective"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	got, closed := drainUntilClosed(sub, 500*time.Millisecond)
	assertRunTeardownSubEvents(t, got, closed)
	if gotCount := rt.SubscriberCount(); gotCount != 0 || len(rt.subs) != 0 {
		t.Errorf("len(r.subs) after Run = %d (count=%d), want 0", len(rt.subs), gotCount)
	}
	select {
	case <-rt.Done():
	default:
		t.Error("rt.Done() not closed (M1.2 closeDone guarantee regressed)")
	}
}

func lastTextEventIndex(got []Event) int {
	last := -1
	for i, ev := range got {
		if ev.Type == EventAgentThinking || ev.Type == EventAgentMessage {
			last = i
		}
	}
	return last
}

func assertRunTeardownSubEvents(t *testing.T, got []Event, closed bool) {
	t.Helper()
	if !closed {
		t.Errorf("Run teardown did not close Subscribe() channel")
	}
	if countType(got, EventRunFinished) != 1 {
		t.Errorf("sub channel run_finished count = %d, want 1 (events: %v)", countType(got, EventRunFinished), eventTypesFor(got))
	}
	if countType(got, EventAgentThinking) == 0 || countType(got, EventAgentMessage) == 0 {
		t.Errorf("sub channel missing thinking/message before close: types=%v", eventTypesFor(got))
	}
	// Coalesced text must precede run_finished on subscriber stream.
	runFinIdx := firstEventIndex(got, EventRunFinished, "")
	lastTextIdx := lastTextEventIndex(got)
	if runFinIdx == -1 || lastTextIdx == -1 || lastTextIdx > runFinIdx {
		t.Errorf("coalesced text must appear before run_finished: lastTextIdx=%d runFinIdx=%d", lastTextIdx, runFinIdx)
	}
}

type chanList struct {
	mu sync.Mutex
	cs []<-chan Event
}

func (l *chanList) add(ch <-chan Event) {
	l.mu.Lock()
	l.cs = append(l.cs, ch)
	l.mu.Unlock()
}

func (l *chanList) openCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	open := 0
	for _, ch := range l.cs {
		if !chanDrainsToClosed(ch) {
			open++
		}
	}
	return open
}

func chanDrainsToClosed(ch <-chan Event) bool {
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return true
			}
		default:
			return false
		}
	}
}

func runSubChurnWorker(rt *Runtime, iterations int, allCh *chanList, wg *sync.WaitGroup) {
	defer wg.Done()
	for i := 0; i < iterations; i++ {
		allCh.add(rt.Subscribe())
	}
}

func runEmitChurnWorker(rt *Runtime, iterations int, wg *sync.WaitGroup) {
	defer wg.Done()
	for i := 0; i < iterations; i++ {
		rt.emitLive(Event{Type: EventAgentStats, AgentID: "coder-1", Role: "coder", Payload: map[string]any{"n": i}})
		rt.RecordAgentToolCall(&AgentHandle{ID: "coder-1", Role: "coder"}, "bash", "{}", "c", true)
	}
}

func testConcurrentSubscribeEmitCloseBusStress(t *testing.T) {
	rt := newSubTestRuntime(t)
	var allCh chanList
	var wg sync.WaitGroup
	for w := 0; w < 6; w++ {
		wg.Add(1)
		go runSubChurnWorker(rt, 150, &allCh, &wg)
	}
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go runEmitChurnWorker(rt, 200, &wg)
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	rt.closeBus()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("concurrent Subscribe/emit stress did not finish")
	}
	rt.closeBus()

	if len(rt.subs) != 0 {
		t.Errorf("len(r.subs) after concurrent closeBus = %d, want 0", len(rt.subs))
	}
	if open := allCh.openCount(); open != 0 {
		t.Errorf("%d Subscribe channels were still open after closeBus, want 0", open)
	}
}

func TestRuntimeCloseBus_SubscriberLifecycle(t *testing.T) {
	t.Run("closeBus_closes_all_subs_after_final_fanout", testCloseBusClosesAllSubsAfterFanout)
	t.Run("subscribe_after_closebus_closed", testSubscribeAfterCloseBusIsClosedAndUnregistered)
	t.Run("run_teardown_closes_subs_before_done", testRunTeardownClosesSubsBeforeDone)
	t.Run("concurrent_subscribe_emit_closebus_stress", testConcurrentSubscribeEmitCloseBusStress)
}
