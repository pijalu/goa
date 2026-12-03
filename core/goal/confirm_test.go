// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestMutationRequestDescribe pins the confirmation prompt text: it must state
// the operation AND the exact goal, so the user knows precisely what the
// authorization covers (bugs.md: "The confirmation should identify the exact
// goal ID and requested mutation").
func TestMutationRequestDescribe(t *testing.T) {
	tests := []struct {
		name string
		req  MutationRequest
		want []string
		deny []string
	}{
		{
			name: "cancel active goal",
			req:  MutationRequest{Op: MutationCancel, GoalID: "goal-abc123", Name: "minty.otter", Detail: "objective: ship it"},
			want: []string{"cancel the active goal", `"minty.otter"`, "goal-abc123", "ship it"},
		},
		{
			name: "cancel all",
			req:  MutationRequest{Op: MutationCancelAll, GoalID: "goal-abc123", Name: "minty.otter"},
			want: []string{"delete every queued goal", "goal-abc123"},
		},
		{
			name: "queue-only wipe",
			req:  MutationRequest{Op: MutationCancelAll},
			want: []string{"delete every queued goal"},
			deny: []string{"the active goal"},
		},
		{
			name: "verify disable",
			req:  MutationRequest{Op: MutationVerifyDisable, GoalID: "goal-abc123", Name: "minty.otter", Detail: "drop: go test ./..."},
			want: []string{"disable the goal's verification command", "goal-abc123", "go test ./..."},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.req.Describe()
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("Describe() = %q, want substring %q", got, want)
				}
			}
			for _, deny := range tc.deny {
				if strings.Contains(got, deny) {
					t.Errorf("Describe() = %q, must not contain %q", got, deny)
				}
			}
		})
	}
}

// TestRecordConfirmationBindsOpAndGoal: a confirmation can only describe the
// operation and goal it was created for — the actor cannot widen its scope.
func TestRecordConfirmationBindsOpAndGoal(t *testing.T) {
	mode := NewGoalMode(nil, nil, nil, nil)
	snap, err := mode.CreateGoal(CreateGoalInput{Objective: "scoped"}, GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	req := MutationRequest{Op: MutationVerifyDisable, GoalID: snap.GoalID, Name: snap.Name, Detail: "off"}
	c := NewMutationConfirmation(req, GoalActorUser)
	if c.Op != MutationVerifyDisable || c.GoalID != snap.GoalID || c.ID == "" || c.ConfirmedAt.IsZero() {
		t.Fatalf("confirmation = %+v, want it bound to the request", c)
	}
	mode.RecordConfirmation(c)

	// Only the recorded op is reported as authorized.
	if got := mode.Confirmation(MutationVerifyDisable); got == nil || got.ID != c.ID {
		t.Fatalf("Confirmation(verify_disable) = %+v", got)
	}
	if got := mode.Confirmation(MutationCancel); got != nil {
		t.Fatalf("Confirmation(cancel) = %+v, want nil (never authorized)", got)
	}

	// An unnamed goal ID is filled in from the live goal, so the citation names
	// a concrete goal rather than a generic "the active goal".
	if !strings.Contains(c.Cite(), snap.GoalID) {
		t.Fatalf("Cite() = %q, want the goal ID", c.Cite())
	}
}

// TestRecordConfirmationPersistsEvenWhenUnnamedGoal: recording without an
// explicit goal ID attaches to the live goal.
func TestRecordConfirmationAttachesToLiveGoal(t *testing.T) {
	mode := NewGoalMode(nil, nil, nil, nil)
	snap, err := mode.CreateGoal(CreateGoalInput{Objective: "anon"}, GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	mode.RecordConfirmation(NewMutationConfirmation(MutationRequest{Op: MutationCancelAll}, GoalActorUser))
	live := mode.GetGoal().Goal
	if live == nil || len(live.Confirmations) != 1 {
		t.Fatalf("snapshot confirmations = %+v", live)
	}
	if live.Confirmations[0].GoalID != snap.GoalID {
		t.Fatalf("confirmation goal = %q, want %q", live.Confirmations[0].GoalID, snap.GoalID)
	}
}

// TestRecordConfirmationSurvivesReplayOfActiveGoal keeps the citation available
// after a session restart.
func TestRecordConfirmationSurvivesReplayOfActiveGoal(t *testing.T) {
	store := NewFileEventStore(filepath.Join(t.TempDir(), "goal-events.jsonl"))
	mode := NewGoalMode(store, nil, nil, nil)
	snap, err := mode.CreateGoal(CreateGoalInput{Objective: "durable"}, GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	c := NewMutationConfirmation(MutationRequest{Op: MutationReplace, GoalID: snap.GoalID, Name: snap.Name}, GoalActorUser)
	mode.RecordConfirmation(c)

	replayed := NewGoalMode(store, nil, nil, nil)
	if err := replayed.Replay(); err != nil {
		t.Fatal(err)
	}
	got := replayed.GetGoal().Goal
	if got == nil || len(got.Confirmations) != 1 || got.Confirmations[0].ID != c.ID {
		t.Fatalf("replayed confirmations = %+v, want %s", got, c.ID)
	}
}
