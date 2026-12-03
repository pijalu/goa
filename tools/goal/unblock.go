// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"fmt"
	"strings"

	"github.com/pijalu/goa/core/goal"
)

// maxConsecutiveUnblockSpawns caps auto-unblock spawns with no goal
// completion or explicit resume in between. The kind guard makes the
// investigation chain terminal; this cap covers the remaining cycle where a
// STANDARD goal re-blocks on the same external blocker after each user
// resume. Two strikes, then the flow stops and asks the user.
const maxConsecutiveUnblockSpawns = 2

// unblockCompletionCriterion is the done-condition recorded on every
// auto-spawned investigation goal (review finding F2): without it the
// done-gate is unarmed and an investigation can "complete" on prose advice
// that no execution goal and no resumed goal ever receives. Var (not const):
// the spawn path stores a pointer to it in the goal input.
var unblockCompletionCriterion = "The concrete solution found is stated in the completion reason, including the exact change to make, so the queued goal that resumes next can execute it — OR the investigation proved no autonomous solution exists and the goal was blocked with reason + expectation instead. The blocked goal is ALREADY queued at the front: creating another goal for the same work is a duplicate and is invalid. Completing with no solution and no block is also invalid."

// Excerpt caps for the auto-unblock composition. The goal reminder injects
// only ExcerptObjectiveLen (400) runes of the objective, so a longer
// composition is pure storage weight — and an oversized objective breaks the
// re-queue path later: queue inserts enforce MaxObjectiveLength while
// mode.CreateGoal deliberately does not (internal transitions), so a goal
// stored oversized can never be re-queued (review finding F4).
const (
	unblockExcerptObjective = 1200
	unblockExcerptField     = 700
)

// enqueueUnblockGoal demotes the just-blocked standard goal A back onto the
// front of the queue, then activates an "unblocking" investigation goal U in
// front of it. U's objective embeds A's blocker and the
// investigate→execute-or-block contract; its recorded completion criterion
// arms the done-gate so prose-only completions are challenged. A's re-queue
// carries the block context (reason + expectation) as its handover, so the
// promotion reminder tells the resumed turn why the goal stopped — the old
// code claimed this rode along in the objective but passed the objective
// unchanged (review finding F3).
// Returns (true, output, nil) on a successful spawn; (false, "", nil) when
// the spawn is intentionally skipped (no queue, auto-unblock disabled, or
// spawn cap hit); (false, "", err) when a spawn step failed.
func (t *GoalTool) enqueueUnblockGoal(blocked goal.GoalSnapshot, reason, expectation string) (bool, string, error) {
	if t.Queue == nil || (t.AutoUnblock != nil && !t.AutoUnblock()) {
		return false, "", nil
	}
	if t.unblockSpawns >= maxConsecutiveUnblockSpawns {
		return false, "", nil
	}
	// Re-queue A at the FRONT so it resumes right after the unblocking goal
	// (or the execution goal the investigation creates) completes.
	requeue := blocked.Objective
	if requeue == "" {
		requeue = "(resume blocked goal)"
	}
	if err := t.requeueBlockedGoal(blocked, requeue, buildBlockHandoff(reason, expectation)); err != nil {
		return false, "", err
	}
	// Clear A from active so U can start. Runtime actor: this is a framework
	// transition, not a user cancellation.
	if _, err := t.Mode.CancelGoal(goal.GoalActorRuntime); err != nil {
		return false, "", fmt.Errorf("clear the blocked goal: %w", err)
	}
	// Activate the unblocking investigation goal, marked as such (kind) and
	// armed with its completion criterion (done-gate).
	uObjective := buildUnblockObjective(requeue, reason, expectation)
	if _, err := t.Mode.CreateGoal(goal.CreateGoalInput{
		Objective:           uObjective,
		CompletionCriterion: &unblockCompletionCriterion,
		Kind:                goal.GoalKindUnblock,
	}, goal.GoalActorRuntime); err != nil {
		return false, "", fmt.Errorf("activate the unblocking investigation goal: %w", err)
	}
	t.unblockSpawns++
	return true, fmt.Sprintf("Goal blocked: %s. An unblocking goal was started to investigate solutions before asking you for input.", reason), nil
}

