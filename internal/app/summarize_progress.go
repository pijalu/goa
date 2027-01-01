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
