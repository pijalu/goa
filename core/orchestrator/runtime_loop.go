// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/pijalu/goa/config"
)

func (r *Runtime) runOrchestratorLoop(ctx context.Context, objective string) error {
	r.loopMu.Lock()
	r.loopActive = true
	r.loopMu.Unlock()

	// One orchestrator handle for the whole run (C1): the same agent — hence
	// the same conversation and the same provider cache namespace — serves
	// every turn, so the planning → specialist results → synthesis turns are
	// byte-exact appends of one prefix and hit the provider cache instead of
	// cold-starting a fresh agent per turn. The pool slot is held for the run's
	// duration and released on every exit path.
	coord := r.coordinatorRole()
	h, err := r.acquireRole(ctx, coord)
	if err != nil {
		r.resetOrchestratorLoopState()
		return err
	}
	defer func() {
		r.resetOrchestratorLoopState()
		r.pool.Release(h)
	}()

	prompt := r.renderRolePrompt(coord, objective)
	if prompt == "" {
		prompt = objective
	}

	// tokensBefore tracks the handle's cumulative usage already billed to the
	// goal so each turn accrues only its own delta (the handle spans turns).
	tokensBefore := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var nextPrompt string
		tokensBefore, nextPrompt, err = r.steerLoopTurn(ctx, h, prompt, tokensBefore)
		if err != nil {
			return err
		}
		if nextPrompt == "" {
			return nil
		}
		prompt = nextPrompt
	}
}

// resetOrchestratorLoopState clears per-loop state on every loop exit so stale
// pause/inbox state can never auto-skip a later ask_user or leak into a later
// run on the same Runtime. Lock order: orchSteerMu -> loopMu.
func (r *Runtime) resetOrchestratorLoopState() {
	r.orchSteerMu.Lock()
	r.loopMu.Lock()
	r.loopActive = false
	r.pendingUser = false
	r.userAnswerReady = false
	r.pendingQuestion = ""
	r.lastAction = actionNone
	if r.resumeCh != nil {
		close(r.resumeCh)
		r.resumeCh = nil
	}
	r.loopMu.Unlock()
	r.orchSteer = nil
	r.drainSteerWake()
	r.orchSteerMu.Unlock()
}

// steerLoopTurn runs one coordinator turn plus its post-turn loop boundary.
// It drains r.orchSteer into h.Steering before the turn and after pause /
// delegation boundaries so buffered steering reaches the very next model turn
// exactly once. A "" nextPrompt tells the caller the loop can terminate.
func (r *Runtime) steerLoopTurn(ctx context.Context, h *AgentHandle, prompt string, tokensBefore int) (int, string, error) {
	r.loopMu.Lock()
	r.lastAction = actionNone
	r.loopMu.Unlock()
	r.drainOrchestratorSteering(h)

	nextTokens, err := r.runTurn(ctx, h, prompt, tokensBefore)
	if err != nil {
		return nextTokens, "", err
	}
	action, _ := r.loopAction()
	switch action {
	case actionAskUser:
		return r.afterAskUserBoundary(ctx, h, nextTokens)
	case actionDelegate, actionRework:
		return r.afterDelegationBoundary(ctx, h, nextTokens)
	default:
		return r.afterPlainAnswerBoundary(ctx, h, nextTokens)
	}
}

func (r *Runtime) afterAskUserBoundary(ctx context.Context, h *AgentHandle, tokensBefore int) (int, string, error) {
	if err := r.waitForUserAnswer(ctx); err != nil {
		return tokensBefore, "", err
	}
	r.drainOrchestratorSteering(h)
	return tokensBefore, r.buildSpecialistResultsPrompt(), nil
}

func (r *Runtime) afterDelegationBoundary(ctx context.Context, h *AgentHandle, tokensBefore int) (int, string, error) {
	// Steering wakes the wait without cancelling in-flight specialists so the
	// coordinator can re-plan promptly; user cancellation still aborts via ctx.
	r.waitForDelegationsOrSteer(ctx)
	if err := ctx.Err(); err != nil {
		return tokensBefore, "", err
	}
	// Drain at the post-WaitForDelegations boundary BEFORE building prompt /
	// running the next model turn (RunTurn flushes h.Steering once into the
	// [Steering] suffix appended to basePrompt before calling h.Run).
	r.drainOrchestratorSteering(h)
	return tokensBefore, r.buildSpecialistResultsPrompt(), nil
}

