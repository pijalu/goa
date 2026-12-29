// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func toolBindingSectionPtrs() map[string]func(*ToolsConfig) *ToolModelBindingConfig {
	return map[string]func(*ToolsConfig) *ToolModelBindingConfig{
		"agent":       func(t *ToolsConfig) *ToolModelBindingConfig { return &t.Agent },
		"agent_swarm": func(t *ToolsConfig) *ToolModelBindingConfig { return &t.AgentSwarm },
		"delegate_to": func(t *ToolsConfig) *ToolModelBindingConfig { return &t.DelegateTo },
	}
}

func checkToolModelBindingCascadeMerge(t *testing.T, tool, extraRole string, section func(*ToolsConfig) *ToolModelBindingConfig) {
	homeYAML := fmt.Sprintf(`providers:
  - id: p1
  - id: p2
tools:
  %s:
    provider: p1
    model: m-tool-home
    thinking_level: high
    roles:
      coder:
        provider: p1
        model: m-coder-home
        thinking_level: medium
`, tool)
	projectYAML := fmt.Sprintf(`tools:
  %s:
    roles:
      coder:
        model: m-coder-proj
        thinking_level: low
      %s:
        model: m-extra-proj
`, tool, extraRole)
	home := t.TempDir()
	project := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GOA_HOME", home)
	writeConfig(t, filepath.Join(home, ".goa", "config.yaml"), homeYAML)
	writeConfig(t, filepath.Join(project, ".goa", "config.yaml"), projectYAML)
	cfg, rep, err := NewCascadeLoader(project, "", nil).LoadWithReport()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if rep.UsedDefaults {
		t.Fatalf("cascade fell back to defaults: %v", rep.FallbackErr)
	}
	got := *section(&cfg.Tools)
	if got.Provider != "p1" || got.Model != "m-tool-home" || got.ThinkingLevel != "high" {
		t.Errorf("top-level tool binding clobbered: %+v", got)
	}
	wantCoder := ModelBinding{Provider: "p1", Model: "m-coder-proj", ThinkingLevel: "low"}
	if got.Roles["coder"] != wantCoder {
		t.Errorf("roles.coder = %+v, want %+v (home provider + project model/thinking preserved)", got.Roles["coder"], wantCoder)
	}
	if got.Roles[extraRole].Model != "m-extra-proj" {
		t.Errorf("new project role key not added: %+v", got.Roles)
	}
}

func TestToolModelBindingLayerMergePreservesNestedFields(t *testing.T) {
	sections := toolBindingSectionPtrs()
	for _, tc := range [][2]string{{"agent", "explore"}, {"agent_swarm", "plan"}, {"delegate_to", "companion"}} {
		checkToolModelBindingCascadeMerge(t, tc[0], tc[1], sections[tc[0]])
	}

	// Direct DeepMerge on existing non-nil Roles maps and maps already on receiver.
	base := &Config{}
	base.Tools.Agent.Roles = map[string]ModelBinding{
		"coder": {Provider: "p1", Model: "m1", ThinkingLevel: "medium"},
	}
	over := &Config{}
	over.Tools.Agent = ToolModelBindingConfig{
		ThinkingLevel: "high",
		Roles: map[string]ModelBinding{
			"coder": {ThinkingLevel: "low"},
		},
	}
	base.DeepMerge(over)
	if base.Tools.Agent.ThinkingLevel != "high" || base.Tools.Agent.Provider != "" {
		t.Errorf("DeepMerge top-level binding = %+v", base.Tools.Agent)
	}
	if got := base.Tools.Agent.Roles["coder"]; got != (ModelBinding{Provider: "p1", Model: "m1", ThinkingLevel: "low"}) {
		t.Errorf("DeepMerge nested role = %+v, want provider/model kept and thinking_level=low", got)
	}
	// Merge must not alias the source map.
	over.Tools.Agent.Roles["coder"] = ModelBinding{Model: "mutated-source"}
	if base.Tools.Agent.Roles["coder"].Model != "m1" {
		t.Errorf("merged Roles map aliases source map: %+v", base.Tools.Agent.Roles)
	}
}

