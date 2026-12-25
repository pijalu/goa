// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pijalu/goa/core/goal"
)

// GoalStatus is kept for backward compatibility.
type GoalStatus = goal.GoalStatus

const (
	GoalActive  = goal.GoalActive
	GoalPaused  = goal.GoalPaused
	GoalBlocked = goal.GoalBlocked
	GoalDone    = goal.GoalDone
)

// Goal is a backward-compatible view of a goal.
type Goal struct {
	ID        string      `json:"id"`
	Objective string      `json:"objective"`
	Status    GoalStatus  `json:"status"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
	Events    []GoalEvent `json:"events,omitempty"`
}

// GoalEvent is a backward-compatible event record.
type GoalEvent struct {
	Timestamp time.Time  `json:"timestamp"`
	Status    GoalStatus `json:"status"`
	Note      string     `json:"note,omitempty"`
}

// GoalDependencies holds the dependencies needed by GoalManager.
type GoalDependencies struct {
	Publisher  goal.EventPublisher
	Telemetry  goal.Telemetry
	ReminderFn goal.ReminderFunc
}

// GoalManager persists and manages goals.
// It wraps a single-goal GoalMode for the active goal while preserving
// a session history of past goals for inspection.
type GoalManager struct {
	mu        sync.Mutex
	Mode      *goal.GoalMode
	Queue     *GoalQueueStore
	dir       string
	history   []Goal
	replayErr error // captured during construction; see ReplayError
}

const goalsSubdir = "goals"

// migrateLegacyGoalFiles moves goal files from the old dir location into
// dir/goals/. Best-effort: errors are forwarded to telemetry but do not
// prevent the manager from being constructed.
func migrateLegacyGoalFiles(dir string, telemetry goal.Telemetry) {
	goalsDir := filepath.Join(dir, goalsSubdir)
	if err := os.MkdirAll(goalsDir, 0755); err != nil {
		if telemetry != nil {
			telemetry.Track("goal_migration_mkdir_failed", map[string]any{
				"error": err.Error(),
			})
		}
		return
	}
	moves := []struct {
		oldName string
		newName string
	}{
		{"goal-events.jsonl", "goal-events.jsonl"},
		{"upcoming-goals.json", "upcoming-goals.json"},
	}
	for _, m := range moves {
		oldPath := filepath.Join(dir, m.oldName)
		newPath := filepath.Join(goalsDir, m.newName)
		if _, err := os.Stat(newPath); err == nil {
			continue // new location already exists, don't overwrite
		}
		if _, err := os.Stat(oldPath); err != nil {
			continue // nothing to migrate
		}
		if err := os.Rename(oldPath, newPath); err != nil && telemetry != nil {
			telemetry.Track("goal_migration_failed", map[string]any{
				"file":  m.oldName,
				"error": err.Error(),
			})
		}
	}
}

// NewGoalManager creates a goal manager that persists to dir/goals/. It replays
// any persisted goal events best-effort during construction so existing callers
// keep working; the replay error (if any) is captured and exposed via
// ReplayError, and also forwarded to the injected Telemetry. Callers that care
// about correctness should call Restore explicitly and handle the returned
// error. See CORE-BUG-5.
func NewGoalManager(dir string, deps ...GoalDependencies) *GoalManager {
	var dep GoalDependencies
	if len(deps) > 0 {
		dep = deps[0]
	}

	migrateLegacyGoalFiles(dir, dep.Telemetry)

	goalsDir := filepath.Join(dir, goalsSubdir)
	handoffStore := goal.NewFileHandoffStore(filepath.Join(goalsDir, "handoffs"))
	store := goal.NewFileEventStore(filepath.Join(goalsDir, "goal-events.jsonl"))
	mode := goal.NewGoalMode(store, dep.Publisher, dep.Telemetry, dep.ReminderFn)
	mode.SetHandoffStore(handoffStore)

	queue := NewGoalQueueStore(filepath.Join(goalsDir, "upcoming-goals.json"))
	queue.SetHandoffStore(handoffStore)

	m := &GoalManager{
		Mode:  mode,
		Queue: queue,
		dir:   goalsDir,
	}
	m.wireQueueNotifications()
	// Best-effort replay at construction so existing callers keep working; the
	// error is captured/surfaced below rather than silently swallowed.
	m.replayErr = mode.Replay()
	if m.replayErr != nil && dep.Telemetry != nil {
		dep.Telemetry.Track("goal_replay_failed", map[string]any{
			"error": m.replayErr.Error(),
		})
	}
	return m
}

// Restore replays persisted goal events and rebuilds the active-goal state.
// Prefer this over relying on the best-effort replay done in NewGoalManager:
// it returns the error so a corrupted/unreadable event log is surfaced to the
// caller instead of silently erasing the user's active goal.
func (m *GoalManager) Restore() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	err := m.Mode.Replay()
	m.replayErr = err
	return err
}

// ReplayError returns the error (if any) captured by the best-effort replay
// performed during construction or the most recent Restore call.
func (m *GoalManager) ReplayError() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.replayErr
}

// NewGoalManagerWithMode creates a manager with an explicit GoalMode.
func NewGoalManagerWithMode(dir string, mode *goal.GoalMode) *GoalManager {
	goalsDir := filepath.Join(dir, goalsSubdir)
	queue := NewGoalQueueStore(filepath.Join(goalsDir, "upcoming-goals.json"))
	if dir != "" {
		handoffStore := goal.NewFileHandoffStore(filepath.Join(goalsDir, "handoffs"))
		mode.SetHandoffStore(handoffStore)
		queue.SetHandoffStore(handoffStore)
	}
	m := &GoalManager{
		Mode:  mode,
		Queue: queue,
		dir:   goalsDir,
	}
	m.wireQueueNotifications()
	return m
}

// SetQueue replaces the queue store (tests, alternate storage) and re-wires the
// change hook, so a swapped queue still refreshes the goal UI on mutation.
// Prefer this over assigning Queue directly: an unwired store silently freezes
// the footer's ◈ count at its last value.
func (m *GoalManager) SetQueue(q *GoalQueueStore) {
	m.Queue = q
	m.wireQueueNotifications()
}

// wireQueueNotifications connects the queue store's change hook to the goal
// mode's refresh publisher. Every queue mutation — enqueue from the goal tool
// or a /goal command, removal, reorder, clear, promotion, retention cleanup —
// then publishes a GoalChangeRefresh event, which is what keeps the footer's
// ◈ count (1 active + queued) in step with the durable queue. Wired here, once,
// so no individual mutator can forget it (the reason the count used to freeze
// at 1 while the queue kept growing).
func (m *GoalManager) wireQueueNotifications() {
	if m.Queue == nil {
		return
	}
	m.Queue.SetOnChange(func() {
		if m.Mode != nil {
			m.Mode.NotifyGoalChanged()
		}
	})
}

// CreateGoal creates a new goal with the given objective.
func (m *GoalManager) CreateGoal(objective string) (*Goal, error) {
	if strings.TrimSpace(objective) == "" {
		return nil, fmt.Errorf("goal objective must not be empty")
	}
	if err := goal.ValidateObjective(objective); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// If there is an active goal, pause and archive it before starting a new one.
	if active := m.Mode.GetActiveGoal(); active != nil {
		reason := "paused by new goal"
		paused, _ := m.Mode.PauseGoal(goal.GoalReasonInput{Reason: &reason}, goal.GoalActorUser)
		m.archiveSnapshot(paused, "paused by new goal")
	}

	snap, err := m.Mode.CreateGoal(goal.CreateGoalInput{Objective: objective, Replace: true}, goal.GoalActorUser)
	if err != nil {
		return nil, err
	}

	return m.snapshotToGoal(snap), nil
}

// ActiveGoal returns the currently active goal, or nil.
func (m *GoalManager) ActiveGoal() *Goal {
	snap := m.Mode.GetActiveGoal()
	if snap == nil {
		return nil
	}
	return m.snapshotToGoal(*snap)
}

// GetGoal returns a goal by ID, or nil.
// For backward compatibility, it searches the current goal and the history.
func (m *GoalManager) GetGoal(id string) *Goal {
	m.mu.Lock()
	defer m.mu.Unlock()

	current := m.Mode.GetGoal().Goal
	if current != nil && current.GoalID == id {
		return m.snapshotToGoal(*current)
	}
	for i := range m.history {
		if m.history[i].ID == id {
			g := m.history[i]
			return &g
		}
	}
	return nil
}

// ListGoals returns all known goals (history + current if any).
func (m *GoalManager) ListGoals() []Goal {
	m.mu.Lock()
	defer m.mu.Unlock()

	result := make([]Goal, len(m.history))
	copy(result, m.history)
	if current := m.Mode.GetGoal().Goal; current != nil {
		result = append(result, *m.snapshotToGoal(*current))
	}
	return result
}

// PauseGoal pauses the active goal.
func (m *GoalManager) PauseGoal(id string) error {
	current := m.Mode.GetGoal().Goal
	if current == nil || current.GoalID != id {
		return fmt.Errorf("goal %q not found or not active", id)
	}
	_, err := m.Mode.PauseGoal(goal.GoalReasonInput{Reason: ptrString("paused by user")}, goal.GoalActorUser)
	return err
}

// ResumeGoal resumes a paused or blocked goal.
func (m *GoalManager) ResumeGoal(id string) error {
	current := m.Mode.GetGoal().Goal
	if current == nil || current.GoalID != id {
		return fmt.Errorf("goal %q not found", id)
	}
	_, err := m.Mode.ResumeGoal(goal.GoalReasonInput{}, goal.GoalActorUser)
	return err
}

// CancelGoal removes the goal entirely.
func (m *GoalManager) CancelGoal(id string) error {
	current := m.Mode.GetGoal().Goal
	if current == nil || current.GoalID != id {
		return fmt.Errorf("goal %q not found", id)
	}
	_, err := m.Mode.CancelGoal(goal.GoalActorUser)
	return err
}

// CompleteGoal marks a goal as complete.
func (m *GoalManager) CompleteGoal(id string) error {
	current := m.Mode.GetGoal().Goal
	if current == nil || current.GoalID != id {
		return fmt.Errorf("goal %q not found", id)
	}
	_, err := m.Mode.MarkComplete(goal.GoalReasonInput{Reason: ptrString("completed")}, goal.GoalActorUser)
	return err
}

// ActiveGoalPrompt returns an XML snippet for system prompt injection,
// or empty string if no goal is active.
func (m *GoalManager) ActiveGoalPrompt() string {
	current := m.Mode.GetGoal().Goal
	if current == nil {
		return ""
	}
	return fmt.Sprintf("<active_goal>\n  <objective>%s</objective>\n  <status>%s</status>\n</active_goal>",
		goal.EscapeUntrustedText(current.Objective), current.Status)
}

// Save persists all goals to the goals directory.
// With the new event-sourced engine, this is a no-op; persistence is continuous.
func (m *GoalManager) Save() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := os.MkdirAll(m.dir, 0755); err != nil {
		return err
	}
	current := m.Mode.GetGoal().Goal
	if current != nil {
		data, err := json.MarshalIndent(m.snapshotToGoal(*current), "", "  ")
		if err != nil {
			return err
		}
		path := filepath.Join(m.dir, current.GoalID+".json")
		if err := os.WriteFile(path, data, 0644); err != nil {
			return err
		}
	}
	return nil
}

// Load reads all persisted goals from the goals directory.
// With the new event-sourced engine, replay happens automatically on creation.
func (m *GoalManager) Load() error {
	return nil
}

func (m *GoalManager) archiveSnapshot(snap goal.GoalSnapshot, note string) {
	m.history = append(m.history, Goal{
		ID:        snap.GoalID,
		Objective: snap.Objective,
		Status:    snap.Status,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
		Events: []GoalEvent{{
			Timestamp: time.Now(),
			Status:    snap.Status,
			Note:      note,
		}},
	})
}

func (m *GoalManager) snapshotToGoal(snap goal.GoalSnapshot) *Goal {
	return &Goal{
		ID:        snap.GoalID,
		Objective: snap.Objective,
		Status:    snap.Status,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
		Events: []GoalEvent{{
			Timestamp: time.Now(),
			Status:    snap.Status,
			Note:      "created",
		}},
	}
}

func ptrString(s string) *string { return &s }
