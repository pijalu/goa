// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"context"
	"fmt"
	"log"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/prompts"
)

// AgentStatus is the lifecycle state of a managed agent handle.
type AgentStatus string

const (
	// AgentPending means the handle has been acquired but has not started a
	// turn yet.
	AgentPending AgentStatus = "pending"
	// AgentRunning means the agent is currently streaming a turn.
	AgentRunning AgentStatus = "running"
	// AgentIdle means the agent is acquired but waiting between turns.
	AgentIdle AgentStatus = "idle"
	// AgentFinished means the agent reported a successful terminal outcome.
	AgentFinished AgentStatus = "finished"
	// AgentCrashed means the agent panicked or its turn failed terminally.
	AgentCrashed AgentStatus = "crashed"
	// AgentCancelled means the turn was interrupted by user/run cancellation
	// before completion (not a model or runtime crash).
	AgentCancelled AgentStatus = "cancelled"
)

// AgentStats holds live, lock-protected counters for a managed agent. All
// mutators are goroutine-safe; readers must use Snapshot.
type AgentStats struct {
	mu sync.Mutex

	Turns            int
	TokensIn         int
	TokensOut        int
	CacheRead        int
	CacheCreation    int
	ToolCalls        int
	ContextEstimate  int
	ContextProjected int
	ContextMax       int
	ContextAutoMax   bool
	Status           AgentStatus
	StartedAt        time.Time
	UpdatedAt        time.Time
}

// AgentStatsSnapshot is an immutable point-in-time copy of AgentStats.
type AgentStatsSnapshot struct {
	Turns            int
	TokensIn         int
	TokensOut        int
	CacheRead        int
	CacheCreation    int
	ToolCalls        int
	ContextEstimate  int
	ContextProjected int
	ContextMax       int
	ContextAutoMax   bool
	Status           AgentStatus
	StartedAt        time.Time
	UpdatedAt        time.Time
}

// NewAgentStats returns a zeroed stats object in the Pending state.
func NewAgentStats() *AgentStats {
	now := time.Now()
	return &AgentStats{Status: AgentPending, StartedAt: now, UpdatedAt: now}
}

// Snapshot returns an immutable copy of the current stats.
func (s *AgentStats) Snapshot() AgentStatsSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return AgentStatsSnapshot{
		Turns:            s.Turns,
		TokensIn:         s.TokensIn,
		TokensOut:        s.TokensOut,
		CacheRead:        s.CacheRead,
		CacheCreation:    s.CacheCreation,
		ToolCalls:        s.ToolCalls,
		ContextEstimate:  s.ContextEstimate,
		ContextProjected: s.ContextProjected,
		ContextMax:       s.ContextMax,
		ContextAutoMax:   s.ContextAutoMax,
		Status:           s.Status,
		StartedAt:        s.StartedAt,
		UpdatedAt:        s.UpdatedAt,
	}
}

// AddUsage merges a usage delta into the stats. Negative deltas are ignored.
func (s *AgentStats) AddUsage(tokensIn, tokensOut, cacheRead, cacheCreation int) {
	if tokensIn < 0 || tokensOut < 0 || cacheRead < 0 || cacheCreation < 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.TokensIn += tokensIn
	s.TokensOut += tokensOut
	s.CacheRead += cacheRead
	s.CacheCreation += cacheCreation
	s.UpdatedAt = time.Now()
}

// IncToolCall increments the tool-call counter.
func (s *AgentStats) IncToolCall() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ToolCalls++
	s.UpdatedAt = time.Now()
}

// SetContext stores the latest context-window figures for the agent: the
// conservative estimate and the provider-anchored projection (CX8/P20).
func (s *AgentStats) SetContext(estimate, projected, max int, autoMax bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ContextEstimate = estimate
	s.ContextProjected = projected
	s.ContextMax = max
	s.ContextAutoMax = autoMax
	s.UpdatedAt = time.Now()
}

// IncTurn increments the turn counter.
func (s *AgentStats) IncTurn() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Turns++
	s.UpdatedAt = time.Now()
}

// SetStatus transitions the agent status and stamps UpdatedAt.
func (s *AgentStats) SetStatus(st AgentStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Status = st
	s.UpdatedAt = time.Now()
}

// TurnFunc drives one turn of the underlying agent for a handle. Production
// wires it to agentic.Agent.Run via an adapter; tests substitute a fake so
// the runtime is exercisable without a live provider. The handle does NOT
// import agentic — keeping this package pure (SOLID: dependency inversion).
type TurnFunc func(ctx context.Context, prompt string) error

// AgentHandle is a live, pool-tracked reference to a managed sub-agent.
//
// It carries its own steering queue (one per agent, generalized from the
// B5 SteeringQueue) so the orchestrator and the user can inject follow-up
// messages targeted at this specific agent between turns.
type AgentHandle struct {
	// ID is a unique, run-scoped identifier (e.g. "coder-1").
	ID string
	// Role is the configured role name this handle was acquired under.
	Role string
	// Model is the resolved model id for this handle.
	Model string
	// Provider is the resolved provider id for this handle (display-only,
	// surfaced in EventAgentStarted / EventAgentStats so the TUI stats table
	// can render the per-role provider column).
	Provider string
	// Thinking is the effective reasoning level for this handle (e.g.
	// "off"/"low"/"medium"/"high"), surfaced alongside Provider for the stats
	// table's "think" column.
	Thinking string

	// Stats tracks live usage counters.
	Stats *AgentStats
	// Steering buffers pending user/orchestrator messages for this agent.
	Steering *core.SteeringQueue

	// Run drives one turn of the underlying agent. Set by the factory (the
	// adapter wires it to agentic.Agent.Run). Nil-safe: a nil Run is a no-op
	// turn (used by pure-logic tests that don't drive a real agent).
	Run TurnFunc

	// done is closed when the handle has reached a terminal state and the
	// pool slot has been released.
	done chan struct{}

	// statsEmitUnix is the last time EmitLiveStats emitted a live stats event
	// for this handle (unix nano). Used to throttle in-flight UI updates so
	// long streaming turns show live token counts without flooding the bus.
	statsEmitUnix atomic.Int64

	// msg accumulates THIS handle's streamed assistant text so its delegation
	// (or fanout/pipeline stage) returns exactly its own answer, isolated from
	// concurrent delegations of the same role. The runtime's old per-role
	// accumulator was clobbered when two delegate(coder) ran in parallel.
	msgMu sync.Mutex
	msg   []byte
}