func TestToolModelBindingDeepCopyDoesNotAlias(t *testing.T) {
	cfg := &Config{}
	cfg.Tools.Agent = ToolModelBindingConfig{
		Provider: "p1", Model: "m1", ThinkingLevel: "high",
		Roles: map[string]ModelBinding{"coder": {Model: "mc", Provider: "p1"}},
	}
	cfg.Tools.AgentSwarm.Roles = map[string]ModelBinding{"explore": {Model: "me"}}
	cfg.Tools.DelegateTo.Roles = map[string]ModelBinding{"worker-a": {Provider: "p2"}}
	cfg.MultiAgent.PlannerProvider = "p1"
	cfg.MultiAgent.CoderProvider = "p2"
	cfg.MultiAgent.ExploreProvider = "p1"
	cfg.MultiAgent.ExploreModel = "me"
	cfg.ThinkingLevels.Explore = "low"

	cp := cfg.DeepCopy()
	cp.Tools.Agent.Roles["coder"] = ModelBinding{Model: "changed"}
	cp.Tools.Agent.Roles["new-role"] = ModelBinding{Model: "x"}
	cp.Tools.AgentSwarm.Roles["explore"] = ModelBinding{Model: "changed-swarm"}
	cp.Tools.DelegateTo.Roles["worker-a"] = ModelBinding{Provider: "changed-p"}

	if cfg.Tools.Agent.Roles["coder"].Model != "mc" || len(cfg.Tools.Agent.Roles) != 1 {
		t.Errorf("DeepCopy aliased tools.agent.roles map: %+v", cfg.Tools.Agent.Roles)
	}
	if cfg.Tools.AgentSwarm.Roles["explore"].Model != "me" {
		t.Errorf("DeepCopy aliased tools.agent_swarm.roles map")
	}
	if cfg.Tools.DelegateTo.Roles["worker-a"].Provider != "p2" {
		t.Errorf("DeepCopy aliased tools.delegate_to.roles map")
	}
}

func TestMultiAgentProviderAndExploreFieldsMergeAcrossLayers(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GOA_HOME", home)
	writeConfig(t, filepath.Join(home, ".goa", "config.yaml"), `providers:
  - id: p1
  - id: p2
multi_agent:
  planner_model: pm-home
  planner_provider: p1
  coder_model: cm-home
  coder_provider: p1
  explore_model: em-home
  explore_provider: p1
thinking_levels:
  explore: low
`)
	writeConfig(t, filepath.Join(project, ".goa", "config.yaml"), `multi_agent:
  planner_provider: p2
  coder_provider: p2
  explore_provider: p2
  explore_model: em-proj
thinking_levels:
  explore: high
`)
	cfg, rep, err := NewCascadeLoader(project, "", nil).LoadWithReport()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if rep.UsedDefaults {
		t.Fatalf("cascade fell back to defaults: %v", rep.FallbackErr)
	}
	if cfg.MultiAgent.PlannerProvider != "p2" || cfg.MultiAgent.CoderProvider != "p2" ||
		cfg.MultiAgent.ExploreProvider != "p2" || cfg.MultiAgent.ExploreModel != "em-proj" {
		t.Errorf("multi_agent provider/explore overrides not applied: %+v", cfg.MultiAgent)
	}
	if cfg.MultiAgent.PlannerModel != "pm-home" || cfg.MultiAgent.CoderModel != "cm-home" {
		t.Errorf("untouched multi_agent models clobbered by partial project layer: %+v", cfg.MultiAgent)
	}
	if cfg.ThinkingLevels.Explore != "high" {
		t.Errorf("ThinkingLevels.Explore merged = %q, want high", cfg.ThinkingLevels.Explore)
	}
}

