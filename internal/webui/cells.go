// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

// Package webui serves the Goa TUI as a web page. The browser *is* the
// terminal: the very same tui.TUI engine renders into a virtual screen
// (CellGrid over tui.TermEmulator) and the resulting cell grid is shipped to
// attached browsers as row patches. One engine, one screen model, two
// transports — so the web page cannot drift from the terminal UI.
package webui

import (
	"strings"
	"sync"

	"github.com/pijalu/goa/tui"
)

// DefaultCols/DefaultRows are the initial virtual-screen geometry used when
// the browser has not reported its own size yet.
const (
	DefaultCols = 120
	DefaultRows = 40
)

// TranscriptBatch is the transcript a frame carries for the browser: rows that
// scrolled off the live screen, and whether they REPLACE the client's transcript
// instead of extending it.
//
// Replace is the terminal's own CSI 3J semantics: a terminal that receives the
// wipe has lost its scrollback, so the rows that follow are the transcript, not
// an addition to it. The compositor uses the wipe before re-emitting the whole
// transcript at a new width — shipping those rows as an append is what painted
// the same lines twice in the browser (bugs.md B2).
type TranscriptBatch struct {
	// Rows are the transcript rows, oldest first, in absolute transcript order.
	Rows []RowPatch
	// Replace means the client must drop the transcript it holds before adding
	// Rows: the rows are the transcript as it stands now.
	Replace bool
}

// CellGrid owns the authoritative virtual screen: a tui.TermEmulator plus the
// last snapshot shipped to clients. It is a pure state machine — the bytes the
// TUI engine writes go in, patches (or a full snapshot) come out. All methods
// are safe for concurrent use: the render loop writes, transports read.
//
// The emulator is not internally synchronized, so mu guards it along with the
// grid's own state. That matters because the readers are not all the render
// loop: the WebSocket/SSE transports snapshot inside the sink callback, but the
// no-JS page snapshots from its own HTTP handler goroutine at whatever moment
// the user happens to refresh.
type CellGrid struct {
	emu *tui.TermEmulator
	mu  sync.RWMutex // guards the emulator and everything below it

	cols, rows int

	// prev is the last snapshot handed out by Patches/FullPatches, so the next
	// diff is against exactly what the clients hold.
	prev [][]tui.CellAttrs

	// pending is the set of rows Process() found dirty since the last frame:
	// one slot per screen row, never a list. Patches consumes it — the dirty
	// marks live in the emulator and are drained exactly once, by whoever asks
	// for the delta — and rows repeat across the Process calls of one frame
	// interval. Keeping it a set is what bounds a frame: the work is at most
	// one pass over the screen, however much output arrived since the last
	// frame. (As a list of every mark it was neither bounded nor deduplicated:
	// a frame after 200 000 fed rows cost 2.4 ms and 18.8 MB to sort and
	// collapse marks for at most maxRows distinct rows.)
	pending []bool

	title string

	// sentScrollback counts the scrollback rows already handed to clients, so
	// each row is shipped exactly once (the emulator's scrollback only grows).
	// It is clamped back when the emulator's buffer is cleared.
	sentScrollback int

	// replacePending is set when the transcript the client holds no longer
	// describes the emulator's: the stream wiped it (CSI 3J — the compositor's
	// full re-emit is a replacement), or the program cleared the screen. The next
	// batch then tells the client to drop what it has (TranscriptBatch.Replace).
	replacePending bool

	// stateDirty records that something outside the cell rows moved since the
	// last frame: the cursor's POSITION, its visibility, or the title. A frame is
	// then due even though no row differs — its Cursor field is the payload.
	//
	// The row marks cannot express this: a space typed over a blank cell leaves
	// the row byte-identical while the caret moves one column, so the frame that
	// carries the new cursor has not one patch in it. Without the flag the frame
	// was never published at all, and the browser's caret froze until the next
	// keystroke that happened to change a cell (bugs.md B20).
	stateDirty bool
}

// NewCellGrid creates a blank cols×rows grid with change tracking on.
func NewCellGrid(cols, rows int) *CellGrid {
	cols, rows = clampSize(cols, rows)
	emu := tui.NewTermEmulator(rows, cols)
	emu.TrackDirty(true)
	return &CellGrid{
		emu:     emu,
		cols:    cols,
		rows:    rows,
		prev:    blankSnapshot(cols, rows),
		pending: make([]bool, rows),
	}
}

