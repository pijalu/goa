// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"encoding/hex"
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/tui"
)

func templateRoleFixture(provider, model, level, prompt string, tools ...string) config.OrchestratorRole {
	return config.OrchestratorRole{
		Provider:      provider,
		Model:         model,
		ThinkingLevel: level,
		Prompt:        prompt,
		AllowedTools:  append([]string(nil), tools...),
	}
}

func templateCatalogFixture() *config.Config {
	return &config.Config{
		ActiveModel: "session-m",
		Providers:   []config.ProviderConfig{{ID: "p1"}, {ID: "p2"}},
		Models: []config.ModelConfig{
			{ID: "m1", ProviderID: "p1", Model: "wire-m1"},
			{ID: "m2", ProviderID: "p2", Model: "wire-m2"},
			{ID: "session-m", ProviderID: "p1", Model: "wire-session"},
		},
		Orchestrator: config.OrchestratorConfig{
			Defaults: config.OrchestratorDefaultsConfig{
				Topology:        config.OrchestratorTopologyPipeline,
				RunTimeout:      "45m",
				ActivityTimeout: "3m",
			},
			Roles: map[string]config.OrchestratorRole{
				"legacy-coder": templateRoleFixture("p1", "m1", "medium", "legacy prompt", "read"),
			},
			Pool: config.OrchestratorPoolConfig{
				MaxTotalAgents:    7,
				MaxAgentsPerModel: map[string]int{"m1": 2, "m2": 3},
			},
			Retention: config.OrchestratorRetentionConfig{Enabled: true, Days: 14},
			Templates: map[string]config.OrchestratorTemplate{
				"review": {
					Topology: config.OrchestratorTopologyHub,
					Roles: map[string]config.OrchestratorRole{
						"orchestrator": templateRoleFixture("p1", "m1", "xhigh", "coordinate", "read"),
						"worker":       templateRoleFixture("p2", "m2", "high", "implement", "read", "write", "bash"),
					},
				},
				"zeta": {
					Topology: config.OrchestratorTopologyFanout,
					Roles: map[string]config.OrchestratorRole{
						"worker": templateRoleFixture("p2", "m2", "low", "zeta work"),
					},
				},
				"alpha": {
					Topology: config.OrchestratorTopologyFanout,
					Roles: map[string]config.OrchestratorRole{
						"worker": templateRoleFixture("p1", "m1", "medium", "alpha work"),
					},
				},
			},
		},
	}
}

func mustResolveTemplate(t *testing.T, cfg *config.Config, in OrchestrateInput, interactive bool) (ResolvedOrchestrateConfig, bool) {
	t.Helper()
	res, picker, err := ResolveOrchestrateConfig(cfg, in, interactive)
	if err != nil {
		t.Fatalf("ResolveOrchestrateConfig(%+v) unexpected error: %v", in, err)
	}
	return res, picker
}

func TestResolveOrchestrateTemplateTopologyPrecedence(t *testing.T) {
	cases := []struct {
		name         string
		templateID   string
		topologyIn   string
		wantTopology string
	}{
		{"explicit topology overrides template and legacy default", "review", "fanout", "fanout"},
		{"template topology beats legacy default", "review", "", "hub"},
		{"template topology fanout used", "zeta", "", "fanout"},
		{"explicit pipeline overrides template topology", "zeta", "pipeline", "pipeline"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := templateCatalogFixture()
			res, picker := mustResolveTemplate(t, cfg, OrchestrateInput{Template: tc.templateID, Topology: tc.topologyIn}, false)
			if picker {
				t.Fatal("unexpected needsPicker for explicit template")
			}
			if res.Config.Defaults.Topology != tc.wantTopology {
				t.Errorf("topology = %q, want %q", res.Config.Defaults.Topology, tc.wantTopology)
			}
			if res.Source != OrchestrateSourceTemplate || res.Template != tc.templateID {
				t.Errorf("provenance = (%q, %q), want template/%s", res.Source, res.Template, tc.templateID)
			}
		})
	}

	t.Run("empty template topology falls back to legacy default then hub", func(t *testing.T) {
		cfg := templateCatalogFixture()
		tmpl := cfg.Orchestrator.Templates["review"]
		tmpl.Topology = ""
		cfg.Orchestrator.Templates["empty-topo"] = tmpl
		res, _ := mustResolveTemplate(t, cfg, OrchestrateInput{Template: "empty-topo"}, false)
		if res.Config.Defaults.Topology != config.OrchestratorTopologyPipeline {
			t.Errorf("topology = %q, want legacy default pipeline", res.Config.Defaults.Topology)
		}
		cfg.Orchestrator.Defaults.Topology = ""
		res, _ = mustResolveTemplate(t, cfg, OrchestrateInput{Template: "empty-topo"}, false)
		if res.Config.Defaults.Topology != config.OrchestratorTopologyHub {
			t.Errorf("topology = %q, want final fallback hub", res.Config.Defaults.Topology)
		}
	})
}

