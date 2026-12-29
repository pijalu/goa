// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package ansi

import "strings"

// escByte is the ESC control character that begins every escape sequence.
const escByte byte = 0x1b

// SGRCoalescer is an emit-time filter that removes redundant SGR escape runs
// from a terminal byte stream without changing what the terminal renders.
//
// It sits on the Compositor's row-emission path: every assembled frame buffer
// passes through Filter immediately before the terminal write. Styled rows
// bake "prefix + text + reset" per piece, so composed output repeats
// identical SGR runs and carries reset+re-open pairs wherever two
// same-styled pieces touch. The coalescer tracks the attributes the terminal
// is presumed to hold and elides:
//
//   - consecutive duplicate escape runs (a maximal SGR run whose application
//     leaves the tracked state unchanged), and
//   - a reset immediately re-opening what was already active ("\x1b[0m" +
//     identical prefix collapses to nothing),
//
// and rewrites a run to a shorter canonical form when — and only when — that
// form provably reaches the run's target state from the state the terminal is
// known to hold. A canonical run only ADDS attributes; it clears nothing, so
// it may not replace a run whose target drops an attribute the terminal
// currently has (e.g. Reset + fgWhite while faint is active: re-emitting
// fgWhite alone would leave faint on, dimming the "white" text). For those
// runs the original bytes pass through, or Reset + canonical is used when
// shorter.
//
// Every non-SGR sequence (cursor positioning, erases, scroll region, sync
// markers, OSC hyperlinks) passes through verbatim. Tracker state persists
// across Filter calls, mirroring the contiguous wire stream, so an
// unterminated style at one frame's tail can suppress the matching prefix at
// the next frame's head.
//
// Safety model: elisions are only made while the tracker is "trusted". An
// SGR parameter the tracker does not model (basic palette 30-37/90-97,
// colon sub-parameters, …) poisons the trust — from that point every run is
// passed through verbatim until the next hard reset re-synchronizes the
// tracker to a fully known state. A poisoned stream is therefore never
// corrupted; it merely loses compression.
type SGRCoalescer struct {
	st       AnsiState // tracked terminal attribute state
	trusted  bool      // false after an unmodeled parameter: no elisions
	poisoned bool      // persistent divergence: set by an unmodeled parameter
	outBuf   []byte    // reusable output buffer (retains capacity across frames)
}

// NewSGRCoalescer returns a coalescer assuming the terminal is at default
// attributes (the state TUI startup establishes).
func NewSGRCoalescer() *SGRCoalescer {
	return &SGRCoalescer{trusted: true}
}

// Reset re-synchronizes the tracker after an out-of-band write the coalescer
// did not see (e.g. Compositor.Restore's shutdown "\x1b[0m"): the terminal is
// back at default attributes.
func (sc *SGRCoalescer) Reset() {
	sc.st = AnsiState{}
	sc.trusted = true
	sc.poisoned = false
}

// Filter returns frame with redundant SGR runs removed. The input must be a
// contiguous slice of the actual wire stream (a whole frame buffer); escapes
// sequences are expected to be complete within it, which the compositor's
// row emitters guarantee.
func (sc *SGRCoalescer) Filter(frame string) string {
	span := [2]int{-1, -1} // pending maximal SGR run span
	copied := 0            // literal bytes up to here already appended to buf
	changed := false       // whether any run was elided or rewritten
	buf := sc.outBuf[:0]
	for i := 0; i < len(frame); {
		if frame[i] != escByte {
			// Any literal byte bounds a pending SGR run: the run's decision
			// must land before the text it precedes.
			buf, copied, changed = sc.flushSGRRun(buf, frame, span, copied, changed)
			span[0], span[1] = -1, -1
			i++
			continue
		}
		j := skipANSISequence(frame, i)
		if j <= i || j > len(frame) { // pathological input: pass the byte through singly
			buf, copied, changed = sc.flushSGRRun(buf, frame, span, copied, changed)
			span[0], span[1] = -1, -1
			i++
			continue
		}
		if isSGRSequence(frame[i:j]) {
			if span[0] < 0 {
				span[0] = i
			}
			span[1] = j
		} else {
			// Non-SGR sequence (CUP, EL, DECSTBM, OSC, sync markers…): it
			// never changes SGR state but bounds a run — decide the pending
			// run before copying it through.
			buf, copied, changed = sc.flushSGRRun(buf, frame, span, copied, changed)
			span[0], span[1] = -1, -1
		}
		i = j
	}
	buf, copied, changed = sc.flushSGRRun(buf, frame, span, copied, changed)
	if !changed {
		return frame
	}
	buf = append(buf, frame[copied:]...)
	sc.outBuf = buf
	return string(buf)
}

// flushSGRRun appends the literal bytes between copied and the pending run
// (when present) plus the run's decision onto buf. Tracks copied so the tail
// after the last run is appended once by the caller.
func (sc *SGRCoalescer) flushSGRRun(buf []byte, frame string, span [2]int, copied int, changed bool) ([]byte, int, bool) {
	lo, hi := span[0], span[1]
	if lo < 0 {
		return buf, copied, changed
	}
	buf = append(buf, frame[copied:lo]...)
	var runChanged bool
	buf, runChanged = sc.decideAppend(buf, frame[lo:hi])
	return buf, hi, changed || runChanged
}

