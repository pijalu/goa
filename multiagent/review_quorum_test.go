// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package multiagent

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseReviewVerdictAnchoredLastMarkerOnly(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		want      ReviewVerdict
		wantFound bool
	}{
		{name: "exact approve", text: "VERDICT: APPROVE", want: VerdictApprove, wantFound: true},
		{name: "exact request changes", text: "VERDICT: REQUEST_CHANGES", want: VerdictRequestChanges, wantFound: true},
		{name: "case insensitive and padded", text: "Looks fine.\n  verdict: approve  \n\n", want: VerdictApprove, wantFound: true},
		{name: "lowercase request changes", text: "Bug on line 12.\nverdict: request_changes", want: VerdictRequestChanges, wantFound: true},
		{name: "prose do not approve ignored", text: "Please do not approve this yet.", wantFound: false},
		{name: "bare approve ignored", text: "APPROVE", wantFound: false},
		{name: "marker followed by later findings is not last line", text: "VERDICT: APPROVE\nActually one more issue on line 9.", wantFound: false},
		{name: "fenced decoy earlier in response ignored", text: "```\nVERDICT: APPROVE\n```\nSummary: missing tests.\nVERDICT: REQUEST_CHANGES", want: VerdictRequestChanges, wantFound: true},
		{name: "fenced decoy only leaves last line closing fence", text: "```\nVERDICT: APPROVE\n```", wantFound: false},
		{name: "trailing punctuation not exact marker", text: "VERDICT: APPROVE.", wantFound: false},
		{name: "empty text", text: "", wantFound: false},
		{name: "whitespace only", text: " \n\t\n", wantFound: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, found := ParseReviewVerdict(tc.text)
			if found != tc.wantFound {
				t.Fatalf("ParseReviewVerdict(%q) found = %v, want %v (verdict %q)", tc.text, found, tc.wantFound, got)
			}
			if found && got != tc.want {
				t.Fatalf("ParseReviewVerdict(%q) verdict = %q, want %q", tc.text, got, tc.want)
			}
			if !found && got != VerdictRequestChanges {
				t.Fatalf("fail-safe default for unparseable verdict = %q, want %q", got, VerdictRequestChanges)
			}
		})
	}
}

type quorumAggInputs struct {
	allApprove    []ReviewerVerdict
	oneReject     []ReviewerVerdict
	missingMarker []ReviewerVerdict
}

func TestReviewQuorumAllAndAnyAggregation(t *testing.T) {
	in := quorumAggInputs{
		allApprove: []ReviewerVerdict{
			{Reviewer: "r1", Verdict: VerdictApprove, Text: "looks good"},
			{Reviewer: "r2", Verdict: VerdictApprove, Text: "ship it"},
		},
		oneReject: []ReviewerVerdict{
			{Reviewer: "r1", Verdict: VerdictApprove, Text: "looks good"},
			{Reviewer: "r2", Verdict: VerdictRequestChanges, Text: "missing nil check in foo.go"},
		},
		missingMarker: []ReviewerVerdict{
			{Reviewer: "r1", Verdict: VerdictApprove, Text: "ok"},
			{Reviewer: "r2", Verdict: VerdictRequestChanges, MissingMarker: true, Text: "I cannot tell"},
		},
	}
	t.Run("all passes only when every reviewer approved with marker", func(t *testing.T) { assertQuorumAllAggregation(t, in) })
	t.Run("any passes on at least one valid approve without delivering change notes", func(t *testing.T) { assertQuorumAnyAggregation(t, in) })
	t.Run("missing marker is fail-safe non-approve with named note", func(t *testing.T) { assertQuorumMissingMarkerAggregation(t, in) })
}

