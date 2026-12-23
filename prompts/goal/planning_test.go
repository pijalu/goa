// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"strings"
	"testing"
)

// TestGoalDescriptionPlanAsGoals pins the plan-as-goals clause in the goal
// tool description while keeping the context ceiling and the tooling-off
// self-qualification intact.
func TestGoalDescriptionPlanAsGoals(t *testing.T) {
	d := GoalDescription()
	t.Logf("GoalDescription length: %d chars", len(d))
	for _, want := range []string{
		"non-trivial work in a goal",
		"ordered micro-goals",
		"not prose-only plans",
		"If create is refused (tooling off), work without goals; never retry",
	} {
		if !strings.Contains(d, want) {
			t.Errorf("GoalDescription missing plan-as-goals wording %q", want)
		}
	}
	if len(d) < 1000 || len(d) > 2750 {
		t.Errorf("GoalDescription length = %d, want within 1000..2750", len(d))
	}
}

// TestGoalPlanningGuidance pins the embedded pre-goal planning prompt content:
// SPDX stripped, self-qualified on create tooling-off refusal, decomposition
// mechanics, fresh-context excerpt pointer budgets, sequential queue order,
// intra-goal todos, USER-ONLY boundaries, and verify+commit before complete.
func TestGoalPlanningGuidance(t *testing.T) {
	t.Run("no license header or comments", testPlanningGuidanceNoComments)
	t.Run("plan-as-goals and mechanics keywords", testPlanningGuidanceKeywords)
	t.Run("self-qualifies on create tooling-off refusal", testPlanningGuidanceSelfQualified)
	t.Run("fresh-context excerpt pointer budgets", testPlanningGuidancePointerLimits)
	t.Run("dense body length", testPlanningGuidanceLength)
}

func testPlanningGuidanceNoComments(t *testing.T) {
	g := GoalPlanningGuidance()
	if strings.TrimSpace(g) == "" {
		t.Fatal("GoalPlanningGuidance is empty")
	}
	for _, banned := range []string{"SPDX", "Copyright (C)", "<!--"} {
		if strings.Contains(g, banned) {
			t.Errorf("GoalPlanningGuidance contains %q — comments must be stripped", banned)
		}
	}
}

func testPlanningGuidanceKeywords(t *testing.T) {
	g := GoalPlanningGuidance()
	for _, want := range []string{
		"create", "completionCriterion", "verifyCommand", "handover", "freshContext",
		"add_todo", "update_todo", "ACTIVE", "queue", "reorder", "USER-ONLY",
		"complete", "commit", "prose", "PLAN.md",
	} {
		if !strings.Contains(g, want) {
			t.Errorf("GoalPlanningGuidance missing keyword %q", want)
		}
	}
}

func testPlanningGuidanceSelfQualified(t *testing.T) {
	g := GoalPlanningGuidance()
	for _, want := range []string{"enabled", "disabled", "refused", "tooling off", "work without goals", "never retry"} {
		if !strings.Contains(g, want) {
			t.Errorf("GoalPlanningGuidance missing tooling-off self-qualification %q", want)
		}
	}
}

func testPlanningGuidancePointerLimits(t *testing.T) {
	g := GoalPlanningGuidance()
	for _, want := range []string{"350", "250", "400", "280", "runes", "sequentially", "creation order"} {
		if !strings.Contains(g, want) {
			t.Errorf("GoalPlanningGuidance missing pointer/order detail %q", want)
		}
	}
}

func testPlanningGuidanceLength(t *testing.T) {
	n := len(GoalPlanningGuidance())
	t.Logf("GoalPlanningGuidance body length: %d chars", n)
	if n < 1200 || n > 2200 {
		t.Errorf("GoalPlanningGuidance length = %d, want dense 1200..2200 chars", n)
	}
}
