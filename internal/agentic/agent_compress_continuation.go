// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package agentic

// Continuation tail for AUTOMATIC compaction.
//
// A summarize compaction replaces history with the checkpoint pair
// [user(preamble + <compacted-summary>), assistant(summary)]
// (compactOrdered). That landing is correct for a MANUAL /compress, which runs
// at a turn boundary: the user's next message supplies the continuation point,
// and the pair ends on an assistant turn so that message alternates cleanly.
//
// It is wrong for the two AUTOMATIC callers, which compact while the turn is in
// flight (prepareTurn right after the user's request was appended, and
// startStreamRound round>0 with tool results pending). There, nothing follows
// the pair: the in-flight request and the tool results the model had just
// received are shadowed, and the next request ends on the checkpoint echo. The
// model's only available continuation is to restate that echo, and because a
// long restatement looks like a complete answer the loop ends the turn
// (2026-12-05 got export: hard-layer compaction mid-turn summarized 102 of 103
// messages / 265k tokens; the post-compaction request carried 3 messages
// [system, checkpoint, echo]; the model re-emitted the 13,172-char checkpoint
// verbatim with finish_reason=stop and no tool calls, and the user had to type
// "Resume work" to restart).
//
// Automatic compaction therefore lands the checkpoint pair PLUS the current
// turn's continuation tail: the chain-safe span starting at the last user
// message. The checkpoint carries the durable background, the tail carries the
// live task, and the post-compaction request ends on the message the model must
// act on (the user request or the pending tool results) instead of on the
// checkpoint echo.

// continuationTailBoundary returns the index at which the current turn starts —
// the last user message, widened backwards so no tool-call chain is split.
// len(history) means "no continuation tail" (no user message in history).
func continuationTailBoundary(history []Message) int {
	if len(history) == 0 {
		return 0
	}
	boundary := findCompressionBoundary(history, 1)
	if boundary < 0 {
		return 0
	}
	if boundary > len(history) {
		return len(history)
	}
	return boundary
}

// continuationTailTokens is the token cost of a continuation tail.
func continuationTailTokens(tail []Message) int {
	total := 0
	for i := range tail {
		total += messageTokenCount(&tail[i])
	}
	return total
}

// continuationTailBudget bounds the continuation tail at half of the history
// budget that remains under the hard ceiling once the fixed per-request cost is
// paid. The other half is left to the checkpoint pair, so a compaction can
// never land a context that is still over the ceiling that fired it (which
// would re-trigger compression — or the destructive fallback — on the very
// next round). Zero means "no measurable window": the tail is then kept as-is.
func (a *Agent) continuationTailBudget() int {
	maxTokens := a.effectiveMaxTokens()
	if maxTokens <= 0 {
		return 0
	}
	hard := a.cfg.ContextCompression.resolveThresholds().effectiveHard()
	if hard <= 0 {
		return 0
	}
	budget := maxTokens*hard/100 - a.fixedCostTokens()
	if budget <= 0 {
		return 0
	}
	return budget / 2
}

// boundedContinuationTail returns the current turn's tail fitted to budget by
// eliding its OLDEST tool-result bodies with the micro-compaction marker.
// Eliding oldest-first keeps the round the model is actually resuming — the
// assistant's calls plus the results it has not yet acted on — intact, and the
// newest tool result is never elided, because that is the one the model was
// about to reason over; replacing it would force a re-run of the very tool the
// tail exists to preserve. The model still sees that older results existed and
// can re-read a file if it needs the content back. A tail over budget even with
// every older tool result elided (for example one huge user message) is returned
// as-is: the user's own words are never truncated by compaction, and the
// ceiling enforcer owns that case.
func (a *Agent) boundedContinuationTail(tail []Message, budget int) []Message {
	if len(tail) == 0 {
		return nil
	}
	out := append([]Message(nil), tail...)
	if budget <= 0 {
		return out
	}
	if continuationTailTokens(out) <= budget {
		return out
	}
	marker := microFallbackConfig(a.cfg.ContextCompression.MicroCompaction).TruncatedMarker
	elideOldestToolResults(out, newestToolIndex(out), budget, marker)
	if a.cfg.Logger != nil {
		a.cfg.Logger.Log(Info, "Compaction continuation tail elided to fit budget %d (tail now %d tokens, %d messages)",
			budget, continuationTailTokens(out), len(out))
	}
	return out
}

// newestToolIndex returns the index of the newest tool message in msgs, or -1
// when the span carries none.
func newestToolIndex(msgs []Message) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == ToolRole {
			return i
		}
	}
	return -1
}

// elideOldestToolResults replaces the bodies of the oldest tool results in msgs
// with marker, oldest first, until the span fits budget. skip names the index
// that must never be elided (the newest tool result); tool bodies already at or
// below the marker's own size are left alone, since eliding them would not free
// anything. Returns the span's token count after the pass; msgs is mutated.
func elideOldestToolResults(msgs []Message, skip, budget int, marker string) int {
	total := continuationTailTokens(msgs)
	markerTokens := estimateTokens(marker)
	for i := range msgs {
		if total <= budget {
			break
		}
		if i == skip || msgs[i].Role != ToolRole {
			continue
		}
		before := messageTokenCount(&msgs[i])
		if before <= markerTokens {
			continue
		}
		msgs[i].Content = marker
		total -= before - messageTokenCount(&msgs[i])
	}
	return total
}

// continuationTail returns where the continuation tail starts (the shadowed
// boundary) and the tail itself, already bounded. It returns a nil tail with
// boundary == len(history) when history carries no user message, and when the
// span ends on a completed assistant turn — a plain assistant answer has no
// pending work to act on, so the bare checkpoint pair is the correct landing
// there (the trailing turn is exactly what the checkpoint just summarized).
func (a *Agent) continuationTail(history []Message) (boundary int, tail []Message) {
	boundary = continuationTailBoundary(history)
	if boundary >= len(history) {
		return len(history), nil
	}
	last := history[len(history)-1]
	if last.Role == Assistant && len(last.ToolCalls) == 0 {
		return len(history), nil
	}
	return boundary, a.boundedContinuationTail(history[boundary:], a.continuationTailBudget())
}
