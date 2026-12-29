// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/usage"
	"github.com/pijalu/goa/tui"
)

// attachUsageStore binds a real temp usage.db store to the app.
func attachUsageStore(t *testing.T, a *App) *usage.Store {
	t.Helper()
	st := openTestUsageStore(t)
	a.usageStore = st
	a.usageStoreTried = true
	return st
}

// runOnAppLoop runs fn on the app's TUI command loop when one is running, or
// directly on the test goroutine for non-TUI apps.
func runOnAppLoop(a *App, fn func()) {
	if a.subs.tuiEngine != nil {
		a.subs.tuiEngine.ApplySync(fn)
		return
	}
	fn()
}

// replayTranscriptBatch drives the production session-replay entry point used
// by session restore and fork on a TUI host, returning the footer data captured
// inside onDone (on the command loop, after the batch's footer refresh).
func replayTranscriptBatch(t *testing.T, a *App, events []agentic.OutputEvent) tui.FooterData {
	t.Helper()
	ctx := coreContextForCommand(a.subs, a)
	var footerAtDone tui.FooterData
	doneCalled := false
	accepted := ctx.ReplaySessionTranscript(events, func() {
		doneCalled = true
		footerAtDone = a.subs.footer.Data()
	})
	if !accepted {
		t.Fatal("ReplaySessionTranscript returned false on TUI host")
	}
	if !doneCalled {
		t.Fatal("ReplaySessionTranscript did not invoke onDone")
	}
	a.subs.tuiEngine.ApplySync(func() {}) // barrier after batch completion
	return footerAtDone
}

func assertUsageTurns(t *testing.T, st *usage.Store, want int, what string) {
	t.Helper()
	if n := usageTurnCount(t, st); n != want {
		t.Errorf("%s: usage.db rows = %d, want %d", what, n, want)
	}
}

func assertSessionTotals(t *testing.T, a *App, wantPrompt, wantTurns int) {
	t.Helper()
	a.statsMu.Lock()
	promptTotal, turnCount := a.tokenPromptTotal, a.turnCount
	a.statsMu.Unlock()
	if promptTotal != wantPrompt {
		t.Errorf("tokenPromptTotal = %d, want %d", promptTotal, wantPrompt)
	}
	if turnCount != wantTurns {
		t.Errorf("turnCount = %d, want %d", turnCount, wantTurns)
	}
}

func assertContextStats(t *testing.T, a *App, wantMax, wantEst int) {
	t.Helper()
	a.statsMu.Lock()
	ctxMax, ctxEst := a.tokenSessionMax, a.tokenSessionEstimate
	a.statsMu.Unlock()
	if ctxMax != wantMax {
		t.Errorf("tokenSessionMax = %d, want %d", ctxMax, wantMax)
	}
	if ctxEst != wantEst {
		t.Errorf("tokenSessionEstimate = %d, want %d", ctxEst, wantEst)
	}
}

func readFooterStats(a *App) string {
	a.statsMu.Lock()
	defer a.statsMu.Unlock()
	return formatFooterStats(a.buildFooterStatsLocked())
}

func assertFooterPrompt(t *testing.T, footerStats string, wantPrompt int) {
	t.Helper()
	wantSegment := "↑" + formatTokenCount(wantPrompt)
	if !strings.Contains(footerStats, wantSegment) {
		t.Errorf("footer stats = %q, want substring %q", footerStats, wantSegment)
	}
}

func assertLiveBaselineRow(t *testing.T, a *App, st *usage.Store) {
	t.Helper()
	runOnAppLoop(a, func() { a.handleAgentOutputEvent(tokenStatsEvent(100, 20, false)) })
	assertUsageTurns(t, st, 1, "baseline live turn")
}

func replayUserPrompt(text string) agentic.OutputEvent {
	return agentic.OutputEvent{
		Type:     agentic.EventContent,
		Role:     agentic.User,
		Text:     text,
		Metadata: map[string]string{"replay": "true"},
	}
}

