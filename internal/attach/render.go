// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

// Package attach connects a real terminal to a `goa server` session over
// WebSocket: the mirror image of the web UI. The browser is the terminal, so
// the terminal can be the browser — a `goa attach` client renders the same
// cell frames the page renders, and forwards raw local keystrokes to the very
// input path a TTY feeds. One engine, one screen model, one more surface.
//
// The client is deliberately dumb: it holds no agent state, decodes no keys
// (bytes go to the server verbatim) and re-renders nothing semantic. What it
// owns is the frame→ANSI direction: row patches of styled runs become SGR
// byte streams, scrolled-off transcript rows are pushed into the local
// terminal's native scrollback, and the server's cursor becomes the local
// caret.
package attach

import (
	"encoding/binary"
	"hash/fnv"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/webui"
	"github.com/pijalu/goa/tui"
)

// ANSI control sequences the renderer emits. The set is deliberately tiny and
// universally supported: CUP, EL, ED, DECSTBM reset, SU-by-LF scrolling,
// DECTCEM, SGR and OSC 0/8. No alternate screen — the transcript must land in
// the terminal's native scrollback, which the alternate screen does not have.
const (
	sgrReset    = "\x1b[0m"
	eraseBelow  = "\x1b[K"
	clearScreen = "\x1b[2J\x1b[H" // Start() only: never emitted on a frame repaint
	cursorHome  = "\x1b[H"
	hideCursor  = "\x1b[?25l"
	showCursor  = "\x1b[?25h"
	autoWrapOff = "\x1b[?7l"
	autoWrapOn  = "\x1b[?7h"
	regionReset = "\x1b[r"
	eraseScrol  = "\x1b[3J" // CSI 3 J — wipe scrollback, the terminal twin of TranscriptBatch.Replace
)

// Transcript handling modes chosen once per frame before model mutation.
const (
	txNone = iota
	txScrollFast
	txStamp
	txReplaceStamp
	txReplaceSkip
)

// oscTitle wraps a window title in OSC 0.
func oscTitle(title string) string { return "\x1b]0;" + title + "\x07" }

// oscLinkOpen / oscLinkClose bracket a hyperlink run (OSC 8).
func oscLinkOpen(url string) string { return "\x1b]8;;" + url + "\x1b\\" }
func oscLinkClose() string          { return "\x1b]8;;\x1b\\" }

// cup positions the cursor (1-based, terminal convention).
func cup(row, col int) string {
	return "\x1b[" + strconv.Itoa(row) + ";" + strconv.Itoa(col) + "H"
}

// pen is the SGR state the renderer's "pen" is currently in. Frames carry
// runs with absolute styles; emitting an SGR for every run would bloat the
// stream, so the renderer diffs this state run against run and writes only
// the change.
type pen struct {
	flags    tui.AttrFlags
	fg, bg   string
	link     string
	linkOpen bool
}

// sgrAttrs maps the emulator's attribute bits to their SGR codes, in the
// classic emission order.
var sgrAttrs = []struct {
	flag tui.AttrFlags
	code string
}{
	{tui.AttrBold, "1"},
	{tui.AttrDim, "2"},
	{tui.AttrItalic, "3"},
	{tui.AttrUnderline, "4"},
	{tui.AttrInverse, "7"},
	{tui.AttrStrike, "9"},
}

// sgr renders the escape sequence that puts the terminal in exactly p's
// attribute state. The sequence is absolute (SGR reset semantics per
// attribute) rather than incremental: a run carries its full style, and an
// absolute sequence cannot drift. The one state needing no sequence at all is
// the default pen.
func (p pen) sgr() string {
	if p.flags == 0 && p.fg == "" && p.bg == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("\x1b[")
	sep := false
	emit := func(s string) {
		if sep {
			b.WriteByte(';')
		}
		b.WriteString(s)
		sep = true
	}
	for _, a := range sgrAttrs {
		if p.flags&a.flag != 0 {
			emit(a.code)
		}
	}
	if p.fg == "" {
		emit("39")
	} else {
		emit("38;2;" + rgb(p.fg))
	}
	if p.bg == "" {
		emit("49")
	} else {
		emit("48;2;" + rgb(p.bg))
	}
	b.WriteByte('m')
	return b.String()
}

