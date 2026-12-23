// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

// ClearSteering flushes all pending steering messages buffered on this handle.
// It is nil-safe on both the handle and its Steering queue.
func (h *AgentHandle) ClearSteering() {
	if h == nil || h.Steering == nil {
		return
	}
	h.Steering.Flush()
}

// ClearSteering drops queued steering on every live handle and clears the
// buffered r.orchSteer queue under orchSteerMu. Used on hard stop (Esc) so
// queued steering targets cancelled turns never fire into a stopped loop.
// Wave 2 (M2.1) extends this to also drain the steerWake signal channel.
func (r *Runtime) ClearSteering() {
	if r == nil {
		return
	}
	if r.pool != nil {
		for _, h := range r.pool.Live() {
			h.ClearSteering()
		}
	}
	r.orchSteerMu.Lock()
	r.orchSteer = nil
	r.orchSteerMu.Unlock()
}

func (r *Runtime) SteerAgent(agentID, text string) bool {
	for _, h := range r.pool.Live() {
		if h.ID == agentID {
			h.Steer(text)
			r.emit(Event{Type: EventAgentSteered, AgentID: agentID, Role: h.Role,
				Payload: map[string]any{"from": "user", "text": text}})
			return true
		}
	}
	return false
}

// SteerAll broadcasts a steering message to every live handle (including the
// orchestrator role if present). If the orchestrator loop is paused waiting
// for a user answer, this also resumes the loop so the steering is processed
// immediately. Used by the Summary tab.
func (r *Runtime) SteerAll(text string) {
	for _, h := range r.pool.Live() {
		h.Steer(text)
		r.emit(Event{Type: EventAgentSteered, AgentID: h.ID, Role: h.Role,
			Payload: map[string]any{"from": "broadcast", "text": text}})
	}
	// Resume a paused orchestrator loop so the broadcast is not left dangling.
	r.loopMu.Lock()
	if r.loopActive && r.pendingUser && r.resumeCh != nil {
		r.pendingUser = false
		close(r.resumeCh)
		r.resumeCh = nil
	}
	r.loopMu.Unlock()
}

// SteerOrchestrator targets the orchestrator-role handle only.
func (r *Runtime) SteerOrchestrator(text string) bool {
	// Buffer the steering for the orchestrator so it survives across loop
	// iterations even when no orchestrator handle is currently live.
	r.orchSteerMu.Lock()
	r.orchSteer = append(r.orchSteer, text)
	r.orchSteerMu.Unlock()

	consumed := false
	for _, h := range r.pool.Live() {
		if h.Role == r.coordinatorRole() {
			h.Steer(text)
			r.emit(Event{Type: EventAgentSteered, AgentID: h.ID, Role: h.Role,
				Payload: map[string]any{"from": "user", "text": text}})
			consumed = true
			break
		}
	}

	r.loopMu.Lock()
	if r.loopActive {
		consumed = true
		if r.pendingUser && r.resumeCh != nil {
			r.pendingUser = false
			close(r.resumeCh)
			r.resumeCh = nil
		}
	}
	r.loopMu.Unlock()

	return consumed
}
