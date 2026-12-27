// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/tui"
)

func TestBrowser_RenderEmpty(t *testing.T) {
	b := NewBrowser(t.TempDir(), nil)
	lines := b.Render(60)
	if len(lines) == 0 {
		t.Fatal("expected rendered lines")
	}
	have := strings.Join(lines, "\n")
	if !strings.Contains(have, "no runs") {
		t.Errorf("expected 'no runs' in render, got:\n%s", have)
	}
}

func TestBrowser_RenderWithRuns(t *testing.T) {
	rootDir := t.TempDir()
	store := orchestrator.NewFileEventStore(rootDir, "run-1")
	_ = store.Append(orchestrator.Event{Type: orchestrator.EventRunStarted, Payload: map[string]any{"name": "happy.hare", "objective": "refactor auth", "topology": "fanout"}})

	closed := false
	b := NewBrowser(rootDir, func() { closed = true })
	lines := b.Render(80)
	have := strings.Join(lines, "\n")
	if !strings.Contains(have, "happy.hare") {
		t.Errorf("expected run name in render, got:\n%s", have)
	}
	if !strings.Contains(have, "fanout") {
		t.Errorf("expected topology in render, got:\n%s", have)
	}
	if !strings.Contains(have, "refactor auth") {
		t.Errorf("expected objective in render, got:\n%s", have)
	}

	b.HandleInput("q")
	if !closed {
		t.Error("expected close callback to be invoked on q")
	}
	closed = false
	b.HandleInput(tui.KeyEscape)
	if !closed {
		t.Error("expected close callback to be invoked on Escape")
	}
}

func TestBrowser_Navigation(t *testing.T) {
	rootDir := t.TempDir()
	for _, id := range []string{"run-1", "run-2"} {
		store := orchestrator.NewFileEventStore(rootDir, id)
		_ = store.Append(orchestrator.Event{Type: orchestrator.EventRunStarted, Payload: map[string]any{"name": id, "objective": "obj"}})
	}

	b := NewBrowser(rootDir, nil)
	lines := b.Render(80)
	if len(lines) < 3 {
		t.Fatalf("expected at least 3 lines, got %d", len(lines))
	}
	b.HandleInput(tui.KeyDown)
	b.HandleInput(tui.KeyUp)
}

func TestBrowser_ExactBoxGeometryWidthsAndStates(t *testing.T) {
	for _, c := range browserGeometryCases() {
		t.Run(fmt.Sprintf("w%d/runs%d", c.width, c.runCount), c.run)
	}
}

// browserGeometryCase is one width/runCount combination for the box geometry test.
type browserGeometryCase struct {
	width    int
	runCount int
}

func browserGeometryCases() []browserGeometryCase {
	var cases []browserGeometryCase
	for _, width := range []int{20, 30, 40, 60, 80, 153} {
		for _, runCount := range []int{0, 1, 20} {
			cases = append(cases, browserGeometryCase{width: width, runCount: runCount})
		}
	}
	return cases
}

// browserGeometryLoadedAt is the fixed timestamp the geometry test renders with.
func browserGeometryLoadedAt() time.Time {
	return time.Date(2026, 12, 23, 23, 57, 1, 0, time.UTC)
}

// browserGeometryObjective is an ANSI/wide-glyph objective used to stress wrapping.
func browserGeometryObjective() string {
	return "\x1b[32mrefactor auth\x1b[0m — \x1b[1m日本語の長い目的🚀🚀🚀🚀🚀\x1b[0m with trailing padding text to overflow narrow panes"
}

// browserGeometryRuns builds runCount fake runs for the geometry test.
func browserGeometryRuns(runCount int) []orchestrator.RunSummary {
	now := browserGeometryLoadedAt()
	runs := make([]orchestrator.RunSummary, runCount)
	for i := range runs {
		runs[i] = orchestrator.RunSummary{
			RunID:      fmt.Sprintf("run-%02d", i),
			Name:       fmt.Sprintf("run-%02d-名前がとても長いケース🚀", i),
			Finished:   i%2 == 0,
			Topology:   orchestrator.TopologyFanout,
			Objective:  browserGeometryObjective(),
			AgentCount: 3,
			UpdatedAt:  now,
		}
	}
	return runs
}

