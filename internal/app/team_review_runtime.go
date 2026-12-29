// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"context"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/multiagent"
)

var (
	goalCompleteReviewSeq atomic.Uint64
	teamRunReviewSeq      atomic.Uint64
)

// wireTeamReviewRuntime installs ONE static subscription per signal source for
// the process session. Every callback reads the live orchestrator ReviewGate
// dynamically, so switching/deactivating teams never stacks subscriptions and
// never leaks stale gates. Safe on partially nil headless subsystems.
func wireTeamReviewRuntime(subs *subsystems) {
	if subs == nil {
		return
	}
	if subs.agentMgr != nil {
		subs.agentMgr.SetTurnReviewHook(func(ctx context.Context, ev core.TurnReviewEvent) {
			emitTeamTurnReviewSignal(subs, ctx, ev)
		})
	}
	if subs.goalManager != nil && subs.goalManager.Mode != nil {
		subs.goalManager.Mode.SetCompletionReviewFunc(func(ctx context.Context, in goal.CompletionReviewInput) (bool, string, error) {
			return runTeamCompletionReview(subs, ctx, in)
		})
	}
	if subs.teamManager != nil {
		subs.teamManager.SetWorkflowRunFinishedCallback(func(teamName string, err error) {
			if subs.agentMgr == nil || err != nil {
				return
			}
			runID := fmt.Sprintf("%s-%d", teamName, teamRunReviewSeq.Add(1))
			go emitTeamRunCompleteSignal(subs, teamName, runID, err)
		})
	}
}

func activeGatedReviewGate(subs *subsystems) *multiagent.ReviewGate {
	if subs == nil || subs.foregroundOrch == nil || subs.foregroundOrch.Mode() != multiagent.WorkflowCompanionGated {
		return nil
	}
	return subs.foregroundOrch.ReviewGate()
}

func emitTeamTurnReviewSignal(subs *subsystems, ctx context.Context, ev core.TurnReviewEvent) {
	gate := activeGatedReviewGate(subs)
	if gate == nil || ctx == nil || ctx.Err() != nil {
		return
	}
	head := ""
	if slices.Contains(gate.Triggers, config.TeamTriggerFileCommit) {
		head = defaultGitHEAD(ctx, subs.projectDir)
	}
	_ = gate.HandleSignal(ctx, multiagent.TriggerSignal{
		Kind:        multiagent.KindTurnBoundary,
		TurnIndex:   ev.TurnIndex,
		GoalTurn:    ev.GoalTurn,
		FileEdited:  ev.FileEdited,
		GitHEAD:     head,
		GoalID:      ev.GoalID,
		MainOutput:  ev.MainOutput,
		DiffSummary: ev.DiffSummary,
	})
}

func runTeamCompletionReview(subs *subsystems, ctx context.Context, in goal.CompletionReviewInput) (bool, string, error) {
	if ctx != nil && ctx.Err() != nil {
		return false, "", ctx.Err()
	}
	gate := activeGatedReviewGate(subs)
	if gate == nil || !slices.Contains(gate.Triggers, config.TeamTriggerGoalComplete) {
		return true, "", nil
	}
	if ctx == nil {
		return true, "", nil
	}
	prompt := fmt.Sprintf("Goal completion claim to audit before done-gate:\nobjective: %s\ncriterion: %s\nevidence: %s\n",
		in.Objective, in.Criterion, in.Evidence)
	eventID := fmt.Sprintf("goal-complete-%d", goalCompleteReviewSeq.Add(1))
	res, ran := gate.EvaluateSignal(ctx, multiagent.TriggerSignal{
		Kind:       multiagent.KindGoalComplete,
		EventID:    eventID,
		GoalID:     in.GoalID,
		MainOutput: prompt,
	})
	if ctx.Err() != nil {
		return false, "", ctx.Err()
	}
	if res.Err != nil {
		return false, "", res.Err
	}
	if !ran {
		// Another round is in flight: coalesce (done-gate verify/judge still run).
		return true, "", nil
	}
	return res.Pass, res.Feedback, nil
}

func emitTeamRunCompleteSignal(subs *subsystems, teamName, runID string, runErr error) bool {
	if runErr != nil {
		return false
	}
	gate := activeGatedReviewGate(subs)
	if gate == nil || subs.agentMgr == nil || !slices.Contains(gate.Triggers, config.TeamTriggerRunComplete) {
		return false
	}
	ctx := subs.agentMgr.ReviewContext()
	if ctx.Err() != nil {
		return false
	}
	return gate.HandleSignal(ctx, multiagent.TriggerSignal{
		Kind:       multiagent.KindRunComplete,
		RunID:      runID,
		MainOutput: fmt.Sprintf("Team workflow run for team %q (id %s) completed successfully.", teamName, runID),
	})
}

func buildGatedReviewPrompt(sig multiagent.TriggerSignal) string {
	var b strings.Builder
	b.WriteString("Review the main agent's work for this trigger event. Report concrete bugs or risks and actionable fixes.\n")
	if sig.GoalID != "" {
		fmt.Fprintf(&b, "Active goal: %s\n", sig.GoalID)
	}
	if sig.RunID != "" {
		fmt.Fprintf(&b, "Workflow run: %s\n", sig.RunID)
	}
	if sig.MainOutput != "" {
		b.WriteString("\nMain agent output / context:\n")
		b.WriteString(sig.MainOutput)
		b.WriteByte('\n')
	}
	if sig.DiffSummary != "" {
		b.WriteString("\nSuccessful file edits this turn:\n")
		b.WriteString(sig.DiffSummary)
		b.WriteByte('\n')
	}
	if sig.FileEdited {
		b.WriteString("(Files were created or edited during this turn; use read-only tools to inspect the current files if needed.)\n")
	}
	return b.String()
}

func defaultGitHEAD(ctx context.Context, dir string) string {
	if dir == "" {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
