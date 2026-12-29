// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/internal"
)

// queuedGoalsFile is the on-disk layout for the queue store.
type queuedGoalsFile struct {
	Version int                 `json:"version"`
	Goals   []goal.UpcomingGoal `json:"goals"`
}

// GoalQueueStore persists an ordered list of upcoming goals.
type GoalQueueStore struct {
	path string
	mu   sync.Mutex
	// onChange, when set, is invoked after EVERY successful mutation, with the
	// store lock already released. It is the single notification point for
	// queue changes, so no mutator (tool, command, promotion flow) can forget
	// to tell the UI — the bug behind a ◈ footer count frozen at 1 while the
	// queue kept growing.
	//
	// Set but never mutated concurrently: call SetOnChange before the store is
	// shared, and read onChange outside s.mu (a listener takes the goal mode
	// lock, so calling it under s.mu would invert the lock order against
	// CreateGoal, which holds the mode lock and reads the queue for name
	// uniqueness).
	onChange func()
	// handoffStore offloads oversized handover notes to Markdown files under
	// <queue-dir>/handoffs (default when queue path has a directory). Guarded by mu.
	handoffStore goal.HandoffStore
}

// NewGoalQueueStore creates a queue store backed by the given path.
func NewGoalQueueStore(path string) *GoalQueueStore {
	s := &GoalQueueStore{path: path}
	if dir := filepath.Dir(path); path != "" && dir != "." && dir != "" {
		s.handoffStore = goal.NewFileHandoffStore(filepath.Join(dir, "handoffs"))
	}
	return s
}

// SetHandoffStore replaces the store used to offload oversized handover notes
// (pass nil to enforce strict inline-only handover caps).
func (s *GoalQueueStore) SetHandoffStore(store goal.HandoffStore) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handoffStore = store
}

// SetOnChange wires the change hook invoked after every successful queue
// mutation. Call it once, during construction: the hook runs on the mutating
// goroutine, after the store lock is released, and may read the queue back.
func (s *GoalQueueStore) SetOnChange(fn func()) { s.onChange = fn }

// notifyChanged runs a completed mutation's result through the change hook: a
// successful mutation notifies listeners, a failed one does not (nothing
// changed on disk).
func (s *GoalQueueStore) notifyChanged(err error) {
	if err != nil || s.onChange == nil {
		return
	}
	s.onChange()
}

// Read returns the current queued goals in order.
func (s *GoalQueueStore) Read() ([]goal.UpcomingGoal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readLocked()
}

// UsedNames returns the set of friendly names currently in use by queued
// goals. Implements goal.NamePool so the active-goal generator can avoid
// collisions when the queue is non-empty.
func (s *GoalQueueStore) UsedNames() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	goals, err := s.readLocked()
	if err != nil {
		return nil
	}
	return s.namesLocked(goals)
}

// namesLocked builds the set of friendly names from an in-memory goal slice.
// Caller must hold s.mu.
func (s *GoalQueueStore) namesLocked(goals []goal.UpcomingGoal) map[string]bool {
	taken := make(map[string]bool, len(goals))
	for _, g := range goals {
		if g.Name != "" {
			taken[g.Name] = true
		}
	}
	return taken
}

func (s *GoalQueueStore) readLocked() ([]goal.UpcomingGoal, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var file queuedGoalsFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, err
	}
	return file.Goals, nil
}

func (s *GoalQueueStore) writeLocked(goals []goal.UpcomingGoal) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	file := queuedGoalsFile{Version: 1, Goals: goals}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.path, data, 0644)
}

// Append adds a new goal to the end of the queue.
func (s *GoalQueueStore) Append(objective string) ([]goal.UpcomingGoal, error) {
	return s.AppendGoal(goal.UpcomingGoalInput{Objective: objective})
}

// AppendGoal enqueues a goal, carrying its per-goal completion criterion,
// verify command, and fresh-context flag so a queued goal keeps its full
// done-condition and can be set to run on a clean context when promoted
// (goal queue + per-goal clean-context flag).
func (s *GoalQueueStore) AppendGoal(input goal.UpcomingGoalInput) ([]goal.UpcomingGoal, error) {
	goals, err := s.insertGoal(input, false)
	s.notifyChanged(err)
	return goals, err
}

