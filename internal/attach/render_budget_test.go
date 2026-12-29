// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package attach

import (
	"fmt"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/webui"
	"github.com/pijalu/goa/tui"
)

func budgetEmu(cols, rows int) *tui.TermEmulator {
	emu := tui.NewTermEmulator(rows, cols)
	emu.SetScrollbackStorage(true)
	return emu
}

func plainRuns(text string) []webui.Run { return []webui.Run{{Text: text}} }

// TestAttachScreenFullRepaintDoesNotClearScreenOrDuplicateUnchangedRows is the
// contract test named by bugs.md: two identical Full frames paint rows once,
// partial delta frames touch only affected rows (deduplicating patches per
// row), zero \x1b[2J escapes appear after Start(), and each logical Frame
// reaches the writer in at most one WriteString call.
func TestAttachScreenFullRepaintDoesNotClearScreenOrDuplicateUnchangedRows(t *testing.T) {
	const cols, rows = 30, 5
	w := &countingWriter{emu: budgetEmu(cols, rows)}
	s := NewScreen(w, cols, rows)
	s.Start()
	if w.writes != 1 || !strings.Contains(w.b.String(), "\x1b[2J") {
		t.Fatalf("Start must clear once in one write: writes=%d out=%q", w.writes, w.b.String())
	}

	full := &webui.Frame{
		Seq: 1, Cols: cols, Rows: rows, Full: true,
		Cursor: webui.Cursor{Row: 3, Col: 4, Visible: true},
		Patches: []webui.RowPatch{
			{Row: 0, Runs: plainRuns("alpha")},
			{Row: 1, Runs: plainRuns("beta")},
			{Row: 2, Runs: plainRuns("gamma")},
			{Row: 3, Runs: plainRuns("delta")},
			{Row: 4, Runs: plainRuns("epsilon")},
		},
	}
	w.reset()
	s.Frame(full, nil)
	assertFirstFullOneWriteNoClear(t, w)

	w.reset()
	s.Frame(full, nil)
	if w.writes != 0 || w.b.Len() != 0 {
		t.Fatalf("identical Full frame emitted %d writes (%q), want 0", w.writes, w.b.String())
	}

	w.reset()
	s.Frame(&webui.Frame{
		Seq: 2, Cols: cols, Rows: rows,
		Cursor: webui.Cursor{Row: 3, Col: 4, Visible: true}, // cursor unchanged
		Patches: []webui.RowPatch{
			{Row: 1, Runs: plainRuns("STALE-DUP")},
			{Row: 1, Runs: plainRuns("beta-updated")},
			{Row: 1, Runs: plainRuns("beta-final")},
		},
	}, nil)
	assertOnlyRowOneDeltaPainted(t, w, rows)
}

func assertFirstFullOneWriteNoClear(t *testing.T, w *countingWriter) {
	t.Helper()
	if w.writes != 1 {
		t.Fatalf("first Full Frame WriteString calls = %d, want 1", w.writes)
	}
	if strings.Contains(w.b.String(), "\x1b[2J") {
		t.Fatalf("Full Frame emitted \\x1b[2J after Start: %q", w.b.String())
	}
}

func assertOnlyRowOneDeltaPainted(t *testing.T, w *countingWriter, rows int) {
	t.Helper()
	out := w.b.String()
	if w.writes != 1 {
		t.Errorf("partial delta WriteString calls = %d, want 1", w.writes)
	}
	if strings.Contains(out, "\x1b[2J") || strings.Contains(out, "STALE-DUP") || strings.Contains(out, "beta-updated") {
		t.Errorf("partial delta emitted clear or superseded patch bytes: %q", out)
	}
	if !strings.Contains(out, cup(2, 1)) || !strings.Contains(out, "beta-final") {
		t.Errorf("changed row 1 not painted at cup(2,1): %q", out)
	}
	assertOnlyTargetRowCUPs(t, out, rows, 1)
	if !strings.HasSuffix(out, cup(4, 5)) {
		t.Errorf("caret CUP not re-emitted after row paint: %q", out)
	}
	if got := emuCellText(w.emu.Cells(1)); got != "beta-final" {
		t.Errorf("emulator row 1 = %q, want %q", got, "beta-final")
	}
	if got := emuCellText(w.emu.Cells(0)); got != "alpha" {
		t.Errorf("emulator row 0 changed unexpectedly: %q", got)
	}
}

