// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"context"
	"fmt"
	"strings"

	"github.com/pijalu/goa/core/goal"
)

// MutationConfirmer asks the USER to authorize one dangerous goal mutation and
// returns nil only when the user approved that exact operation. A non-nil error
// means the mutation was refused (rejected, cancelled, or the prompt could not
// be shown) and MUST leave the goal untouched.
//
// The host wires it to the interactive surface (a TUI selector naming the goal
// ID and the mutation). It is deliberately not derived from any autonomy setting:
// an autonomous agent can never authorize its own destructive goal change, and
// headless sessions leave it nil, so the tool fails closed (bugs.md: "Dangerous
// goal-state changes require explicit user confirmation").
type MutationConfirmer func(ctx context.Context, req goal.MutationRequest) error

// authorize obtains the user's authorization for one mutation and returns the
// durable confirmation to record once the mutation has been applied.
//
// Fail-closed by construction: no confirmer → no mutation. The returned
// confirmation is stamped from req, so it can only ever describe the operation
// the user was actually shown.
func (t *GoalTool) authorize(ctx context.Context, req goal.MutationRequest) (goal.MutationConfirmation, error) {
	if t.Confirm == nil {
		return goal.MutationConfirmation{}, goalToolErr("goal", "confirmation_unavailable", fmt.Errorf(
			"%s requires explicit user confirmation, but no interactive user is available in this session; nothing was changed. Do NOT retry: report the situation and let the user perform it themselves (e.g. /goal:cancel)",
			req.Describe()))
	}
	if err := t.Confirm(ctx, req); err != nil {
		return goal.MutationConfirmation{}, goalToolErr("goal", "confirmation_refused", fmt.Errorf(
			"%s was NOT applied: the user did not confirm it (%v). Nothing was changed; do not retry unless the user asks",
			req.Describe(), err))
	}
	return goal.NewMutationConfirmation(req, goal.GoalActorUser), nil
}

// recordConfirmation persists the authorization and returns its citation for
// the tool result, so the model (and the transcript) know the mutation was
// user-authorized rather than self-authorized.
func (t *GoalTool) recordConfirmation(c goal.MutationConfirmation) string {
	t.Mode.RecordConfirmation(c)
	return c.Cite()
}

// queuedGoalRequest builds the confirmation request for one queued goal.
func (t *GoalTool) queuedGoalRequest(item goal.UpcomingGoal, detail string) goal.MutationRequest {
	return goal.MutationRequest{Op: goal.MutationCancelQueued, GoalID: item.ID, Name: item.Name, Detail: detail}
}

// cancelDetail spells out what a cancel discards, in user terms.
func cancelDetail(objective string, queued int) string {
	parts := make([]string, 0, 2)
	if objective = strings.TrimSpace(objective); objective != "" {
		parts = append(parts, "objective: "+goal.Excerpt(objective, goal.ExcerptFieldLen))
	}
	if queued > 0 {
		parts = append(parts, fmt.Sprintf("and delete %d queued goal(s)", queued))
	}
	return strings.Join(parts, "; ")
}
