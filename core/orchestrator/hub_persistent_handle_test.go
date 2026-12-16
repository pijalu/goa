// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestHubLoop_OrchestratorHandlePersistsAcrossTurns pins C1: the hub loop
// acquires the orchestrator handle ONCE per run and drives every turn on it,
// so the same agent (same conversation, same provider cache namespace) serves
// planning and synthesis instead of cold-starting a fresh agent per turn.
// Consequences asserted: the factory builds the orchestrator once, both
// turns' agent_started carry the same AgentID, each turn's agent_finished
// text is exactly that turn's answer, and the goal is billed per-turn deltas
// (not the cumulative total twice).
func TestHubLoop_OrchestratorHandlePersistsAcrossTurns(t *testing.T) {
	builds := &persistentBuildCounts{}
	var rt *Runtime
	factory := persistentHandleFactory(&rt, builds)
	rt = newHubRuntime(t, factory)
	rt.SetIDGenerator(func() string { return "run-persist" })

	lifecycle := collectOrchLifecycle(rt)
	binder := &fakeGoalBinder{}
	rt.SetGoalBinder(binder)
	rt.SetGoalID("goal-1")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := rt.Run(ctx, "OBJ persist"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	starts, texts := lifecycle.wait(t)

	if builds.orch != 1 {
		t.Errorf("orchestrator built %d times, want 1 (persistent handle)", builds.orch)
	}
	if builds.coder != 1 {
		t.Errorf("coder built %d times, want 1", builds.coder)
	}
	if len(starts) != 2 {
		t.Fatalf("orchestrator agent_started events = %v, want 2 turns", starts)
	}
	if starts[0] != starts[1] {
		t.Errorf("turns used different handles: %v", starts)
	}
	if len(texts) != 2 || texts[0] != "PLANNING-NOTE" || texts[1] != "FINAL-ANSWER" {
		t.Errorf("per-turn finished texts = %q, want [PLANNING-NOTE FINAL-ANSWER] (no cross-turn concatenation)", texts)
	}
	// Two orchestrator turns × 100 + coder 20 = 220; double-billing the
	// cumulative total on turn 2 would report 320.
	if binder.tokens != 220 {
		t.Errorf("goal billed %d tokens, want 220 (per-turn deltas)", binder.tokens)
	}
}

// persistentBuildCounts counts factory builds per role (guarded by mu).
type persistentBuildCounts struct {
	mu          sync.Mutex
	orch, coder int
}

// persistentHandleFactory builds a two-turn hub run: the orchestrator
// delegates on turn 1 (planning prompt) and answers on turn 2 ("Specialist
// outputs" continuation); the coder reports WORK-DONE. Every orchestrator turn
// costs 100 tokens so double-billing would show up in the goal binder.
func persistentHandleFactory(rtP **Runtime, builds *persistentBuildCounts) AgentFactory {
	return func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		builds.mu.Lock()
		switch role {
		case "orchestrator":
			builds.orch++
		case "coder":
			builds.coder++
		}
		builds.mu.Unlock()
		switch role {
		case "orchestrator":
			h.Run = func(ctx context.Context, prompt string) error {
				h.Stats.AddUsage(60, 40, 0, 0)
				if strings.Contains(prompt, "Specialist outputs") {
					h.AppendMessage("FINAL-ANSWER")
					return nil
				}
				h.AppendMessage("PLANNING-NOTE")
				_, err := (*rtP).DelegateAsync(ctx, "coder", "do the work", AcquireOptions{})
				return err
			}
		case "coder":
			h.Run = func(context.Context, string) error {
				h.Stats.AddUsage(10, 10, 0, 0)
				h.AppendMessage("WORK-DONE")
				return nil
			}
		}
		return h, nil
	}
}

// orchLifecycle records the orchestrator's agent_started ids and
// agent_finished texts from the run's event bus.
type orchLifecycle struct {
	mu     sync.Mutex
	starts []string
	texts  []string
	done   chan struct{}
}

// collectOrchLifecycle drains the runtime's event bus (closed at run end) and
// returns the collector; call wait after Run returns.
func collectOrchLifecycle(rt *Runtime) *orchLifecycle {
	c := &orchLifecycle{done: make(chan struct{})}
	go func() {
		defer close(c.done)
		for ev := range rt.Events() {
			if ev.Role != "orchestrator" {
				continue
			}
			c.mu.Lock()
			switch ev.Type {
			case EventAgentStarted:
				c.starts = append(c.starts, ev.AgentID)
			case EventAgentFinished:
				c.texts = append(c.texts, stringVal(ev.Payload, "text"))
			}
			c.mu.Unlock()
		}
	}()
	return c
}

// wait blocks until the bus is closed and returns a snapshot of the records.
func (c *orchLifecycle) wait(t *testing.T) (starts, texts []string) {
	t.Helper()
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
		t.Fatal("event bus not closed after run")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.starts...), append([]string(nil), c.texts...)
}
