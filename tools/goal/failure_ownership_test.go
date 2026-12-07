// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/core/goal"
)

// TestGoalTool_VerifyFailure_KeepsTurnAndGoalOwnedByModel is the bugs.md
// regression: a failing goal verification must make the MODEL aware and keep it
// working. It must never stop the turn or park the goal so the user has to
// accept the failure — user approval is reserved for a scope change the model
// explicitly requests.
func TestGoalTool_VerifyFailure_KeepsTurnAndGoalOwnedByModel(t *testing.T) {
	tool, mode := newVerifyingTool(t, goal.VerifyOutcome{Output: "FAIL: TestCheckout", OK: false, DurationMs: 10, TimeoutMs: 90000})
	mode.SetMaxVerifyFailures(1) // escalate on the first recorded failure

	// First call is the challenge round-trip.
	res, err := tool.ExecuteWithResult(`{"action":"update","status":"complete"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Output, "Completion verification required") {
		t.Fatalf("first call must be the challenge, got %q", res.Output)
	}

	res, err = tool.ExecuteWithResult(`{"action":"update","status":"complete","reason":"go test ./... passes"}`)
	if err != nil {
		t.Fatal(err)
	}
	if res.StopTurn {
		t.Fatal("a failed verification must NOT stop the turn: the model has to fix it")
	}
	if !strings.Contains(res.Output, "FAIL: TestCheckout") {
		t.Errorf("failure detail missing from result: %q", res.Output)
	}
	if !strings.Contains(res.Output, "still active") {
		t.Errorf("result must tell the model the goal is still active: %q", res.Output)
	}
	if strings.Contains(res.Output, "auto-BLOCKED") || strings.Contains(res.Output, "ask how to proceed") {
		t.Errorf("result must not hand the failure to the user: %q", res.Output)
	}
	if mode.GetActiveGoal() == nil {
		t.Fatal("goal must remain active after a failed verification")
	}
}