func TestResolveOrchestrateTemplateBindingsGlobalsAndIsolation(t *testing.T) {
	cfg := templateCatalogFixture()
	before := cfg.DeepCopy()

	res, _ := mustResolveTemplate(t, cfg, OrchestrateInput{Template: "review"}, false)
	assertResolvedRoleBindings(t, cfg, res)
	assertGlobalsPreservedInResolution(t, res)
	assertResolvedConfigIsolationAndProvenance(t, cfg, before, res)
}

func assertResolvedRoleBindings(t *testing.T, cfg *config.Config, res ResolvedOrchestrateConfig) {
	t.Helper()
	wantRoles := cfg.Orchestrator.Templates["review"].Roles
	if !reflect.DeepEqual(res.Config.Roles, wantRoles) {
		t.Errorf("resolved roles = %+v, want exact template bindings %+v", res.Config.Roles, wantRoles)
	}
	for name, r := range res.Config.Roles {
		if r.Model == cfg.ActiveModel {
			t.Errorf("role %s fell back to active session model %q", name, cfg.ActiveModel)
		}
	}
}

func assertGlobalsPreservedInResolution(t *testing.T, res ResolvedOrchestrateConfig) {
	t.Helper()
	// Global pool, retention, and timeouts remain global.
	if res.Config.Pool.MaxTotalAgents != 7 || res.Config.Pool.MaxAgentsPerModel["m2"] != 3 {
		t.Errorf("pool config not preserved: %+v", res.Config.Pool)
	}
	if res.Config.Retention.Days != 14 || !res.Config.Retention.Enabled {
		t.Errorf("retention not preserved: %+v", res.Config.Retention)
	}
	if res.Config.Defaults.RunTimeout != "45m" || res.Config.Defaults.ActivityTimeout != "3m" {
		t.Errorf("timeouts not preserved: %+v", res.Config.Defaults)
	}
}

func assertResolvedConfigIsolationAndProvenance(t *testing.T, cfg, before *config.Config, res ResolvedOrchestrateConfig) {
	t.Helper()
	// Resolved config omits catalog and default template and carries provenance.
	if res.Config.Templates != nil || res.Config.DefaultTemplate != "" {
		t.Errorf("resolved config retained template catalog/default: %+v", res.Config.Templates)
	}
	if res.SchemaVersion != 1 || len(res.Digest) != 64 {
		t.Errorf("snapshot metadata invalid: version=%d digest=%q", res.SchemaVersion, res.Digest)
	}
	if _, err := hex.DecodeString(res.Digest); err != nil {
		t.Errorf("digest is not hex: %v", err)
	}

	// Mutating resolved output must not mutate cfg or its catalog.
	w := res.Config.Roles["worker"]
	w.AllowedTools[0] = "mutated"
	w.Prompt = "mutated prompt"
	res.Config.Roles["worker"] = w
	delete(res.Config.Roles, "orchestrator")
	res.Config.Pool.MaxAgentsPerModel["m2"] = 999
	if !reflect.DeepEqual(cfg, before) {
		t.Fatalf("mutating resolved config mutated live global config or template catalog")
	}
	if res.Source != OrchestrateSourceTemplate {
		t.Errorf("source = %q, want template", res.Source)
	}
}

