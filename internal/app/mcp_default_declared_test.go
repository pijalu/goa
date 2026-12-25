// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"testing"

	"github.com/pijalu/goa/config"
	commands "github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/tools"
)

// wireToolNamesOf returns the tool schema names a provider request actually
// declares for the agent's current tool set (mirrors Agent.SetTools).
func wireToolNamesOf(t *testing.T, h *configMenuHarness) []string {
	t.Helper()
	agent := h.subs.agentMgr.CurrentAgent()
	if agent == nil {
		t.Fatal("no current agent")
	}
	schemas := agentic.NewToolRegistry(agent.Tools()).Schemas()
	out := make([]string, 0, len(schemas))
	for _, s := range schemas {
		out = append(out, s.Name)
	}
	return out
}

// TestMCPOnByDefaultOnLiveWireSurfaceAndToggleOptOut boots a real default
// cascade config on the real AgentManager + tool factory wiring and verifies:
//  1. mcp is declared directly on the wire tool surface from the start.
//  2. ApplyToolToggle(mcp, false) removes mcp from both the registry and wire.
//  3. ApplyToolToggle(mcp, true) restores mcp directly on the wire.
//  4. tools.enabled.mcp=false at boot prevents mcp registration entirely.
func TestMCPOnByDefaultOnLiveWireSurfaceAndToggleOptOut(t *testing.T) {
	cfg, err := config.NewCascadeLoader(t.TempDir(), "", nil).Load()
	if err != nil {
		t.Fatalf("load default config: %v", err)
	}
	if !cfg.Tools.Enabled.AgentMCP {
		t.Fatal("precondition: tools.enabled.mcp must default to true")
	}

	// Build the real runtime-registered default tool set (lsp, webfetch, mcp all
	// enabled by default) so deferral partitioning is active at session start.
	reg := tools.NewToolRegistry()
	registerTools(reg, nil, nil, t.TempDir(), cfg, nil, false)
	startTools := reg.All()
	if _, ok := reg.Get("mcp"); !ok {
		t.Fatal("registerTools with default config must register mcp")
	}

	h := newConfigMenuHarness(t, cfg, startTools...)
	if !toolNamesContain(h.agentToolNames(), "mcp") {
		t.Fatalf("mcp not registered on running agent: %v", h.agentToolNames())
	}
	wire := wireToolNamesOf(t, h)
	if !toolNamesContain(wire, "mcp") {
		t.Errorf("initial wire tools = %v, want mcp declared directly on wire by default", wire)
	}
	if !toolNamesContain(wire, "read") || !toolNamesContain(wire, "bash") {
		t.Errorf("initial wire tools missing core tools: %v", wire)
	}

	outcome, err := commands.ApplyToolToggle(h.ctx, "mcp", false)
	if err != nil {
		t.Fatalf("ApplyToolToggle(mcp, false): %v", err)
	}
	if outcome != commands.ToolToggleApplied {
		t.Fatalf("ApplyToolToggle(mcp, false) outcome = %v, want ToolToggleApplied", outcome)
	}
	if toolNamesContain(h.agentToolNames(), "mcp") {
		t.Errorf("after mcp off, mcp still in agent tools: %v", h.agentToolNames())
	}
	if toolNamesContain(wireToolNamesOf(t, h), "mcp") {
		t.Errorf("after mcp off, mcp still in wire tools: %v", wireToolNamesOf(t, h))
	}

	outcome, err = commands.ApplyToolToggle(h.ctx, "mcp", true)
	if err != nil {
		t.Fatalf("ApplyToolToggle(mcp, true): %v", err)
	}
	if outcome != commands.ToolToggleApplied {
		t.Fatalf("ApplyToolToggle(mcp, true) outcome = %v, want ToolToggleApplied", outcome)
	}
	if !toolNamesContain(wireToolNamesOf(t, h), "mcp") {
		t.Errorf("after mcp on, mcp not declared directly in wire tools: %v", wireToolNamesOf(t, h))
	}

	// Boot opt-out: tools.enabled.mcp=false must not register mcp at all.
	offCfg := cfg.DeepCopy()
	offCfg.Tools.Enabled.AgentMCP = false
	offReg := tools.NewToolRegistry()
	registerTools(offReg, nil, nil, t.TempDir(), offCfg, nil, false)
	if _, ok := offReg.Get("mcp"); ok {
		t.Error("tools.enabled.mcp=false still registered mcp in bootstrap registry")
	}
}