// afterPlainAnswerBoundary handles a turn that called no tools. Normally that
// output is the final answer (returns ""). If steering arrived during the turn
// (still queued on h.Steering), async specialists are still running after a
// steer-woken early reply, or specialists completed after this turn's prompt
// was built (not yet presented to the coordinator), keep the conversation
// alive so steering and completed specialist reports are never stranded.
func (r *Runtime) afterPlainAnswerBoundary(ctx context.Context, h *AgentHandle, tokensBefore int) (int, string, error) {
	r.drainOrchestratorSteering(h)
	waited := false
	for r.hasPendingDelegations() && pendingHandleSteeringLen(h) == 0 {
		waited = true
		r.waitForDelegationsOrSteer(ctx)
		if err := ctx.Err(); err != nil {
			return tokensBefore, "", err
		}
		r.drainOrchestratorSteering(h)
	}
	if waited || pendingHandleSteeringLen(h) > 0 || r.hasUnreportedSpecialistResults() {
		return tokensBefore, r.buildSpecialistResultsPrompt(), nil
	}
	return tokensBefore, "", nil
}

// hasUnreportedSpecialistResults reports whether a tracked async delegation
// finished after the last synthesis prompt's completion snapshot.
func (r *Runtime) hasUnreportedSpecialistResults() bool {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	return r.pendingCompleted > r.resultsPromptCompleted
}

func pendingHandleSteeringLen(h *AgentHandle) int {
	if h == nil || h.Steering == nil {
		return 0
	}
	return h.Steering.Len()
}

func (r *Runtime) hasPendingDelegations() bool {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	return len(r.pending) > 0
}

// waitForDelegationsOrSteer blocks on in-flight delegations (pendingDone),
// steerWake, or ctx.Done(). It returns steered=true when woken by steering so
// the coordinator loop runs a steering turn promptly WITHOUT cancelling running
// specialists or untracking/closing pendingDone. Callers re-invoke it to resume
// waiting: pendingDone is read under pendingMu and untrackPending closes+nils it
// atomically, so re-waiting never selects a stale closed channel (no busy-spin).
// User cancellation via ctx still returns promptly (steered=false, ctx.Err()!=nil).
func (r *Runtime) waitForDelegationsOrSteer(ctx context.Context) (steered bool) {
	r.pendingMu.Lock()
	done := r.pendingDone
	r.pendingMu.Unlock()
	if done == nil {
		return false
	}
	var ctxDone <-chan struct{}
	if ctx != nil {
		ctxDone = ctx.Done()
	}
	select {
	case <-done:
		return false
	case <-r.steerWake:
		return true
	case <-ctxDone:
		return false
	}
}

// loopAction returns the highest-priority action recorded during the last
// orchestrator turn.
func (r *Runtime) loopAction() (toolAction, string) {
	r.loopMu.Lock()
	defer r.loopMu.Unlock()
	return r.lastAction, r.pendingQuestion
}

// waitForUserAnswer blocks until the user answers via SteerOrchestrator /
// SteerAll (closing resumeCh) or the run context is cancelled. It emits a
// loop_state event when actually pausing so observers know the loop is paused.
// It NEVER truncates or discards steering queues (r.orchSteer or h.Steering):
// queued steering is left intact for the immediately following loop turn.
// A resume that arrived between AskUser and this call is recorded in
// userAnswerReady and consumed once here; the steerWake token emitted with
// that answer is drained so a subsequent delegation wait never wakes on a
// stale token. Stale steering from earlier turns does not auto-skip a later
// ask_user.
func (r *Runtime) waitForUserAnswer(ctx context.Context) error {
	r.loopMu.Lock()
	if r.userAnswerReady {
		r.userAnswerReady = false
		r.pendingUser = false
		r.loopMu.Unlock()
		r.drainSteerWake()
		return nil
	}
	r.pendingUser = true
	if r.resumeCh == nil {
		r.resumeCh = make(chan struct{})
	}
	ch := r.resumeCh
	r.loopMu.Unlock()

	r.emit(Event{Type: EventLoopState, Role: r.coordinatorRole(),
		Payload: map[string]any{"state": "paused_for_user"}})

	var ctxDone <-chan struct{}
	if ctx != nil {
		ctxDone = ctx.Done()
	}
	select {
	case <-ch:
		r.clearUserPause(ch)
		return nil
	case <-ctxDone:
		r.clearUserPause(ch)
		if ctx != nil {
			return ctx.Err()
		}
		return context.Canceled
	}
}