// NewAgentHandle constructs a handle with fresh stats and an empty steering
// queue. The handle is in the Pending state.
func NewAgentHandle(id, role, model string) *AgentHandle {
	return &AgentHandle{
		ID:       id,
		Role:     role,
		Model:    model,
		Stats:    NewAgentStats(),
		Steering: core.NewSteeringQueue(),
		done:     make(chan struct{}),
	}
}

// Done returns a channel closed when the handle is terminal and released.
func (h *AgentHandle) Done() <-chan struct{} { return h.done }

// TurnPanicError is a panic recovered from an agent turn (or an explicit
// panic converted by RunTurn) surfaced as an ordinary error so a model/tool/
// provider defect never kills the host process on a background goroutine.
// Value holds the recovered panic value and Stack holds debug.Stack().
type TurnPanicError struct {
	Role    string
	AgentID string
	Value   any
	Stack   []byte
}

// Error returns a concise message including role/id and the panic value (the
// stack trace lives in Stack and the log, never in UI error strings).
func (e *TurnPanicError) Error() string {
	label := e.Role
	if e.AgentID != "" {
		label = fmt.Sprintf("%s/%s", e.Role, e.AgentID)
	}
	if label != "" {
		return fmt.Sprintf("agent turn panic (%s): %v", label, e.Value)
	}
	return fmt.Sprintf("agent turn panic: %v", e.Value)
}

// Unwrap returns Value when it is an error so errors.Is / errors.As work.
func (e *TurnPanicError) Unwrap() error {
	if err, ok := e.Value.(error); ok {
		return err
	}
	return nil
}

// RunTurn drives one turn, draining pending steering into the prompt first
// (kimi-code append-on-top model). A nil Run func is treated as a successful
// no-op turn so pure-logic tests can drive the runtime without an agent.
// Panics from h.Run are recovered into *TurnPanicError (one-shot conversion,
// never retried); the full stack is written to the log (tee'd to crash.log).
func (h *AgentHandle) RunTurn(ctx context.Context, basePrompt string) (err error) {
	prompt := basePrompt
	steeringPrefix, _ := prompts.LoadOrchestratePrompt("steering_prefix", "")
	steeringPrefix = strings.TrimSpace(steeringPrefix)
	if steeringPrefix == "" {
		steeringPrefix = "[Steering]"
	}
	if extra := h.DrainSteering(); len(extra) > 0 {
		prompt = prompt + "\n\n" + steeringPrefix + " " + strings.Join(extra, "\n"+steeringPrefix+" ")
	}
	if h.Run == nil {
		return nil
	}
	defer func() {
		if rec := recover(); rec != nil {
			stack := debug.Stack()
			err = &TurnPanicError{Role: h.Role, AgentID: h.ID, Value: rec, Stack: stack}
			log.Printf("orchestrator: recovered turn panic in %s/%s: %v\n%s", h.Role, h.ID, err, stack)
		}
	}()
	return h.Run(ctx, prompt)
}

// Steer appends a steering message to this agent's queue.
func (h *AgentHandle) Steer(text string) {
	if h.Steering == nil {
		return
	}
	h.Steering.Append(text)
}

// DrainSteering flushes and returns pending steering messages.
func (h *AgentHandle) DrainSteering() []string {
	if h.Steering == nil {
		return nil
	}
	return h.Steering.Flush()
}

// AppendMessage adds a streamed assistant text chunk to this handle's answer.
// Safe to call from the agent's observer goroutine.
func (h *AgentHandle) AppendMessage(text string) {
	if h == nil || text == "" {
		return
	}
	h.msgMu.Lock()
	h.msg = append(h.msg, text...)
	h.msgMu.Unlock()
}

// Message returns the full streamed assistant text accumulated for this handle.
func (h *AgentHandle) Message() string {
	if h == nil {
		return ""
	}
	h.msgMu.Lock()
	defer h.msgMu.Unlock()
	return string(h.msg)
}

// ResetMessage clears the per-turn message accumulator. Called by the runtime
// at the start of every turn on a handle that spans several turns (the hub
// orchestrator) so Message() — and the agent_finished text derived from it —
// is exactly the CURRENT turn's answer, not the concatenation of every turn.
func (h *AgentHandle) ResetMessage() {
	if h == nil {
		return
	}
	h.msgMu.Lock()
	h.msg = h.msg[:0]
	h.msgMu.Unlock()
}

// markReleased closes the done channel. It is idempotent.
func (h *AgentHandle) markReleased() {
	select {
	case <-h.done:
	default:
		close(h.done)
	}
}
