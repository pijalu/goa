// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
)

func TestRolePromptPreset_ContentReusesCurrentPromptsAndTargetsRole(t *testing.T) {
	execP, err := RenderRolePromptPreset("", rolePresetExecutor, "executor")
	if err != nil {
		t.Fatalf("executor preset: %v", err)
	}
	for _, want := range []string{
		"## Coding posture", "Core loop", "gather context → localize → smallest change → run real check → read actual output → repeat",
		"Never weaken/skip/hard-code tests to make them green", "Priority: safety > user instruction",
		"Implement the concrete task delegated by the orchestrator", `"executor"`,
	} {
		if !strings.Contains(execP, want) {
			t.Errorf("executor preset missing %q:\n%s", want, execP)
		}
	}
	if strings.Contains(execP, "State it:") {
		t.Errorf("executor preset kept interactive 'State it' ceremony instead of adapting it:\n%s", execP)
	}

	revP, err := RenderRolePromptPreset("", rolePresetReviewer, "reviewer")
	if err != nil {
		t.Fatalf("reviewer preset: %v", err)
	}
	for _, want := range []string{
		"When reviewing:", "Check correctness and edge cases", "severity", "file/line",
		"Review the implementation against the delegated objective", "STATUS: PASS", "STATUS: ISSUES",
	} {
		if !strings.Contains(revP, want) {
			t.Errorf("reviewer preset missing %q:\n%s", want, revP)
		}
	}
	if got := rolePresetSuggestedTools(rolePresetReviewer); len(got) == 0 || got[0] != "read" {
		t.Errorf("reviewer suggested tools should be read-only set, got %v", got)
	}
	if got := rolePresetSuggestedTools(rolePresetExecutor); len(got) != 0 {
		t.Errorf("executor suggested tools should be nil, got %v", got)
	}

	coordP, err := RenderRolePromptPreset("", rolePresetOrchestrator, "release-captain")
	if err != nil {
		t.Fatalf("orchestrator preset: %v", err)
	}
	for _, want := range []string{`"release-captain"`, "Workflow ownership", "Request intake and plan", "Review", "Rework", "Own the user objective end to end"} {
		if !strings.Contains(coordP, want) {
			t.Errorf("orchestration preset for custom role missing %q:\n%s", want, coordP)
		}
	}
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
		if len(items) < 5 || items[0].Label != "orchestration" || items[1].Label != "reviewer" || items[2].Label != "executor" {
			t.Fatalf("preset order wrong: %+v", items)
		}
	}

	h := newTemplateMenuHarness(t, templateCatalogFixture())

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

	// Global add with preset prompt (executor name preselects executor preset).
	h.sr.onSel("__add__", true)
	h.ir.onSub("Executor", true) // uppercase canonicalizes to executor
	h.sr.onSel(config.ModelMain, true)
	h.sr.onSel("high", true)
	if h.sr.title != "Role prompt (executor):" || h.sr.current != rolePresetExecutor {
		t.Fatalf("expected executor preset preselected, got title=%q cur=%q", h.sr.title, h.sr.current)
	}
	h.sr.onSel(rolePresetExecutor, true)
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
