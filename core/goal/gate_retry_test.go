// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"context"
	"strings"
	"testing"
	"time"
)

// timeoutVerifierScript returns TimedOut outcomes and counts runs, so a test can
// prove a repeats request did NOT execute the command again.
type timeoutVerifierScript struct {
	calls int
}

func (v *timeoutVerifierScript) Verify(_ context.Context, _ string) VerifyOutcome {
	v.calls++
	return VerifyOutcome{
		OK:         false,
		Output:     "partial\n[verify command timed out]",
		TimedOut:   true,
		TimeoutMs:  (2 * time.Minute).Milliseconds(),
		DurationMs: (2 * time.Minute).Milliseconds(),
	}
}

// TestComplete_DoesNotRetryUnchangedTimedOutCommand is the bugs.md requirement:
// after the wrapper limit already caused a rejection, the SAME command at the
// SAME bound must not run again — the model is told to raise the bound or change
// the command instead.
func TestComplete_DoesNotRetryUnchangedTimedOutCommand(t *testing.T) {
	mode := NewGoalMode(nil, nil, nil, nil)
	mode.SetDoneGate(DoneGateEvidence)
	verifier := &timeoutVerifierScript{}
	mode.SetVerifier(verifier, true)
	command := "make check && go test ./internal/e2e -count=1 -timeout 25m"
	criterion := "final-tree gates pass"
	if _, err := mode.CreateGoal(CreateGoalInput{
		Objective: "close the tracker goal", CompletionCriterion: &criterion, VerifyCommand: &command, Replace: true,
	}, GoalActorUser); err != nil {
		t.Fatal(err)
	}

	first, err := mode.RequestComplete(context.Background(), completeEvidence(), GoalActorModel)
	if err != nil {
		t.Fatalf("first complete: %v", err)
	}
	assertFirstTimeoutFailure(t, first, verifier)

	second, err := mode.RequestComplete(context.Background(), completeEvidence(), GoalActorModel)
	if err != nil {
		t.Fatalf("second complete: %v", err)
	}
	if second.Outcome != CompleteVerifyFailed || second.Failure == nil {
		t.Fatalf("second outcome = %+v, want a failure", second)
	}
	if verifier.calls != 1 {
		t.Fatalf("unchanged command was re-run (%d calls); it must be refused without executing", verifier.calls)
	}
	msg := BuildVerifyFailureMessage(second)
	for _, want := range []string{"NOT re-run", "verifyTimeout", "2m0s"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("refusal message must mention %q, got:\n%s", want, msg)
		}
	}
	if mode.GetActiveGoal() == nil {
		t.Fatal("the refused retry must leave the goal active")
	}
}

// assertFirstTimeoutFailure checks the first run really executed once and was
// rejected by the wrapper bound.
func assertFirstTimeoutFailure(t *testing.T, first CompleteResult, verifier *timeoutVerifierScript) {
	t.Helper()
	if first.Failure == nil || !first.Failure.TimedOut {
		t.Fatalf("first outcome = %+v, want a timeout failure", first)
	}
	if verifier.calls != 1 {
		t.Fatalf("first complete ran %d times, want 1", verifier.calls)
	}
}

// TestComplete_RetryAllowedAfterBoundOrCommandChange: raising the goal's bound
// (or changing the command) re-enables a run — the refusal is specific to an
// unchanged command+bound pair, not a permanent lockout.
func TestComplete_RetryAllowedAfterBoundOrCommandChange(t *testing.T) {
	mode := NewGoalMode(nil, nil, nil, nil)
	mode.SetDoneGate(DoneGateEvidence)
	verifier := &timeoutVerifierScript{}
	mode.SetVerifier(verifier, true)
	command := "go test ./internal/e2e -count=1 -timeout 25m"
	criterion := "E2E green"
	if _, err := mode.CreateGoal(CreateGoalInput{
		Objective: "close it", CompletionCriterion: &criterion, VerifyCommand: &command, Replace: true,
	}, GoalActorUser); err != nil {
		t.Fatal(err)
	}
	if _, err := mode.RequestComplete(context.Background(), completeEvidence(), GoalActorModel); err != nil {
		t.Fatal(err)
	}
	if verifier.calls != 1 {
		t.Fatalf("calls = %d, want 1", verifier.calls)
	}

	// Raise the bound: the same command is now allowed to run again.
	if _, err := mode.SetGoalVerifyTimeout(30*time.Minute, GoalActorModel); err != nil {
		t.Fatal(err)
	}
	if _, err := mode.RequestComplete(context.Background(), completeEvidence(), GoalActorModel); err != nil {
		t.Fatal(err)
	}
	if verifier.calls != 2 {
		t.Fatalf("calls after raising the bound = %d, want 2", verifier.calls)
	}
}

// TestComplete_NoRetryRefusalWithoutTimeoutFailure: a plain non-zero exit is
// still retryable (the model may have fixed the failure), so the refusal must be
// scoped to timeout rejections.
func TestComplete_NoRetryRefusalWithoutTimeoutFailure(t *testing.T) {
	mode := NewGoalMode(nil, nil, nil, nil)
	mode.SetDoneGate(DoneGateEvidence)
	verifier := &fakeVerifier{ok: false, output: "FAIL: something"}
	mode.SetVerifier(verifier, true)
	command := "go test ./... -count=1"
	criterion := "tests pass"
	if _, err := mode.CreateGoal(CreateGoalInput{
		Objective: "green", CompletionCriterion: &criterion, VerifyCommand: &command, Replace: true,
	}, GoalActorUser); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := mode.RequestComplete(context.Background(), completeEvidence(), GoalActorModel); err != nil {
			t.Fatalf("complete %d: %v", i, err)
		}
	}
	if len(verifier.calls) != 2 {
		t.Fatalf("failed-but-not-timed-out command ran %d times, want 2 (retry allowed)", len(verifier.calls))
	}
}
