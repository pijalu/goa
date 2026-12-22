// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/ansi"
)

type compactRowCase struct {
	name          string
	label         string
	desc          string
	compact       string
	width         int
	wantText      string // expected right-aligned hint text (ignored when wantLabelOnly)
	wantLabelOnly bool
}

func TestLayoutItemRow_CompactDescriptionFitLadder(t *testing.T) {
	for _, tt := range compactRowCases() {
		t.Run(tt.name, func(t *testing.T) {
			assertCompactRowCase(t, tt)
		})
	}
	t.Run("Selector.Render clamps box at 120 and uses compact", assertRenderClampsBoxAt120UsesCompact)
}

func compactRowCases() []compactRowCase {
	const label = "  model-x" // 9 visible columns
	return []compactRowCase{
		{
			name:     "full fits right-aligned without ellipsis",
			label:    label,
			desc:     "tool_elision (inherit)",
			compact:  "tool_elision",
			width:    60,
			wantText: "tool_elision (inherit)",
		},
		{
			name:     "full overflows compact fits renders exact compact without ellipsis",
			label:    label,
			desc:     "tool_elision (inherit)", // 22 cols > avail 19
			compact:  "tool_elision",           // 12 cols <= avail 19
			width:    30,
			wantText: "tool_elision",
		},
		{
			name:     "neither fits renders value-first prefix of compact with ellipsis",
			label:    label,
			desc:     "full details far too long for the row budget",
			compact:  "compact-value-that-also-overflows",
			width:    30, // avail = 30 - 9 - 2 = 19
			wantText: "compact-value-that…",
		},
		{
			name:     "empty compact keeps legacy description truncation",
			label:    label,
			desc:     "opencode-go provider 1M context",
			compact:  "",
			width:    30, // avail = 19
			wantText: "opencode-go provid…",
		},
		{
			name:          "avail below selectorDescMinWidth omits compact even when compact fits",
			label:         label,
			desc:          "on (inherit)",
			compact:       "on", // 2 cols fits avail 9 easily, still omitted below min width
			width:         20,   // avail = 9 < selectorDescMinWidth (12)
			wantLabelOnly: true,
		},
		{
			name:     "avail equal to selectorDescMinWidth draws exact-fitting compact",
			label:    label,
			desc:     "tool_elision (inherit)",
			compact:  "tool_elision", // 12 cols == avail 12
			width:    23,             // 23 - 9 - 2 = 12
			wantText: "tool_elision",
		},
		{
			name:          "empty full description omits compact per label-only guard",
			label:         label,
			desc:          "",
			compact:       "tool_elision",
			width:         40,
			wantLabelOnly: true,
		},
		{
			name:          "narrower than label truncates label to box width",
			label:         label,
			desc:          "tool_elision (inherit)",
			compact:       "on",
			width:         8,
			wantLabelOnly: true,
		},
	}
}

func assertCompactRowCase(t *testing.T, tt compactRowCase) {
	t.Helper()
	c := (&Selector{}).getColors()
	line := layoutItemRow(c, tt.label, tt.desc, tt.compact, tt.width)
	plain := ansi.Strip(line)
	if tt.wantLabelOnly {
		want := truncateToWidth(tt.label, tt.width, ellipsisGlyph)
		if plain != want {
			t.Errorf("label-only row = %q, want %q", plain, want)
		}
		return
	}
	assertRightAlignedRow(t, line, tt.label, tt.width, tt.wantText)
}

func assertRightAlignedRow(t *testing.T, line, label string, width int, wantText string) {
	t.Helper()
	plain := ansi.Strip(line)
	want := label + strings.Repeat(" ", width-visibleWidth(label)-visibleWidth(wantText)) + wantText
	if plain != want {
		t.Errorf("row plain text =\n  %q\nwant:\n  %q", plain, want)
	}
	if vw := visibleWidth(line); vw != width {
		t.Errorf("row visible width = %d, want %d: %q", vw, width, plain)
	}
	if !strings.HasSuffix(plain, wantText) {
		t.Errorf("expected hint %q flush with right edge: %q", wantText, plain)
	}
	if !strings.Contains(wantText, ellipsisGlyph) && strings.Contains(plain, ellipsisGlyph) {
		t.Errorf("unexpected ellipsis when hint fits whole: %q", plain)
	}
}

func assertRenderClampsBoxAt120UsesCompact(t *testing.T) {
	result := make(chan string, 1)
	s := NewSelector("Pick:", []SelectorItem{{
		Value:              "a",
		Label:              "flash",
		Description:        strings.Repeat("full catalog detail ", 8), // 152 cols > avail at 120
		CompactDescription: "tool_elision",
	}}, "", result)

	rowWide := findSelectorRow(t, s.Render(200), "flash")
	rowMax := findSelectorRow(t, s.Render(selectorMaxWidth), "flash")
	if vw := visibleWidth(rowWide); vw != selectorMaxWidth {
		t.Errorf("Render(200) item row width = %d, want selectorMaxWidth %d", vw, selectorMaxWidth)
	}
	if rowWide != rowMax {
		t.Errorf("Render(200) row differs from Render(120) row:\n  %q\n  %q", ansi.Strip(rowWide), ansi.Strip(rowMax))
	}
	if plain := ansi.Strip(rowWide); !strings.HasSuffix(plain, "tool_elision") || strings.Contains(plain, ellipsisGlyph) {
		t.Errorf("clamped row must end with full compact hint and no ellipsis: %q", plain)
	}
}

