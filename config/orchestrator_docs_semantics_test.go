// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// These tests lock the orchestrator template semantics documented in
// docs/CONFIGURATION.md ("Orchestrator and named templates"),
// docs/ORCHESTRATOR.md, and core/commands/help/{orchestrate,config}.long.md.
// If implementation behavior changes intentionally, update the docs AND these
// guards together so docs never drift silently from code.

func TestOrchestratorEmbeddedDefaultsMatchDocs(t *testing.T) {
	raw, err := DefaultConfigYAML()
	if err != nil {
		t.Fatalf("DefaultConfigYAML: %v", err)
	}
	cfg := &Config{}
	if err := yaml.Unmarshal([]byte(raw), cfg); err != nil {
		t.Fatalf("unmarshal embedded defaults: %v", err)
	}
	o := cfg.Orchestrator
	if o.Pool.MaxTotalAgents != 8 {
		t.Errorf("embedded pool.max_total_agents = %d, want 8", o.Pool.MaxTotalAgents)
	}
	if o.Defaults.Topology != "hub" {
		t.Errorf("embedded defaults.topology = %q, want hub", o.Defaults.Topology)
	}
	if o.Defaults.RunTimeout != "10m" {
		t.Errorf("embedded defaults.run_timeout = %q, want 10m", o.Defaults.RunTimeout)
	}
	if o.Defaults.ActivityTimeout != "" {
		t.Errorf("embedded defaults.activity_timeout = %q, want unset (2m fallback)", o.Defaults.ActivityTimeout)
	}
	if !o.Retention.Enabled || o.Retention.Days != 7 {
		t.Errorf("embedded retention = %+v, want enabled=true days=7", o.Retention)
	}
	if o.DefaultTemplate != "" || len(o.Templates) != 0 {
		t.Errorf("embedded templates/default_template = %q/%v, want unset", o.DefaultTemplate, o.Templates)
	}
}

func TestOrchestratorEnvOverridesMatchDocs(t *testing.T) {
	t.Setenv("GOA_ORCHESTRATOR_DEFAULT_TEMPLATE", "env-tmpl")
	t.Setenv("GOA_ORCHESTRATOR_DEFAULTS_TOPOLOGY", "fanout")
	t.Setenv("GOA_ORCHESTRATOR_DEFAULTS_ENTRY_ROLE", "lead")
	t.Setenv("GOA_ORCHESTRATOR_DEFAULTS_RUN_TIMEOUT", "15m")
	t.Setenv("GOA_ORCHESTRATOR_DEFAULTS_ACTIVITY_TIMEOUT", "45s")
	t.Setenv("GOA_ORCHESTRATOR_POOL_MAX_TOTAL_AGENTS", "12")
	// Maps must NOT be overwritten by GOA_* env vars (walkStructForEnv only
	// recurses into structs and sets scalar leaves).
	t.Setenv("GOA_ORCHESTRATOR_TEMPLATES", "should-not-apply")
	t.Setenv("GOA_ORCHESTRATOR_ROLES", "should-not-apply")

	cfg := &Config{Orchestrator: OrchestratorConfig{
		DefaultTemplate: "base-tmpl",
		Templates:       map[string]OrchestratorTemplate{"base-tmpl": {Topology: OrchestratorTopologyHub}},
		Roles:           map[string]OrchestratorRole{"coder": {Model: "m1"}},
	}}
	(&CascadeLoader{}).applyEnvOverrides(cfg)
	o := cfg.Orchestrator
	if o.DefaultTemplate != "env-tmpl" {
		t.Errorf("DefaultTemplate = %q, want env-tmpl", o.DefaultTemplate)
	}
	if o.Defaults.Topology != "fanout" || o.Defaults.EntryRole != "lead" ||
		o.Defaults.RunTimeout != "15m" || o.Defaults.ActivityTimeout != "45s" {
		t.Errorf("defaults env overrides not applied: %+v", o.Defaults)
	}
	if o.Pool.MaxTotalAgents != 12 {
		t.Errorf("MaxTotalAgents = %d, want 12", o.Pool.MaxTotalAgents)
	}
	if len(o.Templates) != 1 || o.Templates["base-tmpl"].Topology != OrchestratorTopologyHub {
		t.Errorf("templates map was mutated by env override: %+v", o.Templates)
	}
	if len(o.Roles) != 1 || o.Roles["coder"].Model != "m1" {
		t.Errorf("roles map was mutated by env override: %+v", o.Roles)
	}
}

