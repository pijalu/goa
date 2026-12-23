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
	"sort"
	"sync"
	"sync/atomic"

	"github.com/pijalu/goa/config"
)

// Emitter forwards an orchestrator Event to the run's store and any live TUI
// subscriber. The runtime owns one Emitter; adapters/handles call it via the
// factory closure so this package stays free of agentic imports.
type Emitter func(Event)

// Runtime drives a single orchestration run. It composes the bounded pool
// (Phase 1), the agent handles (Phase 2), the topology selector (Phase 3),
// and the event store (Phase 4) into an executable run.
//
// The Runtime is intentionally agnostic about HOW an agent turn is driven and
// HOW agentic output maps to events — those are supplied by an adapter
// (internal/app) so this package is unit-testable without a live provider.
type Runtime struct {
	cfg       config.OrchestratorConfig
	pool      *BoundedAgentPool
	store     EventStore
	topology  Topology
	runID     string
	rootDir   string
	promptDir string // user prompt override directory; empty means embedded only

	// resume, when set by Resume(), records the snapshot of a prior run so
	// fanout/pipeline skip roles that already finished successfully and the
	// run continues under the same run-id/event-log. Hub re-drives the
	// orchestrator (delegations are dynamic, so prior specialist results are
	// not reused).
	resume *RunSnapshot

	emitMu sync.Mutex
	bus    chan Event
	closed atomic.Bool

	// sink persists events off the streaming hot path (R1). nil when no store
	// is configured (in-memory runs); emit then skips durable persistence.
	sink *durableSink

	doneCh chan struct{}

	objective  string
	goal       GoalBinder // optional; when set, the run is goal-bound
	goalID     string     // goal id for the bound goal
	planID     string     // plan id when the run is plan-bound
	goalMu     sync.Mutex // guards the goal field
	goalCallMu sync.Mutex // serializes goal API calls (single-driver design)
	telemetry  Telemetry  // optional; nil-safe via telemetryOr
	name       string     // friendly alias, e.g. "happy.hare"

	cancelMu sync.Mutex
	cancel   context.CancelFunc // cancels the run context; set by Run
	runCtx   context.Context    // context passed to Run, used by async delegations

	// lastByRole remembers the most recent finished turn's streamed text per
	// role so MessageFor(role) (pipeline carry, tests) works WITHOUT the old
	// per-role accumulator that two concurrent delegate(coder) calls clobbered.
	// The source of truth for a single delegation's answer is the handle's own
	// accumulator (AgentHandle.AppendMessage / Message), not this map.
	lastMsgMu  sync.Mutex
	lastByRole map[string]string

	// pending tracks async delegations started by the hub orchestrator so the
	// runtime can wait for them before the next orchestrator turn.
	pendingMu   sync.Mutex
	pending     map[string]struct{}
	pendingDone chan struct{}

	// conversationLoop state for the persistent hub orchestrator (guarded by loopMu).
	// userAnswerReady records an un-consumed resume signal for the current pause
	// so an answer arriving between AskUser and waitForUserAnswer is never lost;
	// it is consumed once and never skips a subsequent ask_user.
	loopMu          sync.Mutex
	loopActive      bool
	lastAction      toolAction
	pendingUser     bool
	userAnswerReady bool
	pendingQuestion string
	resumeCh        chan struct{}

	// orchSteer buffers steering for the coordinator loop when no coordinator
	// handle is live. When a live coordinator handle exists, coordinator steering
	// is stored ONLY in that handle's Steering queue (single canonical queue per
	// destination — never both). orchSteerMu guards orchSteer; lock order is
	// always orchSteerMu -> loopMu when both are held.
	orchSteerMu sync.Mutex
	orchSteer   []string

	// steerWake (cap 1, thread-safe) coalesces steering bursts into a single wake
	// token so waits such as waitForDelegationsOrSteer wake promptly without
	// blocking callers or losing the wake.
	steerWake chan struct{}

	subMu sync.Mutex
	subs  []chan Event

	// newID generates a unique run id. Override in tests for determinism.
	newID func() string

	// provSource / provTemplate record template or legacy provenance for new
	// runs; doneOnce guards Done channel closure across normal and abort paths.
	provSource   string
	provTemplate string
	doneOnce     sync.Once
}