func clampSize(cols, rows int) (int, int) {
	if cols < 1 {
		cols = DefaultCols
	}
	if rows < 1 {
		rows = DefaultRows
	}
	if cols > maxCols {
		cols = maxCols
	}
	if rows > maxRows {
		rows = maxRows
	}
	return cols, rows
}

// maxCols/maxRows cap the virtual screen: a huge browser window must not turn
// into a giant JSON payload (spec §18 "max_cols clamp").
const (
	maxCols = 500
	maxRows = 200
)

// Process feeds compositor output into the screen. It reports whether the grid
// has unshipped changes (true when at least one row was touched or when state
// outside the rows — the cursor position, its visibility, the title — moved).
func (g *CellGrid) Process(s string) bool {
	g.mu.Lock()
	beforeVisible := g.emu.CursorVisible()
	beforeRow, beforeCol := g.emu.Cursor()
	gen := g.emu.ScrollbackGeneration()
	g.emu.Process(s)
	if g.emu.ScrollbackGeneration() != gen {
		// The stream wiped the transcript. A terminal would have lost it, and the
		// rows that follow are the whole transcript re-emitted for the current
		// screen — so the browser must rebuild rather than append (bugs.md B2).
		g.replacePending = true
	}
	row, col := g.emu.Cursor()
	if row != beforeRow || col != beforeCol {
		// The compositor positions the cursor with an absolute CUP on every diff
		// frame (appendCursorSeq), and that can be the ONLY byte of the frame:
		// typing a space over a blank cell changes no cell, only the caret. Mark
		// it as state so the frame still ships.
		g.stateDirty = true
	}
	if g.emu.CursorVisible() != beforeVisible {
		// Hiding/showing the cursor is a DECTCEM transition the compositor
		// emits as bytes, with no cell change of its own.
		g.stateDirty = true
	}
	dirty := g.emu.DrainDirty()
	g.markPendingLocked(dirty)
	unchanged := len(dirty) == 0 && !g.stateDirty
	g.mu.Unlock()
	return !unchanged
}

// SetScrollbackStorage enables or disables retaining scrolled-off rows in the
// emulator's scrollback buffers. Screen rows, cursor and dirty tracking always
// run; VirtualTerminal disables retention while only blocks-plane clients are
// attached because the blocks plane never reads cell scrollback.
func (g *CellGrid) SetScrollbackStorage(enabled bool) {
	g.mu.Lock()
	g.emu.SetScrollbackStorage(enabled)
	g.mu.Unlock()
}

// MarkState forces the next Patches call to ship a state-only frame — no row
// patches, the current cursor — used after a title or cursor-visibility change.
//
// It deliberately does NOT mark rows: marking them all would make the frame
// compare every row of the screen (takeDirtyRowsLocked's fallback) for a caret
// that moved one column, on every keystroke that moves it.
func (g *CellGrid) MarkState() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stateDirty = true
}

// Size returns the grid geometry (cols, rows).
func (g *CellGrid) Size() (cols, rows int) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.cols, g.rows
}

// Cursor returns the cursor position and visibility. Visibility is the
// emulator's DECTCEM mode (the compositor only ever signals the hardware
// cursor through \x1b[?25h / \x1b[?25l), so the grid and the browser agree with
// a real terminal.
func (g *CellGrid) Cursor() Cursor {
	g.mu.RLock()
	defer g.mu.RUnlock()
	r, c := g.emu.Cursor()
	return Cursor{Row: r, Col: c, Visible: g.emu.CursorVisible()}
}

// SetCursorVisible toggles the caret carried by every frame (the Terminal
// interface's HideCursor/ShowCursor path, used before rendering starts).
func (g *CellGrid) SetCursorVisible(v bool) {
	g.mu.Lock()
	changed := g.emu.CursorVisible() != v
	g.emu.SetCursorVisible(v)
	g.mu.Unlock()
	if changed {
		g.MarkState()
	}
}

// Title returns the current window title ("" until SetTitle is called).
func (g *CellGrid) Title() string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.title
}

// SetTitle records the window title; it is carried by the next frame.
func (g *CellGrid) SetTitle(t string) {
	g.mu.Lock()
	g.title = t
	g.mu.Unlock()
	g.MarkState()
}