func TestOrchestratorMergeRulesMatchDocs(t *testing.T) {
	base := &Config{Orchestrator: OrchestratorConfig{
		DefaultTemplate: "home-default",
		Roles: map[string]OrchestratorRole{
			"coder": {Model: "m1", ThinkingLevel: "high", AllowedTools: []string{"read"}},
		},
		Templates: map[string]OrchestratorTemplate{
			"shared": {Topology: OrchestratorTopologyHub, Roles: map[string]OrchestratorRole{
				"orchestrator": {Model: "m1"},
				"worker":       {Model: "m1"},
			}},
			"home-only": {Topology: OrchestratorTopologyPipeline, Roles: map[string]OrchestratorRole{
				"worker": {Model: "m1"},
			}},
		},
		Pool: OrchestratorPoolConfig{
			MaxTotalAgents:    8,
			MaxAgentsPerModel: map[string]int{"m1": 4, "m2": 2},
		},
		Defaults: OrchestratorDefaultsConfig{Topology: "hub", RunTimeout: "10m"},
		Retention: OrchestratorRetentionConfig{
			Enabled: true, Days: 7,
		},
	}}
	higher := &Config{Orchestrator: OrchestratorConfig{
		DefaultTemplate: "", // empty must NOT clear home-default
		Roles: map[string]OrchestratorRole{
			"coder": {Model: "m2"}, // whole-entry replacement: ThinkingLevel/Tools reset
		},
		Templates: map[string]OrchestratorTemplate{
			"shared": {Topology: OrchestratorTopologyFanout, Roles: map[string]OrchestratorRole{
				"worker": {Model: "m2"}, // whole-template replacement: orchestrator role gone
			}},
		},
		Pool: OrchestratorPoolConfig{
			MaxTotalAgents:    0, // 0 ignored by merge
			MaxAgentsPerModel: map[string]int{"m1": 6},
		},
		Defaults: OrchestratorDefaultsConfig{Topology: "fanout", RunTimeout: ""},
		Retention: OrchestratorRetentionConfig{
			Enabled: false, Days: 30, // programmatic literal: non-zero Days merges; explicit YAML false tested below
		},
	}}

	base.DeepMerge(higher)
	assertMergedOrchestratorFirstPass(t, base.Orchestrator)

	// YAML-decoded explicit retention keys merge per key: enabled=false and days=0
	// override inherited true / 30.
	var yamlRet OrchestratorRetentionConfig
	if err := yaml.Unmarshal([]byte("enabled: false\ndays: 0\n"), &yamlRet); err != nil {
		t.Fatalf("unmarshal retention overlay: %v", err)
	}
	base.DeepMerge(&Config{Orchestrator: OrchestratorConfig{Retention: yamlRet}})
	if base.Orchestrator.Retention.Enabled || base.Orchestrator.Retention.Days != 0 {
		t.Errorf("explicit YAML retention enabled=false days=0 not merged: %+v", base.Orchestrator.Retention)
	}

	// Non-empty default_template in higher layer DOES override.
	higher.Orchestrator.DefaultTemplate = "proj-default"
	base.DeepMerge(higher)
	if base.Orchestrator.DefaultTemplate != "proj-default" {
		t.Errorf("non-empty default_template override = %q, want proj-default", base.Orchestrator.DefaultTemplate)
	}
}

func assertMergedOrchestratorFirstPass(t *testing.T, o OrchestratorConfig) {
	t.Helper()
	assertMergedOrchestratorRolesAndTemplates(t, o)
	assertMergedOrchestratorPoolAndDefaults(t, o)
}