func TestResolveOrchestrateDefaultAndSelectionRules(t *testing.T) {
	t.Run("noninteractive with default uses default template", func(t *testing.T) {
		runNoninteractiveDefaultUsesDefaultTemplate(t)
	})
	t.Run("noninteractive with templates and no default fails explicitly", func(t *testing.T) {
		runExplicitSelectionErrorWithoutDefault(t)
	})
	t.Run("invalid configured default errors instead of legacy fallback", func(t *testing.T) {
		runInvalidConfiguredDefaultErrors(t)
	})
	t.Run("interactive without template requests picker and never auto-selects default", func(t *testing.T) {
		runInteractiveWithoutTemplateRequestsPicker(t)
	})
	t.Run("explicit template wins over default and picker", func(t *testing.T) {
		runExplicitTemplateWins(t)
	})
	t.Run("unknown template error lists sorted available IDs", func(t *testing.T) {
		runUnknownTemplateErrorListsSorted(t)
	})
}

func runNoninteractiveDefaultUsesDefaultTemplate(t *testing.T) {
	t.Helper()
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	res, picker := mustResolveTemplate(t, cfg, OrchestrateInput{}, false)
	if picker || res.Source != OrchestrateSourceTemplate || res.Template != "review" {
		t.Errorf("default selection got (%+v, picker=%v)", res, picker)
	}
}

func runExplicitSelectionErrorWithoutDefault(t *testing.T) {
	t.Helper()
	cfg := templateCatalogFixture()
	_, _, err := ResolveOrchestrateConfig(cfg, OrchestrateInput{}, false)
	if err == nil {
		t.Fatal("expected explicit selection error when default_template is unset")
	}
	msg := err.Error()
	// Must never implicitly choose alphabetically first "alpha".
	if !strings.Contains(msg, "alpha") || !strings.Contains(msg, "review") || !strings.Contains(msg, "zeta") {
		t.Errorf("selection error should list available IDs in sorted order: %v", err)
	}
	if strings.Index(msg, "alpha") > strings.Index(msg, "review") || strings.Index(msg, "review") > strings.Index(msg, "zeta") {
		t.Errorf("available template IDs not sorted in error: %v", err)
	}
}

func runInvalidConfiguredDefaultErrors(t *testing.T) {
	t.Helper()
	for _, tc := range []struct {
		name      string
		templates map[string]config.OrchestratorTemplate
	}{
		{"nonempty catalog", templateCatalogFixture().Orchestrator.Templates},
		{"empty catalog", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertInvalidConfiguredDefaultErrors(t, tc.templates)
		})
	}
}

func assertInvalidConfiguredDefaultErrors(t *testing.T, templates map[string]config.OrchestratorTemplate) {
	t.Helper()
	cfg := templateCatalogFixture()
	cfg.Orchestrator.Templates = templates
	cfg.Orchestrator.DefaultTemplate = "missing-default"
	_, _, err := ResolveOrchestrateConfig(cfg, OrchestrateInput{}, false)
	if err == nil || !strings.Contains(err.Error(), "default_template") {
		t.Fatalf("expected default_template configuration error, got %v", err)
	}
	// Interactive without explicit template must also not legacy-fallback on invalid default.
	if _, _, ierr := ResolveOrchestrateConfig(cfg, OrchestrateInput{}, true); ierr == nil {
		t.Fatal("expected default_template error for interactive call too")
	}
}

func runInteractiveWithoutTemplateRequestsPicker(t *testing.T) {
	t.Helper()
	for _, def := range []string{"", "review"} {
		cfg := templateCatalogFixture()
		cfg.Orchestrator.DefaultTemplate = def
		res, picker := mustResolveTemplate(t, cfg, OrchestrateInput{}, true)
		if !picker {
			t.Errorf("interactive without template (default=%q) did not request picker: %+v", def, res)
		}
	}
}

func runExplicitTemplateWins(t *testing.T) {
	t.Helper()
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	res, picker := mustResolveTemplate(t, cfg, OrchestrateInput{Template: "alpha"}, true)
	if picker || res.Template != "alpha" {
		t.Errorf("explicit template ignored: template=%q picker=%v", res.Template, picker)
	}
}

