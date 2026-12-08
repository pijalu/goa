// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package agentic

import (
	"context"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider"
)

// A model that names a searchable (withheld) tool in text must be able to run
// it WITHOUT a proxy hop: the `tool` primitive reaches every registered tool by
// name, so a correctly spelled call is the same request in a different channel.
// Gating the healed path on the wire surface alone would reject it, which is
// what the counterfactual below pins.
func TestHealDirectCallAllowsWithheldTool(t *testing.T) {
	agent := newWithholdProbeAgent()
	name := withheldProbeNames()[0]

	// Counterfactual: the wire surface does not carry a withheld tool's name.
	strict := NewToolLoopController(agent.reg.Schemas(), agent.reg.LoopHints(), true, agent.proxyTarget)
	if got := strict.PrepareCall(name, `{}`, "call-1"); got.Action != ActionDisabled {
		t.Fatalf("precondition: withheld %s on the wire surface PrepareCall = %v, want ActionDisabled", name, got.Action)
	}

	agent.SetAutoHealToolCalls(true)
	healed := NewToolLoopController(agent.reg.ExecutableSchemas(), agent.reg.LoopHints(), true, agent.proxyTarget)
	if got := healed.PrepareCall(name, `{}`, "call-2"); got.Action != ActionExecute {
		t.Errorf("fix-tool-calls: %s PrepareCall = %v, want ActionExecute", name, got.Action)
	}
	if !agent.registeredToolName(name) {
		t.Errorf("registeredToolName(%s) = false for a registered tool", name)
	}
}

// runTool has no deferral redirect any more: a withheld tool is registered, so
// it executes directly whatever channel named it (bugs.md B57 stage 3).
func TestDirectCallExecutesWithheldTool(t *testing.T) {
	agent := newWithholdProbeAgent()
	name := withheldProbeNames()[0]

	if _, err := agent.runTool(context.Background(), toolHop{name: name, input: `{}`}); err != nil {
		t.Errorf("runTool(%s) = %v, want execution: a withheld tool is registered, not locked", name, err)
	}
	// A nested proxy dispatch behaves identically: withholding is a wire-surface
	// decision, not an execution gate, so chain depth is irrelevant to it.
	ctx := WithToolDepth(context.Background(), 1)
	if _, err := agent.runTool(ctx, toolHop{name: withheldProbeNames()[1], input: `{}`}); err != nil {
		t.Errorf("nested dispatch of %s = %v, want execution", withheldProbeNames()[1], err)
	}
}

// Passing a name that is not registered at all must stay an error: widening the
// callable set is not a licence to invent tools.
func TestHealDirectCallStillRejectsUnknownTool(t *testing.T) {
	agent := newWithholdProbeAgent()
	agent.SetAutoHealToolCalls(true)

	if agent.registeredToolName("definitely-not-a-tool") {
		t.Error("registeredToolName accepted an unregistered name")
	}
	if _, err := agent.runTool(context.Background(), toolHop{name: "definitely-not-a-tool", input: `{}`}); err == nil ||
		!strings.Contains(err.Error(), "unknown tool") {
		t.Errorf("runTool(unknown) = %v, want an unknown-tool error", err)
	}
}

// newWithholdProbeAgent builds an agent whose registry withholds some tools, so
// the split between the wire surface and the executable set is real.
func newWithholdProbeAgent() *Agent {
	return NewAgent(Config{
		Model:        testModel(provider.Api("test-withhold-probe")),
		SystemPrompt: "test",
		Tools:        withholdProbeTools(),
	})
}

// withheldProbeNames returns the names whose schemas the wire surface
// withholds, in registration order.
func withheldProbeNames() []string {
	var names []string
	for _, tl := range withholdProbeTools() {
		if d, ok := tl.(Deferred); ok && d.Deferred() {
			names = append(names, tl.Schema().Name)
		}
	}
	return names
}

// withholdProbeTools builds a tool set large enough to activate withholding
// (WithholdThreshold deferred-eligible tools) plus two always-declared tools.
func withholdProbeTools() []Tool {
	return []Tool{
		&probeTool{name: "probe_declared_a"},
		&probeTool{name: "probe_declared_b"},
		&probeTool{name: "probe_withheld_a", withheld: true},
		&probeTool{name: "probe_withheld_b", withheld: true},
	}
}

// probeTool is a minimal tool; withheld marks it Deferred so its schema stays
// off the wire surface while it remains executable by name.
type probeTool struct {
	BaseTool
	name     string
	withheld bool
}

func (p *probeTool) Schema() ToolSchema {
	return ToolSchema{
		Name:        p.name,
		Description: "probe tool",
		Schema: map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
	}
}

func (p *probeTool) Execute(string) (string, error) { return p.name + " ran", nil }

func (p *probeTool) Deferred() bool { return p.withheld }
