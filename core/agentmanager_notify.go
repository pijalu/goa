// SPDX-License-Identifier: GPL-3.0-or-later

package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/pijalu/goa/internal/agentic"
)

// turnOrigin names who started a turn, so the per-turn entry/exit behaviour
// can differ for machine-started turns.
type turnOrigin int

const (
	// turnOriginUser is a genuine user turn (typed input, restored input).
	turnOriginUser turnOrigin = iota
	// turnOriginNotify is a host-originated notice turn (background-process
	// completion delivered while the agent was idle).
	turnOriginNotify
)

// metaCategory / categorySystemNotification tag a host-originated notice so
// the UI renders it as a system line — never as text the user typed. The
// tag lives in Message.Metadata, which is never sent to the provider; the
// model sees the notice as an ordinary user-role message with salience.
const (
	metaCategory               = "category"
	categorySystemNotification = "system-notification"
)

// notifyMetadata returns the metadata tag set for a host notice.
func notifyMetadata() map[string]string {
	return map[string]string{metaCategory: categorySystemNotification}
}

// isNotice reports whether a steering entry is a tagged host notice.
func isNotice(e agentic.SteeringEntry) bool {
	return e.Metadata[metaCategory] == categorySystemNotification
}

// Notify delivers a host-originated notice to the active agent — today the
// completion of a background process the agent asked to be told about
// (bg_exec notify). The agent is told in one of two ways depending on its
// state:
//
//   - Busy (a manager turn in flight, or an externally driven turn such as a
//     goal continuation owns the agent): the notice is queued as TAGGED
//     steering. It is woven into the running turn at the next round boundary
//     — after the round's tool results, never between a call and its results
//     — so the agent keeps working and learns of the completion in-flight.
//     If the turn ends first, the leftover is dispatched as a notice turn.
//   - Idle: a notice turn starts immediately.
//
// A notice turn differs from a user turn: it does not reset the runaway-loop
// latch or the loop auto-resume budget (a finished process is not a human
// deciding to retry), and it carries the system-notification tag so the UI
// shows a system line instead of a user bubble. The model receives the text
// as a user-role message (reliably attended to, prompt-cache friendly).
func (am *AgentManager) Notify(text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	agent, claim, status := am.claimTurn()
	switch status {
	case turnNoSession:
		return fmt.Errorf("no active session")
	case turnBusy:
		am.steering.AppendTagged(text, notifyMetadata())
		return nil
	}
	claim.launch(am, agent, text, nil, turnOriginNotify, notifyMetadata())
	return nil
}

// turnClaimStatus is the outcome of claimTurn.
type turnClaimStatus int

const (
	// turnClaimed: the caller owns the agent and must launch the turn.
	turnClaimed turnClaimStatus = iota
	// turnBusy: a turn already owns the agent; the caller must queue its input
	// as steering instead of starting a second one.
	turnBusy
	// turnNoSession: there is no active agent to talk to.
	turnNoSession
)

// turnClaim is a reserved manager-owned turn. Holding one means am.running is
// true and gen is the current generation, so the claimer must launch it — and
// only the claimer: launching twice would run two turns at once.
type turnClaim struct {
	ctx    context.Context
	cancel context.CancelFunc
	gen    int
}

// launch starts the claimed turn's goroutine. Callers run it after their own
// pre-turn bookkeeping (turn recorder reset), so the turn never observes
// half-updated manager state.
func (c turnClaim) launch(am *AgentManager, agent *agentic.Agent, input string, images []string, origin turnOrigin, meta map[string]string) {
	go am.runAgentTurnOrigin(c.ctx, c.cancel, c.gen, agent, input, images, origin, meta)
}

// claimTurn atomically reserves the active agent for a manager-owned turn.
//
// Session lookup, the busy test (a manager-owned turn in flight, or an
// externally driven turn such as a goal continuation owning the agent) and the
// claim itself happen in ONE critical section. That atomicity is what makes a
// second turn impossible: with the test and the claim in separate sections, two
// callers arriving together — a bg_exec completion notice and a user turn, or
// two background processes finishing at the same moment — both observed an idle
// agent and both started a turn, running two agent.Run calls concurrently over
// one history. The losers now queue their input as steering, which is the busy
// behaviour both callers already implemented.
func (am *AgentManager) claimTurn() (*agentic.Agent, turnClaim, turnClaimStatus) {
	am.mu.Lock()
	defer am.mu.Unlock()

	agent := am.activeAgent
	if agent == nil {
		return nil, turnClaim{}, turnNoSession
	}
	if am.running || agent.IsProcessing() {
		return nil, turnClaim{}, turnBusy
	}

	ctx, cancel := context.WithCancel(context.Background())
	am.cancelGen++
	am.running = true
	am.cancel = cancel
	am.cancelSource = ""
	am.cancelReason = ""
	am.loopStopReason = ""
	return agent, turnClaim{ctx: ctx, cancel: cancel, gen: am.cancelGen}, turnClaimed
}

// splitSteering separates typed input from tagged host notices in a drained
// steering queue, preserving relative order within each group.
func splitSteering(entries []agentic.SteeringEntry) (plain []string, notices []agentic.SteeringEntry) {
	for _, e := range entries {
		if isNotice(e) {
			notices = append(notices, e)
			continue
		}
		plain = append(plain, e.Text)
	}
	return plain, notices
}

// stashLeftoverSteering records steering left undelivered by a finished turn
// for the post-turn dispatch: typed input is merged with sep into
// pendingSteering, notices are kept individually in pendingNotices. Caller
// holds no lock.
func (am *AgentManager) stashLeftoverSteering(entries []agentic.SteeringEntry, sep string) {
	plain, notices := splitSteering(entries)
	if len(plain) == 0 && len(notices) == 0 {
		return
	}
	am.mu.Lock()
	defer am.mu.Unlock()
	if len(plain) > 0 {
		am.pendingSteering = strings.Join(plain, sep)
	}
	am.pendingNotices = append(am.pendingNotices, notices...)
}

// takeLeftoverSteering returns and clears the stashed leftovers. Caller
// must hold am.mu.
func (am *AgentManager) takeLeftoverSteeringLocked() (string, []agentic.SteeringEntry) {
	steering, notices := am.pendingSteering, am.pendingNotices
	am.pendingSteering = ""
	am.pendingNotices = nil
	return steering, notices
}

// dispatchNotices delivers stashed notices as notice turns. Called with the
// agent idle (post-turn); each notice therefore starts a turn of its own, in
// arrival order. A notice that races a new user turn is simply queued as
// tagged steering again by Notify.
func (am *AgentManager) dispatchNotices(notices []agentic.SteeringEntry) {
	for _, n := range notices {
		_ = am.Notify(n.Text)
	}
}
