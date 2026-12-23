// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
)

func openDefaultPickerForF3(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	h.openConfigTemplatesPath(t)
	h.sr.onSel(orchTplActionDefault, true)
	requireSelectorTitle(t, h, "Default template:")
}

func openCustomizedWizardForF3(t *testing.T, h *templateMenuHarness, wantBase string) {
	t.Helper()
	openDefaultPickerForF3(t, h)
	h.sr.onSel(":customized", true)
	requireSelectorTitle(t, h, "Customize models ("+wantBase+"):")
}

func roleDescOf(t *testing.T, h *templateMenuHarness, name string) string {
	t.Helper()
	it := findSelectorOption(h.sr.options, "role:"+name)
	if it == nil {
		t.Fatalf("role row role:%s missing (values=%v)", name, selectorValues(h.sr.options))
	}
	return it.Description
}

func assertRoleDescHasBoth(t *testing.T, h *templateMenuHarness, name, s1, s2 string) {
	t.Helper()
	desc := roleDescOf(t, h, name)
	if !strings.Contains(desc, s1) || !strings.Contains(desc, s2) {
		t.Fatalf("role %s description %q missing %q and/or %q", name, desc, s1, s2)
	}
}

func assertRoleDescModelMain(t *testing.T, h *templateMenuHarness, name string) {
	t.Helper()
	desc := roleDescOf(t, h, name)
	if !strings.Contains(desc, config.ModelMain) || strings.Contains(desc, "/") {
		t.Fatalf("role %s should be on main without provider prefix, got %q", name, desc)
	}
}

func assertF3ZeroWritesAndConfigUnchanged(t *testing.T, h *templateMenuHarness, before *config.Config) {
	t.Helper()
	if h.rec.totalWrites() != 0 {
		t.Fatalf("expected zero writes, got %d", h.rec.totalWrites())
	}
	if !reflect.DeepEqual(h.cfg.Orchestrator, before.Orchestrator) ||
		h.cfg.ActiveModel != before.ActiveModel || h.cfg.ActiveProvider != before.ActiveProvider {
		t.Fatal("live config mutated by draft-only wizard steps")
	}
}

func editRoleModelAndThinkingF3(t *testing.T, h *templateMenuHarness, name, modelID, thinking string) {
	t.Helper()
	h.sr.onSel("role:"+name, true)
	requireSelectorTitle(t, h, "Role model ("+name+"):")
	h.sr.onSel(modelID, true)
	requireSelectorTitle(t, h, "Role thinking level ("+name+"):")
	if thinking == "" {
		h.sr.onSel(inheritClearValue, true)
	} else {
		h.sr.onSel(thinking, true)
	}
}

func assertDirectSetAndClearStillOneWriteEach(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	h.sr.onSel("zeta", true)
	if h.cfg.Orchestrator.DefaultTemplate != "zeta" || h.rec.totalWrites() != 1 {
		t.Fatalf("direct set default = %q writes=%d, want zeta / 1 write", h.cfg.Orchestrator.DefaultTemplate, h.rec.totalWrites())
	}
	requireSelectorTitle(t, h, "Orchestrator templates:")

	h.sr.onSel(orchTplActionDefault, true)
	h.sr.onSel(":clear", true)
	if h.cfg.Orchestrator.DefaultTemplate != "" || h.rec.totalWrites() != 2 {
		t.Fatalf("direct clear default = %q writes=%d, want empty / 2 writes", h.cfg.Orchestrator.DefaultTemplate, h.rec.totalWrites())
	}
	requireSelectorTitle(t, h, "Orchestrator templates:")
}

