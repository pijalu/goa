// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"strings"
	"testing"
)

// TestBuildDynamicGoalProgress_NoTodosPlanDecomposition verifies that an
// active goal with no todos nudges both intra-goal steps (add_todo) and
// long-plan decomposition into queued micro-goals (goal create with
// completionCriterion/verifyCommand), self-qualified on creation being
// enabled, without touching the static reminder or byte stability.
func TestBuildDynamicGoalProgress_NoTodosPlanDecomposition(t *testing.T) {
	t.Run("self-qualified two-level hint", testNoTodosHintContent)
	t.Run("byte stable", testNoTodosHintByteStable)
	t.Run("static reminder carries no unconditional create hint", testNoUnconditionalCreateInStaticReminder)
	t.Run("populated todos omit plan hint", testPopulatedTodosOmitPlanHint)
}

func noTodosSnapshot() GoalSnapshot {
	return GoalSnapshot{Objective: "refactor auth", Status: GoalActive}
}

func testNoTodosHintContent(t *testing.T) {
	got := BuildDynamicGoalProgress(noTodosSnapshot())
	for _, want := range []string{
		"Todos: none",
		"add_todo",
		"goal create",
		"completionCriterion",
		"verifyCommand",
		"when goal creation is enabled",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("empty-todo progress missing %q: %q", want, got)
		}
	}
}

func testNoTodosHintByteStable(t *testing.T) {
	a := BuildDynamicGoalProgress(noTodosSnapshot())
	b := BuildDynamicGoalProgress(noTodosSnapshot())
	if a != b {
		t.Errorf("empty-todo progress not byte-stable:\n%q\n%q", a, b)
	}
}

func testNoUnconditionalCreateInStaticReminder(t *testing.T) {
	static := BuildStaticGoalReminder(noTodosSnapshot())
	if strings.Contains(static, "goal create") {
		t.Errorf("static reminder must not carry unconditional goal-create hint: %q", static)
	}
}

func testPopulatedTodosOmitPlanHint(t *testing.T) {
	snap := noTodosSnapshot()
	snap.Todos = []GoalTodoItem{{ID: "t1", Title: "step one", Status: TodoPending}}
	got := BuildDynamicGoalProgress(snap)
	if strings.Contains(got, "goal create") {
		t.Errorf("populated-todo progress must not carry the Todos:none create hint: %q", got)
	}
}
