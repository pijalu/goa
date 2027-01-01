// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package agentic

import (
	"strings"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider"
)

func (a *Agent) SetHistory(history []Message) {
	a.lockHistoryActivity()
	defer a.activityMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()

	// Ensure system prompt is preserved if not present in new history
	hasSystem := false
	for _, m := range history {
		if m.Role == System {
			hasSystem = true
			break
		}
	}

	if !hasSystem && a.cfg.SystemPrompt != "" {
		history = append([]Message{{
			Type:    Content,
			Role:    System,
			Content: a.cfg.SystemPrompt,
		}}, history...)
	}

	a.history = history
	// A wholesale replacement starts from a closed tool round: anything
	// parked for the replaced context is dropped with it.
	a.toolRoundOpen = false
	a.toolRoundStartIdx = 0
	a.pendingInjections = nil
	a.cacheGeneration++
	// History was replaced wholesale (session restore): any recorded provider
	// prompt size belongs to the previous conversation, and the sticky dedup
	// state no longer reflects what's in history — re-persist on next turn
	// when the restored conversation lacks the current sticky set.
	a.lastPersistedSticky = ""
	a.invalidateContextUsageLocked()
}

// SetModel replaces the active model for subsequent turns without
// rebuilding the rest of the agent configuration.
func (a *Agent) SetModel(mdl provider.Model) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.Model = mdl
	if mdl.ContextWindow > 0 {
		a.contextWindow.Store(int64(mdl.ContextWindow))
	}
}

// SetSystemPrompt replaces the system prompt sent to the provider on
// subsequent requests without modifying conversation history (which remains
// append-only) or rotating the conversation cache identity.
func (a *Agent) SetSystemPrompt(systemPrompt string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.SystemPrompt = systemPrompt
}

// SystemPrompt returns the system prompt sent to the provider on the next
// request.
func (a *Agent) SystemPrompt() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.SystemPrompt
}

// SetContextCompression replaces the context compression configuration for
// subsequent turns. Used when the model changes mid-session so the context
// ceiling tracks the new model's context window.
func (a *Agent) SetContextCompression(cfg ContextCompressionConfig) {
	a.mu.Lock()
	a.cfg.ContextCompression = cfg
	a.mu.Unlock()
	if a.idleSummarize != nil {
		a.idleSummarize.Configure(cfg.IdleSummarize)
	}
}

// CompressionConfig returns the current context compression configuration.
func (a *Agent) CompressionConfig() ContextCompressionConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.ContextCompression
}

// SetAutoHealToolCalls toggles recovery of malformed tool-call markup for
// subsequent turns without rebuilding the agent. Used when the operator flips
// /config → Tools → "Tool call fixing" so the change applies to the ongoing
// session instead of only after a restart (bugs-20260826-config-tool-live-sync).
func (a *Agent) SetAutoHealToolCalls(on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.AutoHealToolCalls = on
}

// AutoHealEnabled reports whether malformed tool-call recovery is currently
// active. The stream-heal path reads this instead of the raw cfg field: heal
// gating happens outside a.mu, so every read must take the lock.
func (a *Agent) AutoHealEnabled() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.AutoHealToolCalls
}

// SetReasoningEffort replaces the reasoning-effort level for subsequent turns.
func (a *Agent) SetReasoningEffort(effort ReasoningEffort) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.ReasoningEffort = effort
	// Wire builders read StreamOptions.Reasoning (prepareTurn passes StreamOptions
	// to provider.Stream), never ReasoningEffort directly: keep both in sync so
	// session thinking changes (/thinking, team main member, shortcuts) reach
	// the wire on the next turn.
	a.cfg.StreamOptions.Reasoning = provider.ThinkingLevel(effort)
}

// ReasoningEffort returns the current reasoning-effort level.
func (a *Agent) ReasoningEffort() ReasoningEffort {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.ReasoningEffort
}

