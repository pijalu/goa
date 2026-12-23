// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
)

// AgentSnapshot is the reconstructed view of a single managed agent after
// replaying a run's event log. It is what Resume feeds back into a fresh
// Orchestrator so the run can continue.
type AgentSnapshot struct {
	ID              string
	Role            string
	Model           string
	Status          AgentStatus
	Turns           int
	TokensIn        int
	TokensOut       int
	CacheRead       int
	CacheCreation   int
	ToolCalls       int
	StartedAt       time.Time
	UpdatedAt       time.Time
	PendingSteering []string
	Messages        []string
}

// RunSnapshot is the fully-replayed state of a run, used by Resume.
type RunSnapshot struct {
	RunID     string
	Name      string
	Topology  Topology
	Objective string
	GoalID    string
	Started   bool
	Finished  bool
	Agents    map[string]*AgentSnapshot

	// Provenance and immutable resolved execution configuration replayed from
	// run_started. Old logs omit these fields: Source stays "", SchemaVersion
	// stays 0, and ResolvedConfig stays nil (legacy current-config resume).
	Source         string                     `json:"source,omitempty"`
	Template       string                     `json:"template,omitempty"`
	SchemaVersion  int                        `json:"schema_version,omitempty"`
	Digest         string                     `json:"digest,omitempty"`
	ResolvedConfig *config.OrchestratorConfig `json:"resolved_config,omitempty"`

	// ConfigError records a malformed provenance/resolved_config record found
	// during replay. It is kept off the error return of ReplaySnapshot so run
	// listing, name resolution, and deletion still work; resume paths check it
	// and fail explicitly rather than silently using current configuration.
	ConfigError error `json:"-"`
}

// HasResolvedConfig reports whether the run persisted resolved role/topology
// snapshot data (schema v1+), as opposed to an old log requiring legacy fallback.
func (r *RunSnapshot) HasResolvedConfig() bool {
	return r != nil && r.ResolvedConfig != nil
}

// NameOrID returns the friendly name if set, otherwise the internal run ID.
func (r *RunSnapshot) NameOrID() string {
	if r.Name != "" {
		return r.Name
	}
	return r.RunID
}

// ReplaySnapshot rebuilds the in-memory state of a run from its event log.
// It does NOT re-acquire live agents — a crashed agent is marked Crashed so
// the runtime knows to re-acquire it. This is the pure, side-effect-free core
// of Phase 4 step 21 (Resume); the actual re-acquisition lives in the runtime.
func ReplaySnapshot(store EventStore) (*RunSnapshot, error) {
	if store == nil {
		return nil, errors.New("orchestrator: nil event store")
	}
	events, err := store.Replay()
	if err != nil {
		return nil, err
	}
	snap := &RunSnapshot{Agents: map[string]*AgentSnapshot{}}
	for _, e := range events {
		snap.RunID = e.RunID
		applyEvent(snap, e)
	}
	return snap, nil
}

func applyEvent(snap *RunSnapshot, e Event) {
	switch e.Type {
	case EventRunStarted:
		applyRunStartedEvent(snap, e)
	case EventAgentStarted:
		a := getAgent(snap, e.AgentID)
		a.Role, a.Model, a.Status = e.Role, e.Model, AgentIdle
		a.StartedAt = e.Timestamp
		a.UpdatedAt = e.Timestamp
	case EventAgentMessage:
		a := getAgent(snap, e.AgentID)
		if text := stringVal(e.Payload, "text"); text != "" {
			a.Messages = append(a.Messages, text)
		}
		a.UpdatedAt = e.Timestamp
	case EventAgentSteered:
		a := getAgent(snap, e.AgentID)
		if text := stringVal(e.Payload, "text"); text != "" {
			a.PendingSteering = append(a.PendingSteering, text)
		}
	case EventAgentStats:
		a := getAgent(snap, e.AgentID)
		a.Turns = intVal(e.Payload, "turns", a.Turns)
		a.TokensIn = intVal(e.Payload, "tokens_in", a.TokensIn)
		a.TokensOut = intVal(e.Payload, "tokens_out", a.TokensOut)
		a.CacheRead = intVal(e.Payload, "cache_read", a.CacheRead)
		a.CacheCreation = intVal(e.Payload, "cache_creation", a.CacheCreation)
		a.ToolCalls = intVal(e.Payload, "tool_calls", a.ToolCalls)
	case EventAgentFinished:
		a := getAgent(snap, e.AgentID)
		switch stringVal(e.Payload, "outcome") {
		case "crashed":
			a.Status = AgentCrashed
		case "cancelled":
			a.Status = AgentCancelled
		default:
			a.Status = AgentFinished
		}
		a.UpdatedAt = e.Timestamp
	case EventRunFinished:
		snap.Finished = true
	}
}

