// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"sync/atomic"
	"time"

	"github.com/pijalu/goa/config"
)

func (r *Runtime) EmitLiveStats(h *AgentHandle, minInterval time.Duration) bool {
	if h == nil {
		return false
	}
	now := time.Now().UnixNano()
	last := h.statsEmitUnix.Load()
	if now-last < int64(minInterval) {
		return false
	}
	h.statsEmitUnix.Store(now)
	snap := h.Stats.Snapshot()
	evt := Event{Type: EventAgentStats, AgentID: h.ID, Role: h.Role,
		Payload: statsPayloadWithMeta(snap, h.Thinking)}
	if r.runID != "" {
		evt.RunID = r.runID
	}
	r.emitLive(evt)
	return true
}

// lastMessageFor returns the latest accumulated message for a role (used by
// pipeline carry). Delegates to MessageFor so it works with or without a store.
func (r *Runtime) lastMessageFor(role string) string {
	return r.MessageFor(role)
}

// RecordAgentMessage lets an adapter forward a streamed assistant chunk as an
// AgentMessage event for a handle (used by pipeline carry and the TUI). It is
// safe to call from the agent's observer goroutine. The chunk is accumulated
// on the handle (not a shared per-role buffer) so concurrent delegations of
// the same role stay isolated.
func (r *Runtime) RecordAgentMessage(h *AgentHandle, text string) {
	if h == nil || text == "" {
		return
	}
	h.AppendMessage(text)
	r.recordChunk(Event{Type: EventAgentMessage, AgentID: h.ID, Role: h.Role,
		Payload: map[string]any{"text": text}})
}

// RecordAgentThinking emits a display-only thinking chunk event. It does NOT
// accumulate into r.msgs; thinking is transient UI state.
func (r *Runtime) RecordAgentThinking(h *AgentHandle, text string) {
	if h == nil || text == "" {
		return
	}
	r.recordChunk(Event{Type: EventAgentThinking, AgentID: h.ID, Role: h.Role,
		Payload: map[string]any{"text": text}})
}

// RecordAgentToolCall emits a tool-call event so the TUI can render a running
// tool widget for the agent. isDelta reports whether input is a partial
// streaming update for an existing call_id. Deltas go to LIVE subscribers
// only (the widget streams the input as it arrives) — the durable event log
// records the single complete call, not one record per streamed chunk (a
// delegate call alone produced 54 delta records in a real run).
func (r *Runtime) RecordAgentToolCall(h *AgentHandle, tool, input, callID string, isDelta bool) {
	if h == nil || tool == "" {
		return
	}
	evt := Event{Type: EventAgentToolCall, AgentID: h.ID, Role: h.Role,
		Payload: map[string]any{"tool": tool, "input": input, "call_id": callID, "is_delta": isDelta}}
	if isDelta {
		if r.runID != "" {
			evt.RunID = r.runID
		}
		r.emitLive(evt)
		return
	}
	r.emit(evt)
}

// RecordAgentToolCall emits a tool-result event so the TUI can finalize the
// corresponding tool widget.
func (r *Runtime) RecordAgentToolResult(h *AgentHandle, callID, text string, ok bool) {
	if h == nil {
		return
	}
	r.emit(Event{Type: EventAgentToolResult, AgentID: h.ID, Role: h.Role,
		Payload: map[string]any{"call_id": callID, "text": text, "ok": ok}})
}

// MessageFor returns the most recent finished turn's streamed text for a
// role (pipeline carry, fanout tests). It is NOT the source of truth for a
// specific delegation's answer — Delegate returns the handle's own Message()
// — so it is safe under concurrent same-role delegations.
func (r *Runtime) MessageFor(role string) string {
	r.lastMsgMu.Lock()
	defer r.lastMsgMu.Unlock()
	return r.lastByRole[role]
}

// setLastMessage records a finished turn's text for a role, feeding
// MessageFor. Called under the handle's owner after its turn completes.
func (r *Runtime) setLastMessage(role, msg string) {
	r.lastMsgMu.Lock()
	r.lastByRole[role] = msg
	r.lastMsgMu.Unlock()
}

// Delegate acquires a role agent, runs a single turn for `task`, releases it,
// and returns the agent's streamed answer. It is the runtime primitive behind
// Delegate is the default form of DelegateWith: it reuses the pooled agent
// for the role so the specialist accumulates context across sequential
// delegations.
func (r *Runtime) Delegate(ctx context.Context, role, task string) (string, error) {
	return r.DelegateWith(ctx, role, task, AcquireOptions{})
}

