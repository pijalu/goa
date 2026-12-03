// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	coregoal "github.com/pijalu/goa/core/goal"
)

// disabledVerifyFixture builds a goal with a recorded verify command plus a
// wired verifier, so the effect of disabling it is observable.
func disabledVerifyFixture(t *testing.T) (*GoalTool, *coregoal.GoalMode, *verifyRecorder) {
	t.Helper()
	store := coregoal.NewFileEventStore(filepath.Join(t.TempDir(), "goal-events.jsonl"))
	mode := coregoal.NewGoalMode(store, nil, nil, nil)
	mode.SetDoneGate(coregoal.DoneGateEvidence)
	rec := &verifyRecorder{ok: true, output: "all green"}
	mode.SetVerifier(rec, true)

	command := "make check && go test ./internal/e2e -count=1 -timeout 25m"
	criterion := "final-tree gates pass"
	if _, err := mode.CreateGoal(coregoal.CreateGoalInput{
		Objective: "close the tracker goal", CompletionCriterion: &criterion, VerifyCommand: &command,
	}, coregoal.GoalActorUser); err != nil {
		t.Fatal(err)
	}
	return &GoalTool{Mode: mode, Confirm: confirmingUser(nil)}, mode, rec
}

// TestDisableVerifyCommand_RequiresUserAndThenClosesOnEvidence is the bugs.md
// scenario: a goal whose recorded command is a long compound gate must be
// closable from already-recorded passing evidence, but only after the user
// explicitly authorizes dropping the command — and the closure must NOT be
// converted into another run.
func TestDisableVerifyCommand_RequiresUserAndThenClosesOnEvidence(t *testing.T) {
	tool, mode, rec := disabledVerifyFixture(t)

	assertDisableApplied(t, tool, mode)
	assertEvidenceOnlyCompletion(t, tool, mode, rec)
}

// assertDisableApplied performs the authorized disable and checks the state and
// the recorded authorization.
func assertDisableApplied(t *testing.T, tool *GoalTool, mode *coregoal.GoalMode) {
	t.Helper()
	out, err := tool.Execute(`{"action":"update","verifyCommand":""}`)
	if err != nil {
		t.Fatalf("authorized disable: %v", err)
	}
	if !strings.Contains(out, "disabled") || !strings.Contains(out, "confirmedBy") {
		t.Fatalf("disable output must name the authorization, got %q", out)
	}
	live := mode.GetGoal().Goal
	if live == nil || live.VerifyCommand != nil || !live.VerifyDisabled {
		t.Fatalf("goal after disable = %+v, want no command and verification disabled", live)
	}
	if len(live.Confirmations) != 1 || live.Confirmations[0].Op != coregoal.MutationVerifyDisable {
		t.Fatalf("confirmation not recorded on the goal: %+v", live.Confirmations)
	}
}

// assertEvidenceOnlyCompletion closes the goal on recorded evidence and proves
// the recorded command was NOT re-run.
func assertEvidenceOnlyCompletion(t *testing.T, tool *GoalTool, mode *coregoal.GoalMode, rec *verifyRecorder) {
	t.Helper()
	res, err := tool.ExecuteWithResult(`{"action":"update","status":"complete","reason":"recorded gates passed earlier: make check 113.56s, E2E 150.534s"}`)
	if err != nil {
		t.Fatalf("evidence-only completion: %v", err)
	}
	if !res.StopTurn {
		t.Error("completion must stop the turn")
	}
	if rec.Calls() != 0 {
		t.Fatalf("verify command ran %d time(s); a user-authorized evidence-only closure must not rerun it", rec.Calls())
	}
	if !strings.Contains(res.Output, "disabled by user confirmation") {
		t.Fatalf("completion must cite the authorization, got %q", res.Output)
	}
	if mode.GetGoal().Goal != nil {
		t.Fatal("goal must be closed")
	}
}

// TestDisableVerifyCommand_RefusedWithoutUser leaves the gate intact when there
// is no user (or the user declines): automatic recovery must never weaken it.
func TestDisableVerifyCommand_RefusedWithoutUser(t *testing.T) {
	for name, confirm := range map[string]MutationConfirmer{
		"no interactive user": nil,
		"user declines":       rejectingUser(),
	} {
		t.Run(name, func(t *testing.T) {
			tool, mode, _ := disabledVerifyFixture(t)
			tool.Confirm = confirm

			_, err := tool.Execute(`{"action":"update","verifyCommand":""}`)
			if err == nil {
				t.Fatal("disable without authorization must be refused")
			}
			live := mode.GetGoal().Goal
			if live == nil || live.VerifyCommand == nil || live.VerifyDisabled {
				t.Fatalf("gate weakened without authorization: %+v", live)
			}
			if len(live.Confirmations) != 0 {
				t.Fatalf("refused disable recorded a confirmation: %+v", live.Confirmations)
			}
		})
	}
}

