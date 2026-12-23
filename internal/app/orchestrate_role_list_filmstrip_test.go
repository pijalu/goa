// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"fmt"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/tui"
)

type roleListFilm struct {
	t     *testing.T
	sc    *uiScenario
	drain func()
	ctx   core.Context
	w, h  int
}

func filmHasItemValue(items []tui.SelectorItem, v string) bool {
	for _, it := range items {
		if it.Value == v {
			return true
		}
	}
	return false
}

func newRoleListFilm(t *testing.T, width, height int) (*roleListFilm, *filmstripDirectBuilder) {
	t.Helper()
	sc := newUIScenario(t, width, height)
	subs := sc.app.subs
	t.Setenv("GOA_HOME", t.TempDir())
	subs.loader = config.NewCascadeLoader(t.TempDir(), "", nil)
	subs.cfg.ActiveProvider = "p1"
	subs.cfg.ActiveModel = "m-main"
	subs.cfg.Providers = []config.ProviderConfig{{ID: "p1"}, {ID: "p2"}}
	subs.cfg.Models = []config.ModelConfig{
		{ID: "m-main", ProviderID: "p1", Model: "wire-main"},
		{ID: "m2", ProviderID: "p2", Model: "wire-2"},
	}
	subs.cfg.Orchestrator.Roles = map[string]config.OrchestratorRole{
		"legacy-coder": {Model: "m2", Provider: "p2", ThinkingLevel: "medium", Prompt: "Legacy coder prompt"},
	}
	subs.inputEditor = sc.editor
	sc.editor.SetOnSubmit(sc.app.makeSubmitHandler(sc.engine, sc.chat))

	f := &roleListFilm{t: t, sc: sc, w: width, h: height}
	f.ctx = coreContextForCommand(subs, sc.app)
	f.drain = directSelectorPump(sc, &f.ctx)
	fb := &filmstripDirectBuilder{}
	cmd := &commands.OrchestrateCommand{Builder: fb, Active: orchestrator.NewActiveRuntime(), RootDir: t.TempDir()}
	t.Cleanup(func() {
		if rt := cmd.Active.Get(); rt != nil {
			rt.Cancel()
		}
	})
	sc.engine.ApplySync(func() {
		if err := cmd.Run(f.ctx, []string{"new"}); err != nil {
			t.Fatalf("orchestrate new Run: %v", err)
		}
	})
	f.drain()
	return f, fb
}

func (f *roleListFilm) renderRows() (visible []string, termRows []string) {
	f.sc.engine.RenderNow()
	return f.sc.engine.AgentFrame().Visible, escapeFilmstripTermRows(f.sc, f.h, f.w)
}

func (f *roleListFilm) assertBothScreensHave(label string, subs ...string) {
	f.t.Helper()
	visible, termRows := f.renderRows()
	for _, sub := range subs {
		joinedVis := strings.Join(visible, "\n")
		joinedTerm := strings.Join(termRows, "\n")
		if !strings.Contains(joinedVis, sub) {
			f.t.Errorf("%s: AgentFrame.Visible missing %q:\n%s", label, sub, strings.Join(visible, "\n"))
		}
		if !strings.Contains(joinedTerm, sub) {
			f.t.Errorf("%s: TermEmulator missing %q:\n%s", label, sub, joinedTerm)
		}
	}
	f.sc.filmstrip().Capture(label, f.sc.engine.AgentFrame(), "")
}

func (f *roleListFilm) openCreateAndAssertRolesListFirst() {
	// Press '+' on template picker -> Template ID main input (no overlay open).
	f.sc.engine.SendKey("+")
	f.drain()
	if f.sc.app.pendingInput == nil || f.sc.engine.ActiveSelector() != nil {
		f.t.Fatalf("'+' on template picker did not open clean Template ID input: pending=%v sel=%v",
			f.sc.app.pendingInput != nil, f.sc.engine.ActiveSelector() != nil)
	}
	filmSubmitMainInput(f.t, f.sc, f.drain, "My orchestrator")
	if got := currentSelectorTitle(f.sc); got != "Template roles (My orchestrator):" {
		f.t.Fatalf("expected roles list first after Template ID, got %q", got)
	}
	f.assertBothScreensHave("roles-list-first", "Template roles (My orchestrator)", "+ Add role", "Continue")
}

