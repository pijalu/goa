// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package ansi

import (
	"strings"
)

// AnsiState tracks active ANSI attributes (colors, bold, italic, hyperlinks)
// across wrapped lines. Tracks active ANSI codes across wrapped lines.
type AnsiState struct {
	bold, dim, italic, underline, blink, inverse, hidden, strikethrough bool
	fgColor, bgColor                                                    string // e.g. "38;5;196" or "48;2;255;0;0"
	ulColor                                                             string // underline color, e.g. "58;2;10;20;30" (ISO 8613-6 SGR 58)
	hyperlinkURL                                                        string
}

// Process updates state from a single ANSI escape sequence.
func (a *AnsiState) Process(seq string) {
	if !strings.HasPrefix(seq, "\x1b[") || !strings.HasSuffix(seq, "m") {
		if strings.HasPrefix(seq, "\x1b]8;") {
			a.processHyperlink(seq)
		}
		return
	}
	params := seq[2 : len(seq)-1]
	if params == "" {
		a.reset()
		return
	}
	for pos := 0; pos < len(params); {
		fEnd, nextStart := nextSGRField(params, pos)
		field := params[pos:fEnd]
		// Color codes (38/48/58) need additional parameter consumption.
		// 58 is the ISO 8613-6 underline color; it does not toggle underlining.
		switch field {
		case "38":
			a.fgColor, pos = consumeColorField(params, pos, nextStart)
		case "48":
			a.bgColor, pos = consumeColorField(params, pos, nextStart)
		case "58":
			a.ulColor, pos = consumeColorField(params, pos, nextStart)
		default:
			if fn, ok := sgrHandlers[field]; ok {
				fn(a)
			}
			pos = nextStart
		}
	}
}

// nextSGRField returns the end of the ';'-separated field starting at start
// plus the start offset of the following field (len(s)+1 when at the last).
func nextSGRField(s string, start int) (fieldEnd, nextStart int) {
	if i := strings.IndexByte(s[start:], ';'); i >= 0 {
		return start + i, start + i + 1
	}
	return len(s), len(s) + 1
}

// consumeColorField consumes a 38/48/58 color specification starting at
// fStart, with nextStart pointing at the sub-mode field. It returns a
// substring of s (no string concat allocation) and the offset of the next
// unconsumed field, matching consumeColor's exact advance rules.
func consumeColorField(s string, fStart, nextStart int) (string, int) {
	if nextStart >= len(s) {
		return "", nextStart
	}
	subEnd, afterSub := nextSGRField(s, nextStart)
	var extra int
	switch s[nextStart:subEnd] {
	case "5":
		extra = 1
	case "2":
		extra = 3
	default:
		return "", nextStart
	}
	pos := afterSub
	lastEnd := subEnd
	for k := 0; k < extra; k++ {
		if pos > len(s) {
			return "", nextStart
		}
		lastEnd, pos = nextSGRField(s, pos)
	}
	if pos > len(s) {
		pos = len(s)
	}
	return s[fStart:lastEnd], pos
}

// sgrHandlers maps SGR parameter codes to state mutations.
var sgrHandlers = map[string]func(*AnsiState){
	"0":  func(a *AnsiState) { a.reset() },
	"1":  func(a *AnsiState) { a.bold = true },
	"2":  func(a *AnsiState) { a.dim = true },
	"3":  func(a *AnsiState) { a.italic = true },
	"4":  func(a *AnsiState) { a.underline = true },
	"5":  func(a *AnsiState) { a.blink = true },
	"7":  func(a *AnsiState) { a.inverse = true },
	"8":  func(a *AnsiState) { a.hidden = true },
	"9":  func(a *AnsiState) { a.strikethrough = true },
	"21": func(a *AnsiState) { a.bold = false; a.dim = false },
	"22": func(a *AnsiState) { a.bold = false; a.dim = false },
	"23": func(a *AnsiState) { a.italic = false },
	"24": func(a *AnsiState) { a.underline = false },
	"25": func(a *AnsiState) { a.blink = false },
	"27": func(a *AnsiState) { a.inverse = false },
	"28": func(a *AnsiState) { a.hidden = false },
	"29": func(a *AnsiState) { a.strikethrough = false },
	"39": func(a *AnsiState) { a.fgColor = "" },
	"49": func(a *AnsiState) { a.bgColor = "" },
	"59": func(a *AnsiState) { a.ulColor = "" }, // default underline color
}

// processHyperlink handles OSC 8 hyperlink sequences.
// Format: ESC ] 8 ; params ; url BEL or ESC ] 8 ; params ; url ST
func (a *AnsiState) processHyperlink(seq string) {
	// Strip OSC prefix \x1b]8; and suffix \x07 or \x1b\\
	inner := seq[4:]
	if strings.HasSuffix(inner, "\x07") {
		inner = inner[:len(inner)-1]
	} else if strings.HasSuffix(inner, "\x1b\\") {
		inner = inner[:len(inner)-2]
	}
	// Split on first semicolon: params;url
	if idx := strings.IndexByte(inner, ';'); idx >= 0 {
		a.hyperlinkURL = inner[idx+1:]
	} else {
		// \x1b]8;;\x07 — close hyperlink
		a.hyperlinkURL = ""
	}
}