// Resize changes the geometry, keeping the content that still fits and
// re-initialising the diff baseline so the next frame is a full repaint.
func (g *CellGrid) Resize(cols, rows int) {
	cols, rows = clampSize(cols, rows)
	g.mu.Lock()
	if cols == g.cols && rows == g.rows {
		g.mu.Unlock()
		return
	}
	g.cols, g.rows = cols, rows
	g.prev = blankSnapshot(cols, rows)
	g.emu.Resize(cols, rows)
	// New geometry, new screen: the dirty set is re-sized to it and every row
	// is marked, because a resize is a full repaint. Rows of the old geometry
	// are gone with it, so no stale index can be shipped.
	g.pending = make([]bool, rows)
	g.markAllPendingLocked()
	// A geometry change replaces the screen, and the rows it pushes off the top
	// belong to the screen being replaced, not to the browser's transcript: drop
	// the history retained at the old geometry. What the browser already holds
	// stays valid until the compositor re-emits the transcript at the new width,
	// which arrives as a wipe and therefore as a *replacement* of the browser's
	// transcript (TranscriptBatch.Replace) rather than as an append — that is
	// what keeps each line in exactly one place across the geometry change
	// (bugs.md B2; B3 dropped these rows and left the browser's copy in place,
	// which duplicated the seam).
	// replacePending MUST be set HERE, not only when a later re-emit runs its
	// own CSI 3J: the retained rows are gone NOW, so the very next batch the
	// grid ships describes the new screen — without the replacement stamp the
	// client would APPEND those rows to the stale transcript it still holds,
	// duplicating every line across the resize.
	g.emu.EraseScrollback()
	g.sentScrollback = 0
	g.replacePending = true
	g.mu.Unlock()
}

// markPendingLocked records rows as dirty for the next frame. Callers hold the
// grid lock. Out-of-range rows are dropped rather than stored: a row that no
// longer exists cannot be shipped, and dropping it here keeps the set's
// invariant — every set bit is a row index Patches can read.
func (g *CellGrid) markPendingLocked(rows []int) {
	for _, r := range rows {
		if r >= 0 && r < len(g.pending) {
			g.pending[r] = true
		}
	}
}

// resetPendingLocked empties the dirty set, keeping its allocation: the next
// frame's marks reuse the same screen-sized slice.
func (g *CellGrid) resetPendingLocked() {
	clear(g.pending)
}

// DiscardChanges forgets the rows marked dirty since the last frame without
// producing one. It is what a publish does when no client is attached: the
// screen keeps being tracked (so a later attach can snapshot it), but the
// per-frame diff/run/encode work nobody would receive is skipped.
//
// It deliberately leaves the diff baseline alone. Every path that attaches a
// client or changes geometry publishes a FULL frame first (FullPatches
// re-baselines every row), so a stale baseline can never leak into a delta a
// client receives.
func (g *CellGrid) DiscardChanges() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.emu.DrainDirty()
	g.resetPendingLocked()
	g.stateDirty = false
}

// Clear blanks the screen and scrollback, and re-baselines the diff. The
// browser's transcript is cleared with it: the screen the rows described is
// gone, so the rows are too (a Reset is a replacement, exactly like the stream's
// own wipe).
func (g *CellGrid) Clear() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.emu.Reset()
	g.prev = blankSnapshot(g.cols, g.rows)
	g.sentScrollback = 0
	g.replacePending = true
	g.stateDirty = false
}

// Cells returns a normalised copy of one screen row's cells (blank cells come
// back as a single space). Exposed for tests and for the no-JS mirror.
func (g *CellGrid) Cells(row int) []tui.CellAttrs {
	g.mu.RLock()
	defer g.mu.RUnlock()
	cells := fitCells(g.emu.Cells(row), g.cols)
	normalizeCells(cells)
	return cells
}

// Scrollback returns the rows that scrolled off the top of the screen with
// their cell attributes (spec §7.4).
func (g *CellGrid) Scrollback() [][]tui.CellAttrs {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.emu.ScrollbackCells()
}

