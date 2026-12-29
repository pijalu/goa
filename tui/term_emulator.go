// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/rivo/uniseg"
)

// Scrollback retention. The transcript is a bounded buffer, not an archive: it
// only has to hold the rows a consumer has not read yet, because every consumer
// ships each row exactly once. Two thousand rows is far more than any consumer
// can fall behind by, and it caps the per-session cost at ~19 MB for a 120-column
// screen (a scrolled row is stored per-cell, ~79 bytes/cell) instead of letting
// it grow with the session — which is what a long-running server cannot afford.
const (
	MaxScrollbackRows = 2000
	// scrollbackTrimBatch is how many rows are evicted at once once the cap is
	// passed. Trimming row by row would copy the whole retained buffer per
	// scrolled row (O(cap) per row); trimming a batch makes it O(cap) per batch,
	// which is a few copies per row.
	scrollbackTrimBatch = 256
)

// TermEmulator is a faithful, per-cell terminal emulator for verifying the
// Compositor's output. Unlike the coarse screenEmulator, it tracks the cursor
// column per character (grapheme-width-aware), models DEC-style DEFERRED
// auto-wrap (the cursor enters a pending-wrap state after filling the last
// column, which is the exact mechanism that desyncs relative-cursor
// differential renderers), and honors scrollback. This is the tool that lets
// tests catch the streaming "ghosting" class of bugs — and it doubles as the
// agent's "what is actually on the screen" reader.
type TermEmulator struct {
	w, h        int
	screen      [][]string    // [row][col] cell text (ANSI-stripped for assertion)
	screenBg    [][]string    // [row][col] cell background SGR ("" = default)
	screenFg    [][]string    // [row][col] cell foreground SGR ("" = default)
	screenFlags [][]AttrFlags // [row][col] per-cell text attributes (term_cells.go)
	screenLink  [][]string    // [row][col] OSC-8 hyperlink target ("" = none)
	scrollback  []string
	// scrollbackOff disables retaining scrolled rows in scrollback/scrollbackAttrs
	// while leaving screen, cursor and dirty tracking intact (see
	// SetScrollbackStorage). Rows scrolled while off advance scrollbackBase.
	scrollbackOff bool
	// scrollbackAttrs mirrors scrollback with per-cell attributes so a scrolled
	// row keeps its styling (phase 0 of the web UI cell pipeline).
	scrollbackAttrs [][]CellAttrs
	// sbAttrPool reuses backing slices of scrollback rows already evicted from
	// scrollbackAttrs (never retained, never shared with a live row). Bounded by
	// scrollbackTrimBatch so steady-state lineFeed allocations drop to zero.
	sbAttrPool [][]CellAttrs
	// lineBuf is a reusable scratch buffer for assembling scrolled-off row text
	// before storing its string into scrollback.
	lineBuf []byte
	// scrollbackBase is the ABSOLUTE index of scrollback[0]: how many rows have
	// been dropped off the front of the bounded transcript. Consumers that ship
	// each row exactly once (the web UI) count in absolute indices, so they can
	// tell "rows I have not sent yet" from "rows that are gone" after eviction.
	scrollbackBase int
	// scrollbackGen counts the times the transcript was DROPPED (CSI 3J, or a
	// programmatic EraseScrollback). A consumer that mirrors the transcript
	// elsewhere (the web UI keeps one in the browser) compares it to notice that
	// the rows after the drop are a REPLACEMENT of what it holds, not an append:
	// the compositor wipes the scrollback and re-emits the whole transcript at a
	// new width, and a terminal that kept the old rows would show them twice.
	scrollbackGen int
	curFlags      AttrFlags // current SGR text attributes
	curLink       string    // current OSC-8 hyperlink target ("" = none)
	row, col      int
	curBg         string // current SGR background params (e.g. "48;2;42;50;41")
	curFg         string // current SGR foreground params (e.g. "38;2;139;148;158")
	pendingWrap   bool   // DEC deferred wrap: last cell filled, next char wraps
	// autoWrap models DECAWM (\x1b[?7h / \x1b[?7l). The compositor turns
	// wrapping OFF for its own output (terminal.go Start) and positions every
	// row absolutely, so a row that fills the last column must truncate —
	// not wrap onto the next line. Defaults to true, like a real terminal
	// after reset.
	autoWrap bool
	// escBuf holds a complete unprocessed escape tail (starting with ESC) that
	// had no final byte or string terminator yet in this write. Holding the whole
	// tail (including ESC) lets the next Process call resume without leaking
	// payload fragments (OSC, APC, DCS, CSI parameters) onto the screen.
	escBuf string
	// u8Buf holds at most utf8.UTFMax-1 trailing bytes of an incomplete UTF-8
	// rune at the end of one Process call; prepended on the next call so a
	// multi-byte rune split across PTY/socket reads decodes as one glyph.
	u8Buf []byte
	// dropCtrlStr is true while discarding an oversized control string whose
	// terminator has not arrived yet.
	dropCtrlStr bool
	// cursorVisible models DECTCEM (\x1b[?25h / \x1b[?25l): the terminal's
	// cursor-show mode. The compositor conveys the hardware cursor's visibility
	// ONLY as those bytes, so a renderer that places its own caret (the web UI)
	// reads the mode here. Defaults to true, like a real terminal after reset.
	cursorVisible bool
	// scrollTop/scrollBot model the DECSTBM scroll region (0-indexed,
	// inclusive). \n scrolls only within [scrollTop, scrollBot]; rows outside
	// the region never move, which is how pinned chrome is emulated. Defaults
	// to the full screen.
	scrollTop, scrollBot int
	// dirty marks the rows touched since the last DrainDirty. It is only
	// maintained while TrackDirty(true) is set (the web UI grid uses it to ship
	// just the changed rows); tests and one-shot replays leave it off and pay
	// no bookkeeping.
	dirty    []bool
	tracking bool
}

