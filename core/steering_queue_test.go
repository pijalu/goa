// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"fmt"
	"github.com/pijalu/goa/internal/agentic"
	"math/rand"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
)

func TestSteeringQueueSnapshotRemoveAtPrependTagged(t *testing.T) {
	sq := NewSteeringQueue()
	assertSteeringQueueEmptyBehavior(t, sq)
	assertSteeringQueuePrependOrderAndAliasing(t, sq)
	assertSteeringQueueMetaCopy(t, sq)
	assertSteeringQueueRemoveAt(t, sq)

	// FlushEntries still drains everything (mixed Append/Prepend work together).
	drained := sq.FlushEntries()
	if len(drained) != 3 || sq.Len() != 0 {
		t.Fatalf("FlushEntries drained %d, remaining %d", len(drained), sq.Len())
	}
}

// assertSteeringQueueEmptyBehavior checks an empty queue snapshots empty and
// refuses out-of-range removals.
func assertSteeringQueueEmptyBehavior(t *testing.T, sq *SteeringQueue) {
	t.Helper()
	// Empty-queue behavior.
	if snap := sq.Snapshot(); len(snap) != 0 {
		t.Fatalf("empty Snapshot len = %d, want 0", len(snap))
	}
	if _, ok := sq.RemoveAt(0); ok {
		t.Fatal("RemoveAt(0) on empty queue returned true")
	}
	if _, ok := sq.RemoveAt(-1); ok {
		t.Fatal("RemoveAt(-1) returned true")
	}
}

// assertSteeringQueuePrependOrderAndAliasing checks Prepend/Append ordering,
// nil metadata handling, and that snapshots neither alias nor drain the queue.
func assertSteeringQueuePrependOrderAndAliasing(t *testing.T, sq *SteeringQueue) {
	t.Helper()
	sq.PrependTagged("first", map[string]string{"k": "v1"})
	sq.AppendTagged("second", map[string]string{"k": "v2"})
	sq.PrependTagged("zeroth", nil)

	snap := sq.Snapshot()
	if len(snap) != 3 || snap[0].Text != "zeroth" || snap[1].Text != "first" || snap[2].Text != "second" {
		t.Fatalf("Snapshot order = %+v, want [zeroth first second]", snap)
	}
	if snap[0].Metadata != nil {
		t.Fatalf("nil meta became %v on PrependTagged", snap[0].Metadata)
	}

	// Snapshot must not alias internal slice or metadata maps, and not drain.
	snap[1].Text = "mutated"
	snap[1].Metadata["k"] = "mutated"
	snap2 := sq.Snapshot()
	if snap2[1].Text != "first" || snap2[1].Metadata["k"] != "v1" {
		t.Fatalf("Snapshot mutation leaked into queue: %+v", snap2)
	}
	if sq.Len() != 3 {
		t.Fatal("Snapshot drained queue")
	}
}

// assertSteeringQueueMetaCopy checks PrependTagged defensively copies the
// caller's metadata map.
func assertSteeringQueueMetaCopy(t *testing.T, sq *SteeringQueue) {
	t.Helper()
	meta := map[string]string{"a": "b"}
	sq.PrependTagged("tagged", meta)
	meta["a"] = "changed"
	if got := sq.Snapshot()[0].Metadata["a"]; got != "b" {
		t.Fatalf("PrependTagged aliased caller meta: got %q, want b", got)
	}
}

// assertSteeringQueueRemoveAt checks RemoveAt drops the exact index and keeps
// the relative order of the rest.
func assertSteeringQueueRemoveAt(t *testing.T, sq *SteeringQueue) {
	t.Helper()
	removed, ok := sq.RemoveAt(1)
	if !ok || removed.Text != "zeroth" {
		t.Fatalf("RemoveAt(1) = %+v, %v, want zeroth", removed, ok)
	}
	after := sq.Snapshot()
	if len(after) != 3 || after[0].Text != "tagged" || after[1].Text != "first" || after[2].Text != "second" {
		t.Fatalf("queue after RemoveAt = %+v", after)
	}
	if _, ok := sq.RemoveAt(len(after)); ok {
		t.Fatal("RemoveAt(len) out-of-range returned true")
	}
}