func assertOnlyTargetRowCUPs(t *testing.T, out string, rows, target int) {
	t.Helper()
	for r := 0; r < rows; r++ {
		wantCups := 0
		if r == target {
			wantCups = 1
		}
		if got := strings.Count(out, cup(r+1, 1)); got != wantCups {
			t.Errorf("row %d CUP(%d,1) count = %d, want %d (out=%q)", r, r+1, got, wantCups, out)
		}
	}
}

// TestAttachScreenSpinnerDeltaRedrawBudget drives 20 spinner ticks changing
// only one bottom row and asserts bounded repaint bytes and row CUPs, one
// write per tick, zero clears/wipes, and caret accuracy throughout.
func TestAttachScreenSpinnerDeltaRedrawBudget(t *testing.T) {
	const cols, rows = 40, 10
	w := &countingWriter{emu: budgetEmu(cols, rows)}
	s := NewScreen(w, cols, rows)
	s.Start()
	s.Frame(&webui.Frame{
		Seq: 1, Cols: cols, Rows: rows, Full: true,
		Cursor: webui.Cursor{Row: 1, Col: 3, Visible: true},
		Patches: []webui.RowPatch{
			{Row: 0, Runs: plainRuns("session header")},
			{Row: 2, Runs: plainRuns("static history line A")},
			{Row: 3, Runs: plainRuns("static history line B")},
			{Row: 9, Runs: plainRuns("spinner-0")},
		},
	}, nil)

	spinnerRunes := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	w.reset()
	totalBytes := 0
	for i := 1; i <= 20; i++ {
		s.Frame(spinnerDeltaFrame(i, cols, rows, spinnerRunes[i%len(spinnerRunes)]), nil)
		assertSpinnerTickBudget(t, w, rows, i)
		totalBytes += w.b.Len()
		w.reset()
	}

	// 20 single-row ticks measured ~1000 bytes total (~50/tick); keep a strict
	// budget well under 3 row-paint equivalents per tick and nowhere near a
	// full-screen repaint per tick (~500+ bytes/tick, 10 000+ total).
	if totalBytes > 20*3*cols {
		t.Errorf("20 spinner ticks wrote %d bytes (avg %.1f/tick), budget <= %d", totalBytes, float64(totalBytes)/20, 20*3*cols)
	}
	assertSpinnerEndState(t, w)
}

func spinnerDeltaFrame(seq int, cols, rows int, glyph string) *webui.Frame {
	return &webui.Frame{
		Seq: uint64(seq), Cols: cols, Rows: rows,
		Cursor: webui.Cursor{Row: 1, Col: 3, Visible: true},
		Patches: []webui.RowPatch{
			{Row: rows - 1, Runs: plainRuns("superseded")},
			{Row: rows - 1, Runs: []webui.Run{
				{Text: glyph, Flags: tui.AttrBold},
				{Text: fmt.Sprintf(" working (%02d)", seq-1)},
			}},
		},
	}
}

func countRowPaintCUPs(out string, rows int) int {
	n := 0
	for r := 1; r <= rows; r++ {
		n += strings.Count(out, cup(r, 1))
	}
	return n
}

