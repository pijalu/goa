// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"strings"
	"testing"
)

func modelMainTestConfig() *Config {
	return &Config{
		ActiveProvider: "p1",
		ActiveModel:    "m1",
		Providers: []ProviderConfig{
			{ID: "p1", Endpoint: "http://127.0.0.1:1/v1"},
			{ID: "p2", Endpoint: "http://127.0.0.1:2/v1"},
		},
		Models: []ModelConfig{{ID: "m1", ProviderID: "p1", Model: "m1"}},
	}
}

func TestModelMainValidation(t *testing.T) {
	c := modelMainTestConfig()
	c.Orchestrator = OrchestratorConfig{
		Roles: map[string]OrchestratorRole{
			"orchestrator": {Model: ModelMain},
			"reviewer":     {Model: ModelMain, Provider: "p2"},
		},
		DefaultTemplate: "default",
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("ModelMain roles + default_template=default rejected: %v", err)
	}

	tmpl := OrchestratorTemplate{
		Topology: OrchestratorTopologyHub,
		Roles: map[string]OrchestratorRole{
			"orchestrator": {Model: ModelMain},
			"executor":     {Model: ModelMain, Provider: "p2"},
		},
	}
	if err := c.ValidateOrchestratorTemplate("main-t", tmpl); err != nil {
		t.Fatalf("template with model: main and optional provider rejected: %v", err)
	}
}

func requireConfigErrContains(t *testing.T, err error, want string, msg string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("%s: %v", msg, err)
	}
}

func TestModelMainProviderAndCatalogGuards(t *testing.T) {
	c := modelMainTestConfig()
	base := OrchestratorTemplate{
		Topology: OrchestratorTopologyHub,
		Roles: map[string]OrchestratorRole{
			"orchestrator": {Model: ModelMain},
			"executor":     {Model: ModelMain, Provider: "p2"},
		},
	}

	badProv := base.Clone()
	r := badProv.Roles["executor"]
	r.Provider = "missing-prov"
	badProv.Roles["executor"] = r
	requireConfigErrContains(t, c.ValidateOrchestratorTemplate("main-t", badProv), `provider "missing-prov" not found`, "main role with unknown provider must fail")

	nonMainNoProv := base.Clone()
	r = nonMainNoProv.Roles["executor"]
	r.Model = "m1"
	r.Provider = ""
	nonMainNoProv.Roles["executor"] = r
	requireConfigErrContains(t, c.ValidateOrchestratorTemplate("main-t", nonMainNoProv), "provider: must be set", "non-main role without provider must still fail")

	c.Orchestrator.Roles = map[string]OrchestratorRole{"bad": {Model: "not-in-catalog", Provider: "p1"}}
	requireConfigErrContains(t, c.Validate(), "not-in-catalog", "non-main unknown model must still fail Validate")
}

func TestModelMainStartupHealAndClearSkipSentinel(t *testing.T) {
	c := modelMainTestConfig()
	c.Orchestrator.Templates = map[string]OrchestratorTemplate{
		"heal-test": {
			Topology: OrchestratorTopologyHub,
			Roles: map[string]OrchestratorRole{
				"orchestrator": {Model: ModelMain},
				"ghost":        {Model: "deleted-model", Provider: "p1"},
			},
		},
	}
	c.sanitizeDanglingModelRefs()
	roles := c.Orchestrator.Templates["heal-test"].Roles
	if roles["orchestrator"].Model != ModelMain {
		t.Fatalf("startup heal rewrote model: main to %q", roles["orchestrator"].Model)
	}
	if roles["ghost"].Model != "m1" {
		t.Fatalf("startup heal did not rebind dangling model, got %q", roles["ghost"].Model)
	}
	c.ClearModelReferences(ModelMain)
	if roles["orchestrator"].Model != ModelMain {
		t.Fatal("ClearModelReferences(main) must not clear model: main sentinel roles")
	}
}

