// SPDX-License-Identifier: GPL-3.0-or-later

package agentic

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider"
)

func (a *Agent) emitSyntheticToolResult(tc provider.ContentBlock, result string) {
	a.emitEvent(OutputEvent{
		Type: EventToolCall, State: StateToolCall, ToolName: tc.ToolName, ToolInput: tc.ToolArguments, ToolCallID: tc.ToolCallID,
	})

	a.emitEvent(OutputEvent{
		Type:       EventToolResult,
		State:      StateToolResult,
		ToolName:   tc.ToolName,
		ToolResult: result,
		Text:       result,
		ToolCallID: tc.ToolCallID,
	})
}

// toolBudgetMessage is the synthetic tool result returned when an absolute
// per-turn tool-call cap is configured and exceeded. It tells the model to stop
// calling tools and produce a final answer. This is reserved for optional hard
// safety limits; duplicate-window and consecutive-repeat guardrails use the
// messages below instead.
const toolBudgetMessage = "[goa-system] Tool call budget exceeded. Do not call more tools this turn. Answer based on the information you have already gathered."

// toolLoopMessage is the synthetic tool result returned when the exact same
// tool call is repeated too many times consecutively or too many times within
// the rolling budget window. It warns the model that progress has stalled and
// tells it to change approach.
const toolLoopMessage = "[goa-system] Loop guardrail: this exact tool call was repeated too many times without progress. Stop repeating it. Change your approach or produce a final answer."

// ToolBudgetResultPrefix is the prefix shared by every budget-exceeded tool
// result. Callers (e.g. the TUI layer) use it to recognise synthetic budget
// messages without duplicating the full string.
const ToolBudgetResultPrefix = "[goa-system] Tool call budget exceeded"

// ToolRepeatedMessagePrefix is the prefix of the soft duplicate hint returned
// when the exact same tool call appears twice in the same turn. The TUI uses
// this to recognise guardrail messages and render them as warnings rather than
// successful tool results.
const ToolRepeatedMessagePrefix = "[goa-system] This exact tool call"

// ToolLoopMessagePrefix is the prefix of hard loop guardrails. The TUI uses
// this to recognise guardrail messages and render them as warnings.
const ToolLoopMessagePrefix = "[goa-system] Loop guardrail:"

// IsGuardrailResult reports whether a tool result text is a synthetic
// guardrail/budget message rather than a real tool execution result. The TUI
// uses this to render repeated or looped tool calls as warnings instead of
// success.
func IsGuardrailResult(s string) bool {
	trimmed := strings.TrimSpace(s)
	switch {
	case strings.HasPrefix(trimmed, ToolBudgetResultPrefix):
		return true
	case strings.HasPrefix(trimmed, ToolRepeatedMessagePrefix):
		return true
	case strings.HasPrefix(trimmed, ToolLoopMessagePrefix):
		return true
	case strings.HasPrefix(trimmed, ToolProtocolResultPrefix):
		return true
	default:
		return false
	}
}

// defaultThinkingStallWarn is the default duration of pure thinking before a
// stall warning is emitted, used when Config.ThinkingStallWarn is zero.
const defaultThinkingStallWarn = 60 * time.Second

// defaultThinkingStallStop is the default duration of pure thinking before the
// stream is interrupted, used when Config.ThinkingStallStop is zero. Five
// minutes accommodates high-effort reasoning models, which legitimately think
// for several minutes on large contexts; provider output-token limits are the
// backstop for truly unbounded reasoning.
const defaultThinkingStallStop = 300 * time.Second

