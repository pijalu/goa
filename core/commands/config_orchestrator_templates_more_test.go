// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"errors"
	"github.com/pijalu/goa/internal/testenv"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal"
	"gopkg.in/yaml.v3"
)

func assertThinkingLevelRoundTrip(t *testing.T, h *templateMenuHarness, lvl string) {
	t.Helper()
	h.sr.onSel("thinking", true)
	if h.sr.title != "Role thinking level (worker):" {
		t.Fatalf("thinking selector title = %q", h.sr.title)
	}
	h.sr.onSel(lvl, true)
	wantLvl := lvl
	if lvl == inheritClearValue {
		wantLvl = ""
	}
	got := findSelectorOption(h.sr.options, "thinking").Description
	wantDesc := thinkingLabel(wantLvl)
	if got != wantDesc {
		t.Errorf("after selecting %q description = %q, want %q", lvl, got, wantDesc)
	}
	// Verify stored draft value (not just description).
	// Re-open thinking picker to check `current` highlight matches stored value.
	h.sr.onSel("thinking", true)
	if h.sr.current != thinkingPickerCurrent(wantLvl) {
		t.Errorf("stored draft ThinkingLevel current = %q, want %q", h.sr.current, thinkingPickerCurrent(wantLvl))
	}
	h.sr.onSel("", false) // cancel thinking picker leaves value intact
	if got2 := findSelectorOption(h.sr.options, "thinking").Description; got2 != wantDesc {
		t.Errorf("cancelled thinking picker changed draft value: %q", got2)
	}
}

func assertThinkingVocabularyAndDraftIsolation(t *testing.T) {
	t.Helper()
	items, inheritVal := templateThinkingItems()
	if inheritVal != inheritClearValue || items[0].Value != inheritClearValue {
		t.Fatalf("first thinking item must be non-empty inheritClearValue: %+v", items)
	}
	want := []string{inheritClearValue}
	for _, lvl := range internal.AllThinkingLevels() {
		want = append(want, string(lvl))
	}
	if got := selectorValues(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("thinking options = %v, want %v", got, want)
	}

	// Drive each level through role editor thinking selector on draft.
	cfg := templateCatalogFixture()
	h := newTemplateMenuHarness(t, cfg)
	h.openConfigTemplatesPath(t)
	h.sr.onSel("review", true)
	h.sr.onSel(orchTplActionEdit, true)
	h.sr.onSel("roles", true)
	h.sr.onSel("role:worker", true)

	for _, lvl := range append([]string{inheritClearValue}, "off", "minimal", "low", "medium", "high", "xhigh") {
		assertThinkingLevelRoundTrip(t, h, lvl)
	}
	// Live config still untouched and zero writes.
	if cfg.Orchestrator.Templates["review"].Roles["worker"].ThinkingLevel != "high" || h.rec.totalWrites() != 0 {
		t.Error("thinking edits touched live config or wrote before Save")
	}
}