// rgb converts the server's CSS hex colour ("#1a2b3c") to the three decimal
// components a truecolor SGR parameter needs. The value came from the
// server's own SGR parse, so a malformed colour here means a server bug;
// black is the least surprising degradation.
func rgb(hex string) string {
	hex = strings.TrimPrefix(hex, "#")
	if len(hex) != 6 {
		return "0;0;0"
	}
	r := parseHex2(hex[0:2])
	g := parseHex2(hex[2:4])
	b := parseHex2(hex[4:6])
	return strconv.Itoa(r) + ";" + strconv.Itoa(g) + ";" + strconv.Itoa(b)
}

func parseHex2(s string) int {
	v := 0
	for i := 0; i < 2; i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			v = v*16 + int(c-'0')
		case c >= 'a' && c <= 'f':
			v = v*16 + int(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v = v*16 + int(c-'A') + 10
		default:
			return 0
		}
	}
	return v
}

// physRow is what is known to sit on one physical terminal row. runs holds
// canonical normalized runs (nil for a default-blank row); known is false when
// something outside a normal row overwrite (stamp scrolling, geometry change,
// local SIGWINCH) may have moved or altered that physical row.
type physRow struct {
	runs  []webui.Run
	known bool
}

// Screen renders a session's frames onto a real terminal. It keeps the model
// of the session screen the frames describe — patches are applied into the
// model, and the model is what gets painted — together with the physical row
// contents already on the terminal so unchanged rows are never repainted and
// every frame reaches the terminal in one contiguous WriteString.
//
// All methods except InvalidatePhysical must be called from one goroutine
// (the connection's read loop): the terminal byte stream is sequential by
// nature. InvalidatePhysical uses an atomic flag so local SIGWINCH callbacks
// on other goroutines can mark cached rows stale safely.
type Screen struct {
	out        writer
	cols, rows int

	// model is the screen the frames describe, as row runs (absolute rows).
	model [][]webui.Run
	// physModel mirrors the physical rows currently on the terminal.
	physModel []physRow
	// normScratch reuses backing storage for per-row canonical comparison.
	normScratch []webui.Run

	// cursor is the caret state last drawn.
	cursor    webui.Cursor
	cursorSet bool
	// visSet records that DECTCEM visibility was explicitly emitted since
	// Start, independent of position tracking (cursorSet/physAtCursor).
	visSet bool
	// physAtCursor records that the terminal's physical caret is known to
	// sit exactly at s.cursor. Painting rows or scrolling moves the physical
	// caret, invalidating physAtCursor so drawCursor re-emits CUP.
	physAtCursor bool
	// physDirty is set from local SIGWINCH goroutines when the local terminal
	// may have reflowed rows independently of server geometry.
	physDirty atomic.Bool
	// title is the window title last sent.
	title string

	// lastReplaceSig hashes the rows of the last Replace batch written into
	// native scrollback; transcriptAppended reports whether non-replace rows
	// have since been appended after that baseline (or local geometry moved).
	// Only when an identical Replace arrives with !transcriptAppended can it be
	// skipped without risking missing native scrollback lines.
	lastReplaceSig     string
	transcriptAppended bool
}

// writer is the byte sink (usually the TTY). An interface rather than
// io.Writer because the renderer writes strings.
type writer interface {
	WriteString(string)
}

// NewScreen creates a screen for a cols×rows terminal.
func NewScreen(out writer, cols, rows int) *Screen {
	if cols < 0 {
		cols = 0
	}
	if rows < 0 {
		rows = 0
	}
	return &Screen{
		out:       out,
		cols:      cols,
		rows:      rows,
		model:     make([][]webui.Run, rows),
		physModel: make([]physRow, rows),
	}
}

// Size reports the terminal geometry the screen is painting for.
func (s *Screen) Size() (int, int) { return s.cols, s.rows }

