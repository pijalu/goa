// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"
)

func assertSameEmulatorState(t *testing.T, a, b *TermEmulator) {
	t.Helper()
	ar, ac := a.Cursor()
	br, bc := b.Cursor()
	if ar != br || ac != bc || a.pendingWrap != b.pendingWrap {
		t.Fatalf("cursor/pendingWrap mismatch: (%v,%v,%v) vs (%v,%v,%v)", ar, ac, a.pendingWrap, br, bc, b.pendingWrap)
	}
	for r := 0; r < a.h; r++ {
		if a.Visible(r) != b.Visible(r) {
			t.Fatalf("row %d text mismatch:\n%q\n%q", r, a.Visible(r), b.Visible(r))
		}
		ca, cb := a.Cells(r), b.Cells(r)
		for c := 0; c < a.w; c++ {
			if ca[c] != cb[c] {
				t.Fatalf("cell (%d,%d) mismatch: %+v vs %+v", r, c, ca[c], cb[c])
			}
		}
	}
	if strings.Join(a.Scrollback(), "\n") != strings.Join(b.Scrollback(), "\n") {
		t.Fatalf("scrollback mismatch (%d vs %d rows)", len(a.Scrollback()), len(b.Scrollback()))
	}
}

func TestTermEmulatorASCIIMatchesByteAtATime(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 40; i++ {
		sb.WriteString("\x1b[38;5;142mLine ")
		sb.WriteString(itoaStr(i))
		sb.WriteString(" with ascii text and trailing words to wrap across narrow terminal rows\x1b[0m\r\n")
	}
	s := sb.String()

	full := NewTermEmulator(20, 42)
	full.Process(s)

	// Byte-at-a-time is exact for single-byte ASCII and CSI escapes (incomplete
	// escapes are held in escBuf), forcing writePrintable on every char instead
	// of writeASCII batch runs.
	perByte := NewTermEmulator(20, 42)
	for i := 0; i < len(s); i++ {
		perByte.Process(s[i : i+1])
	}
	assertSameEmulatorState(t, full, perByte)
}

func TestTermEmulatorASCIIGraphemeBoundaries(t *testing.T) {
	e := NewTermEmulator(6, 40)
	e.Process("ab世界cd\r\nxe\u0301yz")
	// Row 0: a(0), b(1), 世(2,width2), 界(4,width2), c(6), d(7).
	r0 := e.Cells(0)
	wantText := map[int]string{0: "a", 1: "b", 2: "世", 4: "界", 6: "c", 7: "d"}
	for col, want := range wantText {
		if r0[col].Text != want {
			t.Errorf("row 0 col %d = %q, want %q", col, r0[col].Text, want)
		}
	}
	// Row 1: x(0), e\u0301(1), y(2), z(3).
	r1 := e.Cells(1)
	wantRow1 := map[int]string{0: "x", 1: "e\u0301", 2: "y", 3: "z"}
	for col, want := range wantRow1 {
		if r1[col].Text != want {
			t.Errorf("row 1 col %d = %q, want %q (combining cluster split by ASCII run)", col, r1[col].Text, want)
		}
	}
}

func TestTermEmulatorASCIILineLowAllocs(t *testing.T) {
	e := NewTermEmulator(30, 120)
	// Leading \r resets to column 0 each run so repeated runs never wrap or
	// scroll into scrollback retention (measured separately in scroll alloc tests).
	sample := "\r" + strings.Repeat("plain ascii row text ", 4) // 76 cols: no wrap, no scroll, no escapes
	allocs := testing.AllocsPerRun(200, func() {
		e.Process(sample)
	})
	if allocs != 0 {
		t.Fatalf("ASCII line Process allocated %.2f objects/run, want 0", allocs)
	}
}

func TestTermEmulatorScrollbackStorageTogglePreservesScreen(t *testing.T) {
	ref := NewTermEmulator(12, 50)
	off := NewTermEmulator(12, 50)
	ref.TrackDirty(true)
	off.TrackDirty(true)
	off.SetScrollbackStorage(false)

	stream := ""
	for i := 0; i < 80; i++ {
		stream += "row line " + itoaStr(i) + " some text here\r\n"
	}
	for i := 0; i < len(stream); i += 97 {
		end := min(len(stream), i+97)
		ref.Process(stream[i:end])
		off.Process(stream[i:end])
	}
	if off.ScrollbackLen() != 0 || len(off.Scrollback()) != 0 {
		t.Fatalf("scrollback storage off retained %d rows", off.ScrollbackLen())
	}
	// Screen and cursor are identical to the retaining emulator.
	for r := 0; r < 12; r++ {
		if off.Visible(r) != ref.Visible(r) {
			t.Fatalf("row %d differs with storage off: %q vs %q", r, off.Visible(r), ref.Visible(r))
		}
	}
	ofr, ofc := off.Cursor()
	refr, refc := ref.Cursor()
	if ofr != refr || ofc != refc {
		t.Fatalf("cursor differs with storage off")
	}
	// Re-enabling retains subsequent rows and absolute base stays monotonic.
	baseBefore := off.ScrollbackBase()
	off.SetScrollbackStorage(true)
	off.Process("after re-enable one\r\nafter re-enable two\r\nafter re-enable three\r\n")
	if off.ScrollbackLen() == 0 {
		t.Fatal("scrollback storage re-enable did not retain new rows")
	}
	if off.ScrollbackBase() < baseBefore {
		t.Fatalf("scrollback base moved backwards: %d -> %d", baseBefore, off.ScrollbackBase())
	}
}