func assertUnknownModelRejectedWithoutUpsert(t *testing.T) {
	t.Helper()
	cfg := templateCatalogFixture()
	modelsBefore := append([]config.ModelConfig(nil), cfg.Models...)
	h := newTemplateMenuHarness(t, cfg)
	h.openConfigTemplatesPath(t)
	h.sr.onSel("review", true)
	h.sr.onSel(orchTplActionEdit, true)
	h.sr.onSel("roles", true)
	h.sr.onSel("role:orchestrator", true)

	// Cancel model picker: no change.
	h.sr.onSel("model", true)
	h.sr.onSel("", false)
	if got := findSelectorOption(h.sr.options, "model").Description; got != "p1/m1" {
		t.Fatalf("cancelled model picker changed model: %q", got)
	}

	// Direct unknown model value (even if UI didn't list it): rejected.
	drainFlashes(t, h.ctx)
	h.sr.onSel("model", true)
	h.sr.onSel("ghost-model", true)
	flashes := drainFlashes(t, h.ctx)
	if !flashesContain(flashes, "not configured") || !flashesContain(flashes, "Models") {
		t.Errorf("unknown model flash missing explanation: %v", flashes)
	}
	if got := findSelectorOption(h.sr.options, "model").Description; got != "p1/m1" {
		t.Errorf("unknown model altered draft binding to %q", got)
	}
	if !reflect.DeepEqual(cfg.Models, modelsBefore) || h.rec.totalWrites() != 0 {
		t.Fatal("unknown model upserted model catalog or wrote config")
	}

	// __other__ custom typed model flow also refuses unknown model without touching draft.
	h.sr.onSel("model", true)
	h.sr.onSel("__other__", true)
	if h.sr.title != "Select provider:" {
		t.Fatalf("expected Select provider after __other__, got %q", h.sr.title)
	}
	h.sr.onSel("p2", true)
	if h.ir.prompt != "Model string:" {
		t.Fatalf("expected Model string input for custom model, got %q", h.ir.prompt)
	}
	drainFlashes(t, h.ctx)
	h.ir.onSub("custom-unconfigured-wire", true)
	if !flashesContain(drainFlashes(t, h.ctx), "not configured") {
		t.Fatal("custom unknown model did not explain missing catalog configuration")
	}
	if got := findSelectorOption(h.sr.options, "model").Description; got != "p1/m1" {
		t.Errorf("custom unknown model altered draft binding to %q", got)
	}
	if !reflect.DeepEqual(cfg.Models, modelsBefore) {
		t.Fatal("custom model path silently added model to cfg.Models")
	}
}

func openAddDropdownForCustomName(t *testing.T, h *templateMenuHarness, bad string) {
	t.Helper()
	h.sr.onSel("__add__", true)
	if h.sr.title != "Add role (review):" {
		t.Fatalf("expected known-role dropdown, got %q", h.sr.title)
	}
	h.sr.onSel(rolePromptValueCustom, true)
	h.ir.onSub(bad, true)
}

func assertRoleAddCancelAtomicity(t *testing.T) {
	t.Helper()
	cfg := templateCatalogFixture()
	h := newTemplateMenuHarness(t, cfg)
	h.openConfigTemplatesPath(t)
	h.sr.onSel("review", true)
	h.sr.onSel(orchTplActionEdit, true)
	h.sr.onSel("roles", true)
	origRoles := len(h.sr.options)

	// Cancel at known-role dropdown.
	h.sr.onSel("__add__", true)
	h.sr.onSel("", false)
	assertHubWithoutRole(t, h, "temp-role", origRoles)

	// Cancel at custom role name input.
	h.sr.onSel("__add__", true)
	h.sr.onSel(rolePromptValueCustom, true)
	h.ir.onSub("", false)
	assertHubWithoutRole(t, h, "temp-role", origRoles)

	// Invalid and duplicate custom role names rejected without adding partial role.
	for _, bad := range []string{"", " leading", "trailing ", "has space", "a:b", "worker"} {
		openAddDropdownForCustomName(t, h, bad)
		assertHubWithoutRole(t, h, "temp-role", origRoles)
	}

	// Cancel at model picker.
	openAddDropdownForCustomName(t, h, "temp-role")
	h.sr.onSel("", false)
	assertHubWithoutRole(t, h, "temp-role", origRoles)

	// Unknown model at model picker.
	openAddDropdownForCustomName(t, h, "temp-role")
	h.sr.onSel("nonexistent-model", true)
	assertHubWithoutRole(t, h, "temp-role", origRoles)

	// Cancel at thinking picker AFTER picking a valid model: still no partial role.
	openAddDropdownForCustomName(t, h, "temp-role")
	h.sr.onSel("m2", true)
	if h.sr.title != "Role thinking level (temp-role):" {
		t.Fatalf("expected thinking picker, got %q", h.sr.title)
	}
	h.sr.onSel("", false)
	assertHubWithoutRole(t, h, "temp-role", origRoles)

	// Cancel at prompt preset step AFTER valid model + thinking: still no partial role.
	openAddDropdownForCustomName(t, h, "temp-role")
	h.sr.onSel("m2", true)
	h.sr.onSel("medium", true)
	if h.sr.title != "Role prompt (temp-role):" {
		t.Fatalf("expected role prompt preset selector after thinking, got %q", h.sr.title)
	}
	h.sr.onSel("", false)
	assertHubWithoutRole(t, h, "temp-role", origRoles)

	// Cancel inside Custom prompt input also adds nothing.
	openAddDropdownForCustomName(t, h, "temp-role")
	h.sr.onSel("m2", true)
	h.sr.onSel("medium", true)
	h.sr.onSel(rolePromptValueCustom, true)
	h.ir.onSub("should not be saved", false)
	assertHubWithoutRole(t, h, "temp-role", origRoles)

	// Complete add returns to roles list (already on roles list -> stays on list).
	driveAddRole(t, h, "temp-role", "m2", "medium")
	if findSelectorOption(h.sr.options, "role:temp-role") == nil {
		t.Fatal("completed role add missing from roles list")
	}
	if cfg.Orchestrator.Templates["review"].Roles["temp-role"].Model != "" {
		t.Fatal("uncommitted role leaked into live template map")
	}
	if h.rec.totalWrites() != 0 {
		t.Fatal("draft role operations wrote to config")
	}
}