// synthesizeAssistantBuffer creates an assistant message from accumulated buffers.
func (a *Agent) synthesizeAssistantBuffer() Message {
	content := a.contentBuf.String()
	thinking := a.thinkingBuf.String()
	// If content is empty but thinking was received (e.g., DeepSeek sends
	// response in reasoning_content field with no content), promote thinking
	// to content so the model knows it has produced output and does not try
	// to continue an unfinished response (which created an infinite loop
	// detected by the guardrail).
	//
	// The thinking field is CLEARED on promotion. Keeping it populated would
	// cause migrateMessage to emit BOTH a text block AND a thinking block with
	// the same text. The OpenAI completions protocol then maps those to BOTH
	// `content` and `reasoning_content` in the API request, so DeepSeek sees
	// its reasoning echoed as regular content — which it re-produces, causing
	// visible duplication in the message bubble.
	if content == "" && thinking != "" {
		content = thinking
		thinking = ""
	}
	msg := Message{
		Type:     Content,
		Role:     Assistant,
		Content:  content,
		Thinking: thinking,
	}
	if content == "" && thinking == "" {
		msg.Delta = true
	}
	return msg
}

// executeTool runs a tool with the given name and input, returning the result.
// shouldBufferToolCall checks whether a tool call from the stream should be
// buffered for concurrent execution. It applies three independent guardrails:
//
//  1. Total-repeat (turn-wide): counts ALL occurrences of the exact same
//     tool+arguments across the entire turn. Controlled by MaxToolRepeatTotal.
//
//  2. Consecutive-repeat: counts CONSECUTIVE identical calls (same tool+args
//     back-to-back). Controlled by MaxToolRepeatConsecutive. A soft warning is
//     emitted at the second consecutive call; a hard loop guard fires at the
//     configured limit.
//
//  3. Rolling-window repeat: counts how many times the same call appears in
//     the last ToolCallLimitResetWindow calls. Controlled by MaxToolCalls.
//     A soft warning is emitted at the second duplicate; a hard loop guard
//     fires at the configured limit.
//
// Tool calls are NEVER rejected entirely (return false) — every call gets
// buffered, keeping the tool_call/tool_result pairing intact for strict
// providers like DeepSeek. Skipped calls are recorded in budgetToolCalls so
// executeBufferedToolCalls substitutes the stored message instead of
// executing, and emitSyntheticToolResult sends TUI events immediately.
func (a *Agent) shouldBufferToolCall(tc provider.ContentBlock) bool {
	callKey := tc.ToolName + "::" + tc.ToolArguments

	a.mu.Lock()
	a.bufferedToolCallCount++
	windowCount, consecutiveCount, windowExceeded, consecutiveExceeded := a.recordToolCallInBudgetWindow(callKey)
	// Near-duplicate bash guard: flag re-runs of the same expensive
	// upstream command with only the trailing filter changed, within one state
	// epoch. This only MARKS the call — the hint is appended to its result in
	// resolveToolResultContent; execution is never blocked.
	if tc.ToolName == "bash" && a.bashReuse != nil {
		upstream := bashUpstreamKey(bashCommandFromArgs(tc.ToolArguments))
		if a.bashReuse.recordUpstream(upstream, a.stateEpoch) {
			a.bashNearDup[tc.ToolCallID] = true
		}
	}
	a.mu.Unlock()

	if a.checkTotalRepeatGuardrail(tc, callKey) {
		return true
	}

	if skipMsg := a.budgetOrRepeatSkipMessage(windowCount, consecutiveCount); skipMsg != "" {
		a.applyToolGuardrail(tc, callKey, skipMsg, windowExceeded, consecutiveExceeded, windowCount, consecutiveCount)
		return true
	}

	// Error-streak guardrail: the same tool has failed several times in a row
	// (with any arguments). Nudge the model once per episode to change approach.
	if streakMsg := a.errorStreakSkipMessage(tc.ToolName); streakMsg != "" {
		a.applyToolGuardrail(tc, callKey, streakMsg, false, false, windowCount, consecutiveCount)
		return true
	}

	// First occurrence: emit tool call event for TUI, then buffer.
	// If a streaming partial was already emitted from handleToolCallPartial,
	// emit a final event (IsDelta=false) so the TUI transitions to running.
	if _, streaming := a.streamingToolCalls[tc.ToolCallID]; streaming {
		a.emitEvent(a.projectToolCallEvent(OutputEvent{
			Type: EventToolCall, State: StateToolCall,
			ToolName: tc.ToolName, ToolInput: tc.ToolArguments, ToolCallID: tc.ToolCallID,
			IsDelta: false,
		}))
		delete(a.streamingToolCalls, tc.ToolCallID)
	} else {
		a.emitEvent(a.projectToolCallEvent(OutputEvent{
			Type: EventToolCall, State: StateToolCall,
			ToolName: tc.ToolName, ToolInput: tc.ToolArguments, ToolCallID: tc.ToolCallID,
		}))
	}
	a.bufferedToolCalls = append(a.bufferedToolCalls, tc)
	return true
}