// SetTools replaces the tool set available to the agent for subsequent turns.
// The updated list takes effect on the next provider call without losing the
// current conversation history.
//
// The rebuilt registry recomputes the wire surface from the new set. No tool
// carries load state, so nothing has to be reapplied: every registered tool is
// executable whether or not its schema is declared.
func (a *Agent) SetTools(tools []Tool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.Tools = tools
	a.reg = NewToolRegistry(tools)
}

// Tools returns a copy of the agent's current tool set. Use with SetTools to
// append a tool without clobbering the existing ones.
func (a *Agent) Tools() []Tool {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]Tool, len(a.cfg.Tools))
	copy(out, a.cfg.Tools)
	return out
}

// SteeringSource supplies mid-turn steering messages typed by the user while
// the agent is running. It mirrors pi's getSteeringMessages hook. Drain must
// atomically return and remove all currently-pending messages.
type SteeringSource interface {
	Drain() []string
}

// SteeringEntry is one drained steering message with the host metadata to
// attach to the woven history message (merged over metaSteeringDrained).
// Metadata is never sent to the provider; hosts read it to render the entry
// correctly — e.g. a host-originated notice tagged "category:
// system-notification" is shown as a system line, not as user input.
type SteeringEntry struct {
	Text     string
	Metadata map[string]string
}

// TaggedSteeringSource is the optional, metadata-carrying extension of
// SteeringSource. drainSteeringIntoHistory prefers DrainTagged when the
// source implements it; a plain SteeringSource keeps working untagged.
type TaggedSteeringSource interface {
	SteeringSource
	DrainTagged() []SteeringEntry
}

// SetSteeringSource wires the queue the agent polls between stream rounds for
// mid-turn steering. Pass nil to disable (tests / single-shot runners).
func (a *Agent) SetSteeringSource(s SteeringSource) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.steeringSource = s
}

// IsProcessing reports whether the agent is currently executing a turn
// (including draining its internal queue between turns). The AgentManager
// uses it to report busy state for externally driven turns — e.g. goal
// continuation turns from GoalDriver, which call agent.Run directly and never
// flip the manager's running flag.
func (a *Agent) IsProcessing() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.processing
}

// drainSteeringIntoHistory appends any pending steering messages to history as
// user messages at the current tail. Called between stream rounds: after the
// previous round's assistant/tool messages are appended and before the next
// runStreamRound, so the very next provider request already contains the
// steering. Because the messages are only ever appended at the tail, request
// N+1 stays a strict prefix-extension of request N (guideline #9).
func (a *Agent) drainSteeringIntoHistory() {
	a.mu.Lock()
	src := a.steeringSource
	a.mu.Unlock()
	if src == nil {
		return
	}
	for _, entry := range drainSteeringEntries(src) {
		text := strings.TrimSpace(entry.Text)
		if text == "" {
			continue
		}
		meta := map[string]string{metaSteeringDrained: "true"}
		for k, v := range entry.Metadata {
			meta[k] = v
		}
		msg := Message{Type: Content, Role: User, Content: text, Metadata: meta}
		a.mu.Lock()
		a.history = append(a.history, msg)
		a.mu.Unlock()
		a.emitMessage(msg)
	}
}

// drainSteeringEntries drains a steering source, keeping host metadata when
// the source can supply it.
func drainSteeringEntries(src SteeringSource) []SteeringEntry {
	if tagged, ok := src.(TaggedSteeringSource); ok {
		return tagged.DrainTagged()
	}
	var entries []SteeringEntry
	for _, text := range src.Drain() {
		entries = append(entries, SteeringEntry{Text: text})
	}
	return entries
}

// InjectSystemMessage appends a system message to the conversation history.
// It is sent to the model on the next turn so the model can be informed of
// runtime changes (for example newly enabled tools) without losing history.
//
// While a tool round is open the message is deferred (see injectHostMessage).
func (a *Agent) InjectSystemMessage(content string) {
	a.injectHostMessage(Message{Type: Content, Role: System, Content: content})
}

