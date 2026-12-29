// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/tui"
)

const reopenedPromptBandTitle = "Default turn budget for reopened goals"

func newBandReopenBlocksEngine(t *testing.T, cols, rows int) (*tui.TUI, *VirtualTerminal, *overlayBlocksSink, *tui.Editor) {
	t.Helper()
	vt := NewVirtualTerminal(cols, rows)
	vt.SetPlane(PlaneBlocks)
	sink := &overlayBlocksSink{}
	vt.SetSink(sink)

	engine := tui.NewTUI(vt)
	cv := tui.NewChatViewport()
	status := tui.NewStatusMsg()
	ed := tui.NewEditor()
	footer := tui.NewFooter()
	status.SetTUI(engine)
	ed.SetTUI(engine)
	engine.AddChild(cv)
	engine.AddChild(status)
	engine.AddChild(ed)
	engine.AddChild(footer)
	engine.SetFocus(ed)
	if err := engine.Start(); err != nil {
		t.Fatalf("engine start: %v", err)
	}
	engine.RunLoops()
	t.Cleanup(func() {
		engine.Stop()
		vt.Stop()
	})

	engine.ApplySync(func() {
		cv.AddUserMessage("BAND_REOPEN_TRANSCRIPT_LINE")
	})
	return engine, vt, sink, ed
}

func promptBandVisible(rows []string, ovl bool, chrome int) bool {
	if ovl || chrome <= 0 || len(rows) < chrome {
		return false
	}
	bandLines := strings.Split(strings.Join(rows[len(rows)-chrome:], "\n"), "\n")
	hasTitle, hasPrefill := false, false
	for _, ln := range bandLines {
		if strings.Contains(ln, "┨") && strings.Contains(ln, reopenedPromptBandTitle) {
			hasTitle = true
		}
		if strings.TrimSpace(ln) == "7" {
			hasPrefill = true
		}
	}
	return hasTitle && hasPrefill
}

func openPromptBand(ed *tui.Editor) {
	ed.SetTitle(reopenedPromptBandTitle)
	ed.SetPromptInputMode(true)
	ed.SetText("7")
}

func TestBlocksPlaneReopenedPromptPaintsBandAfterSelectorOverlay(t *testing.T) {
	for _, batchPreview := range []bool{false, true} {
		name := "normal"
		if batchPreview {
			name = "batch_preview"
		}
		t.Run(name, func(t *testing.T) {
			engine, _, sink, ed := newBandReopenBlocksEngine(t, 100, 30)
			if batchPreview {
				engine.ApplySync(func() { engine.SetBatchPreviewMode(true) })
			}

			// 1. Open prompt with prefill 0, edit to 7, and let band-only preview
			// paint and cache that band (title + "7").
			engine.ApplySync(func() {
				ed.SetTitle(reopenedPromptBandTitle)
				ed.SetPromptInputMode(true)
				ed.SetText("0")
			})
			_, _, _ = pollOverlayBrowserState(sink, 2*time.Second, func(rows []string, ovl bool, chrome int) bool {
				return !ovl && strings.Contains(strings.Join(rows, "\n"), reopenedPromptBandTitle)
			})
			engine.ApplySync(func() { ed.SetText("7") })
			_, _, _ = pollOverlayBrowserState(sink, 2*time.Second, promptBandVisible)

			// 2. Close prompt back to menu and open selector atomically on commandLoop,
			// clearing editor text to the pre-prompt draft ("") — bandPrevRows still
			// caches prompt title + "7", while full selector frames repaint v.grid.
			engine.ApplySync(func() {
				ed.SetPromptInputMode(false)
				ed.SetTitle("")
				ed.SetText("")
				engine.ShowSelector("Defaults:", []tui.SelectorItem{
					{Value: "autonomy", Label: "Autonomy"},
					{Value: "turn_budget", Label: "Turn budget"},
				}, "")
			})
			rows, ovl, chrome := pollOverlayBrowserState(sink, 2*time.Second, func(rows []string, ovl bool, chrome int) bool {
				return ovl && chrome > 0 && strings.Contains(strings.Join(rows, "\n"), "Turn budget")
			})
			if !ovl || strings.Contains(strings.Join(rows[max(0, len(rows)-chrome):], "\n"), reopenedPromptBandTitle) {
				t.Fatalf("selector overlay setup did not replace prompt band: ovl=%v\n%s", ovl, strings.Join(rows, "\n"))
			}
			time.Sleep(150 * time.Millisecond)

			// 3. Pick Turn budget: close selector and reopen the same prompt with the
			// exact same prefill "7" atomically on commandLoop.
			engine.ApplySync(func() {
				engine.HideAllOverlaysSync()
				openPromptBand(ed)
			})

			rows, ovl, chrome = pollOverlayBrowserState(sink, 2*time.Second, promptBandVisible)
			if !promptBandVisible(rows, ovl, chrome) {
				t.Fatalf("reopened prompt band not painted in browser rows (batchPreview=%v): ovl=%v chrome=%d\nrows:\n%s", batchPreview, ovl, chrome, strings.Join(rows, "\n"))
			}
			assertOverlayCellsStayVisible(t, sink, promptBandVisible)
		})
	}
}