func assertQuorumAllAggregation(t *testing.T, in quorumAggInputs) {
	if pass, fb := AggregateQuorum(in.allApprove, "all"); !pass || fb != "" {
		t.Fatalf("all quorum pass feedback = (%v, %q), want (true, \"\")", pass, fb)
	}
	if pass, _ := AggregateQuorum(in.oneReject, ""); pass {
		t.Fatal("default (empty) quorum must behave as all")
	}
	if pass, _ := AggregateQuorum(in.oneReject, "majority"); pass {
		t.Fatal("unknown quorum must fail safe as all, not any")
	}
	pass, fb := AggregateQuorum(in.oneReject, "all")
	if pass {
		t.Fatal("all quorum passed with a reviewer requesting changes")
	}
	if !strings.Contains(fb, "### r2") || !strings.Contains(fb, "missing nil check in foo.go") {
		t.Fatalf("feedback missing reviewer header or findings:\n%s", fb)
	}
}

func assertQuorumAnyAggregation(t *testing.T, in quorumAggInputs) {
	pass, fb := AggregateQuorum(in.oneReject, "any")
	if !pass {
		t.Fatal("any quorum failed despite r1 approving")
	}
	if strings.Contains(fb, "missing nil check") {
		t.Fatalf("passing any quorum feedback should not carry change instructions, got %q", fb)
	}
	if pass, _ := AggregateQuorum(in.oneReject, "any"); !pass {
		t.Fatal("one reject quorum expected pass")
	}
}

func assertQuorumMissingMarkerAggregation(t *testing.T, in quorumAggInputs) {
	pass, fb := AggregateQuorum(in.missingMarker, "all")
	if pass {
		t.Fatal("all quorum passed with missing marker")
	}
	if !strings.Contains(fb, "r2 gave no parseable verdict") {
		t.Fatalf("feedback missing no-parseable-verdict note:\n%s", fb)
	}
	if pass, _ := AggregateQuorum(in.missingMarker, "any"); !pass {
		t.Fatal("any quorum ignored r1's valid approve alongside r2's missing marker")
	}
	if pass, _ := AggregateQuorum(in.missingMarker[1:], "any"); pass {
		t.Fatal("any quorum counted a missing-marker review as approval")
	}
}

func TestReviewQuorumReviewerErrorFailsClosed(t *testing.T) {
	results := []ReviewerVerdict{
		{Reviewer: "r1", Verdict: VerdictApprove, Text: "ok"},
		{Reviewer: "r2", Verdict: VerdictRequestChanges, Err: errors.New("provider timeout")},
	}
	if pass, fb := AggregateQuorum(results, "all"); pass || !strings.Contains(fb, "provider timeout") {
		t.Fatalf("all quorum reviewer error: pass=%v feedback=%q", pass, fb)
	}
	// any: r1 approved so any still passes; when only errored reviewer exists, any fails.
	if pass, _ := AggregateQuorum(results[:0:0], "any"); pass {
		t.Fatal("any quorum passed with zero results")
	}
	if pass, _ := AggregateQuorum(results[1:], "any"); pass {
		t.Fatal("any quorum passed when sole reviewer errored")
	}
	if pass, _ := AggregateQuorum(results, "any"); !pass {
		t.Fatal("any quorum failed despite r1 approving")
	}
}

func TestRunQuorumReviewCancellationAndAnyShortCircuit(t *testing.T) {
	t.Run("any cancels siblings on first valid approve and waits for started goroutines", func(t *testing.T) {
		started := make(chan string, 3)
		sawCancel := make(chan string, 3)
		runFn := func(ctx context.Context, reviewer string) (string, error) {
			started <- reviewer
			switch reviewer {
			case "r1":
				<-started // wait until at least one sibling also started so cancel matters
				return "LGTM\nVERDICT: APPROVE", nil
			default:
				<-ctx.Done()
				sawCancel <- reviewer
				return "", ctx.Err()
			}
		}
		res := RunQuorumReview(context.Background(), []string{"r1", "r2", "r3"}, "any", runFn)
		if !res.Pass || res.Err != nil {
			t.Fatalf("any round result = pass:%v err:%v, want pass:true err:nil", res.Pass, res.Err)
		}
		if len(res.Results) != 3 || res.Results[0].Reviewer != "r1" || res.Results[1].Reviewer != "r2" || res.Results[2].Reviewer != "r3" {
			t.Fatalf("results not in stable reviewer order: %+v", res.Results)
		}
		// All started goroutines must have exited before RunQuorumReview returned.
		if len(sawCancel) != 2 {
			t.Fatalf("expected 2 cancelled sibling runs before return, got %d", len(sawCancel))
		}
	})

	t.Run("parent cancellation returns context error and never rejection", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		runFn := func(ctx context.Context, reviewer string) (string, error) {
			cancel()
			<-ctx.Done()
			return "", ctx.Err()
		}
		res := RunQuorumReview(ctx, []string{"r1"}, "all", runFn)
		if res.Pass {
			t.Fatal("cancelled round reported Pass=true")
		}
		if !errors.Is(res.Err, context.Canceled) {
			t.Fatalf("cancelled round Err = %v, want context.Canceled", res.Err)
		}
	})
}