// checkTotalRepeatGuardrail returns true and buffers the call (skipped)
// when total identical calls exceed MaxToolRepeatTotal.
func (a *Agent) checkTotalRepeatGuardrail(tc provider.ContentBlock, callKey string) bool {
	if a.cfg.MaxToolRepeatTotal <= 0 {
		return false
	}
	a.mu.Lock()
	a.turnToolCalls[callKey]++
	count := a.turnToolCalls[callKey]
	a.mu.Unlock()
	if count <= a.cfg.MaxToolRepeatTotal {
		return false
	}
	a.cfg.Logger.Log(Warn, "MaxToolRepeatTotal guardrail: tool call %q called %d times total this turn", tc.ToolName, count)
	a.applyToolBudgetSkip(tc, toolLoopMessage)
	a.bufferedToolCalls = append(a.bufferedToolCalls, tc)
	return true
}

// budgetOrRepeatSkipMessage returns the appropriate skip message based on
// budgetOrRepeatSkipMessage returns the skip message when a tool call exceeds a
// CONFIGURED repeat limit, or "" when the call may execute. Only the configured
// limits skip execution; a repeat below them is allowed (a model may legitimately
// re-run a tool — re-read a changed file, re-run a test after a fix, poll a
// build). The previous hardcoded `consecutiveCount >= 2` case skipped the 2nd
// identical call outright (scheduleAndRunToolCalls drops budgetToolCalls entries),
// which broke legitimate re-reads/re-runs — the over-sensitive guard.
//
// Priority: hard-loop (consecutive) > rolling-window. Non-consecutive duplicates
// (A, B, A) only trip the rolling-window / total limits, never the consecutive one.
func (a *Agent) budgetOrRepeatSkipMessage(windowCount, consecutiveCount int) string {
	maxConsecutive := a.cfg.MaxToolRepeatConsecutive
	maxWindow := a.cfg.MaxToolCalls

	switch {
	case maxConsecutive > 0 && consecutiveCount > maxConsecutive:
		return fmt.Sprintf("[goa-system] Loop guardrail: this exact tool call was repeated %d consecutive times (limit: %d). Stop repeating the same call. Change your approach or produce a final answer.", consecutiveCount, maxConsecutive)
	case maxWindow > 0 && windowCount > maxWindow:
		windowSize := a.effectiveToolWindowSize()
		return fmt.Sprintf("[goa-system] Loop guardrail: this exact tool call appeared %d times in the last %d calls (limit: %d). Stop repeating the same call. Use the previous result or change approach.", windowCount, windowSize, maxWindow)
	default:
		return ""
	}
}

// effectiveToolWindowSize returns the configured ToolCallLimitResetWindow, or a
// reasonable default derived from MaxToolCalls when it is unset.
func (a *Agent) effectiveToolWindowSize() int {
	window := a.cfg.ToolCallLimitResetWindow
	if window > 0 {
		return window
	}
	window = a.cfg.MaxToolCalls * 3
	if window < 10 {
		window = 10
	}
	if window > 50 {
		window = 50
	}
	return window
}

