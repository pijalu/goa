// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package ansi

import (
	"bytes"
	"math/rand"
	"strings"
	"testing"
)

func TestStripAllocationBudgetAndReferenceEquivalence(t *testing.T) {
	styled := Fg("#d4a373") + "thinking through the next refactor step" + Reset
	allocs := testing.AllocsPerRun(100, func() {
		_ = Strip(styled)
	})
	if allocs > 1 {
		t.Fatalf("Strip on styled line allocated %.1f times, want <= 1", allocs)
	}

	seeds := []string{
		"",
		"plain",
		"\x1b[1mbold\x1b[0m",
		"\x1b]0;title\x07text",
		"\x1b]8;;https://x.test\x1b\\link\x1b]8;;\x1b\\",
		"\x1b]unterminated",
		"\x1b]bad\x1bXstill",
		"\x1b[?25l\x1b[2K\x1b[1;1H",
		"\x1b[\x1b[31m",
		"\x1b[999999999999999999999999",
		"\x1b[12;??;;m",
		"\x1b",
		"\x1b]a\x1b",
		"\x1b]a\x1b\\\x1b]b\x07",
		"\x1b]a\x1b\\]b\x07",
		"\x1bO P",
		"\x1bx",
		"a\x1b\x1b[31mb",
	}
	rng := rand.New(rand.NewSource(99))
	pieces := []string{"a", " ", "\x1b", "[", "]", "\\", "\x07", "0", ";", "?", "m", "K", "~", " ", "/", "@", "~"}
	inputs := append([]string(nil), seeds...)
	for i := 0; i < 4000; i++ {
		var sb strings.Builder
		n := 1 + rng.Intn(14)
		for j := 0; j < n; j++ {
			sb.WriteString(pieces[rng.Intn(len(pieces))])
		}
		inputs = append(inputs, sb.String())
	}
	for i, s := range inputs {
		want := ansiRe.ReplaceAllString(s, "")
		got := Strip(s)
		if got != want {
			t.Fatalf("case %d input %q: Strip = %q, regexp = %q", i, s, got, want)
		}
	}
}

func TestFindNextUnescapedAllocationBudget(t *testing.T) {
	s := "\x1b[1mHello \x1b[0m world [link](https://example.com)"
	allocs := testing.AllocsPerRun(100, func() {
		_ = FindNextUnescaped(s, "[", 0)
	})
	if allocs > 0 {
		t.Fatalf("FindNextUnescaped allocated %.1f times, want 0", allocs)
	}
}

func TestHasPlainTextMatchesStripAndAllocatesNothing(t *testing.T) {
	fragments := []string{"a", " ", "\x1b[31m", "\x1b[0m", "\x1b]0;t\x07", "\x1b[", "\x1b", "\x07", "\x1b]8;;u\x1b\\"}
	seed := uint32(777)
	next := func(n int) int {
		seed = seed*1664525 + 1013904223
		return int((seed >> 16) % uint32(n))
	}
	for i := 0; i < 3000; i++ {
		var sb strings.Builder
		for n := next(6); n > 0; n-- {
			sb.WriteString(fragments[next(len(fragments))])
		}
		s := sb.String()
		if got, want := HasPlainText(s), Strip(s) != ""; got != want {
			t.Fatalf("HasPlainText(%q) = %v, want %v", s, got, want)
		}
	}
	styled := "\x1b[31m\x1b[0m"
	var plainOnly bool
	if got := testing.AllocsPerRun(200, func() { plainOnly = HasPlainText(styled) }); got != 0 {
		t.Fatalf("HasPlainText allocs = %.1f, want 0", got)
	}
	if plainOnly {
		t.Errorf("HasPlainText(%q) = true, want false for pure SGR escapes", styled)
	}
}

func findNextUnescapedByteRef(text, target string, start int) int {
	if start < 0 || start >= len(text) {
		return -1
	}
	buf := []byte(text)
	targetBytes := []byte(target)
	for i := start; i < len(buf); {
		if buf[i] == 0x1b {
			i = skipANSISequence(buf, i)
			continue
		}
		if bytes.HasPrefix(buf[i:], targetBytes) {
			return i
		}
		i++
	}
	return -1
}

func TestFindNextUnescapedMatchesByteReference(t *testing.T) {
	inputs := []string{
		"", "hello [world]", "\x1b[1m[link]\x1b[0m", "\x1b]8;;url\x07[link]\x1b]8;;\x07",
		"\x1b]unterminated [x", "\x1b", "\x1bO[P", "\x1bx[y", "abc[[d]]", "\x1b[38;2;1;2;3m[",
	}
	for _, s := range inputs {
		for _, target := range []string{"[", "]", ")", "", "[["} {
			for _, start := range []int{-1, 0, 2, len(s), len(s) + 1} {
				got := FindNextUnescaped(s, target, start)
				want := findNextUnescapedByteRef(s, target, start)
				if got != want {
					t.Fatalf("FindNextUnescaped(%q, %q, %d) = %d, want %d", s, target, start, got, want)
				}
			}
		}
	}
}
