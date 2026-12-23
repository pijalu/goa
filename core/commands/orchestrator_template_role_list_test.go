// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/tui"
)

func assertAllNonDeletable(t *testing.T, items []tui.SelectorItem) {
	t.Helper()
	for _, it := range items {
		if !it.NonDeletable {
			t.Errorf("row %q must be NonDeletable", it.Value)
		}
	}
}

func assertOptionHasDescPart(t *testing.T, items []tui.SelectorItem, value, part string) {
	t.Helper()
	it := findSelectorOption(items, value)
	if it == nil || !strings.Contains(it.Description, part) {
		t.Fatalf("option %q description missing %q: %+v", value, part, it)
	}
}

func assertOptionValuesEqual(t *testing.T, items []tui.SelectorItem, want []string) {
	t.Helper()
	if got := selectorValues(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("selector values = %v, want %v", got, want)
	}
}

func assertOptionPresent(t *testing.T, options []tui.SelectorItem, values ...string) {
	t.Helper()
	for _, v := range values {
		if findSelectorOption(options, v) == nil {
			t.Fatalf("selector missing expected option %q (got %v)", v, selectorValues(options))
		}
	}
}

func assertOptionAbsent(t *testing.T, options []tui.SelectorItem, value string) {
	t.Helper()
	if findSelectorOption(options, value) != nil {
		t.Fatalf("selector should not contain option %q (got %v)", value, selectorValues(options))
	}
}

func requireSelectorTitle(t *testing.T, h *templateMenuHarness, wantTitle string) {
	t.Helper()
	if h.sr.title != wantTitle {
		t.Fatalf("selector title = %q, want %q (prompt %q)", h.sr.title, wantTitle, h.ir.prompt)
	}
}

func requireSelectorTitleAndCurrent(t *testing.T, h *templateMenuHarness, wantTitle, wantCur string) {
	t.Helper()
	requireSelectorTitle(t, h, wantTitle)
	if h.sr.current != wantCur {
		t.Fatalf("selector %q current = %q, want %q", h.sr.title, h.sr.current, wantCur)
	}
}

func requireCurrentAndAccept(t *testing.T, h *templateMenuHarness, wantCurrent string) {
	t.Helper()
	if h.sr.current != wantCurrent {
		t.Fatalf("picker %q preselection = %q, want %q", h.sr.title, h.sr.current, wantCurrent)
	}
	h.sr.onSel(h.sr.current, true)
}

func startCreateWithID(t *testing.T, h *templateMenuHarness, id string) {
	t.Helper()
	h.openConfigTemplatesPath(t)
	h.sr.onSel(orchTplActionNew, true)
	if h.ir.prompt != "Template ID:" {
		t.Fatalf("first prompt = %q, want Template ID:", h.ir.prompt)
	}
	h.ir.onSub(id, true)
}

func assertCreateRolesListActions(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	addIt := findSelectorOption(h.sr.options, "__add__")
	doneIt := findSelectorOption(h.sr.options, ":done")
	if addIt == nil || addIt.Label != "+ Add role" || !addIt.NonDeletable {
		t.Fatalf("+ Add role row wrong: %+v", addIt)
	}
	if doneIt == nil || doneIt.Label != roleListContinueDone || !doneIt.NonDeletable {
		t.Fatalf("Continue row wrong: %+v", doneIt)
	}
}

func TestF4_CreateFlowRolesFirstThenTopologyThenHub(t *testing.T) {
	h := newTemplateMenuHarness(t, templateCatalogFixture())
	startCreateWithID(t, h, "My orchestrator")
	requireSelectorTitle(t, h, roleListTitle("My orchestrator"))
	assertCreateRolesListActions(t, h)

	// Done/Continue on create roles list -> Topology -> Hub.
	h.sr.onSel(":done", true)
	requireSelectorTitle(t, h, "Template topology:")
	h.sr.onSel("fanout", true)
	assertEmptyDraftHub(t, h)
	assertHubRolesRowRoundTripAndCancel(t, h, "My orchestrator")
}

