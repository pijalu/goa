// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/pijalu/goa/internal"
)

// MaxObjectiveLength caps a goal objective at CREATION time, in characters
// (runes) — not bytes: a pasted TUI transcript is heavy on 3-byte
// box-drawing runes, and a byte-based cap trips at a third of the visible
// length while the error message says "characters".
//
// The cap is enforced only at the entry points where a user or model
// AUTHORS an objective (/goal:new, the goal tool's create, queue
// append/prepend, headless start) — NEVER on internal transitions
// (resume, queue promotion, auto-unblock requeue). Enforcing it on stored
// goals dead-ended them: the queue insert path once skipped validation, so
// an oversized objective enqueued fine and /goal:resume then refused to
// restart it. There must never be a stored goal that is "too big" to run.
const MaxObjectiveLength = 4000

// MaxHandoverLength caps the inline handover continuity note (free text,
// untrusted data) stored directly in goal state and queue JSON. When a
// HandoffStore is wired (production default), notes longer than this are
// written verbatim to a handover Markdown file and replaced inline by a
// compact file-path reference; without a store, they are rejected at create
// or enqueue time so inline handover text never silently truncates.
const MaxHandoverLength = 4096

// ValidateObjective rejects an over-long objective at creation time. The
// error tells the author what to do instead: put the long-form content in
// a markdown document and point the objective at it, keeping the goal
// itself a short, durable statement of intent.
func ValidateObjective(objective string) error {
	if n := utf8.RuneCountInString(objective); n > MaxObjectiveLength {
		return fmt.Errorf("goal objective cannot exceed %d characters (got %d) — write the full content to a markdown file and point the objective at it (e.g. 'Read plans/spec.md and implement it')", MaxObjectiveLength, n)
	}
	return nil
}

func generateGoalID() string {
	return internal.PrefixedHexID("goal", 8)
}

// EventPublisher emits goal state changes to consumers such as the TUI.
type EventPublisher interface {
	Publish(snapshot *GoalSnapshot, change *GoalChange)
}

// GoalMode is the single durable owner of the current goal.
//
// Concurrency: state is read by command goroutines (status/pause/resume) and
// mutated by the background GoalDriver goroutine (IncrementTurn,
// RecordTokenUsage, PauseActiveGoal, …). mu guards every access to m.state
// (and the namePool reference). Exported lifecycle methods take the lock for
// their whole body; the unexported helpers they call (persistState, toSnapshot,
// applyStatus, …) assume the lock is already held and never re-acquire it, so
// there is no re-entrant deadlock.
type GoalMode struct {
	mu         sync.RWMutex
	state      *goalStage
	store      EventStore
	telemetry  Telemetry
	publisher  EventPublisher
	reminderFn ReminderFunc
	namePool   NamePool
	// handoffStore, when non-nil, persists oversized handover notes to files
	// so CreateGoal never rejects them for exceeding MaxHandoverLength.
	handoffStore HandoffStore
	doneGate     DoneGateMode
	// verifier runs recorded verify commands at completion time (nil =
	// command verification unavailable). verifyCommandsEnabled gates it.
	verifier              CommandVerifier
	verifyCommandsEnabled bool
	// judge independently audits confirmed completions (nil = no judge).
	judge GoalJudge
	// maxVerifyFailures caps the consecutive machine-verification failure
	// streak before the goal is auto-blocked; <= 0 means no cap.
	maxVerifyFailures int
	// defaultTurnBudget, when > 0, gives every newly created goal a hard
	// turn ceiling unless one is set explicitly later.
	defaultTurnBudget  int
	sessionTurnBudget  int
	teamBudgetFn       func(teamName string) int
	completionReviewFn CompletionReviewFunc
	// stateObserver is invoked synchronously AFTER the deferred
	// m.mu.Unlock() of lifecycle methods that can create/replace/clear the
	// goal record. Guarded by stateObsMu; never called while holding m.mu.
	stateObsMu    sync.RWMutex
	stateObserver func()
}

// NamePool returns the set of friendly names already in use, so newly created
// goals can pick a unique alias. It is optional; when nil, only the active
// goal's own name (if any) is considered taken.
type NamePool interface {
	UsedNames() map[string]bool
}

// NewGoalMode creates a goal mode engine bound to the given dependencies.
func NewGoalMode(store EventStore, publisher EventPublisher, telemetry Telemetry, reminderFn ReminderFunc) *GoalMode {
	if telemetry == nil {
		telemetry = noopTelemetry{}
	}
	if publisher == nil {
		publisher = noopPublisher{}
	}
	return &GoalMode{
		store:                 store,
		publisher:             publisher,
		telemetry:             telemetry,
		reminderFn:            reminderFn,
		doneGate:              DefaultDoneGate,
		verifyCommandsEnabled: true,
		maxVerifyFailures:     DefaultMaxVerifyFailures,
	}
}

// SetNamePool wires a source of already-used friendly names (typically the
// goal queue) so CreateGoal can generate a collision-free alias.
func (m *GoalMode) SetNamePool(pool NamePool) { m.namePool = pool }