func TestConfigMenu_AtomicModelAndThinkingSelectionRules(t *testing.T) {
	t.Run("thinking vocabulary matches AllThinkingLevels and inherit clears", func(t *testing.T) {
		assertThinkingVocabularyAndDraftIsolation(t)
	})
	t.Run("unknown model rejected via direct emit and __other__ custom input without catalog upsert", func(t *testing.T) {
		assertUnknownModelRejectedWithoutUpsert(t)
	})
	t.Run("cancel at name, model, thinking, or prompt never leaves partial role in draft", func(t *testing.T) {
		assertRoleAddCancelAtomicity(t)
	})
}

func assertHubWithoutRole(t *testing.T, h *templateMenuHarness, roleName string, wantLen int) {
	t.Helper()
	if !strings.HasPrefix(h.sr.title, "Template roles (") {
		t.Fatalf("expected template roles list after cancelled/invalid add step, got %q (prompt %q)", h.sr.title, h.ir.prompt)
	}
	if findSelectorOption(h.sr.options, "role:"+roleName) != nil {
		t.Fatalf("partial role %q leaked into draft roles list", roleName)
	}
	if len(h.sr.options) != wantLen {
		t.Fatalf("roles list option count changed from %d to %d after cancelled add", wantLen, len(h.sr.options))
	}
}