// applyRunStartedEvent applies run metadata and staged optional provenance.
// A malformed provenance/snapshot record is recorded in snap.ConfigError
// without overwriting previously replayed provenance fields.
func applyRunStartedEvent(snap *RunSnapshot, e Event) {
	snap.Started = true
	snap.Objective = stringVal(e.Payload, "objective")
	snap.Name = stringVal(e.Payload, "name")
	snap.GoalID = stringVal(e.Payload, "goal_id")
	if t := stringVal(e.Payload, "topology"); t != "" {
		snap.Topology = Topology(t)
	}
	staged := *snap
	if err := decodeRunStartedProvenance(&staged, e.Payload); err != nil {
		if snap.ConfigError == nil {
			snap.ConfigError = err
		}
		return
	}
	staged.ConfigError = snap.ConfigError
	*snap = staged
}

func getAgent(snap *RunSnapshot, id string) *AgentSnapshot {
	if id == "" {
		return &AgentSnapshot{}
	}
	a, ok := snap.Agents[id]
	if !ok {
		a = &AgentSnapshot{ID: id}
		snap.Agents[id] = a
	}
	return a
}

func stringVal(p map[string]any, k string) string {
	if v, ok := p[k]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func intVal(p map[string]any, k string, fallback int) int {
	if v, ok := p[k]; ok {
		switch n := v.(type) {
		case int:
			return n
		case int64:
			return int(n)
		case float64:
			return int(n)
		}
	}
	return fallback
}

// RunSummary is the lightweight descriptor returned by ListRuns for the TUI
// run picker.
type RunSummary struct {
	RunID      string
	Name       string
	GoalID     string
	Finished   bool
	StartedAt  time.Time
	UpdatedAt  time.Time
	Topology   Topology
	Objective  string
	AgentCount int
}

// NameOrID returns the friendly name if set, otherwise the internal run ID.
func (r RunSummary) NameOrID() string {
	if r.Name != "" {
		return r.Name
	}
	return r.RunID
}

// ListRuns scans rootDir/<run-id>/events.jsonl and returns one summary per
// run, most-recently-updated first. Directories without a readable event log
// are skipped.
func ListRuns(rootDir string) ([]RunSummary, error) {
	entries, err := os.ReadDir(rootDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var summaries []RunSummary
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		runID := ent.Name()
		store := NewFileEventStore(rootDir, runID)
		snap, err := ReplaySnapshot(store)
		if err != nil {
			continue
		}
		if !snap.Started && len(snap.Agents) == 0 {
			continue // empty / not-a-run directory
		}
		s := RunSummary{
			RunID:      runID,
			Name:       snap.Name,
			GoalID:     snap.GoalID,
			Finished:   snap.Finished,
			Topology:   snap.Topology,
			Objective:  snap.Objective,
			AgentCount: len(snap.Agents),
		}
		events, _ := store.Replay()
		if len(events) > 0 {
			s.StartedAt = events[0].Timestamp
			s.UpdatedAt = events[len(events)-1].Timestamp
		}
		summaries = append(summaries, s)
	}
	sort.Slice(summaries, func(i, j int) bool {
		return summaries[i].UpdatedAt.After(summaries[j].UpdatedAt)
	})
	return summaries, nil
}

// ResolveRunID looks up a run by friendly name or internal run ID. It returns
// the internal run ID (directory name) when found. The input may be a friendly
// name stored in the run_started event or the internal ID itself.
func ResolveRunID(rootDir, id string) (string, error) {
	if id == "" {
		return "", errors.New("orchestrator: run id is empty")
	}
	summaries, err := ListRuns(rootDir)
	if err != nil {
		return "", err
	}
	for _, s := range summaries {
		if s.RunID == id {
			return s.RunID, nil
		}
	}
	for _, s := range summaries {
		if s.Name == id {
			return s.RunID, nil
		}
	}
	return "", fmt.Errorf("orchestrator: run %q not found", id)
}

// GenerateRunName returns a friendly name that is not currently in use among
// the runs under rootDir. If rootDir cannot be read, it still returns a name
// (unique generation is best-effort in that case).
func GenerateRunName(rootDir string) string {
	summaries, err := ListRuns(rootDir)
	if err != nil {
		return internal.FriendlyName()
	}
	taken := make(map[string]bool, len(summaries))
	for _, s := range summaries {
		if s.Name != "" {
			taken[s.Name] = true
		}
	}
	return internal.FriendlyNameUnique(taken)
}
