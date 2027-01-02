// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"fmt"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/tui"
)

// mountSummarizeStreamPanel creates and mounts the live summarize stream panel
// as bottom chrome immediately before the caller's status-line block. In
// "statusbar" spinner mode the in-chat StatusMsg is not mounted, so the panel
// renders the speed/size stats line itself; otherwise StatusMsg owns it.
func (a *App) mountSummarizeStreamPanel(engine *tui.TUI) *tui.SummarizeStreamPanel {
	panel := tui.NewSummarizeStreamPanel()
	if a.subs != nil {
		panel.SetShowStatsLine(spinnerLocation(a.subs.cfg) == "statusbar")
		a.subs.summarizePanel = panel
	}
	if engine != nil {
		engine.AddChild(panel)
	}
	return panel
}

func formatSummarizeProgress(timings *agentic.TokenTimings) string {
	if timings == nil {
		return "Summarizing context…"
	}
	label := fmt.Sprintf("Summarizing context… ~%d tokens", timings.PredictedN)
	if timings.PredictedPerSecond > 0 {
		label += fmt.Sprintf(" · %.1f tok/s", timings.PredictedPerSecond)
	}
	return fmt.Sprintf("%s · %.1fs", label, timings.PredictedMs/1000)
}

// handleSummarizeProgress streams the accumulated summary snapshot into the
// pinned bottom panel and keeps speed/size telemetry on the status line. The
// event deliberately bypasses handleTokenStats and chat, so auxiliary
// compaction tokens never enter session totals and summary text never enters
// the transcript. Restored/replayed events are ignored.
func (a *App) handleSummarizeProgress(ev *agentic.OutputEvent) {
	if ev == nil || a.replayBatch || isReplay(ev) {
		return
	}
	if a.subs == nil {
		return
	}
	a.summarizeStatusActive = true
	stats := formatSummarizeProgress(ev.Timings)
	a.summarizeStatusLabel = stats
	if a.subs.statusMsg != nil {
		a.subs.statusMsg.Show(stats)
	}
	if a.subs.summarizePanel != nil {
		a.subs.summarizePanel.SetState(ev.Text, stats)
	}
	if a.subs.tuiEngine != nil {
		a.subs.tuiEngine.RequestRender()
	}
}

// clearSummarizeProgress clears only panel/spinner activity owned by summarize.
// Unrelated status/footer activity and remote/fresh-window transactions are
// left untouched.
func (a *App) clearSummarizeProgress() {
	if !a.summarizeStatusActive {
		return
	}
	a.summarizeStatusActive = false
	if a.subs == nil {
		return
	}
	if a.subs.summarizePanel != nil {
		a.subs.summarizePanel.Clear()
	}
	if a.subs.statusMsg != nil {
		a.subs.statusMsg.Clear()
	}
	if a.subs.tuiEngine != nil {
		a.subs.tuiEngine.RequestRender()
	}
}

// turnInProgress reports whether the foreground agent turn is still running
// (submit armed it, EventEnd disarmed it). The status spinner is owned by the
// commandLoop, so this is only consulted from loop handlers.
func (a *App) turnInProgress() bool {
	a.statsMu.Lock()
	defer a.statsMu.Unlock()
	return a.sessionActive
}

// restoreInTurnSpinner hands the status line back to the still-running turn
// after a mid-turn summarize released it (tool-wait auto-summarize while a
// tool call such as ask_user_question executes, threshold compaction mid-turn):
// compaction end must not leave the spinner dark until the next tool call or
// stream block re-shows a label. preSummarize is the status captured before
// clearSummarizeProgress wiped it. When that label belongs to newer activity
// (not the summarize text), it is re-asserted; otherwise the live in-turn
// label is restored (tool-call progress for an open batch, "Answering..."
// otherwise). An idle compaction end (turn already ended) keeps the spinner
// off.
func (a *App) restoreInTurnSpinner(preSummarize string) {
	if a.subs == nil || a.subs.statusMsg == nil || !a.turnInProgress() {
		return
	}
	if preSummarize != "" && preSummarize != a.summarizeStatusLabel {
		a.subs.statusMsg.Show(preSummarize)
		return
	}
	a.setStreamingStatus()
	if a.subs.tuiEngine != nil {
		a.subs.tuiEngine.RequestRender()
	}
}