// applyToolGuardrail records the skip, logs, emits a TUI event, and buffers
// the call so the model still sees the hint in the tool result.
func (a *Agent) applyToolGuardrail(tc provider.ContentBlock, callKey, skipMsg string, windowExceeded, consecutiveExceeded bool, windowCount, consecutiveCount int) {
	a.applyToolBudgetSkip(tc, skipMsg)
	if consecutiveExceeded {
		a.mu.Lock()
		a.repeatRecoveryPending = true
		a.mu.Unlock()
	}
	switch {
	case consecutiveExceeded:
		a.cfg.Logger.Log(Warn, "Hard loop: tool call %q repeated %d times consecutively (limit: %d); substituting hint", tc.ToolName, consecutiveCount, a.cfg.MaxToolRepeatConsecutive)
	case windowExceeded:
		a.cfg.Logger.Log(Warn, "Rolling-window loop: tool call %q appeared %d times in the last %d calls (limit: %d); substituting hint", tc.ToolName, windowCount, a.effectiveToolWindowSize(), a.cfg.MaxToolCalls)
	default:
		a.cfg.Logger.Log(Warn, "Soft repeat: tool call %q repeated %d time(s) in window / %d time(s) consecutively; substituting hint", tc.ToolName, windowCount, consecutiveCount)
	}
	a.emitSyntheticToolResult(tc, skipMsg)
	a.bufferedToolCalls = append(a.bufferedToolCalls, tc)
}

// takeRepeatRecovery consumes the per-turn hard consecutive-repeat latch.
// Clearing it here prevents a cooperative recovery answer from triggering a
// second recovery episode; prepareTurn also clears it before the next user turn.
func (a *Agent) takeRepeatRecovery() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	pending := a.repeatRecoveryPending
	a.repeatRecoveryPending = false
	return pending
}

// applyToolBudgetSkip records a budget-skip message for the tool call ID.
func (a *Agent) applyToolBudgetSkip(tc provider.ContentBlock, msg string) {
	if tc.ToolCallID != "" {
		a.budgetToolCalls[tc.ToolCallID] = msg
	}
}

// errorStreakSkipMessage returns a loop-guardrail message when the incoming
// call targets a tool that is currently in an unbroken streak of consecutive
// failures at or beyond MaxToolErrorStreak. It returns "" when the call may
// execute. The nudge fires only once per episode (errStreakNudged) so the tool
// is not hard-blocked: after the hint the model may retry, and a single success
// (or switching tools) resets the streak. This catches stall patterns exact
// tool+args matching cannot — a model retrying one failing tool with
// ever-changing inputs.
func (a *Agent) errorStreakSkipMessage(toolName string) string {
	if a.cfg.MaxToolErrorStreak <= 0 {
		return ""
	}
	a.mu.Lock()
	streak := a.errStreak
	active := a.errStreakTool == toolName && streak >= a.cfg.MaxToolErrorStreak && !a.errStreakNudged
	if active {
		a.errStreakNudged = true
	}
	a.mu.Unlock()
	if !active {
		return ""
	}
	a.cfg.Logger.Log(Warn, "Error-streak loop: tool %q failed %d consecutive times; substituting hint", toolName, streak)
	return fmt.Sprintf("[goa-system] Loop guardrail: tool %q has failed %d consecutive times without progress. Stop calling it and change your approach: use a different tool, gather what is missing, or produce a final answer.", toolName, streak)
}

// recordToolExecOutcome folds one executed (non-skipped) tool result into the
// loop-detection state. It must be called with a.mu NOT held; it locks
// internally. Two orthogonal signals are updated:
//
//   - stateEpoch: bumped when a state-mutating tool succeeds, which resets the
//     no-progress repeat horizon (see recordToolCallInBudgetWindow).
//   - errStreak: consecutive failures of the same tool, for the error-streak
//     guardrail (see errorStreakSkipMessage). Any success or tool change resets.
func (a *Agent) recordToolExecOutcome(name string, execErr error) {
	mutates := a.toolMutatesState(name)
	a.mu.Lock()
	defer a.mu.Unlock()
	if execErr == nil {
		if mutates {
			a.stateEpoch++
		}
		a.errStreakTool = ""
		a.errStreak = 0
		a.errStreakNudged = false
		return
	}
	if a.errStreakTool == name {
		a.errStreak++
	} else {
		a.errStreakTool = name
		a.errStreak = 1
		a.errStreakNudged = false
	}
}