func bindingPrecedenceFixture() (*Config, ToolModelBindingConfig) {
	cfg := &Config{
		ThinkingLevels: ThinkingLevelConfig{
			Default: "medium", Companion: "off", Planner: "low", Coder: "high", Explore: "low",
		},
		Models: []ModelConfig{
			{ID: "m-role", ProviderID: "p-role", Model: "m-role-api", ThinkingLevel: "minimal"},
			{ID: "m-tool", ProviderID: "p-tool", Model: "m-tool-api", ThinkingLevel: "low"},
			{ID: "m-main", ProviderID: "p-main", Model: "m-main-api", ThinkingLevel: "xhigh"},
			{ID: "m-no-think", ProviderID: "p-plain", Model: "m-plain-api"},
		},
		MultiAgent: MultiAgentConfig{
			CoderModel: "m-role", CoderProvider: "p-role",
			PlannerModel: "m-role", PlannerProvider: "p-role",
			ExploreModel: "m-role", ExploreProvider: "p-role",
			CompanionModel: "m-tool", CompanionProvider: "p-tool",
		},
	}
	tool := ToolModelBindingConfig{
		Model: "m-tool",
		Roles: map[string]ModelBinding{
			"coder": {Model: "m-role"},
		},
	}
	return cfg, tool
}

func TestToolBindingResolutionPrecedenceChain(t *testing.T) {
	cfg, tool := bindingPrecedenceFixture()
	got := cfg.ResolveToolBinding(tool, "coder", ToolBindingContext{
		RoleDefault: cfg.MultiAgentRoleDefault("coder"), LiveMainModel: "m-main", LiveActiveProvider: "p-main",
	})
	if got != (ModelBinding{Provider: "p-role", Model: "m-role", ThinkingLevel: "high"}) {
		t.Errorf("role over tool default + thinking role over model: got %+v", got)
	}

	// Explicit caller binding beats role binding and tool default on every field.
	got = cfg.ResolveToolBinding(tool, "coder", ToolBindingContext{
		Explicit:    ModelBinding{Provider: "p-exp", Model: "m-exp", ThinkingLevel: "off"},
		RoleDefault: cfg.MultiAgentRoleDefault("coder"), LiveMainModel: "m-main", LiveActiveProvider: "p-main",
	})
	if got != (ModelBinding{Provider: "p-exp", Model: "m-exp", ThinkingLevel: "off"}) {
		t.Errorf("explicit caller binding must win: got %+v", got)
	}
	assertBindingModelAndProviderLayers(t, cfg, tool)
	assertBindingThinkingChain(t, cfg)
	assertRoleDefaultThinkingLayer(t, cfg)
	assertBindingHelpersAndMapping(t, cfg, tool)
}

func assertBindingModelAndProviderLayers(t *testing.T, cfg *Config, tool ToolModelBindingConfig) {
	t.Helper()
	got := cfg.ResolveToolBinding(tool, "explore", ToolBindingContext{
		LiveMainModel: "m-main", LiveActiveProvider: "p-main",
	})
	if got.Model != "m-tool" || got.Provider != "p-tool" {
		t.Errorf("tool default model used while provider comes from model entry: %+v", got)
	}
	got = cfg.ResolveToolBinding(ToolModelBindingConfig{Provider: "p-tool"}, "coder", ToolBindingContext{
		RoleDefault: ModelBinding{Model: "m-role", Provider: "p-role-default"}, LiveMainModel: "m-main", LiveActiveProvider: "p-live",
	})
	if got.Provider != "p-tool" {
		t.Errorf("tool default provider must beat model provider: got %+v", got)
	}
	got = cfg.ResolveToolBinding(ToolModelBindingConfig{}, "coder", ToolBindingContext{
		RoleDefault: ModelBinding{Model: "m-role", Provider: "p-role-default"}, LiveMainModel: "m-main", LiveActiveProvider: "p-live",
	})
	if got.Model != "m-role" || got.Provider != "p-role" {
		t.Errorf("model's configured provider must beat role default provider when model matched models[].id: got %+v", got)
	}
	got = cfg.ResolveToolBinding(ToolModelBindingConfig{}, "plan", ToolBindingContext{
		RoleDefault: cfg.MultiAgentRoleDefault("plan"), LiveMainModel: "m-main", LiveActiveProvider: "p-live",
	})
	if got != (ModelBinding{Provider: "p-role", Model: "m-role", ThinkingLevel: "low"}) {
		t.Errorf("multi_agent plan default resolution = %+v", got)
	}
	got = cfg.ResolveToolBinding(ToolModelBindingConfig{Model: ModelMain}, "custom-worker", ToolBindingContext{
		LiveMainModel: "m-main", LiveActiveProvider: "p-live",
	})
	if got != (ModelBinding{Provider: "p-main", Model: "m-main", ThinkingLevel: "xhigh"}) {
		t.Errorf(`"main" model keyword resolution = %+v, want model m-main provider p-main thinking xhigh`, got)
	}
}