// clearUserPause resets pause flags and closes/resets resumeCh only when it
// still refers to ch (non-nil resumeCh is invariantly open under loopMu, so it
// is never closed twice).
func (r *Runtime) clearUserPause(ch chan struct{}) {
	r.loopMu.Lock()
	defer r.loopMu.Unlock()
	r.pendingUser = false
	r.userAnswerReady = false
	if r.resumeCh == ch {
		close(r.resumeCh)
		r.resumeCh = nil
	}
	r.drainSteerWake()
}

// buildSpecialistResultsPrompt builds the prompt for the next orchestrator turn
// after specialist outputs are available. Hub orchestrator agents are created
// fresh every turn (no conversation history is carried), so the prompt must be
// self-contained: it restates the objective alongside the specialist outputs
// and the tool guidance. Without the objective a fresh orchestrator loses the
// plot after the first delegation and its confused reply is mistaken for the
// final answer (e2e T1: the reviewer delegation was silently skipped).
func (r *Runtime) buildSpecialistResultsPrompt() string {
	// Snapshot under pendingMu BEFORE reading outputs so every completion
	// counted in the snapshot is already visible to collectSpecialistOutputs
	// (happens-before via pendingMu + message locks); a completion after the
	// snapshot simply leaves pendingCompleted ahead for the next boundary.
	r.pendingMu.Lock()
	r.resultsPromptCompleted = r.pendingCompleted
	r.pendingMu.Unlock()
	specialists := r.collectSpecialistOutputs()
	section := "No specialist outputs yet."
	if specialists != "" {
		// Keep the exact "Specialist outputs:" marker — loop drivers (and
		// their tests) branch on it to detect synthesis turns.
		section = "Specialist outputs:\n" + specialists
	}
	if p := r.renderPrompt("hub_continuation", map[string]any{
		"Objective":   r.objective,
		"Coordinator": r.coordinatorRole(),
		"Roles":       r.specialistRosterText(),
		"Specialists": section,
	}); p != "" {
		return p
	}
	// Inline fallback when the template is unavailable: keep the prompt
	// self-contained (objective + outputs + guidance) and the marker literal.
	return "Current objective: " + r.objective + "\n\nSpecialist outputs:\n" + specialists +
		"\n\nContinue toward the objective from each report's STATUS: PASS/ISSUES/BLOCKED line: delegate remaining sub-tasks, rework on ISSUES with concrete feedback, ask the user, or provide an honest evidence-based final answer."
}

// AskUser records that the orchestrator asked the user a question. The loop
// will pause after the current turn and wait for the user to answer.
func (r *Runtime) AskUser(question string) {
	r.loopMu.Lock()
	r.pendingQuestion = question
	r.pendingUser = true
	r.userAnswerReady = false
	r.lastAction = actionAskUser
	if r.resumeCh == nil {
		r.resumeCh = make(chan struct{})
	}
	r.loopMu.Unlock()
	r.emit(Event{Type: EventAskUser, Role: r.coordinatorRole(),
		Payload: map[string]any{"question": question}})
}

// ReworkAsync starts a specialist revision in the background and returns a
// placeholder. It behaves like DelegateAsync but records the action as a
// rework so the loop can report it accurately.
func (r *Runtime) ReworkAsync(ctx context.Context, role, feedback string, opts AcquireOptions) (string, error) {
	task := fmt.Sprintf("Revise your previous output based on this feedback: %s", feedback)
	out, err := r.DelegateAsync(ctx, role, task, opts)
	if err != nil {
		return "", err
	}
	r.loopMu.Lock()
	r.lastAction = actionRework
	r.loopMu.Unlock()
	return out, nil
}

// SetLastAction records the highest-priority action taken in the current turn.
// Tools call this so the loop knows what to do after the turn ends.
func (r *Runtime) SetLastAction(a toolAction) {
	r.loopMu.Lock()
	defer r.loopMu.Unlock()
	if a > r.lastAction {
		r.lastAction = a
	}
}

