// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import "github.com/pijalu/goa/config"

// ClearSteering flushes all pending steering messages buffered on this handle.
// It is nil-safe on both the handle and its Steering queue.
func (h *AgentHandle) ClearSteering() {
	if h == nil || h.Steering == nil {
		return
	}
	h.Steering.Flush()
}

// ClearSteering drops queued steering on every live handle, clears the
// buffered r.orchSteer loop inbox under orchSteerMu, and drains any pending
// steerWake token. Nil-safe, idempotent, and safe to call after Done() closes.
func (r *Runtime) ClearSteering() {
	if r == nil {
		return
	}
	for _, h := range r.liveHandles() {
		if h != nil {
			h.ClearSteering()
		}
	}
	r.orchSteerMu.Lock()
	r.orchSteer = nil
	select {
	case <-r.steerWake:
	default:
	}
	r.orchSteerMu.Unlock()
}

// signalSteerWake sends a non-blocking wake token on the cap-1 steerWake channel.
// Bursts coalesce into one pending token; a nil channel (zero-value Runtime)
// safely falls through default.
func (r *Runtime) signalSteerWake() {
	if r == nil {
		return
	}
	select {
	case r.steerWake <- struct{}{}:
	default:
	}
}

// drainSteerWake removes a pending steerWake token without blocking so a
// consumed wake source (such as an ask_user answer or loop teardown) cannot
// later trigger a spurious delegation-wait wake. Channel receive is atomic.
func (r *Runtime) drainSteerWake() {
	if r == nil {
		return
	}
	select {
	case <-r.steerWake:
	default:
	}
}

func (r *Runtime) liveHandles() []*AgentHandle {
	if r == nil || r.pool == nil {
		return nil
	}
	return r.pool.Live()
}

// liveCoordinatorHandle returns a currently live handle whose Role is the
// configured coordinator (entry) role, or nil if none is live.
func (r *Runtime) liveCoordinatorHandle() *AgentHandle {
	coord := r.coordinatorRole()
	for _, h := range r.liveHandles() {
		if h != nil && h.Role == coord {
			return h
		}
	}
	return nil
}

// SteerAgent buffers text on the target live agent's handle queue only. It does
// not resume a paused ask_user loop or wake the delegation wait.
func (r *Runtime) SteerAgent(agentID, text string) bool {
	for _, h := range r.liveHandles() {
		if h != nil && h.ID == agentID {
			h.Steer(text)
			r.emit(Event{Type: EventAgentSteered, AgentID: agentID, Role: h.Role,
				Payload: map[string]any{"from": "user", "text": text}})
			return true
		}
	}
	return false
}

// SteerAll broadcasts a steering message to every live handle (including the
// coordinator handle if present), signals steerWake so a steering-aware wait
// wakes promptly, and resumes a paused ask_user loop (pendingUser).
func (r *Runtime) SteerAll(text string) {
	if r == nil {
		return
	}
	for _, h := range r.liveHandles() {
		if h == nil {
			continue
		}
		h.Steer(text)
		r.emit(Event{Type: EventAgentSteered, AgentID: h.ID, Role: h.Role,
			Payload: map[string]any{"from": "broadcast", "text": text}})
	}
	r.signalSteerWake()
	r.resumePendingUser()
}

// SteerOrchestrator queues text in exactly ONE canonical coordinator
// destination: the live coordinator handle's Steering queue when a coordinator
// handle is live, otherwise r.orchSteer when the loop is active. It returns
// false without mutating any queue when neither destination can receive it.
// On success it signals steerWake and resumes a pending ask_user pause, and
// returns true. EventAgentSteered is emitted once per accepted steer (here for
// direct handle storage, or when drainOrchestratorSteering moves r.orchSteer).
func (r *Runtime) SteerOrchestrator(text string) bool {
	if r == nil {
		return false
	}
	if h := r.liveCoordinatorHandle(); h != nil {
		h.Steer(text)
		r.emit(Event{Type: EventAgentSteered, AgentID: h.ID, Role: h.Role,
			Payload: map[string]any{"from": "user", "text": text}})
	} else if !r.bufferLoopSteer(text) {
		return false
	}
	r.signalSteerWake()
	r.resumePendingUser()
	return true
}

// bufferLoopSteer appends text to r.orchSteer only while the loop is active.
// Lock order: orchSteerMu -> loopMu (matches resetOrchestratorLoopState).
func (r *Runtime) bufferLoopSteer(text string) bool {
	r.orchSteerMu.Lock()
	defer r.orchSteerMu.Unlock()
	r.loopMu.Lock()
	active := r.loopActive
	r.loopMu.Unlock()
	if !active {
		return false
	}
	r.orchSteer = append(r.orchSteer, text)
	return true
}

// bufferCoordinatorSteering appends requeued leftover messages to the loop
// inbox (r.orchSteer) only while the coordinator loop is active, waking any
// delegating/plain-answer wait so the next boundary drains them once into the
// coordinator handle's canonical h.Steering. Lock order: orchSteerMu -> loopMu.
func (r *Runtime) bufferCoordinatorSteering(msgs ...string) bool {
	if len(msgs) == 0 {
		return false
	}
	r.orchSteerMu.Lock()
	r.loopMu.Lock()
	active := r.loopActive
	r.loopMu.Unlock()
	if !active {
		r.orchSteerMu.Unlock()
		return false
	}
	r.orchSteer = append(r.orchSteer, msgs...)
	r.orchSteerMu.Unlock()
	r.signalSteerWake()
	return true
}

// resumePendingUser closes and nils resumeCh for the current pendingUser pause
// (close-based broadcast wakes both already-waiting and late waiters on that
// channel without blocking), records one consumable userAnswerReady token so
// waitForUserAnswer entered AFTER the steer still unblocks, and clears
// pendingUser. No-op when no user pause is pending.
func (r *Runtime) resumePendingUser() {
	r.loopMu.Lock()
	defer r.loopMu.Unlock()
	if !r.pendingUser {
		return
	}
	r.pendingUser = false
	r.userAnswerReady = true
	if r.resumeCh != nil {
		close(r.resumeCh)
		r.resumeCh = nil
	}
}

// ResolveSteerTarget maps a steering target selector to a canonical routing key:
//   - "all" for broadcast ("" or "all", case-insensitive),
//   - "orchestrator" for coordinator steering ("orchestrator", "orch", the
//     configured coordinator/entry role name, or the live handle ID of a handle
//     whose Role is the coordinator entry role, e.g. "orchestrator-1"),
//   - otherwise the original id for specialist steering via SteerAgent.
func (r *Runtime) ResolveSteerTarget(id string) string {
	canon := config.CanonicalOrchestratorRoleName(id)
	if canon == "" || canon == "all" {
		return "all"
	}
	coord := r.coordinatorRole()
	if canon == "orchestrator" || canon == "orch" || canon == coord {
		return "orchestrator"
	}
	for _, h := range r.liveHandles() {
		if h != nil && h.ID == id && h.Role == coord {
			return "orchestrator"
		}
	}
	return id
}
