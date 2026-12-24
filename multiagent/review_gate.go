// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package multiagent

import (
	"context"
	"strconv"
	"sync"

	"github.com/pijalu/goa/config"
)

// Signal kinds understood by ReviewGate.HandleSignal. A combined turn-boundary
// signal evaluates all turn-boundary triggers (turn_end, goal_turn, file_commit)
// together in at most ONE review round per turn; goal_complete and run_complete
// are distinct boundary kinds so they never double-fire on turn boundaries.
const (
	KindTurnBoundary = "turn_boundary"
	KindGoalComplete = config.TeamTriggerGoalComplete
	KindRunComplete  = config.TeamTriggerRunComplete
)

// TriggerSignal carries the boundary facts a ReviewGate evaluates. Callers
// supply exact boundary data (no global polling inside the gate).
type TriggerSignal struct {
	Kind        string
	EventID     string
	TurnIndex   int
	GoalTurn    bool
	FileEdited  bool
	GitHEAD     string
	GoalID      string
	RunID       string
	MainOutput  string
	DiffSummary string
}

// ReviewGate coordinates configured review triggers, in-flight non-overlap,
// per-boundary dedupe, and quorum review execution. HandleSignal is synchronous
// on the supplied ctx (callers that want async dispatch run it on their own
// session-context goroutine). All dedupe/inFlight state is mutex-guarded and
// marked BEFORE running the review.
type ReviewGate struct {
	Triggers  []string
	Quorum    string
	Reviewers []string
	RunFn     func(ctx context.Context, reviewer string) (string, error)
	// Deliver is invoked after a completed round when ctx.Err() == nil (both
	// pass and fail results are passed; adapter decides pass delivery policy).
	Deliver func(ctx context.Context, result ReviewRoundResult)

	mu                  sync.Mutex
	inFlight            bool
	lastTurnByTrigger   map[string]int
	lastGitHEAD         string
	lastGoalCompleteKey string
	lastRunCompleteKey  string
}

type triggerSignalCtxKey struct{}

// WithTriggerSignal attaches sig to ctx for RunFn reviewers.
func WithTriggerSignal(ctx context.Context, sig TriggerSignal) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, triggerSignalCtxKey{}, sig)
}

// TriggerSignalFromContext returns the boundary signal that started a review round.
func TriggerSignalFromContext(ctx context.Context) (TriggerSignal, bool) {
	if ctx == nil {
		return TriggerSignal{}, false
	}
	sig, ok := ctx.Value(triggerSignalCtxKey{}).(TriggerSignal)
	return sig, ok
}

// SeedGitHEAD records the baseline git HEAD observed when a gate is installed
// so pre-existing commits do not trigger file_commit on the first turn.
func (g *ReviewGate) SeedGitHEAD(head string) {
	if g == nil || head == "" {
		return
	}
	g.mu.Lock()
	g.lastGitHEAD = head
	g.mu.Unlock()
}

