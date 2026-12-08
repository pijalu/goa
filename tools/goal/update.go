// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/internal/agentic"
)

func (t *GoalTool) handleUpdate(ctx context.Context, args goalArgs) (agentic.ToolResult, error) {
	if strings.TrimSpace(args.VerifyTimeout) != "" {
		if args.Status != "" || args.VerifyCommand != nil {
			return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
				fmt.Errorf("verifyTimeout and status/verifyCommand updates require separate calls"))
		}
		return t.updateVerifyTimeout(args.VerifyTimeout)
	}
	if args.VerifyCommand != nil {
		if args.Status != "" {
			return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
				fmt.Errorf("verifyCommand and status updates require separate calls"))
		}
		return t.updateVerifyCommand(ctx, *args.VerifyCommand)
	}
	if args.Status == "" {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("action \"update\" requires \"status\" (active|complete|paused|blocked)"))
	}
	handlers := map[string]func(goalArgs) (agentic.ToolResult, error){
		"active":  t.updateActive,
		"paused":  t.updatePaused,
		"blocked": t.updateBlocked,
	}
	if args.Status == "complete" {
		res, err := t.updateComplete(ctx, args)
		if err != nil {
			return agentic.ToolResult{}, goalToolErr("goal", "update_failed", err)
		}
		return res, nil
	}
	handler, ok := handlers[args.Status]
	if !ok {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_status",
			fmt.Errorf("invalid goal status %q: must be active, complete, paused, or blocked", args.Status))
	}
	res, err := handler(args)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "update_failed", err)
	}
	return res, nil
}

// updateVerifyTimeout sets the goal's OWN outer wrapper bound for the verify
// command. It is a scope-preserving adjustment (it changes how long the gate may
// take, not what it proves), so it needs no user confirmation; the CEILING is
// host policy (VerifyTimeoutLimit), never model input.
func (t *GoalTool) updateVerifyTimeout(value string) (agentic.ToolResult, error) {
	d, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("verifyTimeout must be a duration (e.g. 20m): %w", err))
	}
	if d <= 0 {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("verifyTimeout must be positive (got %s)", d))
	}
	limit := t.verifyTimeoutLimit()
	if d > limit {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("verifyTimeout must be at most %s (got %s)", limit, d))
	}
	updated, err := t.Mode.SetGoalVerifyTimeout(d, goal.GoalActorModel)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "update_failed", err)
	}
	out, _ := json.Marshal(map[string]any{"goal": goal.ForModel(updated)})
	return agentic.ToolResult{Output: string(out) + fmt.Sprintf("\nVerify command bound set to %s (outer wrapper limit).", d)}, nil
}

// updateVerifyCommand handles the model's verify-command mutation: an EMPTY
// replacement clears the recorded command (evidence-only completion), any other
// value replaces it.
//
// Both are gate changes, so both are gated by the user-authorization boundary:
// clearing verification and re-scoping it weaken the completion gate, while a
// scope-preserving timeout update does not (see verify_command_update.go).
func (t *GoalTool) updateVerifyCommand(ctx context.Context, replacement string) (agentic.ToolResult, error) {
	snapshot := t.Mode.GetGoal().Goal
	if snapshot == nil || snapshot.Status != goal.GoalActive {
		return agentic.ToolResult{}, goalToolErr("goal", "update_failed", fmt.Errorf("no active goal to update"))
	}
	if strings.TrimSpace(replacement) == "" {
		return t.disableVerifyCommand(ctx, snapshot)
	}
	if snapshot.VerifyCommand == nil || snapshot.VerifyDisabled {
		return agentic.ToolResult{}, goalToolErr("goal", "update_failed", fmt.Errorf("active goal has no verifyCommand to update"))
	}
	limit := t.verifyTimeoutLimit()
	validationErr := validateVerifyCommandUpdate(*snapshot.VerifyCommand, replacement, limit)
	if validationErr != nil && !errors.Is(validationErr, errVerifyScopeChanged) {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_verify_command", validationErr)
	}
	// A scope-preserving timeout update rides through (it cannot weaken what
	// the gate proves); any other replacement changes the gate, so the user must
	// authorize that exact goal and command.
	var confirmation *goal.MutationConfirmation
	if errors.Is(validationErr, errVerifyScopeChanged) {
		c, err := t.authorize(ctx, goal.MutationRequest{
			Op:     goal.MutationVerifyChange,
			GoalID: snapshot.GoalID,
			Name:   snapshot.Name,
			Detail: goal.Excerpt(*snapshot.VerifyCommand, goal.ExcerptFieldLen) + " → " + goal.Excerpt(replacement, goal.ExcerptFieldLen),
		})
		if err != nil {
			return agentic.ToolResult{}, err
		}
		confirmation = &c
	}
	updated, err := t.Mode.UpdateVerifyCommand(*snapshot.VerifyCommand, replacement, goal.GoalActorModel)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "update_failed", err)
	}
	payload := map[string]any{"goal": goal.ForModel(updated)}
	citation := ""
	if confirmation != nil {
		t.Mode.RecordConfirmation(*confirmation)
		payload["confirmedBy"] = confirmation.ID
		citation = " (" + confirmation.Cite() + ")"
	}
	out, _ := json.Marshal(payload)
	return agentic.ToolResult{Output: string(out) + "\nVerify command updated" + citation + "."}, nil
}

