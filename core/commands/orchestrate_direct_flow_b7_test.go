// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
)

func assertBuiltInDefaultRolesOnMain(t *testing.T, cfg config.OrchestratorConfig) {
	t.Helper()
	for _, name := range []string{"orchestrator", "executor", "reviewer"} {
		role := cfg.Roles[name]
		if role.Model != "session-m" {
			t.Errorf("built-in role %q model = %q, want session-m", name, role.Model)
		}
		if role.Provider != "p1" {
			t.Errorf("built-in role %q provider = %q, want p1", name, role.Provider)
		}
		if strings.TrimSpace(role.Prompt) == "" {
			t.Errorf("built-in role %q prompt is empty", name)
		}
	}
}

func TestB7ResolveBuiltInDefaultMainModel(t *testing.T) {
	cfg := templateCatalogFixture()
	res, needsPicker, err := ResolveOrchestrateConfig(cfg, OrchestrateInput{Template: "default"}, false)
	if err != nil {
		t.Fatalf("explicit default resolution failed: %v", err)
	}
	if needsPicker {
		t.Fatal("explicit default resolution must not request picker")
	}
	if res.Source != OrchestrateSourceTemplate || res.Template != "default" {
		t.Fatalf("provenance wrong: %+v", res)
	}
	if res.Config.Defaults.Topology != config.OrchestratorTopologyHub || res.Config.Defaults.EntryRole != "orchestrator" {
		t.Fatalf("default topology/entry_role wrong: %+v", res.Config.Defaults)
	}
	assertBuiltInDefaultRolesOnMain(t, res.Config)
	if _, stored := cfg.Orchestrator.Templates["default"]; stored {
		t.Fatal("resolving built-in default leaked it into live user templates")
	}
	if cfg.ActiveModel != "session-m" {
		t.Fatalf("active model mutated: %q", cfg.ActiveModel)
	}
}

func TestB7TemplateEntryRolePrecedenceAndExplicitProvider(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.Defaults.EntryRole = "global-coord"
	cfg.Orchestrator.Templates["custom-entry"] = config.OrchestratorTemplate{
		Topology:  config.OrchestratorTopologyHub,
		EntryRole: "Lead",
		Roles: map[string]config.OrchestratorRole{
			"lead":         {Model: config.ModelMain, Provider: "p2"},
			"orchestrator": {Model: "m1", Provider: "p1"},
			"worker":       {Model: "m2", Provider: "p2"},
		},
	}
	res2, err := resolveTemplateOrchestrateConfig(cfg, "custom-entry", "")
	if err != nil {
		t.Fatalf("custom-entry resolution failed: %v", err)
	}
	if res2.Config.Defaults.EntryRole != "lead" {
		t.Errorf("template EntryRole did not win and canonicalize: %q", res2.Config.Defaults.EntryRole)
	}
	if got := res2.Config.Roles["lead"]; got.Model != "session-m" || got.Provider != "p2" {
		t.Errorf("main role with explicit provider should keep p2 and use session-m, got %+v", got)
	}
	if got := res2.Config.Roles["orchestrator"]; got.Model != "m1" {
		t.Errorf("non-main orchestrator specialist must keep m1 when entry_role=lead, got %+v", got)
	}
}

func TestB7EntryRoleInheritanceAndEmptyActiveModelError(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.Defaults.EntryRole = "global-coord"
	cfg.Orchestrator.Templates["inherit-entry"] = config.OrchestratorTemplate{
		Topology: config.OrchestratorTopologyHub,
		Roles: map[string]config.OrchestratorRole{
			"global-coord": {Model: "m1", Provider: "p1"},
			"worker":       {Model: "m2", Provider: "p2"},
		},
	}
	res3, err := resolveTemplateOrchestrateConfig(cfg, "inherit-entry", "")
	if err != nil {
		t.Fatalf("inherit-entry resolution failed: %v", err)
	}
	if res3.Config.Defaults.EntryRole != "global-coord" {
		t.Errorf("global defaults.entry_role not inherited: %q", res3.Config.Defaults.EntryRole)
	}

	cfg.ActiveModel = ""
	_, err = resolveTemplateOrchestrateConfig(cfg, "default", "")
	if err == nil || !strings.Contains(err.Error(), "main") || !strings.Contains(err.Error(), "active session model") {
		t.Fatalf("expected error for model: main with empty active model, got %v", err)
	}
}