func NewTermEmulator(h, w int) *TermEmulator {
	e := &TermEmulator{w: w, h: h, scrollTop: 0, scrollBot: h - 1, cursorVisible: true, autoWrap: true}
	e.screen = make([][]string, h)
	e.screenBg = make([][]string, h)
	e.screenFg = make([][]string, h)
	e.screenFlags = make([][]AttrFlags, h)
	e.screenLink = make([][]string, h)
	e.dirty = make([]bool, h)
	for i := range e.screen {
		e.screen[i] = make([]string, w)
		e.screenBg[i] = make([]string, w)
		e.screenFg[i] = make([]string, w)
		e.screenFlags[i] = make([]AttrFlags, w)
		e.screenLink[i] = make([]string, w)
	}
	return e
}

// SetScrollbackStorage toggles retention of scrolled-off rows in the emulator's
// scrollback buffers (enabled=true retains, enabled=false skips). Screen rows,
// cursor movement, scroll regions and dirty tracking are unaffected; when off,
// scrolled rows are counted as evicted via scrollbackBase so absolute-index
// consumers (CellGrid.TakeScrollback) stay consistent and simply start from rows
// retained after re-enabling. The WebUI grid disables scrollback storage while
// only blocks-plane clients are attached (the blocks plane never reads cell
// scrollback).
func (e *TermEmulator) SetScrollbackStorage(enabled bool) {
	off := !enabled
	if off == e.scrollbackOff {
		return
	}
	e.scrollbackOff = off
	if off {
		e.recycleAndClearScrollback()
	}
}

func (e *TermEmulator) recycleAndClearScrollback() {
	room := max(0, scrollbackTrimBatch-len(e.sbAttrPool))
	n := min(len(e.scrollbackAttrs), room)
	e.sbAttrPool = append(e.sbAttrPool, e.scrollbackAttrs[:n]...)
	clear(e.scrollback)
	clear(e.scrollbackAttrs)
	e.scrollback = e.scrollback[:0]
	e.scrollbackAttrs = e.scrollbackAttrs[:0]
}

// Process replays a byte stream of compositor output.
func (e *TermEmulator) Process(s string) {
	if e.dropCtrlStr {
		if !e.skipDroppedControlString(&s) {
			return
		}
	}
	// Resume a partial UTF-8 rune held at the end of the previous chunk, then
	// any escape left unterminated by a previous write, before parsing.
	if len(e.u8Buf) > 0 {
		s = string(e.u8Buf) + s
		e.u8Buf = e.u8Buf[:0]
	}
	if e.escBuf != "" {
		s = e.escBuf + s
		e.escBuf = ""
	}
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == '\r':
			e.col = 0
			e.pendingWrap = false
			i++
		case c == '\n':
			e.lineFeed()
			i++
		case c == '\x1b':
			n := e.parseEscape(s[i:])
			if n > 0 {
				i += n
				continue
			}
			e.bufferIncompleteEscape(s[i:])
			return
		default:
			if e.holdPartialUTF8(s[i:]) {
				return
			}
			i = e.writeByte(s, i)
		}
	}
}

