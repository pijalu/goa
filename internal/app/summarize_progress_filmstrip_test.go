// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/tui"
)

func assertRowOrder(t *testing.T, frame tui.AgentFrame, labelsAndSubstr ...string) {
	t.Helper()
	prev := -1
	for i := 0; i+1 < len(labelsAndSubstr); i += 2 {
		label, substr := labelsAndSubstr[i], labelsAndSubstr[i+1]
		idx := renderedContainsLine(frame.Visible, substr)
		if idx < 0 {
			t.Fatalf("missing %s (%q) in frame:\n%s", label, substr, strings.Join(frame.Visible, "\n"))
		}
		if idx <= prev {
			t.Fatalf("%s (%q) at row %d not below previous row %d:\n%s", label, substr, idx, prev, strings.Join(frame.Visible, "\n"))
		}
		prev = idx
	}
}

func assertFrameAbsent(t *testing.T, frame tui.AgentFrame, substrs ...string) {
	t.Helper()
	joined := strings.Join(frame.Visible, "\n")
	for _, s := range substrs {
		if strings.Contains(joined, s) {
			t.Errorf("frame still contains %q:\n%s", s, joined)
		}
	}
}

const (
	summarizeFilmLine1 = "Decision: use Postgres for ledger storage."
	summarizeFilmLine2 = "Tradeoff: strong consistency over write latency."
	summarizeFilmLine3 = "Next: add migration for ledger_entries."
)

// driveSummarizeFilmToStream replays the open + two-snapshot stream prefix and
// returns the last streaming snapshot.
func driveSummarizeFilmToStream(t *testing.T, sc *uiScenario) tui.Snapshot {
	t.Helper()
	sc.engine.ApplySync(func() {
		sc.chat.AddSystemMessage("Existing conversation history stays in chat")
	})
	sc.engine.RenderNow()
	assertFrameAbsent(t, sc.engine.AgentFrame(), "Summary stream", "Summarizing context…", summarizeFilmLine1)

	sc.apply(&agentic.OutputEvent{
		Type:         agentic.EventCompactionStart,
		CompactionTx: &agentic.CompactionTx{ID: "cx-film"},
	})
	startSnap := sc.apply(summarizeProgressEventWith("", 0, 0, 0))
	assertRowOrder(t, startSnap.Frame,
		"panel title", "Summary stream",
		"placeholder", "Waiting for summary…",
		"status line", "Summarizing context…",
	)
	sc.apply(summarizeProgressEventWith(summarizeFilmLine1+"\n"+summarizeFilmLine2, 64, 28.0, 1200))
	snap2 := sc.apply(summarizeProgressEventWith(summarizeFilmLine1+"\n"+summarizeFilmLine2+"\n"+summarizeFilmLine3, 110, 30.5, 2400))
	return snap2
}