func TestConfigMenu_CancellationCausesZeroWritesEverywhere(t *testing.T) {
	steps := []struct {
		name string
		run  func(h *templateMenuHarness)
	}{
		{"escape template list", func(h *templateMenuHarness) { h.sr.onSel("", false) }},
		{"escape detail", func(h *templateMenuHarness) {
			h.sr.onSel("review", true)
			h.sr.onSel("", false)
		}},
		{"cancel delete confirm with no", func(h *templateMenuHarness) {
			h.sr.onSel("review", true)
			h.sr.onSel(orchTplActionDelete, true)
			if h.sr.current != "no" {
				t.Errorf("delete confirm default current = %q, want no", h.sr.current)
			}
			h.sr.onSel("no", true)
		}},
		{"cancel delete confirm with escape", func(h *templateMenuHarness) {
			h.sr.onSel("review", true)
			h.sr.onSel(orchTplActionDelete, true)
			h.sr.onSel("", false)
		}},
		{"escape default template picker", func(h *templateMenuHarness) {
			h.sr.onSel(orchTplActionDefault, true)
			h.sr.onSel("", false)
		}},
		{"cancel edit hub after draft changes", func(h *templateMenuHarness) {
			h.sr.onSel("review", true)
			h.sr.onSel(orchTplActionEdit, true)
			h.sr.onSel("roles", true)
			h.sr.onSel("role:worker", true)
			h.sr.onSel("thinking", true)
			h.sr.onSel("off", true)
			h.sr.onSel("back", true)
			h.sr.onSel(":done", true)
			h.sr.onSel("__cancel__", true)
		}},
		{"escape edit hub after draft changes", func(h *templateMenuHarness) {
			h.sr.onSel("review", true)
			h.sr.onSel(orchTplActionEdit, true)
			h.sr.onSel("topology", true)
			h.sr.onSel("fanout", true)
			h.sr.onSel("", false)
		}},
		{"escape topology picker inside hub", func(h *templateMenuHarness) {
			h.sr.onSel("review", true)
			h.sr.onSel(orchTplActionEdit, true)
			h.sr.onSel("topology", true)
			h.sr.onSel("", false)
			h.sr.onSel("", false)
		}},
		{"escape default mode picker inside hub", func(h *templateMenuHarness) {
			h.sr.onSel("review", true)
			h.sr.onSel(orchTplActionEdit, true)
			h.sr.onSel("__default__", true)
			h.sr.onSel("", false)
			h.sr.onSel("", false)
		}},
		{"cancel role sub prompts", func(h *templateMenuHarness) {
			h.sr.onSel("review", true)
			h.sr.onSel(orchTplActionEdit, true)
			h.sr.onSel("roles", true)
			h.sr.onSel("role:worker", true)
			for _, field := range []string{"prompt", "tools", "context_window", "max_tokens"} {
				h.sr.onSel(field, true)
				if field == "prompt" {
					h.sr.onSel("", false) // cancel prompt preset selector discards
					continue
				}
				h.ir.onSub("999", false) // ok=false must discard input
			}
			h.sr.onSel("thinking", true)
			h.sr.onSel(inheritClearValue, true) // draft thinking now ""
			h.sr.onSel("back", true)
			h.sr.onSel(":done", true)
			h.sr.onSel("", false) // escape hub -> discard all draft changes
		}},
		{"cancel new template create flow after draft built", func(h *templateMenuHarness) {
			h.sr.onSel(orchTplActionNew, true)
			h.ir.onSub("should-never-exist", true)
			h.sr.onSel(":done", true)
			h.sr.onSel("hub", true)
			driveAddRole(t, h, "worker", "m2", "high")
			h.sr.onSel("__cancel__", true)
		}},
		{"cancel new template at id prompt", func(h *templateMenuHarness) {
			h.sr.onSel(orchTplActionNew, true)
			h.ir.onSub("", false)
		}},
		{"escape create roles list before topology", func(h *templateMenuHarness) {
			h.sr.onSel(orchTplActionNew, true)
			h.ir.onSub("never-roles", true)
			addRoleOnCurrentRoleList(t, h.sr, h.ir, "executor", "m2", "low")
			h.sr.onSel("", false)
		}},
		{"cancel new template at topology prompt", func(h *templateMenuHarness) {
			h.sr.onSel(orchTplActionNew, true)
			h.ir.onSub("temp-id", true)
			h.sr.onSel(":done", true)
			h.sr.onSel("", false)
		}},
	}

	for _, tc := range steps {
		t.Run(tc.name, func(t *testing.T) {
			cfg := templateCatalogFixture()
			before := cfg.DeepCopy()
			rec := &templateWriteRecorder{}
			h := newTemplateMenuHarnessWithSaver(t, cfg, rec)
			h.openConfigTemplatesPath(t)
			beforeAfterPath := cfg.DeepCopy()

			tc.run(h)

			if rec.totalWrites() != 0 {
				t.Errorf("cancellation flow performed %d writer calls, want 0 (paths=%v deletes=%v)",
					rec.totalWrites(), rec.homeFieldPaths, rec.deleteHomePaths)
			}
			if !reflect.DeepEqual(cfg, beforeAfterPath) || !reflect.DeepEqual(cfg, before) {
				t.Error("cancellation flow mutated live config")
			}
		})
	}
}

