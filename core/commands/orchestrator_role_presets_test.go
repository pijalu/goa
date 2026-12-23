// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/tui"
)

func TestRolePromptPreset_ContentReusesCurrentPromptsAndTargetsRole(t *testing.T) {
	t.Run("executor", testExecutorPresetContent)
	t.Run("reviewer", testReviewerPresetContent)
	t.Run("orchestration custom role and helpers", testOrchestrationPresetCustomRoleContent)
}

func renderPresetForTest(t *testing.T, key, role string) string {
	t.Helper()
	p, err := RenderRolePromptPreset("", key, role)
	if err != nil {
		t.Fatalf("%s preset for %q: %v", key, role, err)
	}
	return p
}

func assertPresetContainsAll(t *testing.T, label, body string, wants []string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("%s missing %q:\n%s", label, want, body)
		}
	}
}

func testExecutorPresetContent(t *testing.T) {
	t.Helper()
	execP := renderPresetForTest(t, rolePresetExecutor, "executor")
	assertPresetContainsAll(t, "executor preset", execP, []string{
		"## Coding posture", "Core loop", "gather context → localize → smallest change → run real check → read actual output → repeat",
		"Never weaken/skip/hard-code tests to make them green", "Priority: safety > user instruction",
		"Implement the concrete task delegated by the orchestrator", `"executor"`,
	})
	if strings.Contains(execP, "State it:") {
		t.Errorf("executor preset kept interactive 'State it' ceremony instead of adapting it:\n%s", execP)
	}
}

func testReviewerPresetContent(t *testing.T) {
	t.Helper()
	revP := renderPresetForTest(t, rolePresetReviewer, "reviewer")
	assertPresetContainsAll(t, "reviewer preset", revP, []string{
		"When reviewing:", "Check correctness and edge cases", "severity", "file/line",
		"Review the implementation against the delegated objective", "STATUS: PASS", "STATUS: ISSUES",
	})
	if got := rolePresetSuggestedTools(rolePresetReviewer); len(got) == 0 || got[0] != "read" {
		t.Errorf("reviewer suggested tools should be read-only set, got %v", got)
	}
	if got := rolePresetSuggestedTools(rolePresetExecutor); len(got) != 0 {
		t.Errorf("executor suggested tools should be nil, got %v", got)
	}
}

func testOrchestrationPresetCustomRoleContent(t *testing.T) {
	t.Helper()
	coordP := renderPresetForTest(t, rolePresetOrchestrator, "release-captain")
	assertPresetContainsAll(t, "orchestration preset for custom role", coordP, []string{
		`"release-captain"`, "Workflow ownership", "Request intake and plan", "Review", "Rework", "Own the user objective end to end",
	})
	if _, err := RenderRolePromptPreset("", "bogus", "x"); err == nil {
		t.Error("unknown preset key should return error")
	}
	if got := sectionFromMarker("  hello world  ", "missing"); got != "hello world" {
		t.Errorf("sectionFromMarker fallback = %q", got)
	}
}