// SetStateObserver registers a callback invoked synchronously after public
// lifecycle methods that can create, replace, or clear the goal record finish
// mutating state and release m.mu (never while m.mu is held). Running outside
// m.mu lets the callback call GetGoal/GetActiveGoal and TeamManager overlay
// methods without self-deadlocking or inverting the lock order
// team.Manager.mu -> GoalMode.mu. Passing nil clears the observer.
func (m *GoalMode) SetStateObserver(fn func()) {
	m.stateObsMu.Lock()
	m.stateObserver = fn
	m.stateObsMu.Unlock()
}

// notifyStateObserver runs the registered observer outside m.mu. Callers
// holding m.mu must register `defer m.notifyStateObserver()` BEFORE
// `defer m.mu.Unlock()` so LIFO defer order unlocks m.mu first.
func (m *GoalMode) notifyStateObserver() {
	m.stateObsMu.RLock()
	fn := m.stateObserver
	m.stateObsMu.RUnlock()
	if fn != nil {
		fn()
	}
}

// SetHandoffStore wires durable offloading for oversized handover notes
// (typically <project>/.goa/goals/handoffs via FileHandoffStore). Set nil to
// restore strict inline-only cap validation.
func (m *GoalMode) SetHandoffStore(store HandoffStore) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.handoffStore = store
}

// SetDoneGate configures how strictly model-initiated completion is checked
// before the goal may close (see DoneGateMode). It only affects future
// RequestComplete calls.
func (m *GoalMode) SetDoneGate(gate DoneGateMode) { m.doneGate = gate }

// SetVerifier wires the command executor used for machine verification of
// recorded verify commands. enabled=false disables command verification
// without removing the executor.
func (m *GoalMode) SetVerifier(v CommandVerifier, enabled bool) {
	m.verifier = v
	m.verifyCommandsEnabled = enabled
}

// verifyTimeoutSetter is implemented by verifiers whose execution bound can be
// updated live (goals.verify_timeout via /config:set). Optional: verifiers
// without the method keep their startup bound.
type verifyTimeoutSetter interface {
	SetVerifyTimeout(d time.Duration)
}

// SetVerifyTimeout pushes an updated verify-command bound into the wired
// verifier. No-op when no verifier is wired or it does not support live
// updates. The verifier applies its own default/clamp policy.
func (m *GoalMode) SetVerifyTimeout(d time.Duration) {
	if s, ok := m.verifier.(verifyTimeoutSetter); ok {
		s.SetVerifyTimeout(d)
	}
}

// SetJudge wires the independent completion judge (nil disables judging).
func (m *GoalMode) SetJudge(j GoalJudge) { m.judge = j }

// SetMaxVerifyFailures sets the consecutive-failure cap at which the failure
// message stops asking for another retry and demands a different approach. It
// never blocks the goal: a failing verification stays the model's to fix.
// Values <= 0 disable escalation.
func (m *GoalMode) SetMaxVerifyFailures(n int) { m.maxVerifyFailures = n }

// SetDefaultTurnBudget gives newly created goals a hard turn ceiling when
// n > 0; 0 means no implicit budget.
func (m *GoalMode) SetDefaultTurnBudget(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.defaultTurnBudget = n
}

// CreateGoal creates a new active goal.
func (m *GoalMode) CreateGoal(input CreateGoalInput, actor GoalActor) (GoalSnapshot, error) {
	// Resolve any bound-team budget before taking m.mu: teamBudgetFn may acquire
	// team.Manager.mu, and lock order is always team.Manager.mu -> GoalMode.mu.
	teamBudget := m.teamBudgetFor(strings.TrimSpace(input.Team))
	m.mu.Lock()
	defer m.notifyStateObserver()
	defer m.mu.Unlock()
	objective := strings.TrimSpace(input.Objective)
	if objective == "" {
		return GoalSnapshot{}, errors.New("goal objective cannot be empty")
	}
	// Deliberately NO length validation here: CreateGoal serves both the
	// creation entry points (which validate BEFORE calling, surfacing the
	// reject+hint to the author) and the internal transitions (resume,
	// queue promotion, auto-unblock). Validating length here dead-ends any
	// stored goal that predates or bypasses entry validation.

	if m.state != nil {
		if !input.Replace {
			return GoalSnapshot{}, errors.New("a goal already exists; use replace to start a new one")
		}
		// Atomic replace: journal the clear for audit, but do not publish an
		// intermediate nil-snapshot event — subscribers treat a standalone clear
		// as goal termination (e.g. auto-promoting the queue) and would race the
		// replacement snapshot emitted by persistState below.
		m.clearInternal(GoalActorSystem, emitOption{Emit: false, Track: true})
	}

	completionCriterion := normalizeCompletionCriterion(input.CompletionCriterion)
	verifyCommand := NormalizeOptionalText(input.VerifyCommand)
	handoff, err := NormalizeHandoffWithStore(input.Handoff, m.handoffStore)
	if err != nil {
		return GoalSnapshot{}, err
	}
	// Kind sanitize: only the runtime actor (framework transitions such as
	// the auto-unblock spawn) may classify a goal. Model/user authors cannot
	// mark their goals "unblock" — the marker gates whether a blocked goal
	// may spawn a successor investigation, and that gate must not be
	// model-settable.
	kind := GoalKindStandard
	if actor == GoalActorRuntime {
		kind = input.Kind
		if kind != GoalKindUnblock {
			kind = GoalKindStandard
		}
	}
	now := time.Now()
	nowMs := now.UnixMilli()
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = internal.FriendlyNameUnique(m.queuedGoalNames())
	}
	budgetLimits := GoalBudgetLimits{}
	if budget := m.resolveNewGoalTurnBudgetLocked(strings.TrimSpace(input.Team), teamBudget); budget > 0 {
		budgetLimits.TurnBudget = &budget
	}
	state := &goalStage{
		goalID:              generateGoalID(),
		name:                name,
		managedBy:           input.ManagedBy,
		kind:                kind,
		objective:           objective,
		completionCriterion: completionCriterion,
		verifyCommand:       verifyCommand,
		verifyTimeoutMs:     normalizeVerifyTimeoutMs(input.VerifyTimeoutMs),
		freshContext:        input.FreshContext,
		team:                input.Team,
		handoff:             handoff,
		status:              GoalActive,
		turnsUsed:           0,
		tokensUsed:          0,
		wallClockMs:         0,
		wallClockResumedAt:  &nowMs,
		updatedAt:           now,
		budgetLimits:        budgetLimits,
	}

	m.persistState(state, persistOptions{})
	m.appendGoalUpdateRecord(GoalEventRecord{
		Type:                GoalEventCreate,
		Timestamp:           now,
		GoalID:              &state.goalID,
		Name:                &state.name,
		ManagedBy:           &state.managedBy,
		Objective:           &state.objective,
		CompletionCriterion: state.completionCriterion,
		VerifyCommand:       state.verifyCommand,
		Handoff:             state.handoff,
		FreshContext:        &state.freshContext,
		Team:                &state.team,
		Kind:                &state.kind,
	})
	m.telemetry.Track(TelemetryGoalCreated, map[string]any{
		"actor":   string(actor),
		"replace": input.Replace,
	})
	return m.toSnapshot(state), nil
}