// toolAction records the highest-priority action the orchestrator took in its
// last turn. The loop uses this to decide whether to pause, run specialists, or
// finish.
type toolAction int

const (
	actionNone toolAction = iota
	actionDelegate
	actionRework
	actionAskUser
)

// NewRuntime constructs a Runtime. The pool must already wrap a factory that
// attaches the adapter's observer (so Stats/Events flow during turns). The
// store may be nil for in-memory-only runs (events still flow on the bus).
func NewRuntime(cfg config.OrchestratorConfig, pool *BoundedAgentPool, store EventStore, rootDir string) (*Runtime, error) {
	top, err := ParseTopology(cfg.Defaults.Topology, "")
	if err != nil {
		return nil, err
	}
	if pool == nil {
		return nil, errors.New("orchestrator: nil pool")
	}
	return &Runtime{
		cfg:        CanonicalResolvedConfig(cfg),
		pool:       pool,
		store:      store,
		topology:   top,
		rootDir:    rootDir,
		bus:        make(chan Event, 256),
		doneCh:     make(chan struct{}),
		lastByRole: map[string]string{},
		pending:    map[string]struct{}{},
		newID:      defaultRunID,
		telemetry:  nopTelemetry{},
		sink:       newDurableSink(store),
		steerWake:  make(chan struct{}, 1),
	}, nil
}

// Events returns a subscription channel for live TUI consumption. The channel
// is closed when the run finishes. Receivers must be prepared for non-blocking
// drops if they fall behind (bus is buffered; overflow drops to keep the run
// progressing — the on-disk store is the source of truth).
func (r *Runtime) Events() <-chan Event { return r.bus }

// SetIDGenerator overrides the run-id generator (tests).
func (r *Runtime) SetIDGenerator(fn func() string) { r.newID = fn }

// emit persists the event (best-effort, off the hot path via the durable
// sink) and fans it out to live subscribers. It never blocks the run: the
// durable submit is non-blocking (overflow is counted, not waited on), and
// the live send is non-blocking. This is the R1 invariant: emitting an event
// — which happens per streamed token — must not stall the agent's reader.
func (r *Runtime) emit(evt Event) {
	if r.runID != "" && evt.RunID == "" {
		evt.RunID = r.runID
	}
	if r.sink != nil {
		r.sink.submit(evt)
	} else if r.store != nil {
		_ = r.store.Append(evt)
	}
	r.emitLive(evt)
}

// emitLive fans an event out to live subscribers (bus + Subscribe channels)
// WITHOUT persisting it. Used for high-frequency in-flight updates (live token
// stats) that must reach the TUI but should not bloat the durable event log —
// the turn-end EventAgentStats is the persisted record.
func (r *Runtime) emitLive(evt Event) {
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	if r.closed.Load() {
		return
	}
	select {
	case r.bus <- evt:
	default:
	}
	r.fanout(evt)
}

// RecordAgentSteeringDrained publishes a LIVE-ONLY EventAgentSteeringDrained
// notification when a role agent weaves mid-turn steering into its history.
// It goes exclusively through emitLive (never r.emit / the durable store), so
// replay and run_snapshot.go never see or replay a consumption event.
func (r *Runtime) RecordAgentSteeringDrained(h *AgentHandle, text string) {
	if r == nil || h == nil || text == "" {
		return
	}
	evt := Event{
		Type:    EventAgentSteeringDrained,
		AgentID: h.ID,
		Role:    h.Role,
		Payload: map[string]any{"text": text},
	}
	if r.runID != "" {
		evt.RunID = r.runID
	}
	r.emitLive(evt)
}