func assertEmptyDraftHub(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	requireSelectorTitle(t, h, "New template My orchestrator:")
	wantHub := []string{"topology", "entry_role", "roles", "__default__", "__save__", "__cancel__"}
	assertOptionValuesEqual(t, h.sr.options, wantHub)
	assertAllNonDeletable(t, h.sr.options)
	assertOptionHasDescPart(t, h.sr.options, "roles", "0 role")
}

func assertHubRolesRowRoundTripAndCancel(t *testing.T, h *templateMenuHarness, tmplID string) {
	t.Helper()
	// Hub Roles row opens the same list with Done label; Esc returns to hub.
	h.sr.onSel("roles", true)
	requireSelectorTitle(t, h, roleListTitle(tmplID))
	doneIt := findSelectorOption(h.sr.options, ":done")
	if doneIt == nil || doneIt.Label != roleListDefaultDone || !doneIt.NonDeletable {
		t.Fatalf("hub roles list Done row wrong: %+v", doneIt)
	}
	h.sr.onSel("", false)
	requireSelectorTitle(t, h, "New template "+tmplID+":")
	h.sr.onSel("__cancel__", true)
	if h.rec.totalWrites() != 0 {
		t.Fatal("cancelled create flow wrote config")
	}
}

func TestF4_KnownRoleDropdownContentsAndAssociatedPrompts(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.Roles["security-auditor"] = config.OrchestratorRole{
		Model: "m1", Provider: "p1", ThinkingLevel: "high",
		Prompt: "Audit security boundaries only.", AllowedTools: []string{"read", "grep"},
	}
	h := newTemplateMenuHarness(t, cfg)
	startCreateWithID(t, h, "known-roles")
	h.sr.onSel("__add__", true)

	requireSelectorTitle(t, h, "Add role (known-roles):")
	wantVals := []string{"orchestrator", "reviewer", "executor", ":global:legacy-coder", ":global:security-auditor", rolePromptValueCustom}
	assertOptionValuesEqual(t, h.sr.options, wantVals)
	assertDropdownPresetRows(t, h.sr.options, promptDirForConfig(cfg))
	assertDropdownGlobalAndCustomRows(t, h.sr.options)
}

func assertDropdownPresetRows(t *testing.T, options []tui.SelectorItem, promptDir string) {
	t.Helper()
	for _, key := range []string{"orchestrator", "reviewer", "executor"} {
		assertOnePresetDropdownRow(t, options, promptDir, key)
	}
}

func assertOnePresetDropdownRow(t *testing.T, options []tui.SelectorItem, promptDir, key string) {
	t.Helper()
	it := findSelectorOption(options, key)
	associated := renderPresetOrFallback(promptDir, key, key)
	if it == nil || it.Label != key || !it.NonDeletable || !it.PreserveOrder {
		t.Fatalf("preset dropdown row %q wrong: %+v", key, it)
	}
	if it.Description != promptSummary(associated) || it.Description == "" {
		t.Errorf("dropdown %q Description should be associated prompt summary, got %q", key, it.Description)
	}
	if !strings.Contains(it.SearchLabel, associated) {
		t.Errorf("dropdown %q SearchLabel missing full associated prompt", key)
	}
}

func assertDropdownGlobalAndCustomRows(t *testing.T, options []tui.SelectorItem) {
	t.Helper()
	globIt := findSelectorOption(options, ":global:security-auditor")
	if globIt == nil || !globIt.NonDeletable {
		t.Fatalf("global role dropdown row missing/flags wrong: %+v", globIt)
	}
	if !strings.Contains(globIt.Description, "p1/m1") || !strings.Contains(globIt.Description, "Audit security boundaries only.") {
		t.Fatalf("global role dropdown description wrong: %q", globIt.Description)
	}
	customIt := findSelectorOption(options, rolePromptValueCustom)
	if customIt == nil || customIt.Label != "Custom role name…" || !customIt.NonDeletable {
		t.Fatalf("custom row wrong: %+v", customIt)
	}
}

func assertEditableRoleRow(t *testing.T, options []tui.SelectorItem, value, descPart string) {
	t.Helper()
	it := findSelectorOption(options, value)
	if it == nil || !it.Editable || it.NonDeletable {
		t.Fatalf("role row %q missing or wrong flags: %+v", value, it)
	}
	if !it.PreserveOrder || !strings.Contains(it.Description, descPart) {
		t.Fatalf("role row %q order/description wrong: %+v", value, it)
	}
}