func TestF3_DefaultTemplateSelectorIncludesCustomizedAndKeepsDirectSetClear(t *testing.T) {
	h := newTemplateMenuHarness(t, templateCatalogFixture())
	openDefaultPickerForF3(t, h)

	wantVals := []string{"alpha", "default", "review", "zeta", ":customized", ":clear"}
	assertOptionValuesEqual(t, h.sr.options, wantVals)
	custIt := findSelectorOption(h.sr.options, ":customized")
	if custIt == nil || custIt.Label != "customized" || !custIt.PreserveOrder || !custIt.NonDeletable {
		t.Fatalf("customized row wrong: %+v", custIt)
	}
	assertDirectSetAndClearStillOneWriteEach(t, h)

	// With default cleared, :customized bases wizard on built-in default.
	h.sr.onSel(orchTplActionDefault, true)
	h.sr.onSel(":customized", true)
	requireSelectorTitle(t, h, "Customize models (default):")
	if h.rec.totalWrites() != 2 {
		t.Fatalf("opening customized wizard wrote config: writes=%d", h.rec.totalWrites())
	}
}

func assertF3BindingsActionRows(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	assertAllNonDeletable(t, h.sr.options)
	allMain := findSelectorOption(h.sr.options, ":all_main")
	if allMain == nil || allMain.Label != "same as default for all roles" || !allMain.PreserveOrder {
		t.Fatalf(":all_main row wrong: %+v", allMain)
	}
	rev := findSelectorOption(h.sr.options, ":review")
	if rev == nil || rev.Label != "Review & save…" || !rev.PreserveOrder {
		t.Fatalf(":review row wrong: %+v", rev)
	}
	canc := findSelectorOption(h.sr.options, ":cancel")
	if canc == nil || canc.Label != "Cancel" || !canc.PreserveOrder {
		t.Fatalf(":cancel row wrong: %+v", canc)
	}
}

func TestF3_CustomizedWizardBaseBuiltinDefaultWhenUnsetOrMissing(t *testing.T) {
	cases := []struct{ name, def string }{
		{"unset default", ""},
		{"unknown default id", "missing-id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := templateCatalogFixture()
			cfg.Orchestrator.DefaultTemplate = tc.def
			h := newTemplateMenuHarness(t, cfg)
			openCustomizedWizardForF3(t, h, config.BuiltinDefaultTemplateID)

			assertOptionValuesEqual(t, h.sr.options, []string{
				"role:executor", "role:orchestrator", "role:reviewer", ":all_main", ":review", ":cancel",
			})
			assertF3BindingsActionRows(t, h)
			for _, r := range []string{"executor", "orchestrator", "reviewer"} {
				assertRoleDescModelMain(t, h, r)
			}
		})
	}
}

func TestF3_CustomizedWizardBaseFromConfiguredDefault(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	h := newTemplateMenuHarness(t, cfg)
	openCustomizedWizardForF3(t, h, "review")

	assertOptionValuesEqual(t, h.sr.options, []string{
		"role:orchestrator", "role:worker", ":all_main", ":review", ":cancel",
	})
	assertF3BindingsActionRows(t, h)
	assertRoleDescHasBoth(t, h, "orchestrator", "p1/m1", "xhigh")
	assertRoleDescHasBoth(t, h, "worker", "p2/m2", "high")
}

func TestF3_CustomizedWizardPerRoleDraftOnlyAndBulkMain(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	before := cfg.DeepCopy()
	h := newTemplateMenuHarness(t, cfg)
	openCustomizedWizardForF3(t, h, "review")

	editRoleModelAndThinkingF3(t, h, "orchestrator", "m2", "high")
	requireSelectorTitle(t, h, "Customize models (review):")
	assertRoleDescHasBoth(t, h, "orchestrator", "p2/m2", "high")
	assertF3ZeroWritesAndConfigUnchanged(t, h, before)
	assertRoleModelPickerPreselection(t, h, "orchestrator", "m2")

	// Bulk same-as-default resets every role to main with no provider in draft.
	h.sr.onSel(":all_main", true)
	requireSelectorTitle(t, h, "Customize models (review):")
	assertRoleDescModelMain(t, h, "orchestrator")
	assertRoleDescModelMain(t, h, "worker")
	assertF3ZeroWritesAndConfigUnchanged(t, h, before)
}

