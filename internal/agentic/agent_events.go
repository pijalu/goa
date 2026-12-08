// SPDX-License-Identifier: GPL-3.0-or-later

package agentic

import "github.com/pijalu/goa/internal/agentic/provider"

func (a *Agent) emitEvent(event OutputEvent) {
	a.mu.Lock()
	entries := make([]observerEntry, len(a.observers))
	copy(entries, a.observers)
	a.mu.Unlock()

	// Delivery is deadline-bounded per observer (observerDelivery): a wedged
	// observer is detached after observerDeliverTimeout instead of blocking
	// this goroutine — which is the stream consumer, unreachable by the stall
	// watchdogs when stuck here (F1a).
	for _, entry := range entries {
		if entry.del != nil {
			entry.del.deliver(event, a.cfg.Logger)
			continue
		}
		safeOnEvent(entry.obs, event)
	}
}

// safeOnEvent calls OnEvent with a panic guard (legacy entries without
// delivery state).
func safeOnEvent(obs OutputObserver, event OutputEvent) {
	defer func() {
		_ = recover()
	}()
	obs.OnEvent(event)
}

func (a *Agent) emitMessage(msg Message) {
	switch msg.Type {
	case End:
		a.emitEndEvent(msg)
	case ToolCall:
		a.emitToolCallEvent(msg)
	default:
		a.emitContentMessage(msg)
	}
	a.emitStatelessEvents(msg)
}

func (a *Agent) emitEndEvent(msg Message) {
	a.transitionTo(StateIdle)
	a.emitEvent(OutputEvent{Type: EventEnd, Metadata: msg.Metadata})
}

func (a *Agent) emitToolCallEvent(msg Message) {
	a.transitionTo(StateToolCall)
	a.emitEvent(a.projectToolCallEvent(OutputEvent{
		Type: EventToolCall, State: StateToolCall,
		ToolName: msg.ToolName, ToolInput: msg.ToolInput, ToolCallID: msg.ToolCallID,
		Metadata: msg.Metadata,
	}))
	a.transitionTo(StateIdle)
}

func (a *Agent) emitContentMessage(msg Message) {
	if msg.Role == ToolRole {
		a.emitToolResult(msg)
	} else if msg.Thinking != "" {
		a.emitThinking(msg)
	} else if msg.Content != "" {
		a.emitTextContent(msg)
	}
}

func (a *Agent) emitToolResult(msg Message) {
	a.transitionTo(StateToolResult)
	a.emitEvent(OutputEvent{
		Type: EventToolResult, State: StateToolResult,
		Role: msg.Role, Text: msg.Content, ToolCallID: msg.ToolCallID,
		Metadata: msg.Metadata,
	})
	if !msg.Delta {
		a.transitionTo(StateIdle)
	}
}

func (a *Agent) emitThinking(msg Message) {
	a.transitionTo(StateThinking)
	a.emitEvent(OutputEvent{
		Type: EventContent, State: StateThinking,
		Role: msg.Role, Text: msg.Thinking, IsDelta: msg.Delta,
		Metadata: msg.Metadata,
	})
	if !msg.Delta {
		a.transitionTo(StateIdle)
	}
}

func (a *Agent) emitTextContent(msg Message) {
	a.transitionTo(StateContent)
	a.emitEvent(OutputEvent{
		Type: EventContent, State: StateContent,
		Role: msg.Role, Text: msg.Content, IsDelta: msg.Delta,
		Metadata: msg.Metadata,
	})
	if !msg.Delta {
		a.transitionTo(StateIdle)
	}
}

func (a *Agent) emitStatelessEvents(msg Message) {
	if msg.Timings != nil {
		a.turnStatsEmitted = true
		a.emitEvent(OutputEvent{
			Type:             EventTokenStats,
			Timings:          msg.Timings,
			Metadata:         msg.Metadata,
			TextOnlyCollapse: a.takeCollapseStatsPending(),
		})
	}
	if msg.PromptProgress != nil {
		a.emitEvent(OutputEvent{Type: EventProgress, PromptProgress: msg.PromptProgress, Metadata: msg.Metadata})
	}
}

// EmitContextReset notifies observers that the live context was reset in
// place to a cold start (fresh-context goal begin). Session-level stats must
// survive; per-conversation detector baselines re-arm (see EventContextReset).
func (a *Agent) EmitContextReset() {
	// Re-arm provider cache-miss forensics too: the conversation id normally
	// rotates with a fresh context (ResetConversationID), but when no session
	// store is bound it does not — without this re-arm the new conversation's
	// cold start would be reported as a bust against the old cache.
	provider.ResetCacheForensicsBaseline()
	a.emitEvent(OutputEvent{Type: EventContextReset})
}

// takeCollapseStatsPending returns and clears the pending P7 collapse-stats
// latch: the caller is emitting the token-stats event of the round the latch
// describes. Single-goroutine stream path (same discipline as
// toolCollapseNextRound).
func (a *Agent) takeCollapseStatsPending() bool {
	pending := a.collapseStatsPending
	a.collapseStatsPending = false
	return pending
}