// verifyTimeoutMsFromArg converts a create-time `verifyTimeout` argument into the
// goal's own outer bound, enforcing host policy (the ceiling is never model-chosen).
func (t *GoalTool) verifyTimeoutMsFromArg(value string) (*int64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		return nil, goalToolErr("goal", "invalid_input", fmt.Errorf("verifyTimeout must be a duration (e.g. 20m): %w", err))
	}
	if d <= 0 {
		return nil, goalToolErr("goal", "invalid_input", fmt.Errorf("verifyTimeout must be positive (got %s)", d))
	}
	limit := t.verifyTimeoutLimit()
	if d > limit {
		return nil, goalToolErr("goal", "invalid_input", fmt.Errorf("verifyTimeout must be at most %s (got %s)", limit, d))
	}
	ms := d.Milliseconds()
	return &ms, nil
}

// verifyTimeoutLimit resolves the authorized ceiling for a model-supplied verify
// timeout. The CEILING is host policy (goals.verify_timeout bound), never model
// input.
func (t *GoalTool) verifyTimeoutLimit() time.Duration {
	if t.VerifyTimeoutLimit != nil {
		return t.VerifyTimeoutLimit()
	}
	return defaultVerifyTimeoutLimit
}

// disableVerifyCommand clears the goal's verify command after the user
// explicitly authorizes it, so completion uses the recorded evidence only and
// never silently re-runs a command the user has already accepted (bugs.md:
// "User-authorized evidence-only closure must not be silently converted into
// another test run").
func (t *GoalTool) disableVerifyCommand(ctx context.Context, snapshot *goal.GoalSnapshot) (agentic.ToolResult, error) {
	if snapshot.VerifyCommand == nil {
		return agentic.ToolResult{}, goalToolErr("goal", "update_failed",
			fmt.Errorf("active goal has no verifyCommand to disable"))
	}
	confirmation, err := t.authorize(ctx, goal.MutationRequest{
		Op:     goal.MutationVerifyDisable,
		GoalID: snapshot.GoalID,
		Name:   snapshot.Name,
		Detail: "drop: " + goal.Excerpt(*snapshot.VerifyCommand, goal.ExcerptFieldLen),
	})
	if err != nil {
		return agentic.ToolResult{}, err
	}
	updated, err := t.Mode.ClearVerifyCommand(*snapshot.VerifyCommand, confirmation, goal.GoalActorModel)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "disable_verify_failed", err)
	}
	out, _ := json.Marshal(map[string]any{"goal": goal.ForModel(updated), "confirmedBy": confirmation.ID})
	return agentic.ToolResult{Output: string(out) + "\nVerify command disabled (" + confirmation.Cite() +
		"). Completion now uses the recorded evidence only — no command will run."}, nil
}

func (t *GoalTool) updateActive(args goalArgs) (agentic.ToolResult, error) {
	if _, err := t.Mode.ResumeGoal(goal.GoalReasonInput{Reason: optionalReason(args)}, goal.GoalActorModel); err != nil {
		return agentic.ToolResult{}, err
	}
	// An explicit resume is a fresh start: the consecutive-spawn cap for the
	// auto-unblock flow measures spawns WITHOUT user intervention in between.
	t.unblockSpawns = 0
	return agentic.ToolResult{Output: "Goal resumed."}, nil
}