// DelegateWith is the synchronous, option-carrying form of Delegate. It runs
// one full specialist turn and returns the sub-agent's answer. It is still used
// by tests and by callers that need a blocking result.
func (r *Runtime) DelegateWith(ctx context.Context, role, task string, opts AcquireOptions) (string, error) {
	h, err := r.startDelegate(ctx, role, task, opts)
	if err != nil {
		return "", err
	}
	defer r.pool.Release(h)
	return r.runDelegateTurn(ctx, h, r.delegatedTaskPrompt(task))
}

// DelegateAsync is the conversation-style hub form of Delegate. It starts the
// specialist turn in a background goroutine and returns a placeholder so the
// orchestrator can end its planning turn without blocking. The runtime waits
// for all async delegations before the synthesis turn. The background goroutine
// uses the runtime's run context, not the tool call context, so it survives
// the end of the orchestrator's turn.
func (r *Runtime) DelegateAsync(ctx context.Context, role, task string, opts AcquireOptions) (string, error) {
	h, err := r.startDelegate(ctx, role, task, opts)
	if err != nil {
		return "", err
	}
	r.cancelMu.Lock()
	runCtx := r.runCtx
	r.cancelMu.Unlock()
	if runCtx == nil {
		runCtx = ctx
	}
	if err := runCtx.Err(); err != nil {
		h.Stats.SetStatus(AgentCancelled)
		r.emit(Event{Type: EventAgentFinished, AgentID: h.ID, Role: h.Role,
			Payload: map[string]any{"outcome": "cancelled", "reason": "stopped by user"}})
		r.pool.Release(h)
		return "", err
	}
	r.SetLastAction(actionDelegate)
	prompt := r.delegatedTaskPrompt(task)
	r.trackPending(h.ID)
	go func() {
		// LIFO order on every exit (normal, return, or panic):
		//   1. untrackPending registered first -> runs LAST, after terminal
		//      agent_finished has been emitted and pool slot released.
		//   2. pool.Release runs second-to-last.
		//   3. recoverAsyncWorker runs first via runDelegateTurnProtected's defer.
		defer r.untrackPending(h.ID)
		defer r.pool.Release(h)
		r.runDelegateTurnProtected(runCtx, h, prompt)
	}()
	return fmt.Sprintf("[%s] task delegated; result will be synthesized", role), nil
}

// startDelegate acquires a specialist handle and emits its start event. The
// caller must either run the turn (and release the handle) or start it in a
// goroutine that releases when finished. The task is wrapped with the run
// objective so a specialist that only sees this one message still knows what
// the team is working toward.
func (r *Runtime) startDelegate(ctx context.Context, role, task string, opts AcquireOptions) (*AgentHandle, error) {
	role = config.CanonicalOrchestratorRoleName(role)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h, err := r.pool.Acquire(ctx, role, opts)
	if err != nil {
		return nil, err
	}
	h.Stats.SetStatus(AgentRunning)
	r.emit(Event{Type: EventAgentStarted, AgentID: h.ID, Role: h.Role, Model: h.Model,
		Payload: map[string]any{"delegated": true, "provider": h.Provider, "thinking": h.Thinking, "task": task}})
	h.Stats.IncTurn()
	return h, nil
}

// delegatedTaskPrompt renders the specialist's user message for a delegation:
// the team objective next to the concrete task (hub_task template), falling
// back to the bare task when the template is unavailable.
func (r *Runtime) delegatedTaskPrompt(task string) string {
	if r.objective == "" {
		return task
	}
	if p := r.renderPrompt("hub_task", map[string]any{"Objective": r.objective, "Task": task}); p != "" {
		return p
	}
	return task
}

// runDelegateTurnProtected is the outer last-resort panic net around one async
// delegate worker body. Inner h.Run panics are already converted by RunTurn;
// this catches bookkeeping/emit panics so the process survives and cleanup
// defers in the caller goroutine still run.
func (r *Runtime) runDelegateTurnProtected(ctx context.Context, h *AgentHandle, prompt string) {
	finished := &atomic.Bool{}
	defer func() {
		if rec := recover(); rec != nil {
			r.recoverAsyncWorker(h, rec, finished.Load())
		}
	}()
	_, _ = r.runDelegateTurnTracked(ctx, h, prompt, finished)
}

