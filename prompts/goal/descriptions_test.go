// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"strings"
	"testing"
)

// TestGoalDescriptionGuard is a build-time context guard: the goal tool
// description ships with every LLM request (the goal tool is always registered;
// only autonomous creation is flag-gated), so it is prompt budget paid on every
// single turn. It must stay dense and must never carry the SPDX license header
// (stripped at load — see GoalDescription).
func TestGoalDescriptionGuard(t *testing.T) {
	d := GoalDescription()
	const ceiling = 2750
	if len(d) > ceiling {
		t.Errorf("goal description = %d chars, ceiling %d — keep it dense; it ships with every request", len(d), ceiling)
	}
	if len(d) < 1000 {
		t.Errorf("goal description = %d chars — suspiciously small; did the rules survive?", len(d))
	}
	for _, banned := range []string{"SPDX-License-Identifier", "Copyright (C)", "<!--"} {
		if strings.Contains(d, banned) {
			t.Errorf("goal description contains %q — comments must be stripped", banned)
		}
	}
	// Load-bearing contracts that must survive any future compression.
	for _, required := range []string{"create", "update", "complete", "blocked", "expectation", "verifyCommand", "add_todo", "update_todo", "postpone", "promote"} {
		if !strings.Contains(d, required) {
			t.Errorf("goal description lost required contract keyword %q", required)
		}
	}
}

// TestGoalDescriptionAutonomyBoundary pins the division of labour the tool
// enforces at runtime (tools/goal/confirm.go): the model drives the machinery
// without asking (create/queue/reorder/promote/postpone/todos/status), while
// removing or weakening what PROVES the work done is user-only and fails closed
// when no interactive user is there to authorize it. A description that drifts
// back to "ask before creating" or to advertising cancel/disable as ordinary
// actions makes the model either timid or repeatedly refused.
func TestGoalDescriptionAutonomyBoundary(t *testing.T) {
	d := GoalDescription()
	for _, want := range []string{
		"no approval needed", // the grant: these are the model's own call
		"USER-ONLY",          // the subtraction boundary
		"REFUSED",            // and what happens without an interactive user
		"/goal:cancel",       // the hand-off the model must use instead of retrying
		"suppressing",        // never remove the check that proves the work
		// The recommendation: goals are the default container for real work
		// because the gate verifies it, not because the user asked.
		"non-trivial work in a goal",
		"prove it",
	} {
		if !strings.Contains(d, want) {
			t.Errorf("goal description lost autonomy boundary wording %q", want)
		}
	}
	// The escalation is a MESSAGE escalation since the goal stays active; the
	// old promise that repeated verification failures auto-block the goal is a
	// lie the model would plan around.
	if strings.Contains(d, "fails→auto-block") {
		t.Error("goal description still promises auto-block on verification failure")
	}
	// Suppression must never be listed as something the model simply may do.
	if strings.Contains(d, "- cancel: rm goal") {
		t.Error("cancel must not be described as a plain removal the model performs")
	}
}
