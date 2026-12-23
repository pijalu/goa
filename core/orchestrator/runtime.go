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
	// coalescer batches streamed thinking/message chunks per handle; nil-safe
	// (emit/recordChunk fall back to direct emission when nil).
	coalescer *streamCoalescer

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
	// pendingCompleted counts untracked async delegations and
	// resultsPromptCompleted records the pendingCompleted value last baked
	// into a synthesis prompt (both under pendingMu) so a plain-answer turn
	// never ends while newer specialist outputs have not been presented.
	pendingCompleted       uint64
	resultsPromptCompleted uint64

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

	subsMu sync.Mutex
	subs   []chan Event

	// Subscription replay baseline (guarded by subsMu alongside subs/fanout):
	// latest run_started while run active and one latest agent_started per
	// currently active AgentID, so SubscribeReplay can atomically prime late
	// subscribers without racing fanout (no gaps, no duplicates).
	subRunStarted  *Event
	subActiveStart []Event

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
	r := &Runtime{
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
	}
	r.coalescer = newStreamCoalescer(defaultCoalesceWindow, defaultCoalesceMaxBytes, r.emitDirect)
	return r, nil
}

// Events returns a subscription channel for live TUI consumption. The channel
// is closed when the run finishes. Receivers must be prepared for non-blocking
// drops if they fall behind (bus is buffered; overflow drops to keep the run
// progressing — the on-disk store is the source of truth).
func (r *Runtime) Events() <-chan Event { return r.bus }

// SetIDGenerator overrides the run-id generator (tests).
func (r *Runtime) SetIDGenerator(fn func() string) { r.newID = fn }

// emit persists a non-chunk event (best-effort, off the hot path via the
// durable sink) and fans it out to live subscribers after flushing any pending
// coalesced chunks for the event's handle. It never blocks the run: durable
// submit and live sends are non-blocking (the R1 invariant).
func (r *Runtime) emit(evt Event) {
	if r.coalescer == nil {
		r.emitDirect(evt)
		return
	}
	r.coalescer.beforeEvent(evt, r.emitDirect)
}

// recordChunk records a streamed thinking/message chunk into the coalescer
// (or emits directly when no coalescer is configured).
func (r *Runtime) recordChunk(evt Event) {
	if r.coalescer == nil {
		r.emitDirect(evt)
		return
	}
	r.coalescer.add(evt)
}

// emitDirect persists and live-fans an event immediately without re-entering
// the coalescer. Used as the coalescer's chunk sink and for pre-flushed events.
func (r *Runtime) emitDirect(evt Event) {
	if r.runID != "" && evt.RunID == "" {
		evt.RunID = r.runID
	}
	if r.sink != nil {
		r.sink.submit(evt)
	} else if r.store != nil {
		_ = r.store.Append(evt)
	}
	r.emitLiveDirect(evt)
}

// emitLive fans a non-chunk live-only event out to live subscribers (bus +
// Subscribe channels) WITHOUT persisting it, flushing pending coalesced
// chunks first so live-only updates never overtake earlier text. Used for
// high-frequency in-flight updates (live token stats, tool input deltas,
// steering consumption) that must not bloat the durable event log.
func (r *Runtime) emitLive(evt Event) {
	if r.coalescer == nil {
		r.emitLiveDirect(evt)
		return
	}
	r.coalescer.beforeLiveEvent(evt, r.emitLiveDirect)
}

