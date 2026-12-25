// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package ansi

import (
	"math/rand"
	"strings"
	"testing"
)

func TestWidthBytesMatchesWidthOnCorpusAndLengths(t *testing.T) {
	seeds := []string{
		"",
		"plain ascii row with spaces",
		"\x1b[38;5;242m\x1b[3m thought \x1b[0m tail",
		"日本語のテキスト with `code` and **bold**",
		"e\u0301 combining vs é precomposed",
		"👍🏽 👨‍👩‍👧‍👦 🇺🇸🏳️‍🌈 flags and zwj",
		"\tindented\tcolumn\ttext\tend",
		"\x1b]8;;https://example.com\x07link\x1b]8;;\x07 after",
		"partial \x1b[31 unclosed escape and \x1b[?25h private",
		string([]byte{0xff, 0xfe, 'a', 0x1b, '[', '3', '1', 'm', 0xc3, 0x28}),
	}
	rng := rand.New(rand.NewSource(99))
	alphabet := []string{"a", "Z", " ", "\t", "\n", "\r", "\x1b", "[", "m", ";", "38", "2", "0", "é", "\u0301", "日", "👍", "\u200d", "\ufffd", "\x07", "\x1b[38;2;10;20;30m", "\x1b]8;;u\x07"}
	for i := 0; i < 6000; i++ {
		var sb strings.Builder
		n := rng.Intn(40)
		for j := 0; j < n; j++ {
			sb.WriteString(alphabet[rng.Intn(len(alphabet))])
		}
		seeds = append(seeds, sb.String())
	}
	for _, base := range []string{"ascii plain text row ", "\x1b[38;5;123mstyled 日本語 ", "é\u0301👍🏽", "\x1b]8;;http://x\x07link"} {
		for _, target := range []int{1022, 1023, 1024, 1025, 1026, 1500, 3000} {
			s := strings.Repeat(base, target/len(base)+2)[:target]
			seeds = append(seeds, s)
		}
	}
	for i, s := range seeds {
		want := Width(s)
		if got := WidthBytes([]byte(s)); got != want {
			t.Fatalf("case %d %q: WidthBytes = %d, Width = %d", i, s, got, want)
		}
	}
	if got := WidthBytes(nil); got != 0 {
		t.Fatalf("WidthBytes(nil) = %d, want 0", got)
	}
}

func TestWidthBytesAllocationBudget(t *testing.T) {
	shortStyled := []byte("\x1b[38;5;242m\x1b[3m  thought line with unicode ✓ λ 日本 \x1b[0m")
	longStyled := []byte("\x1b[38;5;242m" + strings.Repeat("long line with 日本語 and ✓ marks ", 60) + "\x1b[0m")
	for name, b := range map[string][]byte{"short": shortStyled, "long": longStyled} {
		allocs := testing.AllocsPerRun(200, func() {
			_ = WidthBytes(b)
		})
		limit := 0.0
		if len(b) > 1024 {
			limit = 2
		}
		if allocs > limit {
			t.Errorf("WidthBytes(%s, len=%d) allocs = %.2f, want <= %.0f", name, len(b), allocs, limit)
		}
	}
}