// PauseGoal pauses an active goal.
func (m *GoalMode) PauseGoal(input GoalReasonInput, actor GoalActor) (GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.requireState()
	if err != nil {
		return GoalSnapshot{}, err
	}
	if state.status == GoalPaused {
		return m.toSnapshot(state), nil
	}
	if state.status != GoalActive {
		return GoalSnapshot{}, fmt.Errorf("cannot pause a goal in status %q", state.status)
	}
	return m.pauseGoalLocked(state, input, actor), nil
}

// pauseGoalLocked applies the active → paused transition; caller holds m.mu and
// guarantees state.status == GoalActive.
func (m *GoalMode) pauseGoalLocked(state *goalStage, input GoalReasonInput, actor GoalActor) GoalSnapshot {
	m.applyStatus(state, GoalPaused)
	state.terminalReason = input.Reason
	state.terminalExpectation = input.Expectation
	m.persistState(state, persistOptions{Change: &GoalChange{
		Kind:        GoalChangeLifecycle,
		Status:      ptrStatus(GoalPaused),
		Reason:      input.Reason,
		Expectation: input.Expectation,
		Actor:       &actor,
	}})
	m.appendStatusUpdate(state, actor, input)
	return m.toSnapshot(state)
}

// PauseActiveGoal parks an active goal without throwing if it already stopped.
func (m *GoalMode) PauseActiveGoal(input GoalReasonInput, actor GoalActor) (*GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.state
	if state == nil || state.status != GoalActive {
		return nil, nil
	}
	snap := m.pauseGoalLocked(state, input, actor)
	return &snap, nil
}

// ResumeGoal resumes a paused or blocked goal.
func (m *GoalMode) ResumeGoal(input GoalReasonInput, actor GoalActor) (GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.requireState()
	if err != nil {
		return GoalSnapshot{}, err
	}
	if state.status == GoalActive {
		return m.toSnapshot(state), nil
	}
	if state.status != GoalPaused && state.status != GoalBlocked {
		return GoalSnapshot{}, fmt.Errorf("cannot resume a goal in status %q", state.status)
	}
	return m.resumeGoalLocked(state, input, actor), nil
}

// resumeGoalLocked applies the paused/blocked → active transition; caller holds
// m.mu and guarantees the state is resumable.
func (m *GoalMode) resumeGoalLocked(state *goalStage, input GoalReasonInput, actor GoalActor) GoalSnapshot {
	state.terminalReason = nil
	state.terminalExpectation = nil
	m.applyStatus(state, GoalActive)
	m.persistState(state, persistOptions{Change: &GoalChange{
		Kind:   GoalChangeLifecycle,
		Status: ptrStatus(GoalActive),
		Reason: input.Reason,
		Actor:  &actor,
	}})
	m.appendStatusUpdate(state, actor, input)
	return m.toSnapshot(state)
}

// CancelGoal discards the current goal entirely.
func (m *GoalMode) CancelGoal(actor GoalActor) (GoalSnapshot, error) {
	m.mu.Lock()
	defer m.notifyStateObserver()
	defer m.mu.Unlock()
	return m.cancelGoalLocked(actor)
}