func runUnknownTemplateErrorListsSorted(t *testing.T) {
	t.Helper()
	cfg := templateCatalogFixture()
	_, _, err := ResolveOrchestrateConfig(cfg, OrchestrateInput{Template: "ghost"}, false)
	if err == nil {
		t.Fatal("expected unknown template error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "unknown template") || !strings.Contains(msg, "ghost") {
		t.Errorf("unexpected unknown-template error text: %v", err)
	}
	ia, ir, iz := strings.Index(msg, "alpha"), strings.Index(msg, "review"), strings.Index(msg, "zeta")
	if ia < 0 || !(ia < ir && ir < iz) {
		t.Errorf("available IDs missing or unsorted in error: %v", err)
	}
}

type bindingFailureCase struct {
	name   string
	mutate func(tmpl *config.OrchestratorTemplate)
	want   string
}

func bindingFailureCases() []bindingFailureCase {
	return []bindingFailureCase{
		{"missing role model", func(tm *config.OrchestratorTemplate) {
			r := tm.Roles["worker"]
			r.Model = ""
			tm.Roles["worker"] = r
		}, "model"},
		{"missing role provider", func(tm *config.OrchestratorTemplate) {
			r := tm.Roles["worker"]
			r.Provider = ""
			tm.Roles["worker"] = r
		}, "provider"},
		{"unknown model", func(tm *config.OrchestratorTemplate) {
			r := tm.Roles["worker"]
			r.Model = "ghost-model"
			tm.Roles["worker"] = r
		}, "model"},
		{"unknown provider", func(tm *config.OrchestratorTemplate) {
			r := tm.Roles["worker"]
			r.Provider = "ghost-provider"
			tm.Roles["worker"] = r
		}, "provider"},
		{"provider model mismatch", func(tm *config.OrchestratorTemplate) {
			r := tm.Roles["worker"]
			r.Provider = "p1" // m2 belongs to p2
			tm.Roles["worker"] = r
		}, "provider"},
		{"invalid thinking level", func(tm *config.OrchestratorTemplate) {
			r := tm.Roles["worker"]
			r.ThinkingLevel = "ultra"
			tm.Roles["worker"] = r
		}, "thinking_level"},
		{"fanout without managed role", func(tm *config.OrchestratorTemplate) {
			tm.Topology = "fanout"
			tm.Roles = map[string]config.OrchestratorRole{
				"orchestrator": tm.Roles["orchestrator"],
			}
		}, "managed role"},
	}
}

func TestResolveOrchestrateLegacyAndActiveModelCompatibility(t *testing.T) {
	t.Run("no templates preserves legacy roles", func(t *testing.T) {
		runLegacyNoTemplatesPreservesRoles(t)
	})
	t.Run("no templates and no roles synthesizes active model roles without mutating global", func(t *testing.T) {
		runLegacySynthesizesActiveModelRoles(t)
	})
	t.Run("template binding failures never fall back to active model", func(t *testing.T) {
		runTemplateBindingFailuresNeverFallBack(t)
	})
	t.Run("bare config without provider catalog still validates structure and models", func(t *testing.T) {
		runBareConfigValidatesStructure(t)
	})
}

func runLegacyNoTemplatesPreservesRoles(t *testing.T) {
	t.Helper()
	cfg := templateCatalogFixture()
	cfg.Orchestrator.Templates = nil
	res, picker := mustResolveTemplate(t, cfg, OrchestrateInput{}, false)
	if picker || res.Source != OrchestrateSourceLegacy || res.Template != "" {
		t.Fatalf("expected legacy resolution, got %+v picker=%v", res, picker)
	}
	if !reflect.DeepEqual(res.Config.Roles, cfg.Orchestrator.Roles) {
		t.Errorf("legacy roles not preserved: %+v vs %+v", res.Config.Roles, cfg.Orchestrator.Roles)
	}
	if res.Config.Defaults.Topology != config.OrchestratorTopologyPipeline {
		t.Errorf("legacy topology = %q, want pipeline", res.Config.Defaults.Topology)
	}
	// No aliasing of legacy role slices.
	lr := res.Config.Roles["legacy-coder"]
	lr.AllowedTools[0] = "changed"
	res.Config.Roles["legacy-coder"] = lr
	if cfg.Orchestrator.Roles["legacy-coder"].AllowedTools[0] != "read" {
		t.Error("legacy resolved AllowedTools aliased cfg")
	}
}

func runLegacySynthesizesActiveModelRoles(t *testing.T) {
	t.Helper()
	cfg := templateCatalogFixture()
	cfg.Orchestrator.Templates = nil
	cfg.Orchestrator.Roles = nil
	res, _ := mustResolveTemplate(t, cfg, OrchestrateInput{}, false)
	if !res.DefaultedRoles || res.Source != OrchestrateSourceLegacy {
		t.Fatalf("expected active-model default synthesis, got %+v", res)
	}
	for _, role := range []string{"orchestrator", "coder", "reviewer"} {
		if res.Config.Roles[role].Model != "session-m" {
			t.Errorf("synthesized role %s model = %q, want session-m", role, res.Config.Roles[role].Model)
		}
	}
	if cfg.Orchestrator.Roles != nil || cfg.ActiveModel != "session-m" {
		t.Errorf("synthesis mutated global config: roles=%v active=%q", cfg.Orchestrator.Roles, cfg.ActiveModel)
	}
}

func runTemplateBindingFailuresNeverFallBack(t *testing.T) {
	t.Helper()
	for _, tc := range bindingFailureCases() {
		t.Run(tc.name, func(t *testing.T) {
			runBindingFailureCase(t, tc)
		})
	}
}

func runBindingFailureCase(t *testing.T, tc bindingFailureCase) {
	t.Helper()
	cfg := templateCatalogFixture()
	tmpl := cfg.Orchestrator.Templates["review"].Clone()
	tc.mutate(&tmpl)
	cfg.Orchestrator.Templates["review"] = tmpl
	_, _, err := ResolveOrchestrateConfig(cfg, OrchestrateInput{Template: "review"}, false)
	if err == nil || !strings.Contains(err.Error(), tc.want) {
		t.Fatalf("ResolveOrchestrateConfig error = %v, want substring %q", err, tc.want)
	}
	if cfg.ActiveModel != "session-m" {
		t.Fatal("ActiveModel mutated during failed resolution")
	}
}

func runBareConfigValidatesStructure(t *testing.T) {
	t.Helper()
	cfg := &config.Config{
		ActiveModel: "session-m",
		Orchestrator: config.OrchestratorConfig{
			Templates: map[string]config.OrchestratorTemplate{
				"t": {Topology: "fanout", Roles: map[string]config.OrchestratorRole{
					"worker": {Model: "custom-m"},
				}},
			},
		},
	}
	res, _ := mustResolveTemplate(t, cfg, OrchestrateInput{Template: "t"}, false)
	if res.Config.Roles["worker"].Model != "custom-m" {
		t.Errorf("role model = %q, want custom-m", res.Config.Roles["worker"].Model)
	}
}

func TestResolveOrchestrateDigestDeterminism(t *testing.T) {
	build := func(order []string) *config.Config {
		cfg := templateCatalogFixture()
		roles := map[string]config.OrchestratorRole{}
		src := cfg.Orchestrator.Templates["review"].Roles
		for _, k := range order {
			roles[k] = src[k]
		}
		tmpl := cfg.Orchestrator.Templates["review"]
		tmpl.Roles = roles
		copied := *cfg
		copied.Orchestrator.Templates = map[string]config.OrchestratorTemplate{}
		for _, id := range []string{"zeta", "review", "alpha"} {
			copied.Orchestrator.Templates[id] = cfg.Orchestrator.Templates[id]
		}
		copied.Orchestrator.Templates["review"] = tmpl
		pool := map[string]int{}
		pool["m2"] = 3
		pool["m1"] = 2
		copied.Orchestrator.Pool.MaxAgentsPerModel = pool
		return &copied
	}
	c1 := build([]string{"worker", "orchestrator"})
	c2 := build([]string{"orchestrator", "worker"})
	r1, _ := mustResolveTemplate(t, c1, OrchestrateInput{Template: "review"}, false)
	r2, _ := mustResolveTemplate(t, c2, OrchestrateInput{Template: "review"}, false)
	if r1.Digest != r2.Digest || r1.Digest == "" {
		t.Fatalf("digest not deterministic across map insertion orders: %q vs %q", r1.Digest, r2.Digest)
	}

	// Topology override and role changes must change the digest.
	r3, _ := mustResolveTemplate(t, c1, OrchestrateInput{Template: "review", Topology: "pipeline"}, false)
	if r3.Digest == r1.Digest {
		t.Error("digest did not change with topology override")
	}
	c4 := build([]string{"worker", "orchestrator"})
	tm4 := c4.Orchestrator.Templates["review"]
	rm := tm4.Roles["worker"]
	rm.ThinkingLevel = "medium"
	tm4.Roles["worker"] = rm
	c4.Orchestrator.Templates["review"] = tm4
	r4, _ := mustResolveTemplate(t, c4, OrchestrateInput{Template: "review"}, false)
	if r4.Digest == r1.Digest {
		t.Error("digest did not change when selected role binding changed")
	}
}

type orchestrateNewCase struct {
	name         string
	args         []string
	defaultTmpl  string
	wantModel    string
	wantTopology string
}

func TestOrchestrateCommandNewRunsWithTemplatesViaRun(t *testing.T) {
	cases := []orchestrateNewCase{
		{"literal marker alone with objective", []string{":template:review", "objective=review code"}, "", "m2", "hub"},
		{"new literal marker", []string{"new", ":template:review", "objective=review code"}, "", "m2", "hub"},
		{"new template colon form", []string{"new", "template:review", "objective=review code"}, "", "m2", "hub"},
		{"topology override with marker", []string{"new", ":template:review", "topology:fanout", "objective=review code"}, "", "m2", "fanout"},
		{"noninteractive default template used", []string{"new", "objective=default run"}, "review", "m2", "hub"},
		{"legacy still runs with explicit template absent and no templates", []string{"new", "objective=legacy run"}, "", "m1", "pipeline"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runOrchestrateNewCase(t, tc)
		})
	}
}