func assertMergedOrchestratorRolesAndTemplates(t *testing.T, o OrchestratorConfig) {
	t.Helper()
	if o.DefaultTemplate != "home-default" {
		t.Errorf("empty default_template cleared inherited default: %q", o.DefaultTemplate)
	}
	if o.Roles["coder"].Model != "m2" || o.Roles["coder"].ThinkingLevel != "" || o.Roles["coder"].AllowedTools != nil {
		t.Errorf("role merge did not replace whole role entry: %+v", o.Roles["coder"])
	}
	shared := o.Templates["shared"]
	if shared.Topology != OrchestratorTopologyFanout || len(shared.Roles) != 1 || shared.Roles["worker"].Model != "m2" {
		t.Errorf("shared template not wholly replaced per ID: %+v", shared)
	}
	if _, ok := o.Templates["home-only"]; !ok {
		t.Errorf("unrelated home template lost on per-ID merge")
	}
}

func assertMergedOrchestratorPoolAndDefaults(t *testing.T, o OrchestratorConfig) {
	t.Helper()
	if o.Pool.MaxTotalAgents != 8 || o.Pool.MaxAgentsPerModel["m1"] != 6 || o.Pool.MaxAgentsPerModel["m2"] != 2 {
		t.Errorf("pool merge mismatch: %+v", o.Pool)
	}
	if o.Defaults.Topology != "fanout" || o.Defaults.RunTimeout != "10m" {
		t.Errorf("defaults merge mismatch: %+v", o.Defaults)
	}
	if !o.Retention.Enabled || o.Retention.Days != 30 {
		t.Errorf("retention merge = %+v, want enabled=true days=30 (non-zero Days merged, inherited Enabled kept)", o.Retention)
	}
}

func docValidationFixture() *Config {
	return &Config{
		ActiveProvider: "p1",
		ActiveModel:    "m1",
		Providers: []ProviderConfig{
			{ID: "p1", Endpoint: "http://127.0.0.1:1/v1"},
			{ID: "p2", Endpoint: "http://127.0.0.1:2/v1"},
		},
		Models: []ModelConfig{
			{ID: "m1", ProviderID: "p1", Model: "m1"},
			{ID: "m1-b", ProviderID: "p1", Model: "m1-b"},
			{ID: "other-p2", ProviderID: "p2", Model: "other-p2"},
		},
	}
}

func TestOrchestratorStrictTemplateValidationVsConfigValidate(t *testing.T) {
	base := docValidationFixture()
	validTmpl := OrchestratorTemplate{
		Topology: OrchestratorTopologyHub,
		Roles: map[string]OrchestratorRole{
			"orchestrator": {Provider: "p1", Model: "m1", ThinkingLevel: "xhigh"},
			"worker":       {Provider: "p1", Model: "m1-b"},
		},
	}
	if err := base.ValidateOrchestratorTemplate("review", validTmpl); err != nil {
		t.Fatalf("valid template rejected: %v", err)
	}

	cases := []struct {
		name string
		mut  func(*OrchestratorTemplate)
		want string
	}{
		{"missing provider", func(tm *OrchestratorTemplate) {
			r := tm.Roles["worker"]
			r.Provider = ""
			tm.Roles["worker"] = r
		}, ".provider: must be set"},
		{"provider mismatch with model", func(tm *OrchestratorTemplate) {
			r := tm.Roles["worker"]
			r.Provider = "p2"
			tm.Roles["worker"] = r
		}, "does not match model"},
		{"unknown model", func(tm *OrchestratorTemplate) {
			r := tm.Roles["worker"]
			r.Model = "ghost"
			tm.Roles["worker"] = r
		}, "not found in models list"},
		{"empty model never active fallback", func(tm *OrchestratorTemplate) {
			r := tm.Roles["worker"]
			r.Model = ""
			tm.Roles["worker"] = r
		}, ".model: must be set"},
		{"bad thinking level", func(tm *OrchestratorTemplate) {
			r := tm.Roles["worker"]
			r.ThinkingLevel = "ultra"
			tm.Roles["worker"] = r
		}, ".thinking_level"},
		{"negative context window", func(tm *OrchestratorTemplate) {
			r := tm.Roles["worker"]
			r.ContextWindow = -1
			tm.Roles["worker"] = r
		}, "context_window"},
		{"role name with colon", func(tm *OrchestratorTemplate) {
			tm.Roles["bad:name"] = tm.Roles["worker"]
		}, "must not contain ':'"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tm := validTmpl.Clone()
			tc.mut(&tm)
			err := base.ValidateOrchestratorTemplate("review", tm)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ValidateOrchestratorTemplate err = %v, want substring %q", err, tc.want)
			}
		})
	}

	// fanout and pipeline require at least one managed (non-orchestrator) role.
	for _, topo := range []string{OrchestratorTopologyFanout, OrchestratorTopologyPipeline} {
		tm := OrchestratorTemplate{
			Topology: topo,
			Roles:    map[string]OrchestratorRole{"orchestrator": {Provider: "p1", Model: "m1"}},
		}
		if err := base.ValidateOrchestratorTemplate("solo", tm); err == nil {
			t.Errorf("%s with only orchestrator role should fail strict template validation", topo)
		}
	}

	// Config.Validate() does NOT require template role provider (strict provider
	// check lives in ValidateOrchestratorTemplate / CRUD save).
	c := docValidationFixture()
	noProv := validTmpl.Clone()
	r := noProv.Roles["worker"]
	r.Provider = ""
	noProv.Roles["worker"] = r
	c.Orchestrator.Templates = map[string]OrchestratorTemplate{"review": noProv}
	if err := c.ValidateOrchestratorTemplate("review", noProv); err == nil {
		t.Fatal("strict validation unexpectedly accepted missing provider")
	}
	c.Orchestrator.DefaultTemplate = "review"
	if err := c.Validate(); err != nil {
		t.Errorf("Config.Validate() should accept missing template role provider (documented distinction): %v", err)
	}
	c.Orchestrator.DefaultTemplate = "absent"
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "orchestrator.default_template") {
		t.Errorf("Config.Validate() must reject missing default_template target, got %v", err)
	}
}

