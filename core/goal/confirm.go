// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"strings"
	"time"

	"github.com/pijalu/goa/internal"
)

// MutationOp identifies a DANGEROUS goal-state mutation — one that discards
// work, removes queued work, or weakens the completion gate. Such mutations
// must be authorized by the user immediately before they are applied
// (bugs.md: "Dangerous goal-state changes require explicit user confirmation").
//
// Non-destructive operations (get/list/status reads, pause, blocked, budget
// changes, todo edits, and scope-preserving verify-command timeout updates)
// deliberately have NO op here: they must never require confirmation.
type MutationOp string

const (
	// MutationCancel cancels the ACTIVE goal.
	MutationCancel MutationOp = "cancel"
	// MutationCancelAll cancels the active goal AND wipes the whole queue.
	MutationCancelAll MutationOp = "cancel_all"
	// MutationCancelQueued removes one QUEUED goal.
	MutationCancelQueued MutationOp = "cancel_queued"
	// MutationReplace discards the active goal by creating a new one in its
	// place (create with replace).
	MutationReplace MutationOp = "replace"
	// MutationVerifyDisable clears the recorded verify command, so completion
	// relies on evidence only.
	MutationVerifyDisable MutationOp = "verify_disable"
	// MutationVerifyChange replaces the verify command with a NON-scope-
	// preserving one (a scope-preserving timeout update never needs this).
	MutationVerifyChange MutationOp = "verify_change"
)

// Describe returns a short human description of the operation, for the
// confirmation prompt.
func (op MutationOp) Describe() string {
	switch op {
	case MutationCancel:
		return "cancel the active goal"
	case MutationCancelAll:
		return "cancel the active goal and delete every queued goal"
	case MutationCancelQueued:
		return "delete a queued goal"
	case MutationReplace:
		return "replace the active goal"
	case MutationVerifyDisable:
		return "disable the goal's verification command (completion will rest on recorded evidence only)"
	case MutationVerifyChange:
		return "replace the goal's verification command with a different scope"
	default:
		return string(op)
	}
}

// MutationRequest is the exact, single mutation the user is asked to
// authorize. It is scoped to ONE goal ID and ONE operation: the user's answer
// authorizes that pair and nothing else (no "always allow").
type MutationRequest struct {
	Op     MutationOp
	GoalID string
	Name   string
	// Detail spells out what will change in user terms (the exact command
	// being dropped, the objectives about to be discarded, …).
	Detail string
}

// Describe renders the full prompt line: the operation plus the exact goal.
func (r MutationRequest) Describe() string {
	var b strings.Builder
	b.WriteString(r.describeOp())
	if ref := describeGoal(r.GoalID, r.Name); ref != "" {
		b.WriteString(" ")
		b.WriteString(ref)
	}
	if d := strings.TrimSpace(r.Detail); d != "" {
		b.WriteString(" — ")
		b.WriteString(d)
	}
	return b.String()
}

// describeOp names the operation, specialised for a request that targets no
// single goal: a queue-only "cancel all" must not claim an active goal is
// being cancelled (there is none).
func (r MutationRequest) describeOp() string {
	if r.Op == MutationCancelAll && describeGoal(r.GoalID, r.Name) == "" {
		return "delete every queued goal"
	}
	return r.Op.Describe()
}

// describeGoal names the target goal, or returns "" when the request targets
// no single goal (a queue-only wipe).
func describeGoal(id, name string) string {
	switch {
	case name != "" && id != "":
		return quoteName(name) + " (goal " + id + ")"
	case id != "":
		return "goal " + id
	case name != "":
		return quoteName(name)
	default:
		return ""
	}
}

func quoteName(name string) string { return `"` + name + `"` }

// MutationConfirmation is the durable record of a user authorization: the ONE
// operation the user approved, for the ONE goal it applied to, when and by
// whom. It is written to the goal event log so a later completion can cite it
// ("verification disabled by user confirmation cfm-1a2b3c on …").
type MutationConfirmation struct {
	ID          string     `json:"id"`
	Op          MutationOp `json:"op"`
	GoalID      string     `json:"goalId,omitempty"`
	Name        string     `json:"name,omitempty"`
	Detail      string     `json:"detail,omitempty"`
	ConfirmedAt time.Time  `json:"confirmedAt"`
	Actor       GoalActor  `json:"actor"`
}

// Cite renders the confirmation for a model/user-facing message.
func (c MutationConfirmation) Cite() string {
	goalRef := describeGoal(c.GoalID, c.Name)
	if goalRef == "" {
		goalRef = "the goal queue"
	}
	who := string(c.Actor)
	if who == "" {
		who = string(GoalActorUser)
	}
	return "user confirmation " + c.ID + " (" + string(c.Op) + " on " + goalRef + " at " + c.ConfirmedAt.Format(time.RFC3339) + ", by " + who + ")"
}

// MaxGoalConfirmations caps how many confirmations ride on one goal snapshot.
// The audit trail lives in the event log; the snapshot only needs the recent
// authorizations a completion message may cite.
const MaxGoalConfirmations = 8

// NewMutationConfirmation stamps the authorization for req. The returned
// confirmation is bound to req's op and goal, so a caller cannot widen what
// the user approved.
func NewMutationConfirmation(req MutationRequest, actor GoalActor) MutationConfirmation {
	return MutationConfirmation{
		ID:          internal.PrefixedHexID("cfm", 6),
		Op:          req.Op,
		GoalID:      req.GoalID,
		Name:        req.Name,
		Detail:      req.Detail,
		ConfirmedAt: time.Now(),
		Actor:       actor,
	}
}

// RecordConfirmation stores an authorization durably and — when it targets the
// live goal — on the goal snapshot so a later completion can cite it. The event
// log record is written even when the goal no longer exists (a cancel
// confirmation must not vanish with the goal it authorized).
func (m *GoalMode) RecordConfirmation(c MutationConfirmation) {
	if c.ID == "" || c.Op == "" {
		return
	}
	if c.ConfirmedAt.IsZero() {
		c.ConfirmedAt = time.Now()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.state
	targetsLive := state != nil && (c.GoalID == "" || state.goalID == c.GoalID)
	if targetsLive {
		if c.GoalID == "" {
			c.GoalID = state.goalID
		}
		state.confirmations = appendCapped(state.confirmations, c, MaxGoalConfirmations)
		state.updatedAt = time.Now()
	}
	m.appendGoalUpdateRecord(GoalEventRecord{
		Type:         GoalEventConfirm,
		Timestamp:    c.ConfirmedAt,
		Actor:        ptrString(string(c.Actor)),
		Confirmation: &c,
	})
	if targetsLive {
		// Publish outside the mutation path is not possible here (we hold the
		// lock); the emit is a plain projection of state and never re-enters
		// the mode, matching persistState's contract.
		snap := m.toSnapshot(state)
		m.emitGoalUpdated(&snap, nil)
	}
}

// Confirmation returns the newest recorded authorization for op on the live
// goal, or nil when the user has not authorized that operation.
func (m *GoalMode) Confirmation(op MutationOp) *MutationConfirmation {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.state == nil {
		return nil
	}
	for i := len(m.state.confirmations) - 1; i >= 0; i-- {
		if m.state.confirmations[i].Op == op {
			c := m.state.confirmations[i]
			return &c
		}
	}
	return nil
}

// appendCapped appends c to list, keeping the newest max entries.
func appendCapped(list []MutationConfirmation, c MutationConfirmation, max int) []MutationConfirmation {
	list = append(list, c)
	if max > 0 && len(list) > max {
		list = append([]MutationConfirmation(nil), list[len(list)-max:]...)
	}
	return list
}
