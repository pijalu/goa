// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/testenv"
)

// TestDefaultConfigYAML verifies embedded defaults can be loaded.
func TestDefaultConfigYAML(t *testing.T) {
	yaml, err := DefaultConfigYAML()
	if err != nil {
		t.Fatalf("DefaultConfigYAML returned error: %v", err)
	}
	if yaml == "" {
		t.Fatal("DefaultConfigYAML returned empty")
	}
	if !containsStr(yaml, "yolo") {
		t.Error("Default config should contain yolo mode")
	}
	if !containsStr(yaml, "dark") {
		t.Error("Default config should contain dark theme")
	}
}

// TestDefaultConfig_AutoHealToolCalls verifies the embedded default ships
// tool call fixing ON: auto-healing malformed XML tool calls keeps turns
// progressing everywhere (local models need it; remote models never emit
// malformed calls, so it is a no-op for them).
func TestDefaultConfig_AutoHealToolCalls(t *testing.T) {
	// Isolate from the developer's real ~/.goa/config.yaml: this test asserts
	// the SHIPPED default, and home pins are legitimate overrides (they flow
	// through mergeExecution since the AutoHealToolCalls persistence fix).
	home := t.TempDir()
	testenv.Home(t, home)
	t.Setenv("USERPROFILE", home)
	loader := NewCascadeLoader(t.TempDir(), "", nil)
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if !cfg.Execution.AutoHealToolCalls {
		t.Errorf("Execution.AutoHealToolCalls = false, want true")
	}
}

func TestDefaultConfig_ReadFileFuzzyMatch(t *testing.T) {
	loader := NewCascadeLoader(t.TempDir(), "", nil)
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Tools.ReadFile.FuzzyMatch == nil || !*cfg.Tools.ReadFile.FuzzyMatch {
		t.Errorf("Tools.ReadFile.FuzzyMatch = %v, want true", cfg.Tools.ReadFile.FuzzyMatch)
	}
}

func TestDefaultConfig_ContextCompressionMaxTokensAuto(t *testing.T) {
	// Isolate from the user's home config so only embedded defaults matter.
	testenv.Home(t, t.TempDir())
	loader := NewCascadeLoader(t.TempDir(), "", nil)
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if !cfg.ContextCompression.EnabledValue() {
		t.Fatalf("ContextCompression.EnabledValue() = false, want true")
	}
	if cfg.ContextCompression.MaxTokens != 0 {
		t.Errorf("ContextCompression.MaxTokens = %d, want 0 (auto)", cfg.ContextCompression.MaxTokens)
	}
}

// TestDefaultConfig_MCPToolEnabled verifies the mcp tool (agent-mcp MCP
// bridge, B46) is opt-OUT: enabled by the embedded default config as a direct
// non-deferred tool; users disable it explicitly via tools.enabled.mcp: false.
func TestDefaultConfig_MCPToolEnabled(t *testing.T) {
	testenv.Home(t, t.TempDir())
	loader := NewCascadeLoader(t.TempDir(), "", nil)
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if !cfg.Tools.Enabled.AgentMCP {
		t.Errorf("Tools.Enabled.AgentMCP = false, want true (mcp is opt-out)")
	}
}

// TestDefaultConfig_BashShell pins the B48 default: tools.bash.shell is
// "bash" — commands run bash regardless of the account's login shell;
// "user" is an explicit opt-in.
func TestDefaultConfig_BashShell(t *testing.T) {
	testenv.Home(t, t.TempDir())
	loader := NewCascadeLoader(t.TempDir(), "", nil)
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Tools.Bash.Shell != "bash" {
		t.Errorf("Tools.Bash.Shell = %q, want %q (B48 default)", cfg.Tools.Bash.Shell, "bash")
	}
}

// TestDefaultConfig_MinimalToolSet pins the default tool set:
// ON by default — bash/edit/write/read (ungated core), goal, lsp,
// webfetch (stays), mcp, bg_exec. OFF by default — python, terminals,
// run_code, verify, todo_list, schedule, session, and the other opt-in
// tools. smartsearch is gated separately (tools.smartsearch.enabled) and
// also ships off.
func TestDefaultConfig_MinimalToolSet(t *testing.T) {
	testenv.Home(t, t.TempDir())
	loader := NewCascadeLoader(t.TempDir(), "", nil)
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	on := map[string]bool{
		"goal":     cfg.Tools.Enabled.Goal,
		"lsp":      cfg.Tools.Enabled.LSP,
		"webfetch": cfg.Tools.Enabled.WebFetch,
		"mcp":      cfg.Tools.Enabled.AgentMCP,
		"bg_exec":  cfg.Tools.Enabled.BGExec,
	}
	for name, got := range on {
		if !got {
			t.Errorf("tools.enabled.%s = false, want true (minimal-set default)", name)
		}
	}
	if cfg.Tools.Enabled.ClarifyDisabled {
		t.Errorf("tools.enabled.clarify_disabled = true, want false (ask_user_question default on)")
	}
	if !cfg.Tools.ImageGeneration.ImageGenEnabled() {
		t.Errorf("tools.image_generation.enabled = false, want true")
	}
	off := map[string]bool{
		"python":         cfg.Tools.Enabled.PythonEnabled,
		"terminals":      cfg.Tools.Enabled.Terminals,
		"run_code":       cfg.Tools.Enabled.RunCode,
		"verify":         cfg.Tools.Enabled.Verify,
		"todo_list":      cfg.Tools.Enabled.Todo,
		"schedule":       cfg.Tools.Enabled.Schedule,
		"session":        cfg.Tools.Enabled.Session,
		"memento":        cfg.Tools.Enabled.Memento,
		"request_review": cfg.Tools.Enabled.RequestReview,
		"ssh_bash":       cfg.Tools.Enabled.SSHBash,
		"agent":          cfg.Tools.Enabled.Agent,
		"agent_swarm":    cfg.Tools.Enabled.AgentSwarm,
		"goa":            cfg.Tools.Enabled.Goa,
		"delegate_to":    cfg.Tools.Enabled.DelegateTo,
	}
	for name, got := range off {
		if got {
			t.Errorf("tools.enabled.%s = true, want false (minimal-set default)", name)
		}
	}
	if cfg.Tools.SmartSearch.Enabled {
		t.Errorf("tools.smartsearch.enabled = true, want false (minimal-set default)")
	}
}