func (c browserGeometryCase) run(t *testing.T) {
	b := NewBrowser(t.TempDir(), nil)
	b.loadedAt = browserGeometryLoadedAt()
	b.runs = browserGeometryRuns(c.runCount)
	lines := b.Render(c.width)
	assertBrowserBoxGeometry(t, lines, c.width, c.runCount)
	joined := strings.Join(lines, "\n")
	if c.runCount == 0 && !strings.Contains(joined, "no runs") {
		t.Errorf("expected lowercase 'no runs' on empty browser:\n%s", joined)
	}
	if c.width == 80 && c.runCount >= 1 {
		for _, want := range []string{"fanout", "refactor auth"} {
			if !strings.Contains(joined, want) {
				t.Errorf("width 80 missing required string %q:\n%s", want, joined)
			}
		}
	}
}

func TestBrowser_RunIDTopologyObjectiveVisibleAtWidth80(t *testing.T) {
	rootDir := t.TempDir()
	store := orchestrator.NewFileEventStore(rootDir, "run-1")
	_ = store.Append(orchestrator.Event{Type: orchestrator.EventRunStarted, Payload: map[string]any{"name": "happy.hare", "objective": "refactor auth", "topology": "fanout"}})
	b := NewBrowser(rootDir, nil)
	lines := b.Render(80)
	assertBrowserBoxGeometry(t, lines, 80, 1)
	joined := strings.Join(lines, "\n")
	for _, want := range []string{"happy.hare", "fanout", "refactor auth"} {
		if !strings.Contains(joined, want) {
			t.Errorf("width 80 missing %q:\n%s", want, joined)
		}
	}
}

func TestBrowser_TinyAndZeroWidthsNeverPanicOrOverflow(t *testing.T) {
	b := NewBrowser(t.TempDir(), nil)
	b.runs = []orchestrator.RunSummary{{RunID: "r1", Topology: orchestrator.TopologyHub, Objective: "x"}}
	for width := -2; width <= 19; width++ {
		lines := b.Render(width)
		if width <= 0 {
			if len(lines) != 0 {
				t.Errorf("width %d expected no lines, got %v", width, lines)
			}
			continue
		}
		for _, line := range lines {
			if !utf8.ValidString(line) {
				t.Fatalf("width %d produced invalid UTF-8: %q", width, line)
			}
			if got := ansi.Width(line); got != width {
				t.Errorf("width %d line width = %d (%q)", width, got, line)
			}
		}
	}
}

func TestBrowser_MultiLineObjectiveAndLabelsFlattenedInsideBox(t *testing.T) {
	b := NewBrowser(t.TempDir(), nil)
	b.runs = []orchestrator.RunSummary{{
		RunID:     "evil\n┌──╮",
		Name:      "multi\nline\rname",
		Topology:  orchestrator.TopologyHub,
		Objective: "line1\n=== fake rule ===\nline3\tline4",
	}}
	lines := b.Render(60)
	assertBrowserBoxGeometry(t, lines, 60, 1)
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "objective: line1 === fake rule ===") {
		t.Errorf("expected flattened multi-line objective on one row:\n%s", joined)
	}
	if strings.Contains(joined, "\n\n") {
		t.Errorf("multi-line objective leaked extra blank row:\n%s", joined)
	}
}

