// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"strings"
	"testing"

	coregoal "github.com/pijalu/goa/core/goal"
)

// blockRecoverTwice drives one block → auto-unblock → re-block cycle, then lets
// the investigation complete so a second cycle can start.
func blockRecoverTwice(t *testing.T) (*GoalTool, *coregoal.GoalMode, *fakeQueue) {
	t.Helper()
	mode := coregoal.NewGoalMode(nil, nil, nil, nil)
	// Evidence gate: a single confirmed complete call, so the fixture exercises
	// the recovery handover rather than the challenge round-trip.
	mode.SetDoneGate(coregoal.DoneGateEvidence)
	q := &fakeQueue{}
	tool := &GoalTool{Confirm: confirmingUser(nil), Mode: mode, CreateAllowed: func() bool { return true }, Queue: q}
	if _, err := tool.Execute(`{"action":"create","objective":"implement the tracker"}`); err != nil {
		t.Fatalf("seed goal: %v", err)
	}
	block(t, tool, "cross-compilation needs a wrapper")
	// Investigation completes with its findings; the blocked goal is promoted.
	complete(t, tool, "run `go test -tags e2e ./internal/e2e` with GOOS unset")
	return tool, mode, q
}

func block(t *testing.T, tool *GoalTool, reason string) {
	t.Helper()
	if _, err := tool.ExecuteWithResult(`{"action":"update","status":"blocked","reason":"` + reason + `","expectation":"a decision"}`); err != nil {
		t.Fatalf("block: %v", err)
	}
}

func complete(t *testing.T, tool *GoalTool, reason string) {
	t.Helper()
	if _, err := tool.ExecuteWithResult(`{"action":"update","status":"complete","reason":"` + reason + `"}`); err != nil {
		t.Fatalf("complete: %v", err)
	}
}

// TestBlockedRecovery_DoesNotDuplicateQueueEntries is the bugs.md regression:
// repeated block → recover cycles must keep ONE queue entry for the blocked
// goal, preserving its position and verification state, instead of stacking
// duplicate implementation goals.
func TestBlockedRecovery_DoesNotDuplicateQueueEntries(t *testing.T) {
	tool, mode, q := blockRecoverTwice(t)

	// Promote the blocked goal again (what the host does between cycles), then
	// block it a second time: the recovery must REUSE its entry.
	queued, _ := q.Read()
	if len(queued) != 1 {
		t.Fatalf("queue before second cycle = %d entries: %+v", len(queued), queued)
	}
	if _, err := mode.CreateGoal(coregoal.CreateGoalInput{
		Objective:           queued[0].Objective,
		CompletionCriterion: queued[0].CompletionCriterion,
		VerifyCommand:       queued[0].VerifyCommand,
		Replace:             true,
	}, coregoal.GoalActorUser); err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.Remove(queued[0].ID); err != nil {
		t.Fatalf("dequeue promoted goal: %v", err)
	}

	block(t, tool, "cross-compilation needs a wrapper")
	after, _ := q.Read()
	if len(after) != 1 {
		t.Fatalf("second recovery duplicated the blocked goal: %d entries %+v", len(after), after)
	}
	if after[0].Objective != "implement the tracker" {
		t.Fatalf("queued objective = %q, want the original goal", after[0].Objective)
	}
	if after[0].Handoff == nil || !strings.Contains(*after[0].Handoff, "cross-compilation") {
		t.Fatalf("block context missing from the re-queued handover: %v", after[0].Handoff)
	}
}

// TestBlockedRecovery_InvestigationFindingsReachQueuedGoal: the investigation
// hands its findings to the queued goal (no duplicate execution goal is needed
// to carry them).
func TestBlockedRecovery_InvestigationFindingsReachQueuedGoal(t *testing.T) {
	_, mode, q := blockRecoverTwice(t)

	// After the investigation completed, the blocked goal is the only queued
	// goal and carries both the block context and the findings.
	queued, _ := q.Read()
	if len(queued) != 1 {
		t.Fatalf("queue = %d entries, want exactly the original goal: %+v", len(queued), queued)
	}
	if queued[0].Handoff == nil {
		t.Fatal("queued goal has no handover")
	}
	if !strings.Contains(*queued[0].Handoff, "GOOS unset") {
		t.Fatalf("investigation findings missing from the handover: %q", *queued[0].Handoff)
	}
	if mode.GetActiveGoal() != nil {
		t.Fatalf("investigation still active: %+v", mode.GetActiveGoal())
	}
}