func assertSpinnerTickBudget(t *testing.T, w *countingWriter, rows, tick int) {
	t.Helper()
	out := w.b.String()
	if w.writes != 1 {
		t.Errorf("tick %d WriteString calls = %d, want 1", tick, w.writes)
	}
	if got := countRowPaintCUPs(out, rows); got != 1 {
		t.Errorf("tick %d row paints = %d, want exactly 1 (out=%q)", tick, got, out)
	}
	if strings.Contains(out, "superseded") {
		t.Errorf("tick %d painted superseded duplicate patch", tick)
	}
	if strings.Contains(out, "\x1b[2J") || strings.Contains(out, "\x1b[3J") {
		t.Errorf("tick %d emitted screen/scrollback wipe: %q", tick, out)
	}
}

func assertSpinnerEndState(t *testing.T, w *countingWriter) {
	t.Helper()
	er, ec := w.emu.Cursor()
	if er != 1 || ec != 3 {
		t.Errorf("emulator caret = (%d,%d), want (1,3)", er, ec)
	}
	if got := emuCellText(w.emu.Cells(2)); got != "static history line A" {
		t.Errorf("static row 2 drifted during spinner: %q", got)
	}
}

// TestAttachScreenNonReplaceScrollPushesPhysicalTopRowsOnce drives real
// CellGrid multi-row scrolls through Screen.Frame and verifies the fast path
// scrolls physically once (k LFs), never re-emits scrolled-off text, paints
// only differing rows, and keeps native scrollback and screen cell-exact with
// the server grid across many scrolls.
func TestAttachScreenNonReplaceScrollPushesPhysicalTopRowsOnce(t *testing.T) {
	const cols, rows = 32, 5
	grid := webui.NewCellGrid(cols, rows)
	grid.SetScrollbackStorage(true)
	w := &countingWriter{emu: budgetEmu(cols, rows)}
	s := NewScreen(w, cols, rows)
	s.Start()

	grid.Process("\x1b[1;1Hrow-A0\x1b[2;1Hrow-A1\x1b[3;1Hrow-A2\x1b[4;1Hrow-A3\x1b[5;1Hrow-A4")
	s.Frame(webui.NewFrame(1, grid, grid.FullPatches(), grid.Title(), true), nil)

	// k=2 scroll: rows row-A0 and row-A1 scroll off top.
	grid.Process("\x1b[5;1Hrow-B3\r\nrow-B4\r\nrow-B5")
	patches := grid.Patches()
	batch := grid.TakeScrollback()
	if len(batch.Rows) != 2 || batch.Replace {
		t.Fatalf("expected non-replace batch of 2 rows, got %+v", batch)
	}
	w.reset()
	s.Frame(webui.NewFrame(2, grid, patches, grid.Title(), false), &batch)
	assertK2FastScrollOutput(t, w, outString(w))
	assertEmulatorMatchesGridParity(t, "k=2 physical scroll", w.emu, grid)

	w.reset()
	for i := 0; i < 20; i++ {
		seq := uint64(3 + i)
		grid.Process(fmt.Sprintf("\x1b[%d;1Hburst-%02d-a\r\nburst-%02d-b", rows, i, i))
		b := grid.TakeScrollback()
		f := webui.NewFrame(seq, grid, grid.Patches(), grid.Title(), false)
		if len(b.Rows) > 0 || b.Replace {
			s.Frame(f, &b)
		} else {
			s.Frame(f, nil)
		}
		if strings.Contains(w.b.String(), "\x1b[2J") {
			t.Fatalf("scroll burst frame %d emitted \\x1b[2J", i)
		}
		assertEmulatorMatchesGridParity(t, fmt.Sprintf("scroll burst step %d", i), w.emu, grid)
		w.reset()
	}
}

func outString(w *countingWriter) string { return w.b.String() }