func TestConfigMenu_DefaultSetClearAndDeleteConfirmationFlows(t *testing.T) {
	cfg := templateCatalogFixture()
	h := newTemplateMenuHarness(t, cfg)
	h.openConfigTemplatesPath(t)

	driveDefaultPickerSetZeta(t, h)
	driveDetailClearZetaDefault(t, h)
	driveZetaDeleteConfirmAndHistoryBack(t, h)
}

func driveDefaultPickerSetZeta(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	// Set default via list Default template row.
	h.sr.onSel(orchTplActionDefault, true)
	if h.sr.title != "Default template:" {
		t.Fatalf("default picker title = %q", h.sr.title)
	}
	if got := selectorValues(h.sr.options); !reflect.DeepEqual(got, []string{"alpha", "default", "review", "zeta", ":customized", orchTplClearDefault}) {
		t.Fatalf("default picker options = %v", got)
	}
	h.sr.onSel("zeta", true)
	if h.cfg.Orchestrator.DefaultTemplate != "zeta" || h.rec.totalWrites() != 1 {
		t.Fatalf("set default failed: default=%q writes=%d", h.cfg.Orchestrator.DefaultTemplate, h.rec.totalWrites())
	}
	zetaIt := findSelectorOption(h.sr.options, "zeta")
	if h.sr.title != "Orchestrator templates:" || zetaIt == nil || !strings.Contains(zetaIt.Label, "default") {
		t.Errorf("template list not refreshed with new default: %+v", h.sr.options)
	}
}

func driveDetailClearZetaDefault(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	// Clear default via detail button.
	h.sr.onSel("zeta", true)
	defRow := findSelectorOption(h.sr.options, orchTplActionDefault)
	if defRow == nil || defRow.Label != "Clear default template" {
		t.Fatalf("detail default action label wrong: %+v", defRow)
	}
	h.sr.onSel(orchTplActionDefault, true)
	if h.cfg.Orchestrator.DefaultTemplate != "" || h.rec.totalWrites() != 2 {
		t.Fatalf("clear default failed: default=%q writes=%d", h.cfg.Orchestrator.DefaultTemplate, h.rec.totalWrites())
	}
	afterIt := findSelectorOption(h.sr.options, orchTplActionDefault)
	if afterIt == nil || afterIt.Label != "Set as default template" {
		t.Error("detail label did not update after clearing default")
	}
}

func driveZetaDeleteConfirmAndHistoryBack(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	// Delete confirmation cancel -> yes deletes and lands on list.
	h.sr.onSel(orchTplActionDelete, true)
	h.sr.onSel("no", true)
	if h.sr.title != "Template zeta:" || h.rec.totalWrites() != 2 {
		t.Fatal("declining delete navigated away or wrote")
	}
	h.sr.onSel(orchTplActionDelete, true)
	h.sr.onSel("yes", true)
	if h.sr.title != "Orchestrator templates:" {
		t.Fatalf("after delete expected template list, got %q", h.sr.title)
	}
	if h.rec.totalWrites() != 3 {
		t.Errorf("delete write count = %d, want 3 total", h.rec.totalWrites())
	}
	if findSelectorOption(h.sr.options, "zeta") != nil {
		t.Error("deleted template still listed")
	}

	// Escape on list after delete must NOT reopen deleted detail page.
	h.sr.onSel("", false)
	if h.sr.title != "Orchestrator settings:" {
		t.Errorf("history after delete landed on unexpected page: %q", h.sr.title)
	}
}

