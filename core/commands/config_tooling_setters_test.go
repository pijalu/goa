// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
)

type toolingSetterCase struct {
	key   string
	value string
	want  string
	get   func(*config.Config) string
}

type toolingInvalidSetterCase struct {
	key   string
	value string
}

func setupToolingSetterContext(t *testing.T) (*core.Context, string, string) {
	t.Helper()
	homeDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("GOA_HOME", homeDir)
	homeYAML := `providers:
  - id: p1
  - id: p2
models:
  - id: m-alpha
    provider: p1
    model: m-alpha-api
  - id: m-beta
    provider: p2
    model: m-beta-api
teams:
  definitions:
    qa:
      members:
        main:
          model: m-alpha
          role: main
        worker-a:
          model: m-beta
          role: worker
`
	homeCfgPath := filepath.Join(homeDir, ".goa", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(homeCfgPath), 0o755); err != nil {
		t.Fatalf("mkdir home config dir: %v", err)
	}
	if err := os.WriteFile(homeCfgPath, []byte(homeYAML), 0o644); err != nil {
		t.Fatalf("write home config: %v", err)
	}
	loader := config.NewCascadeLoader(projectDir, "", nil)
	cfg, rep, err := loader.LoadWithReport()
	if err != nil {
		t.Fatalf("LoadWithReport: %v", err)
	}
	if rep.UsedDefaults {
		t.Fatalf("cascade fell back to defaults: %v", rep.FallbackErr)
	}
	return &core.Context{Config: cfg, ConfigSaver: loader}, homeDir, projectDir
}

func readToolingHomeConfig(t *testing.T, homeDir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(homeDir, ".goa", "config.yaml"))
	if err != nil {
		t.Fatalf("read home config: %v", err)
	}
	return b
}

func toolBindingTestSection(cfg *config.Config, tool string) config.ToolModelBindingConfig {
	switch tool {
	case "agent":
		return cfg.Tools.Agent
	case "agent_swarm":
		return cfg.Tools.AgentSwarm
	case "delegate_to":
		return cfg.Tools.DelegateTo
	}
	return config.ToolModelBindingConfig{}
}

func toolBindingTestValue(cfg *config.Config, tool, roleName, field string) string {
	tbc := toolBindingTestSection(cfg, tool)
	if roleName != "" {
		b := tbc.Roles[roleName]
		switch field {
		case "provider":
			return b.Provider
		case "model":
			return b.Model
		default:
			return b.ThinkingLevel
		}
	}
	switch field {
	case "provider":
		return tbc.Provider
	case "model":
		return tbc.Model
	default:
		return tbc.ThinkingLevel
	}
}

func toolingToolBindingValidCases() []toolingSetterCase {
	var out []toolingSetterCase
	tools := []string{"agent", "agent_swarm", "delegate_to"}
	roles := map[string][]string{
		"agent":       {"coder", "explore", "plan"},
		"agent_swarm": {"coder", "explore", "plan"},
		"delegate_to": {"companion", "planner", "coder", "worker-a"},
	}
	for _, tool := range tools {
		tool := tool
		out = append(out,
			toolingSetterCase{key: "tools." + tool + ".provider", value: "p1", want: "p1", get: func(c *config.Config) string { return toolBindingTestValue(c, tool, "", "provider") }},
			toolingSetterCase{key: "tools." + tool + ".model", value: "m-alpha", want: "m-alpha", get: func(c *config.Config) string { return toolBindingTestValue(c, tool, "", "model") }},
			toolingSetterCase{key: "tools." + tool + ".thinking_level", value: "low", want: "low", get: func(c *config.Config) string { return toolBindingTestValue(c, tool, "", "thinking_level") }},
		)
		for _, r := range roles[tool] {
			r := r
			keyPrefix := "tools." + tool + ".roles." + r
			out = append(out,
				toolingSetterCase{key: keyPrefix + ".provider", value: "p2", want: "p2", get: func(c *config.Config) string { return toolBindingTestValue(c, tool, r, "provider") }},
				toolingSetterCase{key: keyPrefix + ".model", value: "main", want: "main", get: func(c *config.Config) string { return toolBindingTestValue(c, tool, r, "model") }},
				toolingSetterCase{key: keyPrefix + ".thinking_level", value: "HIGH", want: "high", get: func(c *config.Config) string { return toolBindingTestValue(c, tool, r, "thinking_level") }},
			)
		}
	}
	return out
}