func (f *roleListFilm) pickDropdownRoleViaKeys(value, thinking string, presetEnter bool) {
	f.t.Helper()
	filmPressSelectorValue(f.t, f.sc, f.drain, value)
	f.sc.engine.SendKey(tui.KeyEnter) // model main preselected
	f.drain()
	if thinking == "" {
		f.sc.engine.SendKey(tui.KeyEnter) // inherit thinking preselected
		f.drain()
	} else {
		filmPressSelectorValue(f.t, f.sc, f.drain, thinking)
	}
	wantPromptTitle := "Role prompt (" + value + "):"
	if got := currentSelectorTitle(f.sc); got != wantPromptTitle {
		f.t.Fatalf("expected %q prompt preset page, got %q", wantPromptTitle, got)
	}
	if presetEnter {
		f.sc.engine.SendKey(tui.KeyEnter) // associated preset preselected
		f.drain()
	}
	if got := currentSelectorTitle(f.sc); got != "Template roles (My orchestrator):" {
		f.t.Fatalf("expected return to roles list after add, got %q", got)
	}
}

func (f *roleListFilm) addViaPlusKeyAndAssertDropdown(value, thinking string) {
	f.t.Helper()
	f.sc.engine.SendKey("+")
	f.drain()
	if got := currentSelectorTitle(f.sc); got != "Add role (My orchestrator):" {
		f.t.Fatalf("'+' did not open known-role dropdown, got %q", got)
	}
	if f.sc.app.pendingInput != nil {
		f.t.Fatal("'+' opened text input instead of known-role dropdown")
	}
	f.pickDropdownRoleViaKeys(value, thinking, true)
}

func (f *roleListFilm) driveAddExecutorAndReviewer() {
	// Open known-role dropdown once and verify preset order + prompt summaries.
	f.sc.engine.SendKey("+")
	f.drain()
	visible, termRows := f.renderRows()
	assertPresetScreenOrder(f.t, visible, "orchestrator", "reviewer", "executor")
	assertPresetScreenOrder(f.t, termRows, "orchestrator", "reviewer", "executor")
	f.assertBothScreensHave("known-role-dropdown", "Add role (My orchestrator)", "Act as", "legacy-coder", "Custom role name")
	// Dropdown already open from this check: pick executor directly from it.
	f.pickDropdownRoleViaKeys("executor", "medium", true)

	// Add reviewer via '+' key (dropdown now omits already-added executor).
	f.sc.engine.SendKey("+")
	f.drain()
	sel := f.sc.engine.ActiveSelector()
	if sel == nil || filmHasItemValue(sel.Items(), "executor") || !filmHasItemValue(sel.Items(), "reviewer") {
		f.t.Fatalf("dropdown after adding executor should omit executor and keep reviewer: %+v", sel)
	}
	f.pickDropdownRoleViaKeys("reviewer", "", true)

	if sel = f.sc.engine.ActiveSelector(); sel == nil ||
		!filmHasItemValue(sel.Items(), "role:executor") ||
		!filmHasItemValue(sel.Items(), "role:reviewer") {
		f.t.Fatal("roles list missing executor/reviewer rows after adds")
	}
	f.assertBothScreensHave("roles-list-with-hints", "+ add / - delete", "e edit")
}

func (f *roleListFilm) driveDashDeleteAndEditHotkeys() {
	// '-' hotkey on reviewer row removes immediately from draft list only.
	filmFocusValue(f.t, f.sc, "role:reviewer")
	f.sc.engine.SendKey("-")
	f.drain()
	sel := f.sc.engine.ActiveSelector()
	if sel == nil || filmHasItemValue(sel.Items(), "role:reviewer") || !filmHasItemValue(sel.Items(), "role:executor") {
		f.t.Fatal("'-' did not remove reviewer from draft roles list")
	}
	loaded, err := f.sc.app.subs.loader.Load()
	if err != nil {
		f.t.Fatalf("loader.Load before save: %v", err)
	}
	if _, exists := loaded.Orchestrator.Templates["My orchestrator"]; exists {
		f.t.Fatal("'-' removal persisted template to disk before Save")
	}
	f.assertBothScreensHave("after-dash-delete", "Template roles (My orchestrator)")

	// Re-add reviewer with '+' then verify 'e' edit hotkey opens role editor and Esc returns.
	f.addViaPlusKeyAndAssertDropdown("reviewer", "")
	filmFocusValue(f.t, f.sc, "role:executor")
	f.sc.engine.SendKey("e")
	f.drain()
	if got := currentSelectorTitle(f.sc); got != "Role executor:" {
		f.t.Fatalf("'e' did not open Role executor: editor, got %q", got)
	}
	f.sc.engine.SendKey(tui.KeyEscape)
	f.drain()
	if got := currentSelectorTitle(f.sc); got != "Template roles (My orchestrator):" {
		f.t.Fatalf("Esc from role editor should return to roles list, got %q", got)
	}
}