func assertBindingThinkingChain(t *testing.T, cfg *Config) {
	t.Helper()
	// Clear explore override: m-tool model thinking_level "low" applies (companion is "off").
	cfg.ThinkingLevels.Explore = ""
	got := cfg.ResolveToolBinding(ToolModelBindingConfig{Model: "m-tool"}, "explore", ToolBindingContext{
		LiveMainModel: "m-main", LiveActiveProvider: "p-main",
	})
	if got.ThinkingLevel != "low" {
		t.Errorf("model thinking_level must apply when role thinking unset: got %+v", got)
	}
	got = cfg.ResolveToolBinding(ToolModelBindingConfig{}, "unknown-subrole", ToolBindingContext{
		LiveMainModel: "m-no-think", LiveActiveProvider: "p-live",
	})
	if got.Model != "m-no-think" || got.Provider != "p-plain" || got.ThinkingLevel != "medium" {
		t.Errorf("live main fallback with thinking_levels.default = %+v", got)
	}
	// explore never silently inherits companion thinking: explore empty + companion "off" + model no thinking -> default.
	cfg.ThinkingLevels.Default = "high"
	got = cfg.ResolveToolBinding(ToolModelBindingConfig{}, "explore", ToolBindingContext{
		LiveMainModel: "m-no-think", LiveActiveProvider: "p-live",
	})
	if got.ThinkingLevel != "high" {
		t.Errorf("explore must inherit thinking_levels.default (got %q, companion was %q)", got.ThinkingLevel, cfg.ThinkingLevels.Companion)
	}
	cfg.ThinkingLevels.Default = ""
	got = cfg.ResolveToolBinding(ToolModelBindingConfig{}, "explore", ToolBindingContext{
		LiveMainModel: "m-no-think", LiveActiveProvider: "p-live",
	})
	if got.ThinkingLevel != "medium" {
		t.Errorf("final literal medium fallback = %q, want medium", got.ThinkingLevel)
	}
}

func assertRoleDefaultThinkingLayer(t *testing.T, cfg *Config) {
	t.Helper()
	// Member/pool RoleDefault thinking beats model thinking_level and thinking_levels.default.
	got := cfg.ResolveToolBinding(ToolModelBindingConfig{Model: "m-tool"}, "worker-a", ToolBindingContext{
		RoleDefault: ModelBinding{Model: "m-tool", ThinkingLevel: "high"}, LiveMainModel: "m-main", LiveActiveProvider: "p-main",
	})
	if got.ThinkingLevel != "high" {
		t.Errorf("RoleDefault.ThinkingLevel must beat model thinking_level: got %+v", got)
	}
	got = cfg.ResolveToolBinding(ToolModelBindingConfig{Model: "m-no-think"}, "worker-a", ToolBindingContext{
		RoleDefault: ModelBinding{ThinkingLevel: "minimal"}, LiveMainModel: "m-main", LiveActiveProvider: "p-main",
	})
	if got.ThinkingLevel != "minimal" {
		t.Errorf("RoleDefault.ThinkingLevel must beat thinking_levels.default: got %+v", got)
	}
	// thinking_levels.<role> (planner = "low" in fixture) beats RoleDefault.ThinkingLevel ("high").
	got = cfg.ResolveToolBinding(ToolModelBindingConfig{}, "planner", ToolBindingContext{
		RoleDefault: ModelBinding{ThinkingLevel: "high"}, LiveMainModel: "m-main", LiveActiveProvider: "p-main",
	})
	if got.ThinkingLevel != "low" {
		t.Errorf("thinking_levels.planner must beat RoleDefault.ThinkingLevel: got %+v", got)
	}
	// Tool/binding thinking_level ("off") beats RoleDefault.ThinkingLevel ("high").
	got = cfg.ResolveToolBinding(ToolModelBindingConfig{ThinkingLevel: "off"}, "worker-a", ToolBindingContext{
		RoleDefault: ModelBinding{ThinkingLevel: "high"}, LiveMainModel: "m-main", LiveActiveProvider: "p-main",
	})
	if got.ThinkingLevel != "off" {
		t.Errorf("binding thinking_level must beat RoleDefault.ThinkingLevel: got %+v", got)
	}
}