// TestBlockedRecovery_InvestigationCriterionForbidsDuplicates pins the contract
// text: an investigation must NOT create another goal for the same work.
func TestBlockedRecovery_InvestigationCriterionForbidsDuplicates(t *testing.T) {
	if !strings.Contains(unblockCompletionCriterion, "ALREADY queued") {
		t.Fatalf("criterion must say the goal is already queued: %q", unblockCompletionCriterion)
	}
	if !strings.Contains(unblockCompletionCriterion, "duplicate") {
		t.Fatalf("criterion must forbid duplicate goals: %q", unblockCompletionCriterion)
	}
	objective := buildUnblockObjective("implement the tracker", "blocker", "decision")
	if strings.Contains(objective, `priority "front"`) {
		t.Fatalf("investigation objective must not instruct creating a front goal:\n%s", objective)
	}
	if !strings.Contains(objective, "DO NOT create another goal") {
		t.Fatalf("investigation objective must forbid duplicates:\n%s", objective)
	}
}

// TestBlockedRecovery_NoDuplicateForStandardGoalCompletion: a NON-investigation
// completion must not touch the queue (the handover is an unblock-only path).
func TestBlockedRecovery_NoDuplicateForStandardGoalCompletion(t *testing.T) {
	mode := coregoal.NewGoalMode(nil, nil, nil, nil)
	q := &fakeQueue{}
	tool := &GoalTool{Confirm: confirmingUser(nil), Mode: mode, CreateAllowed: func() bool { return true }, Queue: q}
	if _, err := tool.Execute(`{"action":"create","objectives":["first","second"]}`); err != nil {
		t.Fatal(err)
	}
	before, _ := q.Read()
	complete(t, tool, "done")
	after, _ := q.Read()
	if len(after) != len(before) || after[0].Handoff != nil {
		t.Fatalf("standard completion touched the queue: before=%+v after=%+v", before, after)
	}
}

// TestBlockedRecovery_ReusesPreexistingTwin is the direct dedupe contract: when
// the queue already holds the SAME work (objective + criterion), the recovery
// promotes that entry instead of appending a second copy, and refreshes its
// block context.
func TestBlockedRecovery_ReusesPreexistingTwin(t *testing.T) {
	mode := coregoal.NewGoalMode(nil, nil, nil, nil)
	q := &fakeQueue{}
	tool := &GoalTool{Confirm: confirmingUser(nil), Mode: mode, CreateAllowed: func() bool { return true }, Queue: q}

	criterion := "tracker closes"
	if _, err := mode.CreateGoal(coregoal.CreateGoalInput{
		Objective: "implement the tracker", CompletionCriterion: &criterion, Replace: true,
	}, coregoal.GoalActorUser); err != nil {
		t.Fatal(err)
	}
	// An unrelated queued goal plus the SAME work already queued behind it.
	if _, err := q.AppendGoal(coregoal.UpcomingGoalInput{Objective: "unrelated: tighten docs"}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.AppendGoal(coregoal.UpcomingGoalInput{
		Objective:           "  Implement   the TRACKER ",
		CompletionCriterion: &criterion,
	}); err != nil {
		t.Fatal(err)
	}
	before, _ := q.Read()
	twinID := before[1].ID

	block(t, tool, "needs a wrapper")

	after, _ := q.Read()
	// Exactly one entry for the blocked work may exist.
	trackerEntries := 0
	for _, g := range after {
		if normalizeGoalIdentity(g.Objective) == "implement the tracker" {
			trackerEntries++
		}
	}
	if trackerEntries != 1 {
		t.Fatalf("queue holds %d entries for the same work: %+v", trackerEntries, after)
	}
	// The reused entry is the pre-existing twin and it moved to the front.
	if after[0].ID != twinID {
		t.Fatalf("front entry = %s, want the reused twin %s", after[0].ID, twinID)
	}
	if after[0].Handoff == nil || !strings.Contains(*after[0].Handoff, "needs a wrapper") {
		t.Fatalf("reused entry must carry the block context, got %v", after[0].Handoff)
	}
}