func TestSteeringQueueConservationUnderRace(t *testing.T) {
	sq := NewSteeringQueue()
	initial, expectedSet := steeringRaceCorpus()
	for _, tok := range initial {
		sq.AppendTagged(tok, map[string]string{"origin": "init"})
	}

	h := newSteeringRaceHarness(sq)
	wgDrain := h.startDrainers(3)
	var wgProd sync.WaitGroup
	h.startProducers(&wgProd)
	var wgMove sync.WaitGroup
	h.startMovers(&wgMove)

	wgProd.Wait()
	wgMove.Wait()
	h.stop.Store(true)
	wgDrain.Wait()

	h.assertConserved(t, expectedSet)
}

// steeringRaceCorpus returns the tokens appended up front and the full set of
// tokens the race must conserve.
func steeringRaceCorpus() (initial []string, expectedSet map[string]bool) {
	expectedSet = make(map[string]bool)
	for i := 0; i < 400; i++ {
		tok := fmt.Sprintf("init-%d", i)
		initial = append(initial, tok)
		expectedSet[tok] = true
	}
	for g := 0; g < 2; g++ {
		for i := 0; i < 100; i++ {
			expectedSet[fmt.Sprintf("gen-%d-%d", g, i)] = true
		}
	}
	return initial, expectedSet
}

// steeringRaceHarness collects what the concurrent drainers, producers and
// movers observed so the conservation check can run after they join.
type steeringRaceHarness struct {
	sq           *SteeringQueue
	recMu        sync.Mutex
	drained      []string
	removedFinal []string
	removedOK    atomic.Int64
	reprepended  atomic.Int64
	drainOps     atomic.Int64
	stop         atomic.Bool
}

func newSteeringRaceHarness(sq *SteeringQueue) *steeringRaceHarness {
	return &steeringRaceHarness{sq: sq}
}

func (h *steeringRaceHarness) recordDrain(entries []agentic.SteeringEntry) {
	if len(entries) == 0 {
		return
	}
	h.drainOps.Add(1)
	h.recMu.Lock()
	for _, e := range entries {
		h.drained = append(h.drained, e.Text)
	}
	h.recMu.Unlock()
}

// startDrainers launches n goroutines that flush until stop, then flush once
// more; the returned WaitGroup covers all of them.
func (h *steeringRaceHarness) startDrainers(n int) *sync.WaitGroup {
	var wg sync.WaitGroup
	for d := 0; d < n; d++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !h.stop.Load() {
				h.recordDrain(h.sq.FlushEntries())
			}
			h.recordDrain(h.sq.FlushEntries())
		}()
	}
	return &wg
}

// startProducers launches the two token producers (100 tokens each).
func (h *steeringRaceHarness) startProducers(wg *sync.WaitGroup) {
	for g := 0; g < 2; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				h.sq.AppendTagged(fmt.Sprintf("gen-%d-%d", id, i), map[string]string{"origin": "gen"})
			}
		}(g)
	}
}

// startMovers launches the four goroutines that randomly remove, re-prepend or
// drop entries.
func (h *steeringRaceHarness) startMovers(wg *sync.WaitGroup) {
	for m := 0; m < 4; m++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			h.moveLoop(seed)
		}(int64(1000 + m))
	}
}

func (h *steeringRaceHarness) moveLoop(seed int64) {
	r := rand.New(rand.NewSource(seed))
	for iter := 0; iter < 600; iter++ {
		h.moveOnce(r)
	}
}

func (h *steeringRaceHarness) moveOnce(r *rand.Rand) {
	snap := h.sq.Snapshot()
	if len(snap) == 0 {
		return
	}
	idx := r.Intn(len(snap))
	entry, ok := h.sq.RemoveAt(idx)
	if !ok {
		return
	}
	h.removedOK.Add(1)
	if r.Intn(3) != 0 {
		h.sq.PrependTagged(entry.Text, entry.Metadata)
		h.reprepended.Add(1)
		return
	}
	h.recMu.Lock()
	h.removedFinal = append(h.removedFinal, entry.Text)
	h.recMu.Unlock()
}

