// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import "testing"

// TestWindowMapping_OverfullChromeKeepsRealTranscriptRow pins the two
// boundaries needed when pinned chrome is taller than the terminal. The last
// transcript row stays visible, hidden chrome rows are skipped, and the last
// termH-1 chrome rows remain bottom-pinned. A one-row filler in place of the
// transcript is not equivalent: its mutable tail would be committed too early.
func TestWindowMapping_OverfullChromeKeepsRealTranscriptRow(t *testing.T) {
	const (
		canvasLen = 20
		termH     = 5
		chromeH   = 6
	)
	m := newWindowMapping(canvasLen, termH, chromeH, 0)
	if m.top != 13 || m.transcriptEnd != 14 || m.contentEnd != 14 {
		t.Fatalf("transcript geometry = top %d, end %d, contentEnd %d; want 13, 14, 14",
			m.top, m.transcriptEnd, m.contentEnd)
	}
	if m.chromeStart != 16 || m.windowH != 1 {
		t.Fatalf("chrome geometry = start %d, windowH %d; want 16, 1", m.chromeStart, m.windowH)
	}

	wantRows := []int{13, 16, 17, 18, 19}
	for screenRow, want := range wantRows {
		got, ok := m.canvasRow(screenRow)
		if !ok || got != want {
			t.Errorf("screen row %d maps to canvas row %d, %v; want %d, true", screenRow+1, got, ok, want)
		}
	}
}

func TestWindowMapping_NormalChromeGeometryUnchanged(t *testing.T) {
	m := newWindowMapping(20, 5, 2, 0)
	if m.top != 15 || m.contentEnd != 18 || m.chromeStart != 18 || m.windowH != 3 {
		t.Fatalf("unexpected normal geometry: %+v", m)
	}
	for screenRow, want := range []int{15, 16, 17, 18, 19} {
		got, ok := m.canvasRow(screenRow)
		if !ok || got != want {
			t.Errorf("screen row %d maps to canvas row %d, %v; want %d, true", screenRow+1, got, ok, want)
		}
	}
}