func (f *roleListFilm) finishTopologyAndSave(fb *filmstripDirectBuilder) {
	f.t.Helper()
	filmPressSelectorValue(f.t, f.sc, f.drain, ":done")
	if got := currentSelectorTitle(f.sc); got != "Template topology:" {
		f.t.Fatalf("expected topology selector after Continue, got %q", got)
	}
	filmPressSelectorValue(f.t, f.sc, f.drain, "fanout")
	if got := currentSelectorTitle(f.sc); got != "New template My orchestrator:" {
		f.t.Fatalf("expected hub for My orchestrator after topology, got %q", got)
	}
	f.assertBothScreensHave("hub-after-roles-first", "New template My orchestrator", "Roles")

	filmPressSelectorValue(f.t, f.sc, f.drain, "__save__")
	if fb.called {
		f.t.Fatal("creating and saving template started a run")
	}
	if got := currentSelectorTitle(f.sc); got != "Orchestration template:" {
		f.t.Fatalf("after Save expected return to template picker, got %q", got)
	}
	if sel := f.sc.engine.ActiveSelector(); sel == nil || sel.SelectedValue() != "My orchestrator" {
		f.t.Fatalf("picker should preselect saved free-form template, got %+v", sel)
	}
}

func (f *roleListFilm) assertPersistedRolesFirstTemplate() {
	f.t.Helper()
	tmpl, ok := f.sc.app.subs.cfg.Orchestrator.Templates["My orchestrator"]
	if !ok || tmpl.Topology != "fanout" {
		f.t.Fatalf("template My orchestrator not saved with fanout: ok=%v tmpl=%+v", ok, tmpl)
	}
	execRole, reviewerRole := tmpl.Roles["executor"], tmpl.Roles["reviewer"]
	if execRole.ThinkingLevel != "medium" || !strings.Contains(execRole.Prompt, "Coding posture") {
		f.t.Errorf("persisted executor missing thinking/preset prompt: %+v", execRole)
	}
	if !strings.Contains(reviewerRole.Prompt, "Review checklist") || len(reviewerRole.AllowedTools) == 0 {
		f.t.Errorf("persisted reviewer missing reviewer preset prompt/tools: %+v", reviewerRole)
	}
	f.assertDiskReloadMatches(execRole.Prompt)
}

func (f *roleListFilm) assertDiskReloadMatches(wantExecPrompt string) {
	f.t.Helper()
	loaded, err := f.sc.app.subs.loader.Load()
	if err != nil {
		f.t.Fatalf("reload from disk: %v", err)
	}
	diskTmpl, ok := loaded.Orchestrator.Templates["My orchestrator"]
	if !ok || diskTmpl.Roles["executor"].Prompt != wantExecPrompt {
		f.t.Fatalf("persisted template 'My orchestrator' not reloaded identically from disk: ok=%v err=%v", ok, err)
	}
	if f.sc.app.subs.cfg.ActiveModel != "m-main" || f.sc.app.subs.cfg.ActiveProvider != "p1" {
		f.t.Errorf("active session model/provider mutated: %q/%q", f.sc.app.subs.cfg.ActiveModel, f.sc.app.subs.cfg.ActiveProvider)
	}
}

// F4 Rule-5 filmstrip: real keys only ('+', '-', 'e', Enter, Esc) through
// template picker -> Template ID "My orchestrator" -> roles list first ->
// known-role dropdown (orchestrator/reviewer/executor with associated prompts) ->
// add executor & reviewer -> '-' remove -> '+' re-add -> 'e' edit -> Continue ->
// topology -> hub -> Save -> persisted free-form template on disk.
func TestOrchestrateTemplateRolesFirst_Filmstrip(t *testing.T) {
	for _, width := range []int{110, 153} {
		t.Run(fmt.Sprintf("width=%d", width), func(t *testing.T) {
			f, fb := newRoleListFilm(t, width, 44)
			f.openCreateAndAssertRolesListFirst()
			f.driveAddExecutorAndReviewer()
			f.driveDashDeleteAndEditHotkeys()
			f.finishTopologyAndSave(fb)
			f.assertPersistedRolesFirstTemplate()
			t.Logf("filmstrip width=%d:\n%s", width, f.sc.filmstrip().Render())
		})
	}
}
