// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"strings"
	"testing"
	"time"

	coregoal "github.com/pijalu/goa/core/goal"
)

const (
	oldVerifyTimeoutCommand = "go test ./internal/agentic -count=1 -timeout 30s"
	newVerifyTimeoutCommand = "go test ./internal/agentic -count=1 -timeout 120s"
)

func newVerifyCommandUpdateTool(t *testing.T) (*GoalTool, *coregoal.GoalMode) {
	t.Helper()
	mode := coregoal.NewGoalMode(nil, nil, nil, nil)
	criterion := "agentic tests pass"
	command := oldVerifyTimeoutCommand
	if _, err := mode.CreateGoal(coregoal.CreateGoalInput{
		Objective: "fix compression", CompletionCriterion: &criterion, VerifyCommand: &command,
	}, coregoal.GoalActorUser); err != nil {
		t.Fatal(err)
	}
	return &GoalTool{
		Confirm:            confirmingUser(nil),
		Mode:               mode,
		VerifyTimeoutLimit: func() time.Duration { return 10 * time.Minute },
	}, mode
}

func TestUpdate_VerifyCommandTimeout(t *testing.T) {
	tool, mode := newVerifyCommandUpdateTool(t)
	out, err := tool.Execute(`{"action":"update","verifyCommand":"` + newVerifyTimeoutCommand + `"}`)
	if err != nil {
		t.Fatalf("verifier-only update: %v", err)
	}
	if !strings.Contains(out, newVerifyTimeoutCommand) {
		t.Fatalf("output must confirm updated command, got %q", out)
	}
	got := mode.GetActiveGoal()
	if got == nil || got.VerifyCommand == nil || *got.VerifyCommand != newVerifyTimeoutCommand {
		t.Fatalf("active goal after update = %+v", got)
	}
	if got.Objective != "fix compression" || got.CompletionCriterion == nil || *got.CompletionCriterion != "agentic tests pass" {
		t.Fatalf("update changed goal scope: %+v", got)
	}
}

func TestUpdate_VerifyCommandTimeoutValidation(t *testing.T) {
	tests := []struct {
		name    string
		command string
		wantErr string
	}{
		{name: "above authorized bound", command: "go test ./internal/agentic -count=1 -timeout 601s", wantErr: "at most 10m0s"},
		{name: "zero timeout", command: "go test ./internal/agentic -count=1 -timeout 0s", wantErr: "positive"},
		{name: "malformed timeout", command: "go test ./internal/agentic -count=1 -timeout soon", wantErr: "invalid"},
		{name: "missing new timeout", command: "go test ./internal/agentic -count=1", wantErr: "timeout"},
		{name: "different executable", command: "gotestsum ./internal/agentic -count=1 -timeout 120s", wantErr: "go test"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tool, mode := newVerifyCommandUpdateTool(t)
			_, err := tool.Execute(`{"action":"update","verifyCommand":"` + tc.command + `"}`)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("update error = %v, want substring %q", err, tc.wantErr)
			}
			if got := mode.GetActiveGoal().VerifyCommand; got == nil || *got != oldVerifyTimeoutCommand {
				t.Fatalf("rejected update changed command: %v", got)
			}
		})
	}
}

func TestUpdate_VerifyCommandTimeoutEquivalentForms(t *testing.T) {
	mode := coregoal.NewGoalMode(nil, nil, nil, nil)
	oldCommand := `go test "./internal/agentic" -count=1 --timeout=30s`
	if _, err := mode.CreateGoal(coregoal.CreateGoalInput{Objective: "test", VerifyCommand: &oldCommand}, coregoal.GoalActorUser); err != nil {
		t.Fatal(err)
	}
	tool := &GoalTool{Confirm: confirmingUser(nil), Mode: mode, VerifyTimeoutLimit: func() time.Duration { return 10 * time.Minute }}
	newCommand := `go test './internal/agentic' -count=1 -timeout 120s`
	if _, err := tool.Execute(`{"action":"update","verifyCommand":"` + newCommand + `"}`); err != nil {
		t.Fatalf("equivalent quoted command and flag form must be accepted: %v", err)
	}
}

func TestUpdate_VerifyCommandRejectsCombinedStatusAndEmptyValues(t *testing.T) {
	t.Run("combined status", func(t *testing.T) {
		tool, mode := newVerifyCommandUpdateTool(t)
		_, err := tool.Execute(`{"action":"update","status":"complete","reason":"done","verifyCommand":"` + newVerifyTimeoutCommand + `"}`)
		if err == nil || !strings.Contains(err.Error(), "separate") {
			t.Fatalf("combined update error = %v, want separate-call guidance", err)
		}
		if mode.GetActiveGoal() == nil {
			t.Fatal("combined update must not complete goal")
		}
	})

	t.Run("empty command requires user confirmation", func(t *testing.T) {
		tool, mode := newVerifyCommandUpdateTool(t)
		// No interactive user: the disable request must be refused, not applied.
		tool.Confirm = nil
		_, err := tool.Execute(`{"action":"update","verifyCommand":""}`)
		if err == nil || !strings.Contains(err.Error(), "confirmation") {
			t.Fatalf("empty verifyCommand without a user = %v, want confirmation refusal", err)
		}
		if got := mode.GetActiveGoal(); got == nil || got.VerifyCommand == nil {
			t.Fatalf("refused disable must keep the command, got %+v", got)
		}
	})
}