func toolingMultiAgentAndThinkingValidCases() []toolingSetterCase {
	out := []toolingSetterCase{
		{key: "multi_agent.planner_provider", value: "p2", want: "p2", get: func(c *config.Config) string { return c.MultiAgent.PlannerProvider }},
		{key: "multi_agent.coder_provider", value: "p1", want: "p1", get: func(c *config.Config) string { return c.MultiAgent.CoderProvider }},
		{key: "multi_agent.explore_provider", value: "p2", want: "p2", get: func(c *config.Config) string { return c.MultiAgent.ExploreProvider }},
		{key: "multi_agent.explore_model", value: "m-beta", want: "m-beta", get: func(c *config.Config) string { return c.MultiAgent.ExploreModel }},
		{key: "multi_agent.planner_model", value: "m-alpha", want: "m-alpha", get: func(c *config.Config) string { return c.MultiAgent.PlannerModel }},
		{key: "multi_agent.coder_model", value: "m-beta", want: "m-beta", get: func(c *config.Config) string { return c.MultiAgent.CoderModel }},
		{key: "multi_agent.pattern", value: "pair", want: "pair", get: func(c *config.Config) string { return c.MultiAgent.Pattern }},
		{key: "multi_agent.max_companion_cycles", value: "5", want: "5", get: func(c *config.Config) string { return strconv.Itoa(c.MultiAgent.MaxCompanionCycles) }},
	}
	thinkingKeys := []struct {
		key string
		get func(*config.Config) string
	}{
		{"thinking_levels.default", func(c *config.Config) string { return c.ThinkingLevels.Default }},
		{"thinking_levels.main_agent", func(c *config.Config) string { return c.ThinkingLevels.MainAgent }},
		{"thinking_levels.companion", func(c *config.Config) string { return c.ThinkingLevels.Companion }},
		{"thinking_levels.planner", func(c *config.Config) string { return c.ThinkingLevels.Planner }},
		{"thinking_levels.coder", func(c *config.Config) string { return c.ThinkingLevels.Coder }},
		{"thinking_levels.explore", func(c *config.Config) string { return c.ThinkingLevels.Explore }},
	}
	for _, tk := range thinkingKeys {
		val := "low"
		if tk.key == "thinking_levels.explore" {
			val = "xhigh"
		}
		out = append(out, toolingSetterCase{key: tk.key, value: val, want: val, get: tk.get})
	}
	return out
}

func toolingSetterClearCases() []toolingSetterCase {
	return []toolingSetterCase{
		{key: "multi_agent.explore_provider", value: "", want: "", get: func(c *config.Config) string { return c.MultiAgent.ExploreProvider }},
		{key: "multi_agent.explore_model", value: "", want: "", get: func(c *config.Config) string { return c.MultiAgent.ExploreModel }},
		{key: "thinking_levels.explore", value: "", want: "", get: func(c *config.Config) string { return c.ThinkingLevels.Explore }},
		{key: "tools.agent.provider", value: "", want: "", get: func(c *config.Config) string { return toolBindingTestValue(c, "agent", "", "provider") }},
		{key: "tools.agent.roles.coder.model", value: "", want: "", get: func(c *config.Config) string { return toolBindingTestValue(c, "agent", "coder", "model") }},
	}
}

func checkToolingSetterValidCase(t *testing.T, ctx *core.Context, tc toolingSetterCase) {
	t.Helper()
	before := tc.get(ctx.Config)
	cand, err := previewConfigSet(ctx.Config, tc.key, tc.value)
	if err != nil {
		t.Errorf("previewConfigSet(%q, %q) = %v, want nil", tc.key, tc.value, err)
		return
	}
	if got := tc.get(cand); got != tc.want {
		t.Errorf("preview candidate %s = %q, want %q", tc.key, got, tc.want)
	}
	if got := tc.get(ctx.Config); got != before {
		t.Errorf("preview mutated live config %s: got %q, was %q", tc.key, got, before)
	}

	dup := ctx.Config.DeepCopy()
	if err := setConfigField(dup, strings.Split(tc.key, "."), tc.value); err != nil {
		t.Errorf("setConfigField(%q, %q) = %v, want nil", tc.key, tc.value, err)
	}
	if got := tc.get(dup); got != tc.want {
		t.Errorf("setConfigField on copy %s = %q, want %q", tc.key, got, tc.want)
	}

	if err := applyConfigSet(*ctx, tc.key, tc.value); err != nil {
		t.Errorf("applyConfigSet(%q, %q) = %v, want nil", tc.key, tc.value, err)
	}
	if got := tc.get(ctx.Config); got != tc.want {
		t.Errorf("committed config %s = %q, want %q", tc.key, got, tc.want)
	}
}

