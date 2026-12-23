// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"errors"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/tui"
)

// syncSelectorDriver bridges core.Context.SelectOption to a real tui.Selector
// without goroutines: each press delivers at most one emitted result to the
// current callback, mirroring the app's non-sticky selector delivery.
type syncSelectorDriver struct {
	sel     *tui.Selector
	ch      chan string
	cb      func(string, bool)
	title   string
	current string
}

func (d *syncSelectorDriver) attach(ctx *core.Context) {
	d.ch = make(chan string, 4)
	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, onSelected func(string, bool)) {
		d.title = title
		d.current = current
		d.cb = onSelected
		d.sel = tui.NewSelector(title, options, current, d.ch)
	}
}

func (d *syncSelectorDriver) press(t *testing.T, key string) {
	t.Helper()
	d.sel.HandleInput(key)
	select {
	case v := <-d.ch:
		cb := d.cb
		cb(v, v != "")
	default:
	}
}

func (d *syncSelectorDriver) assertNoEmitOn(t *testing.T, key string) {
	t.Helper()
	before := d.sel
	d.sel.HandleInput(key)
	select {
	case v := <-d.ch:
		t.Fatalf("key %q unexpectedly emitted %q", key, v)
	default:
	}
	if d.sel != before {
		t.Fatalf("key %q replaced/closed selector", key)
	}
}

func (d *syncSelectorDriver) moveTo(t *testing.T, val string) {
	t.Helper()
	for i := 0; i <= len(d.sel.Items()); i++ {
		if d.sel.SelectedValue() == val {
			return
		}
		d.assertNoEmitOn(t, tui.KeyDown)
	}
	t.Fatalf("could not navigate to %q (currently on %q)", val, d.sel.SelectedValue())
}

func TestTemplatePickerItemsActionRowsNonDeletable(t *testing.T) {
	oCfg := templateCatalogFixture().Orchestrator
	items, _ := templatePickerItems(oCfg)
	for _, it := range items {
		switch {
		case it.Value == config.BuiltinDefaultTemplateID:
			if !it.NonDeletable {
				t.Errorf("built-in default row %q should be NonDeletable", it.Value)
			}
		case it.Value == orchestratePickerLegacyValue, it.Value == orchestratePickerNewValue:
			if !it.NonDeletable {
				t.Errorf("action row %q should be NonDeletable", it.Value)
			}
		default:
			if it.NonDeletable {
				t.Errorf("user template row %q should be deletable", it.Value)
			}
		}
	}

	// A user override of "default" IS deletable.
	withOverride := oCfg
	withOverride.Templates = map[string]config.OrchestratorTemplate{}
	for k, v := range oCfg.Templates {
		withOverride.Templates[k] = v
	}
	withOverride.Templates[config.BuiltinDefaultTemplateID] = config.OrchestratorTemplate{
		Topology: "hub", Roles: map[string]config.OrchestratorRole{"orchestrator": {Model: "m1", Provider: "p1"}},
	}
	items, _ = templatePickerItems(withOverride)
	defRow := findSelectorOption(items, config.BuiltinDefaultTemplateID)
	if defRow == nil || defRow.NonDeletable || strings.Contains(defRow.Label, "built-in") {
		t.Errorf("user override of default should be deletable and not marked built-in: %+v", defRow)
	}
}

func TestOrchestratePickerDeleteSentinelsScripted(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	b := &fakeBuilder{}
	c := newTestOrchestrateCmd(t, b)
	rec := &templateWriteRecorder{}
	ps := newPickerScript(cfg)
	ps.ctx.ConfigSaver = rec

	chooseCalls := 0
	onChoose := func(core.Context, OrchestrateInput, string, bool) { chooseCalls++ }

	c.pickNewRunTemplate(*ps.ctx, OrchestrateInput{}, onChoose)
	scriptedPickerDeclineAndEscapeDelete(t, ps, cfg, rec)
	assertGuardedDeleteIDsIgnored(t, ps, rec)
	scriptedPickerConfirmDeleteDefault(t, ps, cfg, rec)

	// Failed save keeps template and reports error flash, still reopens picker.
	rec.saveErr = errors.New("disk full")
	ps.sr.onSel("__delete__zeta", true)
	drainFlashes(t, ps.ctx)
	ps.sr.onSel("yes", true)
	if _, ok := cfg.Orchestrator.Templates["zeta"]; !ok {
		t.Error("failed save removed template from live config")
	}
	if ps.sr.title != "Orchestration template:" {
		t.Errorf("failed delete did not reopen picker: %q", ps.sr.title)
	}
	if chooseCalls != 0 || b.rt != nil {
		t.Errorf("delete path started a run: calls=%d rt=%v", chooseCalls, b.rt)
	}
}

