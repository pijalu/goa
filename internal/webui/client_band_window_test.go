// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strconv"
	"strings"
	"testing"
)

// bandFrameDoc builds a frame document with the given screen geometry, band
// height, cursor and row patches — the wire shape the server ships to a console
// plane.
func bandFrameDoc(t *testing.T, rows, chrome int, cur Cursor, patches ...RowPatch) string {
	t.Helper()
	b, err := NewFrameCodec().EncodeFrame(&Frame{
		Cols:    80,
		Rows:    rows,
		Chrome:  chrome,
		Cursor:  cur,
		Patches: patches,
	})
	if err != nil {
		t.Fatalf("encode frame: %v", err)
	}
	return string(b)
}

// bandPatches builds one patch per row in [from, to) carrying "band-<row>".
func bandPatches(from, to int) []RowPatch {
	out := make([]RowPatch, 0, to-from)
	for r := from; r < to; r++ {
		out = append(out, RowPatch{Row: r, Runs: []Run{{Text: "band-" + strconv.Itoa(r)}}})
	}
	return out
}

// rowText returns the text of #rows' child k.
func (h *clientHarness) rowText(t *testing.T, k int) string {
	t.Helper()
	return h.text(t, h.childAt(t, h.el(t, "rows"), k))
}

// TestClientJS_BlocksPlaneMaterializesOnlyTheChromeBand is bugs.md item 4's
// client-side contract: the console page's #grid holds the chrome band, never
// the whole screen. The server ships band patches only; the page must not
// materialize a row element for every screen row (the transcript/mascot cells
// #blocks already carries as HTML).
func TestClientJS_BlocksPlaneMaterializesOnlyTheChromeBand(t *testing.T) {
	h := newClientHarnessIn(t, "blocks")
	rowsEl := h.el(t, "rows")

	// Screen 24 rows, band 6 rows: rows 18..23 are the band.
	h.deliver(t, bandFrameDoc(t, 24, 6, Cursor{Row: 20, Col: 2, Visible: true}, bandPatches(18, 24)...))

	if got := h.count(t, rowsEl); got != 6 {
		t.Fatalf("#rows children = %d, want 6 (the chrome band height)", got)
	}
	if got := h.rowText(t, 0); !strings.Contains(got, "band-18") {
		t.Fatalf("#rows[0] = %q, want the band's first row (band-18)", got)
	}
	if got := h.rowText(t, 5); !strings.Contains(got, "band-23") {
		t.Fatalf("#rows[5] = %q, want the band's last row (band-23)", got)
	}

	// A patch above the band (a mascot/transcript cell) must never reach the
	// band DOM: the conversation is #blocks' job.
	h.deliver(t, bandFrameDoc(t, 24, 6, Cursor{Row: 20, Col: 2, Visible: true},
		RowPatch{Row: 3, Runs: []Run{{Text: "MASCOT-CELL"}}}))

	if got := h.count(t, rowsEl); got != 6 {
		t.Fatalf("#rows children = %d after an above-band patch, want 6", got)
	}
	for k := 0; k < 6; k++ {
		if strings.Contains(h.rowText(t, k), "MASCOT-CELL") {
			t.Fatalf("#rows[%d] materialized an above-band cell: %q", k, h.rowText(t, k))
		}
	}

	// The caret lives inside the band: model row 20 -> band row 2.
	caret := h.el(t, "caret")
	if caret.Get("hidden").ToBoolean() {
		t.Fatal("caret hidden with a visible cursor inside the band")
	}
	style := caret.Get("style").ToObject(h.vm)
	if got := style.Get("top").String(); got != "32px" {
		t.Fatalf("caret top = %q, want 32px (band row 2 x 16px)", got)
	}
	if got := style.Get("left").String(); got != "24px" {
		t.Fatalf("caret left = %q, want 24px (PAD 8 + col 2 x 8px)", got)
	}

	// A cursor above the band window has nowhere to draw: the caret hides
	// rather than sit over the HTML conversation above #grid.
	h.deliver(t, bandFrameDoc(t, 24, 6, Cursor{Row: 5, Col: 0, Visible: true}))
	if !caret.Get("hidden").ToBoolean() {
		t.Fatal("caret visible for a cursor outside the band window")
	}
}