func addReviewerViaDropdown(t *testing.T, h *templateMenuHarness, listTitle string) {
	t.Helper()
	// Reviewer: preselected model main, thinking high, preselected reviewer preset.
	h.sr.onSel("__add__", true)
	h.sr.onSel("reviewer", true)
	requireSelectorTitleAndCurrent(t, h, "Role model (reviewer):", config.ModelMain)
	h.sr.onSel(config.ModelMain, true)
	requireSelectorTitleAndCurrent(t, h, "Role thinking level (reviewer):", thinkingPickerCurrent(""))
	h.sr.onSel("high", true)
	requireSelectorTitleAndCurrent(t, h, "Role prompt (reviewer):", rolePresetReviewer)
	h.sr.onSel(h.sr.current, true)
	requireSelectorTitleAndCurrent(t, h, roleListTitle(listTitle), "role:reviewer")
	assertEditableRoleRow(t, h.sr.options, "role:reviewer", "high")
}

func openAddDropdownAssertingAbsent(t *testing.T, h *templateMenuHarness, absent ...string) {
	t.Helper()
	h.sr.onSel("__add__", true)
	for _, v := range absent {
		assertOptionAbsent(t, h.sr.options, v)
	}
}

func addGlobalLegacyCoderPrefilled(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	// Dropdown is already open: pick global legacy-coder, prefilled m1 / medium / keep prompt.
	h.sr.onSel(":global:legacy-coder", true)
	requireCurrentAndAccept(t, h, "m1")
	requireCurrentAndAccept(t, h, "medium")
	requireCurrentAndAccept(t, h, rolePromptValueCurrent)
	assertOptionPresent(t, h.sr.options, "role:legacy-coder")
}

func addCustomMyWriterViaDropdown(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	h.sr.onSel("__add__", true)
	h.sr.onSel(rolePromptValueCustom, true)
	h.ir.onSub("MyWriter", true)
	requireSelectorTitle(t, h, "Role model (mywriter):")
	h.sr.onSel("m2", true)
	h.sr.onSel("low", true)
	h.sr.onSel(rolePromptValueNone, true)
	assertOptionPresent(t, h.sr.options, "role:mywriter")
}

func TestF4_AddDropdownPrefillPresetGlobalAndCustomThenSave(t *testing.T) {
	cfg := templateCatalogFixture()
	beforeCfg := cfg.DeepCopy()
	h := newTemplateMenuHarness(t, cfg)
	startCreateWithID(t, h, "prefill-test")

	addReviewerViaDropdown(t, h, "prefill-test")
	openAddDropdownAssertingAbsent(t, h, "reviewer")
	assertOptionPresent(t, h.sr.options, "executor", ":global:legacy-coder")
	addGlobalLegacyCoderPrefilled(t, h)
	addCustomMyWriterViaDropdown(t, h)

	openAddDropdownAssertingAbsent(t, h, ":global:legacy-coder")
	h.sr.onSel("", false) // cancel dropdown back to roles list
	requireSelectorTitle(t, h, roleListTitle("prefill-test"))
	if h.rec.totalWrites() != 0 || !reflect.DeepEqual(cfg, beforeCfg) {
		t.Fatalf("draft-only list operations wrote or mutated live config: writes=%d", h.rec.totalWrites())
	}

	// Finish via topology + Save.
	h.sr.onSel(":done", true) // create roles list Continue -> topology
	h.sr.onSel("fanout", true)
	h.sr.onSel("__save__", true)
	if h.rec.totalWrites() != 1 {
		t.Fatalf("Save writes = %d, want 1", h.rec.totalWrites())
	}
	assertSavedPrefillTemplate(t, cfg.Orchestrator.Templates["prefill-test"])
}