func replayEventEnd() agentic.OutputEvent {
	return agentic.OutputEvent{
		Type:     agentic.EventEnd,
		Metadata: map[string]string{"replay": "true"},
	}
}

func TestBatchRestoreWithHistoricalTokenStatsRecordsOnlySubsequentLiveTurn(t *testing.T) {
	a, _, _ := setupBatchTestApp(t)
	st := attachUsageStore(t, a)
	assertLiveBaselineRow(t, a, st)

	// Same-turn duplicate (300,30) counts once in memory; identical (420,42)
	// across separate turns (separated by EventEnd) counts in each turn.
	events := []agentic.OutputEvent{
		replayUserPrompt("restore prompt 0"),
		*tokenStatsEvent(300, 30, true),
		*tokenStatsEvent(300, 30, true),
		replayEventEnd(),
		replayUserPrompt("restore prompt 1"),
		*tokenStatsEvent(320, 32, true),
		*tokenStatsEvent(350, 35, true),
		replayEventEnd(),
		replayUserPrompt("restore prompt 2"),
		*tokenStatsEvent(420, 42, true),
		replayEventEnd(),
		replayUserPrompt("restore prompt 3"),
		*tokenStatsEvent(420, 42, true),
		replayEventEnd(),
	}

	footerAtDone := replayTranscriptBatch(t, a, events)

	assertUsageTurns(t, st, 1, "after batch restore (must not re-record historical usage)")
	const wantPromptTotal = 300 + 320 + 350 + 420 + 420 // 1810
	assertSessionTotals(t, a, wantPromptTotal, 4)
	assertContextStats(t, a, 128000, 420+42)
	assertFooterPrompt(t, footerAtDone.Stats, wantPromptTotal)

	// First live turn after restore has IDENTICAL Timings to the last replayed
	// token_stats (420,42). finishTranscriptBatch / handleSessionEndBatch cleared
	// lastStatsDedupSet and turnCount advanced, so it must record exactly once.
	runOnAppLoop(a, func() { a.handleAgentOutputEvent(tokenStatsEvent(420, 42, false)) })
	assertUsageTurns(t, st, 2, "after first live turn post-restore")
}

type forkCutCase struct {
	name        string
	events      []agentic.OutputEvent
	wantPrompt  int
	wantTurns   int
	lastTimings [2]int
}

func forkReplayCutCases() []forkCutCase {
	return []forkCutCase{
		{
			// Cut before the current turn's EventEnd: events[:cut] ends on a
			// token_stats (repeated duplicate), with no trailing EventEnd.
			name: "cut_without_trailing_event_end",
			events: []agentic.OutputEvent{
				replayUserPrompt("fork source prompt 0"),
				*tokenStatsEvent(500, 50, true),
				*tokenStatsEvent(500, 50, true),
				replayEventEnd(),
				replayUserPrompt("fork source prompt 1"),
				*tokenStatsEvent(640, 64, true),
				*tokenStatsEvent(640, 64, true),
			},
			wantPrompt:  500 + 640,
			wantTurns:   1,
			lastTimings: [2]int{640, 64},
		},
		{
			// Cut right after a turn boundary: events[:cut] ends on EventEnd.
			name: "cut_with_trailing_event_end",
			events: []agentic.OutputEvent{
				replayUserPrompt("fork source prompt 0"),
				*tokenStatsEvent(510, 51, true),
				replayEventEnd(),
				replayUserPrompt("fork source prompt 1"),
				*tokenStatsEvent(640, 64, true),
				replayEventEnd(),
			},
			wantPrompt:  510 + 640,
			wantTurns:   2,
			lastTimings: [2]int{640, 64},
		},
	}
}

