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
	ps.sr.onSel("__add_role__", true)
	if ps.ir.prompt != "Role name:" {
		t.Fatalf("expected Role name prompt, got %q", ps.ir.prompt)
	}
	ps.ir.onSub(name, true)
	ps.sr.onSel(model, true)
	ps.sr.onSel(thinking, true)
	if !strings.HasPrefix(ps.sr.title, "New template ") {
		t.Fatalf("expected return to draft hub after role add, got %q", ps.sr.title)
	}
}

func TestTemplatePickerItemsOrderingDefaultLegacyAndNew(t *testing.T) {
	oCfg := templateCatalogFixture().Orchestrator
	oCfg.DefaultTemplate = "zeta"

	items, current := templatePickerItems(oCfg)
	if current != "zeta" {
		t.Errorf("initial highlight = %q, want configured default zeta", current)
	}
	wantVals := []string{"alpha", "review", "zeta", orchestratePickerLegacyValue, orchestratePickerNewValue}
	if got := selectorValues(items); !reflect.DeepEqual(got, wantVals) {
		t.Fatalf("picker item values = %v, want %v", got, wantVals)
	}
	for _, it := range items {
		if !it.PreserveOrder {
			t.Errorf("picker item %q missing PreserveOrder", it.Value)
		}
	}
	if !strings.Contains(items[2].Label, "default") {
		t.Errorf("default item label missing default marker: %q", items[2].Label)
	}
	if !strings.Contains(items[0].Description, "fanout") || !strings.Contains(items[0].Description, "worker") {
		t.Errorf("picker item description missing topology/role details: %+v", items[0])
	}
	if items[3].Label != "Legacy roles / active model" || items[4].Label != "+ New template" {
		t.Errorf("unexpected action labels: %q, %q", items[3].Label, items[4].Label)
	}

	// Default unset -> empty current highlight; default invalid -> empty current.
	oCfg.DefaultTemplate = ""
	if _, cur := templatePickerItems(oCfg); cur != "" {
		t.Errorf("unset default highlighted %q", cur)
	}
	oCfg.DefaultTemplate = "missing"
	if _, cur := templatePickerItems(oCfg); cur != "" {
		t.Errorf("invalid default highlighted %q", cur)
	}

	// Empty catalog still shows Legacy and + New template.
	emptyItems, emptyCur := templatePickerItems(config.OrchestratorConfig{})
	if got := selectorValues(emptyItems); !reflect.DeepEqual(got, []string{orchestratePickerLegacyValue, orchestratePickerNewValue}) {
		t.Errorf("empty catalog picker items = %v", got)
	}
	if emptyCur != "" {
		t.Errorf("empty catalog current = %q, want empty", emptyCur)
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
	if ps.sr.title != "Orchestration template:" || ps.sr.current != "" {
		t.Fatalf("expected picker open, got title=%q current=%q", ps.sr.title, ps.sr.current)
	}

	ps.sr.onSel(orchestratePickerNewValue, true)
	if ps.ir.prompt != "Template ID:" {
		t.Fatalf("expected Template ID prompt, got %q", ps.ir.prompt)
	}

	// Invalid ID re-prompts with flash and zero writes.
	drainFlashes(t, ps.ctx)
	ps.ir.onSub("bad:id", true)
	if !flashesContain(drainFlashes(t, ps.ctx), "Invalid template ID") || ps.ir.prompt != "Template ID:" {
		t.Fatal("invalid ID not rejected cleanly at prompt")
	}
	// Duplicate ID also rejected.
	ps.ir.onSub("review", true)
	drainFlashes(t, ps.ctx)
	if ps.ir.prompt != "Template ID:" || rec.totalWrites() != 0 {
		t.Fatal("duplicate ID advanced or wrote config")
	}

	// Valid ID (surrounding spaces trimmed) -> topology -> shared draft hub.
	ps.ir.onSub("  fresh-team  ", true)
	if ps.sr.title != "Template topology:" {
		t.Fatalf("expected topology picker, got %q", ps.sr.title)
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

	// Returned to picker with new template preselected — NO run started yet!
	if ps.sr.title != "Orchestration template:" {
		t.Fatalf("after wizard save expected return to picker, got %q", ps.sr.title)
	}
	if ps.sr.current != "fresh-team" {
		t.Errorf("picker current (preselect) = %q, want fresh-team", ps.sr.current)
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
	if got := selectorValues(ps.sr.options[:4]); !sort.StringsAreSorted(got) || !reflect.DeepEqual(got, []string{"alpha", "fresh-team", "review", "zeta"}) {
		t.Errorf("picker after creation missing or mis-sorting new ID: %v", selectorValues(ps.sr.options))
	}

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

func TestOrchestratePickerNewTemplateCancelPathsCreateNeitherTemplateNorRun(t *testing.T) {
	cancels := []struct {
		name  string
		drive func(ps *pickerScript)
	}{
		{"cancel at ID prompt", func(ps *pickerScript) { ps.ir.onSub("", false) }},
		{"cancel at topology prompt", func(ps *pickerScript) {
			ps.ir.onSub("never-saved", true)
			ps.sr.onSel("", false)
		}},
		{"cancel hub with partial draft", func(ps *pickerScript) {
			ps.ir.onSub("never-saved", true)
			ps.sr.onSel("hub", true)
			addPickerWizardRole(t, ps, "worker", "m2", "low")
			ps.sr.onSel("__cancel__", true)
		}},
		{"cancel add role mid-model then cancel hub", func(ps *pickerScript) {
			ps.ir.onSub("never-saved", true)
			ps.sr.onSel("fanout", true)
			ps.sr.onSel("__add_role__", true)
			ps.ir.onSub("partial-worker", true)
			ps.sr.onSel("m2", true)
			// At thinking picker now; cancel it, then cancel hub.
			ps.sr.onSel("", false)
			ps.sr.onSel("", false)
		}},
	}

	for _, tc := range cancels {
		t.Run(tc.name, func(t *testing.T) {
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
			// Picker initial highlight = default review.
			if ps.sr.current != "review" {
				t.Fatalf("initial picker current = %q, want review", ps.sr.current)
			}
			ps.sr.onSel(orchestratePickerNewValue, true)
			tc.drive(ps)

			if ps.sr.title != "Orchestration template:" {
				t.Fatalf("cancelled creation did not return to picker: title=%q", ps.sr.title)
			}
			if ps.sr.current != "review" {
				t.Errorf("cancelled creation changed picker highlight to %q, want default review", ps.sr.current)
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
		})
	}
}

func TestOrchestratePickerWithEmptyCatalogEndToEnd(t *testing.T) {
	t.Run("create first template from empty catalog picker then run it", func(t *testing.T) {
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
		ps.sr.onSel("fanout", true)
		addPickerWizardRole(t, ps, "worker", "m2", "low")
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
	})

	t.Run("legacy option from picker ignores default template", func(t *testing.T) {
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
	})

	t.Run("picker selection preserves explicit topology override", func(t *testing.T) {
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
	})
}