// InvalidatePhysical marks cached physical row state untrustworthy on the
// next paint (e.g. local terminal SIGWINCH before any server frame lands).
// Safe to call from any goroutine.
func (s *Screen) InvalidatePhysical() { s.physDirty.Store(true) }

// Start puts the terminal into the state the renderer assumes: no autowrap
// (the compositor positions every row absolutely, and a filled last column
// must not wrap), cleared once, caret hidden until the first frame says where
// it is. This is the ONE place clearScreen (\x1b[2J) is ever emitted.
func (s *Screen) Start() {
	var b strings.Builder
	s.appendStart(&b)
	s.flush(&b)
}

// appendStart appends Start's setup bytes and resets cached physical state to
// the known post-clear blank screen without touching native scrollback.
func (s *Screen) appendStart(b *strings.Builder) {
	b.WriteString(autoWrapOff)
	b.WriteString(clearScreen)
	b.WriteString(hideCursor)
	s.model = make([][]webui.Run, s.rows)
	s.physModel = make([]physRow, s.rows)
	for r := range s.physModel {
		s.physModel[r] = physRow{known: true} // clearScreen left default-blank rows
	}
	s.cursor = webui.Cursor{}
	s.cursorSet = false
	s.visSet = false
	s.physAtCursor = false
	s.physDirty.Store(false)
}

// Stop restores the terminal for the shell: attributes off, caret on,
// autowrap back on, scroll region reset. Bracketed paste / keyboard-protocol
// teardown is the local terminal adapter's job (it owns those modes).
func (s *Screen) Stop() {
	var b strings.Builder
	b.WriteString(regionReset)
	b.WriteString(sgrReset)
	b.WriteString(showCursor)
	b.WriteString(autoWrapOn)
	s.physAtCursor = false
	s.visSet = false
	s.flush(&b)
}

// Attach renders the authoritative snapshot a new connection receives as ONE
// contiguous terminal write: initial setup/clear, then transcript + live screen.
func (s *Screen) Attach(f *webui.Frame, batch *webui.TranscriptBatch) {
	var b strings.Builder
	s.appendStart(&b)
	s.applyFrame(&b, f, batch)
	s.flush(&b)
}

// Frame renders one delta (or full) frame together with its paired transcript
// batch in one atomic update: batch rows are pushed into native scrollback
// (by physical scroll when the shifted-off top rows match, else stamped), then
// only model rows differing from the post-scroll physical picture are painted,
// then cursor and title. Everything flushes in a single WriteString.
func (s *Screen) Frame(f *webui.Frame, batch *webui.TranscriptBatch) {
	var b strings.Builder
	s.applyFrame(&b, f, batch)
	s.flush(&b)
}

// flush writes the buffered update in one WriteString call, or not at all
// when the logical update changed nothing physical.
func (s *Screen) flush(b *strings.Builder) {
	if b.Len() > 0 {
		s.out.WriteString(b.String())
	}
}

// applyFrame builds one frame's terminal bytes into b and updates Screen state.
func (s *Screen) applyFrame(b *strings.Builder, f *webui.Frame, batch *webui.TranscriptBatch) {
	if f == nil {
		return
	}
	if s.physDirty.Swap(false) {
		s.invalidatePhys()
	}
	geomChanged := f.Cols > 0 && f.Rows > 0 && (f.Cols != s.cols || f.Rows != s.rows)
	k, mode := s.transcriptMode(batch, geomChanged)
	s.ensureModel(f.Cols, f.Rows)
	if geomChanged {
		s.invalidatePhys()
		s.transcriptAppended = true
	}
	s.applyTranscript(b, batch, k, mode)
	s.applyPatches(f.Patches)
	s.repaintAll(b)
	s.appendTitle(b, f.Title)
	s.drawCursor(b, f.Cursor)
}

