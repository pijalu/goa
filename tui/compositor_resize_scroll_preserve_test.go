// SPDX-License-Identifier: GPL-3.0-or-later

package tui

import (
	"strings"
	"testing"
)

// resizeChatScene builds a bottom-anchored chat scene with n transcript rows
// and a two-row footer chrome band, the layout a live session has.
func resizeChatScene(rows []string, w, termH int) *Scene {
	chat := Layer{
		Name: "chat", Kind: LayerBase,
		Rect: Rect{X: 0, Y: 0, W: w, H: len(rows)}, Content: rows,
	}
	footer := Layer{
		Name: "footer", Kind: LayerBase,
		Rect:    Rect{X: 0, Y: len(rows), W: w, H: 2},
		Content: []string{"FOOTER-A", "FOOTER-B"},
	}
	return &Scene{TerminalW: w, TerminalH: termH, ChromeHeight: 2, Layers: []Layer{chat, footer}}
}

// TestCompositor_WidthResizePreservesTerminalScrollback is the regression test
// for "resizing when scrolling still scrolls back to the top".
//
// A terminal WIDTH change used to emit \x1b[3J (erase scrollback) and re-emit
// the whole transcript at the new width. A terminal whose viewport is scrolled
// up has no position to hold in a history that was just erased: it clamps to
// the top of the freshly written scrollback, so the user's reading position is
// lost and the view lands on the oldest rows of the conversation.
//
// Contract: the resize frame repaints the visible window in place at the new
// width and leaves the terminal's scrollback (and therefore the user's view
// position) alone.
func TestCompositor_WidthResizePreservesTerminalScrollback(t *testing.T) {
	const (
		termH = 10
		oldW  = 40
		newW  = 60
		nRows = 25
	)

	rows := make([]string, nRows)
	for i := range rows {
		rows[i] = "hist-" + itoaStr(i) // short: width-independent content
	}

	term := &fakeTerminal{w: oldW, h: termH}
	comp := NewCompositor(term)
	for n := 1; n <= nRows; n++ {
		comp.Render(resizeChatScene(rows[:n], oldW, termH))
	}

	emu := NewTermEmulator(termH, oldW)
	for _, w := range term.Writes() {
		emu.Process(w)
	}
	sbBefore := emu.ScrollbackLen()
	if sbBefore < 10 {
		t.Fatalf("pre-resize scrollback too short (%d rows) — test setup broken", sbBefore)
	}

	// Width change. The transcript is re-rendered at the new width.
	term.w = newW
	frameIdx := len(term.Writes())
	comp.Render(resizeChatScene(rows, newW, termH))
	frames := term.Writes()[frameIdx:]
	if len(frames) == 0 {
		t.Fatal("width resize emitted no frame")
	}
	resize := strings.Join(frames, "")

	if strings.Contains(resize, "\x1b[3J") {
		t.Errorf("width resize erased the terminal scrollback (\\x1b[3J) — a scrolled-up viewport is clamped to the top of the new history: %q", resize)
	}
	if strings.Contains(resize, "\x1b[2J") {
		t.Errorf("width resize cleared the screen (\\x1b[2J) — the window must be repainted row by row in place: %q", resize)
	}
	if crlf := strings.Count(resize, "\r\n"); crlf > termH {
		t.Errorf("width resize re-emitted %d rows through line feeds — history was rewritten instead of left alone", crlf)
	}

	// The terminal keeps every row it had, and its visible window carries the
	// tail of the transcript at the new width.
	emu.Process(resize)
	if emu.ScrollbackLen() < sbBefore {
		t.Errorf("scrollback shrank from %d to %d rows on a width resize", sbBefore, emu.ScrollbackLen())
	}
	screen := ""
	for r := 0; r < termH; r++ {
		screen += emu.Visible(r) + "\n"
	}
	for _, want := range []string{"hist-24", "FOOTER-B"} {
		if !strings.Contains(screen, want) {
			t.Errorf("visible window after resize missing %q\n--- screen ---\n%s", want, screen)
		}
	}
}

// TestCompositor_ResizeThenGrowthEmitsOnlyNewHistoryRows pins the seam after a
// scrollback-preserving resize: the next newly scrolled-off canvas row is
// emitted exactly once and the rows that were already history are not repeated.
func TestCompositor_ResizeThenGrowthEmitsOnlyNewHistoryRows(t *testing.T) {
	const (
		termH = 10
		oldW  = 40
		newW  = 60
		nRows = 25
	)

	rows := make([]string, nRows+2)
	for i := range rows {
		rows[i] = "hist-" + itoaStr(i)
	}

	term := &fakeTerminal{w: oldW, h: termH}
	comp := NewCompositor(term)
	for n := 1; n <= nRows; n++ {
		comp.Render(resizeChatScene(rows[:n], oldW, termH))
	}
	emu := NewTermEmulator(termH, oldW)
	for _, w := range term.Writes() {
		emu.Process(w)
	}

	term.w = newW
	afterResize := len(term.Writes())
	comp.Render(resizeChatScene(rows[:nRows], newW, termH))
	for _, w := range term.Writes()[afterResize:] {
		emu.Process(w)
	}
	sbAtResize := emu.ScrollbackLen()

	// Two more transcript rows: their scrolled-off rows land in history once.
	afterGrowth := len(term.Writes())
	comp.Render(resizeChatScene(rows, newW, termH))
	for _, w := range term.Writes()[afterGrowth:] {
		emu.Process(w)
	}

	added := emu.ScrollbackLen() - sbAtResize
	if added != 2 {
		t.Errorf("growth after resize pushed %d rows into history, want 2", added)
	}
	joined := strings.Join(emu.Scrollback(), "\n")
	if strings.Count(joined, "hist-17") > 1 {
		t.Errorf("history row repeated across the resize seam:\n%s", joined)
	}
}