// holdPartialUTF8 retains a trailing incomplete UTF-8 sequence at the end of
// a chunk so the next Process call can complete it before writing cells.
// Invalid or complete byte sequences return false and parse immediately.
func (e *TermEmulator) holdPartialUTF8(rem string) bool {
	if rem == "" || rem[0] < utf8.RuneSelf || utf8.FullRuneInString(rem) {
		return false
	}
	e.u8Buf = append(e.u8Buf[:0], rem...)
	return true
}

// writeByte dispatches one non-CR/LF/ESC byte at s[i]: printable ASCII runs go
// through the batch ASCII writer, other printable bytes through grapheme
// parsing, and non-printable control bytes are skipped.
func (e *TermEmulator) writeByte(s string, i int) int {
	c := s[i]
	if c >= 0x20 && c < 0x7f {
		return e.writeASCII(s, i)
	}
	if c >= 0x20 {
		// Consume one grapheme cluster starting here (best-effort: by rune).
		return e.writePrintable(s, i)
	}
	return i + 1
}

func isControlStringIntro(b byte) bool {
	return b == ']' || b == '_' || b == 'P' || b == 'X' || b == '^'
}

func (e *TermEmulator) bufferIncompleteEscape(rem string) {
	if len(rem) <= maxEscBuffer {
		e.escBuf = rem
		return
	}
	if len(rem) >= 2 && isControlStringIntro(rem[1]) {
		e.dropCtrlStr = true
	}
}

// skipDroppedControlString consumes a stream up to the first BEL or ST while
// discarding an oversized control string. Returns true when parsing can resume
// on the remainder of *s.
func (e *TermEmulator) skipDroppedControlString(s *string) bool {
	bel := strings.IndexByte(*s, '\a')
	st := strings.Index(*s, "\x1b\\")
	end := -1
	if bel >= 0 {
		end = bel + 1
	}
	if st >= 0 && (end < 0 || st+2 < end) {
		end = st + 2
	}
	if end < 0 {
		*s = ""
		return false
	}
	*s = (*s)[end:]
	e.dropCtrlStr = false
	return true
}

// asciiCellStrings prebuilds the 1-byte strings for printable ASCII so writing
// a cell stores a preallocated string header without allocating.
var asciiCellStrings = func() [256]string {
	var tbl [256]string
	for i := range tbl {
		tbl[i] = string([]byte{byte(i)})
	}
	return tbl
}()

// writeASCII writes a run of printable ASCII bytes (width 1, one byte per
// grapheme) without per-char uniseg/Strip/Width work. It stops before any ASCII
// byte whose immediate successor is non-ASCII: that byte may start a combining
// grapheme cluster (such as "e\u0301") and is handed to writePrintable so cell
// text stays byte-identical to grapheme-cluster parsing. Returns bytes consumed.
func (e *TermEmulator) writeASCII(s string, i int) int {
	if e.w < 1 || e.row < 0 || e.row >= e.h || e.col >= e.w || (i+1 < len(s) && s[i+1] >= 0x80) {
		return e.writePrintable(s, i)
	}
	flags := e.cellFlags()
	for i < len(s) {
		if !asciiByteSafeHere(s, i) {
			break
		}
		if e.autoWrap && e.pendingWrap {
			e.lineFeed()
			e.col = 0
			e.pendingWrap = false
		}
		i = e.writeASCIIRow(s, i, flags)
	}
	return i
}

func asciiByteSafeHere(s string, i int) bool {
	b := s[i]
	return b >= 0x20 && b < 0x7f && (i+1 == len(s) || s[i+1] < 0x80)
}

func (e *TermEmulator) writeASCIIRow(s string, i int, flags AttrFlags) int {
	row := e.row
	col := e.col
	rowText := e.screen[row]
	rowBg := e.screenBg[row]
	rowFg := e.screenFg[row]
	rowFlags := e.screenFlags[row]
	rowLink := e.screenLink[row]
	w := e.w
	limit := w - col
	for n := 0; n < limit && i < len(s); n++ {
		if !asciiByteSafeHere(s, i) {
			break
		}
		rowText[col] = asciiCellStrings[s[i]]
		rowBg[col] = e.curBg
		rowFg[col] = e.curFg
		rowFlags[col] = flags
		rowLink[col] = e.curLink
		col++
		i++
	}
	e.col = col
	e.markDirty(row)
	if e.col >= w {
		e.col = w - 1
		if e.autoWrap {
			e.pendingWrap = true
		}
	}
	return i
}