func assertK2FastScrollOutput(t *testing.T, w *countingWriter, out string) {
	t.Helper()
	if w.writes != 1 {
		t.Errorf("scroll Frame WriteString calls = %d, want 1", w.writes)
	}
	if got := strings.Count(out, "\n"); got != 2 {
		t.Errorf("physical scroll line feeds = %d, want 2 (out=%q)", got, out)
	}
	if strings.Contains(out, "row-A0") || strings.Contains(out, "row-A1") {
		t.Errorf("scrolled-off rows were re-stamped into terminal output: %q", out)
	}
	// Unchanged post-shift rows 0 and 1 must not be repainted; newly exposed
	// rows 2,3,4 ARE painted.
	for _, r := range []int{0, 1} {
		if strings.Contains(out, cup(r+1, 1)) {
			t.Errorf("unchanged post-scroll row %d repainted: %q", r, out)
		}
	}
	for _, r := range []int{2, 3, 4} {
		if !strings.Contains(out, cup(r+1, 1)) {
			t.Errorf("newly exposed row %d not painted: %q", r, out)
		}
	}
}

// TestAttachScreenScrollDivergentTopFallsBackWithoutLosingParity forces the
// top-rows-don't-match guard and verifies fallback stamping + full model
// repaint keeps native scrollback (no wipe on append) and visible rows exact.
func TestAttachScreenScrollDivergentTopFallsBackWithoutLosingParity(t *testing.T) {
	w := &countingWriter{emu: budgetEmu(24, 4)}
	s := NewScreen(w, 24, 4)
	s.Start()
	s.Frame(&webui.Frame{
		Seq: 1, Cols: 24, Rows: 4, Full: true,
		Cursor: webui.Cursor{Row: 0, Col: 0, Visible: true},
		Patches: []webui.RowPatch{
			{Row: 0, Runs: plainRuns("client-top-0")},
			{Row: 1, Runs: plainRuns("client-top-1")},
			{Row: 2, Runs: plainRuns("live-2")},
			{Row: 3, Runs: plainRuns("live-3")},
		},
	}, nil)
	w.reset()

	// Server says two DIFFERENT rows scrolled off (model top rows diverge).
	batch := &webui.TranscriptBatch{Rows: []webui.RowPatch{
		{Row: 0, Runs: plainRuns("auth-off-0")},
		{Row: 1, Runs: plainRuns("auth-off-1")},
	}}
	s.Frame(&webui.Frame{
		Seq: 2, Cols: 24, Rows: 4,
		Cursor: webui.Cursor{Row: 1, Col: 2, Visible: true},
		Patches: []webui.RowPatch{
			{Row: 0, Runs: plainRuns("post-0")},
			{Row: 1, Runs: plainRuns("post-1")},
			{Row: 2, Runs: plainRuns("post-2")},
			{Row: 3, Runs: plainRuns("post-3")},
		},
	}, batch)

	if w.writes != 1 {
		t.Errorf("fallback Frame WriteString calls = %d, want 1", w.writes)
	}
	if strings.Contains(w.b.String(), "\x1b[2J") || strings.Contains(w.b.String(), eraseScrol) {
		t.Errorf("fallback non-replace append must neither 2J nor 3J: %q", w.b.String())
	}
	assertEmuScrollbackTexts(t, w.emu, []string{"auth-off-0", "auth-off-1"})
	assertEmuVisibleTexts(t, w.emu, []string{"post-0", "post-1", "post-2", "post-3"})
}