func runOrchestrateNewCase(t *testing.T, tc orchestrateNewCase) {
	t.Helper()
	b := &fakeBuilder{}
	c := &OrchestrateCommand{Builder: b, Active: orchestrator.NewActiveRuntime(), RootDir: t.TempDir()}
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = tc.defaultTmpl
	if tc.defaultTmpl == "" && !strings.Contains(strings.Join(tc.args, " "), "template") {
		cfg.Orchestrator.Templates = nil
	}
	beforeActive := cfg.ActiveModel
	ctx := core.Context{Config: cfg}
	if err := c.Run(ctx, tc.args); err != nil {
		t.Fatalf("Run(%v) error: %v", tc.args, err)
	}
	cancelActiveOnCleanup(t, c)
	if b.cfg.Roles == nil {
		t.Fatal("builder did not receive a runtime config")
	}
	assertBuilderRolesUseModel(t, b.cfg.Roles, tc.wantModel)
	if b.cfg.Defaults.Topology != tc.wantTopology {
		t.Errorf("builder topology = %q, want %q", b.cfg.Defaults.Topology, tc.wantTopology)
	}
	if b.cfg.Templates != nil {
		t.Error("builder received full template catalog in run config")
	}
	if cfg.ActiveModel != beforeActive {
		t.Errorf("ActiveModel mutated to %q", cfg.ActiveModel)
	}
}