func assertRoleModelPickerPreselection(t *testing.T, h *templateMenuHarness, name, wantCurrent string) {
	t.Helper()
	h.sr.onSel("role:"+name, true)
	requireSelectorTitle(t, h, "Role model ("+name+"):")
	if h.sr.current != wantCurrent {
		t.Fatalf("model picker current = %q, want %q", h.sr.current, wantCurrent)
	}
	if len(h.sr.options) == 0 || h.sr.options[0].Value != config.ModelMain ||
		!strings.Contains(h.sr.options[0].Label, "same as default") {
		t.Fatalf("first model option should be main (same as default...): %+v", h.sr.options)
	}
	h.sr.onSel("", false) // Esc back to bindings unchanged
	requireSelectorTitle(t, h, "Customize models (review):")
}

func TestF3_CustomizedWizardSubStepCancelsDoNotMutateRole(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	before := cfg.DeepCopy()
	h := newTemplateMenuHarness(t, cfg)
	openCustomizedWizardForF3(t, h, "review")

	// 1. Cancel at model picker.
	h.sr.onSel("role:worker", true)
	h.sr.onSel("", false)
	requireSelectorTitle(t, h, "Customize models (review):")
	assertRoleDescHasBoth(t, h, "worker", "p2/m2", "high")

	// 2. Cancel at thinking picker after choosing a different model: model must NOT leak into draft.
	h.sr.onSel("role:worker", true)
	h.sr.onSel("m1", true)
	requireSelectorTitle(t, h, "Role thinking level (worker):")
	h.sr.onSel("", false)
	requireSelectorTitle(t, h, "Customize models (review):")
	assertRoleDescHasBoth(t, h, "worker", "p2/m2", "high")

	// 3. Unknown model on model picker rejected via catalog check; invalid thinking emit also ignored.
	h.sr.onSel("role:worker", true)
	requireSelectorTitle(t, h, "Role model (worker):")
	h.sr.onSel("nonexistent-model-id", true)
	requireSelectorTitle(t, h, "Customize models (review):")
	assertRoleDescHasBoth(t, h, "worker", "p2/m2", "high")

	h.sr.onSel("role:worker", true)
	h.sr.onSel("m1", true)
	requireSelectorTitle(t, h, "Role thinking level (worker):")
	h.sr.onSel("nonexistent-thinking", true)
	requireSelectorTitle(t, h, "Customize models (review):")
	assertRoleDescHasBoth(t, h, "worker", "p2/m2", "high")
	assertF3ZeroWritesAndConfigUnchanged(t, h, before)
}

func TestF3_CustomizedWizardCancelPathsReturnToDefaultPickerAndKeepHistoryClean(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	before := cfg.DeepCopy()
	h := newTemplateMenuHarness(t, cfg)
	h.openConfigTemplatesPath(t)
	h.sr.onSel(orchTplActionDefault, true)
	h.sr.onSel(":customized", true)
	editRoleModelAndThinkingF3(t, h, "orchestrator", "m2", "low")

	// :cancel on bindings returns to Default template picker, 0 writes, config unchanged.
	h.sr.onSel(":cancel", true)
	requireSelectorTitle(t, h, "Default template:")
	assertF3ZeroWritesAndConfigUnchanged(t, h, before)

	// Esc on that reopened Default template picker goes straight to Orchestrator templates (no stale wizard history).
	h.sr.onSel("", false)
	requireSelectorTitle(t, h, "Orchestrator templates:")
	assertF3ZeroWritesAndConfigUnchanged(t, h, before)

	// Esc on bindings page also returns to Default template picker.
	h.sr.onSel(orchTplActionDefault, true)
	h.sr.onSel(":customized", true)
	h.sr.onSel("", false)
	requireSelectorTitle(t, h, "Default template:")
	assertF3ZeroWritesAndConfigUnchanged(t, h, before)
}