// transcriptMode picks the transcript handling mode using PRE-patch s.model.
func (s *Screen) transcriptMode(batch *webui.TranscriptBatch, geomChanged bool) (int, int) {
	if batch == nil {
		return 0, txNone
	}
	if batch.Replace {
		if s.canSkipReplace(batch, geomChanged) {
			return 0, txReplaceSkip
		}
		return len(batch.Rows), txReplaceStamp
	}
	k := len(batch.Rows)
	if k == 0 {
		return 0, txNone
	}
	if s.canFastScroll(k, geomChanged, batch.Rows) {
		return k, txScrollFast
	}
	return k, txStamp
}

// canFastScroll reports whether a non-replace scroll of k rows can push the
// physical top k rows into native scrollback directly: geometry unchanged,
// 0 < k < screen rows, and the pre-frame model's top k rows equal batch rows.
func (s *Screen) canFastScroll(k int, geomChanged bool, rows []webui.RowPatch) bool {
	if geomChanged || k <= 0 || k >= s.rows || len(rows) != k {
		return false
	}
	return topRowsMatch(s.model, rows, k)
}

// topRowsMatch compares the model's first k rows with batch.Rows runs.
func topRowsMatch(model [][]webui.Run, rows []webui.RowPatch, k int) bool {
	if k < 0 || k > len(model) || k > len(rows) {
		return false
	}
	for i := 0; i < k; i++ {
		if !runsEqual(model[i], rows[i].Runs) {
			return false
		}
	}
	return true
}

// canSkipReplace reports whether native scrollback already holds exactly this
// Replace batch's rows (identical content stamped, nothing appended since, no
// geometry change), so re-wiping and re-stamping would be pure redundant work.
func (s *Screen) canSkipReplace(batch *webui.TranscriptBatch, geomChanged bool) bool {
	if geomChanged || s.transcriptAppended || s.lastReplaceSig == "" {
		return false
	}
	return transcriptSig(batch.Rows) == s.lastReplaceSig
}

// transcriptSig returns a stable content hash of transcript batch rows.
func transcriptSig(rows []webui.RowPatch) string {
	h := fnv.New64a()
	var num [8]byte
	binary.LittleEndian.PutUint64(num[:], uint64(len(rows)))
	_, _ = h.Write(num[:])
	for _, rp := range rows {
		binary.LittleEndian.PutUint64(num[:], uint64(rp.Row))
		_, _ = h.Write(num[:])
		hashRuns(h, rp.Runs)
	}
	return strconv.FormatUint(h.Sum64(), 16)
}

// hashRuns mixes run content and styles into h without per-run allocations.
func hashRuns(h interface{ Write([]byte) (int, error) }, runs []webui.Run) {
	var num [8]byte
	for _, r := range runs {
		_, _ = h.Write([]byte(r.Text))
		_, _ = h.Write([]byte{0})
		binary.LittleEndian.PutUint64(num[:], uint64(r.Flags))
		_, _ = h.Write(num[:])
		_, _ = h.Write([]byte(r.FG))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(r.BG))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(r.Link))
		_, _ = h.Write([]byte{0xff})
	}
}

// applyTranscript emits the selected transcript work into b and keeps
// physModel and scrollback bookkeeping in step with what will be on screen.
func (s *Screen) applyTranscript(b *strings.Builder, batch *webui.TranscriptBatch, k, mode int) {
	switch mode {
	case txScrollFast:
		s.scrollUp(b, k)
		s.shiftPhysModel(k)
		s.transcriptAppended = true
	case txReplaceStamp:
		// writeTranscript emits CSI 3J (eraseScrol), which tui's TermEmulator
		// models as clearing visible screen cells along with scrollback, and
		// stamping rows also scrolls them: every physical row must be rewritten.
		s.writeTranscript(b, *batch)
		s.invalidatePhys()
		s.lastReplaceSig = transcriptSig(batch.Rows)
		s.transcriptAppended = false
	case txStamp:
		s.writeTranscript(b, *batch)
		s.invalidatePhys()
		s.transcriptAppended = true
	}
}