// compoundVerifyTool builds a goal whose recorded verification is the compound
// gate from bugs.md: `make check && go test … -timeout 25m`.
func compoundVerifyTool(t *testing.T) (*GoalTool, *coregoal.GoalMode) {
	t.Helper()
	mode := coregoal.NewGoalMode(nil, nil, nil, nil)
	criterion := "final-tree gates pass"
	command := "make check && go test -tags e2e ./internal/e2e -count=1 -timeout 25m"
	if _, err := mode.CreateGoal(coregoal.CreateGoalInput{
		Objective: "close the tracker goal", CompletionCriterion: &criterion, VerifyCommand: &command,
	}, coregoal.GoalActorUser); err != nil {
		t.Fatal(err)
	}
	return &GoalTool{
		Mode:               mode,
		Confirm:            confirmingUser(nil),
		VerifyTimeoutLimit: func() time.Duration { return 60 * time.Minute },
	}, mode
}

// TestUpdate_CompoundVerifyCommandTimeout is the bugs.md regression: a compound
// command accepted at creation must have a supported, scope-preserving update
// path, and it must not need a user confirmation.
func TestUpdate_CompoundVerifyCommandTimeout(t *testing.T) {
	tool, mode := compoundVerifyTool(t)
	var prompts []coregoal.MutationRequest
	tool.Confirm = confirmingUser(&prompts)

	newCommand := "make check && go test -tags e2e ./internal/e2e -count=1 -timeout 40m"
	out, err := tool.Execute(`{"action":"update","verifyCommand":"` + newCommand + `"}`)
	if err != nil {
		t.Fatalf("compound timeout update: %v", err)
	}
	if !strings.Contains(out, "-timeout 40m") || !strings.Contains(out, "Verify command updated") {
		t.Fatalf("output must confirm the updated command, got %q", out)
	}
	if len(prompts) != 0 {
		t.Fatalf("a scope-preserving timeout update must not prompt, prompts = %+v", prompts)
	}
	if got := mode.GetActiveGoal().VerifyCommand; got == nil || *got != newCommand {
		t.Fatalf("recorded command = %v, want %q", got, newCommand)
	}
}

// TestUpdate_CompoundVerifyCommandScopeChangeNeedsUser: a replacement that
// changes what the gate proves is allowed, but only with an explicit user
// authorization naming that goal and both commands.
func TestUpdate_CompoundVerifyCommandScopeChangeNeedsUser(t *testing.T) {
	t.Run("no user refuses", assertScopeChangeWithoutUser)
	t.Run("user declines refuses", assertScopeChangeDeclined)
	t.Run("user confirms applies and records", assertScopeChangeConfirmed)
}

func assertScopeChangeWithoutUser(t *testing.T) {
	tool, mode := compoundVerifyTool(t)
	tool.Confirm = nil
	_, err := tool.Execute(`{"action":"update","verifyCommand":"go test ./internal/e2e -count=1 -timeout 25m"}`)
	if err == nil || !strings.Contains(err.Error(), "confirmation") {
		t.Fatalf("scope change without a user = %v, want confirmation refusal", err)
	}
	if got := mode.GetActiveGoal().VerifyCommand; got == nil || !strings.Contains(*got, "make check") {
		t.Fatalf("refused scope change altered the command: %v", got)
	}
}

func assertScopeChangeDeclined(t *testing.T) {
	tool, _ := compoundVerifyTool(t)
	tool.Confirm = rejectingUser()
	if _, err := tool.Execute(`{"action":"update","verifyCommand":"go test ./internal/e2e -count=1 -timeout 25m"}`); err == nil {
		t.Fatal("declined scope change must be refused")
	}
}

func assertScopeChangeConfirmed(t *testing.T) {
	tool, mode := compoundVerifyTool(t)
	var prompts []coregoal.MutationRequest
	tool.Confirm = confirmingUser(&prompts)

	newCommand := "go test ./internal/e2e -count=1 -timeout 25m"
	if _, err := tool.Execute(`{"action":"update","verifyCommand":"` + newCommand + `"}`); err != nil {
		t.Fatalf("confirmed scope change: %v", err)
	}
	if len(prompts) != 1 || prompts[0].Op != coregoal.MutationVerifyChange || prompts[0].GoalID == "" {
		t.Fatalf("confirmation prompts = %+v, want one verify_change for the goal", prompts)
	}
	if !strings.Contains(prompts[0].Detail, "make check") || !strings.Contains(prompts[0].Detail, newCommand) {
		t.Fatalf("prompt must show both commands, got %q", prompts[0].Detail)
	}
	live := mode.GetActiveGoal()
	if live.VerifyCommand == nil || *live.VerifyCommand != newCommand {
		t.Fatalf("command = %v, want %q", live.VerifyCommand, newCommand)
	}
	if got := mode.Confirmation(coregoal.MutationVerifyChange); got == nil {
		t.Fatal("scope-change authorization must be recorded")
	}
}
