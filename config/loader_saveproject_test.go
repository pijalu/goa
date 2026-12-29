// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestSaveProjectConfig_PreservesOnDiskToolFlags is the regression test for
// the goal enable/disable flag reverting across sessions. /mode and /autonomy
// persist via SaveProjectConfig, which (before the fix) marshaled the whole
// in-memory config. A stale in-memory Tools.Enabled (e.g. goal flipped to true
// earlier in the session) was written back over the on-disk goal:false, so the
// next session reloaded goal:true. The save must be merge-preserving: only the
// caller's mode fields update; unrelated on-disk fields keep their values.
func TestSaveProjectConfig_PreservesOnDiskToolFlags(t *testing.T) {
	proj := t.TempDir()
	home := t.TempDir()
	mustMkdir(t, filepath.Join(proj, ".goa"))
	mustMkdir(t, filepath.Join(home, ".goa"))

	// On-disk project config: goal explicitly disabled.
	writeFile(t, filepath.Join(proj, ".goa", "config.yaml"),
		"tools:\n  enabled:\n    goal: false\n    agent: false\n")

	cl := NewCascadeLoader(proj, "", map[string]string{})
	cl.homeDir = home

	cfg, err := cl.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Tools.Enabled.Goal {
		t.Fatalf("precondition: goal should load false, got true")
	}

	// Simulate staleness: goal was toggled ON earlier in the session (in-memory
	// only), then the user ran /mode or /autonomy which calls SaveProjectConfig.
	cfg.Tools.Enabled.SetEnabled("goal", true)
	cfg.Tools.Enabled.SetEnabled("agent", true)
	// The caller's legitimate change: a new major mode (what /mode persists).
	cfg.Mode.Default.Major = "oracle"

	if err := cl.SaveProjectConfig(cfg); err != nil {
		t.Fatalf("SaveProjectConfig: %v", err)
	}

	// Reload and verify the on-disk goal:false was NOT clobbered by the stale
	// in-memory goal:true.
	reloaded, err := cl.Load()
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.Tools.Enabled.Goal {
		t.Errorf("goal flag clobbered: on-disk goal:false became %v after SaveProjectConfig with stale in-memory true", reloaded.Tools.Enabled.Goal)
	}
	if reloaded.Tools.Enabled.Agent {
		t.Errorf("agent flag clobbered: on-disk agent:false became %v after SaveProjectConfig", reloaded.Tools.Enabled.Agent)
	}
	// ...while the caller's mode change IS persisted (the save is scoped, not a
	// blanket no-op).
	if string(reloaded.Mode.Default.Major) != "oracle" {
		t.Errorf("mode change not persisted: Mode.Default.Major = %q, want oracle", reloaded.Mode.Default.Major)
	}
}

