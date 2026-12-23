// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
)

func primeLifecycleForReplayTest(rt *Runtime) {
	rt.emitLive(Event{Type: EventRunStarted, AgentID: "", Role: "", Payload: map[string]any{"objective": "build"}})
	rt.emitLive(Event{Type: EventAgentStarted, AgentID: "orchestrator-1", Role: "orchestrator"})
	rt.emitLive(Event{Type: EventAgentStarted, AgentID: "executor-2", Role: "executor"})
	rt.emitLive(Event{Type: EventAgentStarted, AgentID: "executor-done", Role: "executor"})
	rt.emitLive(Event{Type: EventAgentFinished, AgentID: "executor-done", Role: "executor", Payload: map[string]any{"outcome": "ok"}})
	// A repeated start for the same active handle must not duplicate baseline rows.
	rt.emitLive(Event{Type: EventAgentStarted, AgentID: "orchestrator-1", Role: "orchestrator"})
}

func drainReplayBufferedEvents(ch <-chan Event) []Event {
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

func assertBaselineTypesAndIDs(t *testing.T, got []Event, wantAgents []string) {
	t.Helper()
	wantLen := 1 + len(wantAgents)
	if len(got) != wantLen {
		t.Fatalf("baseline event count = %d (%+v), want %d", len(got), got, wantLen)
	}
	if got[0].Type != EventRunStarted {
		t.Fatalf("baseline[0].Type = %q, want %q", got[0].Type, EventRunStarted)
	}
	for i, wantID := range wantAgents {
		ev := got[i+1]
		if ev.Type != EventAgentStarted || ev.AgentID != wantID {
			t.Errorf("baseline[%d] = (%q, %q), want (%q, %q)", i+1, ev.Type, ev.AgentID, EventAgentStarted, wantID)
		}
	}
}

func TestRuntime_SubscribeReplayPrimesActiveLifecycleInOrder(t *testing.T) {
	rt := newSubTestRuntime(t)
	primeLifecycleForReplayTest(rt)

	sub := rt.SubscribeReplay()
	t.Cleanup(func() { rt.Unsubscribe(sub) })
	if rt.SubscriberCount() != 1 {
		t.Fatalf("SubscriberCount = %d, want 1", rt.SubscriberCount())
	}
	assertBaselineTypesAndIDs(t, drainReplayBufferedEvents(sub), []string{"orchestrator-1", "executor-2"})

	// Live events emitted after SubscribeReplay follow baseline with no duplicates.
	rt.emitLive(Event{Type: EventAgentToolCall, AgentID: "orchestrator-1", Role: "orchestrator", Payload: map[string]any{"k": "live"}})
	rt.Unsubscribe(sub)
	rest := drainReplayBufferedEvents(sub)
	if len(rest) != 1 || rest[0].Type != EventAgentToolCall || rest[0].Payload["k"] != "live" {
		t.Fatalf("live tail after baseline = %+v, want single EventAgentToolCall", rest)
	}
	if rt.SubscriberCount() != 0 {
		t.Fatalf("SubscriberCount after Unsubscribe = %d, want 0", rt.SubscriberCount())
	}

	// After executor-2 finishes, a new replay subscriber only gets active handles.
	rt.emitLive(Event{Type: EventAgentFinished, AgentID: "executor-2", Role: "executor", Payload: map[string]any{"outcome": "ok"}})
	sub2 := rt.SubscribeReplay()
	defer rt.Unsubscribe(sub2)
	assertBaselineTypesAndIDs(t, drainReplayBufferedEvents(sub2), []string{"orchestrator-1"})
}

func TestRuntime_SubscribeReplayAfterRunFinishedNotPrimed(t *testing.T) {
	rt := newSubTestRuntime(t)
	rt.emitLive(Event{Type: EventRunStarted, Payload: map[string]any{"objective": "build"}})
	rt.emitLive(Event{Type: EventAgentStarted, AgentID: "orchestrator-1", Role: "orchestrator"})
	rt.emitLive(Event{Type: EventRunFinished, Payload: map[string]any{"ok": true}})

	sub := rt.SubscribeReplay()
	defer rt.Unsubscribe(sub)
	if got := drainReplayBufferedEvents(sub); len(got) != 0 {
		t.Fatalf("baseline after run_finished = %+v, want empty", got)
	}
}

func TestRuntime_SubscribeReplayAfterCloseBusReturnsClosedChannel(t *testing.T) {
	rt := newSubTestRuntime(t)
	rt.emitLive(Event{Type: EventRunStarted, Payload: map[string]any{"objective": "build"}})
	rt.emitLive(Event{Type: EventAgentStarted, AgentID: "orchestrator-1", Role: "orchestrator"})
	rt.closeBus()
	before := rt.SubscriberCount()

	sub := rt.SubscribeReplay()
	if _, ok := <-sub; ok {
		t.Fatal("SubscribeReplay after closeBus must return already-closed channel")
	}
	if got := rt.SubscriberCount(); got != before {
		t.Fatalf("SubscriberCount after closed SubscribeReplay = %d, want %d", got, before)
	}
}

func TestRuntime_SubscribeReplayConcurrentFanoutStrictOrder(t *testing.T) {
	rt := newSubTestRuntime(t)
	var tok atomic.Int64
	emitTok := func(ev Event) {
		ev.Payload = map[string]any{"tok": tok.Add(1)}
		rt.emitLive(ev)
	}
	emitTok(Event{Type: EventRunStarted})

	// Single emitter goroutine (main) keeps tok order identical to fanout order
	// while 16 concurrent subscribers hammer SubscribeReplay/Unsubscribe.
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iter := 0; iter < 20; iter++ {
				ch := rt.SubscribeReplay()
				rt.Unsubscribe(ch)
				assertReplayHandoffIntegrity(t, ch)
			}
		}()
	}
	for i := 0; i < 200; i++ {
		id := fmt.Sprintf("agent-%d", i%4)
		emitTok(Event{Type: EventAgentStarted, AgentID: id, Role: "executor"})
		emitTok(Event{Type: EventAgentMessage, AgentID: id})
		if i%5 == 0 {
			emitTok(Event{Type: EventAgentFinished, AgentID: id, Role: "executor"})
		}
		runtime.Gosched()
	}
	wg.Wait()
}