func scriptedPickerDeclineAndEscapeDelete(t *testing.T, ps *pickerScript, cfg *config.Config, rec *templateWriteRecorder) {
	t.Helper()
	// Decline delete via "no" keeps row preselected and writes nothing.
	ps.sr.onSel("__delete__alpha", true)
	if ps.sr.title != "Delete template alpha?" || ps.sr.current != "no" {
		t.Fatalf("expected delete confirm defaulting to no, got title=%q current=%q", ps.sr.title, ps.sr.current)
	}
	ps.sr.onSel("no", true)
	if ps.sr.title != "Orchestration template:" || ps.sr.current != "alpha" {
		t.Fatalf("declining delete should reopen picker preselecting alpha, got %q current=%q", ps.sr.title, ps.sr.current)
	}
	if _, ok := cfg.Orchestrator.Templates["alpha"]; !ok || rec.totalWrites() != 0 {
		t.Fatal("declining delete removed template or wrote config")
	}

	// Escape (ok=false) also reopens picker with same row preselected.
	ps.sr.onSel("__delete__alpha", true)
	ps.sr.onSel("", false)
	if ps.sr.title != "Orchestration template:" || ps.sr.current != "alpha" || rec.totalWrites() != 0 {
		t.Fatalf("escape on delete confirm failed: title=%q current=%q writes=%d", ps.sr.title, ps.sr.current, rec.totalWrites())
	}
}

func assertGuardedDeleteIDsIgnored(t *testing.T, ps *pickerScript, rec *templateWriteRecorder) {
	t.Helper()
	for _, bad := range []string{"__delete__", "__delete__:legacy", "__delete__:new", "__delete____add__"} {
		ps.sr.onSel(bad, true)
		if ps.sr.title != "Orchestration template:" || rec.totalWrites() != 0 {
			t.Fatalf("guarded id %q opened confirm or wrote: title=%q writes=%d", bad, ps.sr.title, rec.totalWrites())
		}
	}
}

func scriptedPickerConfirmDeleteDefault(t *testing.T, ps *pickerScript, cfg *config.Config, rec *templateWriteRecorder) {
	t.Helper()
	// Confirming delete of the default template clears default_template atomically.
	ps.sr.onSel("__delete__review", true)
	ps.sr.onSel("yes", true)
	if _, ok := cfg.Orchestrator.Templates["review"]; ok {
		t.Fatal("confirmed delete left template in config")
	}
	if cfg.Orchestrator.DefaultTemplate != "" {
		t.Errorf("deleting default template did not clear default_template: %q", cfg.Orchestrator.DefaultTemplate)
	}
	if ps.sr.title != "Orchestration template:" || findSelectorOption(ps.sr.options, "review") != nil {
		t.Errorf("picker not refreshed after delete: title=%q options=%v", ps.sr.title, selectorValues(ps.sr.options))
	}
	if rec.totalWrites() != 1 {
		t.Errorf("confirmed delete writes = %d, want 1", rec.totalWrites())
	}
	if !flashesContain(drainFlashes(t, ps.ctx), `Template "review" deleted.`) {
		t.Error("confirmed delete missing confirmation flash")
	}
}

func TestOrchestratePickerAddSentinelLaunchesWizardAndReturns(t *testing.T) {
	cfg := templateCatalogFixture()
	b := &fakeBuilder{}
	c := newTestOrchestrateCmd(t, b)
	rec := &templateWriteRecorder{}
	ps := newPickerScript(cfg)
	ps.ctx.ConfigSaver = rec

	chooseCalls := 0
	onChoose := func(core.Context, OrchestrateInput, string, bool) { chooseCalls++ }

	c.pickNewRunTemplate(*ps.ctx, OrchestrateInput{}, onChoose)
	// "+" hotkey sentinel opens the same creation wizard as "+ New template".
	ps.sr.onSel("__add__", true)
	if ps.ir.prompt != "Template ID:" {
		t.Fatalf("expected Template ID prompt after __add__, got %q (title %q)", ps.ir.prompt, ps.sr.title)
	}
	// Cancel returns to picker preselecting original default highlight, zero writes.
	ps.ir.onSub("", false)
	if ps.sr.title != "Orchestration template:" || rec.totalWrites() != 0 || chooseCalls != 0 {
		t.Fatalf("cancelled __add__ flow state wrong: title=%q writes=%d choose=%d", ps.sr.title, rec.totalWrites(), chooseCalls)
	}

	// Complete creation via "__add__" -> saved template preselected in picker.
	ps.sr.onSel("__add__", true)
	ps.ir.onSub("plus-made", true)
	ps.sr.onSel(":done", true)
	ps.sr.onSel("fanout", true)
	addPickerWizardRole(t, ps, "worker", "m2", "low")
	ps.sr.onSel("__save__", true)

	if ps.sr.title != "Orchestration template:" || ps.sr.current != "plus-made" {
		t.Fatalf("expected return to picker preselecting plus-made, got title=%q current=%q", ps.sr.title, ps.sr.current)
	}
	if cfg.Orchestrator.Templates["plus-made"].Topology != "fanout" || rec.totalWrites() != 1 {
		t.Fatalf("plus-made template not persisted once: writes=%d", rec.totalWrites())
	}
	if chooseCalls != 0 || b.rt != nil {
		t.Fatal("__add__ flow started a run instead of returning to picker")
	}
}

