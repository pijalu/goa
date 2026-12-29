// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/core/goal"
)

// syncTeamOverlaySpy is a race-safe TeamOverlayManager spy for tests that run
// Drive on a background goroutine while cancelling goals on the test goroutine.
type syncTeamOverlaySpy struct {
	mu      sync.Mutex
	applied []string
	removed int
}

func (s *syncTeamOverlaySpy) ApplyOverlay(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.applied = append(s.applied, name)
	return nil
}

func (s *syncTeamOverlaySpy) RemoveOverlay() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removed++
	return nil
}

func (s *syncTeamOverlaySpy) counts() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.applied), s.removed
}

func waitOverlayRemovedCount(s *syncTeamOverlaySpy, want int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, rem := s.counts(); rem == want {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, rem := s.counts()
	return rem == want
}

// TestGoalDriver_TeamOverlayRemovedWhenPausedGoalCancelledWithoutDriveLoop
// reproduces the e2e turn-budget leak: a team-bound goal applied its overlay,
// paused, and was then cancelled via Mode.CancelGoal while no Drive loop was
// running (Start refuses to start for a non-active goal). The overlay must be
// removed when the goal record is cleared, not left governing the session.
func TestGoalDriver_TeamOverlayRemovedWhenPausedGoalCancelledWithoutDriveLoop(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	if _, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "bound work", Team: "alpha"}, goal.GoalActorUser); err != nil {
		t.Fatalf("CreateGoal: %v", err)
	}
	overlay := &syncTeamOverlaySpy{}
	driver := &GoalDriver{Agent: &fakeAgent{errAfter: 1}, Mode: mode, TeamOverlay: overlay}

	_ = driver.Drive(context.Background()) // agent errors on turn 1 -> goal pauses

	g := mode.GetGoal().Goal
	if g == nil || g.Status != goal.GoalPaused {
		t.Fatalf("expected paused goal before cancel, got %+v", g)
	}
	if applied, removed := overlay.counts(); applied != 1 || removed != 0 {
		t.Fatalf("before cancel applied=%d removed=%d, want applied=1 removed=0", applied, removed)
	}

	if _, err := mode.CancelGoal(goal.GoalActorUser); err != nil {
		t.Fatalf("CancelGoal: %v", err)
	}
	if !waitOverlayRemovedCount(overlay, 1, 1500*time.Millisecond) {
		_, removed := overlay.counts()
		t.Fatalf("overlay not removed after cancelling paused goal (no drive loop running): removed=%d want=1", removed)
	}
	// Removal must be idempotent even if a later sync runs.
	driver.Stop()
	if _, removed := overlay.counts(); removed != 1 {
		t.Fatalf("overlay removed %d times, want exactly 1", removed)
	}
}

type blockingTurnAgent struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingTurnAgent) Run(ctx context.Context, _ string) error {
	b.once.Do(func() { close(b.started) })
	select {
	case <-b.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// TestGoalDriver_TeamOverlayRemovedWhenGoalCancelledDuringInFlightTurn verifies
// cancellation tears down the goal overlay synchronously (while the in-flight
// turn is still blocked inside Agent.Run), not on a future loop iteration.
func TestGoalDriver_TeamOverlayRemovedWhenGoalCancelledDuringInFlightTurn(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	if _, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "cancel mid turn", Team: "alpha"}, goal.GoalActorUser); err != nil {
		t.Fatalf("CreateGoal: %v", err)
	}
	overlay := &syncTeamOverlaySpy{}
	agent := &blockingTurnAgent{started: make(chan struct{}), release: make(chan struct{})}
	driver := &GoalDriver{Agent: agent, Mode: mode, TeamOverlay: overlay}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = driver.Drive(ctx)
	}()

	select {
	case <-agent.started:
	case <-time.After(2 * time.Second):
		close(agent.release)
		t.Fatal("drive loop never entered Agent.Run")
	}

	if _, err := mode.CancelGoal(goal.GoalActorUser); err != nil {
		close(agent.release)
		t.Fatalf("CancelGoal: %v", err)
	}
	// The overlay must be gone before the in-flight turn finishes.
	if !waitOverlayRemovedCount(overlay, 1, 1500*time.Millisecond) {
		close(agent.release)
		<-done
		_, removed := overlay.counts()
		t.Fatalf("overlay still active during in-flight turn after CancelGoal: removed=%d want=1", removed)
	}

	close(agent.release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Drive did not exit after agent returned")
	}
	if _, removed := overlay.counts(); removed != 1 {
		t.Fatalf("after Drive exit overlay removed=%d, want exactly 1", removed)
	}
}

// TestGoalDriver_TeamOverlayRemovedWhenGoalCompletedInsideDriveTurn verifies a
// model goal completion inside Agent.Run tears the overlay down even though
// driveOneTurn sees current == nil after runTurn and exits without another
// loop-head iteration.
func TestGoalDriver_TeamOverlayRemovedWhenGoalCompletedInsideDriveTurn(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	if _, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "complete inline", Team: "alpha"}, goal.GoalActorUser); err != nil {
		t.Fatalf("CreateGoal: %v", err)
	}
	overlay := &syncTeamOverlaySpy{}
	agent := &fakeAgentThatCompletes{mode: mode}
	driver := &GoalDriver{Agent: agent, Mode: mode, TeamOverlay: overlay}

	if err := driver.Drive(context.Background()); err != nil {
		t.Fatalf("Drive: %v", err)
	}
	if mode.GetGoal().Goal != nil {
		t.Fatalf("expected goal record cleared by MarkComplete")
	}
	if _, removed := overlay.counts(); removed != 1 {
		t.Fatalf("overlay removed=%d after goal completed inside drive turn, want 1", removed)
	}
}
