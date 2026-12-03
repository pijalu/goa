// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"context"
	"strings"
	"testing"
	"time"

	coregoal "github.com/pijalu/goa/core/goal"
)

// boundedVerifier records the bound it was handed and returns a scripted
// outcome, so a test can prove the goal's own wrapper limit reached execution.
type boundedVerifier struct {
	bound   time.Duration
	calls   int
	outcome coregoal.VerifyOutcome
}

func (v *boundedVerifier) Verify(_ context.Context, _ string) coregoal.VerifyOutcome {
	v.calls++
	return v.outcome
}

func (v *boundedVerifier) VerifyBounded(_ context.Context, _ string, bound time.Duration) coregoal.VerifyOutcome {
	v.calls++
	v.bound = bound
	return v.outcome
}

// verifyTimeoutTool builds an active goal with a verify command and the given
// model-facing ceiling for the outer bound.
func verifyTimeoutTool(t *testing.T, verifyCommand string) (*GoalTool, *coregoal.GoalMode, *boundedVerifier) {
	t.Helper()
	mode := coregoal.NewGoalMode(nil, nil, nil, nil)
	mode.SetDoneGate(coregoal.DoneGateEvidence)
	verifier := &boundedVerifier{outcome: coregoal.VerifyOutcome{OK: true, Output: "ok", DurationMs: 10, TimeoutMs: 1000}}
	mode.SetVerifier(verifier, true)
	criterion := "final-tree gates pass"
	if _, err := mode.CreateGoal(coregoal.CreateGoalInput{
		Objective: "close the tracker goal", CompletionCriterion: &criterion, VerifyCommand: &verifyCommand,
	}, coregoal.GoalActorUser); err != nil {
		t.Fatal(err)
	}
	return &GoalTool{
		Mode:               mode,
		Confirm:            confirmingUser(nil),
		VerifyTimeoutLimit: func() time.Duration { return 60 * time.Minute },
	}, mode, verifier
}

// TestUpdateVerifyTimeout_SetsOuterBoundIndependently is the bugs.md case: the
// wrapper limit that rejected a completion must be adjustable on its own,
// without touching the inner `go test -timeout` and without a user confirmation
// (it is scope-preserving).
func TestUpdateVerifyTimeout_SetsOuterBoundIndependently(t *testing.T) {
	command := "make check && go test -tags e2e ./internal/e2e -count=1 -timeout 25m"
	tool, mode, verifier := verifyTimeoutTool(t, command)
	var prompts []coregoal.MutationRequest
	tool.Confirm = confirmingUser(&prompts)

	out, err := tool.Execute(`{"action":"update","verifyTimeout":"20m"}`)
	if err != nil {
		t.Fatalf("verifyTimeout update: %v", err)
	}
	if !strings.Contains(out, "20m") {
		t.Fatalf("output must state the new bound, got %q", out)
	}
	if len(prompts) != 0 {
		t.Fatalf("a scope-preserving bound change must not prompt, prompts = %+v", prompts)
	}
	live := mode.GetActiveGoal()
	if live.VerifyTimeoutMs == nil || *live.VerifyTimeoutMs != int64(20*time.Minute/time.Millisecond) {
		t.Fatalf("recorded bound = %v, want 20m", live.VerifyTimeoutMs)
	}
	if live.VerifyCommand == nil || *live.VerifyCommand != command {
		t.Fatalf("bound change must not touch the command, got %v", live.VerifyCommand)
	}

	// The bound reaches the verifier on the next completion.
	if _, err := tool.Execute(`{"action":"update","status":"complete","reason":"gates passed earlier"}`); err != nil {
		t.Fatalf("completion: %v", err)
	}
	if verifier.bound != 20*time.Minute {
		t.Fatalf("verifier bound = %s, want 20m", verifier.bound)
	}
}