// decide applies one maximal SGR run (concatenated "\x1b[...m" sequences,
// never containing literal text) to the tracked state and returns the bytes
// to emit for it.
//
// Decision table (elisions only while trusted, unpoisoned and fully modeled):
//
//	target == current → ""                        (rules a + b)
//	otherwise        → shortest of the candidates that provably reach
//	                  target from current:
//	                  - canonical run   (only when valid, see below)
//	                  - Reset + canonical run (valid from any state)
//	                  - the run verbatim
//
// The bare canonical run re-states target's attributes from scratch but
// clears nothing: it is valid only when current holds no attribute that
// target lacks (apply(canonical, current) == target). Otherwise it would
// silently preserve stale attributes and corrupt rendering (streaming color
// bleed: a dropped faint/dim making following "white" text render gray).
func (sc *SGRCoalescer) decideAppend(dst []byte, group string) ([]byte, bool) {
	prev := sc.st
	sawReset, grpPoison := walkSGRRun(group, &sc.st)

	out, changed := dst, false
	if sc.trusted && !sc.poisoned && !grpPoison {
		switch {
		case sc.st.EqualSGR(&prev):
			changed = true // elided entirely (nothing appended)
		default:
			out, changed = appendShortestEquivalentRun(dst, group, &prev, &sc.st)
		}
	}
	if !changed {
		out = append(dst, group...)
	}
	sc.updateTrust(sawReset, grpPoison)
	return out, changed
}

func (sc *SGRCoalescer) updateTrust(sawReset, grpPoison bool) {
	switch {
	case sawReset && !grpPoison:
		// A clean hard reset re-establishes full knowledge regardless of
		// prior poisoning.
		sc.trusted, sc.poisoned = true, false
	case grpPoison:
		sc.trusted, sc.poisoned = false, true
	}
}

// shortestEquivalentRun returns the shortest emission for group's state
// transition current → target among the provably-equivalent candidates:
//
//   - canonical: re-states every target attribute. Valid only when current
//     holds no attribute target lacks (reachesTarget), since a canonical run
//     adds attributes but never clears them.
//   - resetCanonical: hard reset then re-open. Valid from ANY state, so it is
//     always a legal fallback when it is shorter than the original bytes.
//   - group verbatim: always correct, never shorter than itself.
//
// Canonical run candidate modes for pickCanonicalMode.
const (
	canonModeOriginal = iota
	canonModePlain
	canonModeWithReset
)

func appendShortestEquivalentRun(dst []byte, group string, current, target *AnsiState) ([]byte, bool) {
	var scratch [160]byte
	b := append(scratch[:0], CSI...)
	b = target.appendSGRParamsBytes(b)
	nonDefault := len(b) > len(CSI)
	if nonDefault {
		b = append(b, 'm')
	}
	canonLen := len(b)
	if !nonDefault {
		canonLen = len(Reset)
	}
	mode := pickCanonicalMode(len(group), canonLen, nonDefault, canonicalReaches(current, target))
	switch mode {
	case canonModePlain:
		if nonDefault {
			return append(dst, b...), true
		}
		return append(dst, Reset...), true
	case canonModeWithReset:
		dst = append(dst, Reset...)
		return append(dst, b...), true
	default:
		return dst, false
	}
}

func pickCanonicalMode(groupLen, canonLen int, nonDefault, reaches bool) int {
	bestLen := groupLen
	mode := canonModeOriginal
	if reaches && canonLen < bestLen {
		bestLen = canonLen
		mode = canonModePlain
	}
	if nonDefault && len(Reset)+canonLen < bestLen {
		mode = canonModeWithReset
	}
	return mode
}

// shortestEquivalentRun returns the shortest provably-equivalent run string
// among group verbatim, canonical, and Reset+canonical (ties keep earlier).
func shortestEquivalentRun(group string, current, target *AnsiState) string {
	out, changed := appendShortestEquivalentRun(nil, group, current, target)
	if !changed {
		return group
	}
	return string(out)
}

// canonicalReaches reports whether target's canonical run reaches target from
// current. A non-default canonical run only sets attributes and colors (never
// clears anything): every boolean attribute it sets ORs into current, and every
// color it sets overwrites current's. So it reaches target exactly when current
// has no set boolean flag that target lacks and no set color target leaves unset.
// A default target emits Reset, which reaches default from every state.
func canonicalReaches(current, target *AnsiState) bool {
	if target.isDefaultSGR() {
		return true
	}
	return sgrStyleFlagsFit(current, target) && sgrEffectFlagsFit(current, target) &&
		(target.fgColor != "" || current.fgColor == "") &&
		(target.bgColor != "" || current.bgColor == "") &&
		(target.ulColor != "" || current.ulColor == "")
}

