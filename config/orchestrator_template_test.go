// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func templateTestRole(model, level string) OrchestratorRole {
	return OrchestratorRole{
		Provider:      "p1",
		Model:         model,
		ThinkingLevel: level,
		AllowedTools:  []string{"read", "write"},
		Prompt:        "template prompt",
	}
}

func TestOrchestratorTemplateYAMLRoundTrip(t *testing.T) {
	original := Config{
		Orchestrator: OrchestratorConfig{
			DefaultTemplate: "review",
			Templates: map[string]OrchestratorTemplate{
				"review": {
					Topology: OrchestratorTopologyHub,
					Roles: map[string]OrchestratorRole{
						"orchestrator": templateTestRole("m1", AgenticThinkingXHigh),
						"worker":       templateTestRole("m2", AgenticThinkingHigh),
					},
				},
			},
		},
	}
	data, err := yaml.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Config
	if err := yaml.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Orchestrator.DefaultTemplate != "review" {
		t.Fatalf("default_template = %q", decoded.Orchestrator.DefaultTemplate)
	}
	got := decoded.Orchestrator.Templates["review"]
	if got.Topology != OrchestratorTopologyHub || got.Roles["worker"].ThinkingLevel != AgenticThinkingHigh {
		t.Fatalf("decoded template = %+v", got)
	}
}

func TestOrchestratorTemplateMergeReplacesByIDAndCopies(t *testing.T) {
	base := &Config{Orchestrator: OrchestratorConfig{
		DefaultTemplate: "base",
		Templates: map[string]OrchestratorTemplate{
			"shared": {
				Topology: OrchestratorTopologyHub,
				Roles: map[string]OrchestratorRole{
					"orchestrator": templateTestRole("m1", AgenticThinkingHigh),
					"reviewer":     templateTestRole("m1", AgenticThinkingHigh),
				},
			},
			"base": {Topology: OrchestratorTopologyPipeline, Roles: map[string]OrchestratorRole{
				"worker": templateTestRole("m1", AgenticThinkingLow),
			}},
		},
	}}
	override := &Config{Orchestrator: OrchestratorConfig{
		DefaultTemplate: "new",
		Templates: map[string]OrchestratorTemplate{
			"shared": {Topology: OrchestratorTopologyFanout, Roles: map[string]OrchestratorRole{
				"worker": templateTestRole("m2", AgenticThinkingXHigh),
			}},
			"new": {Topology: OrchestratorTopologyHub, Roles: map[string]OrchestratorRole{
				"orchestrator": templateTestRole("m2", AgenticThinkingXHigh),
			}},
		},
	}}

	base.DeepMerge(override)
	if base.Orchestrator.DefaultTemplate != "new" {
		t.Fatalf("default_template = %q, want new", base.Orchestrator.DefaultTemplate)
	}
	if base.Orchestrator.Templates["base"].Topology != OrchestratorTopologyPipeline {
		t.Fatal("unrelated base template was removed")
	}
	shared := base.Orchestrator.Templates["shared"]
	if shared.Topology != OrchestratorTopologyFanout || len(shared.Roles) != 1 || shared.Roles["worker"].Model != "m2" {
		t.Fatalf("same-ID template was not replaced wholesale: %+v", shared)
	}
	if _, exists := shared.Roles["orchestrator"]; exists {
		t.Fatal("lower-precedence role leaked into replaced template")
	}

	overrideRole := override.Orchestrator.Templates["shared"].Roles["worker"]
	overrideRole.AllowedTools[0] = "changed"
	overrideRole.Prompt = "changed"
	override.Orchestrator.Templates["shared"].Roles["worker"] = overrideRole
	if base.Orchestrator.Templates["shared"].Roles["worker"].AllowedTools[0] != "read" {
		t.Fatal("merged template aliases override AllowedTools")
	}
	if base.Orchestrator.Templates["shared"].Roles["worker"].Prompt != "template prompt" {
		t.Fatal("merged template role value changed with override")
	}
}