// TestAttachScreenReplaceBatchDedupAndRestamp checks that an identical Replace
// batch already stamped cleanly is not wiped/re-stamped again, while a changed
// Replace batch always re-stamps and leaves native scrollback matching it.
func TestAttachScreenReplaceBatchDedupAndRestamp(t *testing.T) {
	w := &countingWriter{emu: budgetEmu(24, 4)}
	s := NewScreen(w, 24, 4)
	s.Start()
	b1 := &webui.TranscriptBatch{
		Replace: true,
		Rows: []webui.RowPatch{
			{Row: 0, Runs: plainRuns("hist-0")},
			{Row: 1, Runs: plainRuns("hist-1")},
		},
	}
	f := &webui.Frame{
		Seq: 1, Cols: 24, Rows: 4, Full: true,
		Cursor:  webui.Cursor{Row: 0, Col: 2, Visible: true},
		Patches: []webui.RowPatch{{Row: 0, Runs: plainRuns("live-0")}, {Row: 1, Runs: plainRuns("live-1")}},
	}
	s.Frame(f, b1)
	assertEmuScrollbackTexts(t, w.emu, []string{"hist-0", "hist-1"})

	// Repeated identical Replace with nothing appended since: skipped entirely.
	w.reset()
	s.Frame(f, b1)
	if w.b.Len() != 0 || strings.Contains(w.b.String(), "hist-0") {
		t.Errorf("identical clean Replace batch was re-stamped: %q", w.b.String())
	}
	assertEmuScrollbackTexts(t, w.emu, []string{"hist-0", "hist-1"})
	assertEmuVisibleTexts(t, w.emu, []string{"live-0", "live-1", "", ""})

	assertChangedReplaceRestamps(t, s, w, f)
}

func assertChangedReplaceRestamps(t *testing.T, s *Screen, w *countingWriter, f *webui.Frame) {
	t.Helper()
	w.reset()
	b2 := &webui.TranscriptBatch{
		Replace: true,
		Rows: []webui.RowPatch{
			{Row: 0, Runs: plainRuns("new-hist-A")},
			{Row: 1, Runs: plainRuns("new-hist-B")},
			{Row: 2, Runs: plainRuns("new-hist-C")},
		},
	}
	s.Frame(f, b2)
	if !strings.Contains(w.b.String(), eraseScrol) || w.writes != 1 {
		t.Errorf("changed Replace batch did not batched wipe+stamp in one write: writes=%d out=%q", w.writes, w.b.String())
	}
	assertEmuScrollbackTexts(t, w.emu, []string{"new-hist-A", "new-hist-B", "new-hist-C"})
	assertEmuVisibleTexts(t, w.emu, []string{"live-0", "live-1", "", ""})
}

