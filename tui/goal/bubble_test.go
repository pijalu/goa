// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/internal/ansi"
)

func TestBubble_HiddenWhenNoGoal(t *testing.T) {
	b := NewBubble()
	if lines := b.Render(80); lines != nil {
		t.Errorf("expected nil render with no goal, got %v", lines)
	}
}

func TestBubble_HiddenWhenGoalNotActive(t *testing.T) {
	b := NewBubble()
	b.SetSnapshot(&goal.GoalSnapshot{Status: goal.GoalPaused, Objective: "do something"})
	if lines := b.Render(80); lines != nil {
		t.Errorf("expected nil render for paused goal, got %v", lines)
	}
}

func TestBubble_ShowsActiveGoal(t *testing.T) {
	b := NewBubble()
	b.SetSnapshot(&goal.GoalSnapshot{
		Status:    goal.GoalActive,
		Name:      "indigo.elk",
		Objective: "Create a html page that renders a fire",
	})
	lines := b.Render(80)
	if len(lines) < 3 {
		t.Fatalf("expected at least 3 lines, got %d: %v", len(lines), lines)
	}
	content := strings.Join(lines, "\n")
	if !strings.Contains(content, "◈") {
		t.Error("expected bubble to contain ◈ marker")
	}
	if !strings.Contains(content, "[indigo.elk]") {
		t.Error("expected bubble to contain goal name")
	}
	if !strings.Contains(content, "renders a fire") {
		t.Error("expected bubble to contain objective")
	}
}

func TestBubble_CollapseToggle(t *testing.T) {
	b := NewBubble()
	b.SetSnapshot(&goal.GoalSnapshot{
		Status:    goal.GoalActive,
		Name:      "indigo.elk",
		Objective: "Create a html page that renders a fire",
	})
	b.Render(80)
	b.HandleInput("shift+left")
	if !b.Collapsed() {
		t.Error("expected bubble to be collapsed after Shift+Left")
	}
	b.HandleInput("ctrl+g")
	if !b.Collapsed() {
		t.Error("legacy Ctrl+G must no longer toggle the bubble")
	}
	collapsed := b.Render(80)
	if !strings.Contains(strings.Join(collapsed, ""), "indigo.elk") {
		t.Error("expected collapsed bubble to still show goal name")
	}
}

func TestBubble_SeparatorColor(t *testing.T) {
	b := NewBubble()
	b.SetSnapshot(&goal.GoalSnapshot{
		Status:    goal.GoalActive,
		Objective: "render a fire",
	})
	b.SetSeparatorColor("#ff0000")
	lines := b.Render(80)
	if len(lines) < 3 {
		t.Fatalf("expected at least 3 lines, got %d", len(lines))
	}
	want := ansi.Fg("#ff0000")
	if !strings.Contains(lines[0], want) {
		t.Errorf("top separator %q missing expected color", lines[0])
	}
	if !strings.Contains(lines[len(lines)-1], want) {
		t.Errorf("bottom separator %q missing expected color", lines[len(lines)-1])
	}
}

func TestBubble_CapsAtThreeLinesWithEllipsis(t *testing.T) {
	b := NewBubble()
	// An objective long enough to wrap well beyond 3 lines at width 40.
	b.SetSnapshot(&goal.GoalSnapshot{
		Status:    goal.GoalActive,
		Name:      "big.task",
		Objective: "refactor the entire renderer pipeline to stream partial frames and repaint only dirty rows while preserving scrollback semantics across resizes",
	})
	lines := b.Render(40)
	// Layout: separator + body + separator → body must be exactly 3 lines.
	if len(lines) != 5 {
		t.Fatalf("expected 5 lines (sep + 3 body + sep), got %d: %v", len(lines), lines)
	}
	third := ansi.Strip(lines[3])
	if !strings.HasSuffix(strings.TrimSpace(third), "...") {
		t.Errorf("expected third body line to end with ellipsis, got %q", third)
	}
	if got := ansi.Width(lines[3]); got > 40 {
		t.Errorf("third body line exceeds width: %d > 40", got)
	}
}

func TestBubble_UnderThreeLinesNoEllipsis(t *testing.T) {
	b := NewBubble()
	b.SetSnapshot(&goal.GoalSnapshot{
		Status:    goal.GoalActive,
		Objective: "short task",
	})
	lines := b.Render(80)
	for i, l := range lines {
		if strings.Contains(l, "...") {
			t.Errorf("line %d unexpectedly contains ellipsis: %q", i, ansi.Strip(l))
		}
	}
}

// TestBubble_MultiLineObjective pins the Corruption on goal change:
// fix: objectives with embedded newlines must render one visual row per line
// — ansi.Wrap's contract is single-paragraph, so the bubble must split
// paragraphs itself; a surviving "\n" corrupts the rows above the input line.
func TestBubble_MultiLineObjective(t *testing.T) {
	b := NewBubble()
	b.SetSnapshot(&goal.GoalSnapshot{
		Status:    goal.GoalActive,
		Name:      "sunny.otter",
		Objective: "UNBLOCKING INVESTIGATION — find a solution.\n\n1. analyze6: Add expect field\n2. analyzeC: Fix EXPLAIN output",
	})
	lines := b.Render(80)
	for i, l := range lines {
		if strings.Contains(l, "\n") {
			t.Errorf("row %d contains an embedded newline: %q", i, l)
		}
		if w := ansi.Width(l); w > 80 {
			t.Errorf("row %d exceeds width: %d > 80 (%q)", i, w, l)
		}
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "UNBLOCKING INVESTIGATION") {
		t.Errorf("render missing objective head: %q", joined)
	}
}

// TestBubble_MultiLineObjectiveStillCapped verifies the 3-line cap still
// applies after paragraph splitting (full objective via /goal:list).
func TestBubble_MultiLineObjectiveStillCapped(t *testing.T) {
	b := NewBubble()
	b.SetSnapshot(&goal.GoalSnapshot{
		Status:    goal.GoalActive,
		Objective: "first paragraph that is reasonably long\nsecond paragraph also reasonably long\nthird paragraph to push past the cap\nfourth paragraph for good measure",
	})
	lines := b.Render(40)
	if len(lines) != 5 {
		t.Fatalf("expected 5 lines (sep + 3 body + sep), got %d: %v", len(lines), lines)
	}
}