// emitLiveDirect delivers a live-only event to the bus and subscribers without
// touching the coalescer (non-reentrant leaf helper).
func (r *Runtime) emitLiveDirect(evt Event) {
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

// stopCoalescer drains and joins the runtime's chunk coalescer (idempotent).
func (r *Runtime) stopCoalescer() {
	if r != nil && r.coalescer != nil {
		r.coalescer.stop()
	}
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
// truth). Holding subsMu across the non-blocking select guarantees a channel
// cannot be closed by Unsubscribe/closeBus mid-send.
func (r *Runtime) fanout(evt Event) {
	r.subsMu.Lock()
	defer r.subsMu.Unlock()
	r.recordSubBaselineLocked(evt)
	for _, ch := range r.subs {
		select {
		case ch <- evt:
		default:
		}
	}
}

func (r *Runtime) recordSubBaselineLocked(evt Event) {
	switch evt.Type {
	case EventRunStarted:
		e := evt
		r.subRunStarted = &e
		r.subActiveStart = nil
	case EventAgentStarted:
		r.upsertSubActiveStartLocked(evt)
	case EventAgentFinished:
		r.removeSubActiveStartLocked(evt.AgentID)
	case EventRunFinished:
		r.subRunStarted = nil
		r.subActiveStart = nil
	}
}

func (r *Runtime) upsertSubActiveStartLocked(evt Event) {
	for i := range r.subActiveStart {
		if r.subActiveStart[i].AgentID == evt.AgentID {
			r.subActiveStart[i] = evt
			return
		}
	}
	r.subActiveStart = append(r.subActiveStart, evt)
}

func (r *Runtime) removeSubActiveStartLocked(agentID string) {
	for i := 0; i < len(r.subActiveStart); i++ {
		if r.subActiveStart[i].AgentID == agentID {
			r.subActiveStart = append(r.subActiveStart[:i], r.subActiveStart[i+1:]...)
			return
		}
	}
}

func (r *Runtime) subBaselineEventsLocked() []Event {
	n := len(r.subActiveStart)
	if r.subRunStarted != nil {
		n++
	}
	if n == 0 {
		return nil
	}
	out := make([]Event, 0, n)
	if r.subRunStarted != nil {
		out = append(out, *r.subRunStarted)
	}
	return append(out, r.subActiveStart...)
}

// Subscribe returns a fresh channel receiving every emitted event until
// Unsubscribe is called or the run's bus closes. Callers should use Unsubscribe
// when they stop listening early, and handle channel closure (ok == false).
// After closeBus, Subscribe returns an already-closed channel that is never
// registered in r.subs.
func (r *Runtime) Subscribe() <-chan Event {
	ch := make(chan Event, 64)
	r.subsMu.Lock()
	if r.closed.Load() {
		close(ch)
	} else {
		r.subs = append(r.subs, ch)
	}
	r.subsMu.Unlock()
	return ch
}

// SubscribeReplay is like Subscribe, except the returned channel is atomically
// primed under subsMu with the current run's structural lifecycle baseline
// (latest run_started while the run is active, then one agent_started per
// currently active AgentID in start order) BEFORE the channel joins r.subs.
// View forwarders that subscribe after rt.Run already emitted run_started and
// agent_started still initialize tabs, rows, stream state and the steer prompt,
// and all later live fanout events arrive after baseline with no gaps or
// duplicates. Unsubscribe/closeBus close and remove it exactly like Subscribe.
func (r *Runtime) SubscribeReplay() <-chan Event {
	r.subsMu.Lock()
	defer r.subsMu.Unlock()
	if r.closed.Load() {
		ch := make(chan Event)
		close(ch)
		return ch
	}
	base := r.subBaselineEventsLocked()
	ch := make(chan Event, 64+len(base))
	for _, evt := range base {
		ch <- evt
	}
	r.subs = append(r.subs, ch)
	return ch
}

// Unsubscribe removes ch from r.subs and closes it. It is idempotent and safe
// to call with nil, an unknown/already-unsubscribed channel, or after closeBus.
// Removal and close happen under subsMu while fanout holds subsMu for its
// non-blocking sends, so send-on-closed-channel is impossible.
func (r *Runtime) Unsubscribe(ch <-chan Event) {
	if r == nil || ch == nil {
		return
	}
	r.subsMu.Lock()
	defer r.subsMu.Unlock()
	for i, sub := range r.subs {
		if sub == ch {
			copy(r.subs[i:], r.subs[i+1:])
			r.subs[len(r.subs)-1] = nil
			r.subs = r.subs[:len(r.subs)-1]
			close(sub)
			return
		}
	}
}

// SubscriberCount returns the number of currently registered subscribers.
func (r *Runtime) SubscriberCount() int {
	if r == nil {
		return 0
	}
	r.subsMu.Lock()
	defer r.subsMu.Unlock()
	return len(r.subs)
}

// closeBus seals the event bus at run end. After the final fanout (serialized
// with emitLiveDirect via emitMu) it closes and removes all remaining Subscribe
// channels under subsMu, leaving r.subs empty. Idempotent.
func (r *Runtime) closeBus() {
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	if r.closed.Swap(true) {
		return
	}
	close(r.bus)
	r.subsMu.Lock()
	for _, sub := range r.subs {
		close(sub)
	}
	clear(r.subs)
	r.subs = nil
	r.subsMu.Unlock()
}

// Run drives the configured topology against the objective: pipeline runs
// the managed roles as ordered stages, hub drives the orchestrator role in a
// persistent conversation loop (falling back to fanout when no orchestrator
// role is configured), and fanout runs every managed role in parallel.
func (r *Runtime) Run(ctx context.Context, objective string) error {
	// Guarantee teardown on EVERY exit path (normal, early return, or panic
	// unwind). LIFO runs in this order: cancel cleanup (registered below) ->
	// stopCoalescer (flush pending chunks) -> closeBus (close bus + subs) ->
	// Stop (drain sink + close store) -> closeDone last, so <-Done() implies
	// bus/subs closed and sink drained. All are idempotent.
	defer r.closeDone()
	defer r.Stop()
	defer r.closeBus()
	defer r.stopCoalescer()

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
	// Flush and stop the coalescer so every buffered chunk reaches bus/subs and
	// the durable sink before run_finished and before closeBus/Stop.
	r.stopCoalescer()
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