// HandleSignal evaluates sig, running and delivering the review round outcome.
func (g *ReviewGate) HandleSignal(ctx context.Context, sig TriggerSignal) bool {
	if g == nil {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	res, ran := g.EvaluateSignal(ctx, sig)
	if !ran || ctx.Err() != nil || res.Err != nil {
		return ran
	}
	if g.Deliver != nil {
		g.Deliver(ctx, res)
	}
	return true
}

// EvaluateSignal claims a fresh matching boundary and runs one quorum review
// synchronously on ctx WITHOUT calling Deliver (for synchronous callers such as
// goal_complete pre-challenge review). Returns ran=false when busy/deduped.
func (g *ReviewGate) EvaluateSignal(ctx context.Context, sig TriggerSignal) (ReviewRoundResult, bool) {
	if g == nil {
		return ReviewRoundResult{}, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !g.claimTriggers(ctx, sig) {
		return ReviewRoundResult{}, false
	}
	defer g.releaseInFlight()
	res := RunQuorumReview(WithTriggerSignal(ctx, sig), g.Reviewers, g.Quorum, g.RunFn)
	return res, true
}

func (g *ReviewGate) claimTriggers(ctx context.Context, sig TriggerSignal) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.inFlight || ctx.Err() != nil {
		return false
	}
	candidates := g.matchingTriggersLocked(sig)
	fresh := g.filterFreshTriggersLocked(candidates, sig)
	if len(fresh) == 0 {
		return false
	}
	g.markTriggersLocked(fresh, sig)
	g.inFlight = true
	return true
}

func (g *ReviewGate) releaseInFlight() {
	g.mu.Lock()
	g.inFlight = false
	g.mu.Unlock()
}

func (g *ReviewGate) triggerSetLocked() map[string]bool {
	set := make(map[string]bool, len(g.Triggers))
	for _, tr := range g.Triggers {
		set[tr] = true
	}
	return set
}

func (g *ReviewGate) matchingTriggersLocked(sig TriggerSignal) []string {
	set := g.triggerSetLocked()
	switch sig.Kind {
	case KindTurnBoundary:
		return matchTurnBoundaryTriggers(set, g.lastGitHEAD, sig)
	case KindGoalComplete:
		if set[config.TeamTriggerGoalComplete] {
			return []string{config.TeamTriggerGoalComplete}
		}
	case KindRunComplete:
		if set[config.TeamTriggerRunComplete] {
			return []string{config.TeamTriggerRunComplete}
		}
	}
	return nil
}

func matchTurnBoundaryTriggers(set map[string]bool, lastGitHEAD string, sig TriggerSignal) []string {
	var out []string
	if set[config.TeamTriggerTurnEnd] {
		out = append(out, config.TeamTriggerTurnEnd)
	}
	if set[config.TeamTriggerGoalTurn] && sig.GoalTurn {
		out = append(out, config.TeamTriggerGoalTurn)
	}
	if set[config.TeamTriggerFileCommit] && (sig.FileEdited || (sig.GitHEAD != "" && sig.GitHEAD != lastGitHEAD)) {
		out = append(out, config.TeamTriggerFileCommit)
	}
	return out
}

func (g *ReviewGate) filterFreshTriggersLocked(candidates []string, sig TriggerSignal) []string {
	fresh := make([]string, 0, len(candidates))
	for _, trig := range candidates {
		switch trig {
		case config.TeamTriggerTurnEnd, config.TeamTriggerGoalTurn, config.TeamTriggerFileCommit:
			if last, ok := g.lastTurnByTrigger[trig]; ok && sig.TurnIndex <= last {
				continue
			}
		case config.TeamTriggerGoalComplete:
			if key := goalCompleteKey(sig); key != "" && key == g.lastGoalCompleteKey {
				continue
			}
		case config.TeamTriggerRunComplete:
			if key := runCompleteKey(sig); key != "" && key == g.lastRunCompleteKey {
				continue
			}
		}
		fresh = append(fresh, trig)
	}
	return fresh
}

func (g *ReviewGate) markTriggersLocked(triggers []string, sig TriggerSignal) {
	if g.lastTurnByTrigger == nil {
		g.lastTurnByTrigger = map[string]int{}
	}
	for _, trig := range triggers {
		switch trig {
		case config.TeamTriggerTurnEnd, config.TeamTriggerGoalTurn, config.TeamTriggerFileCommit:
			g.lastTurnByTrigger[trig] = sig.TurnIndex
			if trig == config.TeamTriggerFileCommit && sig.GitHEAD != "" {
				g.lastGitHEAD = sig.GitHEAD
			}
		case config.TeamTriggerGoalComplete:
			g.lastGoalCompleteKey = goalCompleteKey(sig)
		case config.TeamTriggerRunComplete:
			g.lastRunCompleteKey = runCompleteKey(sig)
		}
	}
}

func goalCompleteKey(sig TriggerSignal) string {
	if sig.EventID != "" {
		return "ev:" + sig.EventID
	}
	if sig.GoalID != "" || sig.TurnIndex != 0 {
		return "goal:" + sig.GoalID + ":turn:" + strconv.Itoa(sig.TurnIndex)
	}
	return ""
}

func runCompleteKey(sig TriggerSignal) string {
	if sig.EventID != "" {
		return "ev:" + sig.EventID
	}
	if sig.RunID != "" {
		return "run:" + sig.RunID
	}
	return ""
}