func TestOrchestratorStartupDanglingModelHealMatchesDocs(t *testing.T) {
	cfg := docValidationFixture()
	cfg.Orchestrator = OrchestratorConfig{
		Roles: map[string]OrchestratorRole{
			"legacy": {Model: "deleted-model", Provider: "p1", ThinkingLevel: "low"},
		},
		Templates: map[string]OrchestratorTemplate{
			"t": {Topology: OrchestratorTopologyHub, Roles: map[string]OrchestratorRole{
				"orchestrator": {Model: "deleted-model", Provider: "p1"},
				"keep":         {Model: "m1-b", Provider: "p1"},
			}},
		},
		Pool: OrchestratorPoolConfig{MaxAgentsPerModel: map[string]int{"deleted-model": 2, "m1-b": 3}},
	}
	var warnings int
	cfg.sanitizeDanglingModelRefs(func(string) { warnings++ })
	if warnings != 3 { // 1 legacy role + 1 template role + 1 pool cap
		t.Errorf("warning count = %d, want 3", warnings)
	}
	if got := cfg.Orchestrator.Roles["legacy"]; got.Model != "m1" || got.Provider != "p1" || got.ThinkingLevel != "low" {
		t.Errorf("legacy heal = %+v, want model m1 with provider/thinking preserved", got)
	}
	if got := cfg.Orchestrator.Templates["t"].Roles["orchestrator"]; got.Model != "m1" || got.Provider != "p1" {
		t.Errorf("template role heal = %+v, want model m1 provider p1", got)
	}
	if cfg.Orchestrator.Templates["t"].Roles["keep"].Model != "m1-b" {
		t.Errorf("known model was incorrectly healed")
	}
	if _, ok := cfg.Orchestrator.Pool.MaxAgentsPerModel["deleted-model"]; ok {
		t.Errorf("stale pool cap for deleted model not dropped")
	}
	if cfg.Orchestrator.Pool.MaxAgentsPerModel["m1-b"] != 3 {
		t.Errorf("valid pool cap changed")
	}

	// Fallback to models[0].id when active_model is not in the catalog.
	cfg.ActiveModel = ""
	cfg.Orchestrator.Roles["legacy"] = OrchestratorRole{Model: "also-gone", Provider: "p1"}
	cfg.sanitizeDanglingModelRefs(func(string) {})
	if got := cfg.Orchestrator.Roles["legacy"].Model; got != "m1" {
		t.Errorf("fallback model = %q, want first configured model m1", got)
	}
}