func TestReviewGateTriggersFireOnlyConfiguredBoundariesOncePerEvent(t *testing.T) {
	var runs atomic.Int32
	var delivered atomic.Int32
	runFn := func(ctx context.Context, reviewer string) (string, error) {
		runs.Add(1)
		return "findings for " + reviewer + "\nVERDICT: REQUEST_CHANGES", nil
	}
	gate := &ReviewGate{
		Triggers:  []string{"goal_turn", "file_commit"},
		Quorum:    "all",
		Reviewers: []string{"r1"},
		RunFn:     runFn,
		Deliver: func(ctx context.Context, result ReviewRoundResult) {
			if !result.Pass {
				delivered.Add(1)
			}
		},
	}
	ctx := context.Background()

	// 1. Plain turn without goal turn or file edit / HEAD change: nothing configured matches.
	if gate.HandleSignal(ctx, TriggerSignal{Kind: KindTurnBoundary, TurnIndex: 1, MainOutput: "plain turn"}) {
		t.Fatal("gate fired with only goal_turn+file_commit configured on plain non-edited non-goal turn")
	}
	// 2. goal_turn configured: plain goal turn fires ONCE (one round, not per trigger).
	if !gate.HandleSignal(ctx, TriggerSignal{Kind: KindTurnBoundary, TurnIndex: 2, GoalTurn: true, MainOutput: "goal turn 2"}) {
		t.Fatal("goal_turn signal did not fire goal_turn trigger")
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("round 1 run calls = %d, want 1 (one round per signal)", got)
	}
	// Duplicate same-turn signal must be deduped.
	if gate.HandleSignal(ctx, TriggerSignal{Kind: KindTurnBoundary, TurnIndex: 2, GoalTurn: true, MainOutput: "goal turn 2 dup"}) {
		t.Fatal("duplicate turn signal re-fired review for already reviewed turn")
	}
	// 3. file_commit via FileEdited.
	if !gate.HandleSignal(ctx, TriggerSignal{Kind: KindTurnBoundary, TurnIndex: 3, FileEdited: true, MainOutput: "edited"}) {
		t.Fatal("file_commit did not fire on FileEdited")
	}
	// 4. file_commit via new GitHEAD (deduped on same HEAD on later turn).
	if !gate.HandleSignal(ctx, TriggerSignal{Kind: KindTurnBoundary, TurnIndex: 4, GitHEAD: "abc123", MainOutput: "commit"}) {
		t.Fatal("file_commit did not fire on new GitHEAD")
	}
	if gate.HandleSignal(ctx, TriggerSignal{Kind: KindTurnBoundary, TurnIndex: 5, GitHEAD: "abc123", MainOutput: "same HEAD"}) {
		t.Fatal("file_commit fired on unchanged GitHEAD without edits")
	}
	// 5. goal_complete is NOT a turn-boundary trigger: a gate with ONLY goal_complete
	// configured must never fire on a turn boundary (goal or plain) and fires once per goal EventID.
	onlyGoalComplete := &ReviewGate{
		Triggers:  []string{"goal_complete"},
		Reviewers: []string{"r1"},
		RunFn:     runFn,
	}
	if onlyGoalComplete.HandleSignal(ctx, TriggerSignal{Kind: KindTurnBoundary, TurnIndex: 7, GoalTurn: true}) {
		t.Fatal("goal_complete-only gate fired on turn boundary")
	}
	if !onlyGoalComplete.HandleSignal(ctx, TriggerSignal{Kind: KindGoalComplete, GoalID: "g1", EventID: "ev-1"}) {
		t.Fatal("goal_complete-only gate did not fire on goal_complete signal")
	}
	if onlyGoalComplete.HandleSignal(ctx, TriggerSignal{Kind: KindGoalComplete, GoalID: "g1", EventID: "ev-1"}) {
		t.Fatal("goal_complete fired twice for same EventID")
	}
}