func TestB7OrchestrateAliasesAndManageParsing(t *testing.T) {
	reg := core.NewCommandRegistry()
	if err := reg.Register(&OrchestrateCommand{}); err != nil {
		t.Fatalf("register: %v", err)
	}
	router := core.NewCommandRouter(reg, nil)
	for _, line := range []string{"/orchestrator", "/orch", "/orchestration", "/orchestrate"} {
		res := router.Parse(line)
		if res == nil || res.Command == nil {
			t.Fatalf("router.Parse(%q) did not resolve orchestrate command: %+v", line, res)
		}
		if res.Command.Name() != "orchestrate" {
			t.Fatalf("router.Parse(%q) resolved %q", line, res.Command.Name())
		}
	}
	for _, line := range []string{"/orchestrate:manage", "/orchestrator:manage"} {
		res := router.Parse(line)
		if res == nil || res.Command == nil {
			t.Fatalf("router.Parse(%q) failed to resolve command", line)
		}
		assertParsedManageInput(t, line, res.Args)
	}
	assertParsedManageInput(t, "manage", []string{"manage"})
}

func assertParsedManageInput(t *testing.T, label string, args []string) {
	t.Helper()
	in, err := parseOrchestrateInput(args)
	if err != nil {
		t.Fatalf("%s parse error: %v", label, err)
	}
	if in.Subcommand != "manage" {
		t.Fatalf("%s parsed as %+v, want Subcommand=manage", label, in)
	}
}

func TestB7BareOrchestratorAliasDirectFlowStartsRunOnMainModel(t *testing.T) {
	cfg := templateCatalogFixture()
	b := &fakeBuilder{}
	c := newTestOrchestrateCmd(t, b)
	ps := newPickerScript(cfg)
	reg := core.NewCommandRegistry()
	_ = reg.Register(c)
	router := core.NewCommandRouter(reg, nil)

	res := router.Parse("/orchestrator")
	if _, err := router.Execute(*ps.ctx, res); err != nil {
		t.Fatalf("Execute(/orchestrator): %v", err)
	}
	if ps.sr.title != "Orchestration template:" || ps.sr.current != "default" {
		t.Fatalf("bare interactive /orchestrator should open template picker preselecting default, got title=%q current=%q", ps.sr.title, ps.sr.current)
	}

	// Cancel first: nothing runs.
	ps.sr.onSel("", false)
	b.mu.Lock()
	cancelledRun := b.rt
	b.mu.Unlock()
	if cancelledRun != nil {
		t.Fatal("cancelling bare picker started a run")
	}

	// Re-run bare via Run(nil) and drive default → objective.
	if err := c.Run(*ps.ctx, nil); err != nil {
		t.Fatalf("Run(nil): %v", err)
	}
	ps.sr.onSel("default", true)
	if ps.ir.prompt != "Objective:" {
		t.Fatalf("expected Objective prompt after default template, got %q", ps.ir.prompt)
	}
	ps.ir.onSub("Build auth end to end", true)
	b.mu.Lock()
	gotRT, gotCfg := b.rt, b.cfg
	b.mu.Unlock()
	if gotRT == nil {
		t.Fatal("bare default flow did not start run")
	}
	if gotCfg.Defaults.EntryRole != "orchestrator" || gotCfg.Roles["reviewer"].Model != "session-m" || gotCfg.Roles["reviewer"].Provider != "p1" {
		t.Fatalf("run config did not carry entry_role and resolved main model: %+v", gotCfg)
	}
	if cfg.ActiveModel != "session-m" {
		t.Fatalf("ActiveModel mutated after run start: %q", cfg.ActiveModel)
	}
}

func TestB7TypedTemplateDefaultAndBareNonInteractiveUsage(t *testing.T) {
	cfg := templateCatalogFixture()
	b := &fakeBuilder{}
	c := newTestOrchestrateCmd(t, b)
	ps := newPickerScript(cfg)

	if err := c.Run(*ps.ctx, []string{":template:default"}); err != nil {
		t.Fatalf("Run(:template:default): %v", err)
	}
	if ps.ir.prompt != "Objective:" {
		t.Fatalf("typed :template:default should prompt Objective directly, got %q (title %q)", ps.ir.prompt, ps.sr.title)
	}
	ps.ir.onSub("Ship typed template objective", true)
	b.mu.Lock()
	gotRT, gotCfg := b.rt, b.cfg
	b.mu.Unlock()
	if gotRT == nil || gotCfg.Roles["executor"].Model != "session-m" || gotCfg.Defaults.Topology != "hub" {
		t.Fatalf("typed :template:default did not start hub run on active model: rt=%v cfg=%+v", gotRT, gotCfg)
	}

	var buf strings.Builder
	nc := core.Context{Config: cfg, OutputBuffer: &buf}
	if err := c.Run(nc, nil); err != nil {
		t.Fatalf("noninteractive bare Run: %v", err)
	}
	if !strings.Contains(buf.String(), "Usage:") || !strings.Contains(buf.String(), "/orchestrate:manage") {
		t.Fatalf("noninteractive bare usage missing guidance:\n%s", buf.String())
	}
}