func TestF3_CustomizedWizardReviewSummaryBackAndCancel(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	before := cfg.DeepCopy()
	h := newTemplateMenuHarness(t, cfg)
	openCustomizedWizardForF3(t, h, "review")
	editRoleModelAndThinkingF3(t, h, "orchestrator", "m2", "high")

	h.sr.onSel(":review", true)
	assertReviewPageShape(t, h, "review")
	if !strings.Contains(h.sr.title, "p2/m2") || !strings.Contains(h.sr.title, "high") || !strings.Contains(h.sr.title, "orchestrator:") {
		t.Fatalf("review multiline title missing orchestrator binding summary:\n%s", h.sr.title)
	}

	// Back to bindings preserves draft changes in memory with 0 writes.
	h.sr.onSel(":back", true)
	requireSelectorTitle(t, h, "Customize models (review):")
	assertRoleDescHasBoth(t, h, "orchestrator", "p2/m2", "high")

	// Cancel from review exits wizard with 0 writes; Esc from review also exits with 0 writes.
	h.sr.onSel(":review", true)
	h.sr.onSel(":cancel", true)
	requireSelectorTitle(t, h, "Default template:")
	assertF3ZeroWritesAndConfigUnchanged(t, h, before)

	h.sr.onSel(":customized", true)
	h.sr.onSel(":review", true)
	h.sr.onSel("", false)
	requireSelectorTitle(t, h, "Default template:")
	assertF3ZeroWritesAndConfigUnchanged(t, h, before)
}

func assertReviewPageShape(t *testing.T, h *templateMenuHarness, baseID string) {
	t.Helper()
	if !strings.HasPrefix(h.sr.title, "Review & save models ("+baseID+"):") || !strings.Contains(h.sr.title, "\n") {
		t.Fatalf("review title should be multiline summary for base %s:\n%s", baseID, h.sr.title)
	}
	wantVals := []string{":save_base", ":save_new_default", ":save_new_only", ":back", ":cancel"}
	assertOptionValuesEqual(t, h.sr.options, wantVals)
	assertAllNonDeletable(t, h.sr.options)
}

func TestF3_CustomizedWizardSaveBaseOverrideWritesOnceAndSetsDefault(t *testing.T) {
	t.Run("builtin default user override", func(t *testing.T) {
		cfg := templateCatalogFixture()
		cfg.Orchestrator.DefaultTemplate = ""
		cfg.ActiveProvider = "p1"
		h := newTemplateMenuHarness(t, cfg)
		openCustomizedWizardForF3(t, h, "default")
		editRoleModelAndThinkingF3(t, h, "executor", "m2", "medium")
		h.sr.onSel(":review", true)
		assertReviewPageShape(t, h, "default")
		h.sr.onSel(":save_base", true)

		assertSavedBaseDefaultResult(t, h, cfg, config.BuiltinDefaultTemplateID, "p2", "m2", "medium")
		if h.cfg.Orchestrator.Templates["default"].EntryRole != "orchestrator" {
			t.Errorf("default override lost entry_role: %+v", h.cfg.Orchestrator.Templates["default"])
		}
	})

	t.Run("existing user default override keeps topology", func(t *testing.T) {
		cfg := templateCatalogFixture()
		cfg.Orchestrator.DefaultTemplate = "review"
		h := newTemplateMenuHarness(t, cfg)
		openCustomizedWizardForF3(t, h, "review")
		editRoleModelAndThinkingF3(t, h, "worker", "m1", "low")
		h.sr.onSel(":review", true)
		h.sr.onSel(":save_base", true)

		assertSavedBaseDefaultResult(t, h, cfg, "review", "p1", "m1", "low")
		if h.cfg.Orchestrator.Templates["review"].Topology != "hub" {
			t.Errorf("review override topology = %q, want hub", h.cfg.Orchestrator.Templates["review"].Topology)
		}
	})
}

