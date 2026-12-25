// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"
	"unsafe"

	"github.com/pijalu/goa/internal/ansi"
)

func TestApplyLineResetsClosesPenWithoutReallocatingClosedRows(t *testing.T) {
	const reset = "\x1b[0m"
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain text needs no reset", "plain text", "plain text"},
		{"unicode plain needs no reset", "héllo 世界 🚀", "héllo 世界 🚀"},
		{"empty row untouched", "", ""},
		{"already reset row reused", "\x1b[38;5;120mstyled" + reset, "\x1b[38;5;120mstyled" + reset},
		{"open sgr gets reset", "\x1b[31mred", "\x1b[31mred" + reset},
		{"mid reset trailing text still closed", "a\x1b[0mb", "a\x1b[0mb" + reset},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			canvas := []string{tc.in}
			out := applyLineResets(canvas, 0, len(canvas))
			if out[0] != tc.want {
				t.Fatalf("applyLineResets(%q) = %q, want %q", tc.in, out[0], tc.want)
			}
			if !penClosed(out[0], out[0]) {
				t.Fatalf("row %q not pen-closed after applyLineResets", out[0])
			}
			if tc.in != "" && tc.want == tc.in && unsafe.StringData(out[0]) != unsafe.StringData(tc.in) {
				t.Fatalf("already closed/plain row %q was reallocated", tc.in)
			}
		})
	}
}

func TestComposePlainAndPreResetRowsPaintExpectedScreen(t *testing.T) {
	const width, height, chromeH = 80, 12, 2
	rows := make([]string, 30)
	for i := range rows {
		rows[i] = "plain backlog line " + string(rune('a'+i%26))
	}
	rows[28] = "\x1b[32mpre-reset line\x1b[0m"
	rows[29] = "\x1b[33mopen-sgr line"
	term := &fakeTerminal{w: width, h: height}
	comp := NewCompositor(term)
	comp.Clear()
	emu := NewTermEmulator(height, width)
	chrome := []string{"status", "input"}
	scene := makeSizedDrainScene(rows, chrome, width, height, comp.ClearGen())
	comp.Render(scene)
	feedEmulatorFromTerm(emu, term, 0, 0)

	canvas := make([]string, len(rows)+chromeH)
	copy(canvas, rows)
	copy(canvas[len(rows):], chrome)
	m := newWindowMapping(len(canvas), height, chromeH, comp.ScrollWatermark())
	for sr := 0; sr < height; sr++ {
		ci, ok := m.canvasRow(sr)
		if !ok || ci < 0 || ci >= len(canvas) {
			continue
		}
		want := strings.TrimRight(ansi.Strip(canvas[ci]), " ")
		got := strings.TrimRight(emu.Visible(sr), " ")
		if got != want {
			t.Fatalf("screen row %d (canvas %d) = %q, want %q", sr, ci, got, want)
		}
	}
}
