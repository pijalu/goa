// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"testing"
)

// TestTermEmulatorScrollRowAllocationBudget guards against per-line-feed heap
// churn during scrollback pushes (terminal restore drain reuses small scroll
// regions and pushes thousands of rows through lineFeed).
func TestTermEmulatorScrollRowAllocationBudget(t *testing.T) {
	e := NewTermEmulator(24, 120)
	e.Process("\x1b[1;2r\x1b[1;1H")

	warm := strings.Builder{}
	for i := 0; i < MaxScrollbackRows+4*scrollbackTrimBatch; i++ {
		fmt.Fprintf(&warm, "\x1b[31mrow-%06d\x1b[0m padded transcript content\r\n", i)
	}
	e.Process(warm.String())

	const rowsPerRun = 32
	var batch strings.Builder
	for i := 0; i < rowsPerRun; i++ {
		fmt.Fprintf(&batch, "\x1b[32mmeasure-%06d\x1b[0m padded transcript content\r\n", i)
	}
	batchStr := batch.String()
	e.Process(batchStr)

	allocs := testing.AllocsPerRun(10, func() {
		e.Process(batchStr)
	})
	perRow := allocs / rowsPerRun
	t.Logf("lineFeed allocations per scrolled row: %.2f (total per %d rows: %.1f)", perRow, rowsPerRun, allocs)
	if perRow > 3.0 {
		t.Fatalf("lineFeed allocated %.2f times per scrolled row, want <= 3.0 (scrollback line-feed churn)", perRow)
	}
}

// TestTermEmulatorScrollPreservesUntouchedRows pins down that recycling row
// storage never aliases or clears rows outside the scrolled region, and that
// scrollback text and cell attributes stay exact across eviction batches.
func TestTermEmulatorScrollPreservesUntouchedRows(t *testing.T) {
	const h, w = 12, 40
	e := NewTermEmulator(h, w)
	for r := 1; r <= h; r++ {
		e.Process(fmt.Sprintf("\x1b[%d;1H\x1b[2K\x1b[3%dmPIN_%02d_\x1b[0m", r, (r%6)+1, r))
	}
	type snapshot struct {
		text  string
		cells []CellAttrs
	}
	before := make([]snapshot, h)
	for r := 0; r < h; r++ {
		before[r].text = e.Visible(r)
		before[r].cells = e.Cells(r)
	}

	// Scroll small DECSTBM region [3, 6] thousands of times (crosses multiple
	// scrollback eviction batches), then verify rows 1,2 and 7..12 never changed.
	e.Process("\x1b[3;6r")
	flood := strings.Builder{}
	for i := 0; i < MaxScrollbackRows+3*scrollbackTrimBatch; i++ {
		flood.WriteString(fmt.Sprintf("\x1b[6;1H\x1b[38;5;214mitem-%05d\x1b[0m\n", i))
	}
	e.Process(flood.String())

	for r := 0; r < h; r++ {
		if r >= 2 && r < 6 {
			continue // inside scroll region [3, 6] (0-indexed 2..5)
		}
		assertEmulatorRowUnchanged(t, e, r, before[r].text, before[r].cells)
	}

	assertNewestScrollbackRow(t, e, w)
}

func assertNewestScrollbackRow(t *testing.T, e *TermEmulator, w int) {
	t.Helper()
	n := e.ScrollbackLen()
	base := e.ScrollbackBase()
	if n == 0 || n > MaxScrollbackRows {
		t.Fatalf("unexpected scrollback len %d (cap %d)", n, MaxScrollbackRows)
	}
	last := e.ScrollbackRow(base + n - 1)
	if len(last) != w {
		t.Fatalf("ScrollbackRow width = %d, want %d", len(last), w)
	}
	var sb strings.Builder
	for _, cell := range last {
		sb.WriteString(cell.Text)
	}
	if !strings.Contains(sb.String(), "item-") {
		t.Fatalf("last scrollback row missing expected text: %q", sb.String())
	}
	if last[0].FG != "38;5;214" {
		t.Fatalf("scrollback first cell lost foreground color: %+v", last[0])
	}
}

func assertEmulatorRowUnchanged(t *testing.T, e *TermEmulator, r int, wantText string, wantCells []CellAttrs) {
	t.Helper()
	if got := e.Visible(r); got != wantText {
		t.Fatalf("row %d text changed outside region: got %q want %q", r+1, got, wantText)
	}
	for c := 0; c < len(wantCells); c++ {
		if got := e.Cell(r, c); got != wantCells[c] {
			t.Fatalf("cell (%d,%d) outside region changed: got %+v want %+v", r, c, got, wantCells[c])
		}
	}
}
