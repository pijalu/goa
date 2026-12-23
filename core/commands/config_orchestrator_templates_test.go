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
)

func TestConfigMenu_OrchestratorTemplatesNavigationAndSortedList(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	h := newTemplateMenuHarness(t, cfg)

	h.openConfigTemplatesPath(t)

	gotVals := selectorValues(h.sr.options)
	wantPrefix := []string{"alpha", "default", "review", "zeta", orchTplActionNew, orchTplActionDefault}
	if !reflect.DeepEqual(gotVals, wantPrefix) {
		t.Fatalf("template list values = %v, want %v", gotVals, wantPrefix)
	}
	for _, it := range h.sr.options {
		if !it.PreserveOrder {
			t.Errorf("item %q should set PreserveOrder so sorted order survives", it.Value)
		}
	}
	if !strings.Contains(findSelectorOption(h.sr.options, "review").Label, "default") {
		t.Error("default template not marked in /config template list")
	}

	// Escape on list goes back to Orchestrator settings (not closing /config).
	h.sr.onSel("", false)
	if h.sr.title != "Orchestrator settings:" {
		t.Fatalf("Escape from templates list should return to Orchestrator settings, got %q", h.sr.title)
	}
}

func TestConfigMenu_TemplateDetailShowsRolesAndFullDetails(t *testing.T) {
	cfg := templateCatalogFixture()
	h := newTemplateMenuHarness(t, cfg)
	h.openConfigTemplatesPath(t)

	h.sr.onSel("review", true)
	if h.sr.title != "Template review:" {
		t.Fatalf("detail title = %q", h.sr.title)
	}
	wantVals := []string{orchTplActionEdit, orchTplActionDefault, orchTplActionDelete, ":topology", ":entry_role", ":role:orchestrator", ":role:worker"}
	if got := selectorValues(h.sr.options); !reflect.DeepEqual(got, wantVals) {
		t.Fatalf("detail options = %v, want %v", got, wantVals)
	}
	workerOpt := findSelectorOption(h.sr.options, ":role:worker")
	if !strings.Contains(workerOpt.Description, "p2/m2") || !strings.Contains(workerOpt.Description, "high") {
		t.Errorf("role row missing model/thinking summary: %+v", workerOpt)
	}

	drainFlashes(t, h.ctx)
	h.sr.onSel(":role:worker", true)
	flashes := drainFlashes(t, h.ctx)
	if !flashesContain(flashes, "p2") || !flashesContain(flashes, "m2") || !flashesContain(flashes, "implement") {
		t.Errorf("role detail flash missing complete role fields: %v", flashes)
	}
	if h.sr.title != "Template review:" {
		t.Errorf("selecting role info row left detail page: %q", h.sr.title)
	}
	if h.rec.totalWrites() != 0 {
		t.Error("viewing role details caused a write")
	}

	// Unknown template ID on detail falls back to list without panicking.
	h.menu.openOrchestratorTemplateDetail("does-not-exist")
	if h.sr.title != "Orchestrator templates:" {
		t.Errorf("missing template detail should reopen list, got %q", h.sr.title)
	}
}

// driveAddRole adds a role to an open editor hub via scripted prompts.
func driveAddRole(t *testing.T, h *templateMenuHarness, name, modelID, thinking string) {
	t.Helper()
	h.sr.onSel("__add_role__", true)
	if h.ir.prompt != "Role name:" {
		t.Fatalf("expected Role name prompt, got %q (last sel %q)", h.ir.prompt, h.sr.title)
	}
	h.ir.onSub(name, true)
	if !strings.HasPrefix(h.sr.title, "Role model (") {
		t.Fatalf("expected model picker after role name, got %q", h.sr.title)
	}
	h.sr.onSel(modelID, true)
	if !strings.HasPrefix(h.sr.title, "Role thinking level (") {
		t.Fatalf("expected thinking picker after model, got %q", h.sr.title)
	}
	h.sr.onSel(thinking, true)
	if h.sr.title != "Role prompt ("+name+"):" {
		t.Fatalf("expected role prompt preset selector after thinking, got %q", h.sr.title)
	}
	if k := defaultPresetKeyForRole(name); k != "" {
		h.sr.onSel(k, true)
	} else {
		h.sr.onSel(rolePromptValueCustom, true)
		h.ir.onSub("Prompt for "+name, true)
	}
	if !strings.Contains(h.sr.title, "template ") {
		t.Fatalf("expected return to template hub after prompt submit, got %q", h.sr.title)
	}
}