// collectSpecialistOutputs formats the final message of every non-orchestrator
// role that reported output, in deterministic (sorted) role order, for the
// synthesis prompt.
func (r *Runtime) collectSpecialistOutputs() string {
	roles := r.managedRoles()
	sort.Strings(roles)
	var b strings.Builder
	for _, role := range roles {
		msg := strings.TrimSpace(r.MessageFor(role))
		if msg == "" {
			continue
		}
		fmt.Fprintf(&b, "## %s\n%s\n\n", role, msg)
	}
	return strings.TrimSpace(b.String())
}

// driveOne acquires a single role agent, runs one turn, and emits the full
// lifecycle (Started → stats → Finished). It always releases the handle.
func (r *Runtime) driveOne(ctx context.Context, role, prompt string) error {
	role = config.CanonicalOrchestratorRoleName(role)
	// Resume: skip non-orchestrator roles that already finished in the prior
	// run (fanout/pipeline). The orchestrator role is always re-driven (it is
	// the hub entry point); hub specialist delegations are dynamic and are
	// not skipped.
	if role != r.coordinatorRole() {
		if agentID, msg, ok := r.resumeFinishedRole(role); ok {
			r.resumeSkip(role, agentID, msg)
			return nil
		}
	}
	return r.acquireAndRun(ctx, role, r.renderRolePrompt(role, prompt))
}

// renderRolePrompt renders the topology-specific prompt for a role's turn.
func (r *Runtime) renderRolePrompt(role, prompt string) string {
	role = config.CanonicalOrchestratorRoleName(role)
	switch r.topology {
	case TopologyHub:
		if role == r.coordinatorRole() {
			// hub_orchestrator is the coordinator's SYSTEM prompt (see
			// orchestratorSystemPrompt); the kickoff user turn renders
			// hub_objective so the workflow is not duplicated or misplaced.
			if p := r.renderPrompt("hub_objective", map[string]any{
				"Objective":   prompt,
				"Coordinator": r.coordinatorRole(),
				"Roles":       r.specialistRosterText(),
			}); p != "" {
				return p
			}
			return prompt
		}
		return r.renderPrompt("fanout_role", map[string]any{"Objective": prompt})
	case TopologyPipeline:
		return r.renderPrompt("pipeline_role", map[string]any{"Objective": prompt})
	default:
		return r.renderPrompt("fanout_role", map[string]any{"Objective": prompt})
	}
}

// acquireAndRun acquires a role agent, emits Started, runs one turn with the
// given (already-rendered) prompt, and emits Stats + Finished. It always
// releases the handle. Shared by driveOne (fanout/pipeline) so every topology
// follows the identical turn lifecycle (goal-token accounting, outcome events).
func (r *Runtime) acquireAndRun(ctx context.Context, role, renderedPrompt string) error {
	h, err := r.acquireRole(ctx, role)
	if err != nil {
		return err
	}
	defer r.pool.Release(h)
	_, err = r.runTurn(ctx, h, renderedPrompt, 0)
	return err
}

// acquireRole reserves a pool slot for the role, drains pending orchestrator
// steering into the handle, marks it running and emits its Started event. The
// caller MUST release the handle.
func (r *Runtime) acquireRole(ctx context.Context, role string) (*AgentHandle, error) {
	role = config.CanonicalOrchestratorRoleName(role)
	h, err := r.pool.Acquire(ctx, role, AcquireOptions{})
	if err != nil {
		r.emit(Event{Type: EventAgentFinished, Role: role,
			Payload: map[string]any{"outcome": "acquire_failed", "error": err.Error()}})
		return nil, err
	}

	// For the orchestrator role, drain any pending user steering that arrived
	// while no handle was live (e.g., during an ask_user pause or between
	// turns). This keeps the conversation alive across loop iterations.
	if role == r.coordinatorRole() {
		r.drainOrchestratorSteering(h)
	}
	return h, nil
}

// specialistRosterText renders a sorted `- role: summary` list of non-coordinator
// roles for kickoff and continuation templates.
func (r *Runtime) specialistRosterText() string {
	norm := config.NormalizeOrchestratorRoles(r.cfg.Roles)
	coord := r.coordinatorRole()
	names := make([]string, 0, len(norm))
	for name := range norm {
		if name == coord {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for i, name := range names {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "- %s: %s", name, rolePromptSummary(norm[name].Prompt))
	}
	return b.String()
}

func rolePromptSummary(prompt string) string {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return "configured specialist role"
	}
	line := strings.TrimSpace(strings.TrimLeft(strings.SplitN(prompt, "\n", 2)[0], "#"))
	runes := []rune(line)
	if len(runes) > 140 {
		line = string(runes[:140]) + "…"
	}
	if line == "" {
		return "configured specialist role"
	}
	return line
}