// cancelGoalLocked discards the current goal; caller must hold m.mu.
func (m *GoalMode) cancelGoalLocked(actor GoalActor) (GoalSnapshot, error) {
	state, err := m.requireState()
	if err != nil {
		return GoalSnapshot{}, err
	}
	snapshot := m.toSnapshot(state)
	// The clear event carries a GoalChangeClear with the cancelling actor so
	// consumers can apply the successor policy: a user/model cancel promotes
	// the queued successor PAUSED (never auto-started), while runtime
	// framework transitions (postpone, unblock, orchestrator cleanup) keep
	// draining the queue. A completion clear emits no change at all.
	m.clearInternal(actor, emitOption{Emit: true, Track: true, Change: &GoalChange{
		Kind:  GoalChangeClear,
		Actor: &actor,
	}})
	if actor == GoalActorUser && m.reminderFn != nil {
		m.reminderFn(BuildCancellationReminder())
	}
	return snapshot, nil
}

// ClearForQueuePark clears the active goal after postpone parked it at the back
// of an otherwise-empty queue. It writes the durable goal.clear record and runs
// state observers like CancelGoal, but marks ParkQueue on the clear event so the
// host leaves the queue parked rather than immediately re-promoting the goal
// that was just appended to it.
func (m *GoalMode) ClearForQueuePark(actor GoalActor) (GoalSnapshot, error) {
	m.mu.Lock()
	defer m.notifyStateObserver()
	defer m.mu.Unlock()
	state, err := m.requireState()
	if err != nil {
		return GoalSnapshot{}, err
	}
	snapshot := m.toSnapshot(state)
	m.clearInternal(actor, emitOption{Emit: true, Track: true, Change: &GoalChange{
		Kind:      GoalChangeClear,
		Actor:     &actor,
		ParkQueue: true,
	}})
	return snapshot, nil
}

// CancelGoalByID discards the current goal only if its ID matches the given
// ID. It returns ErrNoGoal if there is no current goal and ErrGoalIDMismatch if
// the IDs differ (both with their legacy error text preserved).
func (m *GoalMode) CancelGoalByID(goalID string, actor GoalActor) (GoalSnapshot, error) {
	m.mu.Lock()
	defer m.notifyStateObserver()
	defer m.mu.Unlock()
	state, err := m.requireState()
	if err != nil {
		return GoalSnapshot{}, err
	}
	if state.goalID != goalID {
		return GoalSnapshot{}, ErrGoalIDMismatch
	}
	return m.cancelGoalLocked(actor)
}

// RecordTokenUsageByID accrues token usage only when the current goal matches
// goalID and is active. Inactive, paused, cleared, or mismatched goals and
// non-positive deltas return (nil, nil) without error.
func (m *GoalMode) RecordTokenUsageByID(goalID string, delta int) (*GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state == nil || m.state.goalID != goalID || m.state.status != GoalActive || delta <= 0 {
		return nil, nil
	}
	return m.recordTokenUsageLocked(m.state, delta), nil
}

// PauseGoalByID pauses the current goal only if it matches goalID. An already
// paused goal returns its snapshot unchanged (preserving the original external
// pause reason and actor). Missing or mismatched goals and non-pausable statuses
// (other than GoalPaused) return (nil, nil).
func (m *GoalMode) PauseGoalByID(goalID string, input GoalReasonInput, actor GoalActor) (*GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.state
	if state == nil || state.goalID != goalID {
		return nil, nil
	}
	if state.status == GoalPaused {
		snap := m.toSnapshot(state)
		return &snap, nil
	}
	if state.status != GoalActive {
		return nil, nil
	}
	snap := m.pauseGoalLocked(state, input, actor)
	return &snap, nil
}

// MarkCompleteByID completes and clears the current goal only if it matches
// goalID and is active. Any other state returns (nil, nil).
func (m *GoalMode) MarkCompleteByID(goalID string, input GoalReasonInput, actor GoalActor) (*GoalSnapshot, error) {
	m.mu.Lock()
	defer m.notifyStateObserver()
	defer m.mu.Unlock()
	if m.state == nil || m.state.goalID != goalID || m.state.status != GoalActive {
		return nil, nil
	}
	return m.markCompleteLocked(input, actor)
}

// ResumeGoalByID resumes the current goal only if it matches goalID and is
// currently paused. An already active matching goal returns its snapshot
// (idempotent). Missing, mismatched, or non-paused/non-active states (e.g.
// GoalBlocked) return (nil, nil).
func (m *GoalMode) ResumeGoalByID(goalID string, input GoalReasonInput, actor GoalActor) (*GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.state
	if state == nil || state.goalID != goalID {
		return nil, nil
	}
	if state.status == GoalActive {
		snap := m.toSnapshot(state)
		return &snap, nil
	}
	if state.status != GoalPaused {
		return nil, nil
	}
	snap := m.resumeGoalLocked(state, input, actor)
	return &snap, nil
}

// MarkBlocked marks the goal blocked.
func (m *GoalMode) MarkBlocked(input GoalReasonInput, actor GoalActor) (*GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.markBlockedLocked(input, actor)
}