type replayHandoffState struct {
	seen        map[int64]bool
	lastMsgTok  int64
	sawRunStart bool
}

func (s *replayHandoffState) checkUniqueTok(t *testing.T, seq int64) bool {
	t.Helper()
	if s.seen[seq] {
		t.Errorf("duplicate tok %d delivered in same subscription", seq)
		return false
	}
	s.seen[seq] = true
	return true
}

func (s *replayHandoffState) checkOrder(t *testing.T, typ EventType, seq int64) bool {
	t.Helper()
	if typ == EventRunStarted {
		s.sawRunStart = true
	}
	if typ == EventAgentStarted && !s.sawRunStart {
		t.Errorf("agent_started delivered before run_started in baseline")
		return false
	}
	if typ == EventAgentMessage && seq <= s.lastMsgTok {
		t.Errorf("non-increasing live message tok %d after %d", seq, s.lastMsgTok)
		return false
	}
	if typ == EventAgentMessage {
		s.lastMsgTok = seq
	}
	return true
}

// assertReplayHandoffIntegrity verifies every token is delivered at most once
// (no baseline/live overlap duplication), live agent_message tokens strictly
// increase (live fanout order preserved after atomic handoff), and run_started
// precedes all baseline agent_started events. Active agent_started entries in
// baseline may carry older tokens in arbitrary cross-agent slot order.
func assertReplayHandoffIntegrity(t *testing.T, ch <-chan Event) {
	t.Helper()
	st := replayHandoffState{seen: make(map[int64]bool)}
	count := 0
	for ev := range ch {
		seq, ok := ev.Payload["tok"].(int64)
		if !ok || !st.checkUniqueTok(t, seq) || !st.checkOrder(t, ev.Type, seq) {
			return
		}
		count++
	}
	if count == 0 {
		t.Error("expected non-empty primed baseline before close")
	}
}
