// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package attach

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/webui"
	"github.com/pijalu/goa/tui"
)

// The late-arriving transcript batch: a live append scrolls the physical
// screen and repaints the rows the last frame patched.
func TestScreenScrollbackLiveAppend(t *testing.T) {
	var w bufWriter
	s := NewScreen(&w, 20, 4)
	s.Start()
	s.Frame(&webui.Frame{
		Seq: 1, Cols: 20, Rows: 4, Full: true,
		Cursor: webui.Cursor{Row: 3, Col: 4, Visible: true},
		Patches: []webui.RowPatch{
			{Row: 3, Runs: []webui.Run{{Text: "last"}}},
		},
	}, nil)
	w.b.Reset()

	// One row scrolled off: the batch carries the authoritative row, which is
	// stamped on the top line and pushed into native scrollback (a blind LF
	// scroll would push the row the frame's patches had already moved up —
	// duplicating it in the transcript), then the moved rows are repainted
	// from the frame's patches.
	s.Scrollback(webui.TranscriptBatch{Rows: []webui.RowPatch{
		{Row: 0, Runs: []webui.Run{{Text: "scrolled"}}},
	}})
	out := w.b.String()
	if !strings.Contains(out, "\x1b[1;1Hscrolled\x1b[0m\x1b[K\x1b[4;1H\n") {
		t.Errorf("live append did not stamp the batch row and push it from the bottom row: %q", out)
	}
	if !strings.Contains(out, "\x1b[4;1Hlast") {
		t.Errorf("live append did not repaint the last frame's patches: %q", out)
	}
	if !strings.HasSuffix(out, "\x1b[4;5H") {
		t.Errorf("live append did not restore the caret after stamping: %q", out)
	}
}

// A transcript REPLACEMENT wipes the native scrollback, stamps the new rows
// in, and repaints the whole screen from the model.
func TestScreenScrollbackReplace(t *testing.T) {
	var w bufWriter
	s := NewScreen(&w, 10, 4)
	s.Start()
	s.Frame(&webui.Frame{
		Seq: 1, Cols: 10, Rows: 4, Full: true,
		Cursor: webui.Cursor{Row: 0, Col: 0, Visible: true},
		Patches: []webui.RowPatch{
			{Row: 0, Runs: []webui.Run{{Text: "screen"}}},
		},
	}, nil)
	w.b.Reset()

	s.Scrollback(webui.TranscriptBatch{
		Replace: true,
		Rows: []webui.RowPatch{
			{Row: 0, Runs: []webui.Run{{Text: "new history"}}},
		},
	})
	out := w.b.String()
	if !strings.Contains(out, eraseScrol) {
		t.Error("replacement did not wipe native scrollback")
	}
	if !strings.Contains(out, "new history") {
		t.Error("replacement rows were not stamped")
	}
	if !strings.Contains(out, "screen") {
		t.Error("replacement did not repaint the screen from the model")
	}
}

// An empty batch is a no-op; an oversized one takes the stamp path.
func TestScreenScrollbackEdges(t *testing.T) {
	var w bufWriter
	s := NewScreen(&w, 10, 2)
	s.Start()
	w.b.Reset()

	s.Scrollback(webui.TranscriptBatch{})
	if w.b.String() != "" {
		t.Errorf("empty batch produced output: %q", w.b.String())
	}

	w.b.Reset()
	s.Scrollback(webui.TranscriptBatch{Rows: []webui.RowPatch{
		{Row: 0, Runs: []webui.Run{{Text: "a"}}},
		{Row: 1, Runs: []webui.Run{{Text: "b"}}},
		{Row: 2, Runs: []webui.Run{{Text: "c"}}},
	}})
	out := w.b.String()
	// An oversized batch without Replace stamps the rows in without wiping:
	// nothing says the transcript the terminal holds is void.
	if strings.Contains(out, eraseScrol) {
		t.Error("oversized append must not wipe native scrollback")
	}
	for _, want := range []string{"a", "b", "c"} {
		if !strings.Contains(out, want) {
			t.Errorf("oversized batch lost row %q", want)
		}
	}
}

// Hyperlink runs are bracketed by OSC 8 open/close pairs.
func TestScreenRendersLinks(t *testing.T) {
	var w bufWriter
	s := NewScreen(&w, 20, 2)
	s.Start()
	s.Frame(&webui.Frame{
		Seq: 1, Cols: 20, Rows: 2, Full: true,
		Cursor: webui.Cursor{Row: 0, Col: 0, Visible: true},
		Patches: []webui.RowPatch{
			{Row: 0, Runs: []webui.Run{
				{Text: "see ", Flags: tui.AttrLink, Link: "https://goa.dev"},
				{Text: "docs"},
			}},
		},
	}, nil)
	out := w.b.String()
	// The OSC open precedes the run's SGR (the pen emits its colours after
	// the hyperlink envelope); both must be present, in that order.
	open := strings.Index(out, "\x1b]8;;https://goa.dev\x1b\\")
	if open < 0 {
		t.Fatalf("link open missing: %q", out)
	}
	if !strings.Contains(out[open:], "see ") {
		t.Errorf("link text missing after the open: %q", out)
	}
	if !strings.Contains(out, "\x1b]8;;\x1b\\") {
		t.Errorf("link close missing: %q", out)
	}
}