func assertSavedPrefillTemplate(t *testing.T, saved config.OrchestratorTemplate) {
	t.Helper()
	if saved.Topology != "fanout" {
		t.Fatalf("prefill-test topology = %q, want fanout", saved.Topology)
	}
	rev := saved.Roles["reviewer"]
	if rev.Model != config.ModelMain || rev.ThinkingLevel != "high" {
		t.Errorf("saved reviewer model/thinking wrong: %+v", rev)
	}
	if !strings.Contains(rev.Prompt, "Review checklist") || len(rev.AllowedTools) == 0 {
		t.Errorf("saved reviewer missing preset prompt/tools: %+v", rev)
	}
	leg := saved.Roles["legacy-coder"]
	if leg.Model != "m1" || leg.Provider != "p1" || leg.ThinkingLevel != "medium" {
		t.Errorf("saved legacy-coder model/provider/thinking lost global prefill: %+v", leg)
	}
	if leg.Prompt != "legacy prompt" || !reflect.DeepEqual(leg.AllowedTools, []string{"read"}) {
		t.Errorf("saved legacy-coder prompt/tools lost global prefill: %+v", leg)
	}
	if _, ok := saved.Roles["mywriter"]; !ok {
		t.Errorf("saved custom role mywriter missing: %+v", saved.Roles)
	}
}

func TestF4_RoleListDeleteReaddNeighborHighlightAndActionSafety(t *testing.T) {
	h := newTemplateMenuHarness(t, templateCatalogFixture())
	startCreateWithID(t, h, "cycle-team")

	for _, name := range []string{"executor", "reviewer", "orchestrator"} {
		addRoleOnCurrentRoleList(t, h.sr, h.ir, name, config.ModelMain, "medium")
	}
	assertOptionValuesEqual(t, h.sr.options, []string{"role:executor", "role:orchestrator", "role:reviewer", "__add__", ":done"})

	// Delete middle role -> highlight next neighbor.
	h.sr.onSel("__delete__role:orchestrator", true)
	requireSelectorTitleAndCurrent(t, h, roleListTitle("cycle-team"), "role:reviewer")
	assertOptionAbsent(t, h.sr.options, "role:orchestrator")

	// Re-add orchestrator via + emit (__add__), highlighted on return.
	addRoleOnCurrentRoleList(t, h.sr, h.ir, "orchestrator", config.ModelMain, "medium")
	requireSelectorTitleAndCurrent(t, h, roleListTitle("cycle-team"), "role:orchestrator")

	// Delete last role (reviewer) -> previous neighbor (orchestrator) highlighted.
	h.sr.onSel("__delete__role:reviewer", true)
	requireSelectorTitleAndCurrent(t, h, roleListTitle("cycle-team"), "role:orchestrator")
	assertOptionAbsent(t, h.sr.options, "role:reviewer")

	// Defensive: malicious delete emit on action row values deletes nothing.
	rolesBefore := len(h.sr.options)
	h.sr.onSel("__delete__:done", true)
	h.sr.onSel("__delete____add__", true)
	if len(h.sr.options) != rolesBefore {
		t.Fatal("delete emit targeting action rows changed roles list")
	}
	h.sr.onSel("", false) // Esc cancels without writing
	if h.rec.totalWrites() != 0 {
		t.Fatal("draft cycle test wrote config")
	}
}

func TestF4_RoleEditorBackAndEntryRoleCleanupOnListDelete(t *testing.T) {
	h := newTemplateMenuHarness(t, templateCatalogFixture())
	startCreateWithID(t, h, "entry-clean")
	addRoleOnCurrentRoleList(t, h.sr, h.ir, "executor", config.ModelMain, "")

	// e edit emit (__edit__role:...) opens role editor whose Back returns to roles list.
	h.sr.onSel("__edit__role:executor", true)
	requireSelectorTitle(t, h, "Role executor:")
	backIt := findSelectorOption(h.sr.options, "back")
	if backIt == nil || backIt.Label != "Back to roles list" {
		t.Fatalf("role editor Back label = %+v", backIt)
	}
	h.sr.onSel("back", true)
	requireSelectorTitleAndCurrent(t, h, roleListTitle("entry-clean"), "role:executor")

	// Set entry_role to executor on hub, then delete executor via list -> entry_role cleared.
	h.sr.onSel(":done", true)
	h.sr.onSel("hub", true)
	h.sr.onSel("entry_role", true)
	h.sr.onSel("executor", true)
	assertOptionHasDescPart(t, h.sr.options, "entry_role", "executor")

	h.sr.onSel("roles", true)
	h.sr.onSel("__delete__role:executor", true)
	if h.rec.totalWrites() != 0 {
		t.Fatal("list deletion wrote to config before Save")
	}
	h.sr.onSel(":done", true)
	etIt := findSelectorOption(h.sr.options, "entry_role")
	if etIt == nil || etIt.Description != entryRoleLabel("") {
		t.Fatalf("entry_role not cleared after deleting its role: %+v", etIt)
	}
	h.sr.onSel("__cancel__", true)
	if h.rec.totalWrites() != 0 {
		t.Fatal("cancelled edit wrote config")
	}
}