// writePrintable writes one grapheme cluster (cluster-aware width) and advances
// the cursor with deferred-wrap semantics. Returns bytes consumed.
func (e *TermEmulator) writePrintable(s string, i int) int {
	rest := s[i:]
	// Extract one grapheme cluster via uniseg.
	gr := uniseg.NewGraphemes(rest)
	if !gr.Next() {
		return i + 1
	}
	cl := gr.Str()
	consumed := len(cl)
	visible := ansi.Strip(cl)
	cw := ansi.Width(visible)
	if cw == 0 {
		return i + consumed
	}
	// Deferred wrap: if pending and we're about to write, wrap first.
	if e.autoWrap && e.pendingWrap {
		e.lineFeed()
		e.col = 0
		e.pendingWrap = false
	}
	for j := 0; j < cw && e.col < e.w; j++ {
		if e.row >= 0 && e.row < e.h {
			ch := " "
			if j == 0 {
				ch = visible
			}
			e.screen[e.row][e.col] = ch
			e.screenBg[e.row][e.col] = e.curBg
			e.screenFg[e.row][e.col] = e.curFg
			e.screenFlags[e.row][e.col] = e.cellFlags()
			e.screenLink[e.row][e.col] = e.curLink
		}
		e.markDirty(e.row)
		e.col++
	}
	if e.col >= e.w {
		e.col = e.w - 1
		if e.autoWrap {
			e.pendingWrap = true
		}
	}
	return i + consumed
}

func (e *TermEmulator) lineFeed() {
	if e.row < e.scrollBot {
		e.row++
		return
	}
	if e.row == e.scrollBot {
		// Scroll within the region: the region's top row goes to scrollback,
		// rows shift up inside [scrollTop, scrollBot], and a blank row opens at
		// the region bottom. Rows outside the region are untouched.
		rowScreen, rowBg, rowFg := e.screen[e.scrollTop], e.screenBg[e.scrollTop], e.screenFg[e.scrollTop]
		rowFlags, rowLink := e.screenFlags[e.scrollTop], e.screenLink[e.scrollTop]
		if e.scrollbackOff {
			e.scrollbackBase++
		} else {
			e.retainScrolledRow(rowScreen)
		}
		copy(e.screen[e.scrollTop:e.scrollBot], e.screen[e.scrollTop+1:e.scrollBot+1])
		copy(e.screenBg[e.scrollTop:e.scrollBot], e.screenBg[e.scrollTop+1:e.scrollBot+1])
		// The foreground (and flags) must move with the row: leaving them
		// behind made a scrolled row lose its text colour.
		copy(e.screenFg[e.scrollTop:e.scrollBot], e.screenFg[e.scrollTop+1:e.scrollBot+1])
		copy(e.screenFlags[e.scrollTop:e.scrollBot], e.screenFlags[e.scrollTop+1:e.scrollBot+1])
		copy(e.screenLink[e.scrollTop:e.scrollBot], e.screenLink[e.scrollTop+1:e.scrollBot+1])
		// Reuse the evicted top row's own slices for the new bottom row. Each
		// screen row owns a distinct backing slice, so once copy shifted rows
		// [scrollTop+1..scrollBot] down, none of these five slices is referenced
		// by any other row; clearing them yields exact zeroed rows with no alloc.
		e.screen[e.scrollBot] = clearRowSlice(rowScreen, e.w)
		e.screenBg[e.scrollBot] = clearRowSlice(rowBg, e.w)
		e.screenFg[e.scrollBot] = clearRowSlice(rowFg, e.w)
		e.screenFlags[e.scrollBot] = clearRowSlice(rowFlags, e.w)
		e.screenLink[e.scrollBot] = clearRowSlice(rowLink, e.w)
		for r := e.scrollTop; r <= e.scrollBot; r++ {
			e.markDirty(r)
		}
		return
	}
	// Cursor below the region (pinned chrome): plain advance, clamped.
	if e.row < e.h-1 {
		e.row++
	}
}

func (e *TermEmulator) retainScrolledRow(rowScreen []string) {
	e.lineBuf = e.lineBuf[:0]
	for _, cell := range rowScreen {
		e.lineBuf = append(e.lineBuf, cell...)
	}
	e.scrollback = append(e.scrollback, string(e.lineBuf))
	e.scrollbackAttrs = append(e.scrollbackAttrs, e.recycledRowCells(e.scrollTop))
	e.trimScrollback()
}