// markBlockedLocked blocks the active goal; caller must hold m.mu.
func (m *GoalMode) markBlockedLocked(input GoalReasonInput, actor GoalActor) (*GoalSnapshot, error) {
	state := m.state
	if state == nil || state.status != GoalActive {
		return nil, nil
	}
	m.applyStatus(state, GoalBlocked)
	state.terminalReason = input.Reason
	state.terminalExpectation = input.Expectation
	m.persistState(state, persistOptions{Change: &GoalChange{
		Kind:        GoalChangeLifecycle,
		Status:      ptrStatus(GoalBlocked),
		Reason:      input.Reason,
		Expectation: input.Expectation,
		Actor:       &actor,
	}})
	m.appendStatusUpdate(state, actor, input)
	snap := m.toSnapshot(state)
	return &snap, nil
}

// MarkComplete announces completion and clears the record. It performs no
// done-gate check: callers that want the gate (the model-facing tool) must
// use RequestComplete instead.
func (m *GoalMode) MarkComplete(input GoalReasonInput, actor GoalActor) (*GoalSnapshot, error) {
	m.mu.Lock()
	defer m.notifyStateObserver()
	defer m.mu.Unlock()
	return m.markCompleteLocked(input, actor)
}

// markCompleteLocked completes and clears the active goal; caller holds m.mu.
func (m *GoalMode) markCompleteLocked(input GoalReasonInput, actor GoalActor) (*GoalSnapshot, error) {
	state := m.state
	if state == nil || state.status != GoalActive {
		return nil, nil
	}
	m.applyStatus(state, GoalDone)
	state.terminalReason = input.Reason
	snapshot := m.toSnapshot(state)
	m.appendStatusUpdate(state, actor, input)
	m.emitGoalUpdated(&snapshot, &GoalChange{
		Kind:   GoalChangeCompletion,
		Status: ptrStatus(GoalDone),
		Reason: input.Reason,
		Stats:  m.statsOf(state),
		Actor:  &actor,
	})
	m.clearInternal(actor, emitOption{Emit: true, Track: false})
	return &snapshot, nil
}

// PauseOnInterrupt parks an active goal when its live turn is aborted.
func (m *GoalMode) PauseOnInterrupt(reason string) (*GoalSnapshot, error) {
	return m.PauseActiveGoal(GoalReasonInput{Reason: &reason}, GoalActorUser)
}

// CleanupExpired clears the active goal if it is in a terminal state and has
// not been updated for at least retentionDays. A retentionDays value of 0 or
// negative means "keep forever".
func (m *GoalMode) CleanupExpired(retentionDays int) error {
	m.mu.Lock()
	defer m.notifyStateObserver()
	defer m.mu.Unlock()
	if retentionDays <= 0 {
		return nil
	}
	state := m.state
	if state == nil || state.status == GoalActive {
		return nil
	}
	cutoff := time.Now().AddDate(0, 0, -retentionDays)
	if state.updatedAt.Before(cutoff) {
		m.clearInternal(GoalActorRuntime, emitOption{Emit: true, Track: true})
	}
	return nil
}

// AddGoalTodo appends a task to the current goal's managed todo list and
// persists it. The list is surfaced to the model each turn so a multi-step
// goal self-tracks. Returns the created item.
func (m *GoalMode) AddGoalTodo(title string, actor GoalActor) (GoalTodoItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.requireState()
	if err != nil {
		return GoalTodoItem{}, err
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return GoalTodoItem{}, errors.New("todo title cannot be empty")
	}
	item := GoalTodoItem{ID: nextTodoID(state.todos), Title: title, Status: TodoPending}
	state.todos = append(state.todos, item)
	m.persistTodosLocked(state, actor)
	return item, nil
}

// UpdateGoalTodo sets the status of an existing todo item (pending |
// in_progress | done) and persists the list.
func (m *GoalMode) UpdateGoalTodo(id, status string, actor GoalActor) (GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.requireState()
	if err != nil {
		return GoalSnapshot{}, err
	}
	normalized := normalizeTodoStatus(status)
	for i := range state.todos {
		if state.todos[i].ID == id {
			state.todos[i].Status = normalized
			m.persistTodosLocked(state, actor)
			return m.toSnapshot(state), nil
		}
	}
	return GoalSnapshot{}, fmt.Errorf("todo %q not found", id)
}

// RenameGoalTodo changes the title of an existing todo item and persists
// the list (/todo:edit). IDs and statuses are untouched.
func (m *GoalMode) RenameGoalTodo(id, title string, actor GoalActor) (GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.requireState()
	if err != nil {
		return GoalSnapshot{}, err
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return GoalSnapshot{}, errors.New("todo title cannot be empty")
	}
	for i := range state.todos {
		if state.todos[i].ID == id {
			state.todos[i].Title = title
			m.persistTodosLocked(state, actor)
			return m.toSnapshot(state), nil
		}
	}
	return GoalSnapshot{}, fmt.Errorf("todo %q not found", id)
}

// RemoveGoalTodo deletes a todo item and persists the list (/todo:delete).
// Surviving items keep their IDs (IDs are never reused within a goal).
func (m *GoalMode) RemoveGoalTodo(id string, actor GoalActor) (GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.requireState()
	if err != nil {
		return GoalSnapshot{}, err
	}
	for i := range state.todos {
		if state.todos[i].ID == id {
			state.todos = append(state.todos[:i], state.todos[i+1:]...)
			m.persistTodosLocked(state, actor)
			return m.toSnapshot(state), nil
		}
	}
	return GoalSnapshot{}, fmt.Errorf("todo %q not found", id)
}