func TestConfigMenu_FailedSaveLeavesPriorStateAndAllowsRetry(t *testing.T) {
	cfg := templateCatalogFixture()
	before := cfg.DeepCopy()
	rec := &templateWriteRecorder{saveErr: errors.New("permission denied")}
	h := newTemplateMenuHarnessWithSaver(t, cfg, rec)
	h.openConfigTemplatesPath(t)
	h.sr.onSel("review", true)
	h.sr.onSel(orchTplActionEdit, true)
	h.sr.onSel("roles", true)
	h.sr.onSel("role:worker", true)
	h.sr.onSel("thinking", true)
	h.sr.onSel("off", true)
	h.sr.onSel("back", true)
	h.sr.onSel(":done", true)

	drainFlashes(t, h.ctx)
	h.sr.onSel("__save__", true)
	flashes := drainFlashes(t, h.ctx)
	if !flashesContain(flashes, "Cannot save template") || !flashesContain(flashes, "permission denied") {
		t.Errorf("expected save error flash, got %v", flashes)
	}
	if h.sr.title != "Edit template review:" {
		t.Fatalf("failed save navigated away from editor hub: %q", h.sr.title)
	}
	if !reflect.DeepEqual(cfg.Orchestrator, before.Orchestrator) {
		t.Fatal("failed save changed live orchestrator config")
	}
	// Draft preserved on failed save so user can retry: worker thinking still off in draft roles list.
	h.sr.onSel("roles", true)
	if opt := findSelectorOption(h.sr.options, "role:worker"); opt == nil || !strings.Contains(opt.Description, "off") {
		t.Errorf("draft edits lost after failed save: %+v", opt)
	}
	h.sr.onSel(":done", true)

	// Retry succeeds once writer recovers.
	rec.saveErr = nil
	h.sr.onSel("__save__", true)
	if cfg.Orchestrator.Templates["review"].Roles["worker"].ThinkingLevel != "off" {
		t.Fatal("retry save did not apply preserved draft")
	}
	if rec.totalWrites() != 2 {
		t.Errorf("writer calls = %d, want 2 (1 failed + 1 success)", rec.totalWrites())
	}

	// Delete failure also preserves live template.
	rec.saveErr = errors.New("disk offline")
	beforeDel := cfg.DeepCopy()
	h.menu.openOrchestratorTemplateDetail("alpha")
	h.sr.onSel(orchTplActionDelete, true)
	h.sr.onSel("yes", true)
	if !reflect.DeepEqual(cfg.Orchestrator, beforeDel.Orchestrator) {
		t.Error("failed delete mutated live config")
	}
}

func newTemplateCRUDRealEnv(t *testing.T) (*config.Config, string, string, *config.CascadeLoader) {
	t.Helper()
	seed := templateCatalogFixture()
	homeDir := t.TempDir()
	projectDir := t.TempDir()
	testenv.Home(t, homeDir)
	t.Setenv("USERPROFILE", homeDir)
	homePath := filepath.Join(homeDir, ".goa", "config.yaml")

	payload := map[string]any{
		"theme":            "dark",
		"custom_unrelated": map[string]any{"keep": "yes"},
		"providers":        seed.Providers,
		"models":           seed.Models,
		"orchestrator":     seed.Orchestrator,
	}
	data, err := yaml.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	writeTestConfig(t, homePath, "# unrelated-header-comment\n"+string(data))

	loader := config.NewCascadeLoader(projectDir, "", nil)
	loaded, err := loader.Load()
	if err != nil {
		t.Fatalf("initial Load: %v", err)
	}
	loaded.ActiveModel = "session-m" // match fixture expectation explicitly
	return loaded, homePath, projectDir, loader
}

func TestTemplateCRUDPersistsYAMLAndHonorsHigherLayerOverrides(t *testing.T) {
	t.Run("create update default delete preserve unrelated YAML and round trip", runTemplateCRUDRoundTripCase)
	t.Run("project layer default_template override is reported honestly", runProjectDefaultOverrideReportedCase)
	t.Run("deleting project-defined template reports override and keeps effective entry", runDeleteProjectTemplateOverrideCase)
}