// fanout delivers a copy of the event to every Subscribe() consumer without
// blocking the run; slow consumers drop (the on-disk store is the source of
// truth). Callers other than emit do not need the lock.
func (r *Runtime) fanout(evt Event) {
	r.subMu.Lock()
	defer r.subMu.Unlock()
	for _, ch := range r.subs {
		select {
		case ch <- evt:
		default:
		}
	}
}

// Subscribe returns a fresh channel receiving every emitted event for the
// remainder of this run. Used by the TUI panel forwarder; the command's chat
// forwarder continues to use Events() (the legacy single bus). Closing the
// runtime's bus at run end does not close subscriber channels — consumers
// should also select on Done().
func (r *Runtime) Subscribe() <-chan Event {
	ch := make(chan Event, 64)
	r.subMu.Lock()
	r.subs = append(r.subs, ch)
	r.subMu.Unlock()
	return ch
}

// closeBus seals the event bus at run end.
func (r *Runtime) closeBus() {
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	if r.closed.Swap(true) {
		return
	}
	close(r.bus)
}

// Run drives the configured topology against the objective: pipeline runs
// the managed roles as ordered stages, hub drives the orchestrator role in a
// persistent conversation loop (falling back to fanout when no orchestrator
// role is configured), and fanout runs every managed role in parallel.
func (r *Runtime) Run(ctx context.Context, objective string) error {
	// Guarantee teardown on EVERY exit path (normal, early return, or panic
	// unwind). LIFO runs in this order: cancel cleanup (registered below) ->
	// closeBus -> Stop (drain sink) -> closeDone last, so <-Done() implies bus
	// closed and sink drained. closeBus/Stop/closeDone are all idempotent.
	defer r.closeDone()
	defer r.Stop()
	defer r.closeBus()

	if err := ctx.Err(); err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	r.cancelMu.Lock()
	r.cancel = cancel
	r.runCtx = runCtx
	r.cancelMu.Unlock()
	defer func() {
		cancel()
		r.cancelMu.Lock()
		r.cancel = nil
		r.runCtx = nil
		r.cancelMu.Unlock()
	}()

	r.runID = r.newID()
	r.objective = objective
	if r.store == nil {
		// Still set runID on emitted events (handled in emit).
	}

	// Persist provenance and the resolved execution snapshot synchronously
	// before any provider/model execution begins. A persistence failure aborts
	// startup cleanly without launching unrecoverable agents.
	if err := r.persistRunStarted(Event{
		Type:    EventRunStarted,
		Payload: r.runStartedPayload(objective),
	}); err != nil {
		reason := "persist run_started failed: " + err.Error()
		r.closeBus()
		r.finalizeGoal(false, reason)
		r.Stop()
		r.closeDone()
		return fmt.Errorf("orchestrator: %s", reason)
	}
	r.telemetry.Track(TelemetryRunStarted, map[string]any{
		"topology": string(r.topology),
		"roles":    len(r.cfg.Roles),
		"goal":     r.GoalBound(),
	})

	var err error
	switch r.topology {
	case TopologyPipeline:
		err = r.runPipeline(runCtx, objective)
	case TopologyHub:
		// Hub without DelegateTool behaves like fanout over the non-orchestrator
		// roles; the orchestrator role (if any) runs first to "plan".
		err = r.runHub(runCtx, objective)
	default:
		err = r.runFanout(runCtx, objective)
	}

	cancelled := errors.Is(runCtx.Err(), context.Canceled) || errors.Is(err, context.Canceled)
	if cancelled {
		r.drainPendingAfterCancel(cancelDrainGraceTimeout)
	}
	r.emit(Event{Type: EventRunFinished, Payload: map[string]any{"ok": err == nil && !cancelled, "cancelled": cancelled}})
	r.telemetry.Track(TelemetryRunFinished, map[string]any{"ok": err == nil && !cancelled, "cancelled": cancelled})
	r.finalizeGoal(err == nil && !cancelled, runFinishReason(err))
	r.closeBus()
	// Drain the durable sink so the on-disk event log is complete (including
	// the run_finished event) before callers snapshot/replay/export it.
	r.Stop()
	r.closeDone()
	return err
}

