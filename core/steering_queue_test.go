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

	// PrependTagged defensively copies input meta map.
	meta := map[string]string{"a": "b"}
	sq.PrependTagged("tagged", meta)
	meta["a"] = "changed"
	if got := sq.Snapshot()[0].Metadata["a"]; got != "b" {
		t.Fatalf("PrependTagged aliased caller meta: got %q, want b", got)
	}

	// RemoveAt removes exact index and preserves relative order of others.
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

	// FlushEntries still drains everything (mixed Append/Prepend work together).
	drained := sq.FlushEntries()
	if len(drained) != 3 || sq.Len() != 0 {
		t.Fatalf("FlushEntries drained %d, remaining %d", len(drained), sq.Len())
	}
}

func TestSteeringQueueConservationUnderRace(t *testing.T) {
	sq := NewSteeringQueue()

	expectedSet := make(map[string]bool)
	var initial []string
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
	for _, tok := range initial {
		sq.AppendTagged(tok, map[string]string{"origin": "init"})
	}

	var (
		recMu        sync.Mutex
		drained      []string
		removedFinal []string
		removedOK    atomic.Int64
		reprepended  atomic.Int64
		drainOps     atomic.Int64
		stop         atomic.Bool
	)

	recordDrain := func(entries []agentic.SteeringEntry) {
		if len(entries) == 0 {
			return
		}
		drainOps.Add(1)
		recMu.Lock()
		for _, e := range entries {
			drained = append(drained, e.Text)
		}
		recMu.Unlock()
	}

	var wgDrain sync.WaitGroup
	for d := 0; d < 3; d++ {
		wgDrain.Add(1)
		go func() {
			defer wgDrain.Done()
			for !stop.Load() {
				recordDrain(sq.FlushEntries())
			}
			recordDrain(sq.FlushEntries())
		}()
	}

	var wgProd sync.WaitGroup
	for g := 0; g < 2; g++ {
		wgProd.Add(1)
		go func(id int) {
			defer wgProd.Done()
			for i := 0; i < 100; i++ {
				sq.AppendTagged(fmt.Sprintf("gen-%d-%d", id, i), map[string]string{"origin": "gen"})
			}
		}(g)
	}

	var wgMove sync.WaitGroup
	for m := 0; m < 4; m++ {
		wgMove.Add(1)
		go func(seed int64) {
			defer wgMove.Done()
			r := rand.New(rand.NewSource(seed))
			for iter := 0; iter < 600; iter++ {
				snap := sq.Snapshot()
				if len(snap) == 0 {
					continue
				}
				idx := r.Intn(len(snap))
				entry, ok := sq.RemoveAt(idx)
				if !ok {
					continue
				}
				removedOK.Add(1)
				if r.Intn(3) != 0 {
					sq.PrependTagged(entry.Text, entry.Metadata)
					reprepended.Add(1)
					continue
				}
				recMu.Lock()
				removedFinal = append(removedFinal, entry.Text)
				recMu.Unlock()
			}
		}(int64(1000 + m))
	}

	wgProd.Wait()
	wgMove.Wait()
	stop.Store(true)
	wgDrain.Wait()

	remaining := sq.Snapshot()
	counts := make(map[string]int)
	for _, e := range remaining {
		counts[e.Text]++
	}
	for _, tok := range drained {
		counts[tok]++
	}
	for _, tok := range removedFinal {
		counts[tok]++
	}

	if removedOK.Load() == 0 || reprepended.Load() == 0 {
		t.Fatalf("test did not exercise RemoveAt/PrependTagged: removed=%d reprepended=%d",
			removedOK.Load(), reprepended.Load())
	}
	if len(remaining)+len(drained)+len(removedFinal) != len(expectedSet) {
		t.Fatalf("conservation count mismatch: remaining=%d drained=%d removed=%d total=%d want=%d",
			len(remaining), len(drained), len(removedFinal),
			len(remaining)+len(drained)+len(removedFinal), len(expectedSet))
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

	am.mu.Lock()
	am.running = true
	am.mu.Unlock()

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

	// Busy agent with a pre-existing queued entry: SteerNow puts its entry at front.
	sq.Append("already-queued")
	am.SteerNow("front", nil)
	snap = sq.Snapshot()
	gotOrder := make([]string, len(snap))
	for i, e := range snap {
		gotOrder[i] = e.Text
	}
	if !reflect.DeepEqual(gotOrder, []string{"front", "now-2", "now-1", "already-queued"}) {
		t.Fatalf("unexpected queue order after SteerNow: %+v", snap)
	}

	am.mu.Lock()
	am.running = false
	am.mu.Unlock()
	beforeLen := sq.Len()
	if am.SteerNow("after-idle", nil) {
		t.Fatal("SteerNow returned true after turn finished")
	}
	if sq.Len() != beforeLen {
		t.Fatal("SteerNow mutated queue after turn finished")
	}

	// nil steering queue safety.
	amNil := &AgentManager{}
	amNil.mu.Lock()
	amNil.running = true
	amNil.mu.Unlock()
	if amNil.SteerNow("x", nil) {
		t.Fatal("SteerNow with nil SteeringQueue returned true")
	}
}