func assertBuilderRolesUseModel(t *testing.T, roles map[string]config.OrchestratorRole, wantModel string) {
	t.Helper()
	foundModel := false
	for _, r := range roles {
		if r.Model == wantModel {
			foundModel = true
		}
		if r.Model == "session-m" {
			t.Errorf("a role fell back to session model: %+v", r)
		}
	}
	if !foundModel {
		t.Errorf("expected model %q in builder roles %+v", wantModel, roles)
	}
}

func TestOrchestrateCommandTemplateSelectionErrorsViaRun(t *testing.T) {
	newCmd := func() (*OrchestrateCommand, *config.Config) {
		b := &fakeBuilder{}
		c := &OrchestrateCommand{Builder: b, Active: orchestrator.NewActiveRuntime(), RootDir: t.TempDir()}
		cfg := templateCatalogFixture()
		return c, cfg
	}

	t.Run("noninteractive ambiguous new run fails", func(t *testing.T) {
		c, cfg := newCmd()
		err := c.Run(core.Context{Config: cfg}, []string{"new", "objective=ambiguous"})
		if err == nil || !strings.Contains(err.Error(), "template") {
			t.Fatalf("expected template selection error, got %v", err)
		}
		if c.Active.Get() != nil {
			t.Error("runtime started despite selection error")
		}
	})

	t.Run("unknown template fails with sorted available IDs", func(t *testing.T) {
		c, cfg := newCmd()
		err := c.Run(core.Context{Config: cfg}, []string{":template:ghost", "objective=obj"})
		if err == nil || !strings.Contains(err.Error(), "alpha") || !strings.Contains(err.Error(), "zeta") {
			t.Fatalf("expected unknown template error with available IDs, got %v", err)
		}
	})

	for _, sub := range [][]string{
		{"resume", "id=x", ":template:review"},
		{"list", "template:review"},
		{"status", ":template:review"},
	} {
		c, cfg := newCmd()
		if err := c.Run(core.Context{Config: cfg}, sub); err == nil {
			t.Errorf("Run(%v) expected template rejection error", sub)
		}
	}
}

