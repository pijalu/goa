// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/ansi"
)

func orchRowTestSpinnerGlyph() string {
	if f := CurrentSpinnerFrame(); f != "" {
		return f
	}
	return "⟳"
}

func orchRowTestFixture() ([]OrchestrationRow, []string) {
	rows := []OrchestrationRow{
		{Label: "Orchestrator:", Stats: "↑118.2K ↓3.9K", Provider: "kimi-code", Model: "k3-1-pro", Thinking: "xhigh", Quota: "[42%|18%]", Busy: true, Active: true},
		{Label: "Executor:", Provider: "opencode-go", Model: "deepseek-v4-1-flash", Thinking: "xhigh", Quota: "[15%]", Busy: false, Active: false},
	}
	rights := []string{
		"(kimi-code) k3-1-pro • xhigh [42%|18%]",
		"(opencode-go) deepseek-v4-1-flash • xhigh [15%]",
	}
	return rows, rights
}

func assertOrchFooterWidths(t *testing.T, lines []string, wantCount, width int) {
	t.Helper()
	if len(lines) != wantCount {
		t.Fatalf("footer rendered %d lines, want %d: %q", len(lines), wantCount, lines)
	}
	for i, line := range lines {
		if ansi.Width(line) != width {
			t.Errorf("line %d width = %d, want %d: %q", i, ansi.Width(line), width, ansi.Strip(line))
		}
	}
}

func assertOrchBusyRoleLine(t *testing.T, line, glyph, right string, wantStats bool) {
	t.Helper()
	s := ansi.Strip(line)
	prefix := glyph + " Orchestrator:"
	if !strings.HasPrefix(s, prefix) {
		t.Errorf("busy role row must start with spinner immediately left of label %q, got %q", prefix, s)
	}
	if wantStats && !strings.Contains(s, "↑118.2K ↓3.9K") {
		t.Errorf("busy role row missing stats: %q", s)
	}
	if !wantStats && strings.Contains(s, "↑") {
		t.Errorf("narrow role row should have dropped left stats to preserve right quota: %q", s)
	}
	if strings.Contains(s, " - ") {
		t.Errorf("role row contains stray ' - ' separator: %q", s)
	}
	if strings.Contains(s, glyph+" k3-1-pro") {
		t.Errorf("spinner must not sit next to model: %q", s)
	}
	if !strings.HasSuffix(s, right) {
		t.Errorf("right side must be flush-right %q, got %q", right, s)
	}
}

func assertOrchIdleRoleLine(t *testing.T, line, glyph, right string) {
	t.Helper()
	s := ansi.Strip(line)
	if strings.Contains(s, glyph) {
		t.Errorf("idle role row must not contain work spinner %q: %q", glyph, s)
	}
	if !strings.HasPrefix(s, strings.Repeat(" ", orchRolePrefixWidth())+"Executor:") {
		t.Errorf("idle role row must use aligned spinner-width label indent, got %q", s)
	}
	if strings.Contains(s, " - ") {
		t.Errorf("idle role row contains stray ' - ': %q", s)
	}
	if !strings.HasSuffix(s, right) {
		t.Errorf("idle role row right side must be flush-right %q, got %q", right, s)
	}
}

func checkOrchFooterAtWidth(t *testing.T, width int, rows []OrchestrationRow, rights []string) {
	t.Helper()
	f := NewFooter()
	f.SetData(FooterData{
		Workdir:   "/srv/work",
		GitBranch: "feat/orchestration",
		Mode:      "yolo",
		Profile:   "coding",
		Stats:     "idle-main-stats",
	})
	f.SetOrchestrationRows(rows)
	lines := f.Render(width)
	assertOrchFooterWidths(t, lines, 3, width)

	line1 := ansi.Strip(lines[0])
	for _, want := range []string{"/srv/work", "feat/orchestration", "YOLO"} {
		if !strings.Contains(line1, want) {
			t.Errorf("width %d line 1 missing %q: %q", width, want, line1)
		}
	}
	if strings.Contains(line1, "idle-main-stats") {
		t.Errorf("main stats leaked into orchestration line 1: %q", line1)
	}

	glyph := orchRowTestSpinnerGlyph()
	assertOrchBusyRoleLine(t, lines[1], glyph, rights[0], width >= 80)
	assertOrchIdleRoleLine(t, lines[2], glyph, rights[1])
	s1, s2 := ansi.Strip(lines[1]), ansi.Strip(lines[2])
	if visualColOf(s1, "Orchestrator:") != visualColOf(s2, "Executor:") {
		t.Errorf("busy and idle role labels not aligned: %q vs %q", s1, s2)
	}
}

func visualColOf(s, substr string) int {
	idx := strings.Index(s, substr)
	if idx < 0 {
		return -1
	}
	return ansi.Width(s[:idx])
}

func TestFooter_OrchestrationRowsLayoutAtFullWidth(t *testing.T) {
	rows, rights := orchRowTestFixture()
	for _, width := range []int{60, 80, 120, 153, 200} {
		t.Run(fmt.Sprintf("width=%d", width), func(t *testing.T) {
			checkOrchFooterAtWidth(t, width, rows, rights)
		})
	}
}

