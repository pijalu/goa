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
	var mu sync.Mutex
	var orchBuilds, coderBuilds int
	var orchStarts, finishedTexts []string

	var rt *Runtime
	factory := func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		mu.Lock()
		switch role {
		case "orchestrator":
			orchBuilds++
		case "coder":
			coderBuilds++
		}
		mu.Unlock()
		switch role {
		case "orchestrator":
			h.Run = func(ctx context.Context, prompt string) error {
				// Every turn costs 100 tokens so double-billing would show up
				// in the goal binder's total.
				h.Stats.AddUsage(60, 40, 0, 0)
				if !strings.Contains(prompt, "Specialist outputs") {
					// Turn 1 (planning prompt): delegate, no final answer yet.
					h.AppendMessage("PLANNING-NOTE")
					_, err := rt.DelegateAsync(ctx, "coder", "do the work", AcquireOptions{})
					return err
				}
				h.AppendMessage("FINAL-ANSWER")
				return nil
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
	rt = newHubRuntime(t, factory)
	rt.SetIDGenerator(func() string { return "run-persist" })

	events := rt.Events()
	collected := make(chan struct{})
	go func() {
		defer close(collected)
		for ev := range events {
			mu.Lock()
			switch ev.Type {
			case EventAgentStarted:
				if ev.Role == "orchestrator" {
					orchStarts = append(orchStarts, ev.AgentID)
				}
			case EventAgentFinished:
				if ev.Role == "orchestrator" {
					finishedTexts = append(finishedTexts, stringVal(ev.Payload, "text"))
				}
			}
			mu.Unlock()
		}
	}()

	binder := &fakeGoalBinder{}
	rt.SetGoalBinder(binder)
	rt.SetGoalID("goal-1")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := rt.Run(ctx, "OBJ persist"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	select {
	case <-collected:
	case <-time.After(5 * time.Second):
		t.Fatal("event bus not closed after run")
	}

	mu.Lock()
	defer mu.Unlock()
	if orchBuilds != 1 {
		t.Errorf("orchestrator built %d times, want 1 (persistent handle)", orchBuilds)
	}
	if coderBuilds != 1 {
		t.Errorf("coder built %d times, want 1", coderBuilds)
	}
	if len(orchStarts) != 2 {
		t.Fatalf("orchestrator agent_started events = %v, want 2 turns", orchStarts)
	}
	if orchStarts[0] != orchStarts[1] {
		t.Errorf("turns used different handles: %v", orchStarts)
	}
	if len(finishedTexts) != 2 || finishedTexts[0] != "PLANNING-NOTE" || finishedTexts[1] != "FINAL-ANSWER" {
		t.Errorf("per-turn finished texts = %q, want [PLANNING-NOTE FINAL-ANSWER] (no cross-turn concatenation)", finishedTexts)
	}
	// Two orchestrator turns × 100 + coder 20 = 220; double-billing the
	// cumulative total on turn 2 would report 320.
	if binder.tokens != 220 {
		t.Errorf("goal billed %d tokens, want 220 (per-turn deltas)", binder.tokens)
	}
}
