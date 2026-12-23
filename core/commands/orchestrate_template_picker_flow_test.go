// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/tui"
)

type pickerScript struct {
	sr  *selectRecorder
	ir  *inputRecorder
	ctx *core.Context
}

func newPickerScript(cfg *config.Config) *pickerScript {
	sr := &selectRecorder{}
	ir := &inputRecorder{}
	ctx := core.Context{
		Config:   cfg,
		EventBus: event.MakeBus(64, 64, 64, 64),
	}
	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, onSelected func(string, bool)) {
		sr.title = title
		sr.options = options
		sr.current = current
		sr.onSel = onSelected
	}
	ctx.ShowInputFunc = func(prompt, current string, onSubmit func(string, bool)) {
		ir.prompt = prompt
		ir.current = current
		ir.onSub = onSubmit
	}
	return &pickerScript{sr: sr, ir: ir, ctx: &ctx}
}

func newTestOrchestrateCmd(t *testing.T, b *fakeBuilder) *OrchestrateCommand {
	t.Helper()
	c := &OrchestrateCommand{Builder: b, Active: orchestrator.NewActiveRuntime(), RootDir: t.TempDir()}
	t.Cleanup(func() {
		if rt := c.Active.Get(); rt != nil {
			rt.Cancel()
		}
	})
	return c
}

func addPickerWizardRole(t *testing.T, ps *pickerScript, name, model, thinking string) {
	t.Helper()
	ps.sr.onSel("roles", true)
	addRoleOnCurrentRoleList(t, ps.sr, ps.ir, name, model, thinking)
	ps.sr.onSel(":done", true)
	if !strings.HasPrefix(ps.sr.title, "New template ") {
		t.Fatalf("expected return to draft hub after role list Done, got %q", ps.sr.title)
	}
}

func TestTemplatePickerItemsOrderingDefaultLegacyAndNew(t *testing.T) {
	oCfg := templateCatalogFixture().Orchestrator
	oCfg.DefaultTemplate = "zeta"

	items, current := templatePickerItems(oCfg)
	if current != "zeta" {
		t.Errorf("initial highlight = %q, want configured default zeta", current)
	}
	wantVals := []string{"alpha", "default", "review", "zeta", orchestratePickerLegacyValue, orchestratePickerNewValue}
	if got := selectorValues(items); !reflect.DeepEqual(got, wantVals) {
		t.Fatalf("picker item values = %v, want %v", got, wantVals)
	}
	assertTemplatePickerItemsPreserveOrder(t, items)
	defItem := findSelectorOption(items, "default")
	if defItem == nil || !strings.Contains(defItem.Label, "built-in") || !defItem.NonDeletable {
		t.Errorf("built-in default row missing built-in label or NonDeletable: %+v", defItem)
	}
	if !strings.Contains(items[3].Label, "default") {
		t.Errorf("configured default item label missing default marker: %q", items[3].Label)
	}
	if !strings.Contains(items[0].Description, "fanout") || !strings.Contains(items[0].Description, "worker") {
		t.Errorf("picker item description missing topology/role details: %+v", items[0])
	}
	if items[4].Label != "Legacy roles / active model" || items[5].Label != "+ New template" {
		t.Errorf("unexpected action labels: %q, %q", items[4].Label, items[5].Label)
	}

}

func assertTemplatePickerItemsPreserveOrder(t *testing.T, items []tui.SelectorItem) {
	t.Helper()
	for _, it := range items {
		if !it.PreserveOrder {
			t.Errorf("picker item %q missing PreserveOrder", it.Value)
		}
	}
}

