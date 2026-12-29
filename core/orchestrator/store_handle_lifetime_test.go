// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"fmt"
	"runtime"
	"testing"
)

//go:noinline
func appendBatchAndDropHandle(dir, runID string, n int) {
	s := NewFileEventStore(dir, runID)
	for i := 0; i < n; i++ {
		ev := Event{Type: EventAgentMessage, RunID: runID, Payload: map[string]any{"text": fmt.Sprintf("msg-%d", i)}}
		if i == 0 {
			ev = Event{Type: EventRunStarted, RunID: runID, Payload: map[string]any{"objective": "gc durability", "name": "durable.otter"}}
		}
		if err := s.Append(ev); err != nil {
			panic(fmt.Sprintf("Append: %v", err))
		}
	}
	// Intentionally no Flush/Close: caller drops the handle, simulating
	// short-lived store writers whose buffered tail sits in bufio memory.
}

//go:noinline
func appendThreeCloseAndDropHandle(dir, runID string) {
	first := NewFileEventStore(dir, runID)
	for i := 0; i < 3; i++ {
		if err := first.Append(Event{Type: EventAgentMessage, RunID: runID, Payload: map[string]any{"n": i}}); err != nil {
			panic(fmt.Sprintf("Append %d: %v", i, err))
		}
	}
	if err := first.Close(); err != nil {
		panic(fmt.Sprintf("Close: %v", err))
	}
}

//go:noinline
func appendOneCloseAndDropHandle(dir, runID string) {
	s := NewFileEventStore(dir, runID)
	if err := s.Append(Event{Type: EventAgentMessage, RunID: runID, Payload: map[string]any{"text": "after-close"}}); err != nil {
		panic(fmt.Sprintf("Append after close: %v", err))
	}
	_ = s.Close()
}

func forceGCRounds(rounds int) {
	for i := 0; i < rounds; i++ {
		runtime.GC()
	}
}

// TestFileEventStoreUnflushedAppendSurvivesHandleDropAndGC verifies that events
// accepted by FileEventStore.Append are not lost to GC when the creating handle
// goes out of scope without an explicit Flush/Close before a fresh reader opens
// the log.
func TestFileEventStoreUnflushedAppendSurvivesHandleDropAndGC(t *testing.T) {
	dir := t.TempDir()
	const runID = "run-gc-lifetime"
	const wantEvents = 4

	appendBatchAndDropHandle(dir, runID, wantEvents)
	forceGCRounds(5)

	fresh := NewFileEventStore(dir, runID)
	events, err := fresh.Replay()
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if len(events) != wantEvents {
		t.Fatalf("Replay after GC of unflushed handle = %d events, want %d (buffered appends lost)", len(events), wantEvents)
	}
	for i, ev := range events {
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d Seq = %d, want %d", i, ev.Seq, i+1)
		}
	}

	id, err := ResolveRunID(dir, runID)
	if err != nil || id != runID {
		t.Fatalf("ResolveRunID = (%q, %v), want (%q, nil)", id, err, runID)
	}
	sums, err := ListRuns(dir)
	if err != nil || len(sums) != 1 || sums[0].Objective != "gc durability" {
		t.Fatalf("ListRuns = (%+v, %v), want 1 run with objective 'gc durability'", sums, err)
	}
}

// TestFileEventStoreSeqContinuesAcrossClosedHandleCollectionAndReopen verifies
// that reopening a closed log for Append without an explicit prior Replay never
// restarts Seq numbering at 1 even after GC collects prior handles.
func TestFileEventStoreSeqContinuesAcrossClosedHandleCollectionAndReopen(t *testing.T) {
	dir := t.TempDir()
	const runID = "run-seq-reopen"

	appendThreeCloseAndDropHandle(dir, runID)
	forceGCRounds(5)

	// Append directly after reopening via a fresh handle without a prior Replay call.
	appendOneCloseAndDropHandle(dir, runID)
	forceGCRounds(3)

	got, err := NewFileEventStore(dir, runID).Replay()
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("replayed %d events, want 4", len(got))
	}
	for i, ev := range got {
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d Seq = %d, want %d (Seq restarted or duplicated after reopen)", i, ev.Seq, i+1)
		}
	}
}