func (e *TermEmulator) parseEscape(s string) int {
	if len(s) < 2 {
		return 0 // lone ESC: need next byte
	}
	switch s[1] {
	case ']':
		// OSC: applies OSC 8 hyperlink state; other OSC codes are ignored.
		body, n, ok := controlStringPayload(s)
		if !ok {
			return 0 // unterminated: wait for more bytes
		}
		e.applyOSC(body)
		return n
	case '_', 'P', 'X', '^':
		// APC, DCS, SOS, PM control strings: consumed whole, never printable.
		_, n, ok := controlStringPayload(s)
		if !ok {
			return 0 // unterminated: wait for more bytes
		}
		return n
	case '[':
		// CSI: read params until final byte 0x40-0x7E.
		j := 2
		for j < len(s) && (s[j] < 0x40 || s[j] > 0x7E) {
			j++
		}
		if j >= len(s) {
			return 0
		}
		e.applyCSI(s[2:j], s[j])
		return j + 1
	default:
		return skipNonStringEscape(s)
	}
}

// skipNonStringEscape returns the byte length of a non-string ESC sequence
// (ESC + optional intermediate bytes 0x20-0x2F + final byte 0x30-0x7E), or 0 if
// incomplete. A control or non-ASCII byte after ESC is left to the main loop.
func skipNonStringEscape(s string) int {
	if s[1] < 0x20 || s[1] >= 0x7f {
		return 1
	}
	j := 1
	for j < len(s) && s[j] >= 0x20 && s[j] <= 0x2f {
		j++
	}
	if j >= len(s) || s[j] < 0x30 || s[j] > 0x7e {
		return 0
	}
	return j + 1
}

// applyCSI applies one CSI escape's effect.
func (e *TermEmulator) applyCSI(params string, final byte) {
	switch final {
	case 'H', 'f':
		e.applyCursorPosition(params)
	case 'A':
		e.moveCursor(-paramInt(params, 1), 0)
	case 'B':
		e.moveCursor(paramInt(params, 1), 0)
	case 'C':
		e.moveCursor(0, paramInt(params, 1))
	case 'G':
		e.moveCursor(0, paramInt(params, 1)-1-e.col)
	case 'J':
		e.eraseDisplay(params)
	case 'K':
		e.eraseLine(params)
	case 'm':
		e.applySGR(params)
	case 'r':
		e.applyScrollRegion(params)
	case 'h', 'l':
		e.applyPrivateMode(params, final == 'h')
	}
}

// applyPrivateMode applies a DEC private mode set ('h') or reset ('l'). Only
// DECTCEM (?25, cursor show/hide) is modelled: it is the one mode the
// compositor uses to signal hardware-cursor visibility, and a client that
// draws its own caret needs it. Every other private mode (?2026 synchronized
// output, ?1049 alt screen, …) is deliberately ignored — what a real terminal
// does with a mode it does not implement, and what keeps an unknown sequence
// from silently changing behaviour here.
func (e *TermEmulator) applyPrivateMode(params string, set bool) {
	switch params {
	case "?25":
		e.cursorVisible = set
	case "?7":
		e.autoWrap = set
	}
}

func (e *TermEmulator) applyCursorPosition(params string) {
	var row, col int
	fmtSscan(params, &row, &col)
	e.row, e.col = clampInt(row-1, 0, e.h-1), clampInt(col-1, 0, e.w-1)
	e.pendingWrap = false
}

func (e *TermEmulator) moveCursor(rowDelta, colDelta int) {
	e.row = clampInt(e.row+rowDelta, 0, e.h-1)
	e.col = clampInt(e.col+colDelta, 0, e.w-1)
	e.pendingWrap = false
}

func (e *TermEmulator) applyScrollRegion(params string) {
	top, bot := 1, e.h
	if params != "" {
		parts := strings.SplitN(params, ";", 2)
		top, bot = paramInt(parts[0], 1), e.h
		if len(parts) > 1 {
			bot = paramInt(parts[1], e.h)
		}
	}
	e.scrollTop, e.scrollBot = clampInt(top-1, 0, e.h-1), clampInt(bot-1, 0, e.h-1)
	if e.scrollBot < e.scrollTop {
		e.scrollBot = e.scrollTop
	}
	e.row, e.col, e.pendingWrap = 0, 0, false
}