// TestDefaultThemeYAML verifies built-in themes exist.
func TestDefaultThemeYAML(t *testing.T) {
	dark := DefaultThemeYAML("dark")
	if dark == "" {
		t.Fatal("Dark theme YAML should not be empty")
	}
	if !containsStr(dark, "thinking_border") {
		t.Error("Dark theme should contain thinking_border token")
	}

	light := DefaultThemeYAML("light")
	if light == "" {
		t.Fatal("Light theme YAML should not be empty")
	}

	nonexistent := DefaultThemeYAML("nonexistent")
	if nonexistent != "" {
		t.Error("Non-existent theme should return empty")
	}
}

// TestDefaultSkillDirs verifies the default skill directories include
// ~/.agents/skills/ and $PWD/.agents/skills/.
func TestDefaultSkillDirs(t *testing.T) {
	dirs := DefaultSkillDirs("/tmp/test-project")
	if len(dirs) == 0 {
		t.Fatal("DefaultSkillDirs returned empty list")
	}
	// Check that .agents/skills is in the returned dirs
	foundAgents := false
	for _, d := range dirs {
		if strings.Contains(d, ".agents") && strings.Contains(d, "skills") {
			foundAgents = true
			break
		}
	}
	if !foundAgents {
		t.Errorf("Expected a directory containing '.agents/skills', got %v", dirs)
	}
	// Check project-scoped dir is present
	wantProject := filepath.Join("/tmp/test-project", ".agents", "skills")
	foundProject := false
	for _, d := range dirs {
		if d == wantProject {
			foundProject = true
			break
		}
	}
	if !foundProject {
		t.Errorf("Expected project dir %q in dirs, got %v", wantProject, dirs)
	}
}

// TestDefaultConfig_VerifyToolEnabled verifies the verify tool is opt-OUT:
// enabled via the embedded config — but is opt-in per the tuned default
// adoption: users enable it via /tools when they want machine verification.
func TestDefaultConfig_VerifyToolEnabled(t *testing.T) {
	testenv.Home(t, t.TempDir())
	loader := NewCascadeLoader(t.TempDir(), "", nil)
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Tools.Enabled.Verify {
		t.Errorf("Tools.Enabled.Verify = true, want false (opt-in per tuned default)")
	}
}

// TestDefaultConfig_AgentDrivenToolsEnabled verifies the agent-driven
// companion tools (request_review, delegate_to) are OFF in the embedded
// default (tuned adoption). Companion mode arms them at runtime via the
// companion-active override in registerAgentDrivenTools, so a user who turns
// companion on still gets the tools regardless of the persisted default.
func TestDefaultConfig_AgentDrivenToolsEnabled(t *testing.T) {
	testenv.Home(t, t.TempDir())
	loader := NewCascadeLoader(t.TempDir(), "", nil)
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Tools.Enabled.RequestReview {
		t.Errorf("Tools.Enabled.RequestReview = true, want false (opt-in per tuned default)")
	}
	if cfg.Tools.Enabled.DelegateTo {
		t.Errorf("Tools.Enabled.DelegateTo = true, want false (opt-in per tuned default)")
	}
}

// TestDefaultConfig_PythonToolEnabled verifies the python tool is opt-IN:
// disabled by the embedded default per the B46 minimal default tool set
// (bash, edit/write/read, goals, todos, webfetch, mcp); users enable it via
// /tools or tools.enabled.python: true.
func TestDefaultConfig_PythonToolEnabled(t *testing.T) {
	testenv.Home(t, t.TempDir())
	loader := NewCascadeLoader(t.TempDir(), "", nil)
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Tools.Enabled.PythonEnabled {
		t.Errorf("Tools.Enabled.PythonEnabled = true, want false (minimal-set default)")
	}
}

// TestDefaultConfig_StripANSI pins the default for ANSI cleanup: untrusted
// tool output must have escape sequences removed unless the user opts out.
func TestDefaultConfig_StripANSI(t *testing.T) {
	testenv.Home(t, t.TempDir())
	loader := NewCascadeLoader(t.TempDir(), "", nil)
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if !cfg.Tools.StripANSIEnabled() {
		t.Error("Tools.StripANSIEnabled() = false, want true by default")
	}
	if cfg.Tools.StripANSI == nil || !*cfg.Tools.StripANSI {
		t.Errorf("Tools.StripANSI = %v, want explicit true from embedded default", cfg.Tools.StripANSI)
	}
}

// TestCascadeStripANSIDisable verifies a user config can opt out of ANSI
// stripping and that the higher cascade layer wins.
func TestCascadeStripANSIDisable(t *testing.T) {
	homeDir, projectDir, cleanup := setupTestConfig(t)
	defer cleanup()
	testenv.Home(t, homeDir)
	writeConfig(t, homeDir+"/.goa/config.yaml", "tools:\n  strip_ansi: false\n")

	cfg, err := NewCascadeLoader(projectDir, "", nil).Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Tools.StripANSIEnabled() {
		t.Error("Tools.StripANSIEnabled() = true, want false from home config")
	}
}
