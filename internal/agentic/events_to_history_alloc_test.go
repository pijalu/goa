// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package agentic

import (
	"fmt"
	"strings"
	"testing"
)

func streamedTurnEvents(thinkN, ansN int) ([]OutputEvent, string, string) {
	events := make([]OutputEvent, 0, thinkN+ansN+1)
	var wantThink, wantAns strings.Builder
	for i := 0; i < thinkN; i++ {
		piece := fmt.Sprintf("th%04d|", i)
		wantThink.WriteString(piece)
		events = append(events, OutputEvent{
			Type: EventContent, Role: Assistant, State: StateThinking, Text: piece,
		})
	}
	for i := 0; i < ansN; i++ {
		piece := fmt.Sprintf("ans%05d:", i)
		wantAns.WriteString(piece)
		events = append(events, OutputEvent{
			Type: EventContent, Role: Assistant, State: StateContent, Text: piece,
		})
	}
	events = append(events, OutputEvent{Type: EventEnd})
	return events, wantThink.String(), wantAns.String()
}

func TestEventsToHistoryLargeDeltaTurnExact(t *testing.T) {
	events, wantThink, wantAns := streamedTurnEvents(2000, 3000)
	msgs := EventsToHistory(events)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 collapsed assistant message, got %d", len(msgs))
	}
	if msgs[0].Content != wantAns {
		t.Errorf("reconstructed Content mismatch: len=%d, want len=%d", len(msgs[0].Content), len(wantAns))
	}
	if msgs[0].Thinking != wantThink {
		t.Errorf("reconstructed Thinking mismatch: len=%d, want len=%d", len(msgs[0].Thinking), len(wantThink))
	}
}

func TestEventsToHistoryAllocationScalesLinearly(t *testing.T) {
	events, _, _ := streamedTurnEvents(2000, 3000)
	sink := EventsToHistory(events) // warm
	if len(sink) == 0 {
		t.Fatal("expected non-empty history")
	}
	allocs := testing.AllocsPerRun(5, func() {
		sink = EventsToHistory(events)
	})
	if len(sink) != 1 {
		t.Fatalf("history length changed across runs: %d", len(sink))
	}
	// Quadratic string += per delta allocates >= one string per delta (5,000+);
	// strings.Builder accumulators allocate O(log n) growth buffers (<200).
	if allocs >= 200 {
		t.Errorf("EventsToHistory allocated %.0f objects for 5,000 deltas (budget <200 — O(n²) += concat?)", allocs)
	}
}
