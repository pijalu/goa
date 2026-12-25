// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package ansi

import (
	"strings"
	"testing"
)

// widthSpecialFragments covers representative runes of every grapheme-cluster
// break property plus ANSI escape forms, malformed UTF-8 and tabs. Pairing every
// printable ASCII byte with every entry exercises both boundaries around any
// candidate ASCII fast-skip run (Prepend, Extend, ZWJ, SpacingMark, RI, Hangul).
var widthSpecialFragments = []string{
	"", "é", "—", "→", "▏", "•", "π", "…", "’",
	"\u0600", "\u0601", "\u06dd", "\u070f", "\U000110bd", // Prepend
	"\x00", "\x07", "\x7f", "\x85", "\u2028", // Control-like
	"\r", "\n", "\t", "a\tb",
	"\u0301", "\ufe0f", "\ufe0e", "\u200c", // Extend / VS / ZWNJ
	"\u200d",                               // ZWJ
	"\u0903",                               // SpacingMark
	"\U0001f600", "\u2764", "\u2764\ufe0f", // ExtendedPictographic + emoji presentation
	"\U0001f1e6", "\U0001f1eb", "\U0001f1e6\U0001f1eb", // Regional indicators / flags
	"\u1100", "\u1112", "\u1161", "\u11a8", "\uac00", "\uac01", // Hangul L/V/T/LV/LVT
	"\u0903" + "a", "a\u0301", "e\u0301\u0300", "👨\u200d👩\u200d👧",
	"\x1b[31m", "\x1b[0m", "\x1b]8;;http://x\x07", "\x1b\\",
	"\x1b[", "\x1b", "\x1b[31", "\x1b]0;unterminated", "\x1b]0;bad\x1bx\x07",
	"\xff", "\xe2", "\xe2\x80", "x\xffy",
}

func TestWidth_NonASCIIEquivalenceASCIIBytePairs(t *testing.T) {
	for b := byte(0x20); b < 0x7f; b++ {
		a := string([]byte{b})
		for _, f := range widthSpecialFragments {
			for _, in := range []string{a + f, f + a, a + f + a} {
				if got, want := Width(in), widthReference(in); got != want {
					t.Fatalf("Width(%q) = %d, reference = %d", in, got, want)
				}
			}
		}
	}
}

func TestWidth_NonASCIIEquivalenceRandomized(t *testing.T) {
	fragments := append([]string{
		"a", " ", "  ", "0", "~", "xyz", " ab cd ", "\x1b[1;38;5;200m", "\x1b]0;t\x07",
	}, widthSpecialFragments...)
	seed := uint32(0x9e3779b9)
	next := func(n int) int {
		seed ^= seed << 13
		seed ^= seed >> 17
		seed ^= seed << 5
		return int(seed % uint32(n))
	}
	for i := 0; i < 12000; i++ {
		var sb strings.Builder
		for n := next(9); n > 0; n-- {
			sb.WriteString(fragments[next(len(fragments))])
		}
		in := sb.String()
		if got, want := Width(in), widthReference(in); got != want {
			t.Fatalf("case %d Width(%q) = %d, reference = %d", i, in, got, want)
		}
	}
}

func TestWidth_NonASCIIAllocBudget(t *testing.T) {
	styled := "\x1b[38;2;160;160;160m• The user asked about profiling — measure first and decide.\x1b[0m"
	if got := testing.AllocsPerRun(200, func() { Width(styled) }); got != 0 {
		t.Fatalf("Width(styled non-ascii row) allocs = %v, want 0", got)
	}
	plain := "• Plain non-ascii row — with an em dash and “quotes” but no escapes."
	if got := testing.AllocsPerRun(200, func() { Width(plain) }); got != 0 {
		t.Fatalf("Width(unescaped non-ascii row) allocs = %v, want 0", got)
	}
}

func TestWidth_RawBytesAndLongStringsMatchReference(t *testing.T) {
	seed := uint32(0xdeadbeef)
	next := func(n int) int {
		seed ^= seed << 13
		seed ^= seed >> 17
		seed ^= seed << 5
		return int(seed % uint32(n))
	}
	escs := []string{"\x1b[31m", "\x1b[0m", "\x1b]0;t\x07", "\x1b[", "\x1b"}
	for i := 0; i < 4000; i++ {
		buf := make([]byte, 0, 96)
		for n := next(30); n > 0; n-- {
			if next(5) == 0 {
				buf = append(buf, escs[next(len(escs))]...)
			} else {
				buf = append(buf, byte(next(256)))
			}
		}
		in := string(buf)
		if got, want := Width(in), widthReference(in); got != want {
			t.Fatalf("raw case %d Width(%q) = %d, reference = %d", i, in, got, want)
		}
	}
	// Exercise the >1024-byte fallback branch (including run lengths around the
	// scratch boundary and runs crossing 1024 bytes).
	for _, n := range []int{1023, 1024, 1025, 1500, 3000} {
		for _, longIn := range []string{
			strings.Repeat("a", n) + "—" + strings.Repeat("b", n/3),
			"\x1b[31m" + strings.Repeat("ab cd ", n/5) + "—" + "\x1b[0m",
			strings.Repeat("é", n/2) + "\t" + strings.Repeat(" ", 5) + "\x1b[",
		} {
			if got, want := Width(longIn), widthReference(longIn); got != want {
				t.Fatalf("long Width(len=%d) = %d, reference = %d", len(longIn), got, want)
			}
		}
	}
}