// persistTodosLocked records the todo list to the event log and publishes a
// state update. Caller must hold the lock. The publish is deliberate (not
// Silent): the footer renders ⬩ pending-todo markers from goal snapshots, so
// every todo mutation must refresh the status line (Issue 4). The
// update carries no Change, so no chat marker is emitted — only the bubble
// and footer observe it.
func (m *GoalMode) persistTodosLocked(state *goalStage, actor GoalActor) {
	m.persistState(state, persistOptions{})
	a := string(actor)
	m.appendGoalUpdateRecord(GoalEventRecord{
		Type:      GoalEventUpdate,
		Timestamp: time.Now(),
		Todos:     append([]GoalTodoItem(nil), state.todos...),
		Actor:     &a,
	})
}

// RunVerifyCommand executes the current goal's recorded verify command on
// demand (the /goal:verify audit surface). It returns the command output and
// whether it passed. The execution runs without holding the mode lock.
func (m *GoalMode) RunVerifyCommand(ctx context.Context) (string, bool, error) {
	m.mu.RLock()
	state := m.state
	verifier := m.verifier
	enabled := m.verifyCommandsEnabled
	var command *string
	var boundMs int64
	if state != nil {
		command = state.verifyCommand
		if state.verifyTimeoutMs != nil {
			boundMs = *state.verifyTimeoutMs
		}
	}
	m.mu.RUnlock()

	if state == nil {
		return "", false, errors.New("no current goal")
	}
	if command == nil {
		return "", false, errors.New("no verify command recorded for this goal")
	}
	if verifier == nil || !enabled {
		return "", false, errors.New("command verification is disabled")
	}
	outcome := m.verifyWithBound(ctx, *command, boundMs)
	return outcome.Output, outcome.OK, nil
}

// EventLog returns the raw goal event records from the store (the
// /goal:log audit surface). Returns nil when no store is wired.
func (m *GoalMode) EventLog() ([]GoalEventRecord, error) {
	if m.store == nil {
		return nil, nil
	}
	return m.store.Replay()
}

// TrackStall records a stall-watchdog challenge for telemetry. It takes the
// read lock only to resolve the goal name and never mutates state (the
// watchdog state itself lives in GoalDriver).
func (m *GoalMode) TrackStall(challenge int) {
	m.mu.RLock()
	name := ""
	if m.state != nil {
		name = m.state.name
	}
	m.mu.RUnlock()
	m.telemetry.Track(TelemetryGoalStallDetected, map[string]any{
		"goal":      name,
		"challenge": challenge,
	})
}

// GetGoal returns the current goal snapshot.
func (m *GoalMode) GetGoal() GoalToolResult {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.state == nil {
		return GoalToolResult{Goal: nil}
	}
	snap := m.toSnapshot(m.state)
	return GoalToolResult{Goal: &snap}
}

// NotifyGoalChanged re-publishes the current goal snapshot as a REFRESH-ONLY
// event (GoalChangeRefresh) for consumers that derive display state from data
// outside the goal's own lifecycle. The goal queue is one such store: adding,
// removing, reordering or clearing queued goals changes the footer's ◈ count
// (1 active + queued) without touching the active goal, so no lifecycle event
// fires on its own. *core.GoalQueueStore calls this from a single hook after
// every successful mutation, so no queue mutator can forget it.
//
// The change kind is GoalChangeRefresh, not nil: a nil change on a nil
// snapshot is the completion-clear shape, which hosts answer by promoting the
// next queued goal. A refresh must never start a goal, so it is tagged
// explicitly.
func (m *GoalMode) NotifyGoalChanged() {
	// Snapshot under the lock, publish OUTSIDE it: the refresh event is emitted
	// from a store hook that runs on any goroutine, and a listener that touches
	// the mode (or a host with a synchronous publisher) would self-deadlock on
	// the non-reentrant RWMutex if the emit happened while holding it.
	m.mu.RLock()
	var snap *GoalSnapshot
	if m.state != nil {
		s := m.toSnapshot(m.state)
		snap = &s
	}
	m.mu.RUnlock()
	m.emitGoalUpdated(snap, &GoalChange{Kind: GoalChangeRefresh})
}

// GetActiveGoal returns the snapshot only when status is active.
func (m *GoalMode) GetActiveGoal() *GoalSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.state == nil || m.state.status != GoalActive {
		return nil
	}
	snap := m.toSnapshot(m.state)
	return &snap
}

// RecordTokenUsage accrues token count while active.
func (m *GoalMode) RecordTokenUsage(delta int) (*GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.state
	if state == nil || state.status != GoalActive {
		return nil, nil
	}
	return m.recordTokenUsageLocked(state, delta), nil
}

// recordTokenUsageLocked adds delta (clamped at 0) to an active goal; caller
// holds m.mu and guarantees state.status == GoalActive.
func (m *GoalMode) recordTokenUsageLocked(state *goalStage, delta int) *GoalSnapshot {
	if delta < 0 {
		delta = 0
	}
	state.tokensUsed += delta
	m.persistState(state, persistOptions{Silent: true})
	m.appendGoalUpdateRecord(GoalEventRecord{
		Type:       GoalEventUpdate,
		Timestamp:  time.Now(),
		TokensUsed: &state.tokensUsed,
	})
	snap := m.toSnapshot(state)
	return &snap
}