func TestOrchestrateCommandInteractiveTemplatePicker(t *testing.T) {
	t.Run("sorted picker default highlight legacy option and template selection", func(t *testing.T) {
		runPickerSortedDefaultAndTemplateSelection(t)
	})
	t.Run("picker legacy choice uses legacy roles even with default template", func(t *testing.T) {
		runPickerLegacyChoiceUsesLegacyRoles(t)
	})
	t.Run("picker cancellation creates neither run nor mutation", func(t *testing.T) {
		runPickerCancellationCreatesNothing(t)
	})
	t.Run("explicit template skips picker and prompts objective", func(t *testing.T) {
		runPickerExplicitTemplateSkipsPicker(t)
	})
}

func cancelActiveOnCleanup(t *testing.T, c *OrchestrateCommand) {
	t.Helper()
	t.Cleanup(func() {
		if rt := c.Active.Get(); rt != nil {
			rt.Cancel()
		}
	})
}

func assertPickerItems(t *testing.T, gotItems []tui.SelectorItem) {
	t.Helper()
	if len(gotItems) != 6 { // alpha, default (built-in), review, zeta, legacy, + New template
		t.Fatalf("picker items = %d, want 6", len(gotItems))
	}
	if gotItems[0].Value != "alpha" || gotItems[1].Value != "default" || gotItems[2].Value != "review" || gotItems[3].Value != "zeta" {
		t.Errorf("picker template order not sorted: %+v", gotItems)
	}
	if !strings.Contains(gotItems[2].Label, "default") && !strings.Contains(gotItems[2].Description, "default") {
		t.Errorf("default template not marked as default: %+v", gotItems[1])
	}
	legacy := gotItems[len(gotItems)-2]
	if !strings.Contains(strings.ToLower(legacy.Label), "legacy") {
		t.Errorf("missing Legacy option: %+v", legacy)
	}
	newItem := gotItems[len(gotItems)-1]
	if newItem.Value != orchestratePickerNewValue || !strings.Contains(newItem.Label, "New template") {
		t.Errorf("missing + New template option: %+v", newItem)
	}
}