// TakeScrollback returns the transcript the client does not hold yet, as row
// patches, and marks the rows as shipped. Row indices are the position in the
// scrollback transcript (0-based), not screen rows.
//
// The batch REPLACES the client's transcript whenever the transcript the client
// holds no longer describes this grid's: the stream wiped it (CSI 3J — the
// compositor's full re-emit is a replacement, not an addition), or the screen
// was cleared. The batch then carries every retained row, so the client rebuilds
// the transcript instead of appending a second copy of what it already had
// (bugs.md B2).
//
// The work is proportional to the rows that are NEW, never to how much history
// the session has: the emulator is asked for its retained window and its base
// index, and only the rows past the shipped mark are read — one at a time,
// without copying the buffer. (Copying the whole transcript per frame was
// measured at 12.5 ms and 190 MB per frame once a session had 20 000 rows of
// history; the transcript only ever grows, so the cost grew with the session.)
//
// A grid whose scrollback was cleared (Clear, or CSI 3) re-bases the counter, so
// the transcript simply restarts instead of losing rows. Rows evicted by the
// emulator's retention cap are skipped the same way: the shipped mark is clamped
// forward to the oldest row that still exists.
//
// The whole operation runs under the grid lock: the shipped counter is state
// like any other, and two transports attaching at once (or the no-JS page
// refreshing) must not interleave a read of the buffer with an update of the
// counter — that would ship one row twice and lose another.
func (g *CellGrid) TakeScrollback() TranscriptBatch {
	g.mu.Lock()
	defer g.mu.Unlock()
	batch := TranscriptBatch{Replace: g.replacePending}
	g.replacePending = false
	base := g.emu.ScrollbackBase()
	end := base + g.emu.ScrollbackLen()
	if batch.Replace {
		// The rows the emulator holds now are the whole transcript for the
		// current screen, so they all have to reach the client — including the
		// ones a previous batch already shipped, as they are its replacement.
		g.sentScrollback = base
	}
	if g.sentScrollback < base {
		// History the grid never shipped was evicted by the retention cap.
		g.sentScrollback = base
	}
	if g.sentScrollback > end {
		// The buffer was cleared without a replacement (a programmatic geometry
		// reset): restart from what exists.
		g.sentScrollback = end
	}
	first := g.sentScrollback
	if first >= end {
		return batch
	}
	batch.Rows = g.rowsFromLocked(first, end)
	g.sentScrollback = end
	return batch
}

// SnapshotScrollback returns every retained transcript row (with its absolute
// transcript Row index) as a replacement baseline WITHOUT consuming any of
// them: sentScrollback and replacePending are left untouched so subsequent
// incremental batches for already-connected clients still ship those rows.
func (g *CellGrid) SnapshotScrollback() TranscriptBatch {
	g.mu.RLock()
	defer g.mu.RUnlock()
	base := g.emu.ScrollbackBase()
	end := base + g.emu.ScrollbackLen()
	return TranscriptBatch{Rows: g.rowsFromLocked(base, end), Replace: true}
}

// hasUnshippedChanges reports whether rows, transcript rows or non-row state
// changed since the last cells publish (i.e. a delta publish still owes them
// to attached cells clients).
func (g *CellGrid) hasUnshippedChanges() bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.stateDirty || g.replacePending {
		return true
	}
	if g.sentScrollback != g.emu.ScrollbackBase()+g.emu.ScrollbackLen() {
		return true
	}
	for _, dirty := range g.pending {
		if dirty {
			return true
		}
	}
	return false
}

// rowsFromLocked reads the transcript rows in [first, end) as patches. Callers
// hold the grid lock and have clamped the range to what the emulator retains.
func (g *CellGrid) rowsFromLocked(first, end int) []RowPatch {
	out := make([]RowPatch, 0, end-first)
	for abs := first; abs < end; abs++ {
		cells := g.emu.ScrollbackRow(abs)
		if len(cells) != g.cols {
			cells = fitCells(cells, g.cols)
		}
		// RowRuns normalises blank cells itself (cellText maps "" to " "), so
		// the emulator's own storage is never written to from here.
		out = append(out, RowPatch{Row: abs, Runs: RowRuns(cells)})
	}
	return out
}

