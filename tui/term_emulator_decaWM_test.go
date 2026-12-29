// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"testing"
)

// DECAWM (\x1b[?7l / \x1b[?7h): the compositor disables auto-wrap for its
// absolutely-positioned output, and `goa attach` relies on a full-width row
// truncating — never wrapping — when the terminal shrank under it. The
// emulator must honour the mode instead of silently wrapping.
func TestTermEmulatorDECAWM(t *testing.T) {
	// Default: wrap on, the reset state of a real terminal.
	e := NewTermEmulator(4, 10)
	e.Process("0123456789ABCDEF")
	if got := e.Visible(0); got != "0123456789" {
		t.Fatalf("wrap-on first row = %q", got)
	}
	if got := e.Visible(1); got != "ABCDEF" {
		t.Fatalf("wrap-on second row = %q, want the wrapped tail", got)
	}

	// Wrap off: a wider-than-terminal run truncates in place. Chars past
	// the last column overwrite the last cell (xterm parks the cursor on the
	// right margin and rewrites it).
	e = NewTermEmulator(4, 10)
	e.Process("\x1b[?7l")
	e.Process("0123456789ABCDEF")
	if got := e.Visible(0); got != "012345678F" {
		t.Fatalf("wrap-off first row = %q", got)
	}
	if got := e.Visible(1); got != "" {
		t.Fatalf("wrap-off second row = %q, want untouched", got)
	}
	// Truncation never scrolls: no row entered scrollback.
	if sb := e.ScrollbackCells(); len(sb) != 0 {
		t.Errorf("wrap-off truncation scrolled %d rows into scrollback", len(sb))
	}

	// Wrap back on: deferred wrap resumes.
	e.Process("\x1b[?7h\x1b[1;1H\x1b[2K")
	e.Process("ABCDEFGHIJKLMN")
	if got := e.Visible(1); got != "KLMN" {
		t.Errorf("wrap re-enabled: second row = %q, want the wrapped tail", got)
	}

	// Reset restores the default.
	e.Reset()
	e.Process("0123456789ABCDEF")
	if got := e.Visible(1); got != "ABCDEF" {
		t.Errorf("after reset wrap = off, second row = %q", got)
	}
}