// GetActiveCodes returns the ANSI escape sequence to restore the current state.
func (a *AnsiState) GetActiveCodes() string {
	var scratch [192]byte
	b := append(scratch[:0], CSI...)
	b = a.appendSGRParamsBytes(b)
	if len(b) > len(CSI) {
		b = append(b, 'm')
	} else {
		b = b[:0]
	}
	if a.hyperlinkURL == "" {
		return string(b)
	}
	return "\x1b]8;;" + a.hyperlinkURL + "\x07" + string(b)
}

// GetLineEndReset returns the reset code for attributes that bleed across lines
// (underline and hyperlink should be reset at line endings).
func (a *AnsiState) GetLineEndReset() string {
	// Underline and hyperlink need explicit reset at line ends
	switch {
	case a.underline && a.hyperlinkURL != "":
		return "\x1b[24m\x1b]8;;\x07"
	case a.underline:
		return "\x1b[24m"
	case a.hyperlinkURL != "":
		return "\x1b]8;;\x07"
	default:
		return ""
	}
}

func (a *AnsiState) reset() {
	a.bold = false
	a.dim = false
	a.italic = false
	a.underline = false
	a.blink = false
	a.inverse = false
	a.hidden = false
	a.strikethrough = false
	a.fgColor = ""
	a.bgColor = ""
	a.ulColor = ""
	a.hyperlinkURL = ""
}

// consumeColor reads a color specification starting from parts[idx].
// Supports 38;5;N (256 color) and 38;2;R;G;B (true color).
// Updates idx to point to the last consumed part.
func consumeColor(parts []string, idx *int) string {
	if *idx+1 >= len(parts) {
		return ""
	}
	sub := parts[*idx+1]
	switch sub {
	case "5":
		// 38;5;N or 48;5;N
		if *idx+2 < len(parts) {
			result := parts[*idx] + ";5;" + parts[*idx+2]
			*idx += 2
			return result
		}
	case "2":
		// 38;2;R;G;B or 48;2;R;G;B
		if *idx+4 < len(parts) {
			result := parts[*idx] + ";2;" + parts[*idx+2] + ";" + parts[*idx+3] + ";" + parts[*idx+4]
			*idx += 4
			return result
		}
	}
	return ""
}

// EqualSGR reports whether two states describe identical SGR attributes.
// Hyperlink URL is excluded: OSC 8 state never participates in SGR elision
// decisions because it does not affect character attributes.
func (a *AnsiState) EqualSGR(b *AnsiState) bool {
	return a.bold == b.bold && a.dim == b.dim && a.italic == b.italic &&
		a.underline == b.underline && a.blink == b.blink && a.inverse == b.inverse &&
		a.hidden == b.hidden && a.strikethrough == b.strikethrough &&
		a.fgColor == b.fgColor && a.bgColor == b.bgColor && a.ulColor == b.ulColor
}

// isDefaultSGR reports whether no SGR attribute is set.
func (a *AnsiState) isDefaultSGR() bool {
	return !a.bold && !a.dim && !a.italic && !a.underline && !a.blink &&
		!a.inverse && !a.hidden && !a.strikethrough &&
		a.fgColor == "" && a.bgColor == "" && a.ulColor == ""
}

// sgrSequence returns one canonical SGR run restoring the state's attributes
// from default: attributes in ascending code order, then fg, then bg, then
// underline color.
// Hyperlink state is not represented (see EqualSGR). A default state yields
// Reset — the canonical way to reach no-attributes.
func (a *AnsiState) sgrSequence() string {
	var scratch [160]byte
	b := append(scratch[:0], CSI...)
	b = a.appendSGRParamsBytes(b)
	if len(b) == len(CSI) {
		return Reset
	}
	b = append(b, 'm')
	return string(b)
}

// appendSGRParamsBytes appends canonical SGR parameters (no separators at
// ends) onto b without allocating intermediate part slices.
func (a *AnsiState) appendSGRParamsBytes(b []byte) []byte {
	for _, flag := range a.attrFlagList() {
		if flag.on {
			b = appendSGRParamBytes(b, flag.code)
		}
	}
	if a.fgColor != "" {
		b = appendSGRParamBytes(b, a.fgColor)
	}
	if a.bgColor != "" {
		b = appendSGRParamBytes(b, a.bgColor)
	}
	if a.ulColor != "" {
		b = appendSGRParamBytes(b, a.ulColor)
	}
	return b
}

type sgrAttrFlag struct {
	on   bool
	code string
}

func (a *AnsiState) attrFlagList() [8]sgrAttrFlag {
	return [8]sgrAttrFlag{
		{a.bold, "1"}, {a.dim, "2"}, {a.italic, "3"}, {a.underline, "4"},
		{a.blink, "5"}, {a.inverse, "7"}, {a.hidden, "8"}, {a.strikethrough, "9"},
	}
}

func appendSGRParamBytes(b []byte, part string) []byte {
	if len(b) > len(CSI) {
		b = append(b, ';')
	}
	return append(b, part...)
}