func TestOrchestratorTemplateCloneAndConfigDeepCopyIsolateNestedState(t *testing.T) {
	cfg := &Config{Orchestrator: OrchestratorConfig{
		Templates: map[string]OrchestratorTemplate{
			"one": {Topology: OrchestratorTopologyHub, Roles: map[string]OrchestratorRole{
				"worker": templateTestRole("m1", AgenticThinkingHigh),
			}},
		},
		Pool: OrchestratorPoolConfig{MaxAgentsPerModel: map[string]int{"m1": 2}},
	}}
	clone := cfg.Orchestrator.Clone()
	role := clone.Templates["one"].Roles["worker"]
	role.AllowedTools[0] = "bash"
	role.Prompt = "changed"
	clone.Templates["one"].Roles["worker"] = role
	delete(clone.Templates, "one")
	clone.Pool.MaxAgentsPerModel["m1"] = 99

	if cfg.Orchestrator.Templates["one"].Roles["worker"].AllowedTools[0] != "read" ||
		cfg.Orchestrator.Templates["one"].Roles["worker"].Prompt != "template prompt" ||
		cfg.Orchestrator.Pool.MaxAgentsPerModel["m1"] != 2 {
		t.Fatal("OrchestratorConfig.Clone aliased source maps or slices")
	}

	copied := cfg.DeepCopy()
	copiedRole := copied.Orchestrator.Templates["one"].Roles["worker"]
	copiedRole.AllowedTools[0] = "bash"
	copied.Orchestrator.Templates["one"].Roles["worker"] = copiedRole
	if cfg.Orchestrator.Templates["one"].Roles["worker"].AllowedTools[0] != "read" {
		t.Fatal("Config.DeepCopy aliased template AllowedTools")
	}
}

func TestOrchestratorTemplateValidationPaths(t *testing.T) {
	for _, tc := range templateValidationCases() {
		t.Run(tc.name, tc.run)
	}
	for _, id := range invalidTemplateIDs() {
		t.Run("invalid id "+id, templateInvalidIDCase{id: id}.run)
	}
}

func templateValidationCases() []templateValidationCase {
	validRole := templateTestRole("m1", AgenticThinkingHigh)
	return []templateValidationCase{
		{name: "valid", templates: map[string]OrchestratorTemplate{
			"review.one_2": {Topology: OrchestratorTopologyHub, Roles: map[string]OrchestratorRole{"worker": validRole}},
		}, defaultTemplate: "review.one_2"},
		{name: "default missing", templates: map[string]OrchestratorTemplate{
			"ok": {Topology: OrchestratorTopologyHub, Roles: map[string]OrchestratorRole{"worker": validRole}},
		}, defaultTemplate: "absent", want: "orchestrator.default_template"},
		{name: "empty topology", templates: map[string]OrchestratorTemplate{
			"ok": {Roles: map[string]OrchestratorRole{"worker": validRole}},
		}, want: "orchestrator.templates.ok.topology"},
		{name: "bad topology", templates: map[string]OrchestratorTemplate{
			"ok": {Topology: "star", Roles: map[string]OrchestratorRole{"worker": validRole}},
		}, want: "orchestrator.templates.ok.topology"},
		{name: "no roles", templates: map[string]OrchestratorTemplate{
			"ok": {Topology: OrchestratorTopologyHub},
		}, want: "orchestrator.templates.ok.roles"},
		{name: "unknown model", templates: map[string]OrchestratorTemplate{
			"ok": {Topology: OrchestratorTopologyHub, Roles: map[string]OrchestratorRole{
				"worker": templateTestRole("ghost", AgenticThinkingHigh),
			}},
		}, want: "orchestrator.templates.ok.roles.worker.model"},
		{name: "bad thinking", templates: map[string]OrchestratorTemplate{
			"ok": {Topology: OrchestratorTopologyHub, Roles: map[string]OrchestratorRole{
				"worker": templateTestRole("m1", "ultra"),
			}},
		}, want: "orchestrator.templates.ok.roles.worker.thinking_level"},
	}
}

type templateValidationCase struct {
	name            string
	templates       map[string]OrchestratorTemplate
	defaultTemplate string
	want            string
}