func runFinishReason(err error) string {
	if errors.Is(err, context.Canceled) {
		return "cancelled by user"
	}
	if err != nil {
		return "run failed: " + err.Error()
	}
	return "all agents finished"
}

// coordinatorRole returns the canonical request-receiving role for hub runs.
func (r *Runtime) coordinatorRole() string {
	if r.topology != TopologyHub {
		return "orchestrator"
	}
	return config.ResolveEntryRole(r.cfg, r.cfg.Roles)
}

// managedRoles returns the configured roles that should actually run as
// sub-agents (everything except the coordinator role), in deterministic
// (sorted) order so pipeline stages and fanout acquisition are reproducible
// across runs (Go map iteration order is random).
func (r *Runtime) managedRoles() []string {
	coord := r.coordinatorRole()
	var roles []string
	for name := range r.cfg.Roles {
		canon := config.CanonicalOrchestratorRoleName(name)
		if canon == coord || canon == "orchestrator" {
			continue
		}
		roles = append(roles, canon)
	}
	sort.Strings(roles)
	return roles
}

// runFanout acquires one agent per managed role and drives a single turn in
// parallel, honouring pool caps (Acquire blocks/queues under contention).
func (r *Runtime) runFanout(ctx context.Context, objective string) error {
	roles := r.managedRoles()
	if len(roles) == 0 {
		return errors.New("orchestrator: no managed roles configured (add roles other than \"orchestrator\")")
	}
	var wg sync.WaitGroup
	var firstErr atomic.Pointer[error]
	for _, role := range roles {
		wg.Add(1)
		go func(role string) {
			defer wg.Done()
			if err := r.runFanoutRole(ctx, role, objective); err != nil {
				e := err
				firstErr.CompareAndSwap(nil, &e)
			}
		}(role)
	}
	wg.Wait()
	if p := firstErr.Load(); p != nil {
		return *p
	}
	return nil
}

// runFanoutRole runs one fanout worker with outer panic containment. h.Run
// panics are already converted to errors by RunTurn; this catches panics in
// worker bookkeeping (acquire/prompt/accrual/emit) so one bad branch never
// kills goa or deadlocks WaitGroup while still recording a failure result.
func (r *Runtime) runFanoutRole(ctx context.Context, role, objective string) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("orchestrator: fanout worker panic in role %s: %v\n%s", role, rec, debug.Stack())
			err = fmt.Errorf("fanout role %s worker panic: %v", role, rec)
		}
	}()
	return r.driveOne(ctx, role, objective)
}

// runPipeline runs managed roles sequentially in deterministic (sorted) role
// order, feeding each agent's output as context to the next stage.
func (r *Runtime) runPipeline(ctx context.Context, objective string) error {
	roles := r.managedRoles()
	if len(roles) == 0 {
		return errors.New("orchestrator: no managed roles configured")
	}
	carry := objective
	for _, role := range roles {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.driveOne(ctx, role, carry); err != nil {
			return err
		}
		// Feed this agent's last streamed message forward as context.
		carry = r.lastMessageFor(role) + "\n\n" + r.renderPrompt("pipeline_carry", map[string]any{
			"Objective": objective,
		})
	}
	return nil
}

// runHub drives the orchestrator role in a persistent conversation loop. The
// orchestrator may delegate to specialists, ask the user questions, or output a
// final answer; the loop continues until a final answer is produced. Falls
// back to fanout when no orchestrator role is configured.
func (r *Runtime) runHub(ctx context.Context, objective string) error {
	if _, ok := r.cfg.Roles[r.coordinatorRole()]; !ok {
		return r.runFanout(ctx, objective)
	}
	return r.runOrchestratorLoop(ctx, objective)
}

// runOrchestratorLoop runs the orchestrator role repeatedly, feeding specialist
// outputs and user answers back as new context until the orchestrator outputs
// a final answer. It is the user <-> orchestrator <-> sub-agent(s) conversation
// model.