func sgrStyleFlagsFit(cur, tgt *AnsiState) bool {
	return (!cur.bold || tgt.bold) && (!cur.dim || tgt.dim) &&
		(!cur.italic || tgt.italic) && (!cur.underline || tgt.underline)
}

func sgrEffectFlagsFit(cur, tgt *AnsiState) bool {
	return (!cur.blink || tgt.blink) && (!cur.inverse || tgt.inverse) &&
		(!cur.hidden || tgt.hidden) && (!cur.strikethrough || tgt.strikethrough)
}

// walkSGRRun applies every SGR parameter of one maximal escape run to st,
// reporting whether a hard reset occurred and whether any unmodeled
// parameter was seen after the last hard reset.
func walkSGRRun(group string, st *AnsiState) (sawReset, poison bool) {
	for i := 0; i < len(group); {
		j := skipANSISequence(group, i)
		if j <= i || j > len(group) {
			break
		}
		if j >= i+3 && group[i] == escByte && group[i+1] == '[' {
			applySGRParams(group[i+2:j-1], st, &sawReset, &poison)
		}
		i = j
	}
	return sawReset, poison
}

// applySGRParams splits one CSI parameter string on ';' using a stack token
// array so common sequences allocate nothing, falling back to strings.Split
// for unusually long parameter lists (>64 tokens).
func applySGRParams(params string, st *AnsiState, sawReset, poison *bool) {
	if strings.Count(params, ";") >= 64 {
		applySGRTokens(strings.Split(params, ";"), st, sawReset, poison)
		return
	}
	var buf [65]string
	n := 0
	start := 0
	for idx := 0; idx <= len(params); idx++ {
		if idx == len(params) || params[idx] == ';' {
			buf[n] = params[start:idx]
			n++
			start = idx + 1
		}
	}
	applySGRTokens(buf[:n], st, sawReset, poison)
}

func applySGRTokens(toks []string, st *AnsiState, sawReset, poison *bool) {
	for t := 0; t < len(toks); t++ {
		hard, unknown := applySGRToken(st, toks, &t)
		if hard {
			*sawReset, *poison = true, false
		}
		if unknown {
			*poison = true
		}
	}
}

// applySGRToken applies token toks[*t] to st, consuming color sub-parameter
// tokens by advancing *t. It reports whether the token was a hard reset and
// whether it was unrecognized by the state model.
func applySGRToken(st *AnsiState, toks []string, t *int) (hardReset, unknown bool) {
	switch tok := toks[*t]; tok {
	case "":
		// ECMA-48: an empty parameter defaults to 0 (hard reset).
		*st = AnsiState{}
		return true, false
	case "38":
		st.fgColor = consumeColorTracked(st.fgColor, toks, t)
		return false, st.fgColor == ""
	case "48":
		st.bgColor = consumeColorTracked(st.bgColor, toks, t)
		return false, st.bgColor == ""
	case "58":
		// ISO 8613-6 underline color. Modeled like fg/bg so runs carrying it
		// stay fully tracked (no poison) and can still be elided/normalized.
		st.ulColor = consumeColorTracked(st.ulColor, toks, t)
		return false, st.ulColor == ""
	}
	if fn, known := sgrHandlers[toks[*t]]; known {
		fn(st)
		return toks[*t] == "0", false
	}
	// Unmodeled attribute (basic palette, colon forms, …): the real state
	// now diverges from the tracked one — persistently until a hard reset.
	return false, true
}

// consumeColorTracked is consumeColor with two hot-path optimizations:
// unchanged colors reuse cur's existing string header, and the joined token
// bytes are assembled on a stack buffer (0 allocs when unchanged).
func consumeColorTracked(cur string, parts []string, idx *int) string {
	a := *idx
	last, step := colorTokenSpan(parts, a)
	if step == 0 {
		return consumeColor(parts, idx)
	}
	var tmp [64]byte
	b := tmp[:0]
	for i := a; i <= last; i++ {
		if i > a {
			b = append(b, ';')
		}
		b = append(b, parts[i]...)
	}
	*idx = last
	if s := string(b); s == cur {
		return cur
	}
	return string(b)
}

func colorTokenSpan(parts []string, a int) (last, step int) {
	if a+1 >= len(parts) {
		return 0, 0
	}
	switch parts[a+1] {
	case "5":
		if a+2 < len(parts) {
			return a + 2, 2
		}
	case "2":
		if a+4 < len(parts) {
			return a + 4, 4
		}
	}
	return 0, 0
}

// isSGRSequence reports whether seq is an SGR escape ("\x1b[...m") with no
// private-parameter marker. Sequences like "\x1b[>4m" or "\x1b[?25l" are
// other CSI families and must never be treated as attribute changes.
func isSGRSequence[S byteSeq](seq S) bool {
	if len(seq) < 3 || seq[0] != escByte || seq[1] != '[' || seq[len(seq)-1] != 'm' {
		return false
	}
	for k := 2; k < len(seq)-1; k++ {
		c := seq[k]
		if c == '<' || c == '=' || c == '>' || c == '?' {
			return false
		}
	}
	return true
}