// updatePaused parks the goal. A justification is mandatory: pausing stops
// all autonomous work until the user resumes, so an unexplained pause forces
// the user to say "please continue" — exactly what goal mode exists to avoid.
func (t *GoalTool) updatePaused(args goalArgs) (agentic.ToolResult, error) {
	reason := strings.TrimSpace(args.Reason)
	if reason == "" {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("status \"paused\" requires \"reason\" justifying why the goal must yield. If you can still make progress, keep working instead; if an external blocker prevents progress, use status \"blocked\" with \"reason\" and \"expectation\""))
	}
	input := goal.GoalReasonInput{Reason: &reason, Expectation: optionalExpectation(args)}
	if _, err := t.Mode.PauseGoal(input, goal.GoalActorModel); err != nil {
		return agentic.ToolResult{}, err
	}
	return agentic.ToolResult{Output: "Goal paused: " + reason, StopTurn: true}, nil
}

// updateBlocked stops the goal on an external blocker. Both the concrete
// blocker (reason) and the unblock condition (expectation) are mandatory so
// the user knows exactly what to provide, and the next turn can auto-resume
// once it arrives.
func (t *GoalTool) updateBlocked(args goalArgs) (agentic.ToolResult, error) {
	reason := strings.TrimSpace(args.Reason)
	expectation := strings.TrimSpace(args.Expectation)
	if reason == "" || expectation == "" {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("status \"blocked\" requires \"reason\" (the concrete blocker) AND \"expectation\" (exactly what input or change unblocks the goal)"))
	}
	input := goal.GoalReasonInput{Reason: &reason, Expectation: &expectation}
	blocked, err := t.Mode.MarkBlocked(input, goal.GoalActorModel)
	if err != nil {
		return agentic.ToolResult{}, err
	}
	if blocked == nil {
		return agentic.ToolResult{Output: "No active goal to block."}, nil
	}

	// An unblocking INVESTIGATION that blocks has finished its job: it either
	// found nothing autonomous or chose to escalate. Plain block. Re-running
	// the auto-unblock flow here is the ping-pong bug (review finding F1):
	// the failed investigation would be re-queued in front of the real goal,
	// re-run the same investigation, re-block, and the real goal would never
	// resume. The investigation's findings reach the user via its terminal
	// reason; the next move is the user's.
	if blocked.Kind == goal.GoalKindUnblock {
		return agentic.ToolResult{
			Output:   fmt.Sprintf("Investigation goal blocked: %s. Waiting for: %s. No successor investigation is spawned — report the findings to the user and tell them what you need; when their reply supplies it, resume with goal action \"update\", status \"active\".", reason, expectation),
			StopTurn: true,
		}, nil
	}

	// Standard goal with a justification → auto-unblock: enqueue an
	// investigation goal IN FRONT of the blocked goal, forcing the search for
	// a solution before the user is asked for guidance.
	spawned, output, spawnErr := t.enqueueUnblockGoal(*blocked, reason, expectation)
	if spawned {
		return agentic.ToolResult{Output: output}, nil
	}

	fallback := fmt.Sprintf("Goal marked blocked: %s. Waiting for: %s. Tell the user what you need; when their reply supplies it or asks to continue, resume with goal action \"update\", status \"active\".", reason, expectation)
	if spawnErr != nil {
		// A failed spawn must never be silent: the model believes an
		// investigation is running when it is not (review finding F5 — the
		// trace dead-ended on exactly this).
		fallback += fmt.Sprintf(" [auto-unblock failed (%v) — no investigation is running; this goal needs your input]", spawnErr)
	}
	return agentic.ToolResult{Output: fallback, StopTurn: true}, nil
}