// recoverAsyncWorker logs a panicking worker stack and, if the turn has not yet
// attempted its terminal EventAgentFinished, marks AgentCrashed and emits a
// single outcome:"crashed" finish. Never re-panics (its own emit is guarded).
func (r *Runtime) recoverAsyncWorker(h *AgentHandle, rec any, alreadyFinished bool) {
	log.Printf("orchestrator: async delegate worker panic in %s/%s: %v\n%s", h.Role, h.ID, rec, debug.Stack())
	if alreadyFinished {
		return
	}
	h.Stats.SetStatus(AgentCrashed)
	defer func() { _ = recover() }()
	r.emitAgentFinishedOnce(h, map[string]any{
		"outcome": "crashed",
		"error":   fmt.Sprintf("worker panic: %v", rec),
	}, nil)
}

// runDelegateTurn executes one specialist turn and emits its lifecycle
// (stats, finished, errors). It returns the sub-agent's answer or the error.
func (r *Runtime) runDelegateTurn(ctx context.Context, h *AgentHandle, task string) (string, error) {
	return r.runDelegateTurnTracked(ctx, h, task, nil)
}

func (r *Runtime) runDelegateTurnTracked(ctx context.Context, h *AgentHandle, task string, emitted *atomic.Bool) (string, error) {
	runErr := h.RunTurn(ctx, task)

	snap := h.Stats.Snapshot()
	r.emit(Event{Type: EventAgentStats, AgentID: h.ID, Role: h.Role, Payload: statsPayloadWithMeta(snap, h.Thinking)})

	// cancelled is kept as a clean local for M2.2 leftover-steering reuse:
	// requeue leftover steering on non-cancel completion ONLY (!cancelled).
	cancelled := isTurnCancelled(ctx, runErr)
	msg := h.Message()
	wrapLabel := fmt.Sprintf("delegate %s", h.Role)
	status, payload, retErr := r.recordTurnOutcome(snap.TokensIn+snap.TokensOut, runErr, cancelled, msg, wrapLabel, false)
	h.Stats.SetStatus(status)
	if status == AgentFinished {
		r.setLastMessage(h.Role, msg)
	} else if payload["outcome"] == "crashed" && runErr != nil {
		// Record non-cancel failures as this role's latest report so the hub
		// loop's next turn sees WHY the delegation produced no answer and can
		// retry, rework, or surface the blocker instead of looping blind.
		r.setLastMessage(h.Role, fmt.Sprintf("DELEGATION FAILED (error): %s", turnErrorMessage(runErr)))
	}
	r.emitAgentFinishedOnce(h, payload, emitted)
	r.requeueLeftoverDelegateSteering(ctx, h, cancelled)
	if retErr != nil {
		return "", retErr
	}
	return msg, nil
}

// requeueLeftoverDelegateSteering returns steering pushed into the specialist
// queue after RunTurn's pre-run flush (e.g. in the final stream window, too late
// for SteeringSource or pre-turn RunTurn drain) to the coordinator loop inbox.
// Runs BEFORE pool.Release / untrackPending on async paths (LIFO defers in
// DelegateAsync), reusing M1.2's cancel classification plus ctx.Err() so a
// cancelled run never receives leftovers on its next run while non-cancel
// completions (including non-cancel crashes) never strand typed steering.
// Emitted agent_finished ordering and outcome payloads are untouched.
func (r *Runtime) requeueLeftoverDelegateSteering(ctx context.Context, h *AgentHandle, cancelled bool) {
	if cancelled || h == nil || (ctx != nil && ctx.Err() != nil) {
		return
	}
	leftover := h.DrainSteering()
	if len(leftover) == 0 {
		return
	}
	r.bufferCoordinatorSteering(leftover...)
}

// isTurnCancelled classifies cancellation before budget/gerr/runErr handling.
// A *TurnPanicError is always a defect and yields AgentCrashed / crashed, even
// when ctx was already cancelled during unwind (never swallowed as user Esc).
func isTurnCancelled(ctx context.Context, runErr error) bool {
	if runErr == nil {
		return false
	}
	var panErr *TurnPanicError
	if errors.As(runErr, &panErr) {
		return false
	}
	return isContextCancelled(ctx, runErr)
}

// recordTurnOutcome is the shared cancel-first outcome selector used by both
// runDelegateTurn and runTurnFinished so accounting/budget/cancel/crash order
// can never drift between coordinator and specialist turns.
func (r *Runtime) recordTurnOutcome(tokens int, runErr error, cancelled bool, msg, wrapLabel string, includeText bool) (AgentStatus, map[string]any, error) {
	if cancelled {
		r.accrueCancelledTokensBestEffort(tokens)
		payload := map[string]any{"outcome": "cancelled", "reason": "stopped by user"}
		if includeText {
			payload["text"] = msg
		}
		return AgentCancelled, payload, fmt.Errorf("%s: %w", wrapLabel, context.Canceled)
	}
	if over, gerr := r.accrueGoalTokens(tokens); gerr != nil {
		payload := map[string]any{"outcome": "blocked", "reason": "goal token accounting: " + gerr.Error()}
		return AgentCrashed, payload, fmt.Errorf("goal token accounting: %w", gerr)
	} else if over {
		reason := "aggregate token budget exhausted"
		payload := map[string]any{"outcome": "blocked", "reason": reason}
		return AgentCrashed, payload, errors.New(reason)
	}
	if runErr != nil {
		return AgentCrashed, map[string]any{"outcome": "crashed", "error": turnErrorMessage(runErr)}, fmt.Errorf("%s: %w", wrapLabel, runErr)
	}
	return AgentFinished, map[string]any{"outcome": "ok", "text": msg}, nil
}