// toolMutatesState reports whether a successful call to the named tool may
// change observable state, via the optional StateMutator interface. Tools that
// do not implement StateMutator are treated as read-only (no epoch bump).
func (a *Agent) toolMutatesState(name string) bool {
	t, ok := a.reg.Get(name)
	if !ok {
		return false
	}
	m, ok := t.(StateMutator)
	return ok && m.MutatesState()
}

// recordToolCallInBudgetWindow tracks the rolling-window duplicate count and
// consecutive duplicate count for a tool call. It must be called with a.mu held.
//
// State-aware horizon: before counting, the current stateEpoch is compared to
// the epoch seen at the previous call. A successful state-mutating call bumps
// stateEpoch (see recordToolExecOutcome), which resets BOTH the consecutive
// counter and the rolling window. This is what makes edit→test(fail)→edit
// cycles safe: each successful edit opens a new epoch, so re-running the exact
// same test command afterwards is treated as a fresh observation, not a stall.
//
// The consecutive counter increments when the current call matches the
// immediately previous call; otherwise it resets to 1. This catches stuck loops
// where the model repeats the same call back-to-back with no state change.
//
// The rolling-window counter counts how many times the current call key appears
// in the last ToolCallLimitResetWindow calls of the CURRENT epoch. This catches
// duplicates spaced out by read-only calls (which do not bump the epoch).
//
// Returns (windowCount, consecutiveCount, windowExceeded, consecutiveExceeded).
func (a *Agent) recordToolCallInBudgetWindow(callKey string) (windowCount, consecutiveCount int, windowExceeded, consecutiveExceeded bool) {
	if a.cfg.DisableToolBudget {
		return 0, 0, false, false
	}

	// Reset the repeat horizon when the world changed since the last call.
	if a.stateEpoch != a.epochAtLastCall {
		a.recentToolCalls = nil
		a.consecutiveCount = 0
		a.lastCallKey = ""
		a.epochAtLastCall = a.stateEpoch
	}

	window := a.effectiveToolWindowSize()

	// Consecutive-duplicate tracking.
	if a.lastCallKey == callKey {
		a.consecutiveCount++
	} else {
		a.consecutiveCount = 1
	}
	a.lastCallKey = callKey
	consecutiveCount = a.consecutiveCount

	// Maintain rolling window of recent call keys.
	a.recentToolCalls = append(a.recentToolCalls, callKey)
	if len(a.recentToolCalls) > window {
		a.recentToolCalls = a.recentToolCalls[len(a.recentToolCalls)-window:]
	}

	// Count occurrences of the current call key within the window.
	for _, k := range a.recentToolCalls {
		if k == callKey {
			windowCount++
		}
	}

	// Check limits.
	if a.cfg.MaxToolRepeatConsecutive > 0 && consecutiveCount > a.cfg.MaxToolRepeatConsecutive {
		consecutiveExceeded = true
	}
	if a.cfg.MaxToolCalls > 0 && windowCount > a.cfg.MaxToolCalls {
		windowExceeded = true
	}

	return windowCount, consecutiveCount, windowExceeded, consecutiveExceeded
}

// BufferedToolCallCount returns the number of tool calls buffered for the
// current batch. It resets once executeBufferedToolCalls runs, so it only
// reflects the current in-flight batch.
func (a *Agent) BufferedToolCallCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.bufferedToolCallCount
}

// BufferedToolCallsSeen returns how many tool calls from the current batch
// have already produced a result. Used alongside BufferedToolCallCount to
// format progress labels such as "tool calling (x/Y)".
func (a *Agent) BufferedToolCallsSeen() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	total := a.bufferedToolCallCount
	remaining := len(a.bufferedToolCalls)
	if total < remaining {
		return 0
	}
	return total - remaining
}