func toolingInvalidSetterCases() []toolingInvalidSetterCase {
	cases := []toolingInvalidSetterCase{
		{key: "tools.agent.model", value: "__other__"},
		{key: "tools.agent.model", value: "glm • high | ds • low"},
		{key: "tools.agent.roles.coder.model", value: "__add__"},
		{key: "multi_agent.explore_model", value: "__inherit__"},
		{key: "multi_agent.planner_model", value: "__other__"},
		{key: "multi_agent.coder_model", value: "glm • high | ds • low"},
		{key: "tools.agent.provider", value: "no-such-provider"},
		{key: "tools.agent.roles.explore.provider", value: "nope"},
		{key: "tools.agent_swarm.roles.plan.provider", value: "nope"},
		{key: "tools.delegate_to.provider", value: "nope"},
		{key: "tools.delegate_to.roles.worker-a.provider", value: "nope"},
		{key: "multi_agent.planner_provider", value: "nope"},
		{key: "multi_agent.coder_provider", value: "nope"},
		{key: "multi_agent.explore_provider", value: "nope"},
		{key: "tools.agent.thinking_level", value: "extreme"},
		{key: "tools.agent.roles.coder.thinking_level", value: "extreme"},
		{key: "tools.agent_swarm.roles.explore.thinking_level", value: "extreme"},
		{key: "tools.delegate_to.roles.planner.thinking_level", value: "extreme"},
		{key: "tools.agent.roles.bogus.model", value: "m-alpha"},
		{key: "tools.agent_swarm.roles.companion.model", value: "m-alpha"},
		{key: "tools.delegate_to.roles.explore.model", value: "m-alpha"},
		{key: "tools.delegate_to.roles.unknown-member.model", value: "m-alpha"},
		{key: "tools.unknown.provider", value: "p1"},
	}
	for _, k := range []string{"default", "main_agent", "companion", "planner", "coder", "explore"} {
		cases = append(cases, toolingInvalidSetterCase{key: "thinking_levels." + k, value: "bogus"})
	}
	return cases
}

func checkToolingSetterInvalidCases(t *testing.T, ctx *core.Context, homeDir string) {
	t.Helper()
	snapshot := ctx.Config.DeepCopy()
	diskBefore := readToolingHomeConfig(t, homeDir)
	for _, tc := range toolingInvalidSetterCases() {
		if _, err := previewConfigSet(ctx.Config, tc.key, tc.value); err == nil {
			t.Errorf("previewConfigSet(%q, %q) succeeded, want rejection", tc.key, tc.value)
		}
		dup := ctx.Config.DeepCopy()
		if err := setConfigField(dup, strings.Split(tc.key, "."), tc.value); err == nil {
			t.Errorf("setConfigField(%q, %q) succeeded, want rejection", tc.key, tc.value)
		}
		_ = applyConfigSet(*ctx, tc.key, tc.value)
		if !reflect.DeepEqual(ctx.Config.DeepCopy(), snapshot.DeepCopy()) {
			t.Errorf("invalid set %s = %q mutated live config", tc.key, tc.value)
		}
		if !bytes.Equal(readToolingHomeConfig(t, homeDir), diskBefore) {
			t.Errorf("invalid set %s = %q modified home config on disk", tc.key, tc.value)
		}
	}
}

func assertToolingSettersPersisted(t *testing.T, projectDir, homeDir string, all []toolingSetterCase) {
	t.Helper()
	reloaded, rep, err := config.NewCascadeLoader(projectDir, "", nil).LoadWithReport()
	if err != nil || rep.UsedDefaults {
		t.Fatalf("reload failed (UsedDefaults=%v): err=%v fallback=%v", rep.UsedDefaults, err, rep.FallbackErr)
	}
	for _, tc := range all {
		if got := tc.get(reloaded); got != tc.want {
			t.Errorf("reloaded %s = %q, want %q (not persisted to canonical YAML path?)", tc.key, got, tc.want)
		}
	}
	homeText := string(readToolingHomeConfig(t, homeDir))
	if !strings.Contains(homeText, "thinking_levels:") || !strings.Contains(homeText, "explore: xhigh") {
		t.Errorf("home config missing canonical thinking_levels.explore path:\n%s", homeText)
	}
}

func checkToolingSetterClearRoundTrip(t *testing.T, ctx *core.Context, projectDir string) {
	t.Helper()
	// Clearing to "" persists as inherit (embedded defaults for these fields are empty).
	for _, tc := range toolingSetterClearCases() {
		checkToolingSetterValidCase(t, ctx, tc)
	}
	clearedReload, rep2, err := config.NewCascadeLoader(projectDir, "", nil).LoadWithReport()
	if err != nil || rep2.UsedDefaults {
		t.Fatalf("reload after clear failed (UsedDefaults=%v): err=%v fallback=%v", rep2.UsedDefaults, err, rep2.FallbackErr)
	}
	for _, tc := range toolingSetterClearCases() {
		if got := tc.get(clearedReload); got != tc.want {
			t.Errorf("after clear, reloaded %s = %q, want %q", tc.key, got, tc.want)
		}
	}
}

func TestConfigSettersRoundTripToolBindingsAndThinkingLevels(t *testing.T) {
	ctx, homeDir, projectDir := setupToolingSetterContext(t)

	var all []toolingSetterCase
	all = append(all, toolingMultiAgentAndThinkingValidCases()...)
	all = append(all, toolingToolBindingValidCases()...)
	for _, tc := range all {
		checkToolingSetterValidCase(t, ctx, tc)
	}

	// Persist-path check: values survive a fresh cascade reload from disk, and
	// canonical thinking_levels keys live under thinking_levels (not legacy alias).
	assertToolingSettersPersisted(t, projectDir, homeDir, all)
	checkToolingSetterClearRoundTrip(t, ctx, projectDir)
	checkToolingSetterInvalidCases(t, ctx, homeDir)
}