// accrueCancelledTokensBestEffort accrues really-consumed tokens on a cancelled
// turn without letting accounting errors or over-budget override cancellation.
func (r *Runtime) accrueCancelledTokensBestEffort(tokens int) {
	_, err := r.accrueGoalTokens(tokens)
	if err != nil {
		log.Printf("orchestrator: best-effort goal token accrual on cancelled turn failed: %v", err)
	}
}

// turnErrorMessage formats a concise UI-safe error string (stack trace omitted).
func turnErrorMessage(runErr error) string {
	var panErr *TurnPanicError
	if errors.As(runErr, &panErr) {
		return fmt.Sprintf("agent turn panic: %v", panErr.Value)
	}
	return runErr.Error()
}

// emitAgentFinishedOnce marks the turn as having attempted its terminal
// EventAgentFinished BEFORE emitting (so an outer recover never double-emits
// even if r.emit itself panics) and emits the event.
func (r *Runtime) emitAgentFinishedOnce(h *AgentHandle, payload map[string]any, emitted *atomic.Bool) {
	if emitted != nil {
		emitted.Store(true)
	}
	r.emit(Event{Type: EventAgentFinished, AgentID: h.ID, Role: h.Role, Payload: payload})
}

// trackPending records an in-flight async delegation so WaitForDelegations
// can block until all specialists finish.
func (r *Runtime) trackPending(id string) {
	r.pendingMu.Lock()
	if r.pending == nil {
		r.pending = map[string]struct{}{}
	}
	r.pending[id] = struct{}{}
	if r.pendingDone == nil {
		r.pendingDone = make(chan struct{})
	}
	r.pendingMu.Unlock()
}

// untrackPending removes an in-flight async delegation. When the last pending
// delegation finishes, it closes the pendingDone channel.
func (r *Runtime) untrackPending(id string) {
	r.pendingMu.Lock()
	if _, ok := r.pending[id]; ok {
		delete(r.pending, id)
		r.pendingCompleted++
	}
	if len(r.pending) == 0 && r.pendingDone != nil {
		close(r.pendingDone)
		r.pendingDone = nil
	}
	r.pendingMu.Unlock()
}

// isContextCancelled reports whether an error / context pair represents user
// or run cancellation (context.Canceled), distinct from model crashes and
// deadline-exceeded timeouts.
func isContextCancelled(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled))
}

// WaitForDelegations blocks until all async delegations started in this
// runtime have finished. It is safe to call when no delegations are pending.
func (r *Runtime) WaitForDelegations() {
	_ = r.WaitForDelegationsContext(context.Background())
}

// WaitForDelegationsContext waits for in-flight delegations or ctx cancellation,
// whichever happens first.
func (r *Runtime) WaitForDelegationsContext(ctx context.Context) error {
	r.pendingMu.Lock()
	done := r.pendingDone
	r.pendingMu.Unlock()
	if done == nil {
		return nil
	}
	if ctx == nil {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// cancelDrainGraceTimeout bounds how long Run waits for in-flight async
// delegations to unwind after cancellation before emitting run_finished and
// closing the event bus/sink. Cooperative specialists finish in well under a
// millisecond (emitting their cancelled agent_finished + final agent_stats
// before run_finished); stubborn specialists that ignore ctx never block Esc
// past this bound.
const cancelDrainGraceTimeout = 200 * time.Millisecond

// drainPendingAfterCancel waits up to grace for pending async delegations to
// untrack (their terminal events and pool releases run before untrackPending).
func (r *Runtime) drainPendingAfterCancel(grace time.Duration) {
	r.pendingMu.Lock()
	done := r.pendingDone
	r.pendingMu.Unlock()
	if done == nil {
		return
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

// Pool exposes the bounded pool so adapters can build tools (e.g. DelegateTool)
// that need to acquire/release handles directly.
func (r *Runtime) Pool() *BoundedAgentPool { return r.pool }
