// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"context"
	"testing"
	"time"
)

// timeoutVerifier implements CommandVerifier and the optional
// SetVerifyTimeout live-update hook, recording the last bound it received.
type timeoutVerifier struct {
	fakeVerifier
	lastTimeout time.Duration
	sets        int
}

func (v *timeoutVerifier) SetVerifyTimeout(d time.Duration) {
	v.lastTimeout = d
	v.sets++
}

// TestSetVerifyTimeout_ForwardsToVerifier covers the live-update path used by
// /config:set goals.verify_timeout: the bound reaches a verifier that
// supports it, and is a no-op for verifiers that do not (startup-bound) or
// when nothing is wired.
func TestSetVerifyTimeout_ForwardsToVerifier(t *testing.T) {
	tv := &timeoutVerifier{}
	m := gatedMode(t, DoneGateEvidence)
	m.SetVerifier(tv, true)

	m.SetVerifyTimeout(10 * time.Minute)
	if tv.sets != 1 || tv.lastTimeout != 10*time.Minute {
		t.Fatalf("SetVerifyTimeout(10m): sets=%d last=%v, want 1 forward of 10m", tv.sets, tv.lastTimeout)
	}

	// A verifier without the optional method must not break the update.
	m.SetVerifier(&fakeVerifier{ok: true}, true)
	m.SetVerifyTimeout(time.Minute) // must not panic
	if tv.sets != 1 {
		t.Errorf("unsupported verifier must not receive the update, sets=%d", tv.sets)
	}

	// No verifier wired: no panic.
	empty := gatedMode(t, DoneGateEvidence)
	empty.SetVerifyTimeout(time.Minute)
}

// TestSetVerifyTimeout_ThenVerifyUsesVerifier ensures the push does not
// disturb the gate: after a live bound change the recorded verify command
// still runs through the verifier at completion.
func TestSetVerifyTimeout_ThenVerifyUsesVerifier(t *testing.T) {
	tv := &timeoutVerifier{fakeVerifier: fakeVerifier{ok: true, output: "ok"}}
	m := gatedMode(t, DoneGateEvidence)
	m.SetVerifier(tv, true)
	m.SetVerifyTimeout(30 * time.Minute)

	cmd := "go test ./..."
	if _, err := m.CreateGoal(CreateGoalInput{
		Objective:           "green build",
		CompletionCriterion: ptrString("go test ./... passes"),
		VerifyCommand:       &cmd,
		Replace:             true,
	}, GoalActorUser); err != nil {
		t.Fatal(err)
	}
	res, err := m.RequestComplete(context.Background(), completeEvidence(), GoalActorModel)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != CompleteClosed {
		t.Fatalf("verifier ok: completion must close, got %v", res.Outcome)
	}
	if len(tv.calls) != 1 || tv.calls[0] != cmd {
		t.Fatalf("verify calls = %v, want [%q]", tv.calls, cmd)
	}
}

// recordingBoundedVerifier implements both Verify and the optional
// BoundedVerifier so the per-goal bound is observable.
type recordingBoundedVerifier struct {
	fakeVerifier
	bound time.Duration
	sets  int
}

func (v *recordingBoundedVerifier) VerifyBounded(_ context.Context, command string, bound time.Duration) VerifyOutcome {
	v.bound = bound
	v.sets++
	return v.Verify(context.Background(), command)
}

// TestRunVerifyCommand_UsesGoalBound pins the /goal:verify audit surface to the
// same per-goal wrapper bound as the completion gate.
func TestRunVerifyCommand_UsesGoalBound(t *testing.T) {
	m := gatedMode(t, DoneGateEvidence)
	verifier := &recordingBoundedVerifier{fakeVerifier: fakeVerifier{ok: true, output: "ok"}}
	m.SetVerifier(verifier, true)
	command := "make check && go test ./internal/e2e -count=1 -timeout 25m"
	if _, err := m.CreateGoal(CreateGoalInput{Objective: "audit", VerifyCommand: &command, Replace: true}, GoalActorUser); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetGoalVerifyTimeout(20*time.Minute, GoalActorModel); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.RunVerifyCommand(context.Background()); err != nil {
		t.Fatalf("RunVerifyCommand: %v", err)
	}
	if verifier.sets != 1 || verifier.bound != 20*time.Minute {
		t.Fatalf("bounded calls=%d bound=%s, want one call at 20m", verifier.sets, verifier.bound)
	}
}

// TestSetGoalVerifyTimeout_RejectsInactiveGoal: a parked goal cannot have its
// bound changed behind the user's back.
func TestSetGoalVerifyTimeout_RejectsInactiveGoal(t *testing.T) {
	m := gatedMode(t, DoneGateEvidence)
	if _, err := m.PauseGoal(GoalReasonInput{}, GoalActorUser); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetGoalVerifyTimeout(time.Minute, GoalActorModel); err == nil {
		t.Fatal("paused goal must reject a bound change")
	}
}

// TestSetGoalVerifyTimeout_ZeroClearsOverride keeps one representation of "no
// override".
func TestSetGoalVerifyTimeout_ZeroClearsOverride(t *testing.T) {
	m := gatedMode(t, DoneGateEvidence)
	if _, err := m.SetGoalVerifyTimeout(time.Minute, GoalActorModel); err != nil {
		t.Fatal(err)
	}
	if got := m.GetGoal().Goal.VerifyTimeoutMs; got == nil {
		t.Fatal("bound not stored")
	}
	if _, err := m.SetGoalVerifyTimeout(0, GoalActorModel); err != nil {
		t.Fatal(err)
	}
	if got := m.GetGoal().Goal.VerifyTimeoutMs; got != nil {
		t.Fatalf("zero must clear the override, got %d", *got)
	}
}
