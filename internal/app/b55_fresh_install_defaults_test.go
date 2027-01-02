// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/tools"
)

// freshInstallConfig loads the cascade a fresh install resolves to: a
// sandboxed GOA_HOME with no ~/.goa config and a project dir with no .goa
// layer, so the embedded defaults are the only source (bugs.md B55).
func freshInstallConfig(t *testing.T) *config.Config {
	t.Helper()
	t.Setenv("GOA_HOME", t.TempDir())
	cfg, err := config.NewCascadeLoader(t.TempDir(), "", nil).Load()
	if err != nil {
		t.Fatalf("load fresh-install cascade: %v", err)
	}
	return cfg
}

// freshInstallRegistry runs the production boot registration path over the
// fresh-install config (registerTools plus the session/goal-adjacent
// registrations subsystems.go makes) — not a re-implementation.
func freshInstallRegistry(t *testing.T, cfg *config.Config) *tools.ToolRegistry {
	t.Helper()
	sessionStore := core.NewSessionStore(t.TempDir())
	reg := tools.NewToolRegistry()
	registerTools(reg, nil, nil, t.TempDir(), cfg, nil, false)
	registerWebFetchTool(reg, sessionStore, cfg, t.TempDir())
	registerSessionQueryTools(reg, sessionStore, cfg)
	return reg
}

// TestFreshInstall_FlagsPinsDefaultOnAndOff pins layer 1: the fresh config
// itself carries the default pins (mcp default-ON per B46, lsp default-ON,
// smartsearch off, todo_list default-OFF, the rest of the default-ON set
// intact).
func TestFreshInstall_FlagsPinsDefaultOnAndOff(t *testing.T) {
	cfg := freshInstallConfig(t)

	if !cfg.Tools.Enabled.AgentMCP {
		t.Error("fresh install tools.enabled.mcp = false, want true (B46 default-ON)")
	}
	if !cfg.Tools.Enabled.LSP {
		t.Error("fresh install tools.enabled.lsp = false, want true (default-ON)")
	}
	if cfg.Tools.SmartSearch.Enabled {
		t.Error("fresh install tools.smartsearch.enabled = true, want false (minimal default set)")
	}
	if !cfg.Tools.Enabled.WebFetch || !cfg.Tools.Enabled.Goal {
		t.Error("fresh install lost the default-ON webfetch/goal flags")
	}
	if cfg.Tools.Enabled.Todo {
		t.Error("fresh install tools.enabled.todo_list = true, want false (default-OFF)")
	}
}

// TestFreshInstall_RegistryMatchesDefaultToolSet pins layer 2: the non-headless
// boot registration path over the fresh config registers the default-on tools
// gated by config alone (mcp, webfetch, lsp, bg_exec, ask_user_question) and
// none of the tools that ship off by default. goal is registered
// unconditionally and generate_image by provider capability in subsystem
// assembly; their switches are pinned in
// TestFreshInstall_FlagsPinsDefaultOnAndOff.
func TestFreshInstall_RegistryMatchesDefaultToolSet(t *testing.T) {
	cfg := freshInstallConfig(t)
	reg := freshInstallRegistry(t, cfg)

	for _, present := range []string{"mcp", "webfetch", "lsp", "bg_exec", "ask_user_question"} {
		if _, ok := reg.Get(present); !ok {
			t.Errorf("fresh install did not register %q (default-ON)", present)
		}
	}
	for _, absent := range []string{
		"smartsearch", "python", "run_code", "terminals", "verify",
		"ssh_bash", "memento", "todo_list", "session_search",
		"session_event_read", "schedule_create", "schedule_delete",
		"schedule_list", "agent", "agent_swarm", "goa",
	} {
		if _, ok := reg.Get(absent); ok {
			t.Errorf("fresh install registered %q — it ships off by default", absent)
		}
	}
}

// TestFreshInstall_DefaultMetadataMirrorsFlags pins layer 3: the Default
// flags /config and /docs render must agree with the fresh-install reality. The
// shipped state is read from each tool's own switch (ConfigurableTool.FlagPath),
// so the shapes the old per-tool branches covered — tools.enabled.<name>,
// tools.enabled.clarify_disabled inverted, and the own-section switches
// (tools.smartsearch.enabled, tools.image_generation.enabled) — are all pinned
// without a name list that goes stale the moment a tool gains its own section.
func TestFreshInstall_DefaultMetadataMirrorsFlags(t *testing.T) {
	cfg := freshInstallConfig(t)

	for _, ct := range tools.ConfigurableTools() {
		stored, stated := config.BoolFlag(cfg, ct.FlagPath())
		if !stated {
			t.Errorf("fresh install states no value at %q for %q", ct.FlagPath(), ct.Name)
			continue
		}
		if want := ct.FlagValue(stored); ct.Default != want {
			t.Errorf("ConfigurableTools %q Default=%v disagrees with the fresh-install flag %s=%v",
				ct.Name, ct.Default, ct.FlagPath(), stored)
		}
	}
}
