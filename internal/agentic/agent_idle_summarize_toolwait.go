// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package agentic

import (
	"context"
	"errors"
	"fmt"

	"github.com/pijalu/goa/internal/agentic/provider"
)

// Tool-wait idle summarize: when a tool call (ask_user_question waiting on the
// user, a permission prompt, or a slow command) runs longer than
// context_compression.idle_summarize.delay_seconds, compress the conversation
// BEFORE the open tool call and append the tool call request/reply after the
// checkpoint.
//
// Why this order avoids a cache miss:
//   - At Delay (default 240s, before typical 5m provider cache TTL expiry) the
//     summarize request replays the exact pre-tool conversation prefix H that
//     the provider already cached, so summarize itself is a prefix-cache hit.
//   - After the user's answer / tool result finally arrives — often past cache
//     TTL — the next model request carries only the compact checkpoint plus the
//     verbatim tool call request/reply instead of re-sending the whole expired
//     transcript as fresh uncached input.
//   - The pending tool call request and its replies are never fed through the
//     summarizer or dropped by checkpoint landing: the checkpoint lands first,
//     then the exact assistant tool_calls message and tool results follow it in
//     protocol order (Hard Rule 7: non-append rewrite rotates cacheGeneration).

type idleToolWaitContextKey struct{}
type idleGenerationContextKey struct{}

func idleToolWaitFromContext(ctx context.Context) bool {
	v, _ := ctx.Value(idleToolWaitContextKey{}).(bool)
	return v
}

func idleGenerationFromContext(ctx context.Context) uint64 {
	v, _ := ctx.Value(idleGenerationContextKey{}).(uint64)
	return v
}

// toolWaitSnapshot captures the open tool round boundary and pre-tool history
// without mutating live a.history during the summarize LLM call.
type toolWaitSnapshot struct {
	preTool        []Message
	cutIdx         int
	firstCallID    string
	before         ContextStats
	shadowedTokens int
}

// snapshotToolWaitHistory snapshots history[:toolRoundStartIdx] (the
// conversation BEFORE the open tool call). ok=false when no tool batch is
// currently awaiting results or the idle-summarize gate is closed.
func (a *Agent) snapshotToolWaitHistory() (toolWaitSnapshot, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.processing || !a.toolRoundOpen || a.toolRoundStartIdx <= 0 || a.toolRoundStartIdx >= len(a.history) {
		return toolWaitSnapshot{}, false
	}
	cutIdx := a.toolRoundStartIdx
	head := a.history[cutIdx]
	if head.Role != Assistant || len(head.ToolCalls) == 0 {
		return toolWaitSnapshot{}, false
	}
	if !a.idleSummarizeGateOpenLocked(a.cfg.ContextCompression.IdleSummarize) {
		return toolWaitSnapshot{}, false
	}
	preTool := append([]Message(nil), a.history[:cutIdx]...)
	return toolWaitSnapshot{
		preTool:        preTool,
		cutIdx:         cutIdx,
		firstCallID:    head.ToolCalls[0].ID,
		before:         a.computeContextStats(),
		shadowedTokens: estimateTokensFromHistory(preTool),
	}, true
}

// runToolWaitIdleSummarize executes on the idle-summarize timer goroutine while
// the turn goroutine is blocked inside tool execution. It deliberately does
// NOT take activityMu (the active turn holds activityMu.RLock for its whole
// duration) and does not mutate a.history until the summarize succeeded and
// both the scheduler generation and the open tool round are revalidated under
// lock (s.mu → a.mu, never a.mu → s.mu).
func (a *Agent) runToolWaitIdleSummarize(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	snap, ok := a.snapshotToolWaitHistory()
	if !ok {
		return nil
	}

	txID := newCompactionTxID()
	a.emitCompactionTxStart(txID)
	summary, usage, err := a.summarizeForToolWait(ctx, snap.preTool)
	if errors.Is(err, errNothingToSummarize) {
		a.emitCompactionTxEnd(txID, "")
		return nil
	}
	if err != nil {
		a.emitCompactionTxEnd(txID, err.Error())
		a.reportToolWaitSummarizeError(ctx, err)
		return err
	}

	landed, tail, landedOK := a.swapToolWaitHistory(ctx, summary, snap)
	if !landedOK {
		// Cancelled or superseded before landing: close the transaction with
		// no summary event so replay leaves the live transcript untouched.
		a.emitCompactionTxEnd(txID, "cancelled")
		return nil
	}
	a.emitToolWaitCompactionEvents(txID, landed, tail, usage, snap)
	return nil
}

func (a *Agent) emitToolWaitCompactionEvents(txID, landedSummary string, tail []Message, usage *provider.Usage, snap toolWaitSnapshot) {
	after := a.ContextStats()
	a.emitCompactionTxSummary(&CompactionTx{
		ID:             txID,
		Strategy:       string(CompressionSummarize),
		Summary:        landedSummary,
		Tail:           tail,
		ShadowedStart:  0,
		ShadowedEnd:    snap.cutIdx,
		ShadowedCount:  snap.cutIdx,
		ShadowedTokens: snap.shadowedTokens,
		FreedTokens:    snap.before.EstimatedTokens - after.EstimatedTokens,
		Provider:       string(a.cfg.Model.Provider),
		Model:          a.cfg.Model.ID,
		Usage:          usage,
	})
	a.emitCompactionTxEnd(txID, "")
	removed := snap.cutIdx - 1
	if removed < 0 {
		removed = 0
	}
	a.emitCompaction(string(CompressionSummarize), snap.before, after, removed, 0, landedSummary)
	a.emitContextStats()
}