func checkOrchRowsSurvivePartialSetData(t *testing.T, f *Footer, rows []OrchestrationRow) {
	t.Helper()
	rows[0].Label = "MUTATED"
	f.SetData(FooterData{Stats: "tick-stats", Mode: "plan"})
	f.SetData(FooterData{OrchestrationStats: ""})
	if !f.OrchestrationActive() {
		t.Fatal("OrchestrationActive false after partial SetData updates")
	}
	lines := f.Render(100)
	if len(lines) != 3 {
		t.Fatalf("partial SetData wiped orchestration rows: %d lines", len(lines))
	}
	s := ansi.Strip(lines[1])
	if strings.Contains(s, "MUTATED") {
		t.Errorf("SetOrchestrationRows aliased caller slice: %q", s)
	}
	if !strings.Contains(s, "Orchestrator:") {
		t.Errorf("row label lost across SetData: %q", s)
	}
	if !strings.Contains(ansi.Strip(lines[0]), "PLAN") {
		t.Errorf("SetData mode update not reflected on orchestration line 1: %q", ansi.Strip(lines[0]))
	}
}

func checkOrchRowsClearRestoresChrome(t *testing.T, f *Footer) {
	t.Helper()
	f.SetOrchestrationRows(nil)
	if f.OrchestrationActive() {
		t.Fatal("OrchestrationActive still true after SetOrchestrationRows(nil)")
	}
	lines := f.Render(100)
	if len(lines) != 2 {
		t.Fatalf("expected 2 chrome lines after clearing rows, got %d: %q", len(lines), lines)
	}
	joined := ansi.Strip(strings.Join(lines, "\n"))
	if strings.Contains(joined, "Orchestrator") || strings.Contains(joined, "Executor") {
		t.Errorf("cleared role labels still rendered: %q", joined)
	}
}

func TestFooter_OrchestrationRowsPreservationAndClear(t *testing.T) {
	rows, _ := orchRowTestFixture()
	f := NewFooter()
	f.SetData(FooterData{Workdir: "/srv/work", Mode: "yolo", Profile: "coding"})
	f.SetOrchestrationRows(rows)
	checkOrchRowsSurvivePartialSetData(t, f, rows)
	checkOrchRowsClearRestoresChrome(t, f)

	// Empty non-nil slice also clears via SetOrchestrationRows.
	f.SetOrchestrationRows([]OrchestrationRow{{Label: "One:"}})
	f.SetOrchestrationRows([]OrchestrationRow{})
	if f.OrchestrationActive() || len(f.Data().OrchestrationRows) != 0 {
		t.Fatal("SetOrchestrationRows(empty) must clear rows")
	}
}

func assertOrchNarrowLinesWidth(t *testing.T, f *Footer, width int) {
	t.Helper()
	lines := f.Render(width)
	if len(lines) != 4 {
		t.Fatalf("width %d expected 4 lines, got %d", width, len(lines))
	}
	for i, l := range lines {
		if ansi.Width(l) != width {
			t.Errorf("width %d line %d has width %d: %q", width, i, ansi.Width(l), ansi.Strip(l))
		}
	}
}

func TestFooter_OrchestrationRowsNarrowWidths(t *testing.T) {
	f := NewFooter()
	f.SetData(FooterData{Workdir: "/very/long/workspace/path", Mode: "confirm", Profile: "review"})
	f.SetOrchestrationRows([]OrchestrationRow{
		{Label: "VeryLongOrchestratorRoleLabel:", Stats: "↑999.9K ↓888.8K TC:120", Provider: "provider-with-long-name", Model: "extremely-long-model-identifier-name", Thinking: "off", Quota: "[88%|91%|100%]", Busy: true},
		{Label: "NoModel:", Stats: "↑1", Thinking: "off"},
		{Model: "(lmstudio) llama3", Provider: "lmstudio", Label: "Local:"},
	})
	for _, width := range []int{1, 20, 40, 60} {
		assertOrchNarrowLinesWidth(t, f, width)
	}
}

func TestFooter_OrchestrationRowsPartCleanup(t *testing.T) {
	f := NewFooter()
	f.SetData(FooterData{Workdir: "/w", Mode: "confirm"})
	f.SetOrchestrationRows([]OrchestrationRow{
		{Label: "Long:", Provider: "provider-with-long-name", Model: "extremely-long-model-identifier-name", Thinking: "off", Quota: "[88%|91%|100%]", Busy: true},
		{Label: "NoModel:", Stats: "↑1", Thinking: "off"},
		{Model: "(lmstudio) llama3", Provider: "lmstudio", Label: "Local:"},
	})
	wide := f.Render(160)
	if len(wide) != 4 {
		t.Fatalf("expected 4 lines, got %d", len(wide))
	}
	r1, r2, r3 := ansi.Strip(wide[1]), ansi.Strip(wide[2]), ansi.Strip(wide[3])
	if strings.Contains(r1, "off") || strings.Contains(r2, "off") {
		t.Errorf("thinking 'off' must be omitted: %q / %q", r1, r2)
	}
	if strings.Contains(r2, "•") || strings.Contains(r2, " - ") {
		t.Errorf("empty model row must not render dangling separators: %q", r2)
	}
	if strings.Count(r3, "lmstudio") != 1 {
		t.Errorf("provider prefix duplicated when model already contains provider: %q", r3)
	}
	if !strings.Contains(r1, "(provider-with-long-name)") || !strings.Contains(r1, "[88%|91%|100%]") {
		t.Errorf("row 1 missing provider/quota at width 160: %q", r1)
	}
}