// drainOrchestratorSteering moves buffered loop-inbox steering (r.orchSteer)
// onto the coordinator handle's Steering queue (consumed once by its next
// RunTurn) and emits one EventAgentSteered per moved message. Steering already
// stored directly on h.Steering by SteerOrchestrator is untouched, so nothing is
// ever duplicated. A nil handle leaves the inbox untouched (nothing dropped).
func (r *Runtime) drainOrchestratorSteering(h *AgentHandle) {
	if h == nil {
		return
	}
	r.orchSteerMu.Lock()
	pending := r.orchSteer
	r.orchSteer = nil
	r.orchSteerMu.Unlock()
	for _, text := range pending {
		h.Steer(text)
		r.emit(Event{Type: EventAgentSteered, AgentID: h.ID, Role: h.Role,
			Payload: map[string]any{"from": "user", "text": text}})
	}
}

// runTurn drives ONE turn on an already-acquired handle and emits its
// lifecycle: the per-turn message accumulator is reset, the turn counter is
// bumped, Stats are emitted after the turn, goal tokens are accrued for the
// turn's DELTA (tokensBefore is the handle's cumulative usage already billed —
// 0 for single-turn handles) and Finished carries the turn's outcome and text.
// The handle stays acquired; the caller owns its release.
func (r *Runtime) runTurn(ctx context.Context, h *AgentHandle, renderedPrompt string, tokensBefore int) (int, error) {
	h.ResetMessage()
	h.Stats.SetStatus(AgentRunning)
	r.emit(Event{
		Type:    EventAgentStarted,
		AgentID: h.ID, Role: h.Role, Model: h.Model,
		Payload: map[string]any{"provider": h.Provider, "thinking": h.Thinking},
	})

	// The adapter's observer updates h.Stats during the turn. We bump the turn
	// counter around the call; RunTurn drains steering into the prompt.
	h.Stats.IncTurn()

	if renderedPrompt == "" {
		renderedPrompt = h.Role
	}
	runErr := h.RunTurn(ctx, renderedPrompt)
	return r.runTurnFinished(ctx, h, tokensBefore, runErr)
}

// runTurnFinished emits Stats + Finished for the turn and accrues goal tokens
// for the turn's delta. It returns the handle's cumulative token usage (the
// next turn's tokensBefore) and the turn error, if any.
func (r *Runtime) runTurnFinished(ctx context.Context, h *AgentHandle, tokensBefore int, runErr error) (int, error) {
	snap := h.Stats.Snapshot()
	r.emit(Event{Type: EventAgentStats, AgentID: h.ID, Role: h.Role,
		Payload: statsPayloadWithMeta(snap, h.Thinking)})

	total := snap.TokensIn + snap.TokensOut
	// Bill only THIS turn's usage: the handle spans turns (hub orchestrator),
	// and Stats is cumulative. A negative delta means the handle's counters
	// went backwards (stats reset) — bill the whole total rather than nothing,
	// so the goal ledger never under-counts a turn.
	delta := total - tokensBefore
	if delta < 0 {
		delta = total
	}
	cancelled := isTurnCancelled(ctx, runErr)
	wrapLabel := fmt.Sprintf("agent %s (%s)", h.ID, h.Role)
	status, payload, retErr := r.recordTurnOutcome(delta, runErr, cancelled, h.Message(), wrapLabel, true)
	h.Stats.SetStatus(status)
	if status == AgentFinished {
		r.setLastMessage(h.Role, h.Message())
	}
	r.emit(Event{Type: EventAgentFinished, AgentID: h.ID, Role: h.Role, Payload: payload})
	return total, retErr
}

// EmitLiveStats emits an in-flight EventAgentStats for h from its current
// Stats snapshot, but no more often than minInterval per handle. It lets the
// TUI show live token counts during a long turn instead of freezing until
// turn end. The event goes to live subscribers only (not the durable store).
