// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strconv"
	"strings"
	"testing"
)

// Process is fed arbitrary stream chunks (PTY/socket reads split at any byte
// boundary), and already buffers incomplete escape sequences across calls. A
// multi-byte UTF-8 rune split across two Process calls must likewise decode to
// one cell, never as separate single-byte runes shifting the rest of the row.
func TestTermEmulatorBuffersPartialUTF8AcrossProcessChunks(t *testing.T) {
	const rows, cols = 4, 30
	script := "\x1b[1;1H" + strings.Repeat("─", cols) +
		"\x1b[2;1H╭──╮ ↑⠋ ∞" +
		"\x1b[3;1H日本語と🚀"
	full := NewTermEmulator(rows, cols)
	full.Process(script)

	// Every single split point across the whole byte stream.
	for sp := 1; sp < len(script); sp++ {
		emu := NewTermEmulator(rows, cols)
		emu.Process(script[:sp])
		emu.Process(script[sp:])
		// Filter out splits inside ESC sequences? No: escapes must work too,
		// and already pass via escBuf; asserting every split is stronger.
		assertSplitUTF8Parity(t, full, emu, "split at byte "+strconv.Itoa(sp))
	}

	// Byte-by-byte feeding (extreme fragmentation across every UTF-8 rune).
	emu := NewTermEmulator(rows, cols)
	for i := 0; i < len(script); i++ {
		emu.Process(script[i : i+1])
	}
	assertSplitUTF8Parity(t, full, emu, "byte-by-byte")

	// Three-way split straddling continuation bytes of a 4-byte emoji.
	r := []byte("🚀")
	emu3 := NewTermEmulator(2, 10)
	emu3.Process(string(r[:1]))
	emu3.Process(string(r[1:3]))
	emu3.Process(string(r[3:]) + "!")
	want3 := NewTermEmulator(2, 10)
	want3.Process("🚀!")
	assertSplitUTF8Parity(t, want3, emu3, "three-way 4-byte rune split")
}

func assertSplitUTF8Parity(t *testing.T, want, got *TermEmulator, label string) {
	t.Helper()
	_, rows := want.Size()
	for r := 0; r < rows; r++ {
		wc, gc := want.Cells(r), got.Cells(r)
		for c := range wc {
			if wc[c] != gc[c] {
				t.Fatalf("%s: row %d col %d want %+v got %+v (escBuf=%q)", label, r, c, wc[c], gc[c], got.escBuf)
			}
		}
	}
	wr, wcol := want.Cursor()
	gr, gcol := got.Cursor()
	if wr != gr || wcol != gcol {
		t.Fatalf("%s: cursor want (%d,%d) got (%d,%d)", label, wr, wcol, gr, gcol)
	}
}