func TestConfigMenu_CreateTemplateViaSharedEditorDraftThenSave(t *testing.T) {
	cfg := templateCatalogFixture()
	h := newTemplateMenuHarness(t, cfg)
	beforeLegacyRoles := h.cfg.Orchestrator.Roles["legacy-coder"].Model
	h.openConfigTemplatesPath(t)

	h.sr.onSel(orchTplActionNew, true)
	if h.ir.prompt != "Template ID:" {
		t.Fatalf("expected Template ID prompt, got %q", h.ir.prompt)
	}
	// Surrounding whitespace trimmed; case preserved.
	h.ir.onSub("  Beta-New  ", true)
	if h.sr.title != "Template topology:" {
		t.Fatalf("expected topology picker after valid ID, got %q (prompt %q)", h.sr.title, h.ir.prompt)
	}
	h.sr.onSel(config.OrchestratorTopologyHub, true)
	if h.sr.title != "New template Beta-New:" {
		t.Fatalf("expected new template hub, got %q", h.sr.title)
	}

	driveAddRole(t, h, "orchestrator", "m1", "xhigh")
	driveAddRole(t, h, "worker", "m2", "high")

	// Nothing persisted to ctx.Config before explicit Save.
	if _, exists := h.cfg.Orchestrator.Templates["Beta-New"]; exists {
		t.Fatal("template leaked into live config before Save")
	}
	if h.rec.totalWrites() != 0 {
		t.Fatalf("writes before Save = %d, want 0", h.rec.totalWrites())
	}

	// Edit optional role prompt, tools, limits in draft.
	h.sr.onSel("role:worker", true)
	h.sr.onSel("prompt", true)
	h.sr.onSel(rolePromptValueCustom, true)
	h.ir.onSub("Implement the feature cleanly", true)
	h.sr.onSel("tools", true)
	h.ir.onSub("read, edit, bash", true)
	h.sr.onSel("context_window", true)
	h.ir.onSub("64000", true)
	h.sr.onSel("max_tokens", true)
	h.ir.onSub("4096", true)

	// Invalid negative integer flashes and leaves draft value unchanged.
	h.sr.onSel("context_window", true)
	h.ir.onSub("-10", true)
	drainFlashes(t, h.ctx)
	if got := findSelectorOption(h.sr.options, "context_window").Description; got != "64000" {
		t.Errorf("invalid negative input changed context_window to %q", got)
	}
	if h.rec.totalWrites() != 0 {
		t.Fatal("draft field edits wrote to config")
	}

	// Back to hub, set as default on save, then Save.
	h.sr.onSel("back", true)
	h.sr.onSel("__default__", true)
	h.sr.onSel("set", true)
	h.sr.onSel("__save__", true)

	if h.sr.title != "Orchestrator templates:" {
		t.Fatalf("after create Save expected template list, got %q", h.sr.title)
	}
	if h.rec.totalWrites() != 1 {
		t.Fatalf("Save performed %d writes, want 1", h.rec.totalWrites())
	}
	created, ok := h.cfg.Orchestrator.Templates["Beta-New"]
	if !ok {
		t.Fatal("Beta-New missing from live config after Save")
	}
	if created.Topology != config.OrchestratorTopologyHub {
		t.Errorf("created topology = %q, want hub", created.Topology)
	}
	w := created.Roles["worker"]
	if w.Model != "m2" || w.Provider != "p2" || w.ThinkingLevel != "high" ||
		w.Prompt != "Implement the feature cleanly" || !reflect.DeepEqual(w.AllowedTools, []string{"read", "edit", "bash"}) ||
		w.ContextWindow != 64000 || w.MaxTokens != 4096 {
		t.Errorf("created worker role mismatch: %+v", w)
	}
	if h.cfg.Orchestrator.DefaultTemplate != "Beta-New" {
		t.Errorf("created default_template = %q, want Beta-New", h.cfg.Orchestrator.DefaultTemplate)
	}
	if h.cfg.ActiveModel != "session-m" || h.cfg.Orchestrator.Roles["legacy-coder"].Model != beforeLegacyRoles {
		t.Error("create mutated active model or legacy roles")
	}
	// Lexicographic (byte-wise, case-sensitive) order puts "Beta-New" before "alpha".
	idVals := selectorValues(h.sr.options[:5])
	if !sort.StringsAreSorted(idVals) || !reflect.DeepEqual(idVals, []string{"Beta-New", "alpha", "default", "review", "zeta"}) {
		t.Errorf("refreshed list not lexicographically sorted: %v", idVals)
	}
}