// Text renders the current screen as plain text, one line per row — the
// accessibility / curl mirror of the grid.
func (g *CellGrid) Text() string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	var b strings.Builder
	for r := 0; r < g.rows; r++ {
		b.WriteString(strings.TrimRight(g.emu.CellsText(r), " "))
		if r < g.rows-1 {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// FullPatches returns every row as a patch and re-baselines the diff. Used
// when a client (re)connects: the grid is authoritative, so there is no replay.
func (g *CellGrid) FullPatches() []RowPatch {
	g.mu.Lock()
	defer g.mu.Unlock()
	// A full frame carries the whole screen AND the current cursor, so any
	// pending state-only change has just been shipped.
	g.stateDirty = false
	out := make([]RowPatch, 0, g.rows)
	for r := 0; r < g.rows; r++ {
		cells := g.rowCellsLocked(r)
		g.prev[r] = cells
		out = append(out, RowPatch{Row: r, Runs: RowRuns(cells)})
	}
	return out
}

// SnapshotPatches returns EVERY current screen row as a patch without touching
// the shared diff baseline (g.prev), the pending dirty set, stateDirty or the
// emulator's dirty marks. A snapshot built from it is non-destructive: existing
// clients still receive every pending delta from the next Patches call.
func (g *CellGrid) SnapshotPatches() []RowPatch {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make([]RowPatch, 0, g.rows)
	for r := 0; r < g.rows; r++ {
		cells := g.rowCellsLocked(r)
		out = append(out, RowPatch{Row: r, Runs: RowRuns(cells)})
	}
	return out
}

// Patches returns the patches for the rows that changed since the previous
// Patches call, then re-baselines those rows. Unchanged rows are omitted
// entirely, which is what keeps a streaming frame to a few kilobytes.
//
// Only the rows the emulator reported dirty are examined and only the ones that
// actually differ are copied into the baseline: the cost of a frame is
// proportional to what moved (one or two rows while streaming), not to the size
// of the screen. Snapshotting the whole grid per frame would copy every cell
// 20-60 times a second for nothing.
func (g *CellGrid) Patches() []RowPatch {
	g.mu.Lock()
	defer g.mu.Unlock()
	changed, stateOnly := g.takeDirtyRowsLocked()
	if stateOnly {
		// Nothing but the caret (or the title) moved: the frame ships no rows at
		// all — its Cursor is the payload. Diffing the screen here would cost a
		// whole-grid comparison per keystroke.
		return nil
	}
	var out []RowPatch
	for _, r := range changed {
		cells := g.rowCellsLocked(r)
		if !rowDiffers(g.prev[r], cells) {
			continue
		}
		out = append(out, RowPatch{Row: r, Runs: RowRuns(cells)})
		g.prev[r] = cells
	}
	return out
}

// BandPatches returns row patches only for rows at or below top (the chrome
// band), or every row from top down when full is set, re-baselining only those
// rows. Used by the blocks plane when no cells-plane client is attached: the
// blocks plane never paints transcript rows, so diffing and materialising
// CellAttrs/Run slices for them would be discarded work. A later cells-plane
// attach always receives FullFrame (FullPatches re-baselines every row), so
// skipped baselines never leak into a cells delta.
func (g *CellGrid) BandPatches(top int, full bool) []RowPatch {
	g.mu.Lock()
	defer g.mu.Unlock()
	if top < 0 {
		top = 0
	}
	if top > g.rows {
		top = g.rows
	}
	if full {
		g.stateDirty = false
		out := make([]RowPatch, 0, g.rows-top)
		for r := top; r < g.rows; r++ {
			cells := g.rowCellsLocked(r)
			g.prev[r] = cells
			out = append(out, RowPatch{Row: r, Runs: RowRuns(cells)})
		}
		return out
	}
	changed, stateOnly := g.takeDirtyRowsLocked()
	if stateOnly {
		return nil
	}
	var out []RowPatch
	for _, r := range changed {
		if r < top || r >= g.rows {
			continue
		}
		cells := g.rowCellsLocked(r)
		if !rowDiffers(g.prev[r], cells) {
			continue
		}
		out = append(out, RowPatch{Row: r, Runs: RowRuns(cells)})
		g.prev[r] = cells
	}
	return out
}

// rowCellsLocked reads one screen row as a normalised cell slice.
func (g *CellGrid) rowCellsLocked(row int) []tui.CellAttrs {
	cells := g.emu.Cells(row)
	if len(cells) != g.cols {
		cells = fitCells(cells, g.cols)
	}
	normalizeCells(cells)
	return cells
}

// rowDiffers reports whether a row's cells differ from the baseline the clients
// hold. A missing baseline (a row that never existed, e.g. after a grow) counts
// as changed.
func rowDiffers(prev, cur []tui.CellAttrs) bool {
	if prev == nil || len(prev) != len(cur) {
		return true
	}
	for i := range cur {
		if cur[i] != prev[i] {
			return true
		}
	}
	return false
}

// takeDirtyRowsLocked merges the rows recorded by Process with anything the
// emulator marked since (resize, MarkDirty), clears both, and normalises the
// result. stateOnly reports that the frame carries no rows at all — only state
// outside the cells moved (a bare cursor move) — so the screen-wide fallback
// below must not run for it.
func (g *CellGrid) takeDirtyRowsLocked() (changed []int, stateOnly bool) {
	g.markPendingLocked(g.emu.DrainDirty())
	changed = g.takePendingLocked()
	if len(changed) == 0 {
		if g.stateDirty {
			g.stateDirty = false
			return nil, true
		}
		// Nothing claims to have changed (e.g. a diff of a grid whose baseline
		// was never shipped): fall back to comparing every row rather than
		// silently shipping nothing.
		return allRows(g.rows), false
	}
	// The rows ride the frame, and the frame carries the current cursor anyway,
	// so the state-only mark is satisfied by it.
	g.stateDirty = false
	return changed, false
}

// takePendingLocked returns the rows marked dirty, ascending and free of
// duplicates, and empties the set. It is a scan of the screen's worth of flags,
// so its cost depends on the geometry and not on how many marks were taken.
func (g *CellGrid) takePendingLocked() []int {
	var out []int
	for r, marked := range g.pending {
		if marked {
			out = append(out, r)
		}
	}
	g.resetPendingLocked()
	return out
}

// markAllPendingLocked marks every row of the screen dirty (full repaint).
func (g *CellGrid) markAllPendingLocked() {
	for r := range g.pending {
		g.pending[r] = true
	}
}

// normalizeCells makes untouched cells ("") comparable with the blank
// baseline (" "): without it every row would look changed on the first diff.
func normalizeCells(cells []tui.CellAttrs) {
	for i := range cells {
		if cells[i].Text == "" {
			cells[i].Text = " "
		}
	}
}

func fitCells(cells []tui.CellAttrs, cols int) []tui.CellAttrs {
	out := make([]tui.CellAttrs, cols)
	copy(out, cells)
	for i := len(cells); i < cols; i++ {
		out[i].Text = " "
	}
	return out
}

func blankSnapshot(cols, rows int) [][]tui.CellAttrs {
	snap := make([][]tui.CellAttrs, rows)
	for r := range snap {
		row := make([]tui.CellAttrs, cols)
		for c := range row {
			row[c].Text = " "
		}
		snap[r] = row
	}
	return snap
}

func allRows(rows int) []int {
	out := make([]int, rows)
	for i := range out {
		out[i] = i
	}
	return out
}

// sgrToCSS converts an emulator SGR colour spec ("38;2;r;g;b", "48;5;n") to a
// CSS colour. "" (the theme default) stays ""; anything unrecognised becomes ""
// so an unknown spec degrades to the default colour instead of injecting junk
// into the stylesheet.
//
// It parses with Cut and a hand-rolled integer scan rather than Split/Atoi:
// every cell of every changed row goes through here, and a Split per cell would
// allocate a slice per cell for a three-field string.
func sgrToCSS(sgr string) string {
	if sgr == "" {
		return ""
	}
	// Drop the colour channel (38 foreground, 48 background, 58 underline):
	// the channel says where the colour applies, not which colour it is.
	_, fields, ok := strings.Cut(sgr, ";")
	if !ok {
		return ""
	}
	kind, fields, ok := strings.Cut(fields, ";")
	if !ok {
		return ""
	}
	switch kind {
	case "2":
		r, rest, ok := cutColorPart(fields)
		if !ok {
			return ""
		}
		g, rest, ok := cutColorPart(rest)
		if !ok {
			return ""
		}
		b, _, ok := cutColorPart(rest)
		if !ok {
			return ""
		}
		return rgbHex(r, g, b)
	case "5":
		n, _, ok := cutColorPart(fields)
		if !ok {
			return ""
		}
		return Palette256(n)
	}
	return ""
}

// cutColorPart splits off the next ";"-delimited field and parses it as a
// non-negative integer. ok is false for an empty or non-numeric field, which is
// what makes an unrecognised spec degrade to the theme default.
func cutColorPart(s string) (value int, rest string, ok bool) {
	field, rest, _ := strings.Cut(s, ";")
	if field == "" {
		return 0, rest, false
	}
	value = 0
	for i := 0; i < len(field); i++ {
		c := field[i]
		if c < '0' || c > '9' {
			return 0, rest, false
		}
		value = value*10 + int(c-'0')
		if value > 255*255 {
			return 0, rest, false // absurd component: not a colour we can render
		}
	}
	return value, rest, true
}

func rgbHex(r, g, b int) string {
	return "#" + hex2(r) + hex2(g) + hex2(b)
}

func hex2(v int) string {
	if v < 0 {
		v = 0
	}
	if v > 255 {
		v = 255
	}
	const digits = "0123456789abcdef"
	return string([]byte{digits[v>>4], digits[v&0x0f]})
}
