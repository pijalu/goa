// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/pijalu/goa/config"
)

func (r *Runtime) runOrchestratorLoop(ctx context.Context, objective string) error {
	r.loopMu.Lock()
	r.loopActive = true
	r.loopMu.Unlock()
	defer func() {
		r.loopMu.Lock()
		r.loopActive = false
		r.pendingUser = false
		r.pendingQuestion = ""
		r.lastAction = actionNone
		r.loopMu.Unlock()
	}()

	// One orchestrator handle for the whole run (C1): the same agent — hence
	// the same conversation and the same provider cache namespace — serves
	// every turn, so the planning → specialist results → synthesis turns are
	// byte-exact appends of one prefix and hit the provider cache instead of
	// cold-starting a fresh agent per turn. The pool slot is held for the run's
	// duration and released on every exit path.
	coord := r.coordinatorRole()
	h, err := r.acquireRole(ctx, coord)
	if err != nil {
		return err
	}
	defer r.pool.Release(h)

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

		// Reset the action recorder for this turn.
		r.loopMu.Lock()
		r.lastAction = actionNone
		r.loopMu.Unlock()

		tokensBefore, err = r.runTurn(ctx, h, prompt, tokensBefore)
		if err != nil {
			return err
		}

		action, _ := r.loopAction()
		if action == actionAskUser {
			if err := r.waitForUserAnswer(ctx); err != nil {
				return err
			}
			r.drainOrchestratorSteering(h)
			prompt = r.buildSpecialistResultsPrompt()
			continue
		}

		if action == actionDelegate || action == actionRework {
			// Wait for all async specialists to finish before the next turn,
			// unless the run context is cancelled (ESC must never stay blocked
			// on a specialist that ignores cancellation).
			if err := r.WaitForDelegationsContext(ctx); err != nil {
				return err
			}
			prompt = r.buildSpecialistResultsPrompt()
			continue
		}

		// No tools called: the orchestrator's output is the final answer.
		return nil
	}
}

// loopAction returns the highest-priority action recorded during the last
// orchestrator turn.
func (r *Runtime) loopAction() (toolAction, string) {
	r.loopMu.Lock()
	defer r.loopMu.Unlock()
	return r.lastAction, r.pendingQuestion
}

// waitForUserAnswer blocks until the user answers via SteerOrchestrator or the
// run context is cancelled. It emits a loop_state event so observers know the
// orchestrator is paused.
func (r *Runtime) waitForUserAnswer(ctx context.Context) error {
	r.loopMu.Lock()
	r.pendingUser = true
	if r.resumeCh == nil {
		r.resumeCh = make(chan struct{})
	}
	ch := r.resumeCh

	// Race-safety: an answer may already be buffered if SteerOrchestrator was
	// called between AskUser (which created the channel) and this wait. In
	// that case the channel was closed and set to nil, and a new one would be
	// created above; consume the buffered answer and resume immediately.
	r.orchSteerMu.Lock()
	if len(r.orchSteer) > 0 {
		r.orchSteer = r.orchSteer[:0]
		r.orchSteerMu.Unlock()
		r.pendingUser = false
		r.loopMu.Unlock()
		return nil
	}
	r.orchSteerMu.Unlock()
	r.loopMu.Unlock()

	r.emit(Event{Type: EventLoopState, Role: r.coordinatorRole(),
		Payload: map[string]any{"state": "paused_for_user"}})

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// buildSpecialistResultsPrompt builds the prompt for the next orchestrator turn
// after specialist outputs are available. Hub orchestrator agents are created
// fresh every turn (no conversation history is carried), so the prompt must be
// self-contained: it restates the objective alongside the specialist outputs
// and the tool guidance. Without the objective a fresh orchestrator loses the
// plot after the first delegation and its confused reply is mistaken for the
// final answer (e2e T1: the reviewer delegation was silently skipped).
func (r *Runtime) buildSpecialistResultsPrompt() string {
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
		if name == coord || name == "orchestrator" {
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

// drainOrchestratorSteering moves buffered user steering for the orchestrator
// onto the handle (it is consumed by the handle's next turn) and records each
// message as an AgentSteered event.
func (r *Runtime) drainOrchestratorSteering(h *AgentHandle) {
	r.orchSteerMu.Lock()
	defer r.orchSteerMu.Unlock()
	for _, text := range r.orchSteer {
		h.Steer(text)
		r.emit(Event{Type: EventAgentSteered, AgentID: h.ID, Role: h.Role,
			Payload: map[string]any{"from": "user", "text": text}})
	}
	r.orchSteer = nil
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
	if over, gerr := r.accrueGoalTokens(delta); gerr != nil {
		h.Stats.SetStatus(AgentCrashed)
		r.emit(Event{Type: EventAgentFinished, AgentID: h.ID, Role: h.Role,
			Payload: map[string]any{"outcome": "blocked", "reason": "goal token accounting: " + gerr.Error()}})
		return total, fmt.Errorf("goal token accounting: %w", gerr)
	} else if over {
		reason := "aggregate token budget exhausted"
		h.Stats.SetStatus(AgentCrashed)
		r.emit(Event{Type: EventAgentFinished, AgentID: h.ID, Role: h.Role,
			Payload: map[string]any{"outcome": "blocked", "reason": reason}})
		return total, errors.New(reason)
	}

	if runErr != nil {
		if isContextCancelled(ctx, runErr) {
			h.Stats.SetStatus(AgentCancelled)
			r.emit(Event{Type: EventAgentFinished, AgentID: h.ID, Role: h.Role,
				Payload: map[string]any{"outcome": "cancelled", "text": h.Message(), "reason": "stopped by user"}})
			return total, fmt.Errorf("agent %s (%s): %w", h.ID, h.Role, context.Canceled)
		}
		h.Stats.SetStatus(AgentCrashed)
		r.emit(Event{Type: EventAgentFinished, AgentID: h.ID, Role: h.Role,
			Payload: map[string]any{"outcome": "crashed", "error": runErr.Error()}})
		return total, fmt.Errorf("agent %s (%s): %w", h.ID, h.Role, runErr)
	}
	h.Stats.SetStatus(AgentFinished)
	r.setLastMessage(h.Role, h.Message())
	r.emit(Event{Type: EventAgentFinished, AgentID: h.ID, Role: h.Role,
		Payload: map[string]any{"outcome": "ok", "text": h.Message()}})
	return total, nil
}

// EmitLiveStats emits an in-flight EventAgentStats for h from its current
// Stats snapshot, but no more often than minInterval per handle. It lets the
// TUI show live token counts during a long turn instead of freezing until
// turn end. The event goes to live subscribers only (not the durable store).