func TestReviewGateAllTriggersDedupeAndInFlightGuard(t *testing.T) {
	var runs atomic.Int32
	runFn := func(ctx context.Context, reviewer string) (string, error) {
		runs.Add(1)
		return "ok\nVERDICT: APPROVE", nil
	}
	deliveries := make(chan ReviewRoundResult, 16)
	gate := &ReviewGate{
		Triggers:  []string{"turn_end", "goal_turn", "file_commit", "goal_complete", "run_complete"},
		Quorum:    "any",
		Reviewers: []string{"r1"},
		RunFn:     runFn,
		Deliver: func(ctx context.Context, result ReviewRoundResult) {
			deliveries <- result
		},
	}
	assertCombinedTurnBoundaryDeduped(t, gate, &runs)
	assertGoalAndRunCompleteEventDedupe(t, gate, &runs)
	assertInFlightGateRejectsConcurrentSignal(t)
	assertCancelledGateSignalNeverDelivers(t)
}

func assertCombinedTurnBoundaryDeduped(t *testing.T, gate *ReviewGate, runs *atomic.Int32) {
	t.Helper()
	ctx := context.Background()
	if !gate.HandleSignal(ctx, TriggerSignal{Kind: KindTurnBoundary, TurnIndex: 10, GoalTurn: true, FileEdited: true}) {
		t.Fatal("turn boundary with all triggers enabled should fire")
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("combined turn boundary started %d runs for 1 reviewer, want 1", got)
	}
	if gate.HandleSignal(ctx, TriggerSignal{Kind: KindTurnBoundary, TurnIndex: 10, GoalTurn: true, FileEdited: true}) {
		t.Fatal("duplicate combined turn boundary fired again")
	}
}

func assertGoalAndRunCompleteEventDedupe(t *testing.T, gate *ReviewGate, runs *atomic.Int32) {
	t.Helper()
	ctx := context.Background()
	before := runs.Load()
	if !gate.HandleSignal(ctx, TriggerSignal{Kind: KindGoalComplete, GoalID: "g1", EventID: "done-1"}) {
		t.Fatal("goal_complete signal did not fire")
	}
	if gate.HandleSignal(ctx, TriggerSignal{Kind: KindGoalComplete, GoalID: "g1", EventID: "done-1"}) {
		t.Fatal("duplicate goal_complete EventID fired twice")
	}
	if runs.Load() != before+1 {
		t.Fatalf("goal_complete runs delta = %d, want 1", runs.Load()-before)
	}

	before = runs.Load()
	if !gate.HandleSignal(ctx, TriggerSignal{Kind: KindRunComplete, RunID: "run-1"}) {
		t.Fatal("run_complete signal did not fire")
	}
	if gate.HandleSignal(ctx, TriggerSignal{Kind: KindRunComplete, RunID: "run-1"}) {
		t.Fatal("duplicate run_complete RunID fired twice")
	}
	if !gate.HandleSignal(ctx, TriggerSignal{Kind: KindRunComplete, RunID: "run-2"}) {
		t.Fatal("distinct run_complete RunID did not fire")
	}
	if runs.Load() != before+2 {
		t.Fatalf("run_complete runs delta = %d, want 2", runs.Load()-before)
	}
}