func TestSelector_CompactDescriptionSanitizedAndAnimationSafe(t *testing.T) {
	t.Run("sanitized through NewSelector SetItems and UpdateItems", assertCompactDescriptionSanitized)
	t.Run("selected animated item renders frame never compact", assertCompactDescriptionAnimationSafe)
}

func assertCompactDescriptionSanitized(t *testing.T) {
	cases := []struct {
		name  string
		build func(items []SelectorItem) *Selector
	}{
		{
			name: "NewSelector",
			build: func(items []SelectorItem) *Selector {
				return NewSelector("Test", items, "b", make(chan string, 1))
			},
		},
		{
			name: "SetItems",
			build: func(items []SelectorItem) *Selector {
				s := NewSelector("Test", nil, "b", make(chan string, 1))
				s.SetItems(items)
				return s
			},
		},
		{
			name: "UpdateItems",
			build: func(items []SelectorItem) *Selector {
				s := NewSelector("Test", []SelectorItem{{Value: "b", Label: "beta"}}, "b", make(chan string, 1))
				s.UpdateItems(items)
				return s
			},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			assertCompactSanitizedFor(t, tt.build)
		})
	}
}

func assertCompactSanitizedFor(t *testing.T, build func([]SelectorItem) *Selector) {
	t.Helper()
	rawCompact := "comp\nact\tval\rx"
	wantCompact := "comp act val x"
	items := []SelectorItem{{
		Value:              "b",
		Label:              "beta",
		Description:        strings.Repeat("full detail ", 8), // overflows narrow box, forces compact fallback
		CompactDescription: rawCompact,
	}}
	s := build(items)
	defer s.stopAnimation()

	got := s.Items()
	if len(got) != 1 || got[0].CompactDescription != wantCompact {
		t.Fatalf("stored CompactDescription = %q, want %q", got[0].CompactDescription, wantCompact)
	}
	if items[0].CompactDescription != rawCompact {
		t.Errorf("caller's input slice was mutated: %q", items[0].CompactDescription)
	}

	row := findSelectorRow(t, s.Render(60), "beta")
	if strings.ContainsAny(row, "\n\r\t") {
		t.Errorf("rendered row contains raw line break or tab: %q", row)
	}
	if plain := ansi.Strip(row); !strings.HasSuffix(plain, wantCompact) {
		t.Errorf("rendered row should end with sanitized compact %q: %q", wantCompact, plain)
	}
}

type animFrameCase struct {
	name      string
	frames    []string
	wantRight string
	nextFrame string
}

func assertCompactDescriptionAnimationSafe(t *testing.T) {
	cases := []animFrameCase{
		{
			name:      "long frame exceeding budget is truncated not replaced by compact",
			frames:    []string{"FRAME-0123456789-ABCDEFGHIJ-LONG-FRAME"},
			wantRight: "FRAME-0123456789-ABCDEFGHIJ…",
		},
		{
			name:      "short frame fits and advances normally",
			frames:    []string{"SPIN-A", "SPIN-B"},
			wantRight: "SPIN-A",
			nextFrame: "SPIN-B",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			assertAnimatedItemKeepsFrame(t, tt)
		})
	}
}

func assertAnimatedItemKeepsFrame(t *testing.T, tt animFrameCase) {
	t.Helper()
	const compact = "COMPACT-HINT"
	const width = 40 // label "› animated" lw=10 -> avail = 28 >= len(compact)
	s := NewSelector("Test", []SelectorItem{{
		Value:              "anim",
		Label:              "animated",
		Description:        strings.Repeat("full detail ", 8),
		CompactDescription: compact,
		AnimationFrames:    tt.frames,
	}}, "", make(chan string, 1))
	defer s.stopAnimation()
	s.selected = 0

	// Control precondition: without active animation this row DOES fall back
	// to CompactDescription, so the test exercises the real override.
	assertRowSuffix(t, s.Render(width), compact)

	s.startAnimationForSelection()
	if len(s.animFrames) == 0 {
		t.Fatal("animation frames not active on selected item")
	}

	assertRowSuffix(t, s.Render(width), tt.wantRight)
	assertNoCompactAndWidth(t, findSelectorRow(t, s.Render(width), "animated"), compact, tt.wantRight, width)

	if tt.nextFrame != "" {
		s.advanceAnimFrame()
		assertRowSuffix(t, s.Render(width), tt.nextFrame)
		assertNoCompactAndWidth(t, findSelectorRow(t, s.Render(width), "animated"), compact, tt.nextFrame, width)
	}
}

func assertRowSuffix(t *testing.T, lines []string, wantSuffix string) {
	t.Helper()
	plain := ansi.Strip(findSelectorRow(t, lines, "animated"))
	if !strings.HasSuffix(plain, wantSuffix) {
		t.Errorf("row should end with %q: %q", wantSuffix, plain)
	}
}

func assertNoCompactAndWidth(t *testing.T, row, compact, wantRight string, width int) {
	t.Helper()
	plain := ansi.Strip(row)
	if strings.Contains(plain, compact) {
		t.Errorf("animated row must never render CompactDescription: %q", plain)
	}
	if vw := visibleWidth(row); vw != width {
		t.Errorf("animated row width = %d, want %d (wantRight %q): %q", vw, width, wantRight, plain)
	}
}
