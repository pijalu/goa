// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"
)

// TestCompositor_ResizeKeepsHistoryInTerminalScrollback is the emulator-backed
// counterpart of TestCompositor_WidthResizePreservesTerminalScrollback: with a
// bottom-anchored chat viewport (content taller than the screen, chrome pinned
// at the bottom), a width resize must NOT erase the terminal scrollback. The
// replay keeps ONE emulator for the whole session — exactly what the terminal
// sees — so a wiped history shows up as missing rows and a scrolled-up viewport
// would have been thrown back to the top of the new history.
func TestCompositor_ResizeKeepsHistoryInTerminalScrollback(t *testing.T) {
	const (
		termH = 10
		oldW  = 40
		newW  = 60
		// Chat viewport height (transcript area); 2 chrome rows pinned below.
		chatH     = termH - 2
		historyN  = 25 // history lines: more than the visible chat area
		chromeRow = "FOOTER"
	)

	term := &fakeTerminal{w: oldW, h: termH}
	comp := NewCompositor(term)

	// Chat layer: the full transcript (ChatViewport.Render returns every entry;
	// the compositor window-manages the overflow). Bottom-anchored within the
	// reserved viewport height when content is shorter than the screen.
	history := make([]string, historyN)
	for i := range history {
		history[i] = "history-line-" + itoaStr(i)
	}

	mkScene := func(n int, w int) *Scene {
		chat := Layer{
			Name: "chat", Kind: LayerBase,
			Rect:    Rect{X: 0, Y: 0, W: w, H: n},
			Content: history[:n],
		}
		chrome := Layer{
			Name: "footer", Kind: LayerBase,
			Rect:    Rect{X: 0, Y: n, W: w, H: 2},
			Content: []string{chromeRow, chromeRow},
		}
		return &Scene{TerminalW: w, TerminalH: termH, ChromeHeight: 2, Layers: []Layer{chat, chrome}}
	}

	// Grow the transcript one line at a time across the screen-full threshold,
	// mirroring a live session (each render advances the scroll watermark).
	for n := 1; n <= historyN; n++ {
		comp.Render(mkScene(n, oldW))
	}

	// Sanity: before resize, the oldest history must already be in the
	// terminal scrollback (it scrolled off the top long ago).
	emu := NewTermEmulator(termH, oldW)
	for _, w := range term.writes {
		emu.Process(w)
	}
	preSB := strings.Join(emu.Scrollback(), "\n")
	if !strings.Contains(preSB, "history-line-0") {
		t.Fatalf("pre-resize scrollback missing oldest history (watermark broken):\n%s", preSB)
	}

	// Width resize: 40 -> 60. Same full transcript re-rendered at the new width.
	// The emulator keeps its 40-column geometry (it cannot resize); every row in
	// this scenario is shorter than that, so only the scrollback and the screen
	// content are under test, not the wrap width.
	term.w = newW
	resizeFrameIdx := len(term.writes)
	comp.Render(mkScene(historyN, newW))
	newWrites := term.writes[resizeFrameIdx:]
	for _, w := range newWrites {
		emu.Process(w)
	}

	// After resize, the earliest history line must still be reachable in the
	// terminal scrollback — the resize repaints the window, it does not rewrite
	// history.
	sb := strings.Join(emu.Scrollback(), "\n")
	scr := ""
	for r := 0; r < termH; r++ {
		scr += emu.Visible(r) + "\n"
	}
	if !strings.Contains(sb+scr, "history-line-0") {
		t.Errorf("oldest history line lost on width resize\n--- scrollback ---\n%s\n--- screen ---\n%s", sb, scr)
	}
	if !strings.Contains(scr, "history-line-"+itoaStr(historyN-1)) {
		t.Errorf("visible window after resize does not show the transcript tail\n--- screen ---\n%s", scr)
	}
	// And the scrollback must not be dominated by blank rows.
	blank := 0
	for _, row := range emu.Scrollback() {
		if strings.TrimSpace(row) == "" {
			blank++
		}
	}
	if blank > 2 {
		t.Errorf("scrollback has %d blank rows after resize (history replaced by blanks)\n--- scrollback ---\n%s", blank, sb)
	}
}