// TestClientJS_BlocksPlaneBandFollowsOverlayWindow checks the band geometry
// moving (an input-capturing overlay / popup grows the band above the chrome):
// #rows materializes the new window and shrinks back with it.
func TestClientJS_BlocksPlaneBandFollowsOverlayWindow(t *testing.T) {
	h := newClientHarnessIn(t, "blocks")
	rowsEl := h.el(t, "rows")

	h.deliver(t, bandFrameDoc(t, 24, 6, Cursor{Row: 22, Col: 0, Visible: true}, bandPatches(18, 24)...))
	if got := h.count(t, rowsEl); got != 6 {
		t.Fatalf("setup: #rows children = %d, want 6", got)
	}

	// Popup opens: the band grows to rows 16..23 (8 rows).
	h.deliver(t, bandFrameDoc(t, 24, 8, Cursor{Row: 22, Col: 0, Visible: true}, bandPatches(16, 24)...))
	if got := h.count(t, rowsEl); got != 8 {
		t.Fatalf("#rows children = %d after band growth, want 8", got)
	}
	if got := h.rowText(t, 0); !strings.Contains(got, "band-16") {
		t.Fatalf("#rows[0] = %q, want band-16 after the band grew", got)
	}

	// Popup closes: back to 6 rows, model row 18 at the top.
	h.deliver(t, bandFrameDoc(t, 24, 6, Cursor{Row: 22, Col: 0, Visible: true}, bandPatches(18, 24)...))
	if got := h.count(t, rowsEl); got != 6 {
		t.Fatalf("#rows children = %d after band shrank, want 6", got)
	}
	if got := h.rowText(t, 0); !strings.Contains(got, "band-18") {
		t.Fatalf("#rows[0] = %q, want band-18 after the band shrank", got)
	}
}

// TestClientJS_CellsPlaneKeepsTheWholeScreen pins the other half of the plane
// contract: the terminal page's #rows is the full live screen (every row from
// 0), with the caret in whole-screen coordinates.
func TestClientJS_CellsPlaneKeepsTheWholeScreen(t *testing.T) {
	h := newClientHarnessIn(t, "cells")
	rowsEl := h.el(t, "rows")

	h.deliver(t, bandFrameDoc(t, 24, 0, Cursor{Row: 20, Col: 0, Visible: true},
		RowPatch{Row: 0, Runs: []Run{{Text: "mascot-cell"}}}))

	if got := h.count(t, rowsEl); got != 24 {
		t.Fatalf("#rows children = %d, want 24 (the whole screen)", got)
	}
	if got := h.rowText(t, 0); !strings.Contains(got, "mascot-cell") {
		t.Fatalf("#rows[0] = %q, want mascot-cell", got)
	}
	caret := h.el(t, "caret")
	if caret.Get("hidden").ToBoolean() {
		t.Fatal("caret hidden in the cells plane with a visible cursor")
	}
	if got := caret.Get("style").ToObject(h.vm).Get("top").String(); got != "328px" {
		t.Fatalf("caret top = %q, want 328px (PAD 8 + row 20 x 16px)", got)
	}
}

// TestClientJS_BlocksPlaneRowsNeverExceedTheBand is the property the console
// bug broke: whatever the frame ships, #rows' child count equals the band
// height the page was told (a patch list, a resize, a cursor-only frame).
func TestClientJS_BlocksPlaneRowsNeverExceedTheBand(t *testing.T) {
	h := newClientHarnessIn(t, "blocks")
	rowsEl := h.el(t, "rows")

	h.deliver(t, bandFrameDoc(t, 53, 6, Cursor{Row: 49, Col: 0, Visible: true}, bandPatches(47, 53)...))
	if got := h.count(t, rowsEl); got != 6 {
		t.Fatalf("#rows children = %d, want 6 for a 53-row screen with a 6-row band", got)
	}
	// A cursor-only frame (no patches at all) must not change the row count.
	h.deliver(t, bandFrameDoc(t, 53, 6, Cursor{Row: 49, Col: 3, Visible: true}))
	if got := h.count(t, rowsEl); got != 6 {
		t.Fatalf("#rows children = %d after a cursor-only frame, want 6", got)
	}
	// A geometry change (screen grew, band unchanged) keeps the band the band.
	h.deliver(t, bandFrameDoc(t, 60, 6, Cursor{Row: 56, Col: 0, Visible: true}, bandPatches(54, 60)...))
	if got := h.count(t, rowsEl); got != 6 {
		t.Fatalf("#rows children = %d after the screen grew, want 6", got)
	}
	if got := h.rowText(t, 0); !strings.Contains(got, "band-54") {
		t.Fatalf("#rows[0] = %q, want band-54", got)
	}
}
