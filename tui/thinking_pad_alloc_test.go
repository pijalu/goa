// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/ansi"
)

// refThinkingMarkdownLines is the pre-optimization per-line body of
// thinkingBlock.renderMarkdownContent's loop.
func refThinkingMarkdownLines(rendered []string, gutterPrefix string, width int) []string {
	var lines []string
	reset := ansi.Reset
	for _, mdLine := range rendered {
		if ansi.Strip(mdLine) == "" {
			lines = append(lines, padToWidth(gutterPrefix+reset, width))
			continue
		}
		lines = append(lines, padToWidth(gutterPrefix+mdLine+reset, width))
	}
	return lines
}

func TestThinkingMarkdownLinePackingMatchesReferenceAndAllocBudget(t *testing.T) {
	m := &thinkingBlock{text: "hello", expanded: true, textColor: "thinking_text", headerColor: "thinking_header"}
	gutterPrefix, cw := m.computeGutter(100)
	// Exercise packThinkingLines directly on fixed inputs for exact equivalence.
	rendered := []string{
		"",
		"\x1b[31m\x1b[0m",
		"plain short line",
		ansi.Fg("#ff0000") + "colored line" + ansi.Reset,
		strings.Repeat("wide ", 30),
		"   ",
	}
	got := packThinkingLines(rendered, gutterPrefix, 80)
	want := refThinkingMarkdownLines(rendered, gutterPrefix, 80)
	if len(got) != len(want) {
		t.Fatalf("packed %d lines, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d mismatch:\n got %q\nwant %q", i, got[i], want[i])
		}
	}

	allocs := testing.AllocsPerRun(50, func() {
		_ = packThinkingLines(rendered, gutterPrefix, 80)
	})
	refAllocs := testing.AllocsPerRun(50, func() {
		_ = refThinkingMarkdownLines(rendered, gutterPrefix, 80)
	})
	// One string allocation per output line (plus small fixed buffer growth).
	if allocs > float64(len(rendered))+3 {
		t.Fatalf("packThinkingLines allocated %.1f times (ref %.1f) for %d lines, want <= %d", allocs, refAllocs, len(rendered), len(rendered)+3)
	}

	big := make([]string, 60)
	for i := range big {
		big[i] = ansi.Fg("#a0a0a0") + "reasoning line with `code` and λ unicode text that wraps or fits" + ansi.Reset
	}
	gotBig := packThinkingLines(big, gutterPrefix, 80)
	wantBig := refThinkingMarkdownLines(big, gutterPrefix, 80)
	for i := range wantBig {
		if gotBig[i] != wantBig[i] {
			t.Fatalf("60-line case line %d mismatch:\n got %q\nwant %q", i, gotBig[i], wantBig[i])
		}
	}
	bigAllocs := testing.AllocsPerRun(50, func() {
		_ = packThinkingLines(big, gutterPrefix, 80)
	})
	if bigAllocs > float64(len(big))+4 {
		t.Fatalf("packThinkingLines(60 lines) allocated %.1f times, want <= %d", bigAllocs, len(big)+4)
	}
	_ = cw
}