func assertBindingHelpersAndMapping(t *testing.T, cfg *Config, tool ToolModelBindingConfig) {
	t.Helper()
	merged := ResolveToolModelBinding(tool, "coder")
	if merged != (ModelBinding{Model: "m-role"}) {
		t.Errorf("ResolveToolModelBinding = %+v", merged)
	}
	if d := cfg.MultiAgentRoleDefault("explore"); d.Model != "m-role" || d.Provider != "p-role" {
		t.Errorf("MultiAgentRoleDefault(explore) = %+v", d)
	}
	if d := cfg.MultiAgentRoleDefault("delegate-worker"); d != (ModelBinding{}) {
		t.Errorf("MultiAgentRoleDefault(unknown) must be empty, got %+v", d)
	}
}

func TestProviderForModelAndResolveProviderPrecedence(t *testing.T) {
	cfg := &Config{Models: []ModelConfig{{ID: "m1", ProviderID: "p1", Model: "api-m1"}}}
	if got := cfg.ProviderForModel("m1"); got != "p1" {
		t.Errorf("ProviderForModel(id) = %q, want p1", got)
	}
	if got := cfg.ProviderForModel("api-m1"); got != "p1" {
		t.Errorf("ProviderForModel(model name) = %q, want p1", got)
	}
	if got := cfg.ProviderForModel(ModelMain); got != "" {
		t.Errorf("ProviderForModel(main keyword) = %q, want empty (caller supplies live main)", got)
	}
	// Mirrors orchestrator resolveRoleProvider: explicit > configured model's provider > live active.
	if got := cfg.ResolveProviderPrecedence("p-explicit", "m1", "", "p-active"); got != "p-explicit" {
		t.Errorf("explicit provider precedence = %q", got)
	}
	if got := cfg.ResolveProviderPrecedence("", "m1", "", "p-active"); got != "p1" {
		t.Errorf("configured model provider must beat active provider: got %q, want p1", got)
	}
	if got := cfg.ResolveProviderPrecedence("", "raw-unlisted-model", "", "p-active"); got != "p-active" {
		t.Errorf("unlisted model provider falls back to live active: got %q, want p-active", got)
	}
}

func toolingValidationBaseConfig() *Config {
	return &Config{
		ActiveProvider: "p1",
		ActiveModel:    "m1",
		Providers:      []ProviderConfig{{ID: "p1"}, {ID: "p2"}},
		Models:         []ModelConfig{{ID: "m1", ProviderID: "p1"}, {ID: "m2", ProviderID: "p2"}},
		ThinkingLevels: ThinkingLevelConfig{Default: "medium"},
	}
}