// Start/Stop put the terminal into and out of the renderer's assumed state.
func TestScreenStartStop(t *testing.T) {
	var w bufWriter
	s := NewScreen(&w, 20, 4)
	cols, rows := s.Size()
	if cols != 20 || rows != 4 {
		t.Fatalf("Size = %dx%d", cols, rows)
	}
	s.Start()
	if !strings.HasPrefix(w.b.String(), autoWrapOff+clearScreen+hideCursor) {
		t.Errorf("Start output = %q", w.b.String())
	}
	w.b.Reset()
	s.Stop()
	out := w.b.String()
	for _, want := range []string{regionReset, sgrReset, showCursor, autoWrapOn} {
		if !strings.Contains(out, want) {
			t.Errorf("Stop output missing %q: %q", want, out)
		}
	}
}

// A cursor outside the screen is clamped, not lost.
func TestScreenCursorClamped(t *testing.T) {
	var w bufWriter
	s := NewScreen(&w, 20, 4)
	s.Start()
	s.Frame(&webui.Frame{
		Seq: 1, Cols: 20, Rows: 4,
		Cursor: webui.Cursor{Row: 99, Col: -3, Visible: true},
	}, nil)
	if !strings.Contains(w.b.String(), "\x1b[4;1H") {
		t.Errorf("cursor not clamped to the bottom row: %q", w.b.String())
	}
}

// Malformed colours degrade to black instead of injecting junk into the
// stream.
func TestParseHex2Malformed(t *testing.T) {
	if got := parseHex2("#gggggg"); got != 0 {
		t.Errorf("parseHex2(garbage) = %d, want 0", got)
	}
	if got := rgb("#12"); got != "0;0;0" {
		t.Errorf("rgb(short) = %q", got)
	}
}

// A full frame keeps unmentioned model rows on the physical screen (via the
// model diff), and does NOT needlessly re-emit bytes for rows already on the
// terminal.
func TestScreenGeometryKeepsModel(t *testing.T) {
	w := &countingWriter{emu: tui.NewTermEmulator(4, 20)}
	w.emu.SetScrollbackStorage(true)
	s := NewScreen(w, 20, 4)
	s.Start()
	s.Frame(&webui.Frame{
		Seq: 1, Cols: 20, Rows: 4, Full: true,
		Cursor: webui.Cursor{Row: 0, Col: 0, Visible: true},
		Patches: []webui.RowPatch{
			{Row: 2, Runs: []webui.Run{{Text: "carried"}}},
		},
	}, nil)

	w.reset()
	s.Frame(&webui.Frame{
		Seq: 2, Cols: 20, Rows: 4, Full: true,
		Cursor: webui.Cursor{Row: 0, Col: 0, Visible: true},
		Patches: []webui.RowPatch{
			{Row: 0, Runs: []webui.Run{{Text: "fresh"}}},
		},
	}, nil)
	if strings.Contains(w.b.String(), "carried") {
		t.Errorf("unchanged physical row 2 was needlessly re-emitted: %q", w.b.String())
	}
	if got := emuCellText(w.emu.Cells(2)); got != "carried" {
		t.Errorf("model row 2 lost on physical screen: got %q, want %q", got, "carried")
	}
	if got := emuCellText(w.emu.Cells(0)); got != "fresh" {
		t.Errorf("model row 0 = %q, want %q", got, "fresh")
	}
}

// A transcript batch that rode the ATTACH frame is stamped before the live
// screen is painted (the Screen.Attach path).
func TestScreenAttachWithTranscript(t *testing.T) {
	var w bufWriter
	s := NewScreen(&w, 20, 4)
	batch := webui.TranscriptBatch{Rows: []webui.RowPatch{
		{Row: 0, Runs: []webui.Run{{Text: "old line"}}},
	}}
	s.Attach(&webui.Frame{
		Seq: 1, Cols: 20, Rows: 4, Full: true,
		Cursor: webui.Cursor{Row: 0, Col: 0, Visible: true},
		Patches: []webui.RowPatch{
			{Row: 0, Runs: []webui.Run{{Text: "live"}}},
		},
	}, &batch)
	out := w.b.String()
	if !strings.Contains(out, "old line") || !strings.Contains(out, "live") {
		t.Errorf("attach output = %q", out)
	}
}