func TestTemplatePickerItemsBuiltInDefaultHighlightAndFallback(t *testing.T) {
	oCfg := templateCatalogFixture().Orchestrator
	oCfg.DefaultTemplate = ""
	if _, cur := templatePickerItems(oCfg); cur != config.BuiltinDefaultTemplateID {
		t.Errorf("unset default highlighted %q, want default", cur)
	}
	oCfg.DefaultTemplate = "missing"
	if _, cur := templatePickerItems(oCfg); cur != config.BuiltinDefaultTemplateID {
		t.Errorf("invalid default highlighted %q, want default", cur)
	}

	// Built-in default is highlighted and labelled default when default_template is "default".
	oCfg.DefaultTemplate = "default"
	items, cur := templatePickerItems(oCfg)
	if cur != "default" || !strings.Contains(findSelectorOption(items, "default").Label, "(default)") {
		t.Errorf("explicit default_template=default not highlighted/marked: cur=%q label=%q", cur, findSelectorOption(items, "default").Label)
	}

	// Empty user catalog still shows built-in default, Legacy, and + New template.
	emptyItems, emptyCur := templatePickerItems(config.OrchestratorConfig{})
	if got := selectorValues(emptyItems); !reflect.DeepEqual(got, []string{"default", orchestratePickerLegacyValue, orchestratePickerNewValue}) {
		t.Errorf("empty user catalog picker items = %v", got)
	}
	if emptyCur != "default" {
		t.Errorf("empty user catalog current = %q, want default", emptyCur)
	}
}

func TestResolveOrchestrateInteractiveEmptyCatalogRequestsPicker(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.Templates = nil
	_, needsPicker, err := ResolveOrchestrateConfig(cfg, OrchestrateInput{}, true)
	if err != nil || !needsPicker {
		t.Errorf("interactive empty catalog should request picker: picker=%v err=%v", needsPicker, err)
	}
	// Noninteractive empty catalog preserves legacy resolution.
	res, nonPicker, err := ResolveOrchestrateConfig(cfg, OrchestrateInput{}, false)
	if err != nil || nonPicker || res.Source != OrchestrateSourceLegacy {
		t.Errorf("noninteractive empty catalog should stay legacy: res=%+v picker=%v err=%v", res, nonPicker, err)
	}
}