func TestToolBindingValidationRejectsUnknownRolesProvidersAndThinking(t *testing.T) {
	base := toolingValidationBaseConfig()
	if err := base.Validate(); err != nil {
		t.Fatalf("base fixture must be valid: %v", err)
	}

	cases := []struct {
		name    string
		mutate  func(*Config)
		wantSub string
	}{
		{"valid agent/swarm roles and fields", func(c *Config) {
			c.Tools.Agent = ToolModelBindingConfig{Provider: "p2", Model: "m2", ThinkingLevel: "high", Roles: map[string]ModelBinding{
				"coder": {Model: "m1", ThinkingLevel: "low"}, "explore": {Model: ModelMain}, "plan": {ThinkingLevel: "minimal"},
			}}
			c.Tools.AgentSwarm.Roles = map[string]ModelBinding{"explore": {ThinkingLevel: "off"}}
		}, ""},
		{"unknown agent role key", func(c *Config) {
			c.Tools.Agent.Roles = map[string]ModelBinding{"bogus": {Model: "m1"}}
		}, "tools.agent.roles.bogus"},
		{"planner key not allowed for agent roles (canonical key is plan)", func(c *Config) {
			c.Tools.Agent.Roles = map[string]ModelBinding{"planner": {Model: "m1"}}
		}, "tools.agent.roles.planner"},
		{"companion not allowed in agent_swarm roles", func(c *Config) {
			c.Tools.AgentSwarm.Roles = map[string]ModelBinding{"companion": {Model: "m1"}}
		}, "tools.agent_swarm.roles.companion"},
		{"invalid tool thinking_level", func(c *Config) {
			c.Tools.Agent.ThinkingLevel = "ultra"
		}, "tools.agent.thinking_level"},
		{"invalid role thinking_level", func(c *Config) {
			c.Tools.Agent.Roles = map[string]ModelBinding{"coder": {ThinkingLevel: "ultra"}}
		}, "tools.agent.roles.coder.thinking_level"},
		{"unknown tool provider", func(c *Config) {
			c.Tools.AgentSwarm.Provider = "no-such-provider"
		}, "tools.agent_swarm.provider"},
		{"unknown role provider", func(c *Config) {
			c.Tools.Agent.Roles = map[string]ModelBinding{"coder": {Provider: "missing-prov"}}
		}, "tools.agent.roles.coder.provider"},
		{"unknown delegate_to role", func(c *Config) {
			c.Tools.DelegateTo.Roles = map[string]ModelBinding{"unknown-worker": {Model: "m1"}}
		}, "tools.delegate_to.roles.unknown-worker"},
		{"delegate_to built-in roles allowed", func(c *Config) {
			c.Tools.DelegateTo.Roles = map[string]ModelBinding{
				"coder": {Model: "m1"}, "companion": {ThinkingLevel: "low"}, "planner": {Provider: "p2"},
			}
		}, ""},
		{"delegate_to team worker member allowed from Members map", func(c *Config) {
			c.Teams.Definitions = map[string]TeamDefinition{
				"qa": {Members: map[string]TeamMember{"main": {Model: "m1", Role: TeamRoleMain}, "worker-a": {Model: "m2"}}},
			}
			c.Tools.DelegateTo.Roles = map[string]ModelBinding{"worker-a": {Provider: "p2", ThinkingLevel: "high"}}
		}, ""},
		{"delegate_to shorthand team member allowed", func(c *Config) {
			c.Teams.Definitions = map[string]TeamDefinition{
				"pair": {Main: &TeamMember{Model: "m1"}, Companion: &TeamMember{Model: "m2"}},
			}
			c.Tools.DelegateTo.Roles = map[string]ModelBinding{"companion": {Model: "m2"}}
		}, ""},
		{"thinking_levels.explore invalid", func(c *Config) { c.ThinkingLevels.Explore = "bogus" }, "thinking_levels.explore"},
		{"thinking_levels.default invalid", func(c *Config) { c.ThinkingLevels.Default = "bogus" }, "thinking_levels.default"},
		{"thinking_levels.planner invalid", func(c *Config) { c.ThinkingLevels.Planner = "bogus" }, "thinking_levels.planner"},
		{"multi_agent.planner_provider unknown", func(c *Config) { c.MultiAgent.PlannerProvider = "nope" }, "multi_agent.planner_provider"},
		{"multi_agent.coder_provider unknown", func(c *Config) { c.MultiAgent.CoderProvider = "nope" }, "multi_agent.coder_provider"},
		{"multi_agent.explore_provider unknown", func(c *Config) { c.MultiAgent.ExploreProvider = "nope" }, "multi_agent.explore_provider"},
		{"multi_agent new providers valid", func(c *Config) {
			c.MultiAgent.PlannerProvider = "p1"
			c.MultiAgent.CoderProvider = "p2"
			c.MultiAgent.ExploreProvider = "p2"
		}, ""},
	}
	for _, tc := range cases {
		c := base.DeepCopy()
		tc.mutate(c)
		checkToolBindingValidationCase(t, tc.name, c, tc.wantSub)
	}
}

func checkToolBindingValidationCase(t *testing.T, name string, c *Config, wantSub string) {
	t.Helper()
	err := c.Validate()
	if wantSub == "" {
		if err != nil {
			t.Errorf("%s: Validate() = %v, want nil", name, err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), wantSub) {
		t.Errorf("%s: Validate() = %v, want error containing %q", name, err, wantSub)
	}
}
