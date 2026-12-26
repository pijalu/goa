// SPDX-License-Identifier: GPL-3.0-or-later

package core

import (
	"strings"
)

// DispatchPendingSteering dispatches steering left over from a turn that did
// not pass through runAgentTurn — externally driven goal continuation turns
// (agentManagerRunner). Two buffers must drain: pendingSteering, where the
// finalizeTurn observer (EventEnd fires for goal turns too) stashes leftover
// steering, and the live steering queue, which catches anything appended
// after EventEnd. Without this dispatch the stashed text sits in
// pendingSteering until some unrelated future user turn (or forever) and the
// pending bubble never clears. Emits SteeringInjected so the UI clears the
// bubble and renders the consumed text. No-op when both buffers are empty.
func (am *AgentManager) DispatchPendingSteering() {
	entries := am.steering.FlushEntries()
	am.mu.Lock()
	stashed := am.pendingSteering
	am.pendingSteering = ""
	stashedNotices := am.pendingNotices
	am.pendingNotices = nil
	am.mu.Unlock()

	plain, notices := splitSteering(entries)
	if stashed != "" {
		plain = append([]string{stashed}, plain...)
	}
	notices = append(stashedNotices, notices...)
	if len(plain) > 0 {
		text := strings.Join(plain, "\n\n")
		am.emitSteeringInjected(text)
		_ = am.SendUserInput(text)
	}
	am.dispatchNotices(notices)
}

// SteeringQueue returns the session's steering queue. The TUI uses it to
// append user input while the agent is running.
func (am *AgentManager) SteeringQueue() *SteeringQueue {
	am.mu.Lock()
	defer am.mu.Unlock()
	return am.steering
}

// SteerNow delivers text into the running turn's steering queue at the front
// of pending entries. Returns false without enqueuing when the agent is not
// busy (caller should start a normal new turn instead). Lock order is
// strictly sequential: am.mu is released by IsBusy/SteeringQueue before
// sq.mu is acquired in PrependTagged.
func (am *AgentManager) SteerNow(text string, meta map[string]string) bool {
	if !am.IsBusy() {
		return false
	}
	sq := am.SteeringQueue()
	if sq == nil {
		return false
	}
	sq.PrependTagged(text, meta)
	return true
}

// SetSteeringQueue replaces the steering queue. Used by tests and by wiring
// code that wants a shared queue instance.
func (am *AgentManager) SetSteeringQueue(sq *SteeringQueue) {
	am.mu.Lock()
	defer am.mu.Unlock()
	am.steering = sq
}