func TestOrchestratePickerPlusNewTemplateFullFlowPreselectsAndWaitsForRun(t *testing.T) {
	cfg := templateCatalogFixture()
	b := &fakeBuilder{}
	c := newTestOrchestrateCmd(t, b)
	rec := &templateWriteRecorder{}
	ps := newPickerScript(cfg)
	ps.ctx.ConfigSaver = rec

	if err := c.Run(*ps.ctx, []string{"new"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ps.sr.title != "Orchestration template:" || ps.sr.current != "default" {
		t.Fatalf("expected picker open preselecting built-in default, got title=%q current=%q", ps.sr.title, ps.sr.current)
	}

	drivePickerNewTemplateDraftToSaved(t, ps, rec)
	assertPickerSavedFreshTeamNoRunYet(t, ps, b, c, cfg, rec)
	startFreshTeamFromPickerAndAssertRun(t, ps, b, c, cfg)
}

func drivePickerNewTemplateDraftToSaved(t *testing.T, ps *pickerScript, rec *templateWriteRecorder) {
	t.Helper()
	ps.sr.onSel(orchestratePickerNewValue, true)
	if ps.ir.prompt != "Template ID:" {
		t.Fatalf("expected Template ID prompt, got %q", ps.ir.prompt)
	}

	// Invalid ID re-prompts with flash and zero writes; duplicate ID also rejected.
	drainFlashes(t, ps.ctx)
	ps.ir.onSub("bad:id", true)
	if !flashesContain(drainFlashes(t, ps.ctx), "Invalid template ID") || ps.ir.prompt != "Template ID:" {
		t.Fatal("invalid ID not rejected cleanly at prompt")
	}
	ps.ir.onSub("review", true)
	drainFlashes(t, ps.ctx)
	if ps.ir.prompt != "Template ID:" || rec.totalWrites() != 0 {
		t.Fatal("duplicate ID advanced or wrote config")
	}

	// Valid ID (surrounding spaces trimmed) -> roles list first -> topology -> shared draft hub.
	ps.ir.onSub("  fresh-team  ", true)
	if ps.sr.title != roleListTitle("fresh-team") {
		t.Fatalf("expected roles list after valid ID, got %q", ps.sr.title)
	}
	ps.sr.onSel(":done", true)
	if ps.sr.title != "Template topology:" {
		t.Fatalf("expected topology picker after roles list Done, got %q", ps.sr.title)
	}
	ps.sr.onSel("hub", true)
	if ps.sr.title != "New template fresh-team:" {
		t.Fatalf("expected draft hub, got %q", ps.sr.title)
	}

	addPickerWizardRole(t, ps, "orchestrator", "m1", "xhigh")
	addPickerWizardRole(t, ps, "worker", "m2", "high")

	// Mark as default on save and save explicitly.
	ps.sr.onSel("__default__", true)
	ps.sr.onSel("set", true)
	ps.sr.onSel("__save__", true)
}

func assertPickerSavedFreshTeamNoRunYet(t *testing.T, ps *pickerScript, b *fakeBuilder, c *OrchestrateCommand, cfg *config.Config, rec *templateWriteRecorder) {
	t.Helper()
	// Returned to picker with new template preselected — NO run started yet!
	if ps.sr.title != "Orchestration template:" || ps.sr.current != "fresh-team" {
		t.Fatalf("after wizard save picker title=%q current=%q, want fresh-team preselected", ps.sr.title, ps.sr.current)
	}
	if b.rt != nil || c.Active.Get() != nil {
		t.Fatal("creating template auto-started an orchestration run")
	}
	if rec.totalWrites() != 1 {
		t.Errorf("wizard save writer calls = %d, want 1", rec.totalWrites())
	}
	if cfg.Orchestrator.DefaultTemplate != "fresh-team" {
		t.Errorf("default template not updated: %q", cfg.Orchestrator.DefaultTemplate)
	}
	if got := selectorValues(ps.sr.options[:5]); !sort.StringsAreSorted(got) || !reflect.DeepEqual(got, []string{"alpha", "default", "fresh-team", "review", "zeta"}) {
		t.Errorf("picker after creation missing or mis-sorting new ID: %v", selectorValues(ps.sr.options))
	}
}

func startFreshTeamFromPickerAndAssertRun(t *testing.T, ps *pickerScript, b *fakeBuilder, c *OrchestrateCommand, cfg *config.Config) {
	t.Helper()
	// User explicitly selects the new template -> objective prompt.
	ps.sr.onSel(ps.sr.current, true)
	if ps.ir.prompt != "Objective:" {
		t.Fatalf("expected Objective prompt after selecting template, got %q", ps.ir.prompt)
	}

	// Blank/whitespace objective does not start a run.
	drainFlashes(t, ps.ctx)
	ps.ir.onSub("   ", true)
	if b.rt != nil || c.Active.Get() != nil {
		t.Fatal("whitespace objective started a run")
	}

	// Supply valid objective -> run starts with template's exact bindings.
	ps.ir.onSub("Coordinate and ship the feature", true)
	// The runtime reference is captured synchronously by the builder during
	// startResolvedNew→NewRuntime (before onSub returns). Reading c.Active.Get()
	// here instead is racy: the launch goroutine can complete the (instant) fake
	// run and clear Active before this line runs, flakily returning nil.
	b.mu.Lock()
	rt := b.rt
	b.mu.Unlock()
	if rt == nil {
		t.Fatalf("valid template selection and objective did not start run (flashes=%q)", drainFlashes(t, ps.ctx))
	}
	if b.cfg.Roles["worker"].Model != "m2" || b.cfg.Roles["worker"].Provider != "p2" ||
		b.cfg.Roles["worker"].ThinkingLevel != "high" || b.cfg.Roles["orchestrator"].ThinkingLevel != "xhigh" {
		t.Errorf("run did not receive new template role bindings: %+v", b.cfg.Roles)
	}
	if _, legacyUsed := b.cfg.Roles["legacy-coder"]; legacyUsed {
		t.Errorf("run leaked legacy roles into template run: %+v", b.cfg.Roles)
	}
	if b.cfg.Defaults.Topology != "hub" {
		t.Errorf("run topology = %q, want hub", b.cfg.Defaults.Topology)
	}
	if cfg.ActiveModel != "session-m" {
		t.Errorf("template run changed ActiveModel to %q", cfg.ActiveModel)
	}
}

type pickerCancelCase struct {
	name  string
	drive func(t *testing.T, ps *pickerScript)
}

func TestOrchestratePickerNewTemplateCancelPathsCreateNeitherTemplateNorRun(t *testing.T) {
	for _, tc := range pickerCancelPathCases() {
		t.Run(tc.name, func(t *testing.T) { runOnePickerNewCancelCase(t, tc.drive) })
	}
}

func pickerCancelPathCases() []pickerCancelCase {
	return []pickerCancelCase{
		{"cancel at ID prompt", func(t *testing.T, ps *pickerScript) { ps.ir.onSub("", false) }},
		{"cancel at topology prompt", cancelPickerAtTopologyStep},
		{"escape on create roles list", func(t *testing.T, ps *pickerScript) {
			ps.ir.onSub("never-saved", true)
			ps.sr.onSel("", false)
		}},
		{"cancel hub with partial draft", cancelPickerHubWithPartialDraft},
		{"cancel add role mid-model then cancel list then cancel hub", cancelPickerMidAddRole},
	}
}

func cancelPickerAtTopologyStep(t *testing.T, ps *pickerScript) {
	ps.ir.onSub("never-saved", true)
	ps.sr.onSel(":done", true)
	ps.sr.onSel("", false)
}

func cancelPickerHubWithPartialDraft(t *testing.T, ps *pickerScript) {
	ps.ir.onSub("never-saved", true)
	ps.sr.onSel(":done", true)
	ps.sr.onSel("hub", true)
	addPickerWizardRole(t, ps, "worker", "m2", "low")
	ps.sr.onSel("__cancel__", true)
}

func cancelPickerMidAddRole(t *testing.T, ps *pickerScript) {
	ps.ir.onSub("never-saved", true)
	ps.sr.onSel(":done", true)
	ps.sr.onSel("fanout", true)
	ps.sr.onSel("roles", true)
	ps.sr.onSel("__add__", true)
	ps.sr.onSel(rolePromptValueCustom, true)
	ps.ir.onSub("partial-worker", true)
	ps.sr.onSel("m2", true)
	// At thinking picker now; cancel it (back to roles list), Esc list (to hub), cancel hub.
	ps.sr.onSel("", false)
	ps.sr.onSel("", false)
	ps.sr.onSel("", false)
}

func runOnePickerNewCancelCase(t *testing.T, drive func(*testing.T, *pickerScript)) {
	t.Helper()
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	before := cfg.DeepCopy()
	b := &fakeBuilder{}
	c := newTestOrchestrateCmd(t, b)
	rec := &templateWriteRecorder{}
	ps := newPickerScript(cfg)
	ps.ctx.ConfigSaver = rec

	if err := c.Run(*ps.ctx, []string{"new"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ps.sr.current != "review" {
		t.Fatalf("initial picker current = %q, want review", ps.sr.current)
	}
	ps.sr.onSel(orchestratePickerNewValue, true)
	drive(t, ps)

	if ps.sr.title != "Orchestration template:" || ps.sr.current != "review" {
		t.Fatalf("cancelled creation picker state = %q cur=%q, want review highlight", ps.sr.title, ps.sr.current)
	}
	if rec.totalWrites() != 0 || !reflect.DeepEqual(cfg.Orchestrator, before.Orchestrator) {
		t.Errorf("cancelled creation persisted template or mutated config: writes=%d", rec.totalWrites())
	}
	if b.rt != nil || c.Active.Get() != nil {
		t.Fatal("cancelled creation started a run")
	}

	// Now cancel the picker itself: nothing happens.
	ps.sr.onSel("", false)
	if b.rt != nil || c.Active.Get() != nil || rec.totalWrites() != 0 {
		t.Error("cancelled picker created run or wrote config")
	}
}

func TestOrchestratePickerWithEmptyCatalogEndToEnd(t *testing.T) {
	t.Run("create first template from empty catalog picker then run it", runEmptyCatalogCreateFirstTemplateCase)
	t.Run("legacy option from picker ignores default template", runPickerLegacyIgnoresDefaultCase)
	t.Run("picker selection preserves explicit topology override", runPickerExplicitTopologyOverrideCase)
}

func runEmptyCatalogCreateFirstTemplateCase(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.Templates = nil
	cfg.Orchestrator.DefaultTemplate = ""
	b := &fakeBuilder{}
	c := newTestOrchestrateCmd(t, b)
	ps := newPickerScript(cfg)
	ps.ctx.ConfigSaver = &templateWriteRecorder{}

	if err := c.Run(*ps.ctx, []string{"new"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if findSelectorOption(ps.sr.options, orchestratePickerNewValue) == nil || findSelectorOption(ps.sr.options, orchestratePickerLegacyValue) == nil {
		t.Fatalf("empty catalog picker missing New or Legacy: %v", selectorValues(ps.sr.options))
	}
	ps.sr.onSel(orchestratePickerNewValue, true)
	ps.ir.onSub("solo-worker", true)
	// Roles list comes first: add worker right there, Continue to topology, then hub.
	addRoleOnCurrentRoleList(t, ps.sr, ps.ir, "worker", "m2", "low")
	ps.sr.onSel(":done", true)
	ps.sr.onSel("fanout", true)
	ps.sr.onSel("__save__", true)

	if ps.sr.title != "Orchestration template:" || ps.sr.current != "solo-worker" {
		t.Fatalf("expected picker preselecting solo-worker, got %q current=%q", ps.sr.title, ps.sr.current)
	}
	if b.rt != nil {
		t.Fatal("creation started run from empty catalog")
	}

	ps.sr.onSel("solo-worker", true)
	ps.ir.onSub("Run fanout objective", true)
	if b.rt == nil || b.cfg.Roles["worker"].Model != "m2" || b.cfg.Defaults.Topology != "fanout" {
		t.Fatalf("created template did not run with expected bindings: cfg=%+v", b.cfg)
	}
}

func runPickerLegacyIgnoresDefaultCase(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	b := &fakeBuilder{}
	c := newTestOrchestrateCmd(t, b)
	ps := newPickerScript(cfg)

	if err := c.Run(*ps.ctx, []string{"new"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	ps.sr.onSel(orchestratePickerLegacyValue, true)
	ps.ir.onSub("legacy objective", true)
	if b.rt == nil {
		t.Fatal("legacy picker option did not start run")
	}
	if b.cfg.Roles["legacy-coder"].Model != "m1" {
		t.Errorf("legacy picker choice did not use legacy roles: %+v", b.cfg.Roles)
	}
}

func runPickerExplicitTopologyOverrideCase(t *testing.T) {
	cfg := templateCatalogFixture()
	b := &fakeBuilder{}
	c := newTestOrchestrateCmd(t, b)
	ps := newPickerScript(cfg)

	if err := c.Run(*ps.ctx, []string{"new", "topology=fanout"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	ps.sr.onSel("review", true) // review template topology is hub
	ps.ir.onSub("fanout override objective", true)
	if b.rt == nil || b.cfg.Defaults.Topology != "fanout" {
		t.Fatalf("explicit run topology override lost through picker: topology=%q", b.cfg.Defaults.Topology)
	}
}