// applySGR tracks the current background color from SGR sequences. Only the
// background is modeled (0/49 reset, 48;2;r;g;b truecolor, 48;5;n palette);
// all other attributes are ignored.
func (e *TermEmulator) applySGR(params string) {
	var stackBuf [64]string
	codes := splitSGRTokens(params, stackBuf[:])
	for i := 0; i < len(codes); i++ {
		e.trackSGRFlag(codes, i)
		switch codes[i] {
		case "", "0", "49":
			e.curBg = ""
			if codes[i] != "49" {
				e.curFg = "" // 0/empty reset both; 49 clears background only
			}
		case "39":
			e.curFg = "" // default foreground
		case "48":
			if n := extendedColorLen(codes, i); n > 0 {
				e.curBg = extendedColorString(codes[i:i+n], paletteBGColors[:])
				i += n - 1
			}
		case "38":
			if n := extendedColorLen(codes, i); n > 0 {
				e.curFg = extendedColorString(codes[i:i+n], paletteFGColors[:])
				i += n - 1
			}
		case "58":
			// Underline-color specs are not modeled here, but their
			// sub-parameters MUST be consumed so they are never misread as
			// standalone attribute codes below (e.g. a "0" red channel would
			// otherwise look like an SGR 0 reset and clear curBg/curFg).
			if n := extendedColorLen(codes, i); n > 0 {
				i += n - 1
			}
		}
	}
}

// splitSGRTokens splits params on ';' with strings.Split semantics, filling buf
// in place when the token count fits (avoiding heap []string slices per SGR).
func splitSGRTokens(params string, buf []string) []string {
	n := strings.Count(params, ";") + 1
	if n > len(buf) {
		return strings.Split(params, ";")
	}
	out := buf[:n]
	start, idx := 0, 0
	for i := 0; i < len(params); i++ {
		if params[i] == ';' {
			out[idx] = params[start:i]
			idx++
			start = i + 1
		}
	}
	out[idx] = params[start:]
	return out
}

var (
	paletteFGColors = buildPaletteColors("38")
	paletteBGColors = buildPaletteColors("48")
)

func buildPaletteColors(prefix string) [256]string {
	var out [256]string
	for i := 0; i < 256; i++ {
		out[i] = prefix + ";5;" + strconv.Itoa(i)
	}
	return out
}

// extendedColorString formats an extended color token group, returning the
// shared immutable string for canonical 38;5;n / 48;5;n palette specs so color
// changes do not allocate a new string on every SGR.
func extendedColorString(parts []string, tbl []string) string {
	if len(parts) == 3 {
		if n, ok := canonicalPaletteIndex(parts[2]); ok {
			return tbl[n]
		}
	}
	return strings.Join(parts, ";")
}

func canonicalPaletteIndex(tok string) (int, bool) {
	if len(tok) == 0 || len(tok) > 3 || (len(tok) > 1 && tok[0] == '0') {
		return 0, false
	}
	n := 0
	for i := 0; i < len(tok); i++ {
		if tok[i] < '0' || tok[i] > '9' {
			return 0, false
		}
		n = n*10 + int(tok[i]-'0')
	}
	return n, n < 256
}

// extendedColorLen reports the token count of an extended color spec starting
// at codes[i] — "38"/"48"/"58" followed by "2;r;g;b" (5 tokens) or "5;n"
// (3 tokens) — or 0 if malformed/truncated.
func extendedColorLen(codes []string, i int) int {
	if i+1 >= len(codes) {
		return 0
	}
	switch codes[i+1] {
	case "2":
		if i+4 < len(codes) {
			return 5
		}
	case "5":
		if i+2 < len(codes) {
			return 3
		}
	}
	return 0
}

func (e *TermEmulator) eraseDisplay(params string) {
	e.markAllDirty()
	switch params {
	case "2", "3":
		for r := range e.screen {
			for c := range e.screen[r] {
				e.screen[r][c] = ""
				e.screenBg[r][c] = ""
				e.screenFg[r][c] = ""
				e.screenFlags[r][c] = 0
				e.screenLink[r][c] = ""
			}
		}
		if params == "3" {
			e.scrollback = nil
			e.scrollbackAttrs = nil
			e.scrollbackBase = 0
			e.scrollbackGen++
		}
	case "0", "":
		for c := e.col; c < e.w; c++ {
			e.screen[e.row][c] = ""
			e.screenBg[e.row][c] = ""
			e.screenFg[e.row][c] = ""
			e.screenFlags[e.row][c] = 0
			e.screenLink[e.row][c] = ""
		}
		for r := e.row + 1; r < e.h; r++ {
			for c := range e.screen[r] {
				e.screen[r][c] = ""
				e.screenBg[r][c] = ""
				e.screenFg[r][c] = ""
				e.screenFlags[r][c] = 0
				e.screenLink[r][c] = ""
			}
		}
	}
}

