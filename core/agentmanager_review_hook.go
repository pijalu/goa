// SPDX-License-Identifier: GPL-3.0-or-later

package core

import (
	"context"
	"strings"

	"github.com/pijalu/goa/internal/agentic"
)

// TurnReviewEvent carries the facts of one completed main turn for gated review.
type TurnReviewEvent struct {
	TurnIndex   int
	GoalTurn    bool
	FileEdited  bool
	GoalID      string
	MainOutput  string
	DiffSummary string
}

type goalTurnCtxKey struct{}

// WithGoalTurnContext marks ctx as belonging to a GoalDriver continuation turn.
func WithGoalTurnContext(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, goalTurnCtxKey{}, true)
}

// IsGoalTurnContext reports whether ctx was marked by WithGoalTurnContext.
func IsGoalTurnContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(goalTurnCtxKey{}).(bool)
	return v
}

// SetTurnReviewHook replaces the host turn-review hook (single subscription,
// never stacked across team switches). Hook runs asynchronously on ReviewContext.
func (am *AgentManager) SetTurnReviewHook(hook func(ctx context.Context, ev TurnReviewEvent)) {
	am.mu.Lock()
	am.turnReviewHook = hook
	am.mu.Unlock()
}

// TrackTurnRunContext associates the active turn's run ctx with EventEnd-driven
// finalizeTurn and restores the prior value on return.
func (am *AgentManager) TrackTurnRunContext(ctx context.Context) func() {
	am.mu.Lock()
	prev := am.turnRunCtx
	am.turnRunCtx = ctx
	am.mu.Unlock()
	return func() {
		am.mu.Lock()
		if am.turnRunCtx == ctx {
			am.turnRunCtx = prev
		}
		am.mu.Unlock()
	}
}

// ReviewContext returns the session-scoped cancellable context for background
// review rounds (cancelled on StopSession / Esc / CancelTurn, recreated after).
func (am *AgentManager) ReviewContext() context.Context {
	am.mu.Lock()
	defer am.mu.Unlock()
	return am.reviewContextLocked()
}

func (am *AgentManager) reviewContextLocked() context.Context {
	if am.reviewCtx == nil || am.reviewCtx.Err() != nil {
		am.reviewCtx, am.reviewCancel = context.WithCancel(context.Background())
	}
	return am.reviewCtx
}

func (am *AgentManager) cancelReviewLocked() {
	if am.reviewCancel != nil {
		am.reviewCancel()
	}
	am.reviewCtx = nil
	am.reviewCancel = nil
}

func (am *AgentManager) emitTurnReviewSignal(ev agentic.OutputEvent, mainOutput string) {
	if ev.Metadata != nil && ev.Metadata["cancelled"] == "true" {
		return
	}
	am.mu.Lock()
	hook := am.turnReviewHook
	turnCtx := am.turnRunCtx
	am.mu.Unlock()
	if hook == nil || turnCtx == nil || turnCtx.Err() != nil {
		return
	}
	rec := am.turnRecorder.LastTurn()
	fileEdited, diffSummary := turnEditSummary(rec)
	turnIndex := 0
	if rec != nil {
		turnIndex = rec.Number
	}
	info := TurnReviewEvent{
		TurnIndex:   turnIndex,
		GoalTurn:    IsGoalTurnContext(turnCtx),
		FileEdited:  fileEdited,
		GoalID:      am.currentGoalID(),
		MainOutput:  mainOutput,
		DiffSummary: diffSummary,
	}
	go hook(am.ReviewContext(), info)
}

func turnEditSummary(rec *TurnRecord) (bool, string) {
	if rec == nil {
		return false, ""
	}
	var parts []string
	for _, tc := range rec.ToolCalls {
		if tc.Name != "write" && tc.Name != "edit" {
			continue
		}
		tr, ok := toolResultForCall(rec.ToolResults, tc)
		if !ok || isToolResultError(tr.Result) {
			continue
		}
		parts = append(parts, tc.Name+": "+truncateRunes(tc.Input, 500))
	}
	joined := strings.Join(parts, "\n")
	return len(parts) > 0, truncateRunes(joined, 2000)
}

func toolResultForCall(results []TurnToolResult, tc TurnToolCall) (TurnToolResult, bool) {
	for _, tr := range results {
		if tc.CallID != "" && tr.CallID == tc.CallID {
			return tr, true
		}
	}
	if tc.CallID == "" {
		for _, tr := range results {
			if tr.Name == tc.Name {
				return tr, true
			}
		}
	}
	return TurnToolResult{}, false
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}