func TestSummarizeStreamPanel_FilmstripStreamsAboveStatusLine(t *testing.T) {
	sc := newUIScenario(t, 110, 34)
	sc.engine.ApplySync(func() {
		sc.chat.AddSystemMessage("Existing conversation history stays in chat")
	})
	sc.engine.RenderNow()
	assertFrameAbsent(t, sc.engine.AgentFrame(), "Summary stream", "Summarizing context…", summarizeFilmLine1)

	// 1. Pre-token progress activates placeholder panel above status line.
	sc.apply(&agentic.OutputEvent{
		Type:         agentic.EventCompactionStart,
		CompactionTx: &agentic.CompactionTx{ID: "cx-film"},
	})
	startSnap := sc.apply(summarizeProgressEventWith("", 0, 0, 0))
	if !sc.app.subs.summarizePanel.IsActive() {
		t.Fatal("panel must be active once summarize progress starts")
	}
	assertRowOrder(t, startSnap.Frame,
		"panel title", "Summary stream",
		"placeholder", "Waiting for summary…",
		"status line", "Summarizing context…",
	)

	// 2. Partial snapshot streams into pinned bottom panel above speed/size line.
	snap1 := sc.apply(summarizeProgressEventWith(summarizeFilmLine1+"\n"+summarizeFilmLine2, 64, 28.0, 1200))
	assertRowOrder(t, snap1.Frame,
		"panel title", "Summary stream",
		"summary line 1", summarizeFilmLine1,
		"summary line 2", summarizeFilmLine2,
		"status line", "Summarizing context… ~64 tokens · 28.0 tok/s · 1.2s",
	)
	assertPinnedBottomSpeedLine(t, snap1.Frame, "Summarizing context… ~64 tokens", 1)
	assertSummaryNotInChat(t, sc.chat)

	// 3. Accumulated snapshot replaces prior text; speed/size updates.
	snap2 := sc.apply(summarizeProgressEventWith(summarizeFilmLine1+"\n"+summarizeFilmLine2+"\n"+summarizeFilmLine3, 110, 30.5, 2400))
	assertRowOrder(t, snap2.Frame,
		"summary line 1", summarizeFilmLine1,
		"summary line 2", summarizeFilmLine2,
		"summary line 3", summarizeFilmLine3,
		"status line", "Summarizing context… ~110 tokens · 30.5 tok/s · 2.4s",
	)
	assertPinnedBottomSpeedLine(t, snap2.Frame, "Summarizing context… ~110 tokens", 1)
	if sc.filmstrip().Last() == nil || sc.filmstrip().Last().Label != "compaction_progress" {
		t.Errorf("filmstrip last step = %+v, want compaction_progress", sc.filmstrip().Last())
	}
}

func assertPinnedBottomSpeedLine(t *testing.T, frame tui.AgentFrame, statusSubstr string, wantSpeedLines int) {
	t.Helper()
	statusIdx := renderedContainsLine(frame.Visible, statusSubstr)
	if statusIdx < len(frame.Visible)/2 {
		t.Errorf("status line at row %d/%d is not pinned near bottom", statusIdx, len(frame.Visible))
	}
	if got := strings.Count(strings.Join(frame.Visible, "\n"), "Summarizing context…"); got != wantSpeedLines {
		t.Errorf("expected speed/size line %d time(s) on screen, got %d:\n%s", wantSpeedLines, got, strings.Join(frame.Visible, "\n"))
	}
}

func assertSummaryNotInChat(t *testing.T, chat *tui.ChatViewport) {
	t.Helper()
	for _, line := range []string{summarizeFilmLine1, summarizeFilmLine2, summarizeFilmLine3, "Summarizing context"} {
		if containsRendered(chat, line) {
			t.Errorf("streaming summary text %q rendered inside chat viewport:\n%s", line, strings.Join(chat.Render(110), "\n"))
		}
	}
	if !containsRendered(chat, "Existing conversation history stays in chat") {
		t.Error("existing chat content disappeared during summarize")
	}
}

