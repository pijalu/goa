// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"sync"
	"testing"
	"time"
)

func assertSubClosedAfterBuffered(t *testing.T, sub <-chan Event) {
	t.Helper()
	// Buffered event delivered before close; then ok == false.
	ev, ok := <-sub
	if !ok || ev.Payload["k"] != "buffered" {
		t.Errorf("buffered event before closed not delivered: ev=%+v ok=%v", ev, ok)
	}
	if _, ok := <-sub; ok {
		t.Errorf("Unsubscribe did not close subscriber channel")
	}
}

func assertRemainingSubLive(t *testing.T, rt *Runtime, sub2 <-chan Event) {
	t.Helper()
	// sub2 also buffered the pre-Unsubscribe event, then receives new live events.
	if evPre, okPre := <-sub2; !okPre || evPre.Payload["k"] != "buffered" {
		t.Errorf("sub2 buffered event before Unsubscribe = %+v ok=%v, want buffered", evPre, okPre)
	}
	rt.emitLive(Event{Type: EventAgentStats, Payload: map[string]any{"k": "second"}})
	select {
	case ev2, ok2 := <-sub2:
		if !ok2 || ev2.Payload["k"] != "second" {
			t.Errorf("remaining subscriber not delivered event: %+v ok=%v", ev2, ok2)
		}
	case <-time.After(time.Second):
		t.Error("remaining subscriber channel did not receive event after other unsubscribed")
	}
}

func testUnsubscribeRemovesClosesIdempotent(t *testing.T) {
	rt := newSubTestRuntime(t)
	sub1 := rt.Subscribe()
	sub2 := rt.Subscribe()

	rt.emitLive(Event{Type: EventAgentStats, Payload: map[string]any{"k": "buffered"}})
	if got := rt.SubscriberCount(); got != 2 || len(rt.subs) != 2 {
		t.Fatalf("initial subscriber counts = %d / %d, want 2 / 2", got, len(rt.subs))
	}

	rt.Unsubscribe(sub1)

	if got := rt.SubscriberCount(); got != 1 || len(rt.subs) != 1 {
		t.Errorf("subscriber count after Unsubscribe = %d / %d, want 1 / 1", got, len(rt.subs))
	}
	assertSubClosedAfterBuffered(t, sub1)

	// Idempotent: second Unsubscribe and nil Unsubscribe are safe no-ops.
	rt.Unsubscribe(sub1)
	rt.Unsubscribe(nil)
	if got := rt.SubscriberCount(); got != 1 {
		t.Errorf("idempotent Unsubscribe changed subscriber count to %d, want 1", got)
	}

	assertRemainingSubLive(t, rt, sub2)
	rt.Unsubscribe(sub2)
	if rt.SubscriberCount() != 0 {
		t.Errorf("final SubscriberCount = %d, want 0", rt.SubscriberCount())
	}
}

func testUnsubscribeAroundCloseBus(t *testing.T) {
	rt := newSubTestRuntime(t)
	sub1 := rt.Subscribe()
	sub2 := rt.Subscribe()

	rt.Unsubscribe(sub1)
	rt.Unsubscribe(sub1) // already unsubscribed before closeBus
	rt.closeBus()
	rt.Unsubscribe(sub1) // after closeBus: no double-close panic
	rt.Unsubscribe(sub2) // already closed by closeBus: no double-close panic

	if got := rt.SubscriberCount(); got != 0 || len(rt.subs) != 0 {
		t.Errorf("SubscriberCount after closeBus + Unsubscribe = %d (len=%d), want 0", got, len(rt.subs))
	}
	late := rt.Subscribe() // after closeBus returns closed channel
	rt.Unsubscribe(late)   // idempotent on closed channel
	if got := rt.SubscriberCount(); got != 0 {
		t.Errorf("SubscriberCount after late Subscribe+Unsubscribe = %d, want 0", got)
	}
}

type subStressChans struct {
	mu  sync.Mutex
	chs []<-chan Event
}

func (s *subStressChans) add(ch <-chan Event) {
	s.mu.Lock()
	s.chs = append(s.chs, ch)
	s.mu.Unlock()
}

func (s *subStressChans) snapshot() []<-chan Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]<-chan Event(nil), s.chs...)
}

func runUnsubChurn(rt *Runtime, iters int, all *subStressChans, wg *sync.WaitGroup) {
	defer wg.Done()
	for i := 0; i < iters; i++ {
		ch := rt.Subscribe()
		all.add(ch)
		select {
		case <-ch:
		default:
		}
		rt.Unsubscribe(ch)
		if i%2 == 0 {
			rt.Unsubscribe(ch) // double Unsubscribe must never panic
		}
	}
}

func runCloseBusChurn(rt *Runtime, wg *sync.WaitGroup) {
	defer wg.Done()
	for i := 0; i < 3; i++ {
		rt.closeBus()
	}
}

func testConcurrentSubscribeUnsubscribeEmitCloseBusStress(t *testing.T) {
	rt := newSubTestRuntime(t)
	var all subStressChans
	var wg sync.WaitGroup

	for w := 0; w < 8; w++ {
		wg.Add(1)
		go runUnsubChurn(rt, 120, &all, &wg)
	}
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go runEmitChurnWorker(rt, 250, &wg)
	}
	h := NewAgentHandle("coder-1", "coder", "m")
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 150; i++ {
				rt.RecordAgentThinking(h, "t")
				rt.RecordAgentMessage(h, "m")
			}
		}()
	}
	// Also exercise concurrent closeBus while Unsubscribe and fanout run.
	wg.Add(1)
	go runCloseBusChurn(rt, &wg)

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("concurrent Subscribe/Unsubscribe/emit/closeBus stress timed out")
	}

	rt.closeBus()
	if got := rt.SubscriberCount(); got != 0 || len(rt.subs) != 0 {
		t.Errorf("post-stress SubscriberCount = %d len(subs)=%d, want 0", got, len(rt.subs))
	}
	// CloseBus contract guarantees all registered channels closed and every
	// Unsubscribe-closed channel already closed.
	openRemaining := 0
	for _, ch := range all.snapshot() {
		timer := time.NewTimer(50 * time.Millisecond)
		closed := drainOneClosed(ch, timer.C)
		timer.Stop()
		if !closed {
			openRemaining++
		}
	}
	if openRemaining != 0 {
		t.Errorf("%d subscription channels remained open after Unsubscribe/closeBus, want 0", openRemaining)
	}
}

func drainOneClosed(ch <-chan Event, timeout <-chan time.Time) bool {
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return true
			}
		case <-timeout:
			return false
		}
	}
}

func TestRuntimeSubscription_UnsubscribeAndStress(t *testing.T) {
	t.Run("unsubscribe_removes_closes_idempotent", testUnsubscribeRemovesClosesIdempotent)
	t.Run("unsubscribe_safe_before_and_after_closebus", testUnsubscribeAroundCloseBus)
	t.Run("concurrent_subscribe_unsubscribe_emit_closebus_race_stress", testConcurrentSubscribeUnsubscribeEmitCloseBusStress)
}