func runPickerSortedDefaultAndTemplateSelection(t *testing.T) {
	t.Helper()
	b := &fakeBuilder{}
	c := &OrchestrateCommand{Builder: b, Active: orchestrator.NewActiveRuntime(), RootDir: t.TempDir()}
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"

	var gotItems []tui.SelectorItem
	var gotCurrent string
	selectCalls := 0
	ctx := core.Context{Config: cfg}
	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, cb func(string, bool)) {
		selectCalls++
		gotItems = options
		gotCurrent = current
		cb("review", true)
	}
	ctx.ShowInputFunc = func(prompt, current string, cb func(string, bool)) {
		cb("objective from prompt", true)
	}

	if err := c.Run(ctx, []string{"new"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	cancelActiveOnCleanup(t, c)
	if selectCalls != 1 {
		t.Fatalf("template picker calls = %d, want 1", selectCalls)
	}
	if gotCurrent != "review" {
		t.Errorf("initial highlight = %q, want default review", gotCurrent)
	}
	assertPickerItems(t, gotItems)
	if b.cfg.Roles["worker"].Model != "m2" || b.cfg.Defaults.Topology != "hub" {
		t.Errorf("picker chose review template but builder got roles=%+v topology=%s", b.cfg.Roles, b.cfg.Defaults.Topology)
	}
}

func runPickerLegacyChoiceUsesLegacyRoles(t *testing.T) {
	t.Helper()
	b := &fakeBuilder{}
	c := &OrchestrateCommand{Builder: b, Active: orchestrator.NewActiveRuntime(), RootDir: t.TempDir()}
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	ctx := core.Context{Config: cfg}
	ctx.SelectOptionFunc = func(_ string, _ []tui.SelectorItem, _ string, cb func(string, bool)) {
		cb(orchestratePickerLegacyValue, true)
	}
	ctx.ShowInputFunc = func(_, _ string, cb func(string, bool)) {
		cb("legacy objective", true)
	}
	if err := c.Run(ctx, []string{"new"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	cancelActiveOnCleanup(t, c)
	if _, ok := b.cfg.Roles["legacy-coder"]; !ok {
		t.Errorf("legacy picker choice did not use legacy roles: %+v", b.cfg.Roles)
	}
}

func runPickerCancellationCreatesNothing(t *testing.T) {
	t.Helper()
	b := &fakeBuilder{}
	c := &OrchestrateCommand{Builder: b, Active: orchestrator.NewActiveRuntime(), RootDir: t.TempDir()}
	cfg := templateCatalogFixture()
	before := cfg.DeepCopy()
	inputCalls := 0
	ctx := core.Context{Config: cfg}
	ctx.SelectOptionFunc = func(_ string, _ []tui.SelectorItem, _ string, cb func(string, bool)) {
		cb("", false)
	}
	ctx.ShowInputFunc = func(_, _ string, cb func(string, bool)) {
		inputCalls++
		cb("should not run", true)
	}
	if err := c.Run(ctx, []string{"new"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if b.rt != nil || c.Active.Get() != nil || inputCalls != 0 {
		t.Errorf("cancel started run or prompted input: rt=%v inputCalls=%d", b.rt != nil, inputCalls)
	}
	if !reflect.DeepEqual(cfg, before) {
		t.Error("cancel mutated config")
	}
}

func runPickerExplicitTemplateSkipsPicker(t *testing.T) {
	t.Helper()
	b := &fakeBuilder{}
	c := &OrchestrateCommand{Builder: b, Active: orchestrator.NewActiveRuntime(), RootDir: t.TempDir()}
	cfg := templateCatalogFixture()
	selectCalls := 0
	ctx := core.Context{Config: cfg}
	ctx.SelectOptionFunc = func(_ string, _ []tui.SelectorItem, _ string, cb func(string, bool)) {
		selectCalls++
		cb("", false)
	}
	ctx.ShowInputFunc = func(_, _ string, cb func(string, bool)) {
		cb("explicit template objective", true)
	}
	if err := c.Run(ctx, []string{":template:review"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	cancelActiveOnCleanup(t, c)
	if selectCalls != 0 {
		t.Errorf("explicit template opened picker %d times, want 0", selectCalls)
	}
	if b.cfg.Roles["worker"].Model != "m2" {
		t.Errorf("explicit template not used: %+v", b.cfg.Roles)
	}
}

func TestOrchestrateTemplateDetailsFormatting(t *testing.T) {
	tmpl := config.OrchestratorTemplate{
		Topology: "hub",
		Roles: map[string]config.OrchestratorRole{
			"worker":       {Provider: "kimi", Model: "k3-2-flash", ThinkingLevel: "xhigh"},
			"orchestrator": {Provider: "kimi", Model: "k3-1-pro", ThinkingLevel: "xhigh"},
		},
	}
	details := formatTemplateDetails(tmpl)
	lines := strings.Split(details, "\n")
	if len(lines) != 3 || lines[0] != "hub" {
		t.Fatalf("unexpected details format:\n%s", details)
	}
	if !strings.Contains(lines[1], "orchestrator") || !strings.Contains(lines[1], "kimi/k3-1-pro") || !strings.Contains(lines[1], "xhigh") {
		t.Errorf("first role line = %q", lines[1])
	}
	if !strings.Contains(lines[2], "worker") {
		t.Errorf("roles not sorted in details: %q", lines[2])
	}
}