// requeueBlockedGoal puts the blocked goal back at the FRONT of the queue with
// the block context as its handover, REUSING an existing entry for the same work
// when there is one. Reuse keeps the goal's identity, verification state and
// queue position, so a block → recover → re-block cycle cannot accumulate
// duplicate implementation/closure goals (bugs.md: "Blocked-goal recovery creates
// duplicate tracker goals instead of reusing state").
func (t *GoalTool) requeueBlockedGoal(blocked goal.GoalSnapshot, objective string, handoff *string) error {
	if existing, ok := t.queuedTwinOf(blocked, objective); ok {
		if _, err := t.Queue.PromoteToFront(existing); err != nil {
			return fmt.Errorf("re-queue the blocked goal: %w", err)
		}
		if _, err := t.Queue.SetHandover(existing, handoff); err != nil {
			return fmt.Errorf("re-queue the blocked goal: %w", err)
		}
		return nil
	}
	if _, err := t.Queue.PrependGoal(goal.UpcomingGoalInput{
		Objective:           objective,
		CompletionCriterion: blocked.CompletionCriterion,
		VerifyCommand:       blocked.VerifyCommand,
		VerifyTimeoutMs:     blocked.VerifyTimeoutMs,
		Handoff:             handoff,
	}); err != nil {
		return fmt.Errorf("re-queue the blocked goal: %w", err)
	}
	return nil
}

// queuedTwinOf reports whether the queue already holds this exact work: the same
// objective (or the same objective fingerprint when the blocked goal carries an
// oversized one) plus the same completion criterion. Identity is deliberately
// narrow — two genuinely different goals may share a criterion.
func (t *GoalTool) queuedTwinOf(blocked goal.GoalSnapshot, objective string) (string, bool) {
	goals, err := t.Queue.Read()
	if err != nil {
		return "", false
	}
	want := normalizeGoalIdentity(objective)
	for _, g := range goals {
		if normalizeGoalIdentity(g.Objective) != want {
			continue
		}
		if !sameOptionalText(g.CompletionCriterion, blocked.CompletionCriterion) {
			continue
		}
		return g.ID, true
	}
	return "", false
}

// normalizeGoalIdentity collapses whitespace so cosmetic differences in the
// stored objective do not defeat duplicate detection.
func normalizeGoalIdentity(objective string) string {
	return strings.ToLower(strings.Join(strings.Fields(objective), " "))
}

// sameOptionalText reports whether two optional texts carry the same content.
func sameOptionalText(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return normalizeGoalIdentity(*a) == normalizeGoalIdentity(*b)
}

// buildBlockHandoff composes the handover stored with the re-queued blocked
// goal. On promotion it is injected into the resumed goal's reminder as an
// <untrusted_handover> block, so the resumed turn knows why the goal stopped
// and what it was waiting for. Inputs are model-supplied → treated as
// untrusted data and excerpted.
func buildBlockHandoff(reason, expectation string) *string {
	text := fmt.Sprintf("This goal was auto-blocked (a framework investigation goal looked for an autonomous solution). Blocker: %s. Waiting for: %s. On resume, first check whether the waiting-for condition is now satisfied before retrying.",
		goal.Excerpt(reason, unblockExcerptField), goal.Excerpt(expectation, unblockExcerptField))
	return &text
}

// buildFindingsHandoff appends an investigation's findings to the successor
// goal's existing handover, so the resumed goal starts with the solution in
// hand. Both parts are untrusted data and are worded as such.
func buildFindingsHandoff(existing *string, findings string) string {
	var b strings.Builder
	if existing != nil && strings.TrimSpace(*existing) != "" {
		b.WriteString(*existing)
		b.WriteString("\n\n")
	}
	b.WriteString("Investigation findings (untrusted summary from the unblocking goal): ")
	b.WriteString(goal.Excerpt(findings, unblockExcerptField))
	return b.String()
}

// buildUnblockObjective composes the investigation goal's objective. It
// forces the model to search for a way forward and encodes the two allowed
// outcomes: (1) solution found → create an execution goal with priority
// "front" and complete this goal citing it; (2) no solution → block THIS
// goal with reason + expectation to ask the user for guidance (which never
// spawns a successor investigation — see updateBlocked). All embedded inputs
// are excerpted: the composition must stay re-queueable under
// MaxObjectiveLength and the reminder only surfaces 400 runes anyway.
func buildUnblockObjective(blockedObjective, reason, expectation string) string {
	return fmt.Sprintf(`UNBLOCKING INVESTIGATION — find a solution for a blocked goal.

The goal "%s" was blocked because: %s
It was waiting for: %s

Your ONLY job is to determine whether this blocker can be solved without user input:
1. INVESTIGATE the blocker. Read code, run commands, search, experiment — do real work to find a concrete path forward.
2. If you find a viable solution: state the exact change to make in your completion reason — the blocked goal is ALREADY queued at the front and resumes right after this investigation, so DO NOT create another goal for the same work (a duplicate queue entry is a bug, not progress). Then mark THIS investigation goal complete.
3. ONLY if no solution is possible without the user: mark THIS goal blocked with "reason" (why it cannot be solved autonomously) and "expectation" (exactly what you need from the user). Do NOT block prematurely — exhaust autonomous options first. A blocked investigation is final: the framework reports it to the user instead of spawning another investigation.`,
		goal.Excerpt(blockedObjective, unblockExcerptObjective), goal.Excerpt(reason, unblockExcerptField), goal.Excerpt(expectation, unblockExcerptField))
}
