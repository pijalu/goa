// SPDX-License-Identifier: GPL-3.0-or-later

package goal

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestGoalModeCompletionReviewGatesBeforeDoneGateChallenge(t *testing.T) {
	m := NewGoalMode(nil, nil, nil, nil)
	m.SetDoneGate(DoneGateVerify)
	crit := "all tests pass"
	if _, err := m.CreateGoal(CreateGoalInput{Objective: "ship hardening", CompletionCriterion: &crit}, GoalActorUser); err != nil {
		t.Fatalf("CreateGoal: %v", err)
	}

	pass := false
	calls := 0
	m.SetCompletionReviewFunc(func(_ context.Context, in CompletionReviewInput) (bool, string, error) {
		calls++
		if in.Objective != "ship hardening" || in.Criterion != crit {
			t.Errorf("review input = %+v", in)
		}
		if !pass {
			return false, "missing nil guard in parser", nil
		}
		return true, "", nil
	})

	ev := "implemented and ran tests"
	res, err := m.RequestComplete(context.Background(), GoalReasonInput{Reason: &ev}, GoalActorModel)
	if err != nil {
		t.Fatalf("RequestComplete reject: %v", err)
	}
	if res.Outcome != CompleteVerifyFailed || res.Failure == nil || res.Failure.Kind != "team_review" {
		t.Fatalf("expected team_review rejection outcome, got %+v", res)
	}
	if !strings.Contains(res.Failure.Detail, "missing nil guard") || !strings.Contains(BuildVerifyFailureMessage(res), "missing nil guard") {
		t.Fatalf("rejection message missing reviewer rationale: %q", BuildVerifyFailureMessage(res))
	}
	if m.GetActiveGoal() == nil {
		t.Fatal("goal closed on review rejection")
	}
	if !strings.Contains(BuildVerifyFailureMessage(res), "missing nil guard") || strings.Contains(BuildVerifyFailureMessage(res), "completion judge") {
		t.Fatalf("team review rejection must not mislabel itself as judge: %q", BuildVerifyFailureMessage(res))
	}

	// Review passes now: because first call was rejected BEFORE challenge,
	// this call must receive CompleteChallenged (challenge not pre-consumed).
	pass = true
	res, err = m.RequestComplete(context.Background(), GoalReasonInput{Reason: &ev}, GoalActorModel)
	if err != nil || res.Outcome != CompleteChallenged {
		t.Fatalf("expected CompleteChallenged after review pass, got %+v err=%v", res, err)
	}

	// Next call proceeds through done-gate (review passes again, no stale dedupe).
	res, err = m.RequestComplete(context.Background(), GoalReasonInput{Reason: &ev}, GoalActorModel)
	if err != nil || res.Outcome != CompleteClosed {
		t.Fatalf("expected CompleteClosed, got %+v err=%v", res, err)
	}
	if calls != 3 {
		t.Fatalf("review calls = %d, want 3", calls)
	}
}

func TestGoalModeCompletionReviewErrorOrUserActorSemantics(t *testing.T) {
	m := NewGoalMode(nil, nil, nil, nil)
	m.SetDoneGate(DoneGateOff)
	if _, err := m.CreateGoal(CreateGoalInput{Objective: "obj"}, GoalActorUser); err != nil {
		t.Fatalf("CreateGoal: %v", err)
	}
	sentinel := errors.New("cancelled review")
	m.SetCompletionReviewFunc(func(context.Context, CompletionReviewInput) (bool, string, error) {
		return false, "", sentinel
	})
	ev := "done"
	if _, err := m.RequestComplete(context.Background(), GoalReasonInput{Reason: &ev}, GoalActorModel); !errors.Is(err, sentinel) {
		t.Fatalf("expected review error propagated, got %v", err)
	}
	if m.GetActiveGoal() == nil {
		t.Fatal("goal closed when review errored")
	}
	// User-actor completions are not model completion claims — not intercepted.
	m.SetCompletionReviewFunc(func(context.Context, CompletionReviewInput) (bool, string, error) {
		t.Fatal("review hook must not run for user actor")
		return false, "", nil
	})
	if res, err := m.RequestComplete(context.Background(), GoalReasonInput{Reason: &ev}, GoalActorUser); err != nil || res.Outcome != CompleteClosed {
		t.Fatalf("user completion: %+v err=%v", res, err)
	}
}