// eraseLine applies EL (erase in line). The three forms are distinct, as in
// every real terminal: EL 0 (or no parameter) clears from the cursor to the
// end of the line, EL 1 from the start of the line through the cursor, and
// EL 2 the whole line. Treating EL 0 as a whole-line wipe made the emulator
// unfaithful exactly where a client paints a row and then clears its tail —
// the row arrived blank in the emulator and intact in a real terminal.
func (e *TermEmulator) eraseLine(params string) {
	var from, to int
	switch params {
	case "", "0":
		from, to = e.col, e.w
	case "1":
		from, to = 0, e.col+1
	case "2":
		from, to = 0, e.w
	default:
		return
	}
	if from < 0 {
		from = 0
	}
	if to > e.w {
		to = e.w
	}
	e.markDirty(e.row)
	for c := from; c < to; c++ {
		e.screen[e.row][c] = ""
		e.screenBg[e.row][c] = ""
		e.screenFg[e.row][c] = ""
		e.screenFlags[e.row][c] = 0
		e.screenLink[e.row][c] = ""
	}
	e.pendingWrap = false
}

// Visible returns the ANSI-stripped text of a screen row.
func (e *TermEmulator) Visible(row int) string {
	if row < 0 || row >= e.h {
		return ""
	}
	var b strings.Builder
	for _, cell := range e.screen[row] {
		b.WriteString(cell)
	}
	return b.String()
}

// VisibleBg returns the per-cell background SGR params of a screen row
// ("" = default background), for asserting background-color continuity.
func (e *TermEmulator) VisibleBg(row int) []string {
	if row < 0 || row >= e.h {
		return nil
	}
	out := make([]string, e.w)
	copy(out, e.screenBg[row])
	return out
}

// VisibleFg returns the per-cell foreground SGR params of a screen row
// ("" = default foreground), for asserting text-color continuity (the
// grey-vs-white class of streaming regressions).
func (e *TermEmulator) VisibleFg(row int) []string {
	if row < 0 || row >= e.h {
		return nil
	}
	out := make([]string, e.w)
	copy(out, e.screenFg[row])
	return out
}

// RowFg returns the dominant non-empty foreground of a screen row, or "" when
// every cell uses the default foreground.
func (e *TermEmulator) RowFg(row int) string {
	cells := e.VisibleFg(row)
	for _, fg := range cells {
		if fg != "" {
			return fg
		}
	}
	return ""
}

func (e *TermEmulator) Scrollback() []string { return e.scrollback }

// ScrollbackGeneration counts how many times the retained transcript has been
// dropped (the CSI 3J wipe, or EraseScrollback). A mirror of the transcript that
// lives outside the emulator (the browser's history) uses it to distinguish the
// rows a wipe was followed by — a replacement, because a terminal's scrollback
// is wiped before the whole transcript is re-emitted at a new width — from the
// rows of an ordinary append.
func (e *TermEmulator) ScrollbackGeneration() int { return e.scrollbackGen }

// EraseScrollback drops the retained transcript rows (the CSI 3J wipe) without
// touching the screen. A geometry change uses it: history recorded at the old
// geometry no longer corresponds to the new screen, and the rows a re-anchoring
// repaint pushes off are rows of the screen being replaced, not history of the
// new one.
func (e *TermEmulator) EraseScrollback() {
	e.scrollback = nil
	e.scrollbackAttrs = nil
	e.scrollbackBase = 0
	e.scrollbackGen++
}

// ScrollbackBase is the absolute index of the oldest retained transcript row:
// the number of rows evicted off the front of the bounded buffer. A consumer
// that counts the rows it has shipped in absolute indices compares them against
// this to notice that history it never read is gone.
func (e *TermEmulator) ScrollbackBase() int { return e.scrollbackBase }

// ScrollbackLen is the number of transcript rows currently retained.
func (e *TermEmulator) ScrollbackLen() int { return len(e.scrollbackAttrs) }

// ScrollbackRow returns one retained transcript row by ABSOLUTE index, without
// copying it. It returns nil when the index is no longer retained (evicted, or
// never written). The caller must not modify the result and must not retain it
// past the lock that made the call safe — it aliases the emulator's own storage.
// Use ScrollbackCells when a private copy is needed.
func (e *TermEmulator) ScrollbackRow(abs int) []CellAttrs {
	i := abs - e.scrollbackBase
	if i < 0 || i >= len(e.scrollbackAttrs) {
		return nil
	}
	return e.scrollbackAttrs[i]
}