func TestSummarizeStreamPanel_FilmstripCleanFinalFrameWithCompactionBubble(t *testing.T) {
	sc := newUIScenario(t, 110, 34)
	snap := driveSummarizeFilmToStream(t, sc)
	assertRowOrder(t, snap.Frame,
		"summary line 3", summarizeFilmLine3,
		"status line", "Summarizing context… ~110 tokens · 30.5 tok/s · 2.4s",
	)
	assertSummaryNotInChat(t, sc.chat)

	// Transaction closes cleanly: panel + status clear.
	endSnap := sc.apply(&agentic.OutputEvent{
		Type:         agentic.EventCompactionEnd,
		CompactionTx: &agentic.CompactionTx{ID: "cx-film"},
	})
	if sc.app.subs.summarizePanel.IsActive() {
		t.Error("panel still active after compaction_end")
	}
	assertFrameAbsent(t, endSnap.Frame,
		"Summary stream", "Summarizing context…", summarizeFilmLine1, summarizeFilmLine2, summarizeFilmLine3,
	)
	if endSnap.Diff.StatusText != "" {
		t.Errorf("filmstrip status trace after end = %q, want empty", endSnap.Diff.StatusText)
	}

	// EventCompact lands the compaction bubble in chat with clean bottom chrome.
	finalSnap := sc.apply(&agentic.OutputEvent{
		Type: agentic.EventCompact,
		Text: "summarize",
		Compaction: &agentic.CompactionInfo{
			Strategy:    "summarize",
			BeforePct:   78,
			AfterPct:    21,
			Removed:     14,
			FreedTokens: 5200,
		},
	})
	assertFrameAbsent(t, finalSnap.Frame, "Summary stream", "Summarizing context…", summarizeFilmLine1, summarizeFilmLine3)
	assertRowOrder(t, finalSnap.Frame, "compaction bubble", "Context compacted (summarize)")
	if !containsRendered(sc.chat, "Context compacted (summarize)") {
		t.Error("compaction bubble missing from chat")
	}
	last := sc.filmstrip().Last()
	if last == nil || last.Label != string(agentic.EventCompact) || renderedContainsLine(last.Frame.Visible, "Context compacted (summarize)") < 0 {
		t.Fatalf("filmstrip last snapshot missing clean compaction bubble: %+v", last)
	}
	if strings.Contains(sc.filmstrip().Render(), "\x1b") {
		t.Error("filmstrip render contains raw escape bytes")
	}
}

func TestSummarizeStreamPanel_FilmstripClearsOnErrorAndClearAndSuppressesReplay(t *testing.T) {
	t.Run("compaction error end clears bottom panel", func(t *testing.T) {
		sc := newUIScenario(t, 110, 34)
		snap := sc.apply(summarizeProgressEventWith("Doomed attempt summary", 20, 10, 700))
		assertRowOrder(t, snap.Frame,
			"summary", "Doomed attempt summary",
			"status", "Summarizing context…",
		)
		endSnap := sc.apply(&agentic.OutputEvent{
			Type:         agentic.EventCompactionEnd,
			CompactionTx: &agentic.CompactionTx{ID: "cx-err", Error: "context deadline exceeded"},
		})
		assertFrameAbsent(t, endSnap.Frame, "Summary stream", "Doomed attempt summary", "Summarizing context…")
	})

	t.Run("EventClear clears bottom panel", func(t *testing.T) {
		sc := newUIScenario(t, 110, 34)
		sc.apply(summarizeProgressEventWith("Summary interrupted by clear", 33, 12, 900))
		clearSnap := sc.apply(&agentic.OutputEvent{Type: agentic.EventClear})
		assertFrameAbsent(t, clearSnap.Frame, "Summary stream", "Summary interrupted by clear", "Summarizing context…")
	})

	t.Run("replay progress never reaches panel or status", func(t *testing.T) {
		sc := newUIScenario(t, 110, 34)
		replayEv := summarizeProgressEventWith("Restored session summary snapshot", 88, 40, 2200)
		replayEv.Metadata["replay"] = "true"
		snap := sc.apply(replayEv)
		assertFrameAbsent(t, snap.Frame, "Summary stream", "Restored session summary snapshot", "Summarizing context…")
		if sc.app.subs.summarizePanel.IsActive() {
			t.Error("replay progress activated summarize panel in scenario")
		}
	})
}

func TestSummarizeStreamPanel_FilmstripStatusbarSpinnerMode(t *testing.T) {
	sc := newUIScenarioCfg(t, 110, 34, &config.TUIConfig{SpinnerLocation: "statusbar"})
	snap := sc.apply(summarizeProgressEventWith("Statusbar mode summary text", 50, 20.0, 1000))
	assertRowOrder(t, snap.Frame,
		"summary body", "Statusbar mode summary text",
		"internal stats line", "Summarizing context… ~50 tokens · 20.0 tok/s · 1.0s",
	)
}