func driveYAMLTemplateCreateAndEdit(t *testing.T, h *templateMenuHarness) {
	h.sr.onSel(orchTplActionNew, true)
	h.ir.onSub("yaml-tmpl", true)
	h.sr.onSel(":done", true)
	h.sr.onSel("hub", true)
	driveAddRole(t, h, "worker", "m2", "high")
	h.sr.onSel("__save__", true)

	// Update it via detail edit.
	h.sr.onSel("yaml-tmpl", true)
	h.sr.onSel(orchTplActionEdit, true)
	h.sr.onSel("roles", true)
	h.sr.onSel("role:worker", true)
	h.sr.onSel("prompt", true)
	h.sr.onSel(rolePromptValueCustom, true)
	h.ir.onSub("persisted prompt text", true)
	h.sr.onSel("back", true)
	h.sr.onSel(":done", true)
	h.sr.onSel("__save__", true)
}

func assertYAMLPreservedAfterEdit(t *testing.T, homePath string) {
	t.Helper()
	rawAfterEdit, err := os.ReadFile(homePath)
	if err != nil {
		t.Fatal(err)
	}
	homeText := string(rawAfterEdit)
	for _, want := range []string{"unrelated-header-comment", "theme: dark", "custom_unrelated", "keep: \"yes\"", "yaml-tmpl", "persisted prompt text"} {
		if !strings.Contains(homeText, want) {
			t.Errorf("home YAML missing %q after CRUD:\n%s", want, homeText)
		}
	}
}

func assertYAMLTemplatePersistedAfterReload(t *testing.T, ctx core.Context, loader *config.CascadeLoader) {
	t.Helper()
	if _, err := setDefaultOrchestratorTemplateByID(ctx, "yaml-tmpl"); err != nil {
		t.Fatalf("set default: %v", err)
	}
	reloaded, err := loader.Load()
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.Orchestrator.DefaultTemplate != "yaml-tmpl" ||
		reloaded.Orchestrator.Templates["yaml-tmpl"].Roles["worker"].Prompt != "persisted prompt text" {
		t.Fatalf("reloaded config missing persisted changes: default=%q roles=%+v",
			reloaded.Orchestrator.DefaultTemplate, reloaded.Orchestrator.Templates["yaml-tmpl"].Roles)
	}
}

func assertYAMLTemplateDeletedAndClean(t *testing.T, ctx core.Context, loader *config.CascadeLoader, homePath string) {
	t.Helper()
	if _, err := deleteOrchestratorTemplateByID(ctx, "yaml-tmpl"); err != nil {
		t.Fatalf("delete default: %v", err)
	}
	rawAfterDel, err := os.ReadFile(homePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawAfterDel), "default_template:") {
		t.Errorf("default_template key not removed from home YAML on delete:\n%s", rawAfterDel)
	}
	if !strings.Contains(string(rawAfterDel), "custom_unrelated") || !strings.Contains(string(rawAfterDel), "unrelated-header-comment") {
		t.Errorf("unrelated YAML not preserved after delete:\n%s", rawAfterDel)
	}
	reloaded2, err := loader.Load()
	if err != nil {
		t.Fatalf("reload after delete: %v", err)
	}
	if _, ok := reloaded2.Orchestrator.Templates["yaml-tmpl"]; ok || reloaded2.Orchestrator.DefaultTemplate != "" {
		t.Errorf("reloaded config still has deleted template or default: %+v", reloaded2.Orchestrator)
	}
}

func runTemplateCRUDRoundTripCase(t *testing.T) {
	cfg, homePath, _, loader := newTemplateCRUDRealEnv(t)
	h := newTemplateMenuHarnessWithSaver(t, cfg, loader)
	h.openConfigTemplatesPath(t)

	driveYAMLTemplateCreateAndEdit(t, h)
	assertYAMLPreservedAfterEdit(t, homePath)
	assertYAMLTemplatePersistedAfterReload(t, *h.ctx, loader)
	assertYAMLTemplateDeletedAndClean(t, *h.ctx, loader, homePath)
}