// normalizeRunsInto appends the canonical form of runs to dst[:0]:
// adjacent runs with identical style merged, empty runs dropped, link flag
// consistent with Link, colours case-folded, and trailing default-blank spaces
// trimmed (paintRow's SGR reset + EL blanks every column after the last
// non-default cell to the exact same default-blank state).
func normalizeRunsInto(dst []webui.Run, runs []webui.Run) []webui.Run {
	dst = dst[:0]
	for _, r := range runs {
		cr := canonicalRunStyle(r)
		if cr.Text == "" {
			continue
		}
		if len(dst) > 0 && sameRunStyle(dst[len(dst)-1], cr) {
			dst[len(dst)-1].Text += cr.Text
			continue
		}
		dst = append(dst, cr)
	}
	return trimTrailingDefaultRuns(dst)
}

// trimTrailingDefaultRuns trims trailing space-only runs at the END of the
// merged row only: interior spaces between same-style runs are real cells and
// must never be trimmed away before merging.
func trimTrailingDefaultRuns(dst []webui.Run) []webui.Run {
	for len(dst) > 0 {
		last := &dst[len(dst)-1]
		if !isDefaultStyle(*last) {
			return dst
		}
		last.Text = strings.TrimRight(last.Text, " ")
		if last.Text != "" {
			return dst
		}
		dst = dst[:len(dst)-1]
	}
	return dst
}

func isDefaultStyle(r webui.Run) bool {
	return r.Flags == 0 && r.FG == "" && r.BG == "" && r.Link == ""
}

// canonicalRunStyle normalizes one run's style fields and link bit, preserving
// Text verbatim so interior spaces survive merging with adjacent runs.
func canonicalRunStyle(r webui.Run) webui.Run {
	flags := r.Flags &^ tui.AttrLink
	if r.Link != "" {
		flags |= tui.AttrLink
	}
	return webui.Run{Text: r.Text, Flags: flags, FG: strings.ToLower(r.FG), BG: strings.ToLower(r.BG), Link: r.Link}
}

// sameRunStyle compares canonical run styles (everything but Text).
func sameRunStyle(a, b webui.Run) bool {
	return a.Flags == b.Flags && a.FG == b.FG && a.BG == b.BG && a.Link == b.Link
}

// runsEqual reports whether two run slices render to identical physical row
// cells under paintRow (runs + SGR reset + EL tail blanking).
func runsEqual(a, b []webui.Run) bool {
	na := normalizeRunsInto(nil, a)
	nb := normalizeRunsInto(nil, b)
	return equalNormalizedRuns(na, nb)
}

// equalNormalizedRuns compares already-normalized run slices.
func equalNormalizedRuns(a, b []webui.Run) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// rowMatchesPhys reports whether desired normalized runs match a known
// physical row. Unknown physical rows never match.
func rowMatchesPhys(norm []webui.Run, pr physRow) bool {
	return pr.known && equalNormalizedRuns(norm, pr.runs)
}

// applyPatches merges row patches into the logical model. Applying every
// patch in order naturally collapses duplicate row patches to the latest one
// before any painting happens, so a row is painted at most once per frame.
func (s *Screen) applyPatches(patches []webui.RowPatch) {
	for _, p := range patches {
		if p.Row < 0 || p.Row >= len(s.model) {
			continue
		}
		s.model[p.Row] = p.Runs
	}
}

// hasTranscriptWork reports whether batch carries rows to push into scrollback
// or a scrollback wipe to perform. An empty non-Replace batch does nothing.
func hasTranscriptWork(batch *webui.TranscriptBatch) bool {
	return batch != nil && (batch.Replace || len(batch.Rows) > 0)
}

// ensureModel resizes the logical and physical row slices to frame geometry.
func (s *Screen) ensureModel(cols, rows int) {
	if cols <= 0 || rows <= 0 {
		return
	}
	s.cols, s.rows = cols, rows
	if len(s.model) != rows {
		m := make([][]webui.Run, rows)
		copy(m, s.model)
		s.model = m
	}
	if len(s.physModel) != rows {
		p := make([]physRow, rows)
		copy(p, s.physModel)
		s.physModel = p
	}
}