// IncrementTurn increments the continuation turn counter while active.
func (m *GoalMode) IncrementTurn() (*GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.state
	if state == nil || state.status != GoalActive {
		return nil, nil
	}
	state.turnsUsed++
	m.persistState(state, persistOptions{})
	m.appendGoalUpdateRecord(GoalEventRecord{
		Type:      GoalEventUpdate,
		Timestamp: time.Now(),
		TurnsUsed: &state.turnsUsed,
	})
	m.telemetry.Track(TelemetryGoalContinued, map[string]any{
		"turns_used": state.turnsUsed,
	})
	snap := m.toSnapshot(state)
	return &snap, nil
}

// SetPauseAfterComplete arms (or disarms) the /goal:pause:next one-shot: an
// armed goal promotes its queued successor PAUSED on completion instead of
// auto-starting it. The flag is durable (patched into the event log) so it
// survives a session restart; it dies with the goal.
func (m *GoalMode) SetPauseAfterComplete(armed bool, actor GoalActor) (GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.requireState()
	if err != nil {
		return GoalSnapshot{}, err
	}
	state.pauseAfterComplete = armed
	m.persistState(state, persistOptions{})
	a := string(actor)
	m.appendGoalUpdateRecord(GoalEventRecord{
		Type:               GoalEventUpdate,
		Timestamp:          time.Now(),
		PauseAfterComplete: &armed,
		Actor:              &a,
	})
	return m.toSnapshot(state), nil
}

// UpdateVerifyCommand replaces an active goal's verify command using
// compare-and-swap semantics. Policy such as timeout bounds and command-scope
// preservation belongs to the caller; this method owns state validation,
// durability, replay, and protection against stale updates.
func (m *GoalMode) UpdateVerifyCommand(expected, replacement string, actor GoalActor) (GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.requireState()
	if err != nil {
		return GoalSnapshot{}, err
	}
	if state.status != GoalActive {
		return GoalSnapshot{}, fmt.Errorf("verify command can only be updated on an active goal (status %s)", state.status)
	}
	if state.verifyCommand == nil || *state.verifyCommand != strings.TrimSpace(expected) {
		return GoalSnapshot{}, errors.New("verify command changed since it was read; get the goal and retry the update")
	}
	command := NormalizeOptionalText(&replacement)
	if command == nil {
		return GoalSnapshot{}, errors.New("verify command cannot be empty")
	}
	state.verifyCommand = command
	// A failure streak belongs to the command that produced it. A corrected
	// verifier starts with a clean streak instead of being auto-blocked by
	// failures of the old, too-short timeout.
	state.verifyFailures = 0
	m.persistState(state, persistOptions{})
	m.appendGoalUpdateRecord(GoalEventRecord{
		Type:          GoalEventUpdate,
		Timestamp:     time.Now(),
		VerifyCommand: command,
		Actor:         ptrString(string(actor)),
	})
	return m.toSnapshot(state), nil
}

// ClearVerifyCommand removes an active goal's recorded verify command, after an
// explicit user authorization, so completion rests on the recorded evidence
// instead of re-running a command the user has already accepted as passing
// (bugs.md: "Goal verifyCommand cannot be disabled for evidence-only
// completion").
//
// Compare-and-swap on the expected command protects against a concurrent update,
// and the patch is written as an EMPTY verifyCommand so replay can tell "never
// recorded" from "disabled by the user". The authorization is recorded with the
// goal, so the completion message can cite it — a silently weakened gate would
// be worse than not weakening it at all.
func (m *GoalMode) ClearVerifyCommand(expected string, confirmation MutationConfirmation, actor GoalActor) (GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.requireState()
	if err != nil {
		return GoalSnapshot{}, err
	}
	if state.status != GoalActive {
		return GoalSnapshot{}, fmt.Errorf("verify command can only be cleared on an active goal (status %s)", state.status)
	}
	if state.verifyCommand == nil || *state.verifyCommand != strings.TrimSpace(expected) {
		return GoalSnapshot{}, errors.New("verify command changed since it was read; get the goal and retry")
	}
	state.verifyCommand = nil
	state.verifyDisabled = true
	// The failure streak belongs to the command being dropped.
	state.verifyFailures = 0
	confirmation.GoalID = state.goalID
	confirmation.Op = MutationVerifyDisable
	state.confirmations = appendCapped(state.confirmations, confirmation, MaxGoalConfirmations)
	m.persistState(state, persistOptions{})
	cleared := ""
	m.appendGoalUpdateRecord(GoalEventRecord{
		Type:          GoalEventUpdate,
		Timestamp:     time.Now(),
		VerifyCommand: &cleared,
		Actor:         ptrString(string(actor)),
	})
	m.appendGoalUpdateRecord(GoalEventRecord{
		Type:         GoalEventConfirm,
		Timestamp:    confirmation.ConfirmedAt,
		Actor:        ptrString(string(confirmation.Actor)),
		Confirmation: &confirmation,
	})
	return m.toSnapshot(state), nil
}