func assertSavedBaseDefaultResult(t *testing.T, h *templateMenuHarness, cfg *config.Config, wantID, provider, model, think string) {
	t.Helper()
	if h.rec.totalWrites() != 1 {
		t.Fatalf("save base writes = %d, want 1", h.rec.totalWrites())
	}
	tmpl, ok := h.cfg.Orchestrator.Templates[wantID]
	if !ok {
		t.Fatalf("user override template %q not in Orchestrator.Templates", wantID)
	}
	found := false
	for _, r := range tmpl.Roles {
		if r.Provider == provider && r.Model == model && r.ThinkingLevel == think {
			found = true
		}
	}
	if !found {
		t.Errorf("saved template %q missing role binding %s/%s %s: %+v", wantID, provider, model, think, tmpl.Roles)
	}
	if cfg.Orchestrator.DefaultTemplate != wantID || h.cfg.Orchestrator.DefaultTemplate != wantID {
		t.Fatalf("default_template = %q, want %q", h.cfg.Orchestrator.DefaultTemplate, wantID)
	}
	if h.cfg.ActiveModel != "session-m" {
		t.Errorf("ActiveModel changed to %q", h.cfg.ActiveModel)
	}
	requireSelectorTitle(t, h, "Orchestrator templates:")
}

func TestF3_CustomizedWizardSaveFailureKeepsConfigAndDraftForRetry(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	before := cfg.DeepCopy()
	rec := &templateWriteRecorder{saveErr: errors.New("disk full")}
	h := newTemplateMenuHarnessWithSaver(t, cfg, rec)
	openCustomizedWizardForF3(t, h, "review")
	editRoleModelAndThinkingF3(t, h, "orchestrator", "m2", "high")

	drainFlashes(t, h.ctx)
	h.sr.onSel(":review", true)
	h.sr.onSel(":save_base", true)

	flashes := drainFlashes(t, h.ctx)
	if !flashesContain(flashes, "Cannot save template") {
		t.Fatalf("expected save failure flash, got %v", flashes)
	}
	if rec.totalWrites() != 1 || !reflect.DeepEqual(cfg.Orchestrator, before.Orchestrator) {
		t.Fatalf("failed save changed live config or write count wrong: writes=%d", rec.totalWrites())
	}
	assertReviewPageShape(t, h, "review")

	// Retry succeeds once writer recovers.
	rec.saveErr = nil
	h.sr.onSel(":save_base", true)
	if rec.totalWrites() != 2 || cfg.Orchestrator.Templates["review"].Roles["orchestrator"].Model != "m2" {
		t.Fatalf("retry save failed: writes=%d roles=%+v", rec.totalWrites(), cfg.Orchestrator.Templates["review"].Roles)
	}
}

func TestF3_CustomizedWizardSaveNewVariants(t *testing.T) {
	t.Run("save new free-form and set default", runF3SaveNewAndDefaultCase)
	t.Run("save new only keeps current default_template", runF3SaveNewOnlyCase)
}

func runF3SaveNewAndDefaultCase(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	beforeReview := cfg.Orchestrator.Templates["review"].Clone()
	h := newTemplateMenuHarness(t, cfg)
	openCustomizedWizardForF3(t, h, "review")
	editRoleModelAndThinkingF3(t, h, "worker", "m1", "low")

	h.sr.onSel(":review", true)
	h.sr.onSel(":save_new_default", true)
	assertNewTemplateIDPromptOpen(t, h, 0)
	h.ir.onSub("  My custom default  ", true)

	if h.rec.totalWrites() != 1 || h.cfg.Orchestrator.DefaultTemplate != "My custom default" {
		t.Fatalf("save new+default failed: writes=%d default=%q", h.rec.totalWrites(), h.cfg.Orchestrator.DefaultTemplate)
	}
	saved, ok := h.cfg.Orchestrator.Templates["My custom default"]
	if !ok || saved.Roles["worker"].Model != "m1" || saved.Roles["worker"].Provider != "p1" || saved.Roles["worker"].ThinkingLevel != "low" {
		t.Fatalf("new template bindings wrong: %+v ok=%v", saved, ok)
	}
	if !reflect.DeepEqual(h.cfg.Orchestrator.Templates["review"], beforeReview) {
		t.Error("saving as new template modified source template review")
	}
	requireSelectorTitle(t, h, "Orchestrator templates:")
}