// Scrollback applies a standalone transcript batch (direct callers only; the
// live wire path pairs batches with their frame in Frame) by pushing its
// authoritative rows into native scrollback and repainting model rows that
// differ from the resulting physical picture. Flushed in one WriteString.
func (s *Screen) Scrollback(batch webui.TranscriptBatch) {
	if !hasTranscriptWork(&batch) {
		return
	}
	if s.physDirty.Swap(false) {
		s.invalidatePhys()
	}
	var b strings.Builder
	if batch.Replace {
		s.applyTranscript(&b, &batch, len(batch.Rows), txReplaceStamp)
	} else {
		s.applyTranscript(&b, &batch, len(batch.Rows), txStamp)
	}
	s.repaintAll(&b)
	s.drawCursor(&b, s.cursor)
	s.flush(&b)
}

// writeTranscript appends the batched stamp sequence to b: an optional CSI 3J
// scrollback wipe for Replace batches, then each batch row written once on the
// top line and pushed off with one line feed at the bottom row. Callers must
// repaint/invalidate physical rows because stamping scrolls the live screen.
func (s *Screen) writeTranscript(b *strings.Builder, batch webui.TranscriptBatch) {
	if batch.Replace {
		b.WriteString(eraseScrol)
	}
	for _, rp := range batch.Rows {
		b.WriteString(cup(1, 1))
		s.writeRuns(b, rp.Runs, true)
		b.WriteString(cup(s.rows, 1))
		b.WriteString("\n")
	}
	if len(batch.Rows) > 0 {
		b.WriteString(sgrReset)
		s.physAtCursor = false
	}
}

// scrollUp appends ONE physical scroll of k rows to b: full scroll region,
// CUP to bottom row, then k line feeds. This pushes the terminal's existing
// top k physical rows into native scrollback once each and leaves k blank rows
// at the bottom — no stamping, no row text re-emitted.
func (s *Screen) scrollUp(b *strings.Builder, k int) {
	if k <= 0 {
		return
	}
	b.WriteString(regionReset)
	b.WriteString(cup(s.rows, 1))
	for i := 0; i < k; i++ {
		b.WriteString("\n")
	}
	s.physAtCursor = false
}

// shiftPhysModel updates physModel after scrollUp(k): rows k..n-1 move to
// 0..n-k-1 with their known flags, and the bottom k rows become known-blank.
func (s *Screen) shiftPhysModel(k int) {
	n := len(s.physModel)
	if k <= 0 || k >= n {
		return
	}
	copy(s.physModel, s.physModel[k:])
	for r := n - k; r < n; r++ {
		s.physModel[r] = physRow{known: true}
	}
}

// invalidatePhys marks every physical row unknown so the next diff pass
// overwrites every model row once (never with a screen clear).
func (s *Screen) invalidatePhys() {
	for r := range s.physModel {
		s.physModel[r] = physRow{known: false}
	}
}

// repaintAll brings every physical screen row into agreement with s.model by
// overwriting only rows that differ from physModel at cup(r+1,1) with runs +
// SGR reset + EL. It NEVER emits clearScreen: overwriting every row with EL
// already blanks tails, and after a stamp path invalidatePhys() forces every
// row through here once while ordinary Full frames skip unchanged rows.
func (s *Screen) repaintAll(b *strings.Builder) {
	for r := range s.model {
		s.paintRowIfChanged(b, r)
	}
}

// paintRowIfChanged paints model row r only when it differs from what is
// physically on that terminal row, then records the new physical runs.
func (s *Screen) paintRowIfChanged(b *strings.Builder, row int) {
	norm := normalizeRunsInto(s.normScratch, s.model[row])
	if rowMatchesPhys(norm, s.physModel[row]) {
		return
	}
	s.normScratch = norm
	s.physModel[row] = physRow{runs: append([]webui.Run(nil), norm...), known: true}
	s.paintRow(b, row)
}

// paintRow appends one model row at its absolute position: runs with SGR
// diffing, then reset + erase-to-end-of-line so an underfilled row blanks its
// tail and every row starts with a clean pen. Physical caret moves off the
// model cursor, invalidating physAtCursor.
func (s *Screen) paintRow(b *strings.Builder, row int) {
	if row < 0 || row >= len(s.model) {
		return
	}
	b.WriteString(cup(row+1, 1))
	s.writeRuns(b, s.model[row], true)
	s.physAtCursor = false
}