func TestB7ManageMenuOptionsAndEntryRolePage(t *testing.T) {
	cfg := templateCatalogFixture()
	h := newTemplateMenuHarness(t, cfg)
	b := &fakeBuilder{}
	cmd := newTestOrchestrateCmd(t, b)
	h.cfg.Orchestrator.Roles["lead"] = config.OrchestratorRole{Model: "main"}

	if err := cmd.Run(*h.ctx, []string{"manage"}); err != nil {
		t.Fatalf("Run(manage): %v", err)
	}
	if h.sr.title != "Orchestrate manage:" {
		t.Fatalf("title = %q, want Orchestrate manage:", h.sr.title)
	}
	wantVals := []string{"new", "templates", "roles", "entry_role", "resume", "list", "delete", "browser", "steer"}
	if got := selectorValues(h.sr.options); !reflect.DeepEqual(got, wantVals) {
		t.Fatalf("manage options = %v, want %v", got, wantVals)
	}
	for _, it := range h.sr.options {
		if !it.NonDeletable || !it.PreserveOrder {
			t.Errorf("manage menu action row %q must be NonDeletable and PreserveOrder: %+v", it.Value, it)
		}
	}

	h.sr.onSel("entry_role", true)
	if !strings.HasPrefix(h.sr.title, "Request-receiving role (defaults.entry_role):") {
		t.Fatalf("entry_role page title = %q", h.sr.title)
	}
	if findSelectorOption(h.sr.options, "lead") == nil {
		t.Fatalf("entry_role page missing configured lead role: %v", selectorValues(h.sr.options))
	}
	h.sr.onSel("lead", true)
	if h.cfg.Orchestrator.Defaults.EntryRole != "lead" || h.rec.totalWrites() != 1 {
		t.Fatalf("entry_role save wrong: role=%q writes=%d", h.cfg.Orchestrator.Defaults.EntryRole, h.rec.totalWrites())
	}
	h.sr.onSel("", false)
	if h.sr.title != "Orchestrate manage:" {
		t.Fatalf("Esc from entry_role page landed on %q, want Orchestrate manage:", h.sr.title)
	}
}

func TestB7ManageConfigSubpagesEscReturnToManage(t *testing.T) {
	cfg := templateCatalogFixture()
	h := newTemplateMenuHarness(t, cfg)
	b := &fakeBuilder{}
	cmd := newTestOrchestrateCmd(t, b)

	for _, tc := range []struct{ item, wantTitle string }{
		{"templates", "Orchestrator templates:"},
		{"roles", "Orchestrator roles:"},
	} {
		t.Run(tc.item, func(t *testing.T) {
			if err := cmd.Run(*h.ctx, []string{"manage"}); err != nil {
				t.Fatalf("Run(manage): %v", err)
			}
			h.sr.onSel(tc.item, true)
			if h.sr.title != tc.wantTitle {
				t.Fatalf("%s page title = %q, want %q", tc.item, h.sr.title, tc.wantTitle)
			}
			h.sr.onSel("", false)
			if h.sr.title != "Orchestrate manage:" {
				t.Fatalf("Esc from %s page landed on %q, want Orchestrate manage:", tc.item, h.sr.title)
			}
		})
	}
}

func addDraftRoleWithPrompt(t *testing.T, h *templateMenuHarness, name, model, thinking, prompt string) {
	t.Helper()
	onHub := strings.HasPrefix(h.sr.title, "New template ") || strings.HasPrefix(h.sr.title, "Edit template ")
	if onHub {
		h.sr.onSel("roles", true)
	}
	h.sr.onSel("__add__", true)
	chooseDropdownRole(t, h.sr, h.ir, name)
	h.sr.onSel(model, true)
	h.sr.onSel(thinking, true)
	if h.sr.title != "Role prompt ("+name+"):" {
		t.Fatalf("expected Role prompt preset selector after thinking, got %q", h.sr.title)
	}
	h.sr.onSel(rolePromptValueCustom, true)
	h.ir.onSub(prompt, true)
	if !strings.HasPrefix(h.sr.title, "Template roles (") {
		t.Fatalf("expected roles list after adding role, got %q", h.sr.title)
	}
	if onHub {
		h.sr.onSel(":done", true)
	}
}