// PrependGoal enqueues a goal at the FRONT of the queue, so it is promoted
// next. Used by the auto-unblock flow (an investigation goal must run before
// the blocked goal it unblocks) and by the model's push-in-front create.
func (s *GoalQueueStore) PrependGoal(input goal.UpcomingGoalInput) ([]goal.UpcomingGoal, error) {
	goals, err := s.insertGoal(input, true)
	s.notifyChanged(err)
	return goals, err
}

// insertGoal is the shared enqueue path; front=true inserts at position 0.
func (s *GoalQueueStore) insertGoal(input goal.UpcomingGoalInput, front bool) ([]goal.UpcomingGoal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	goals, err := s.readLocked()
	if err != nil {
		return nil, err
	}
	// Entry-point validation: reject an oversized objective NOW, while the
	// author can act on the hint — never later at promotion/resume time
	// (there must never be a stored goal that is "too big" to run).
	if err := goal.ValidateObjective(input.Objective); err != nil {
		return nil, err
	}
	handoff, err := goal.NormalizeHandoffWithStore(input.Handoff, s.handoffStore)
	if err != nil {
		return nil, err
	}
	name := internal.FriendlyNameUnique(s.namesLocked(goals))
	now := time.Now()
	item := goal.UpcomingGoal{
		ID:                  generateQueueID(),
		Name:                name,
		Objective:           strings.TrimSpace(input.Objective),
		CompletionCriterion: goal.NormalizeOptionalText(input.CompletionCriterion),
		VerifyCommand:       goal.NormalizeOptionalText(input.VerifyCommand),
		VerifyTimeoutMs:     normalizeQueueTimeoutMs(input.VerifyTimeoutMs),
		FreshContext:        input.FreshContext,
		Team:                strings.TrimSpace(input.Team),
		Handoff:             handoff,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	if front {
		goals = append([]goal.UpcomingGoal{item}, goals...)
	} else {
		goals = append(goals, item)
	}
	if err := s.writeLocked(goals); err != nil {
		return nil, err
	}
	return goals, nil
}

// normalizeQueueTimeoutMs drops a non-positive queued bound so "no override"
// has one representation.
func normalizeQueueTimeoutMs(ms *int64) *int64 {
	if ms == nil || *ms <= 0 {
		return nil
	}
	v := *ms
	return &v
}

// Update replaces the objective of the goal with the given ID.
func (s *GoalQueueStore) Update(id, objective string) ([]goal.UpcomingGoal, error) {
	goals, err := s.update(id, objective)
	s.notifyChanged(err)
	return goals, err
}

// update is the mutating half of Update (lock, write, unlock).
func (s *GoalQueueStore) update(id, objective string) ([]goal.UpcomingGoal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	goals, err := s.readLocked()
	if err != nil {
		return nil, err
	}
	found := false
	for i := range goals {
		if goals[i].ID == id {
			goals[i].Objective = strings.TrimSpace(objective)
			goals[i].UpdatedAt = time.Now()
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("queued goal %q not found", id)
	}
	if err := s.writeLocked(goals); err != nil {
		return nil, err
	}
	return goals, nil
}

// Remove removes the goal with the given ID from the queue.
func (s *GoalQueueStore) Remove(id string) ([]goal.UpcomingGoal, *goal.UpcomingGoal, error) {
	goals, removed, err := s.remove(id)
	s.notifyChanged(err)
	return goals, removed, err
}

// remove is the mutating half of Remove (lock, write, unlock).
func (s *GoalQueueStore) remove(id string) ([]goal.UpcomingGoal, *goal.UpcomingGoal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	goals, err := s.readLocked()
	if err != nil {
		return nil, nil, err
	}
	var removed goal.UpcomingGoal
	haveRemoved := false
	filtered := make([]goal.UpcomingGoal, 0, len(goals))
	for i := range goals {
		if goals[i].ID == id {
			// Capture by value: a previous implementation aliased the
			// backing array (goals[:0]) and returned a pointer into it,
			// which subsequent appends silently overwrote with the wrong
			// element. See review CORE-BUG-1.
			removed = goals[i]
			haveRemoved = true
			continue
		}
		filtered = append(filtered, goals[i])
	}
	if !haveRemoved {
		return nil, nil, fmt.Errorf("queued goal %q not found", id)
	}
	if err := s.writeLocked(filtered); err != nil {
		return nil, nil, err
	}
	return filtered, &removed, nil
}

// Clear removes every queued goal and returns them in queue order. Used by
// the cancel-all flows (/goal:cancel:all and the goal tool's cancel "all").
// Clearing before cancelling the active goal guarantees the clear event's
// successor promotion finds an empty queue and stays a no-op; the refresh
// event Clear emits carries no promotion meaning.
func (s *GoalQueueStore) Clear() ([]goal.UpcomingGoal, error) {
	goals, err := s.clear()
	s.notifyChanged(err)
	return goals, err
}

// clear is the mutating half of Clear (lock, write, unlock).
func (s *GoalQueueStore) clear() ([]goal.UpcomingGoal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	goals, err := s.readLocked()
	if err != nil {
		return nil, err
	}
	if len(goals) == 0 {
		return nil, nil
	}
	if err := s.writeLocked(nil); err != nil {
		return nil, err
	}
	return goals, nil
}

// PromoteToFront moves the goal with the given ID to position 0, keeping its
// ID, name, verification state and objective. The auto-unblock flow uses it to
// re-queue the blocked goal it is about to resume: prepending a fresh copy
// instead duplicated the goal every time it re-blocked (bugs.md: "Blocked-goal
// recovery creates duplicate tracker goals instead of reusing state").
func (s *GoalQueueStore) PromoteToFront(id string) ([]goal.UpcomingGoal, error) {
	goals, err := s.promoteToFront(id)
	s.notifyChanged(err)
	return goals, err
}

// promoteToFront is the mutating half of PromoteToFront.
func (s *GoalQueueStore) promoteToFront(id string) ([]goal.UpcomingGoal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	goals, err := s.readLocked()
	if err != nil {
		return nil, err
	}
	idx := -1
	for i := range goals {
		if goals[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, fmt.Errorf("queued goal %q not found", id)
	}
	if idx == 0 {
		return goals, nil
	}
	item := goals[idx]
	moved := make([]goal.UpcomingGoal, 0, len(goals))
	moved = append(moved, item)
	moved = append(moved, goals[:idx]...)
	moved = append(moved, goals[idx+1:]...)
	item.UpdatedAt = time.Now()
	moved[0] = item
	if err := s.writeLocked(moved); err != nil {
		return nil, err
	}
	return moved, nil
}

// SetHandover replaces the continuity note stored with a queued goal (nil
// clears it). The unblock flow uses it to hand the investigation's findings to
// the queued goal instead of enqueueing a duplicate execution goal.
func (s *GoalQueueStore) SetHandover(id string, note *string) ([]goal.UpcomingGoal, error) {
	goals, err := s.setHandover(id, note)
	s.notifyChanged(err)
	return goals, err
}

// setHandover is the mutating half of SetHandover.
func (s *GoalQueueStore) setHandover(id string, note *string) ([]goal.UpcomingGoal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	goals, err := s.readLocked()
	if err != nil {
		return nil, err
	}
	idx := -1
	for i := range goals {
		if goals[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, fmt.Errorf("queued goal %q not found", id)
	}
	normalized, err := goal.NormalizeHandoffWithStore(note, s.handoffStore)
	if err != nil {
		return nil, err
	}
	goals[idx].Handoff = normalized
	goals[idx].UpdatedAt = time.Now()
	if err := s.writeLocked(goals); err != nil {
		return nil, err
	}
	return goals, nil
}

// Move shifts a goal up or down by one position.
func (s *GoalQueueStore) Move(id string, direction string) ([]goal.UpcomingGoal, error) {
	goals, err := s.move(id, direction)
	s.notifyChanged(err)
	return goals, err
}

// move is the mutating half of Move (lock, write, unlock).
func (s *GoalQueueStore) move(id string, direction string) ([]goal.UpcomingGoal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	goals, err := s.readLocked()
	if err != nil {
		return nil, err
	}
	idx := -1
	for i := range goals {
		if goals[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, fmt.Errorf("queued goal %q not found", id)
	}

	switch direction {
	case "up":
		if idx == 0 {
			return goals, nil
		}
		goals[idx], goals[idx-1] = goals[idx-1], goals[idx]
	case "down":
		if idx == len(goals)-1 {
			return goals, nil
		}
		goals[idx], goals[idx+1] = goals[idx+1], goals[idx]
	default:
		return nil, fmt.Errorf("invalid direction %q (use up or down)", direction)
	}

	if err := s.writeLocked(goals); err != nil {
		return nil, err
	}
	return goals, nil
}

// Restore puts a goal back into the queue at the front.
func (s *GoalQueueStore) Restore(item goal.UpcomingGoal) ([]goal.UpcomingGoal, error) {
	goals, err := s.restore(item)
	s.notifyChanged(err)
	return goals, err
}

// restore is the mutating half of Restore (lock, write, unlock).
func (s *GoalQueueStore) restore(item goal.UpcomingGoal) ([]goal.UpcomingGoal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	goals, err := s.readLocked()
	if err != nil {
		return nil, err
	}
	goals = append([]goal.UpcomingGoal{item}, goals...)
	if err := s.writeLocked(goals); err != nil {
		return nil, err
	}
	return goals, nil
}

// ReorderByMapping reorders the queue using a mapping of positions to IDs.
// The mapping is 1-indexed positions ("1B,2C,3A" means position 1 gets item B).
// The items are referenced by their letter index (A=first, B=second, ...).
func (s *GoalQueueStore) ReorderByMapping(mapping string) ([]goal.UpcomingGoal, error) {
	goals, err := s.reorderByMapping(mapping)
	s.notifyChanged(err)
	return goals, err
}

// reorderByMapping is the mutating half of ReorderByMapping.
func (s *GoalQueueStore) reorderByMapping(mapping string) ([]goal.UpcomingGoal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	goals, err := s.readLocked()
	if err != nil {
		return nil, err
	}
	if len(goals) == 0 {
		return nil, nil
	}

	pairs, err := parseReorderMapping(mapping, len(goals))
	if err != nil {
		return nil, err
	}

	result, err := applyReorderPairs(goals, pairs)
	if err != nil {
		return nil, err
	}

	if err := s.writeLocked(result); err != nil {
		return nil, err
	}
	return result, nil
}

func applyReorderPairs(goals []goal.UpcomingGoal, pairs []reorderPair) ([]goal.UpcomingGoal, error) {
	result := make([]goal.UpcomingGoal, len(goals))
	used := make(map[int]bool)
	for _, p := range pairs {
		if p.pos < 1 || p.pos > len(goals) {
			return nil, fmt.Errorf("invalid position %d", p.pos)
		}
		if p.idx < 0 || p.idx >= len(goals) {
			return nil, fmt.Errorf("invalid item index %d", p.idx)
		}
		if used[p.idx] {
			return nil, fmt.Errorf("item used more than once")
		}
		used[p.idx] = true
		result[p.pos-1] = goals[p.idx]
	}
	return fillRemainingPositions(result, goals, used)
}

func fillRemainingPositions(result, goals []goal.UpcomingGoal, used map[int]bool) ([]goal.UpcomingGoal, error) {
	var remaining []goal.UpcomingGoal
	for i := range goals {
		if !used[i] {
			remaining = append(remaining, goals[i])
		}
	}
	nextRemaining := 0
	for i := range result {
		if result[i].ID != "" {
			continue
		}
		if nextRemaining >= len(remaining) {
			return nil, fmt.Errorf("incomplete reorder mapping")
		}
		result[i] = remaining[nextRemaining]
		nextRemaining++
	}
	return result, nil
}

type reorderPair struct {
	pos int
	idx int
}

func parseReorderMapping(mapping string, n int) ([]reorderPair, error) {
	mapping = strings.ReplaceAll(mapping, " ", "")
	if mapping == "" {
		return nil, nil
	}
	parts := strings.Split(mapping, ",")
	var pairs []reorderPair
	for _, part := range parts {
		if len(part) < 2 {
			return nil, fmt.Errorf("invalid reorder token %q", part)
		}
		pos := 0
		for i := 0; i < len(part)-1; i++ {
			if part[i] < '0' || part[i] > '9' {
				return nil, fmt.Errorf("invalid reorder token %q", part)
			}
			pos = pos*10 + int(part[i]-'0')
		}
		letter := part[len(part)-1]
		if letter < 'A' || letter > 'Z' {
			return nil, fmt.Errorf("invalid reorder letter %q", letter)
		}
		idx := int(letter - 'A')
		pairs = append(pairs, reorderPair{pos: pos, idx: idx})
	}
	sort.Slice(pairs, func(i, j int) bool {
		return pairs[i].pos < pairs[j].pos
	})
	return pairs, nil
}

func generateQueueID() string {
	return internal.PrefixedHexID("qg", 6)
}
