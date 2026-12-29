// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"context"
	"testing"
	"time"
)

type observerSeenState struct {
	hasGoal bool
	status  GoalStatus
}

func runObserverLifecycleSequence(m *GoalMode) []error {
	reason := "evidence recorded"
	return []error{
		errOf(m.CreateGoal(CreateGoalInput{Objective: "first", Team: "alpha"}, GoalActorUser)),
		errOf(m.CancelGoal(GoalActorUser)),
		errOf(m.CreateGoal(CreateGoalInput{Objective: "second"}, GoalActorUser)),
		errOf(m.MarkComplete(GoalReasonInput{}, GoalActorModel)),
		errOf(m.CreateGoal(CreateGoalInput{Objective: "third"}, GoalActorUser)),
		errOf(m.RequestComplete(context.Background(), GoalReasonInput{Reason: &reason}, GoalActorModel)),
	}
}

func errOf(_ interface{}, err error) error { return err }

func recordSeenState(observed *[]observerSeenState, m *GoalMode) {
	snap := m.GetGoal().Goal
	if snap == nil {
		*observed = append(*observed, observerSeenState{})
		return
	}
	*observed = append(*observed, observerSeenState{hasGoal: true, status: snap.Status})
	_ = m.GetActiveGoal()
}

// TestGoalMode_StateObserverRunsUnlockedWithPostTransitionState verifies the
// lifecycle state observer runs synchronously AFTER GoalMode.mu is released
// (so a callback may call GetGoal/GetActiveGoal without self-deadlocking) and
// observes the post-transition state on create, cancel, complete, and
// RequestComplete.
func TestGoalMode_StateObserverRunsUnlockedWithPostTransitionState(t *testing.T) {
	m := NewGoalMode(nil, nil, nil, nil)
	m.SetDoneGate(DoneGateOff)

	observed := make([]observerSeenState, 0, 8)
	m.SetStateObserver(func() {
		// Re-enter the mode on the same goroutine: would deadlock on the
		// non-reentrant RWMutex if the observer ran while m.mu was held.
		recordSeenState(&observed, m)
	})

	var errs []error
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		errs = runObserverLifecycleSequence(m)
	}()

	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock: state observer ran while holding GoalMode.mu")
	}
	for i, err := range errs {
		if err != nil {
			t.Fatalf("lifecycle step %d error: %v", i, err)
		}
	}

	want := []observerSeenState{
		{hasGoal: true, status: GoalActive},
		{},
		{hasGoal: true, status: GoalActive},
		{},
		{hasGoal: true, status: GoalActive},
		{},
	}
	if len(observed) != len(want) {
		t.Fatalf("observer calls = %d (%+v), want %d (%+v)", len(observed), observed, len(want), want)
	}
	for i := range want {
		if observed[i] != want[i] {
			t.Fatalf("observation[%d] = %+v, want %+v (all=%+v)", i, observed[i], want[i], observed)
		}
	}
}

// TestGoalMode_StateObserverConcurrentLifecycleAndReads exercises concurrent
// cancellations/creations and observer callbacks under -race without deadlock
// or torn state.
func TestGoalMode_StateObserverConcurrentLifecycleAndReads(t *testing.T) {
	m := NewGoalMode(nil, nil, nil, nil)
	m.SetStateObserver(func() {
		_ = m.GetGoal().Goal
		_ = m.GetActiveGoal()
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 30; i++ {
			_, _ = m.CreateGoal(CreateGoalInput{Objective: "work", Team: "alpha", Replace: true}, GoalActorUser)
			_, _ = m.PauseActiveGoal(GoalReasonInput{}, GoalActorUser)
			_, _ = m.ResumeGoal(GoalReasonInput{}, GoalActorUser)
			_, _ = m.CancelGoal(GoalActorUser)
		}
	}()
	go func() {
		for i := 0; i < 30; i++ {
			_ = m.GetGoal()
		}
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("concurrent lifecycle mutations deadlocked")
	}
}
