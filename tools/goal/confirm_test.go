// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/core/goal"
)

// guardTool builds a tool with NO interactive user (headless default): every
// dangerous mutation must fail closed.
func guardTool(t *testing.T) (*GoalTool, *fakeQueue, goal.GoalSnapshot) {
	t.Helper()
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	q := &fakeQueue{}
	tool := &GoalTool{Mode: mode, CreateAllowed: func() bool { return true }, Queue: q}
	snap, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "ship the tracker"}, goal.GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.AppendGoal(goal.UpcomingGoalInput{Objective: "queued follow-up"}); err != nil {
		t.Fatal(err)
	}
	return tool, q, snap
}

// TestDangerousMutationsFailClosedWithoutUser is the core of the boundary: with
// no interactive user wired (headless/autonomous run), NOTHING dangerous is
// applied — the model cannot discard work or weaken the gate by itself.
func TestDangerousMutationsFailClosedWithoutUser(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "cancel active", input: `{"action":"cancel"}`},
		{name: "cancel current", input: `{"action":"cancel","goalId":"current"}`},
		{name: "cancel all", input: `{"action":"cancel","goalId":"all"}`},
		{name: "cancel queued", input: `{"action":"cancel","goalId":"q1"}`},
		{name: "replace active", input: `{"action":"create","objective":"do something else","replace":true}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tool, q, snap := guardTool(t)
			_, err := tool.Execute(tc.input)
			if err == nil {
				t.Fatal("dangerous mutation without a user must be refused")
			}
			if !strings.Contains(err.Error(), "confirmation") {
				t.Fatalf("error must explain the missing confirmation, got %v", err)
			}
			// State untouched: same active goal, queue intact.
			got := tool.Mode.GetGoal().Goal
			if got == nil || got.GoalID != snap.GoalID {
				t.Fatalf("active goal changed: %+v", got)
			}
			if queued, _ := q.Read(); len(queued) != 1 {
				t.Fatalf("queue changed: %+v", queued)
			}
		})
	}
}

// TestDangerousMutationsRefusedWhenUserDeclines: a user answering "Cancel" in
// the confirmation prompt must leave the goal untouched.
func TestDangerousMutationsRefusedWhenUserDeclines(t *testing.T) {
	tool, q, snap := guardTool(t)
	tool.Confirm = rejectingUser()

	_, err := tool.Execute(`{"action":"cancel","goalId":"all"}`)
	if err == nil || !strings.Contains(err.Error(), "was NOT applied") {
		t.Fatalf("declined cancel error = %v, want refusal", err)
	}
	if got := tool.Mode.GetGoal().Goal; got == nil || got.GoalID != snap.GoalID {
		t.Fatalf("declined cancel must keep the goal, got %+v", got)
	}
	if queued, _ := q.Read(); len(queued) != 1 {
		t.Fatalf("declined cancel must keep the queue, got %+v", queued)
	}
}

// TestConfirmableMutationsRequestExactScope pins the SCOPE of the authorization
// request: the prompt names one operation and the exact goal ID, so the user's
// answer can never be reused for a different goal or mutation.
func TestConfirmableMutationsRequestExactScope(t *testing.T) {
	t.Run("cancel active names the goal and disarms nothing else", assertCancelActiveScope)
	t.Run("cancel queued names the queued goal", assertCancelQueuedScope)
	t.Run("replace active names the discarded goal", assertReplaceScope)
	t.Run("create without replace needs no confirmation", assertPlainCreateNeedsNoPrompt)
}

func assertCancelActiveScope(t *testing.T) {
	tool, q, snap := guardTool(t)
	var seen []goal.MutationRequest
	tool.Confirm = confirmingUser(&seen)

	res, err := tool.ExecuteWithResult(`{"action":"cancel"}`)
	if err != nil {
		t.Fatalf("confirmed cancel: %v", err)
	}
	if len(seen) != 1 {
		t.Fatalf("confirmation prompts = %d, want 1", len(seen))
	}
	if req := seen[0]; req.Op != goal.MutationCancel || req.GoalID != snap.GoalID {
		t.Fatalf("confirmation scope = %+v, want cancel on %s", req, snap.GoalID)
	}
	if !strings.Contains(seen[0].Describe(), snap.GoalID) {
		t.Fatalf("prompt must name the goal ID: %q", seen[0].Describe())
	}
	if !res.StopTurn {
		t.Error("cancel must stop the turn")
	}
	// The queued goal survives: a cancel never wipes the queue.
	if queued, _ := q.Read(); len(queued) != 1 {
		t.Fatalf("queue = %+v, want the queued goal intact", queued)
	}
}

func assertCancelQueuedScope(t *testing.T) {
	tool, q, _ := guardTool(t)
	var seen []goal.MutationRequest
	tool.Confirm = confirmingUser(&seen)

	if _, err := tool.Execute(`{"action":"cancel","goalId":"q1"}`); err != nil {
		t.Fatalf("confirmed queued cancel: %v", err)
	}
	if len(seen) != 1 || seen[0].Op != goal.MutationCancelQueued || seen[0].GoalID != "q1" {
		t.Fatalf("confirmation scope = %+v, want cancel_queued on q1", seen)
	}
	if queued, _ := q.Read(); len(queued) != 0 {
		t.Fatalf("queue = %+v, want empty", queued)
	}
}

func assertReplaceScope(t *testing.T) {
	tool, _, snap := guardTool(t)
	var seen []goal.MutationRequest
	tool.Confirm = confirmingUser(&seen)

	if _, err := tool.Execute(`{"action":"create","objective":"new direction","replace":true}`); err != nil {
		t.Fatalf("confirmed replace: %v", err)
	}
	if len(seen) != 1 || seen[0].Op != goal.MutationReplace || seen[0].GoalID != snap.GoalID {
		t.Fatalf("confirmation scope = %+v, want replace on %s", seen, snap.GoalID)
	}
	if got := tool.Mode.GetGoal().Goal; got == nil || got.Objective != "new direction" {
		t.Fatalf("replace did not take effect: %+v", got)
	}
}

func assertPlainCreateNeedsNoPrompt(t *testing.T) {
	tool, _, _ := guardTool(t)
	var seen []goal.MutationRequest
	tool.Confirm = confirmingUser(&seen)

	if _, err := tool.Execute(`{"action":"create","objective":"extra work"}`); err != nil {
		t.Fatalf("plain create: %v", err)
	}
	if len(seen) != 0 {
		t.Fatalf("plain create must not prompt, prompts = %+v", seen)
	}
}

// TestConfirmationRecordedDurably: the authorization is written to the event log
// and onto the goal snapshot, so a later completion can cite it.
func TestConfirmationRecordedDurably(t *testing.T) {
	store := goal.NewFileEventStore(filepath.Join(t.TempDir(), "goal-events.jsonl"))
	mode := goal.NewGoalMode(store, nil, nil, nil)
	q := &fakeQueue{}
	tool := &GoalTool{Mode: mode, CreateAllowed: func() bool { return true }, Queue: q, Confirm: confirmingUser(nil)}

	snap, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "record me"}, goal.GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	req := goal.MutationRequest{Op: goal.MutationVerifyDisable, GoalID: snap.GoalID, Name: snap.Name, Detail: "verification off"}
	confirmation := goal.NewMutationConfirmation(req, goal.GoalActorUser)
	mode.RecordConfirmation(confirmation)

	live := tool.Mode.GetGoal().Goal
	if live == nil || len(live.Confirmations) != 1 {
		t.Fatalf("snapshot confirmations = %+v, want the recorded authorization", live)
	}
	if live.Confirmations[0].ID != confirmation.ID || live.Confirmations[0].Op != goal.MutationVerifyDisable {
		t.Fatalf("recorded confirmation = %+v", live.Confirmations[0])
	}

	replayed := goal.NewGoalMode(store, nil, nil, nil)
	if err := replayed.Replay(); err != nil {
		t.Fatal(err)
	}
	got := replayed.GetGoal().Goal
	if got == nil || len(got.Confirmations) != 1 || got.Confirmations[0].ID != confirmation.ID {
		t.Fatalf("replayed confirmations = %+v, want %s", got, confirmation.ID)
	}
	if c := replayed.Confirmation(goal.MutationVerifyDisable); c == nil || c.ID != confirmation.ID {
		t.Fatalf("mode must report the authorization, got %+v", c)
	}
}

// TestConfirmationScopeIsPerGoal: an authorization for one goal never attaches
// to another, and a confirmation for a cleared goal still reaches the log
// (the audit trail must outlive the goal it authorized).
func TestConfirmationScopeIsPerGoal(t *testing.T) {
	store := goal.NewFileEventStore(filepath.Join(t.TempDir(), "goal-events.jsonl"))
	mode := goal.NewGoalMode(store, nil, nil, nil)
	snap, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "target"}, goal.GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	foreign := goal.NewMutationConfirmation(goal.MutationRequest{Op: goal.MutationCancel, GoalID: "goal-someone-else"}, goal.GoalActorUser)
	mode.RecordConfirmation(foreign)
	if live := mode.GetGoal().Goal; live == nil || len(live.Confirmations) != 0 {
		t.Fatalf("foreign confirmation attached to the live goal: %+v", live)
	}

	if _, err := mode.CancelGoal(goal.GoalActorUser); err != nil {
		t.Fatal(err)
	}
	own := goal.NewMutationConfirmation(goal.MutationRequest{Op: goal.MutationCancel, GoalID: snap.GoalID}, goal.GoalActorUser)
	mode.RecordConfirmation(own)

	records, err := store.Replay()
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, rec := range records {
		if rec.Type == goal.GoalEventConfirm && rec.Confirmation != nil {
			found++
		}
	}
	if found != 2 {
		t.Fatalf("confirm records in the log = %d, want 2 (both authorizations kept)", found)
	}
}

// TestConfirmationsCapped keeps the snapshot bounded.
func TestConfirmationsCapped(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	snap, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "cap"}, goal.GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < goal.MaxGoalConfirmations+4; i++ {
		mode.RecordConfirmation(goal.NewMutationConfirmation(
			goal.MutationRequest{Op: goal.MutationCancelQueued, GoalID: snap.GoalID}, goal.GoalActorUser))
	}
	live := mode.GetGoal().Goal
	if live == nil || len(live.Confirmations) != goal.MaxGoalConfirmations {
		t.Fatalf("confirmations = %d, want cap %d", len(live.Confirmations), goal.MaxGoalConfirmations)
	}
}

// TestConfirmerSeesContextAndPropagatesCancellation: a prompt cancelled by the
// execution context (turn aborted) must not be mistaken for an approval.
func TestConfirmerSeesContextAndPropagatesCancellation(t *testing.T) {
	tool, _, snap := guardTool(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tool.Confirm = func(ctx context.Context, _ goal.MutationRequest) error {
		return ctx.Err()
	}
	_, err := tool.ExecuteContextWithResult(ctx, `{"action":"cancel"}`)
	if !errors.Is(errors.Unwrap(err), context.Canceled) && !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("cancelled prompt error = %v, want the context error", err)
	}
	if got := tool.Mode.GetGoal().Goal; got == nil || got.GoalID != snap.GoalID {
		t.Fatalf("cancelled prompt must keep the goal, got %+v", got)
	}
}