// writeRuns emits runs to b through the pen-diffing SGR writer. tail blanks the
// remainder of the row — but only when there IS a remainder: a row painted
// edge to edge leaves the terminal in pending-wrap, and an EL issued there
// erases the LAST WRITTEN CELL (the cursor still sits on it), shaving one
// column off the row. Full-width rows therefore get the pen reset only.
func (s *Screen) writeRuns(b *strings.Builder, runs []webui.Run, tail bool) {
	p := pen{}
	for _, r := range runs {
		next := pen{flags: r.Flags, fg: r.FG, bg: r.BG, link: r.Link, linkOpen: p.linkOpen}
		next = s.transitionPen(b, p, next)
		b.WriteString(r.Text)
		p = next
	}
	if p.linkOpen {
		b.WriteString(oscLinkClose())
	}
	if tail {
		b.WriteString(sgrReset)
		if runWidth(runs) < s.cols {
			b.WriteString(eraseBelow)
		}
	}
}

// runWidth returns the display width the runs paint, measured with the same
// cluster-width function the emulator writes with — the terminal's pending
// wrap fires at exactly this many columns.
func runWidth(runs []webui.Run) int {
	w := 0
	for _, r := range runs {
		w += ansi.Width(r.Text)
	}
	return w
}

// transitionPen emits whatever separates the run the pen just wrote from the
// next one into b: an OSC-8 close/open when the hyperlink target changes, and
// the new pen's absolute SGR otherwise. It returns the settled pen.
func (s *Screen) transitionPen(b *strings.Builder, p, next pen) pen {
	if next.link != p.link {
		if p.linkOpen {
			b.WriteString(oscLinkClose())
		}
		if next.link != "" {
			b.WriteString(oscLinkOpen(next.link))
			next.linkOpen = true
		} else {
			next.linkOpen = false
		}
	}
	if next != p {
		// A transition to the default pen must still emit a sequence: the
		// terminal keeps the previous run's attributes until told otherwise,
		// and sgr() renders no sequence for defaults.
		if seq := next.sgr(); seq != "" {
			b.WriteString(seq)
		} else {
			b.WriteString(sgrReset)
		}
	}
	return next
}

// drawCursor appends caret positioning and DECTCEM visibility to b. Position
// is re-emitted whenever it may have drifted (any paint invalidates
// physAtCursor); visibility is emitted on first draw after Start (visSet) and
// whenever cur.Visible changes, tracked by a dedicated visSet flag.
func (s *Screen) drawCursor(b *strings.Builder, cur webui.Cursor) {
	row := clampDim(cur.Row, s.rows)
	col := clampDim(cur.Col, s.cols)
	if !s.physAtCursor || !s.cursorSet || s.cursor.Row != row || s.cursor.Col != col {
		b.WriteString(cup(row+1, col+1))
		s.cursor.Row, s.cursor.Col = row, col
		s.cursorSet = true
		s.physAtCursor = true
	}
	if !s.visSet || s.cursor.Visible != cur.Visible {
		if cur.Visible {
			b.WriteString(showCursor)
		} else {
			b.WriteString(hideCursor)
		}
		s.cursor.Visible = cur.Visible
		s.visSet = true
	}
}

// clampDim clamps a 0-based coordinate into [0, size-1] (0 for empty dims).
func clampDim(v, size int) int {
	if v < 0 || size <= 1 {
		return 0
	}
	if v >= size {
		return size - 1
	}
	return v
}

// SetTitle sends a standalone window title update in one WriteString.
func (s *Screen) SetTitle(title string) {
	var b strings.Builder
	s.appendTitle(&b, title)
	s.flush(&b)
}

// appendTitle appends the window title when it changed and is non-empty.
func (s *Screen) appendTitle(b *strings.Builder, title string) {
	if title == "" || title == s.title {
		return
	}
	s.title = title
	b.WriteString(oscTitle(title))
}