func TestRunsEqualNormalizesEquivalentStyles(t *testing.T) {
	cases := []struct {
		name string
		a, b []webui.Run
		want bool
	}{
		{"both empty", nil, nil, true},
		{"identical", plainRuns("abc"), plainRuns("abc"), true},
		{"adjacent same style merged", []webui.Run{{Text: "a"}, {Text: "b"}}, plainRuns("ab"), true},
		{"trailing default spaces trimmed", plainRuns("hi   "), plainRuns("hi"), true},
		{"interior space across adjacent default runs preserved", []webui.Run{{Text: "a "}, {Text: "b"}}, plainRuns("ab"), false},
		{"interior space equal once merged", []webui.Run{{Text: "a "}, {Text: "b"}}, plainRuns("a b"), true},
		{"trailing default run dropped", []webui.Run{{Text: "hi", Flags: tui.AttrBold}, {Text: "  "}}, []webui.Run{{Text: "hi", Flags: tui.AttrBold}}, true},
		{"hex case folded", []webui.Run{{Text: "x", FG: "#FF00aa"}}, []webui.Run{{Text: "x", FG: "#ff00AA"}}, true},
		{"link flag implied by link uri", []webui.Run{{Text: "x", Link: "https://x", Flags: tui.AttrLink}}, []webui.Run{{Text: "x", Link: "https://x"}}, true},
		{"different text", plainRuns("a"), plainRuns("b"), false},
		{"bold vs plain", []webui.Run{{Text: "x", Flags: tui.AttrBold}}, plainRuns("x"), false},
		{"bg differs", []webui.Run{{Text: "x", BG: "#101010"}}, plainRuns("x"), false},
		{"link differs", []webui.Run{{Text: "x", Link: "https://a"}}, []webui.Run{{Text: "x", Link: "https://b"}}, false},
		{"non-default trailing bg kept", []webui.Run{{Text: "x "}}, []webui.Run{{Text: "x  ", BG: "#ff0000"}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := runsEqual(tc.a, tc.b); got != tc.want {
				t.Errorf("runsEqual(%+v, %+v) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
			if got := runsEqual(tc.b, tc.a); got != tc.want {
				t.Errorf("runsEqual not symmetric: got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAttachScreenCursorVisibilityTrackedByVisSet(t *testing.T) {
	w := &countingWriter{emu: budgetEmu(20, 4)}
	s := NewScreen(w, 20, 4)
	s.Start()
	w.reset()

	// First draw after Start must emit explicit visibility even when Visible
	// equals the zero value (false), and cursor CUP must land after paint.
	s.Frame(&webui.Frame{
		Seq: 1, Cols: 20, Rows: 4,
		Cursor:  webui.Cursor{Row: 1, Col: 2, Visible: false},
		Patches: []webui.RowPatch{{Row: 0, Runs: plainRuns("top")}},
	}, nil)
	if got := strings.Count(w.b.String(), hideCursor); got != 1 {
		t.Fatalf("first hidden draw DECTCEM hide count = %d, want 1 (out=%q)", got, w.b.String())
	}

	// Unchanged invisible cursor on later frame: no DECTCEM, no writes at all.
	w.reset()
	s.Frame(&webui.Frame{
		Seq: 2, Cols: 20, Rows: 4,
		Cursor:  webui.Cursor{Row: 1, Col: 2, Visible: false},
		Patches: []webui.RowPatch{{Row: 0, Runs: plainRuns("top")}},
	}, nil)
	if w.writes != 0 {
		t.Fatalf("unchanged hidden cursor emitted bytes: %q", w.b.String())
	}

	// Visibility change emits showCursor once; subsequent draw does not repeat.
	s.Frame(&webui.Frame{Seq: 3, Cols: 20, Rows: 4, Cursor: webui.Cursor{Row: 1, Col: 2, Visible: true}}, nil)
	if !strings.Contains(w.b.String(), showCursor) || !w.emu.CursorVisible() {
		t.Fatalf("visibility change did not show cursor: %q", w.b.String())
	}
	w.reset()
	s.Frame(&webui.Frame{Seq: 4, Cols: 20, Rows: 4, Cursor: webui.Cursor{Row: 1, Col: 2, Visible: true}}, nil)
	if strings.Contains(w.b.String(), showCursor) || strings.Contains(w.b.String(), hideCursor) {
		t.Fatalf("unchanged visible cursor re-emitted DECTCEM: %q", w.b.String())
	}
}

func TestAttachScreenSingleWritePerOperation(t *testing.T) {
	w := &countingWriter{emu: budgetEmu(20, 4)}
	s := NewScreen(w, 20, 4)

	w.reset()
	s.Start()
	if w.writes != 1 {
		t.Errorf("Start writes = %d, want 1", w.writes)
	}

	w.reset()
	s.Attach(&webui.Frame{
		Seq: 1, Cols: 20, Rows: 4, Full: true,
		Cursor:  webui.Cursor{Row: 0, Col: 0, Visible: true},
		Patches: []webui.RowPatch{{Row: 0, Runs: plainRuns("attach")}}},
		&webui.TranscriptBatch{Replace: true, Rows: []webui.RowPatch{{Row: 0, Runs: plainRuns("sb0")}}})
	if w.writes != 1 {
		t.Errorf("Attach writes = %d, want 1", w.writes)
	}

	w.reset()
	s.Scrollback(webui.TranscriptBatch{Rows: []webui.RowPatch{{Row: 1, Runs: plainRuns("sb1")}}})
	if w.writes != 1 {
		t.Errorf("Scrollback writes = %d, want 1", w.writes)
	}

	w.reset()
	s.SetTitle("new title")
	if w.writes != 1 {
		t.Errorf("SetTitle writes = %d, want 1", w.writes)
	}

	w.reset()
	s.Stop()
	if w.writes != 1 {
		t.Errorf("Stop writes = %d, want 1", w.writes)
	}
}