// updateComplete closes the goal through the done-gate (goals.done_gate),
// machine verification (verify command), and judge. In verify mode with a
// recorded completion criterion, the first request is intercepted: the goal
// stays active and the tool returns the verification challenge WITHOUT
// stopping the turn, so the model audits the criterion and re-calls complete
// with the evidence in `reason`. A confirmed request then runs the recorded
// verify command (exit 0 required) and judge; a failure keeps the goal
// active with the failure detail and does NOT stop the turn — the model is
// made aware and keeps working. Verification failures never park the goal for
// user acceptance; only a scope change (criterion / verify command) the model
// requests needs the user's approval. Without a criterion (or gate off),
// completion is immediate.
//
// Transparency (Bug A): the confirming call ANNOUNCES the verify
// command before running it (exact command + timeout, via the execution
// progress emitter), and a successful completion returns the full evidence
// block (command, exit, elapsed, timeout, output tail) so the user can
// follow exactly what validated the goal.
func (t *GoalTool) updateComplete(ctx context.Context, args goalArgs) (agentic.ToolResult, error) {
	t.announceVerification(ctx)
	input := goal.GoalReasonInput{Reason: optionalReason(args)}
	result, err := t.Mode.RequestComplete(context.Background(), input, goal.GoalActorModel)
	if err != nil {
		return agentic.ToolResult{}, err
	}
	switch result.Outcome {
	case goal.CompleteChallenged:
		t.challenged = true
		return agentic.ToolResult{Output: goal.BuildVerificationChallenge(*result.Snapshot)}, nil
	case goal.CompleteVerifyFailed:
		t.challenged = false
		// The turn continues: a failed verification is the MODEL's to handle.
		// Stopping here would hand the failure to the user for acceptance,
		// which is exactly the wrong owner (bugs.md: "a goal failure must make
		// the model aware, not ask the user to accept it").
		return agentic.ToolResult{Output: goal.BuildVerifyFailureMessage(result)}, nil
	case goal.CompleteClosed:
		t.challenged = false
		// A completion is progress: the consecutive-spawn cap for the
		// auto-unblock flow only measures spawns with no completion between.
		t.unblockSpawns = 0
		handoffNote := t.handFindingsToSuccessor(result.Snapshot, args)
		return agentic.ToolResult{Output: "Goal marked complete." + formatVerifyEvidence(result.Verification) + formatDisabledVerifyCitation(result.Snapshot) + handoffNote + formatOpenTodosReminder(result.Snapshot), StopTurn: true}, nil
	default:
		t.challenged = false
		return agentic.ToolResult{Output: "No active goal to complete."}, nil
	}
}

// handFindingsToSuccessor passes an unblocking investigation's findings to the
// goal it unblocked — the queued goal at the FRONT of the queue — by appending
// them to that goal's handover. This is what lets recovery REUSE the existing
// goal instead of creating a duplicate implementation goal to carry the
// solution (bugs.md: "Recovery should retain and update the original goal
// identity, verification state, and queue position").
//
// No-op for standard goals, an empty queue, or a completion without evidence.
func (t *GoalTool) handFindingsToSuccessor(completed *goal.GoalSnapshot, args goalArgs) string {
	if completed == nil || completed.Kind != goal.GoalKindUnblock || t.Queue == nil {
		return ""
	}
	findings := strings.TrimSpace(args.Reason)
	if findings == "" {
		return ""
	}
	queued, err := t.Queue.Read()
	if err != nil || len(queued) == 0 {
		return ""
	}
	next := queued[0]
	note := buildFindingsHandoff(next.Handoff, findings)
	if _, err := t.Queue.SetHandover(next.ID, &note); err != nil {
		return ""
	}
	return fmt.Sprintf("\n\nThe investigation's findings were attached to the queued goal %q (%s), which resumes next — no duplicate goal was created.", next.Name, next.ID)
}

// announceVerification emits a live progress update naming the verify command
// and the configured timeout right before the confirming completion runs it.
// It fires only when the previous request was challenged AND a verify command
// is recorded — the exact situation where the tool call would otherwise sit
// silent for up to the full timeout.
func (t *GoalTool) announceVerification(ctx context.Context) {
	if !t.challenged {
		return
	}
	emit := agentic.ProgressFromContext(ctx)
	if emit == nil {
		return
	}
	snap := t.Mode.GetGoal().Goal
	if snap == nil || snap.VerifyCommand == nil {
		return
	}
	timeout := 2 * time.Minute
	if t.VerifyTimeout != nil {
		timeout = t.VerifyTimeout()
	}
	emit(fmt.Sprintf("Running goal verification (timeout %s):\n$ %s", timeout, *snap.VerifyCommand))
}