func openBuiltInDefaultOverrideDraft(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	h.sr.onSel("default", true)
	if h.sr.title != "Template default:" {
		t.Fatalf("detail title = %q", h.sr.title)
	}
	if findSelectorOption(h.sr.options, orchTplActionDelete) != nil {
		t.Fatal("built-in default detail must not offer Delete row")
	}
	editOpt := findSelectorOption(h.sr.options, orchTplActionEdit)
	if editOpt == nil || editOpt.Label != "Create user override in editor" {
		t.Fatalf("built-in edit label = %+v", editOpt)
	}

	h.sr.onSel(orchTplActionEdit, true)
	if findSelectorOption(h.sr.options, "entry_role") == nil {
		t.Fatal("template editor hub missing entry_role row")
	}
	addDraftRoleWithPrompt(t, h, "researcher", config.ModelMain, "high", "Research constraints only; never edit files.")
	if h.sr.title != "Edit template default:" {
		t.Fatalf("expected back on default template hub after role add, got %q", h.sr.title)
	}
	h.sr.onSel("entry_role", true)
	if h.sr.title != "Template request role (default):" {
		t.Fatalf("entry_role picker title = %q", h.sr.title)
	}
	h.sr.onSel("researcher", true)
	h.sr.onSel("__save__", true)
}

func assertBuiltInOverrideResolution(t *testing.T, cfg *config.Config) {
	t.Helper()
	res, err := resolveTemplateOrchestrateConfig(cfg, "default", "")
	if err != nil {
		t.Fatalf("resolve user override failed: %v", err)
	}
	r, ok := res.Config.Roles["researcher"]
	if !ok {
		t.Fatal("resolved override missing researcher role")
	}
	if res.Config.Defaults.EntryRole != "researcher" {
		t.Fatalf("resolved EntryRole = %q, want researcher", res.Config.Defaults.EntryRole)
	}
	if r.Model != "session-m" || r.Provider != "p1" {
		t.Fatalf("resolved researcher binding = %+v, want session-m/p1", r)
	}
}

func TestB7BuiltInDefaultOverrideLifecycle(t *testing.T) {
	cfg := templateCatalogFixture()
	h := newTemplateMenuHarness(t, cfg)
	h.openConfigTemplatesPath(t)

	openBuiltInDefaultOverrideDraft(t, h)
	saved, exists := h.cfg.Orchestrator.Templates["default"]
	if !exists {
		t.Fatal("saving override did not write user template default")
	}
	if saved.EntryRole != "researcher" {
		t.Fatalf("saved EntryRole = %q, want researcher", saved.EntryRole)
	}
	if r := saved.Roles["researcher"]; r.Model != config.ModelMain || r.Prompt != "Research constraints only; never edit files." {
		t.Fatalf("saved researcher role wrong: %+v", r)
	}
	pItems, _ := templatePickerItems(h.cfg.Orchestrator)
	if r := findSelectorOption(pItems, "default"); r == nil || r.NonDeletable || strings.Contains(r.Label, "built-in") {
		t.Fatalf("user override default should be deletable in picker: %+v", r)
	}
	assertBuiltInOverrideResolution(t, h.cfg)

	_, _ = deleteOrchestratorTemplateByID(*h.ctx, "default")
	bd := config.EffectiveOrchestratorTemplates(h.cfg.Orchestrator)["default"]
	if bd.EntryRole != "orchestrator" {
		t.Fatalf("deleting override did not restore built-in entry_role: %q", bd.EntryRole)
	}
	if _, still := bd.Roles["researcher"]; still {
		t.Fatal("deleting override left user researcher role on built-in default")
	}
}

func TestB7GlobalRolesWizardAndDetailPromptThinking(t *testing.T) {
	cfg := templateCatalogFixture()
	h := newTemplateMenuHarness(t, cfg)

	h.menu.openOrchestratorRoles()
	h.sr.onSel("__add__", true)
	h.ir.onSub("QA", true)
	if h.sr.title != "Role model (qa):" {
		t.Fatalf("global add role model title = %q", h.sr.title)
	}
	h.sr.onSel(config.ModelMain, true)
	h.sr.onSel("medium", true)
	if h.sr.title != "Role prompt (qa):" {
		t.Fatalf("expected global role prompt preset selector, got %q", h.sr.title)
	}
	h.sr.onSel(rolePromptValueCustom, true)
	h.ir.onSub("Run unit tests and report failing packages", true)
	qaRole := h.cfg.Orchestrator.Roles["qa"]
	if qaRole.Model != config.ModelMain || qaRole.Prompt != "Run unit tests and report failing packages" || qaRole.ThinkingLevel != "medium" {
		t.Fatalf("global role wizard did not persist atomically: %+v", qaRole)
	}

	h.sr.onSel("prompt", true)
	h.sr.onSel(rolePromptValueCustom, true)
	h.ir.onSub("Updated QA instructions", true)
	if got := h.cfg.Orchestrator.Roles["qa"].Prompt; got != "Updated QA instructions" {
		t.Fatalf("openRoleDetail prompt edit did not update prompt: %q", got)
	}
	h.sr.onSel("thinking", true)
	h.sr.onSel("xhigh", true)
	if got := h.cfg.Orchestrator.Roles["qa"].ThinkingLevel; got != "xhigh" {
		t.Fatalf("openRoleDetail thinking edit did not update thinking: %q", got)
	}
}
