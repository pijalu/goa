// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/event"
)

func TestOrchestrateCommand_Help(t *testing.T) {
	cmd := &OrchestrateCommand{Builder: &fakeBuilder{}, Active: orchestrator.NewActiveRuntime()}
	if cmd.ShortHelp() == "" {
		t.Error("ShortHelp should not be empty")
	}
	if cmd.LongHelp() == "" {
		t.Error("LongHelp should not be empty")
	}
	if cmd.Name() != "orchestrate" {
		t.Errorf("Name = %q, want orchestrate", cmd.Name())
	}
	if len(cmd.Aliases()) == 0 {
		t.Error("expected at least one alias (orch)")
	}
}

func TestOrchestrateCommand_Completion(t *testing.T) {
	cmd := &OrchestrateCommand{}
	comps := cmd.CompleteArgs(core.Context{}, "")
	if len(comps) == 0 {
		t.Fatal("expected completion entries")
	}
	haveNew := false
	for _, c := range comps {
		if c.Value == "new" {
			haveNew = true
		}
	}
	if !haveNew {
		t.Errorf("completion missing 'new'; got %+v", comps)
	}
}

// TestHandleOrchEvent_ForwardsLifecycleOnly pins the single-renderer rule:
// agent CONTENT (streamed text AND the delegated task) is shown by the view
// forwarder, so the command forwarder must not forward it again (each answer
// used to be rendered twice — once as a labelled block, once as "[role] text"
// lines). Lifecycle markers are system-sourced, one per turn for an agent
// that spans several turns (the persistent hub orchestrator).
func TestHandleOrchEvent_ForwardsLifecycleOnly(t *testing.T) {
	bus := event.MakeBus(8, 8, 64, 8)
	ctx := core.Context{EventBus: bus}
	cmd := &OrchestrateCommand{}
	starts := map[string]int{}

	// Turn 1 of a specialist: content, start with a task, finish.
	cmd.handleOrchEvent(ctx, nil, orchestrator.Event{Type: orchestrator.EventAgentMessage, Role: "coder",
		Payload: map[string]any{"text": "Done."}}, starts)
	cmd.handleOrchEvent(ctx, nil, orchestrator.Event{Type: orchestrator.EventAgentStarted, AgentID: "c-1", Role: "coder", Model: "deepseek",
		Payload: map[string]any{"task": "Create calc.py"}}, starts)
	cmd.handleOrchEvent(ctx, nil, orchestrator.Event{Type: orchestrator.EventAgentFinished, AgentID: "c-1", Role: "coder",
		Payload: map[string]any{"outcome": "ok", "text": "Done."}}, starts)
	// Same persistent agent, second turn.
	cmd.handleOrchEvent(ctx, nil, orchestrator.Event{Type: orchestrator.EventAgentStarted, AgentID: "c-1", Role: "coder", Model: "deepseek"}, starts)
	cmd.handleOrchEvent(ctx, nil, orchestrator.Event{Type: orchestrator.EventAgentFinished, AgentID: "c-1", Role: "coder",
		Payload: map[string]any{"outcome": "ok", "text": "Done again."}}, starts)

	assertLifecycleMarkers(t, drainInterAgent(bus), []string{"▶ coder (deepseek) started", "■ coder ok", "↻ coder · turn 2", "■ coder ok"})
}

// drainInterAgent returns every InterAgent message currently on the bus.
func drainInterAgent(bus *event.Bus) []event.InterAgent {
	var got []event.InterAgent
	for {
		select {
		case ce := <-bus.Chat:
			if ce.InterAgent != nil {
				got = append(got, *ce.InterAgent)
			}
		default:
			return got
		}
	}
}

// assertLifecycleMarkers: exactly the expected markers, in order, all
// system-sourced, and none of them agent content or a delegated task (those
// are rendered by the view forwarder).
func assertLifecycleMarkers(t *testing.T, got []event.InterAgent, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("InterAgent messages = %+v, want %v", got, want)
	}
	for i, m := range got {
		if m.Content != want[i] {
			t.Errorf("marker %d = %q, want %q", i, m.Content, want[i])
		}
		if strings.Contains(m.Content, "Done") || strings.Contains(m.Content, "Create calc.py") {
			t.Errorf("agent content/task forwarded by the command forwarder (duplicates the view forwarder): %q", m.Content)
		}
		if m.From != "system" {
			t.Errorf("lifecycle marker should be system-sourced, got from=%q: %q", m.From, m.Content)
		}
	}
}