// trimScrollback enforces MaxScrollbackRows by dropping a batch off the front
// once the cap is passed. Both stores are trimmed together — they are two views
// of the same rows, and letting them diverge would make Scrollback() and
// ScrollbackCells() disagree about what history exists.
func (e *TermEmulator) trimScrollback() {
	if len(e.scrollback) <= MaxScrollbackRows {
		return
	}
	keep := MaxScrollbackRows - scrollbackTrimBatch
	if keep < 0 {
		keep = 0
	}
	drop := len(e.scrollback) - keep
	// Recycle evicted cell-row slices before dropFront shifts/drops them. All
	// harvested indices [0, n) lie inside the drop count removed below, so no
	// slice stays in both sbAttrPool and scrollbackAttrs.
	if room := scrollbackTrimBatch - len(e.sbAttrPool); room > 0 {
		n := min(drop, min(room, len(e.scrollbackAttrs)))
		e.sbAttrPool = append(e.sbAttrPool, e.scrollbackAttrs[:n]...)
	}
	e.scrollback = dropFront(e.scrollback, drop)
	e.scrollbackAttrs = dropFront(e.scrollbackAttrs, drop)
	e.scrollbackBase += drop
}

// clearRowSlice returns a zeroed slice of length w backed by s when capacity
// permits, matching make([]T, w) without heap allocation.
func clearRowSlice[T any](s []T, w int) []T {
	if cap(s) < w {
		return make([]T, w)
	}
	s = s[:w:w]
	clear(s)
	return s
}

// recycledRowCells captures row's cell attributes into a pooled (or fresh)
// slice of length e.w, overwriting every entry just like Cells.
func (e *TermEmulator) recycledRowCells(row int) []CellAttrs {
	var out []CellAttrs
	if n := len(e.sbAttrPool); n > 0 {
		out = e.sbAttrPool[n-1]
		e.sbAttrPool[n-1] = nil
		e.sbAttrPool = e.sbAttrPool[:n-1]
	}
	if cap(out) < e.w {
		out = make([]CellAttrs, e.w)
	} else {
		out = out[:e.w:e.w]
	}
	// Stage chunks on the stack so CellAttrs stores need no heap GC write
	// barriers, and transfer each chunk with one bulk slice copy (one barrier
	// check per chunk instead of four pointer barriers per cell on wide screens).
	var stage [64]CellAttrs
	for off := 0; off < len(out); off += len(stage) {
		n := min(len(stage), len(out)-off)
		fillRowCells(stage[:n], e, row, off)
		copy(out[off:off+n], stage[:n])
	}
	return out
}

func fillRowCells(dst []CellAttrs, e *TermEmulator, row, startCol int) {
	for i := range dst {
		c := startCol + i
		dst[i] = CellAttrs{
			Text:  e.screen[row][c],
			Flags: e.screenFlags[row][c],
			FG:    e.screenFg[row][c],
			BG:    e.screenBg[row][c],
			Link:  e.screenLink[row][c],
		}
	}
}

// dropFront removes the first n elements of s in place, clearing the vacated
// slots so the dropped rows (and their cell strings) become collectable. The
// backing array is reused, so the buffer's memory stays bounded.
func dropFront[T any](s []T, n int) []T {
	if n <= 0 {
		return s
	}
	if n >= len(s) {
		return s[:0]
	}
	copy(s, s[n:])
	var zero T
	for i := len(s) - n; i < len(s); i++ {
		s[i] = zero
	}
	return s[:len(s)-n]
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func paramInt(params string, defaultVal int) int {
	tok := firstParamToken(params)
	end := decimalPrefixLen(tok)
	if end == 0 {
		return defaultVal
	}
	n, err := strconv.Atoi(tok[:end])
	if err != nil {
		return defaultVal
	}
	return n
}

// firstParamToken returns the trimmed first parameter of a CSI parameter list
// (cut at ";" or ":" like fmt.Sscanf("%d") saw before, leading blanks skipped).
func firstParamToken(params string) string {
	p := params
	if idx := strings.IndexByte(p, ';'); idx >= 0 {
		p = p[:idx]
	}
	if idx := strings.IndexByte(p, ':'); idx >= 0 {
		p = p[:idx]
	}
	start := 0
	for start < len(p) && (p[start] == ' ' || p[start] == '\t') {
		start++
	}
	return p[start:]
}

func decimalPrefixLen(s string) int {
	i := 0
	if i < len(s) && (s[i] == '-' || s[i] == '+') {
		i++
	}
	digitsStart := i
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == digitsStart {
		return 0
	}
	return i
}

func fmtSscan(params string, row, col *int) {
	parts := strings.SplitN(params, ";", 2)
	*row = paramInt(parts[0], 1)
	if len(parts) > 1 {
		*col = paramInt(parts[1], 1)
	} else {
		*col = 1
	}
}