// TestDisableVerifyCommand_SurvivesReplay: the disabled state and its
// authorization are durable, so a session restart cannot silently re-arm the
// command.
func TestDisableVerifyCommand_SurvivesReplay(t *testing.T) {
	store := coregoal.NewFileEventStore(filepath.Join(t.TempDir(), "goal-events.jsonl"))
	mode := coregoal.NewGoalMode(store, nil, nil, nil)
	command := "go test ./... -count=1"
	if _, err := mode.CreateGoal(coregoal.CreateGoalInput{Objective: "durable disable", VerifyCommand: &command}, coregoal.GoalActorUser); err != nil {
		t.Fatal(err)
	}
	confirmation := coregoal.NewMutationConfirmation(
		coregoal.MutationRequest{Op: coregoal.MutationVerifyDisable, GoalID: mode.GetGoal().Goal.GoalID}, coregoal.GoalActorUser)
	if _, err := mode.ClearVerifyCommand(command, confirmation, coregoal.GoalActorModel); err != nil {
		t.Fatal(err)
	}

	replayed := coregoal.NewGoalMode(store, nil, nil, nil)
	if err := replayed.Replay(); err != nil {
		t.Fatal(err)
	}
	got := replayed.GetGoal().Goal
	if got == nil || got.VerifyCommand != nil || !got.VerifyDisabled {
		t.Fatalf("replayed goal = %+v, want verification still disabled", got)
	}
	if got.Confirmations == nil || len(got.Confirmations) != 1 {
		t.Fatalf("replayed confirmations = %+v, want the authorization", got.Confirmations)
	}
}

// TestClearVerifyCommand_CompareAndSwap: a stale command must not be cleared.
func TestClearVerifyCommand_CompareAndSwap(t *testing.T) {
	mode := coregoal.NewGoalMode(nil, nil, nil, nil)
	command := "go test ./... -count=1"
	if _, err := mode.CreateGoal(coregoal.CreateGoalInput{Objective: "cas", VerifyCommand: &command}, coregoal.GoalActorUser); err != nil {
		t.Fatal(err)
	}
	confirmation := coregoal.NewMutationConfirmation(coregoal.MutationRequest{Op: coregoal.MutationVerifyDisable}, coregoal.GoalActorUser)
	if _, err := mode.ClearVerifyCommand("go test ./other -count=1", confirmation, coregoal.GoalActorModel); err == nil {
		t.Fatal("stale expected command must be rejected")
	}
	if got := mode.GetGoal().Goal; got == nil || got.VerifyCommand == nil {
		t.Fatalf("stale clear changed the command: %+v", got)
	}
}

// TestDisableVerifyCommand_ThenTimeoutUpdateRejected: once verification is
// disabled there is nothing to update, and the tool says so instead of reviving
// the gate implicitly.
func TestDisableVerifyCommand_ThenTimeoutUpdateRejected(t *testing.T) {
	tool, _, _ := disabledVerifyFixture(t)
	if _, err := tool.Execute(`{"action":"update","verifyCommand":""}`); err != nil {
		t.Fatalf("disable: %v", err)
	}
	_, err := tool.Execute(`{"action":"update","verifyCommand":"go test ./internal/e2e -count=1 -timeout 60m"}`)
	if err == nil || !strings.Contains(err.Error(), "no verifyCommand") {
		t.Fatalf("update after disable = %v, want a no-command error", err)
	}
}

// verifyRecorder implements goal.CommandVerifier and counts executions, so a
// test can prove a closure did NOT re-run the recorded command.
type verifyRecorder struct {
	ok     bool
	output string
	calls  int
}

func (v *verifyRecorder) Verify(_ context.Context, _ string) coregoal.VerifyOutcome {
	v.calls++
	return coregoal.VerifyOutcome{Output: v.output, OK: v.ok, DurationMs: 5, TimeoutMs: 120000}
}

// Calls reports how many times the verify command was executed.
func (v *verifyRecorder) Calls() int { return v.calls }