// assertConserved checks the race exercised both moves and that every expected
// token was observed exactly once across remaining, drained and dropped sets.
func (h *steeringRaceHarness) assertConserved(t *testing.T, expectedSet map[string]bool) {
	t.Helper()
	remaining := h.sq.Snapshot()
	counts := make(map[string]int)
	for _, e := range remaining {
		counts[e.Text]++
	}
	for _, tok := range h.drained {
		counts[tok]++
	}
	for _, tok := range h.removedFinal {
		counts[tok]++
	}

	if h.removedOK.Load() == 0 || h.reprepended.Load() == 0 {
		t.Fatalf("test did not exercise RemoveAt/PrependTagged: removed=%d reprepended=%d",
			h.removedOK.Load(), h.reprepended.Load())
	}
	if len(remaining)+len(h.drained)+len(h.removedFinal) != len(expectedSet) {
		t.Fatalf("conservation count mismatch: remaining=%d drained=%d removed=%d total=%d want=%d",
			len(remaining), len(h.drained), len(h.removedFinal),
			len(remaining)+len(h.drained)+len(h.removedFinal), len(expectedSet))
	}
	for tok := range expectedSet {
		if counts[tok] != 1 {
			t.Fatalf("token %q observed %d times (want exactly once)", tok, counts[tok])
		}
	}
}

func TestAgentManagerSteerNowOnlyWhenBusy(t *testing.T) {
	am := &AgentManager{}
	sq := NewSteeringQueue()
	am.SetSteeringQueue(sq)

	meta := map[string]string{"client_id": "c1"}
	if am.SteerNow("idle-steer", meta) {
		t.Fatal("SteerNow returned true while idle")
	}
	if sq.Len() != 0 {
		t.Fatalf("SteerNow enqueued %d items while idle", sq.Len())
	}

	assertSteerNowPrependsWhileBusy(t, am, sq, meta)
	assertSteerNowPutFrontOfQueue(t, am, sq)

	setAgentRunning(am, false)
	beforeLen := sq.Len()
	if am.SteerNow("after-idle", nil) {
		t.Fatal("SteerNow returned true after turn finished")
	}
	if sq.Len() != beforeLen {
		t.Fatal("SteerNow mutated queue after turn finished")
	}

	// nil steering queue safety.
	amNil := &AgentManager{}
	setAgentRunning(amNil, true)
	if amNil.SteerNow("x", nil) {
		t.Fatal("SteerNow with nil SteeringQueue returned true")
	}
}

// setAgentRunning toggles the manager's busy flag under its lock.
func setAgentRunning(am *AgentManager, running bool) {
	am.mu.Lock()
	am.running = running
	am.mu.Unlock()
}

// assertSteerNowPrependsWhileBusy checks SteerNow accepts entries while a turn
// is running, prepends them, and copies metadata defensively.
func assertSteerNowPrependsWhileBusy(t *testing.T, am *AgentManager, sq *SteeringQueue, meta map[string]string) {
	t.Helper()
	setAgentRunning(am, true)
	if !am.SteerNow("now-1", meta) {
		t.Fatal("SteerNow returned false while busy")
	}
	meta["client_id"] = "mutated"
	if !am.SteerNow("now-2", nil) {
		t.Fatal("second SteerNow returned false while busy")
	}
	snap := sq.Snapshot()
	if len(snap) != 2 || snap[0].Text != "now-2" || snap[1].Text != "now-1" {
		t.Fatalf("SteerNow PrependTagged order wrong: %+v", snap)
	}
	if snap[1].Metadata["client_id"] != "c1" {
		t.Fatalf("SteerNow meta not defensively copied: %+v", snap[1].Metadata)
	}
}

// assertSteerNowPutFrontOfQueue checks a busy agent with a pre-existing queued
// entry gets the SteerNow entry at the front.
func assertSteerNowPutFrontOfQueue(t *testing.T, am *AgentManager, sq *SteeringQueue) {
	t.Helper()
	sq.Append("already-queued")
	am.SteerNow("front", nil)
	snap := sq.Snapshot()
	gotOrder := make([]string, len(snap))
	for i, e := range snap {
		gotOrder[i] = e.Text
	}
	if !reflect.DeepEqual(gotOrder, []string{"front", "now-2", "now-1", "already-queued"}) {
		t.Fatalf("unexpected queue order after SteerNow: %+v", snap)
	}
}