// injectHostMessage appends a host-generated message to history and emits it,
// unless a tool round is open — in which case history currently ends with an
// assistant tool_calls message awaiting its results, and any message of
// another role appended now would sit between the call and its results.
// Strict OpenAI-compatible providers reject that shape outright (HTTP 400
// "an assistant message with 'tool_calls' must be followed by tool messages
// responding to each 'tool_call_id'"), and the rejection is not retryable:
// the wedged history is resent on every later turn until compacted
// (goa-export-20261207-142848: a toolset notice injected during a 157s bash
// call). The message is parked instead and flushed by closeToolRound right
// after the results, in arrival order. Emission is deferred with the append
// so the persisted event order (EventsToHistory replay) stays identical to
// history — a restored session must not re-create the wedge.
//
// Append-only either way (Hard Rule 7): the message lands later, never
// anywhere but the tail, so request N+1 remains a prefix-extension of N.
func (a *Agent) injectHostMessage(msg Message) {
	a.mu.Lock()
	if a.toolRoundOpen {
		a.pendingInjections = append(a.pendingInjections, msg)
		a.mu.Unlock()
		return
	}
	a.history = append(a.history, msg)
	a.mu.Unlock()
	a.emitMessage(msg)
}

// closeToolRound ends the open tool round (all results appended) and flushes
// the host injections parked meanwhile, in arrival order, at the tail.
func (a *Agent) closeToolRound() {
	a.mu.Lock()
	a.toolRoundOpen = false
	a.toolRoundStartIdx = 0
	pending := a.pendingInjections
	a.pendingInjections = nil
	a.history = append(a.history, pending...)
	a.mu.Unlock()
	for i := range pending {
		a.emitMessage(pending[i])
	}
}

// MetaToolsetNotice marks an injected user-role toolset-change notice
// (AgentManager.SetTools → InjectUserMessage). Like all Message.Metadata it
// is never sent to the provider; hosts read it to render the notice as a
// system info line instead of user input.
const MetaToolsetNotice = "toolset_notice"

// InjectUserMessage appends a user-role message to the conversation history.
// Host-generated notices that must reach the model with user-role salience
// (runtime tool enable/disable) use this path: some providers weight mid-
// session system messages lightly, while user messages are reliably attended
// to. Append-only, so request N+1 stays a strict prefix-extension of request
// N (prompt-cache safe).
//
// While a tool round is open the message is deferred (see injectHostMessage).
func (a *Agent) InjectUserMessage(content string) {
	a.injectHostMessage(Message{Type: Content, Role: User, Content: content, Metadata: map[string]string{MetaToolsetNotice: "true"}})
}

// metaEphemeral marks a history message as transient: it is sent to the model
// during the turn it is injected but stripped before the next turn so it does
// not pollute future context (e.g. the recovery hint or the repeat-loop nudge).
// The tag lives in Message.Metadata, which migrateMessage does not forward, so
// the model never sees the tag itself (only the message content, during its turn).
const metaEphemeral = "ephemeral"

// metaSteeringDrained marks a user message that was woven into the turn from
// the mid-turn steering queue (drainSteeringIntoHistory). The TUI uses it to
// clear the pending steering bubble and render the consumed text in its place,
// since the bubble would otherwise linger after the queue has been drained.
// Like metaEphemeral, the tag lives in Message.Metadata and is never sent to
// the model (migrateMessage drops Metadata).
const metaSteeringDrained = "steering_drained"