func runF3SaveNewOnlyCase(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	h := newTemplateMenuHarness(t, cfg)
	openCustomizedWizardForF3(t, h, "review")
	editRoleModelAndThinkingF3(t, h, "orchestrator", "m2", "high")

	h.sr.onSel(":review", true)
	h.sr.onSel(":save_new_only", true)
	assertNewTemplateIDPromptOpen(t, h, 0)
	h.ir.onSub("Team copy", true)

	saved, ok := h.cfg.Orchestrator.Templates["Team copy"]
	if !ok || saved.Roles["orchestrator"].Model != "m2" || saved.Roles["orchestrator"].Provider != "p2" {
		t.Fatalf("Team copy not saved correctly: %+v ok=%v", saved, ok)
	}
	if h.cfg.Orchestrator.DefaultTemplate != "review" || h.rec.totalWrites() != 1 {
		t.Fatalf("save new only changed default_template or wrote !=1: default=%q writes=%d",
			h.cfg.Orchestrator.DefaultTemplate, h.rec.totalWrites())
	}
}

func assertNewTemplateIDPromptOpen(t *testing.T, h *templateMenuHarness, wantWrites int) {
	t.Helper()
	if h.ir.prompt != "Template ID:" {
		t.Fatalf("expected Template ID: input prompt, got %q", h.ir.prompt)
	}
	if h.rec.totalWrites() != wantWrites {
		t.Fatalf("writes = %d, want %d before new template ID submitted", h.rec.totalWrites(), wantWrites)
	}
}

func TestF3_CustomizedWizardNewTemplateIDValidationAndCancel(t *testing.T) {
	cfg := templateCatalogFixture()
	before := cfg.DeepCopy()
	h := newTemplateMenuHarness(t, cfg)
	openCustomizedWizardForF3(t, h, "default")

	h.sr.onSel(":review", true)
	h.sr.onSel(":save_new_default", true)
	for _, bad := range []string{"bad:id", "review", "default", "   "} {
		drainFlashes(t, h.ctx)
		h.ir.onSub(bad, true)
		assertNewTemplateIDPromptOpen(t, h, 0)
		if !flashesContain(drainFlashes(t, h.ctx), "Invalid template ID") {
			t.Fatalf("input %q did not flash Invalid template ID", bad)
		}
	}

	// Esc on ID input returns to Review page without writing.
	h.ir.onSub("", false)
	assertReviewPageShape(t, h, "default")
	assertF3ZeroWritesAndConfigUnchanged(t, h, before)

	// Save new only after Esc still works cleanly.
	h.sr.onSel(":save_new_only", true)
	h.ir.onSub("Recovered ID", true)
	if _, ok := h.cfg.Orchestrator.Templates["Recovered ID"]; !ok || h.rec.totalWrites() != 1 {
		t.Fatalf("valid ID after cancel failed: writes=%d templates=%v", h.rec.totalWrites(), h.cfg.Orchestrator.Templates)
	}
	if h.cfg.Orchestrator.DefaultTemplate != before.Orchestrator.DefaultTemplate {
		t.Errorf("save_new_only after cancel changed DefaultTemplate to %q", h.cfg.Orchestrator.DefaultTemplate)
	}
}

func TestF3_CustomizedWizardHigherLayerDefaultOverrideWarned(t *testing.T) {
	loaded, _, loader := loadF3ProjectOverrideEnv(t, "review")

	loaded.ActiveModel = "session-m"
	beforeModel, beforeProvider := loaded.ActiveModel, loaded.ActiveProvider

	h := newTemplateMenuHarnessWithSaver(t, loaded, loader)
	openCustomizedWizardForF3(t, h, "review")
	editRoleModelAndThinkingF3(t, h, "orchestrator", "m2", "high")
	h.sr.onSel(":review", true)
	h.sr.onSel(":save_new_default", true)
	drainFlashes(t, h.ctx)
	h.ir.onSub("HomeOnlyDefault", true)

	flashes := drainFlashes(t, h.ctx)
	if !flashesContain(flashes, "higher-precedence") {
		t.Errorf("expected higher-precedence override warning flash, got %v", flashes)
	}
	if loaded.Orchestrator.DefaultTemplate != "review" {
		t.Errorf("effective DefaultTemplate = %q, want project override review", loaded.Orchestrator.DefaultTemplate)
	}
	if _, ok := loaded.Orchestrator.Templates["HomeOnlyDefault"]; !ok {
		t.Error("new template should still be present in merged effective templates")
	}
	if loaded.ActiveModel != beforeModel || loaded.ActiveProvider != beforeProvider {
		t.Errorf("active model/provider mutated: %q/%q", loaded.ActiveModel, loaded.ActiveProvider)
	}
}