// TestUpdateVerifyTimeout_RejectsOverCeiling keeps the CEILING host-controlled:
// the model cannot buy itself an unbounded verification run.
func TestUpdateVerifyTimeout_RejectsOverCeiling(t *testing.T) {
	tool, mode, _ := verifyTimeoutTool(t, "go test ./... -count=1 -timeout 25m")
	_, err := tool.Execute(`{"action":"update","verifyTimeout":"2h"}`)
	if err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("over-ceiling bound error = %v, want the ceiling in the message", err)
	}
	if got := mode.GetActiveGoal(); got.VerifyTimeoutMs != nil {
		t.Fatalf("rejected bound was recorded: %v", got.VerifyTimeoutMs)
	}
	for _, bad := range []string{"soon", "0s", "-5m"} {
		if _, err := tool.Execute(`{"action":"update","verifyTimeout":"` + bad + `"}`); err == nil {
			t.Fatalf("bound %q must be rejected", bad)
		}
	}
}

// TestVerifyTimeoutFailureReportsLimitAndElapsed: a timeout rejection must name
// the configured limit and the elapsed time, so the user can raise the bound
// instead of chasing a phantom failure.
func TestVerifyTimeoutFailureReportsLimitAndElapsed(t *testing.T) {
	tool, _, verifier := verifyTimeoutTool(t, "make check && go test ./internal/e2e -count=1 -timeout 25m")
	verifier.outcome = coregoal.VerifyOutcome{
		OK:         false,
		Output:     "partial output\n[verify command timed out]",
		TimedOut:   true,
		TimeoutMs:  (2 * time.Minute).Milliseconds(),
		DurationMs: (2 * time.Minute).Milliseconds(),
	}

	res, err := tool.ExecuteWithResult(`{"action":"update","status":"complete","reason":"gates passed"}`)
	if err != nil {
		t.Fatalf("completion: %v", err)
	}
	for _, want := range []string{"TIMED OUT", "2m0s", "configured limit", "verifyTimeout"} {
		if !strings.Contains(res.Output, want) {
			t.Fatalf("timeout rejection must mention %q, got:\n%s", want, res.Output)
		}
	}
	if res.StopTurn {
		t.Error("a first timeout failure must not stop the turn")
	}
}

// TestVerifyTimeoutBoundSurvivesQueueRoundTrip: postponing or re-queueing a goal
// keeps its bound, otherwise the setting silently reverts at the worst moment.
func TestVerifyTimeoutBoundSurvivesQueueRoundTrip(t *testing.T) {
	command := "go test ./... -count=1 -timeout 25m"
	tool, _, _ := verifyTimeoutTool(t, command)
	if _, err := tool.Execute(`{"action":"update","verifyTimeout":"20m"}`); err != nil {
		t.Fatalf("bound update: %v", err)
	}
	q := &fakeQueue{}
	tool.Queue = q
	if _, err := tool.Execute(`{"action":"postpone"}`); err != nil {
		t.Fatalf("postpone: %v", err)
	}
	queued, _ := q.Read()
	if len(queued) != 1 || queued[0].VerifyTimeoutMs == nil {
		t.Fatalf("queued goal = %+v, want the bound carried", queued)
	}
	if *queued[0].VerifyTimeoutMs != int64(20*time.Minute/time.Millisecond) {
		t.Fatalf("queued bound = %d, want 20m", *queued[0].VerifyTimeoutMs)
	}
}

// TestCreateWithVerifyTimeout: a goal may carry its own bound from creation.
func TestCreateWithVerifyTimeout(t *testing.T) {
	mode := coregoal.NewGoalMode(nil, nil, nil, nil)
	tool := &GoalTool{Mode: mode, Confirm: confirmingUser(nil), CreateAllowed: func() bool { return true },
		VerifyTimeoutLimit: func() time.Duration { return 60 * time.Minute }}
	if _, err := tool.Execute(`{"action":"create","objective":"long suite","verifyCommand":"make check","verifyTimeout":"30m"}`); err != nil {
		t.Fatalf("create with bound: %v", err)
	}
	live := mode.GetActiveGoal()
	if live.VerifyTimeoutMs == nil || *live.VerifyTimeoutMs != int64(30*time.Minute/time.Millisecond) {
		t.Fatalf("created bound = %v, want 30m", live.VerifyTimeoutMs)
	}
}