func TestF4_RoleListSelectorHotkeysAndNonDeletableActionRows(t *testing.T) {
	cfg := templateCatalogFixture()
	h := newTemplateMenuHarness(t, cfg)
	h.openConfigTemplatesPath(t)
	h.sr.onSel(orchTplActionNew, true)
	h.ir.onSub("hotkeys", true)
	addRoleOnCurrentRoleList(t, h.sr, h.ir, "executor", config.ModelMain, "")
	h.sr.onSel("", false) // Esc on create roles list cancels wizard cleanly

	// Build items from an open edit list and feed them to a REAL tui.Selector.
	h.sr.onSel("review", true)
	h.sr.onSel(orchTplActionEdit, true)
	h.sr.onSel("roles", true)
	result := make(chan string, 8)
	sel := tui.NewSelector(h.sr.title, h.sr.options, "role:orchestrator", result)

	var rendered strings.Builder
	for _, line := range sel.Render(120) {
		rendered.WriteString(ansi.Strip(line))
		rendered.WriteByte('\n')
	}
	if !strings.Contains(rendered.String(), "+ add / - delete") || !strings.Contains(rendered.String(), "e edit") {
		t.Errorf("Selector footer missing add/delete/edit hints:\n%s", rendered.String())
	}

	// '+' emits "__add__" and is consumed (not typed into filter).
	sel.HandleInput("+")
	if got := <-result; got != "__add__" {
		t.Fatalf("'+' emitted %q, want __add__", got)
	}
	// '-' on role row emits "__delete__role:...".
	sel.HandleInput("-")
	if got := <-result; got != "__delete__role:orchestrator" {
		t.Fatalf("'-' emitted %q, want __delete__role:orchestrator", got)
	}
	// 'e' on editable role row emits "__edit__role:...".
	sel.HandleInput("e")
	if got := <-result; got != "__edit__role:orchestrator" {
		t.Fatalf("'e' emitted %q, want __edit__role:orchestrator", got)
	}

	assertMinusIgnoredOnSelectorValue(t, sel, result, "__add__")
	assertMinusIgnoredOnSelectorValue(t, sel, result, ":done")
}

func assertMinusIgnoredOnSelectorValue(t *testing.T, sel *tui.Selector, result chan string, value string) {
	t.Helper()
	for sel.SelectedValue() != value {
		sel.HandleInput(tui.KeyDown)
	}
	sel.HandleInput("-")
	select {
	case got := <-result:
		t.Fatalf("'-' on %s emitted %q, want nothing", value, got)
	default:
	}
}

func TestF4_PromptPresetOmissionIsCaseInsensitiveOnExistingRoles(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.Templates["mixed"] = config.OrchestratorTemplate{
		Topology: "hub",
		Roles: map[string]config.OrchestratorRole{
			"Executor": {Model: "m1", Provider: "p1", Prompt: "custom executor prompt"},
		},
	}
	h := newTemplateMenuHarness(t, cfg)
	h.openConfigTemplatesPath(t)
	h.sr.onSel("mixed", true)
	h.sr.onSel(orchTplActionEdit, true)
	h.sr.onSel("roles", true)
	h.sr.onSel("__add__", true)
	if findSelectorOption(h.sr.options, "executor") != nil {
		t.Fatal("draft with role key 'Executor' should omit built-in preset 'executor' case-insensitively")
	}
	if findSelectorOption(h.sr.options, "reviewer") == nil {
		t.Fatal("reviewer should still be offered")
	}
}