func TestRolePromptPreset_UserOverrideAndFallback(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "orchestrate"), 0o755); err != nil {
		t.Fatal(err)
	}
	overridePath := filepath.Join(dir, "orchestrate", "preset_executor.md")
	if err := os.WriteFile(overridePath, []byte("CUSTOM PRESET for {{.Role}}\n{{.CodingPosture}}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := RenderRolePromptPreset(dir, rolePresetExecutor, "builder")
	if err != nil || !strings.Contains(p, "CUSTOM PRESET for builder") || !strings.Contains(p, "Core loop") {
		t.Fatalf("user override preset not used: p=%q err=%v", p, err)
	}
	if err := os.WriteFile(overridePath, []byte("{{.Broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RenderRolePromptPreset(dir, rolePresetExecutor, "builder"); err == nil {
		t.Fatal("malformed preset template should error")
	}
	if fb := renderPresetOrFallback(dir, rolePresetExecutor, "builder"); !strings.Contains(fb, "Implement the concrete task") {
		t.Errorf("fallback preset empty/wrong: %q", fb)
	}
}

func TestRolePromptPreset_PickerItemsPreselectionAndPaths(t *testing.T) {
	t.Run("initial preset selections", testPickerPresetInitialSelections)
	h := newTemplateMenuHarness(t, templateCatalogFixture())
	t.Run("preset branch", func(t *testing.T) { testPickerPresetBranch(t, h) })
	t.Run("keep current and none branches", func(t *testing.T) { testPickerCurrentAndNoneBranches(t, h) })
	t.Run("custom branch", func(t *testing.T) { testPickerCustomBranch(t, h) })
	t.Run("cancel and unknown emits", func(t *testing.T) { testPickerCancelBranches(t, h) })
}

func assertPresetItemOrder(t *testing.T, items []tui.SelectorItem) {
	t.Helper()
	if len(items) < 5 || items[0].Label != "orchestration" || items[1].Label != "reviewer" || items[2].Label != "executor" {
		t.Fatalf("preset order wrong: %+v", items)
	}
}

func testPickerPresetInitialSelections(t *testing.T) {
	t.Helper()
	for _, tc := range []struct {
		role, current, wantCur string
	}{
		{"executor", "", "executor"},
		{"coder", "", "executor"},
		{"reviewer", "", "reviewer"},
		{"orchestrator", "", "orchestrator"},
		{"tester", "", rolePromptValueCustom},
		{"worker", "my own prompt", rolePromptValueCurrent},
	} {
		items, cur := rolePromptPresetItems("", tc.role, tc.current)
		if cur != tc.wantCur {
			t.Errorf("role %q current %q: cur = %q, want %q", tc.role, tc.current, cur, tc.wantCur)
		}
		assertPresetItemOrder(t, items)
	}
}

func testPickerPresetBranch(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	// Preset selection substitutes actual role name.
	pickRolePromptPreset(*h.ctx, "", "build-runner", "", func(k, p string, ok bool) {
		if k != rolePresetExecutor || !ok || !strings.Contains(p, `"build-runner"`) || !strings.Contains(p, "Core loop") {
			t.Errorf("preset branch got k=%q ok=%v p=%.80q", k, ok, p)
		}
	})
	if h.sr.title != "Role prompt (build-runner):" {
		t.Fatalf("selector title = %q", h.sr.title)
	}
	h.sr.onSel(rolePresetExecutor, true)
}

func testPickerCurrentAndNoneBranches(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	// Keep current.
	pickRolePromptPreset(*h.ctx, "", "worker", "keep me", func(k, p string, ok bool) {
		if k != "" || p != "keep me" || !ok {
			t.Errorf("current branch: k=%q p=%q ok=%v", k, p, ok)
		}
	})
	h.sr.onSel(rolePromptValueCurrent, true)

	// None clears prompt.
	pickRolePromptPreset(*h.ctx, "", "worker", "existing", func(k, p string, ok bool) {
		if k != "" || p != "" || !ok {
			t.Errorf("none branch: k=%q p=%q ok=%v", k, p, ok)
		}
	})
	h.sr.onSel(rolePromptValueNone, true)
}

func testPickerCustomBranch(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	// Custom prompt prefilled with matching preset, then edited and trimmed.
	pickRolePromptPreset(*h.ctx, "", "executor", "", func(k, p string, ok bool) {
		if k != "" || p != "edited custom" || !ok {
			t.Errorf("custom branch: k=%q p=%q ok=%v", k, p, ok)
		}
	})
	h.sr.onSel(rolePromptValueCustom, true)
	if !strings.HasPrefix(h.ir.prompt, "Custom role prompt (executor):") || !strings.Contains(h.ir.current, "Core loop") {
		t.Fatalf("custom input prefill wrong: prompt=%q current=%.80q", h.ir.prompt, h.ir.current)
	}
	h.ir.onSub("  edited custom  ", true)
}

func testPickerCancelBranches(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	// Cancel selector, cancel custom input, unknown sentinel emit all deliver ok=false once.
	cancelSteps := []func(){
		func() { h.sr.onSel("", false) },
		func() { h.sr.onSel(rolePromptValueCustom, true); h.ir.onSub("discarded", false) },
		func() { h.sr.onSel("__delete__foo", true) },
	}
	for i, step := range cancelSteps {
		calls := 0
		pickRolePromptPreset(*h.ctx, "", "worker", "cur", func(k, p string, ok bool) {
			calls++
			if ok || k != "" || p != "" {
				t.Errorf("cancel case %d got k=%q p=%q ok=%v", i, k, p, ok)
			}
		})
		step()
		if calls != 1 {
			t.Errorf("cancel case %d callback count = %d, want 1", i, calls)
		}
	}
}

func TestGlobalRolesList_HotkeysPresetAddAndModelEdit(t *testing.T) {
	cfg := templateCatalogFixture()
	h := newTemplateMenuHarness(t, cfg)
	t.Run("list rows and edit navigation", func(t *testing.T) { assertGlobalRolesListAndEditNav(t, h) })
	t.Run("atomic model picker on detail", func(t *testing.T) { assertGlobalRoleModelEditAtomic(t, h, cfg) })
	t.Run("add role with preset prompt", func(t *testing.T) { assertGlobalRoleAddWithPreset(t, h, cfg) })
	t.Run("list dash delete confirmation flow", func(t *testing.T) { assertGlobalRoleListDeleteFlow(t, h, cfg) })
}

func assertGlobalRolesListAndEditNav(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	// Open through real Orchestrator settings menu so Esc parent stack is verified.
	h.menu.open(h.menu.openOrchestrator)
	h.sr.onSel("roles", true)
	if h.sr.title != "Orchestrator roles:" {
		t.Fatalf("title = %q", h.sr.title)
	}
	row := findSelectorOption(h.sr.options, "legacy-coder")
	if row == nil || !row.Editable || !row.PreserveOrder {
		t.Fatalf("role row missing Editable/PreserveOrder: %+v", row)
	}
	addRow := findSelectorOption(h.sr.options, "__add__")
	if addRow == nil || !addRow.NonDeletable {
		t.Fatalf("add row must be NonDeletable: %+v", addRow)
	}

	// __edit__ opens role detail, Esc returns to roles list (history intact).
	h.sr.onSel("__edit__legacy-coder", true)
	if h.sr.title != "Edit role legacy-coder:" {
		t.Fatalf("__edit__ did not open role detail: %q", h.sr.title)
	}
	if findSelectorOption(h.sr.options, "provider") != nil || findSelectorOption(h.sr.options, "model") == nil {
		t.Fatal("global role detail should have single Model & provider row, no free-text provider row")
	}
	h.sr.onSel("", false)
	if h.sr.title != "Orchestrator roles:" {
		t.Fatalf("Esc from role detail should return to roles list, got %q", h.sr.title)
	}
}

func assertGlobalRoleModelEditAtomic(t *testing.T, h *templateMenuHarness, cfg *config.Config) {
	t.Helper()
	// Atomic model/provider picker on detail.
	h.sr.onSel("legacy-coder", true)
	h.sr.onSel("model", true)
	if h.sr.title != "Role model (legacy-coder):" || findSelectorOption(h.sr.options, config.ModelMain) == nil {
		t.Fatalf("model picker wrong: %q %v", h.sr.title, selectorValues(h.sr.options))
	}
	h.sr.onSel("m2", true)
	if r := cfg.Orchestrator.Roles["legacy-coder"]; r.Model != "m2" || r.Provider != "p2" {
		t.Fatalf("model/provider not updated atomically: %+v", r)
	}
	// Cancel model picker leaves binding unchanged.
	h.sr.onSel("model", true)
	h.sr.onSel("", false)
	if r := cfg.Orchestrator.Roles["legacy-coder"]; r.Model != "m2" {
		t.Fatalf("cancelled model picker changed model: %+v", r)
	}
	h.sr.onSel("", false) // back to roles list
}

func assertGlobalRoleAddWithPreset(t *testing.T, h *templateMenuHarness, cfg *config.Config) {
	t.Helper()
	// Global add with preset prompt (executor name preselects executor preset).
	h.sr.onSel("__add__", true)
	h.ir.onSub("Executor", true) // uppercase canonicalizes to executor
	h.sr.onSel(config.ModelMain, true)
	h.sr.onSel("high", true)
	if h.sr.title != "Role prompt (executor):" || h.sr.current != rolePresetExecutor {
		t.Fatalf("expected executor preset preselected, got title=%q cur=%q", h.sr.title, h.sr.current)
	}
	h.sr.onSel(rolePresetExecutor, true)
	assertAddedExecutorPresetRole(t, h, cfg)
}

func assertAddedExecutorPresetRole(t *testing.T, h *templateMenuHarness, cfg *config.Config) {
	t.Helper()
	exRole, ok := cfg.Orchestrator.Roles["executor"]
	if !ok || !strings.Contains(exRole.Prompt, "Core loop") || exRole.ThinkingLevel != "high" || exRole.Model != config.ModelMain {
		t.Fatalf("preset role not persisted: %+v", exRole)
	}
	if h.sr.title != "Edit role executor:" {
		t.Fatalf("after add expected role detail, got %q", h.sr.title)
	}
	h.sr.onSel("", false) // back to roles list (not add-role re-prompt!)
	if h.sr.title != "Orchestrator roles:" {
		t.Fatalf("Esc after add detail should land on roles list, got %q", h.sr.title)
	}
}

func assertGlobalRoleListDeleteFlow(t *testing.T, h *templateMenuHarness, cfg *config.Config) {
	t.Helper()
	// List '-' delete flow: __delete__<name> asks confirm, "no" keeps, "yes" deletes and stays in list.
	h.sr.onSel("__delete__executor", true)
	if !strings.Contains(h.sr.title, "Remove role executor?") || h.sr.current != "no" {
		t.Fatalf("expected confirm remove default no, got title=%q cur=%q", h.sr.title, h.sr.current)
	}
	h.sr.onSel("no", true)
	if _, still := cfg.Orchestrator.Roles["executor"]; !still || h.sr.title != "Orchestrator roles:" {
		t.Fatal("declining delete removed role or left list")
	}
	h.sr.onSel("__delete__executor", true)
	h.sr.onSel("yes", true)
	if _, still := cfg.Orchestrator.Roles["executor"]; still || h.sr.title != "Orchestrator roles:" {
		t.Fatalf("confirmed delete did not remove role and return to list: %v %q", cfg.Orchestrator.Roles, h.sr.title)
	}
	// Esc from list after list-delete returns to Orchestrator settings (not self-loop).
	h.sr.onSel("", false)
	if h.sr.title != "Orchestrator settings:" {
		t.Fatalf("Esc after list delete landed on %q, want Orchestrator settings:", h.sr.title)
	}
}