func (a *Agent) reportToolWaitSummarizeError(ctx context.Context, err error) {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return
	}
	if a.cfg.Logger != nil {
		a.cfg.Logger.Log(Warn, "Tool-wait idle summarize failed: %v", err)
	}
	// injectHostMessage parks into pendingInjections while toolRoundOpen so
	// the note lands AFTER tool results, never between tool_calls and results.
	a.injectHostMessage(Message{
		Type:     Content,
		Role:     System,
		Content:  fmt.Sprintf("[goa-system] Idle summarize failed: %v", err),
		Metadata: map[string]string{"category": "system-notification"},
	})
}

// swapToolWaitHistory atomically replaces history[:cutIdx] with the single
// checkpoint user message while keeping history[cutIdx:] (the pending tool
// call request, plus anything appended after it) verbatim right behind it.
func (a *Agent) swapToolWaitHistory(ctx context.Context, summary string, snap toolWaitSnapshot) (string, []Message, bool) {
	s := a.idleSummarize
	if s == nil {
		return "", nil, false
	}
	gen := idleGenerationFromContext(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.canLandToolWaitLocked(gen) || ctx.Err() != nil {
		return "", nil, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.toolWaitTailIntactLocked(snap) {
		return "", nil, false
	}

	landedSummary, _ := a.fitSummaryToWindow(summary)
	tail := append([]Message(nil), a.history[snap.cutIdx:]...)
	newHistory := make([]Message, 0, 1+len(tail))
	newHistory = append(newHistory, Message{
		Type: Content, Role: User, Content: frameCompactedSummary(landedSummary),
	})
	newHistory = append(newHistory, tail...)

	a.history = newHistory
	a.cacheGeneration++
	a.invalidateContextUsageLocked()
	// Protect the checkpoint (index 0) and the in-flight assistant tool_call
	// message (index 1) from undoLastAssistantMessage on a later stream error.
	a.turnStartHistoryLen = 1 + len(tail)
	return landedSummary, tail, true
}

// canLandToolWaitLocked reports whether the timer's scheduler generation is
// still current and still in tool-wait mode. Caller must hold s.mu.
func (s *idleSummarizeScheduler) canLandToolWaitLocked(gen uint64) bool {
	return !s.closed && s.toolWait && s.generation == gen
}

// toolWaitTailIntactLocked verifies the open tool round still starts at the
// snapshotted assistant tool_calls message and results have not started
// appending. Caller must hold a.mu.
func (a *Agent) toolWaitTailIntactLocked(snap toolWaitSnapshot) bool {
	if !a.toolRoundOpen || a.toolRoundStartIdx != snap.cutIdx || snap.cutIdx >= len(a.history) {
		return false
	}
	head := a.history[snap.cutIdx]
	return head.Role == Assistant && len(head.ToolCalls) > 0 && head.ToolCalls[0].ID == snap.firstCallID
}

// summarizeForToolWait summarizes the pre-tool snapshot without mutating live
// history. If the summarize input itself overflows the context window, it
// shrinks a local copy chain-safe to the input budget and retries once — never
// rewriting a.history's in-flight tool round.
func (a *Agent) summarizeForToolWait(ctx context.Context, preTool []Message) (string, *provider.Usage, error) {
	summary, usage, err := a.summarizeHistoryOn(ctx, preTool)
	if err == nil || errors.Is(err, errNothingToSummarize) || !isContextLengthError(err) {
		return summary, usage, err
	}
	shrunk := shrinkHistorySliceToBudget(preTool, a.summarizeInputBudget())
	if len(shrunk) >= len(preTool) {
		return summary, usage, err
	}
	if a.cfg.Logger != nil {
		a.cfg.Logger.Log(Info, "Tool-wait summarize overflowed (%v); shrinking summarize input from %d to %d messages and retrying", err, len(preTool), len(shrunk))
	}
	return a.summarizeHistoryOn(ctx, shrunk)
}

// shrinkHistorySliceToBudget returns a copy of hist keeping index 0 plus a
// chain-safe tail that fits budget, applying the same cut rules as
// dropOldestToFitLocked (never cut past the last user turn, never leave a
// leading orphaned tool result). Pure: hist is not modified.
func shrinkHistorySliceToBudget(hist []Message, budget int) []Message {
	if len(hist) <= 1 || budget <= 0 {
		return hist
	}
	tok := make([]int, len(hist))
	total := 0
	for i := range hist {
		tok[i] = messageTokenCount(&hist[i])
		total += tok[i]
	}
	if total <= budget {
		return hist
	}
	cut := toolWaitShrinkCut(hist, tok, total, budget)
	for cut < len(hist) && hist[cut].Role == ToolRole {
		cut++
	}
	if cut >= len(hist) {
		return hist
	}
	out := make([]Message, 0, 1+len(hist)-cut)
	out = append(out, hist[0])
	out = append(out, hist[cut:]...)
	return out
}

func toolWaitShrinkCut(hist []Message, tok []int, total, budget int) int {
	cut := len(hist)
	remaining := total - tok[0]
	for k := 1; k < len(hist); k++ {
		if tok[0]+remaining <= budget {
			cut = k
			break
		}
		remaining -= tok[k]
	}
	keepFrom := lastUserMessageIndex(hist)
	if keepFrom < 1 {
		keepFrom = 1
	}
	if cut > keepFrom {
		cut = keepFrom
	}
	return cut
}