// SetGoalVerifyTimeout sets (or clears) the goal's own OUTER wrapper bound for
// its verify command. The caller owns the policy ceiling; this method owns
// validation, durability and replay. bound <= 0 clears the override so the
// configured default applies again.
func (m *GoalMode) SetGoalVerifyTimeout(bound time.Duration, actor GoalActor) (GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.requireState()
	if err != nil {
		return GoalSnapshot{}, err
	}
	if state.status != GoalActive {
		return GoalSnapshot{}, fmt.Errorf("verify timeout can only be set on an active goal (status %s)", state.status)
	}
	state.verifyTimeoutMs = normalizeVerifyTimeoutMs(nil)
	if bound > 0 {
		ms := bound.Milliseconds()
		state.verifyTimeoutMs = &ms
	}
	m.persistState(state, persistOptions{})
	m.appendGoalUpdateRecord(GoalEventRecord{
		Type:            GoalEventUpdate,
		Timestamp:       time.Now(),
		VerifyTimeoutMs: state.verifyTimeoutMs,
		Actor:           ptrString(string(actor)),
	})
	return m.toSnapshot(state), nil
}

// normalizeVerifyTimeoutMs drops a non-positive bound so "no override" has one
// representation.
func normalizeVerifyTimeoutMs(ms *int64) *int64 {
	if ms == nil || *ms <= 0 {
		return nil
	}
	v := *ms
	return &v
}

// SetBudgetLimits updates budget limits (merged, not replaced).
func (m *GoalMode) SetBudgetLimits(limits GoalBudgetLimits, actor GoalActor) (GoalSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.requireState()
	if err != nil {
		return GoalSnapshot{}, err
	}
	if limits.TokenBudget != nil {
		state.budgetLimits.TokenBudget = limits.TokenBudget
	}
	if limits.TurnBudget != nil {
		state.budgetLimits.TurnBudget = limits.TurnBudget
	}
	if limits.WallClockBudgetMs != nil {
		state.budgetLimits.WallClockBudgetMs = limits.WallClockBudgetMs
	}
	m.persistState(state, persistOptions{})
	m.appendGoalUpdateRecord(GoalEventRecord{
		Type:         GoalEventUpdate,
		Timestamp:    time.Now(),
		BudgetLimits: &state.budgetLimits,
	})
	m.telemetry.Track(TelemetryGoalBudgetSet, map[string]any{
		"actor": string(actor),
	})
	return m.toSnapshot(state), nil
}

func (m *GoalMode) applyStatus(state *goalStage, status GoalStatus) {
	now := time.Now().UnixMilli()
	if state.status == GoalActive && state.wallClockResumedAt != nil {
		elapsed := now - *state.wallClockResumedAt
		if elapsed > 0 {
			state.wallClockMs += elapsed
		}
		state.wallClockResumedAt = nil
	}
	if status == GoalActive {
		state.wallClockResumedAt = &now
	} else {
		// Any transition out of active abandons a pending done-gate
		// verification: a pause/blocked after a challenge must not let the
		// next complete request skip the challenge. The machine-verification
		// failure streak resets with it.
		state.pendingVerification = false
		state.verifyFailures = 0
	}
	state.status = status
}

func (m *GoalMode) clearInternal(actor GoalActor, opts ...emitOption) {
	opt := emitOption{Emit: true, Track: true}
	if len(opts) > 0 {
		opt = opts[0]
	}
	if m.state == nil {
		return
	}
	m.state = nil
	if opt.Emit {
		m.emitGoalUpdated(nil, opt.Change)
	}
	m.appendGoalUpdateRecord(GoalEventRecord{
		Type:      GoalEventClear,
		Timestamp: time.Now(),
	})
	if opt.Track {
		m.telemetry.Track(TelemetryGoalCleared, map[string]any{
			"actor": string(actor),
		})
	}
}

type emitOption struct {
	Emit  bool
	Track bool
	// Change, when set, rides on the clear event (nil snapshot). CancelGoal
	// uses it to distinguish an explicit cancel from a completion clear
	// (which carries no change) — see GoalChangeClear.
	Change *GoalChange
}

func (m *GoalMode) appendStatusUpdate(state *goalStage, actor GoalActor, input GoalReasonInput) {
	now := time.Now()
	wallClock := LiveWallClockMs(*state, now)
	m.appendGoalUpdateRecord(GoalEventRecord{
		Type:        GoalEventUpdate,
		Timestamp:   now,
		Status:      ptrString(string(state.status)),
		Reason:      input.Reason,
		Expectation: input.Expectation,
		Actor:       ptrString(string(actor)),
		WallClockMs: &wallClock,
	})
	m.telemetry.Track(TelemetryGoalStatusChanged, mergeMaps(map[string]any{
		"actor":         string(actor),
		"status":        string(state.status),
		"turns_used":    state.turnsUsed,
		"tokens_used":   state.tokensUsed,
		"wall_clock_ms": wallClock,
	}, BudgetTelemetryProperties(state.budgetLimits)))
}

func (m *GoalMode) appendGoalUpdateRecord(record GoalEventRecord) {
	if m.store == nil {
		return
	}
	_ = m.store.Append(record)
}

type noopTelemetry struct{}

func (noopTelemetry) Track(string, map[string]any) {}

type noopPublisher struct{}

func (noopPublisher) Publish(*GoalSnapshot, *GoalChange) {}