func TestConfigMenu_EditTemplateIsolationCancelSaveAndImmutableID(t *testing.T) {
	cfg := templateCatalogFixture()
	h := newTemplateMenuHarness(t, cfg)
	h.openConfigTemplatesPath(t)
	h.sr.onSel("review", true)

	beforeTmpl := cfg.Orchestrator.Templates["review"].Clone()

	// Run two passes: first cancel, then save.
	h.sr.onSel(orchTplActionEdit, true)
	if h.sr.title != "Edit template review:" {
		t.Fatalf("edit hub title = %q", h.sr.title)
	}
	// No template ID rename option: IDs are immutable in editor.
	for _, it := range h.sr.options {
		if strings.Contains(strings.ToLower(it.Label), "rename") || it.Value == "id" {
			t.Errorf("editor exposes ID rename field: %+v", it)
		}
	}

	// Edit topology, role model (cross-provider!), thinking, prompt; remove role cancel/confirm.
	h.sr.onSel("topology", true)
	h.sr.onSel(config.OrchestratorTopologyPipeline, true)

	h.sr.onSel("role:orchestrator", true)
	// Role editor offers one combined model+provider row, never separate free-text provider.
	if findSelectorOption(h.sr.options, "provider") != nil {
		t.Fatal("role editor has standalone free-text provider row")
	}
	h.sr.onSel("model", true)
	if findSelectorOption(h.sr.options, "m2") == nil || findSelectorOption(h.sr.options, "__other__") == nil {
		t.Fatalf("model picker did not come from selectModelPageFull: %v", selectorValues(h.sr.options))
	}
	h.sr.onSel("m2", true) // m2 belongs to p2 (was p1)
	if h.sr.title != "Role orchestrator:" {
		t.Fatalf("after model pick expected role editor, got %q", h.sr.title)
	}
	if got := findSelectorOption(h.sr.options, "model").Description; got != "p2/m2" {
		t.Errorf("model+provider not updated atomically: %q", got)
	}
	h.sr.onSel("prompt", true)
	h.sr.onSel(rolePromptValueCustom, true)
	h.ir.onSub("Review thoroughly", true)
	h.sr.onSel("back", true)

	// Live config untouched before Save.
	if !reflect.DeepEqual(cfg.Orchestrator.Templates["review"], beforeTmpl) {
		t.Fatal("live template mutated before Save")
	}
	h.sr.onSel("__cancel__", true)
	if h.sr.title != "Template review:" {
		t.Fatalf("cancel hub should return to detail page, got %q", h.sr.title)
	}
	if !reflect.DeepEqual(cfg.Orchestrator.Templates["review"], beforeTmpl) || h.rec.totalWrites() != 0 {
		t.Fatal("cancelled edit mutated live template or wrote config")
	}

	// Second pass: remove worker with confirm no, then save real changes.
	h.sr.onSel(orchTplActionEdit, true)
	h.sr.onSel("role:worker", true)
	h.sr.onSel("remove", true)
	h.sr.onSel("no", true)
	if findSelectorOption(h.sr.options, "thinking") == nil {
		t.Fatal("declining remove confirm did not return to role editor")
	}
	h.sr.onSel("remove", true)
	h.sr.onSel("yes", true)
	if h.sr.title != "Edit template review:" || findSelectorOption(h.sr.options, "role:worker") != nil {
		t.Fatalf("confirmed remove did not drop draft role and return to hub: %q", h.sr.title)
	}
	// Live still untouched.
	if !reflect.DeepEqual(cfg.Orchestrator.Templates["review"], beforeTmpl) {
		t.Fatal("draft role removal touched live template before Save")
	}
	h.sr.onSel("role:orchestrator", true)
	h.sr.onSel("model", true)
	h.sr.onSel("m2", true)
	h.sr.onSel("thinking", true)
	h.sr.onSel("low", true)
	h.sr.onSel("back", true)
	h.sr.onSel("topology", true)
	h.sr.onSel("fanout", true)

	// fanout with only the orchestrator role is invalid: Save is rejected in place.
	drainFlashes(t, h.ctx)
	h.sr.onSel("__save__", true)
	if !flashesContain(drainFlashes(t, h.ctx), "Cannot save template") {
		t.Fatal("invalid fanout draft save did not flash validation error")
	}
	if h.sr.title != "Edit template review:" || h.rec.totalWrites() != 0 || !reflect.DeepEqual(cfg.Orchestrator.Templates["review"], beforeTmpl) {
		t.Fatalf("rejected save altered live config or left editor: title=%q writes=%d", h.sr.title, h.rec.totalWrites())
	}

	// Repair draft to hub and save successfully.
	h.sr.onSel("topology", true)
	h.sr.onSel("hub", true)
	h.sr.onSel("__save__", true)

	updated := cfg.Orchestrator.Templates["review"]
	if updated.Roles["orchestrator"].Model != "m2" || updated.Roles["orchestrator"].Provider != "p2" ||
		updated.Roles["orchestrator"].ThinkingLevel != "low" || updated.Topology != config.OrchestratorTopologyHub {
		t.Errorf("saved template missing edits: %+v", updated)
	}
	if _, exists := updated.Roles["worker"]; exists {
		t.Error("removed draft role still present after Save")
	}
	if h.rec.totalWrites() != 1 || h.sr.title != "Template review:" {
		t.Errorf("edit save writes=%d title=%q, want 1 write back at detail", h.rec.totalWrites(), h.sr.title)
	}
	if cfg.Orchestrator.Templates["alpha"].Topology != "fanout" {
		t.Error("editing review touched unrelated template alpha")
	}
}
