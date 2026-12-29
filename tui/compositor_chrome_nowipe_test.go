// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"
)

// TestCompositor_ChromeBandShrinkDoesNotWipeScrollback pins that a bottom-chrome
// band getting shorter (a status line expiring, a bubble closing) with the SAME
// transcript rows above it is NOT a transcript collapse: the watermark rows are
// still exact canvas rows in terminal scrollback, so wiping scrollback and
// re-emitting the whole transcript is pure waste and yanks the terminal view.
func TestCompositor_ChromeBandShrinkDoesNotWipeScrollback(t *testing.T) {
	const w, h, chromeH = 60, 10, 3
	term := &fakeTerminal{w: w, h: h}
	comp := NewCompositor(term)

	rows := make([]string, 120)
	for i := range rows {
		rows[i] = "line-" + itoaStr(i)
	}
	for n := 1; n <= len(rows); n++ {
		comp.Render(dipScene(w, h, chromeH, rows[:n]))
	}
	wmBefore := comp.ScrollWatermark()
	if wmBefore < 90 {
		t.Fatalf("precondition: deep watermark expected, got %d", wmBefore)
	}
	wipesBefore := countWipes(term)

	// Status line expires: chrome band drops from 3 rows to 2 rows while every
	// transcript row above chrome stays identical (same contentEnd).
	comp.Render(dipScene(w, h, 2, rows))
	comp.Render(dipScene(w, h, 2, rows))

	if w := countWipes(term); w != wipesBefore {
		t.Errorf("chrome band shrink wiped scrollback %d times (want 0 new wipes)", w-wipesBefore)
	}
	if comp.RecoveryPending() {
		t.Errorf("chrome band shrink left a recovery frame pending (spurious blackout episode)")
	}
	if wm := comp.ScrollWatermark(); wm != wmBefore {
		t.Errorf("chrome band shrink moved scrollback watermark from %d to %d", wmBefore, wm)
	}

	emu := NewTermEmulator(h, w)
	for _, wr := range term.Writes() {
		emu.Process(wr)
	}
	assertCommittedRowsInScrollback(t, emu, rows, wmBefore)
	assertTailRowsOnScreen(t, emu, h, rows, wmBefore)
}

func assertCommittedRowsInScrollback(t *testing.T, emu *TermEmulator, rows []string, wmBefore int) {
	t.Helper()
	sb := emu.Scrollback()
	for i := 0; i < wmBefore; i++ {
		if countExactRows(sb, rows[i]) != 1 {
			t.Fatalf("committed row %q count in scrollback changed after chrome shrink", rows[i])
		}
	}
}

func assertTailRowsOnScreen(t *testing.T, emu *TermEmulator, h int, rows []string, wmBefore int) {
	t.Helper()
	visible := make([]string, h)
	for r := 0; r < h; r++ {
		visible[r] = strings.TrimSpace(emu.Visible(r))
	}
	joinedVis := strings.Join(visible, "\n")
	for i := wmBefore; i < len(rows); i++ {
		if !strings.Contains(joinedVis, rows[i]) {
			t.Errorf("uncommitted tail row %q missing from screen after chrome shrink", rows[i])
		}
	}
}