func assertBuiltinDefaultRoleEntries(t *testing.T, bt OrchestratorTemplate) {
	t.Helper()
	for _, name := range []string{"orchestrator", "executor", "reviewer"} {
		r, ok := bt.Roles[name]
		if !ok {
			t.Fatalf("built-in template missing role %q", name)
		}
		if r.Model != ModelMain {
			t.Fatalf("built-in role %q model = %q, want %q", name, r.Model, ModelMain)
		}
		if strings.TrimSpace(r.Prompt) == "" {
			t.Fatalf("built-in role %q has empty prompt", name)
		}
	}
}

func assertBuiltinReviewerReadOnly(t *testing.T, bt OrchestratorTemplate) {
	t.Helper()
	for _, tl := range bt.Roles["reviewer"].AllowedTools {
		for _, mutating := range []string{"write", "edit", "bash"} {
			if tl == mutating {
				t.Errorf("built-in reviewer AllowedTools must be read-only, found %q", mutating)
			}
		}
	}
}

func TestBuiltinOrchestratorTemplateShape(t *testing.T) {
	bt := BuiltinOrchestratorTemplate()
	if bt.Topology != OrchestratorTopologyHub {
		t.Fatalf("built-in topology = %q, want hub", bt.Topology)
	}
	if bt.EntryRole != "orchestrator" {
		t.Fatalf("built-in entry_role = %q, want orchestrator", bt.EntryRole)
	}
	if len(bt.Roles) != 3 {
		t.Fatalf("built-in roles len = %d, want 3", len(bt.Roles))
	}
	assertBuiltinDefaultRoleEntries(t, bt)
	assertBuiltinReviewerReadOnly(t, bt)
	if !strings.Contains(bt.Roles["orchestrator"].Prompt, "delegate") || !strings.Contains(bt.Roles["orchestrator"].Prompt, "reviewer") {
		t.Errorf("built-in coordinator prompt must instruct delegation and review flow: %q", bt.Roles["orchestrator"].Prompt)
	}

	bt2 := BuiltinOrchestratorTemplate()
	r0 := bt2.Roles["reviewer"]
	r0.AllowedTools[0] = "bash"
	bt2.Roles["reviewer"] = r0
	if BuiltinOrchestratorTemplate().Roles["reviewer"].AllowedTools[0] == "bash" {
		t.Fatal("BuiltinOrchestratorTemplate returned aliased tool slice")
	}
}

func TestEffectiveOrchestratorTemplatesCloneAndOverride(t *testing.T) {
	userT := OrchestratorTemplate{
		Topology:  OrchestratorTopologyPipeline,
		EntryRole: "Lead",
		Roles: map[string]OrchestratorRole{
			"lead": {Model: ModelMain, AllowedTools: []string{"read"}},
		},
	}
	oCfg := OrchestratorConfig{Templates: map[string]OrchestratorTemplate{"alpha": userT}}
	eff := EffectiveOrchestratorTemplates(oCfg)
	if len(eff) != 2 {
		t.Fatalf("effective catalog len = %d, want 2 (alpha + built-in default)", len(eff))
	}
	alphaCopy := eff["alpha"]
	if alphaCopy.EntryRole != "Lead" {
		t.Fatalf("effective clone lost EntryRole: %+v", alphaCopy)
	}
	ra := alphaCopy.Roles["lead"]
	ra.AllowedTools[0] = "write"
	alphaCopy.Roles["lead"] = ra
	eff["alpha"] = alphaCopy
	if oCfg.Templates["alpha"].Roles["lead"].AllowedTools[0] != "read" {
		t.Fatal("EffectiveOrchestratorTemplates aliased user AllowedTools slice")
	}
	bd := eff["default"]
	bd.Roles["orchestrator"] = OrchestratorRole{Prompt: "mutated"}
	if BuiltinOrchestratorTemplate().Roles["orchestrator"].Prompt == "mutated" {
		t.Fatal("mutating effective default mutated built-in template source")
	}

	oCfg.Templates["default"] = userT
	eff2 := EffectiveOrchestratorTemplates(oCfg)
	if eff2["default"].Topology != OrchestratorTopologyPipeline || eff2["default"].EntryRole != "Lead" {
		t.Fatalf("user default override did not replace built-in: %+v", eff2["default"])
	}
}

