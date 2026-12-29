// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/usage"
)

func openTestUsageStore(t *testing.T) *usage.Store {
	t.Helper()
	st, err := usage.Open(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatalf("usage.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func usageTurnCount(t *testing.T, st *usage.Store) int {
	t.Helper()
	s, err := st.Sum("", time.Time{})
	if err != nil {
		t.Fatalf("usage Sum: %v", err)
	}
	return s.Turns
}

func tokenStatsEvent(promptN, predictedN int, replay bool) *agentic.OutputEvent {
	ev := &agentic.OutputEvent{
		Type: agentic.EventTokenStats,
		Timings: &agentic.TokenTimings{
			PromptN:    promptN,
			PredictedN: predictedN,
		},
		ContextStats: &agentic.ContextStats{
			MaxTokens:       128000,
			EstimatedTokens: promptN + predictedN,
		},
	}
	if replay {
		ev.Metadata = map[string]string{"replay": "true"}
	}
	return ev
}

func TestReplayTokenStatsDoesNotWritePersistentUsage(t *testing.T) {
	st := openTestUsageStore(t)
	a := New(testSubsystems())
	a.usageStore = st
	a.usageStoreTried = true

	// Live round records once (positive control that the store is live).
	a.handleAgentOutputEvent(tokenStatsEvent(100, 20, false))
	if n := usageTurnCount(t, st); n != 1 {
		t.Fatalf("baseline live turn row count = %d, want 1", n)
	}

	// Historical replay events (same and varied timings, plus duplicates) must
	// never append rows to usage.db.
	for i := 0; i < 5; i++ {
		a.handleAgentOutputEvent(tokenStatsEvent(200+i*10, 30+i, true))
	}
	a.handleAgentOutputEvent(tokenStatsEvent(200, 30, true)) // varied timestamps fingerprint
	if n := usageTurnCount(t, st); n != 1 {
		t.Errorf("after 6 replay token_stats events, usage.db rows = %d, want still 1 (historical usage re-recorded!)", n)
	}

	a.statsMu.Lock()
	promptTotal := a.tokenPromptTotal
	ctxMax := a.tokenSessionMax
	a.statsMu.Unlock()
	if promptTotal < 100+200 {
		t.Errorf("replay token_stats should still update in-memory session stats, tokenPromptTotal = %d", promptTotal)
	}
	if ctxMax != 128000 {
		t.Errorf("replay context_stats max tokens = %d, want 128000", ctxMax)
	}

	// EventEnd advances turnCount; next live round with turn-0 timings must
	// still record once (not swallowed by lastStatsDedupTurn fingerprint).
	a.handleAgentOutputEvent(&agentic.OutputEvent{Type: agentic.EventEnd})
	a.handleAgentOutputEvent(tokenStatsEvent(100, 20, false))
	if n := usageTurnCount(t, st); n != 2 {
		t.Errorf("first live turn after replay recorded rows = %d, want 2 (must not be deduped against pre-replay turn)", n)
	}
}

func TestLiveTokenStatsRecordsPersistentUsageOncePerDedupeRound(t *testing.T) {
	st := openTestUsageStore(t)
	a := New(testSubsystems())
	a.usageStore = st
	a.usageStoreTried = true

	a.handleAgentOutputEvent(tokenStatsEvent(500, 40, false))
	a.handleAgentOutputEvent(tokenStatsEvent(500, 40, false)) // duplicate within same turn
	if n := usageTurnCount(t, st); n != 1 {
		t.Fatalf("duplicate same-turn token_stats rows = %d, want 1", n)
	}
	a.handleAgentOutputEvent(&agentic.OutputEvent{Type: agentic.EventEnd})
	a.handleAgentOutputEvent(tokenStatsEvent(500, 40, false)) // new turn: counts again
	if n := usageTurnCount(t, st); n != 2 {
		t.Errorf("new-turn identical token_stats rows = %d, want 2", n)
	}
}