func runProjectDefaultOverrideReportedCase(t *testing.T) {
	_, _, projectDir, loader := newTemplateCRUDRealEnv(t)
	writeTestConfig(t, filepath.Join(projectDir, ".goa", "config.yaml"), "orchestrator:\n  default_template: alpha\n")
	loaded, err := loader.Load()
	if err != nil {
		t.Fatalf("Load with project override: %v", err)
	}
	if loaded.Orchestrator.DefaultTemplate != "alpha" {
		t.Fatalf("expected project default alpha, got %q", loaded.Orchestrator.DefaultTemplate)
	}

	h := newTemplateMenuHarnessWithSaver(t, loaded, loader)
	overridden, err := setDefaultOrchestratorTemplateByID(*h.ctx, "review")
	if err != nil {
		t.Fatalf("set default to home: %v", err)
	}
	if !overridden {
		t.Fatal("expected overridden=true when project default_template still wins")
	}
	if loaded.Orchestrator.DefaultTemplate != "alpha" {
		t.Errorf("effective DefaultTemplate falsely reported as %q, want project override alpha", loaded.Orchestrator.DefaultTemplate)
	}

	// Through UI: warning flash mentions higher-precedence layer.
	drainFlashes(t, h.ctx)
	h.menu.openOrchestratorDefaultTemplate()
	h.sr.onSel("review", true)
	flashes := drainFlashes(t, h.ctx)
	if !flashesContain(flashes, "higher-precedence") {
		t.Errorf("override warning flash missing: %v", flashes)
	}
}

func runDeleteProjectTemplateOverrideCase(t *testing.T) {
	_, _, projectDir, loader := newTemplateCRUDRealEnv(t)
	tmplYAML := "orchestrator:\n  templates:\n    alpha:\n      topology: fanout\n      roles:\n        worker:\n          provider: p1\n          model: m1\n"
	writeTestConfig(t, filepath.Join(projectDir, ".goa", "config.yaml"), tmplYAML)
	loaded, err := loader.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, ok := loaded.Orchestrator.Templates["alpha"]; !ok {
		t.Fatal("expected project alpha in merged templates")
	}

	overridden, err := deleteOrchestratorTemplateByID(core.Context{Config: loaded, ConfigSaver: loader}, "alpha")
	if err != nil {
		t.Fatalf("delete alpha: %v", err)
	}
	if !overridden {
		t.Fatal("expected overridden=true when project still provides deleted template")
	}
	if _, ok := loaded.Orchestrator.Templates["alpha"]; !ok {
		t.Error("effective in-memory catalog falsely dropped project-provided template")
	}
}

func TestTemplateDeleteDoesNotAlterExistingRunBindings(t *testing.T) {
	cfg := templateCatalogFixture()
	b := &fakeBuilder{}
	c := &OrchestrateCommand{Builder: b, Active: orchestrator.NewActiveRuntime(), RootDir: t.TempDir()}
	// Build run directly from template resolution.
	res, err := resolveTemplateOrchestrateConfig(cfg, "review", "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := b.NewRuntime(res.Config, c.RootDir)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	t.Cleanup(func() { rt.Cancel() })
	runRolesSnapshot := b.cfg.Roles

	// Delete template via shared persistence path.
	rec := &templateWriteRecorder{}
	if _, err := deleteOrchestratorTemplateByID(core.Context{Config: cfg, ConfigSaver: rec}, "review"); err != nil {
		t.Fatal(err)
	}
	if _, exists := cfg.Orchestrator.Templates["review"]; exists {
		t.Fatal("template not deleted")
	}
	if !reflect.DeepEqual(b.cfg.Roles, runRolesSnapshot) || b.cfg.Roles["worker"].Model != "m2" {
		t.Error("deleting template altered an existing run's resolved bindings")
	}
	// New selection of deleted template now fails explicitly.
	if _, err := resolveTemplateOrchestrateConfig(cfg, "review", ""); err == nil {
		t.Error("expected unknown template error after deletion")
	}
}