// executeBufferedToolCalls executes all buffered tool calls concurrently via
// the ToolScheduler, adds the assistant message and results to history, and
// emits result events. Called after the stream ends.
//
// Calls recorded in budgetToolCalls are NOT executed — they receive a
// synthetic budget message as their result. They are still appended to
// history (after the shared assistant message) so the tool_calls array and
// tool results stay paired 1:1, which strict OpenAI-style providers require.
func (a *Agent) executeBufferedToolCalls(ctx context.Context) bool {
	tcs := a.bufferedToolCalls
	a.bufferedToolCalls = nil
	a.mu.Lock()
	a.bufferedToolCallCount = 0
	a.mu.Unlock()
	if len(tcs) == 0 {
		return false
	}

	a.appendAssistantToolCallMessage(tcs)
	realResults := a.scheduleAndRunToolCalls(ctx, tcs)
	// P1 deferred loading: a tool_search result carries Meta["load_tools"] —
	// expose those tools on the next stream round (append-only loaded-tail).
	a.applyToolLoadRequests(realResults)
	// Fold each real execution outcome into loop detection: successful
	// state-mutating calls bump the state epoch (resetting the repeat horizon
	// for the NEXT round), and consecutive same-tool failures feed the
	// error-streak guardrail. Skipped (budget/guardrail) calls have no real
	// result and are ignored here.
	for _, r := range realResults {
		a.recordToolExecOutcome(r.Name, r.Err)
	}
	// Real tool executions count as clean activity toward resetting the
	// stream-loop strike counter (no-op when no strike is outstanding).
	a.noteStreamLoopCleanActivity(len(realResults))
	a.appendToolResults(tcs, realResults)
	// Every result of the batch is in history: the tool round is closed, so
	// host injections parked during execution (toolset notices, mode switches,
	// ...) can now land at the tail — after the results, never between the
	// call and them (strict providers 400 that shape; see injectHostMessage).
	a.closeToolRound()
	// Workspace-instruction lifecycle (gap CX5): after successful
	// read/write/edit touches, surface newly reachable, changed, or removed
	// AGENTS.md/CLAUDE.md scopes as durable user messages before the next
	// stream round, so the model sees them in the following request.
	a.injectInstructionLifecycle(tcs, realResults)

	a.contentBuf.Reset()
	a.thinkingBuf.Reset()
	a.thinkingDisplayBuf.Reset()

	// If any call was executed for real, continue so the LLM sees results.
	if len(realResults) > 0 {
		if a.hasTerminalProtocolRejection(tcs) {
			return false
		}
		a.mu.Lock()
		a.turnHadToolExecution = true
		a.mu.Unlock()
		return true
	}

	// All calls were synthetic (budget-skipped or loop-skipped).
	// Duplicate guardrails return hints so the model can change approach;
	// only an absolute budget-exceeded message (toolBudgetMessage) should end
	// the turn. Loop/hint messages keep the turn alive so the LLM can respond.
	for _, tc := range tcs {
		if msg := a.budgetToolCalls[tc.ToolCallID]; msg == toolBudgetMessage {
			return false
		}
	}
	return !a.hasTerminalProtocolRejection(tcs)
}

func (a *Agent) hasTerminalProtocolRejection(tcs []provider.ContentBlock) bool {
	for _, tc := range tcs {
		if rejection, ok := a.toolProtocolRejections[tc.ToolCallID]; ok && rejection.terminal {
			return true
		}
	}
	return false
}

// applyToolLoadRequests reads Meta[MetaLoadTools] from executed tool results
// and exposes the requested deferred tools on the next stream round. The
// tool_search loader sets that key to the comma-separated names of deferred
// tools the model selected; loading is append-only, so the eager block stays
// byte-stable and only the loaded-tail grows.
func (a *Agent) applyToolLoadRequests(results []ToolCallResult) {
	var names []string
	for _, r := range results {
		if r.Err != nil {
			continue
		}
		v, ok := r.Meta[MetaLoadTools]
		if !ok {
			continue
		}
		for _, n := range strings.Split(v, ",") {
			if n = strings.TrimSpace(n); n != "" {
				names = append(names, n)
			}
		}
	}
	if len(names) > 0 {
		a.reg.LoadDeferred(names)
	}
}