// InjectEphemeralSystemMessage appends a system message that is relevant only
// for the current turn. It is sent to the model now but stripped from history
// at turn end so it is not re-sent (and does not add noise/context) on future
// turns. Use for transient nudges (e.g. the recovery hint); use
// InjectSystemMessage for durable runtime notices (tool changes).
//
// The message is also surfaced to the user as a durable chat bubble so every
// nudge sent to the model is visible and part of the chat history
// the user MUST be aware of nudges). Host control notes (prefixed "[goa-system]")
// are emitted as a system-notification content event, which the app renders as
// a persistent bubble (the same path used for "Error: 401" notices).
func (a *Agent) InjectEphemeralSystemMessage(content string) {
	msg := Message{
		Type:     Content,
		Role:     System,
		Content:  content,
		Metadata: map[string]string{metaEphemeral: "true"},
	}
	a.mu.Lock()
	a.history = append(a.history, msg)
	a.mu.Unlock()

	// Surface control nudges so the user can see why the agent changed behavior.
	// The message is ephemeral to the model history, but the notification is
	// intentionally visible in the chat transcript.
	if strings.HasPrefix(content, "[goa-system]") {
		a.emitEvent(OutputEvent{
			Type: EventContent, Role: System, Text: content,
			Metadata: map[string]string{"category": "system-notification"},
		})
	}
}

// stripEphemeralSystemMessages removes ephemeral system messages from history.
// Called at turn end so transient nudges (e.g. the recovery hint) do not persist
// into the next turn's context.
func (a *Agent) stripEphemeralSystemMessages() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.history) == 0 {
		return
	}
	filtered := a.history[:0]
	for _, m := range a.history {
		if m.Role == System && m.Metadata != nil && m.Metadata[metaEphemeral] == "true" {
			continue
		}
		filtered = append(filtered, m)
	}
	a.history = filtered
}

// Model returns the active model configuration.
func (a *Agent) Model() provider.Model {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.Model
}

// StreamOptions returns the configured stream options.
func (a *Agent) StreamOptions() provider.StreamOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.StreamOptions
}

// ContextCompressionConfig returns the configured context-compression policy
// (thresholds, strategies, idle-summarize, micro compaction, pruning).
func (a *Agent) ContextCompressionConfig() ContextCompressionConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.ContextCompression
}

// IdleSummarizeState reports whether the idle-summarize timer is armed for
// this agent and with which delay. It is the diagnostic behind "a waiting
// agent will summarise into a fresh window instead of paying a silent cache
// miss": after every completed stop the scheduler arms exactly one timer,
// and any new exchange (turn, steering) disarms it. Read-only.
func (a *Agent) IdleSummarizeState() (delay time.Duration, armed bool) {
	a.mu.Lock()
	s := a.idleSummarize
	a.mu.Unlock()
	if s == nil {
		return 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config.Delay, s.timer != nil
}

// SpillPolicy returns the configured tool-result spill policy (nil when the
// policy is disabled).
func (a *Agent) SpillPolicy() SpillPolicy {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.SpillPolicy
}

// SetStreamOptions replaces the stream options for subsequent turns.
// This updates the API key, headers, timeout, transport, and other provider
// settings. Call after switching providers so the new provider's credentials
// are used on the next turn.
// SetContextWindow updates the model's advertised context window at runtime.
// Used by the host to refresh the loaded context length for local providers
// after the model has finished loading.
func (a *Agent) SetContextWindow(nCtx int) {
	if nCtx <= 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.Model.ContextWindow = nCtx
	a.contextWindow.Store(int64(nCtx))
}

func (a *Agent) SetStreamOptions(opts provider.StreamOptions) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if opts.Reasoning != "" {
		a.cfg.ReasoningEffort = ReasoningEffort(opts.Reasoning)
	} else if a.cfg.ReasoningEffort != "" {
		// Partial StreamOptions updates (session ID / timeout changes, or a
		// model with no explicit thinking_level) must not clear an applied level.
		opts.Reasoning = provider.ThinkingLevel(a.cfg.ReasoningEffort)
	}
	a.cfg.StreamOptions = opts
	if opts.APIKey != "" {
		a.cfg.APIKey = opts.APIKey
	}
}

// GetHistory returns a copy of the conversation history.
func (a *Agent) GetHistory() []Message {
	a.mu.Lock()
	defer a.mu.Unlock()

	result := make([]Message, len(a.history))
	copy(result, a.history)
	return result
}

// observerEntry pairs an OutputObserver with a unique ID used as an identity
// handle for removal. The id is what AddObserver returns (as a remove handle);
// observer values themselves may be non-comparable function types.
