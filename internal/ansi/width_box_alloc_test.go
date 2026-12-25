// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package ansi

import (
	"math/rand"
	"strings"
	"testing"
)

// boxHeavyRow mixes box-drawing, bullets, em-dashes, curly quotes, wide CJK,
// emoji and SGR escapes — the exact row content that bypasses asciiWidth on
// every frame of a real goa session.
const boxHeavyRow = "\x1b[38;5;244m─\x1b[0m▌ \x1b[1m•\x1b[0m item — “quoted” 日本語 👨‍👩‍👧\t✓ done"

func boxWidthCorpus() []string {
	return []string{
		boxHeavyRow,
		strings.Repeat("─", 120) + "│ header │" + strings.Repeat("─", 120),
		"\x1b[31m•\x1b[0m tab\tafter\tend — tail",
		"👨‍👩‍👧 family 🇫🇷 flag e\u0301 combining \x1b]8;;https://example.com\x07link\x1b]8;;\x1b\\ end",
		"\x1b broken esc \x1b[12; incomplete \x1b]unterminated osc \x1b[31m✓ ok",
		"line1\nline2\t─•—",
		"",
		"plain ascii row with only spaces and | dashes -",
		"\x1b[?2026h─✓•\x1b[?2026l",
	}
}

func TestWidth_BoxDrawingAndEscapeMixMatchesReference(t *testing.T) {
	for i, in := range boxWidthCorpus() {
		want := widthReference(in)
		if got := Width(in); got != want {
			t.Errorf("case %d Width(%q) = %d, reference = %d", i, in, got, want)
		}
	}
}

func TestWidth_BoxDrawingRandomizedReference(t *testing.T) {
	rng := rand.New(rand.NewSource(20261225))
	pieces := []string{
		"─", "│", "▌", "•", "—", "✓", "日", "é", "e\u0301", "👨‍👩‍👧", "🇫🇷", "\t",
		" ", "abc", "\x1b[31m", "\x1b[0m", "\x1b]0;t\x07", "\x1b", "\x1b[", "\n", "\x07",
	}
	for iter := 0; iter < 500; iter++ {
		n := 1 + rng.Intn(24)
		var sb strings.Builder
		for j := 0; j < n; j++ {
			sb.WriteString(pieces[rng.Intn(len(pieces))])
		}
		in := sb.String()
		if got, want := Width(in), widthReference(in); got != want {
			t.Fatalf("iter %d Width(%q) = %d, want %d", iter, in, got, want)
		}
	}
}

func TestWidth_NonASCIIAllocationBudget(t *testing.T) {
	cases := []struct {
		name string
		in   string
		max  float64
	}{
		{"plain box row", "▌ • item — “quoted” 日本語 ✓ done", 1},
		{"styled box row", boxHeavyRow, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := tc.in
			got := Width(in) // warm caches once
			if got == 0 {
				t.Fatalf("fixture row rendered width 0: %q", in)
			}
			allocs := testing.AllocsPerRun(500, func() {
				_ = Width(in)
			})
			if allocs > tc.max {
				t.Errorf("Width(%s) allocated %.1f objects/call, budget %.0f (regex Strip + Graphemes iterator avoided)", tc.name, allocs, tc.max)
			}
		})
	}
}

func BenchmarkWidth_BoxDrawingPlain(b *testing.B) {
	in := "▌ • item — “quoted” 日本語 ✓ done ───────────────"
	b.ReportAllocs()
	b.SetBytes(int64(len(in)))
	for i := 0; i < b.N; i++ {
		_ = Width(in)
	}
}

func BenchmarkWidth_BoxDrawingANSI(b *testing.B) {
	in := boxHeavyRow
	b.ReportAllocs()
	b.SetBytes(int64(len(in)))
	for i := 0; i < b.N; i++ {
		_ = Width(in)
	}
}