func assertInFlightGateRejectsConcurrentSignal(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	blockingStarted := make(chan struct{}, 1)
	release := make(chan struct{})
	blockGate := &ReviewGate{
		Triggers:  []string{"turn_end"},
		Reviewers: []string{"r1"},
		RunFn: func(ctx context.Context, reviewer string) (string, error) {
			blockingStarted <- struct{}{}
			select {
			case <-release:
				return "done\nVERDICT: APPROVE", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		},
	}
	firstDone := make(chan bool, 1)
	go func() {
		firstDone <- blockGate.HandleSignal(ctx, TriggerSignal{Kind: KindTurnBoundary, TurnIndex: 1})
	}()
	select {
	case <-blockingStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("blocking review round never started")
	}
	busyResult := make(chan bool, 1)
	go func() {
		busyResult <- blockGate.HandleSignal(ctx, TriggerSignal{Kind: KindTurnBoundary, TurnIndex: 2})
	}()
	select {
	case got := <-busyResult:
		if got {
			t.Error("HandleSignal returned true while previous review round still in flight")
		}
	case <-time.After(2 * time.Second):
		t.Error("HandleSignal blocked on in-flight review instead of returning false")
	}
	close(release)
	select {
	case got := <-firstDone:
		if !got {
			t.Error("first HandleSignal returned false, want true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first HandleSignal never finished")
	}
}

func assertCancelledGateSignalNeverDelivers(t *testing.T) {
	t.Helper()
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	calledDeliver := false
	cancelGate := &ReviewGate{
		Triggers:  []string{"turn_end"},
		Reviewers: []string{"r1"},
		RunFn: func(ctx context.Context, reviewer string) (string, error) {
			return "", ctx.Err()
		},
		Deliver: func(ctx context.Context, result ReviewRoundResult) {
			calledDeliver = true
		},
	}
	_ = cancelGate.HandleSignal(cancelCtx, TriggerSignal{Kind: KindTurnBoundary, TurnIndex: 99})
	if calledDeliver {
		t.Error("Deliver called for cancelled context")
	}
}

func TestWorkflowCompanionGatedModeRoundTripsThroughStateMapping(t *testing.T) {
	// Existing iota values must never shift; WorkflowCompanionGated is appended last.
	if WorkflowInactive != 0 || WorkflowCompanionMinor != 1 || WorkflowAgentDriven != 2 || WorkflowRunning != 3 {
		t.Fatalf("existing WorkflowMode iota values shifted: %v %v %v %v", WorkflowInactive, WorkflowCompanionMinor, WorkflowAgentDriven, WorkflowRunning)
	}
	if WorkflowCompanionGated != WorkflowRunning+1 {
		t.Fatalf("WorkflowCompanionGated = %d, want WorkflowRunning+1 (%d)", WorkflowCompanionGated, WorkflowRunning+1)
	}

	orch := &ForegroundOrchestrator{}
	orch.SetMode(WorkflowCompanionGated)
	if got := orch.Mode(); got != WorkflowCompanionGated {
		t.Fatalf("Mode() = %v, want WorkflowCompanionGated", got)
	}
	if label := orch.ModeLabel(); !strings.Contains(label, "gated") {
		t.Fatalf("ModeLabel() = %q, want label naming gated", label)
	}

	// SuspendCompanion / ResumeCompanion round-trip through savedMode state mapping.
	orch.SuspendCompanion()
	if got := orch.Mode(); got != WorkflowInactive {
		t.Fatalf("after SuspendCompanion Mode() = %v, want WorkflowInactive", got)
	}
	orch.ResumeCompanion()
	if got := orch.Mode(); got != WorkflowCompanionGated {
		t.Fatalf("after ResumeCompanion Mode() = %v, want WorkflowCompanionGated", got)
	}

	// AfterMainTurn must NOT run minor companion review in gated mode (pool nil proves early return).
	if err := orch.AfterMainTurn(context.Background(), "main output"); err != nil {
		t.Fatalf("AfterMainTurn on gated mode returned error: %v", err)
	}
}