func runForkCutReplayCase(t *testing.T, tc forkCutCase) {
	t.Helper()
	a, _, _ := setupBatchTestApp(t)
	st := attachUsageStore(t, a)
	assertLiveBaselineRow(t, a, st)

	footerAtDone := replayTranscriptBatch(t, a, tc.events)

	assertUsageTurns(t, st, 1, "after fork replay (must write 0 historical rows)")
	assertSessionTotals(t, a, tc.wantPrompt, tc.wantTurns)
	assertContextStats(t, a, 128000, tc.lastTimings[0]+tc.lastTimings[1])
	assertFooterPrompt(t, footerAtDone.Stats, tc.wantPrompt)

	// Subsequent live turn in forked session uses identical Timings to the
	// last replayed round and must insert exactly 1 new usage.db row.
	pn, pred := tc.lastTimings[0], tc.lastTimings[1]
	runOnAppLoop(a, func() { a.handleAgentOutputEvent(tokenStatsEvent(pn, pred, false)) })
	assertUsageTurns(t, st, 2, "after live turn in forked session")
}

func TestForkReplayCutDoesNotWritePersistentUsageAndRecordsLiveTurn(t *testing.T) {
	for _, tc := range forkReplayCutCases() {
		t.Run(tc.name, func(t *testing.T) { runForkCutReplayCase(t, tc) })
	}
}

func requireLegacyReplayHost(t *testing.T, a *App) {
	t.Helper()
	ctx := coreContextForCommand(a.subs, a)
	if ctx.ReplayTranscriptFunc != nil {
		t.Fatal("expected legacy non-batch replay path (ReplayTranscriptFunc nil) on non-TUI host")
	}
	if ctx.ReplaySessionTranscript(nil, nil) {
		t.Fatal("ReplaySessionTranscript must report false when ReplayTranscriptFunc is nil")
	}
	if a.replayBatch {
		t.Fatal("replayBatch must be false for legacy per-event replay")
	}
}

func TestLegacyReplayTokenStatsSkipsPersistentUsageAndUpdatesFooter(t *testing.T) {
	// Non-TUI / headless host: ReplayTranscriptFunc is nil, so session restore and
	// fork fall back to per-event Context.ReplayAgentEvent delivery (tagged
	// Metadata["replay"] == "true", replayBatch == false).
	a := New(testSubsystems())
	st := attachUsageStore(t, a)
	requireLegacyReplayHost(t, a)

	// Live baseline writes one row.
	a.handleAgentOutputEvent(tokenStatsEvent(120, 15, false))
	assertUsageTurns(t, st, 1, "legacy baseline live turn")

	// Historical token_stats delivered directly to handleTokenStats as produced
	// by Context.ReplayAgentEvent (Metadata["replay"]="true", replayBatch=false).
	replayRounds := [][2]int{{210, 21}, {210, 21}, {330, 33}, {210, 21}}
	for _, r := range replayRounds {
		a.handleTokenStats(tokenStatsEvent(r[0], r[1], true))
	}

	assertUsageTurns(t, st, 1, "after legacy replay token_stats")
	// Second (210,21) is a same-turn duplicate; later (210,21) follows (330,33)
	// so its fingerprint changed and it applies.
	const wantPromptTotal = 120 + 210 + 330 + 210 // 870
	assertSessionTotals(t, a, wantPromptTotal, 0)
	assertContextStats(t, a, 128000, 210+21)

	// Footer still updates per event on the !a.replayBatch legacy path.
	footerData := a.subs.footer.Data()
	if wantFooter := readFooterStats(a); footerData.Stats != wantFooter {
		t.Errorf("legacy replay footer Stats = %q, want %q", footerData.Stats, wantFooter)
	}
	assertFooterPrompt(t, footerData.Stats, wantPromptTotal)

	// Legacy replay EventEnd advances turnCount without persisting usage, and
	// the next live turn with identical Timings records exactly one new row.
	a.handleAgentOutputEvent(&agentic.OutputEvent{
		Type:     agentic.EventEnd,
		Metadata: map[string]string{"replay": "true"},
	})
	assertUsageTurns(t, st, 1, "after legacy replay EventEnd")
	a.handleAgentOutputEvent(tokenStatsEvent(210, 21, false))
	assertUsageTurns(t, st, 2, "after live turn post legacy replay")
}