func (c templateValidationCase) run(t *testing.T) {
	cfg := &Config{Models: []ModelConfig{{ID: "m1"}}, Orchestrator: OrchestratorConfig{
		Templates: c.templates, DefaultTemplate: c.defaultTemplate,
	}}
	err := cfg.Validate()
	if c.want == "" {
		if err != nil {
			t.Fatalf("Validate() = %v", err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), c.want) {
		t.Fatalf("Validate() = %v, want substring %q", err, c.want)
	}
}

func invalidTemplateIDs() []string {
	return []string{"", ".", "..", ".lead", "_lead", " leading", "trailing ", "has:colon", "has,comma", "has=eq", "has/slash", "has\\back", "bad$id", "has?query", "-leading", strings.Repeat("x", 65)}
}

type templateInvalidIDCase struct {
	id string
}

func (c templateInvalidIDCase) run(t *testing.T) {
	cfg := &Config{Models: []ModelConfig{{ID: "m1"}}, Orchestrator: OrchestratorConfig{
		Templates: map[string]OrchestratorTemplate{c.id: {
			Topology: OrchestratorTopologyHub,
			Roles:    map[string]OrchestratorRole{"worker": templateTestRole("m1", AgenticThinkingHigh)},
		}},
	}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "orchestrator.templates") {
		t.Fatalf("Validate() for ID %q = %v", c.id, err)
	}
}

func TestValidateOrchestratorTemplateIDFreeForm(t *testing.T) {
	valid := []string{
		"My orchestrator", "Refactor v2", "Équipe QA", "build.v2_beta-1",
		"A", "1 template", "name with  double space inside",
		strings.Repeat("a", 63) + "x", strings.Repeat("é", 63) + "Q", // 64 runes (>64 bytes for é)
	}
	for _, id := range valid {
		if err := ValidateOrchestratorTemplateID(id); err != nil {
			t.Errorf("ValidateOrchestratorTemplateID(%q) = %v, want nil", id, err)
		}
		cfg := &Config{
			Providers: []ProviderConfig{{ID: "p1"}},
			Models:    []ModelConfig{{ID: "m1", ProviderID: "p1"}},
			Orchestrator: OrchestratorConfig{Templates: map[string]OrchestratorTemplate{
				id: {Topology: OrchestratorTopologyHub, Roles: map[string]OrchestratorRole{"worker": {Model: "m1", Provider: "p1"}}},
			}},
		}
		if err := cfg.Validate(); err != nil {
			t.Errorf("cfg.Validate() with template key %q = %v, want nil", id, err)
		}
	}

	invalid := []string{
		"", " ", " leading", "trailing ", " leading and trailing ",
		".", "..", ".lead", "-lead", "_lead", "- My",
		"has:colon", "has,comma", "has=eq", "has/slash", "has\\backslash",
		"bad$id", "has?query", "tab\there", "new\nline", "cr\rhere", "non\u00a0breaking",
		"bad\x00nul", strings.Repeat("x", 65), strings.Repeat("é", 65),
	}
	for _, id := range invalid {
		if err := ValidateOrchestratorTemplateID(id); err == nil {
			t.Errorf("ValidateOrchestratorTemplateID(%q) = nil, want error", id)
		}
		tmpl := OrchestratorTemplate{Topology: OrchestratorTopologyHub, Roles: map[string]OrchestratorRole{"worker": {Model: ModelMain}}}
		if err := (&Config{}).ValidateOrchestratorTemplate(id, tmpl); err == nil {
			t.Errorf("ValidateOrchestratorTemplate(%q) = nil, want error", id)
		}
	}
}

func TestValidateOrchestratorTemplateBindingsForUse(t *testing.T) {
	for _, tc := range templateBindingCases() {
		t.Run(tc.name, tc.run)
	}
}

func templateBindingCases() []templateBindingCase {
	baseRole := templateTestRole("m1", AgenticThinkingXHigh)
	return []templateBindingCase{
		{name: "valid", role: baseRole},
		{name: "provider required", role: withTemplateProvider(baseRole, ""), want: "provider"},
		{name: "unknown provider", role: withTemplateProvider(baseRole, "absent"), want: "provider"},
		{name: "mismatched provider", role: withTemplateProvider(baseRole, "p2"), want: "provider"},
		{name: "unknown model", role: withTemplateModel(baseRole, "absent"), want: "model"},
		{name: "fanout needs managed role", roles: map[string]OrchestratorRole{"orchestrator": baseRole}, want: "managed role"},
	}
}

type templateBindingCase struct {
	name  string
	role  OrchestratorRole
	roles map[string]OrchestratorRole
	want  string
}

func (c templateBindingCase) run(t *testing.T) {
	baseRole := templateTestRole("m1", AgenticThinkingXHigh)
	cfg := &Config{
		Providers: []ProviderConfig{{ID: "p1"}, {ID: "p2"}},
		Models:    []ModelConfig{{ID: "m1", ProviderID: "p1", Model: "wire"}},
	}
	roles := c.roles
	if roles == nil {
		roles = map[string]OrchestratorRole{"orchestrator": c.role, "worker": baseRole}
	}
	tmpl := OrchestratorTemplate{Topology: OrchestratorTopologyHub, Roles: roles}
	if c.name == "fanout needs managed role" {
		tmpl.Topology = OrchestratorTopologyFanout
	}
	err := cfg.ValidateOrchestratorTemplate("t", tmpl)
	if c.want == "" {
		if err != nil {
			t.Fatalf("ValidateOrchestratorTemplate() = %v", err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), c.want) {
		t.Fatalf("ValidateOrchestratorTemplate() = %v, want %q", err, c.want)
	}
}

func withTemplateProvider(role OrchestratorRole, provider string) OrchestratorRole {
	role.Provider = provider
	return role
}

func withTemplateModel(role OrchestratorRole, model string) OrchestratorRole {
	role.Model = model
	return role
}

func TestClearModelReferencesCoversTemplates(t *testing.T) {
	cfg := &Config{}
	cfg.Orchestrator.Roles = map[string]OrchestratorRole{"legacy": {Model: "dead"}}
	cfg.Orchestrator.Pool.MaxAgentsPerModel = map[string]int{"dead": 2, "keep": 3}
	cfg.Orchestrator.Templates = map[string]OrchestratorTemplate{
		"one": {Roles: map[string]OrchestratorRole{
			"orchestrator": {Model: "dead"}, "worker": {Model: "keep"},
		}},
		"two": {Roles: map[string]OrchestratorRole{
			"reviewer": {Model: "dead"},
		}},
	}
	cfg.ClearModelReferences("dead")
	if cfg.Orchestrator.Roles["legacy"].Model != "" {
		t.Fatal("legacy role model not cleared")
	}
	for name, tmpl := range cfg.Orchestrator.Templates {
		for roleName, role := range tmpl.Roles {
			if role.Model == "dead" {
				t.Fatalf("%s/%s retained deleted model", name, roleName)
			}
		}
	}
	if cfg.Orchestrator.Templates["one"].Roles["worker"].Model != "keep" {
		t.Fatal("unrelated template model changed")
	}
	if _, exists := cfg.Orchestrator.Pool.MaxAgentsPerModel["dead"]; exists {
		t.Fatal("deleted model pool cap retained")
	}
}

func TestSanitizeDanglingTemplateModelRefs(t *testing.T) {
	cfg := &Config{
		ActiveModel: "m1",
		Models:      []ModelConfig{{ID: "m1", ProviderID: "p1", Model: "wire"}},
		Orchestrator: OrchestratorConfig{Templates: map[string]OrchestratorTemplate{
			"review": {Topology: OrchestratorTopologyHub, Roles: map[string]OrchestratorRole{
				"orchestrator": {Model: "m1", Provider: "p1"},
				"worker":       {Model: "ghost", Provider: "p1"},
			}},
		}},
	}
	var warnings []string
	cfg.sanitizeDanglingModelRefs(func(message string) { warnings = append(warnings, message) })
	if got := cfg.Orchestrator.Templates["review"].Roles["worker"].Model; got != "m1" {
		t.Fatalf("healed template worker model = %q, want m1", got)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "orchestrator.templates.review.roles.worker.model") {
		t.Fatalf("warnings = %v", warnings)
	}
	if got := cfg.Orchestrator.Templates["review"].Roles["orchestrator"].Model; got != "m1" {
		t.Fatal("valid template role was changed")
	}
}