func loadF3ProjectOverrideEnv(t *testing.T, projectDefault string) (*config.Config, string, *config.CascadeLoader) {
	t.Helper()
	_, _, projectDir, loader := newTemplateCRUDRealEnv(t)
	writeTestConfig(t, filepath.Join(projectDir, ".goa", "config.yaml"), "orchestrator:\n  default_template: "+projectDefault+"\n")
	loaded, err := loader.Load()
	if err != nil {
		t.Fatalf("Load with project override: %v", err)
	}
	return loaded, projectDir, loader
}

func TestF3_CustomizedWizardSingleOverlayAndMainInputRouting(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	rec := &templateWriteRecorder{}
	m, ui := newOverlayStackMenu(t, cfg, rec)

	if err := m.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	ui.chooseTop("orchestrator")
	ui.chooseTop("templates")
	ui.chooseTop(orchTplActionDefault)
	ui.assertSingleHubOrInput(t, "default picker")
	requireOverlayTopTitle(t, ui, "Default template:")

	ui.chooseTop(":customized")
	ui.assertSingleHubOrInput(t, "wizard bindings")
	requireOverlayTopTitle(t, ui, "Customize models (review):")

	driveOverlayRoleEdit(t, ui, "orchestrator", "m2", "high")
	ui.chooseTop(":review")
	ui.assertSingleHubOrInput(t, "review page")

	ui.chooseTop(":save_new_default")
	ui.assertSingleHubOrInput(t, "new template ID main input")
	if where := ui.typeSubmit("Overlay wizard"); where != "input" {
		t.Fatalf("new template ID submit went to %s instead of main input", where)
	}
	ui.assertSingleHubOrInput(t, "after save")
	requireOverlayTopTitle(t, ui, "Orchestrator templates:")
	if rec.totalWrites() != 1 || cfg.Orchestrator.DefaultTemplate != "Overlay wizard" {
		t.Fatalf("overlay wizard save failed: writes=%d default=%q", rec.totalWrites(), cfg.Orchestrator.DefaultTemplate)
	}

	// Reopen and escape back to templates list to verify history stack integrity on overlay stack.
	ui.chooseTop(orchTplActionDefault)
	ui.chooseTop(":customized")
	ui.escapeTop() // Esc bindings -> Default template:
	ui.assertSingleHubOrInput(t, "esc to default picker")
	requireOverlayTopTitle(t, ui, "Default template:")
	ui.escapeTop() // Esc default picker -> Orchestrator templates:
	ui.assertSingleHubOrInput(t, "esc to templates list")
	requireOverlayTopTitle(t, ui, "Orchestrator templates:")
}

func driveOverlayRoleEdit(t *testing.T, ui *overlayStackUI, role, modelID, thinking string) {
	t.Helper()
	ui.chooseTop("role:" + role)
	ui.assertSingleHubOrInput(t, "role model picker")
	requireOverlayTopTitle(t, ui, "Role model ("+role+"):")
	ui.chooseTop(modelID)
	ui.assertSingleHubOrInput(t, "role thinking picker")
	requireOverlayTopTitle(t, ui, "Role thinking level ("+role+"):")
	ui.chooseTop(thinking)
	ui.assertSingleHubOrInput(t, "back to bindings after role edit")
	requireOverlayTopTitle(t, ui, "Customize models (review):")
}

func requireOverlayTopTitle(t *testing.T, ui *overlayStackUI, want string) {
	t.Helper()
	if got := ui.topTitle(); got != want {
		t.Fatalf("top overlay title = %q, want %q", got, want)
	}
}