// assertBrowserBoxGeometry verifies single closed box, exact display width on
// every line, aligned junctions/dividers at L+1, footer inside box, no rounded
// border glyphs, and valid UTF-8.
func assertBrowserBoxGeometry(t *testing.T, lines []string, width, runCount int) {
	t.Helper()
	if width < 4 {
		t.Fatalf("assertBrowserBoxGeometry requires width >= 4, got %d", width)
	}
	lw, rw := browserPaneWidths(width)
	wantRows := bExpectedHeight(width) // bodyH + top + header + divider + footer + bottom
	if len(lines) != wantRows {
		t.Fatalf("line count = %d, want %d", len(lines), wantRows)
	}
	assertBoxLinesValid(t, lines, width)
	assertBoxRule(t, lines[0], "┌", "┬", "┐", lw+1, width)
	assertBoxRule(t, lines[2], "├", "┼", "┤", lw+1, width)
	assertBoxRule(t, lines[len(lines)-1], "└", "┴", "┘", lw+1, width)

	// Every pane row (header row at index 1 and body rows at 3..len-3) must be
	// exactly "│" + leftCell(lw) + "│" + rightCell(rw) + "│". Header divider is
	// index 2 (├...┼...┤) and footer is full-width inside the box (len-2).
	for i := 1; i < len(lines)-1; i++ {
		if i == 2 || i == len(lines)-2 {
			continue // header divider and full-width footer verified separately
		}
		assertPaneRowSeparators(t, i, lines[i], lw, rw)
	}

	assertBoxFooterAndBottom(t, lines)
	_ = runCount
}

// assertBoxLinesValid checks every rendered line for valid UTF-8, exact display
// width and absence of rounded border glyphs.
func assertBoxLinesValid(t *testing.T, lines []string, width int) {
	t.Helper()
	for i, line := range lines {
		if !utf8.ValidString(line) {
			t.Fatalf("line %d is not valid UTF-8: %q", i, line)
		}
		if got := ansi.Width(line); got != width {
			t.Fatalf("line %d width = %d, want %d: %q", i, got, width, ansi.Strip(line))
		}
		for _, r := range []string{"╭", "╮", "╰", "╯"} {
			if strings.Contains(line, r) {
				t.Fatalf("line %d contains rounded border %s: %q", i, r, ansi.Strip(line))
			}
		}
	}
}

// assertPaneRowSeparators checks one pane row carries exactly three aligned
// vertical separators enclosing cells of width lw and rw.
func assertPaneRowSeparators(t *testing.T, i int, line string, lw, rw int) {
	t.Helper()
	stripped := ansi.Strip(line)
	parts := strings.Split(stripped, ansi.BoxVertical)
	if len(parts) != 4 {
		t.Fatalf("pane row %d has %d vertical separators (want 3 at aligned columns): %q", i, len(parts)-1, stripped)
	}
	if parts[0] != "" || parts[3] != "" {
		t.Fatalf("pane row %d not enclosed by │...│: %q", i, stripped)
	}
	if gotL, gotR := ansi.Width(parts[1]), ansi.Width(parts[2]); gotL != lw || gotR != rw {
		t.Fatalf("pane row %d cell widths = (%d, %d), want (%d, %d): %q", i, gotL, gotR, lw, rw, stripped)
	}
}

// assertBoxFooterAndBottom checks the footer sits inside the box and nothing
// renders below the bottom border.
func assertBoxFooterAndBottom(t *testing.T, lines []string) {
	t.Helper()
	footer := ansi.Strip(lines[len(lines)-2])
	if !strings.HasPrefix(footer, "│") || !strings.Contains(footer, "loaded") || !strings.HasSuffix(footer, "│") {
		t.Errorf("footer line must contain 'loaded' inside │...│ and end with │: %q", footer)
	}
	bottom := lines[len(lines)-1]
	if !strings.HasPrefix(bottom, "└") {
		t.Errorf("last rendered line must be bottom border (nothing below box): %q", bottom)
	}
}

func bExpectedHeight(width int) int {
	h := 8
	if width > 40 {
		h = 12
	}
	return h + 5
}

func assertBoxRule(t *testing.T, line, left, mid, right string, midCol, width int) {
	t.Helper()
	r := []rune(line)
	if len(r) != width {
		t.Fatalf("border rule rune count = %d, want %d: %q", len(r), width, line)
	}
	if string(r[0]) != left || string(r[midCol]) != mid || string(r[width-1]) != right {
		t.Errorf("border rule junctions misaligned at midCol=%d width=%d: %q", midCol, width, line)
	}
	if strings.Count(line, mid) != 1 {
		t.Errorf("border rule has multiple middle junctions: %q", line)
	}
}