func TestOrchestratePickerRealSelectorKeysAddAndDelete(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	c := newTestOrchestrateCmd(t, &fakeBuilder{})
	rec := &templateWriteRecorder{}
	ps := newPickerScript(cfg)
	ps.ctx.ConfigSaver = rec

	d := &syncSelectorDriver{}
	d.attach(ps.ctx)
	chosen := ""
	c.pickNewRunTemplate(*ps.ctx, OrchestrateInput{}, func(_ core.Context, _ OrchestrateInput, id string, legacy bool) {
		chosen = id
		if legacy {
			chosen = ":legacy"
		}
	})

	if d.title != "Orchestration template:" || d.sel.SelectedValue() != "review" {
		t.Fatalf("expected picker on review, got title=%q selected=%q", d.title, d.sel.SelectedValue())
	}
	assertRealSelectorActionRowsIgnoreDelete(t, d)
	assertRealSelectorMinusCancelKeepsAlpha(t, d, cfg, rec)
	assertRealSelectorDeleteKeyDeletesAlpha(t, d, func() string { return chosen })
}

func assertRealSelectorActionRowsIgnoreDelete(t *testing.T, d *syncSelectorDriver) {
	t.Helper()
	// '-' and Delete on action rows are consumed without closing the selector.
	for _, v := range []string{orchestratePickerNewValue, orchestratePickerLegacyValue} {
		d.moveTo(t, v)
		d.assertNoEmitOn(t, "-")
		d.assertNoEmitOn(t, tui.KeyDelete)
	}
	if d.title != "Orchestration template:" {
		t.Fatalf("action row delete navigated away to %q", d.title)
	}
}

func assertRealSelectorMinusCancelKeepsAlpha(t *testing.T, d *syncSelectorDriver, cfg *config.Config, rec *templateWriteRecorder) {
	t.Helper()
	// '-' on a real template opens confirm; Enter on default "no" cancels and
	// lands back on the picker with that template highlighted.
	d.moveTo(t, "alpha")
	d.press(t, "-")
	if d.title != "Delete template alpha?" || d.sel.SelectedValue() != "no" {
		t.Fatalf("expected delete confirm on 'no', got title=%q sel=%q", d.title, d.sel.SelectedValue())
	}
	d.press(t, tui.KeyEnter)
	if d.title != "Orchestration template:" || d.sel.SelectedValue() != "alpha" {
		t.Fatalf("cancel via Enter on no failed: title=%q sel=%q", d.title, d.sel.SelectedValue())
	}
	if _, ok := cfg.Orchestrator.Templates["alpha"]; !ok || rec.totalWrites() != 0 {
		t.Fatal("cancel via Enter deleted alpha")
	}
}

func assertRealSelectorDeleteKeyDeletesAlpha(t *testing.T, d *syncSelectorDriver, getChosen func() string) {
	t.Helper()
	// Delete key on alpha -> navigate to "yes" -> Enter deletes and reopens picker.
	d.press(t, tui.KeyDelete)
	if d.title != "Delete template alpha?" {
		t.Fatalf("Delete key did not open confirm: %q", d.title)
	}
	d.moveTo(t, "yes")
	d.press(t, tui.KeyEnter)
	if d.title != "Orchestration template:" {
		t.Fatalf("after confirmed delete expected picker, got %q", d.title)
	}
	if findSelectorOption(d.sel.Items(), "alpha") != nil {
		t.Error("deleted alpha still present in real selector items")
	}
	if d.sel.SelectedValue() != "review" {
		t.Errorf("after deleting non-default alpha, expected highlight fallback review, got %q", d.sel.SelectedValue())
	}
	if chosen := getChosen(); chosen != "" {
		t.Errorf("delete key flow chose a template to run: %q", chosen)
	}
	if !strings.Contains(strings.Join(d.sel.Render(120), "\n"), "- delete") {
		t.Error("picker with remaining user templates should still advertise - delete")
	}
}