// TestSaveProjectConfig_NoExistingFile_WritesModeOnly is the regression test
// for the stale-project-config shadowing bug: when the project has
// no .goa/config.yaml yet, SaveProjectConfig must persist ONLY the mode
// section — the documented field scope of this entry point (/mode, /autonomy,
// autonomy-cycle hotkey). Previously it marshaled the ENTIRE merged in-memory
// config (embedded defaults + home-layer values) into the project layer,
// where those baked values silently shadowed every later home-config edit
// (e.g. the embedded default context_compression.strategy "micro" kept
// winning over the user's home-config "tool_elision" on every startup).
func TestSaveProjectConfig_NoExistingFile_WritesModeOnly(t *testing.T) {
	proj := t.TempDir()
	home := t.TempDir()
	mustMkdir(t, filepath.Join(home, ".goa"))

	cl := NewCascadeLoader(proj, "", map[string]string{})
	cl.homeDir = home

	cfg, err := cl.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	// Precondition: the merged in-memory config carries embedded defaults
	// (context_compression) — the values that must NOT be baked into the
	// project layer. The embedded default now sets hard 95 + hybrid on-error
	// (the legacy `strategy` is empty by default).
	if cfg.ContextCompression.Thresholds.HardPercent != 95 || cfg.ContextCompression.OnErrorStrategy == "" {
		t.Fatalf("precondition: embedded compression defaults should be set")
	}
	// The caller's legitimate change (what /mode and /autonomy persist).
	cfg.Mode.Default.Major = "oracle"

	if err := cl.SaveProjectConfig(cfg); err != nil {
		t.Fatalf("SaveProjectConfig: %v", err)
	}

	// The written file must contain ONLY the mode section: no merged
	// top-level sections that would shadow the home config on next load.
	raw, err := os.ReadFile(filepath.Join(proj, ".goa", "config.yaml"))
	if err != nil {
		t.Fatalf("read written project config: %v", err)
	}
	content := string(raw)
	for _, banned := range []string{
		"context_compression", "providers:", "models:", "tools:",
		"telegram:", "execution:", "active_model", "orchestrator:",
	} {
		if strings.Contains(content, banned) {
			t.Errorf("project config must not bake %q into the project layer, got:\n%s", banned, content)
		}
	}
	if !strings.Contains(content, "mode:") {
		t.Errorf("project config missing the mode section, got:\n%s", content)
	}

	// The caller's mode change round-trips, and compression still resolves
	// from the lower layers (nothing shadowed by the project file).
	reloaded, err := cl.Load()
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if string(reloaded.Mode.Default.Major) != "oracle" {
		t.Errorf("mode change not persisted: Mode.Default.Major = %q, want oracle", reloaded.Mode.Default.Major)
	}
	if reloaded.ContextCompression.Strategy != cfg.ContextCompression.Strategy {
		t.Errorf("compression strategy changed across save: %q -> %q (project layer must not restate it)",
			cfg.ContextCompression.Strategy, reloaded.ContextCompression.Strategy)
	}
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// TestSaveProjectConfig_SparseProjectFileDoesNotBakeAbsentSections is the
// regression test for live tool loss on /mode and /autonomy when a project
// already has a partial .goa/config.yaml (for example active_model + execution)
// without a tools: section, while home config enables tools (goal, agent,
// agent_swarm, delegate_to, webfetch). Saving only mode must not serialize
// zero-valued tools/tools.enabled/execution structs into the project layer,
// because those explicit false/0 values shadow home config and ConfigWatcher
// immediately disables the tools in the running session.
func TestSaveProjectConfig_SparseProjectFileDoesNotBakeAbsentSections(t *testing.T) {
	proj := t.TempDir()
	home := t.TempDir()
	mustMkdir(t, filepath.Join(proj, ".goa"))
	mustMkdir(t, filepath.Join(home, ".goa"))

	writeFile(t, filepath.Join(home, ".goa", "config.yaml"), `tools:
  enabled:
    goal: true
    agent: true
    agent_swarm: true
    delegate_to: true
    webfetch: true
execution:
  token_warning: 80
`)
	writeFile(t, filepath.Join(proj, ".goa", "config.yaml"), `# project header comment
active_model: pro-model
execution:
  mode: confirm
`)

	cl := NewCascadeLoader(proj, "", map[string]string{})
	cl.homeDir = home

	before, err := cl.Load()
	if err != nil {
		t.Fatalf("initial load: %v", err)
	}
	if !before.Tools.Enabled.Goal || !before.Tools.Enabled.Agent {
		t.Fatalf("precondition: home tools.goal/agent should load true")
	}

	cfg := before.DeepCopy()
	cfg.Mode.Default.Major = "planner"
	// Stale/unrelated in-memory values that must NOT be persisted by a mode save.
	cfg.Tools.Enabled.SetEnabled("goal", false)
	cfg.Tools.Enabled.SetEnabled("agent", false)
	cfg.Tools.Enabled.SetEnabled("agent_swarm", false)
	cfg.Tools.Enabled.SetEnabled("delegate_to", false)
	cfg.Execution.TokenWarning = 33

	if err := cl.SaveProjectConfig(cfg); err != nil {
		t.Fatalf("SaveProjectConfig: %v", err)
	}

	assertProjectTopLevelKeys(t, filepath.Join(proj, ".goa", "config.yaml"), []string{"active_model", "execution", "mode"})
	assertReloadedProjectSectionsPreserved(t, cl, before, "planner")
}

// TestSaveProjectConfig_LiveReloadSeesZeroToolDiffAcrossModeSwitch proves that
// a cascade reload after SaveProjectConfig produces zero tool/execution
// section changes across repeated mode switches (the exact input ConfigWatcher
// feeds SyncRuntimeConfigDiff).
func TestSaveProjectConfig_LiveReloadSeesZeroToolDiffAcrossModeSwitch(t *testing.T) {
	proj := t.TempDir()
	home := t.TempDir()
	mustMkdir(t, filepath.Join(proj, ".goa"))
	mustMkdir(t, filepath.Join(home, ".goa"))

	writeFile(t, filepath.Join(home, ".goa", "config.yaml"), `tools:
  enabled:
    goal: true
    agent: true
    agent_swarm: true
    delegate_to: true
    lsp: true
`)
	writeFile(t, filepath.Join(proj, ".goa", "config.yaml"), `active_provider: local
active_model: main-model
tui:
  max_scrollback_lines: 5000
`)

	cl := NewCascadeLoader(proj, "", map[string]string{})
	cl.homeDir = home
	before, err := cl.Load()
	if err != nil {
		t.Fatalf("initial load: %v", err)
	}
	cfg := before.DeepCopy()
	cfg.Mode.Default.Major = "planner"
	if err := cl.SaveProjectConfig(cfg); err != nil {
		t.Fatalf("SaveProjectConfig planner: %v", err)
	}
	afterPlanner, err := cl.Load()
	if err != nil {
		t.Fatalf("reload after planner: %v", err)
	}
	assertReloadedProjectSectionsPreserved(t, cl, before, "planner")

	cfg2 := afterPlanner.DeepCopy()
	cfg2.Mode.Default.Major = "coder"
	if err := cl.SaveProjectConfig(cfg2); err != nil {
		t.Fatalf("SaveProjectConfig coder: %v", err)
	}
	assertReloadedProjectSectionsPreserved(t, cl, before, "coder")
}

func assertProjectTopLevelKeys(t *testing.T, path string, want []string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read project config: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal project yaml: %v\n%s", err, raw)
	}
	got := make([]string, 0, len(doc))
	for k := range doc {
		got = append(got, k)
	}
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("project config top-level keys = %v, want %v; file:\n%s", got, want, raw)
	}
	if !strings.Contains(string(raw), "# project header comment") {
		t.Errorf("project config lost on-disk comment after mode-only save:\n%s", raw)
	}
}

func assertReloadedProjectSectionsPreserved(t *testing.T, cl *CascadeLoader, before *Config, wantMajor string) {
	t.Helper()
	after, err := cl.Load()
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !reflect.DeepEqual(before.Tools, after.Tools) {
		t.Errorf("Tools section changed after mode-only save: before goal/agent=%v/%v, after goal/agent=%v/%v",
			before.Tools.Enabled.Goal, before.Tools.Enabled.Agent, after.Tools.Enabled.Goal, after.Tools.Enabled.Agent)
	}
	if !reflect.DeepEqual(before.Execution, after.Execution) {
		t.Errorf("Execution section changed after mode-only save: before token_warning=%d after token_warning=%d",
			before.Execution.TokenWarning, after.Execution.TokenWarning)
	}
	if string(after.Mode.Default.Major) != wantMajor {
		t.Errorf("Mode.Default.Major = %q, want %q", after.Mode.Default.Major, wantMajor)
	}
}
