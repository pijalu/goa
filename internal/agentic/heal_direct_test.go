// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package agentic

import (
	"context"
	"strings"
	"testing"
)

// With fix-tool-calls enabled a model that names a searchable (deferred) tool in
// text must be able to run it WITHOUT routing through a loader or a proxy hop:
// the `tool` primitive reaches every registered tool by name, so a correctly
// spelled call is the same request in a different channel. The counterfactual is
// pinned first: gating on the wire/loaded view disables the call.
func TestHealDirectCallAllowsUnloadedToolWhenAutoHealOn(t *testing.T) {
	agent := newDeferralProbeAgent(deferralProbeTools())
	name := deferredProbeNames()[0]

	// Counterfactual: the execution-side view alone does not know the name.
	strict := NewToolLoopController(agent.reg.CallableSchemas(), agent.reg.LoopHints(), true, agent.proxyTarget)
	if got := strict.PrepareCall(name, `{}`, "call-1"); got.Action != ActionDisabled {
		t.Fatalf("precondition: unloaded %s PrepareCall = %v, want ActionDisabled", name, got.Action)
	}

	agent.SetAutoHealToolCalls(true)
	healed := NewToolLoopController(agent.healCallableSchemas(), agent.reg.LoopHints(), true, agent.proxyTarget)
	if got := healed.PrepareCall(name, `{}`, "call-2"); got.Action != ActionExecute {
		t.Errorf("fix-tool-calls: %s PrepareCall = %v, want ActionExecute", name, got.Action)
	}
	if !agent.registeredToolName(name) {
		t.Errorf("registeredToolName(%s) = false with fix-tool-calls enabled", name)
	}
}

// The gate that rejects unloaded deferred tools must not reject the two
// sanctioned channels, and must keep rejecting everything else.
func TestHealDirectCallExecutesUnloadedToolWhenAutoHealOn(t *testing.T) {
	agent := newDeferralProbeAgent(deferralProbeTools())
	name := deferredProbeNames()[0]

	if _, err := agent.runTool(context.Background(), toolHop{name: name, input: `{}`}); err == nil ||
		!strings.Contains(err.Error(), "deferred") {
		t.Fatalf("precondition: unloaded %s runTool = %v, want the deferred redirect", name, err)
	}

	agent.SetAutoHealToolCalls(true)
	if _, err := agent.runTool(context.Background(), toolHop{name: name, input: `{}`}); err != nil {
		t.Errorf("fix-tool-calls: runTool(%s) = %v, want execution", name, err)
	}
}

// A nested proxy dispatch carries chain depth > 0. It names the tool in its
// arguments, which IS discovery, so the loader redirect does not apply (with
// fix-tool-calls off, otherwise the proxy would be useless until a load).
func TestNestedProxyDispatchBypassesDeferredGate(t *testing.T) {
	agent := newDeferralProbeAgent(deferralProbeTools())
	name := deferredProbeNames()[1]

	if agent.AutoHealEnabled() {
		t.Fatal("precondition: auto-heal must be off for this test")
	}
	ctx := WithToolDepth(context.Background(), 1)
	if _, err := agent.runTool(ctx, toolHop{name: name, input: `{}`}); err != nil {
		t.Errorf("nested dispatch of %s = %v, want execution", name, err)
	}
}

// Passing a name that is not registered at all must stay an error, even with
// fix-tool-calls enabled: widening the callable set is not a licence to invent
// tools.
func TestHealDirectCallStillRejectsUnknownTool(t *testing.T) {
	agent := newDeferralProbeAgent(deferralProbeTools())
	agent.SetAutoHealToolCalls(true)

	if agent.registeredToolName("definitely-not-a-tool") {
		t.Error("registeredToolName accepted an unregistered name")
	}
	if _, err := agent.runTool(context.Background(), toolHop{name: "definitely-not-a-tool", input: `{}`}); err == nil {
		t.Error("runTool executed an unregistered tool")
	}
}