func TestEntryRoleCloneAndMerge(t *testing.T) {
	tmpl := OrchestratorTemplate{Topology: OrchestratorTopologyHub, EntryRole: "Lead"}
	if cl := tmpl.Clone(); cl.EntryRole != "Lead" {
		t.Fatalf("template Clone lost EntryRole: %+v", cl)
	}
	base := &Config{Orchestrator: OrchestratorConfig{Defaults: OrchestratorDefaultsConfig{EntryRole: "Lead"}}}
	base.mergeOrchestrator(&Config{Orchestrator: OrchestratorConfig{Defaults: OrchestratorDefaultsConfig{EntryRole: "Coordinator"}}})
	if base.Orchestrator.Defaults.EntryRole != "Coordinator" {
		t.Fatalf("mergeOrchestrator did not adopt non-empty EntryRole: %q", base.Orchestrator.Defaults.EntryRole)
	}
	base.mergeOrchestrator(&Config{})
	if base.Orchestrator.Defaults.EntryRole != "Coordinator" {
		t.Fatalf("empty merge overwrote EntryRole: %q", base.Orchestrator.Defaults.EntryRole)
	}
}

func TestEntryRoleValidation(t *testing.T) {
	c := modelMainTestConfig()
	c.Orchestrator.Templates = map[string]OrchestratorTemplate{
		"lead-hub": {
			Topology: OrchestratorTopologyHub,
			Roles: map[string]OrchestratorRole{
				"Lead":   {Provider: "p1", Model: "m1"},
				"worker": {Provider: "p1", Model: "m1"},
			},
		},
	}
	lt := c.Orchestrator.Templates["lead-hub"]
	lt.EntryRole = "lEaD"
	c.Orchestrator.Templates["lead-hub"] = lt
	if err := c.Validate(); err != nil {
		t.Fatalf("case-insensitive entry_role matching role Lead rejected: %v", err)
	}

	lt.EntryRole = "ghost"
	c.Orchestrator.Templates["lead-hub"] = lt
	requireConfigErrContains(t, c.Validate(), "entry_role", "unknown template entry_role must fail Validate")
	requireConfigErrContains(t, c.ValidateOrchestratorTemplate("lead-hub", lt), "entry_role", "unknown template entry_role must fail ValidateOrchestratorTemplate")

	c.Orchestrator.Templates = nil
	c.Orchestrator.Defaults.EntryRole = "lead_role"
	if err := c.Validate(); err != nil {
		t.Fatalf("valid defaults.entry_role absent from current template rejected: %v", err)
	}
	c.Orchestrator.Defaults.EntryRole = "bad role:name"
	requireConfigErrContains(t, c.Validate(), "orchestrator.defaults.entry_role", "malformed defaults.entry_role must fail Validate")
}

func TestResolveEntryRoleCases(t *testing.T) {
	cases := []struct {
		name string
		def  string
		role map[string]OrchestratorRole
		want string
	}{
		{"canonical match", "Lead", map[string]OrchestratorRole{"lead": {}}, "lead"},
		{"mixed case role key", "lead", map[string]OrchestratorRole{"Lead": {}}, "lead"},
		{"missing role falls back", "ghost", map[string]OrchestratorRole{"orchestrator": {}, "worker": {}}, "orchestrator"},
		{"empty default", "", map[string]OrchestratorRole{"lead": {}}, "orchestrator"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveEntryRole(OrchestratorConfig{Defaults: OrchestratorDefaultsConfig{EntryRole: tc.def}}, tc.role)
			if got != tc.want {
				t.Errorf("ResolveEntryRole = %q, want %q", got, tc.want)
			}
		})
	}
}
