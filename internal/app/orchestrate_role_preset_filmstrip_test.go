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
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/tui"
)

// F1 Rule-5 filmstrip: drives the production TUI selector overlays and main
// input line via real key events (no callback shortcuts) through:
// /orchestrate:manage → roles → + add role (executor + high) → preset list
// (orchestration / reviewer / executor) → preset save → Esc → '-' delete confirm.
func TestOrchestrateRolePromptPreset_Filmstrip(t *testing.T) {
	for _, width := range []int{100, 153} {
		t.Run(fmt.Sprintf("width=%d", width), func(t *testing.T) {
			runRolePromptPresetFilmstrip(t, width)
		})
	}
}

func runRolePromptPresetFilmstrip(t *testing.T, width int) {
	const height = 40
	sc := setupRolePresetScenario(t, width, height)
	ctx := coreContextForCommand(sc.app.subs, sc.app)
	drain := directSelectorPump(sc, &ctx)

	openRolesAndStartPresetAdd(t, sc, ctx, drain)
	assertExecutorPresetScreen(t, sc, width, height)
	acceptExecutorPresetAndCheckSaved(t, sc, drain)
	removeExecutorWithDashConfirm(t, sc, drain)
}

func openRolesAndStartPresetAdd(t *testing.T, sc *uiScenario, ctx core.Context, drain func()) {
	cmd := &commands.OrchestrateCommand{
		Builder: &filmstripDirectBuilder{}, Active: orchestrator.NewActiveRuntime(), RootDir: t.TempDir(),
	}
	sc.engine.ApplySync(func() {
		if err := cmd.Run(ctx, []string{"manage"}); err != nil {
			t.Fatalf("manage Run: %v", err)
		}
	})
	drain()
	filmPressSelectorValue(t, sc, drain, "roles")
	if sc.engine.ActiveSelector() == nil {
		t.Fatal("expected Orchestrator roles selector open")
	}

	// Press '+' on roles list -> opens Role name main input (overlay closed!).
	sc.engine.SendKey("+")
	drain()
	if sc.engine.ActiveSelector() != nil || sc.app.pendingInput == nil {
		t.Fatalf("'+' on roles list did not reach Role name input (selector=%v pending=%v)",
			sc.engine.ActiveSelector() != nil, sc.app.pendingInput != nil)
	}
	filmSubmitMainInput(t, sc, drain, "executor")
	filmPressSelectorValue(t, sc, drain, config.ModelMain)
	filmPressSelectorValue(t, sc, drain, "high")
}

func assertExecutorPresetScreen(t *testing.T, sc *uiScenario, width, height int) {
	// Preset selector screen: orchestration / reviewer / executor in that order.
	sel := sc.engine.ActiveSelector()
	if sel == nil || sel.SelectedValue() != "executor" {
		t.Fatalf("expected prompt preset selector preselecting executor, got %+v", sel)
	}
	sc.engine.RenderNow()
	frame := sc.engine.AgentFrame()
	termRows := escapeFilmstripTermRows(sc, height, width)
	assertPresetScreenOrder(t, frame.Visible, "orchestration", "reviewer", "executor")
	assertPresetScreenOrder(t, termRows, "orchestration", "reviewer", "executor")
	if !linesContain(termRows, "Role prompt (executor)") {
		t.Errorf("TermEmulator rows missing Role prompt title:\n%s", strings.Join(trimNonEmptyLines(termRows), "\n"))
	}
	sc.filmstrip().Capture("preset-list-executor-preselected", frame, "")
}

func acceptExecutorPresetAndCheckSaved(t *testing.T, sc *uiScenario, drain func()) {
	// Accept highlighted executor preset with Enter.
	subs := sc.app.subs
	sc.engine.SendKey(tui.KeyEnter)
	drain()
	role, ok := subs.cfg.Orchestrator.Roles["executor"]
	if !ok || role.ThinkingLevel != "high" || role.Model != config.ModelMain || !strings.Contains(role.Prompt, "Core loop") {
		t.Fatalf("executor role not persisted with preset prompt: %+v", role)
	}
	// Reload persisted config from temp home via cascade loader.
	loaded, err := subs.loader.Load()
	if err != nil || loaded.Orchestrator.Roles["executor"].Prompt != role.Prompt {
		t.Fatalf("executor preset prompt not persisted to disk config: err=%v", err)
	}
}

func removeExecutorWithDashConfirm(t *testing.T, sc *uiScenario, drain func()) {
	// Return to roles list with Esc on detail, then '-' on executor row.
	sc.engine.SendKey(tui.KeyEscape)
	drain()
	filmFocusValue(t, sc, "executor")
	sc.engine.SendKey("-")
	drain()
	if got := currentSelectorTitle(sc); !strings.Contains(got, "Remove role executor?") {
		t.Fatalf("'-' on executor did not open Remove role executor confirm, got %q", got)
	}
	filmPressSelectorValue(t, sc, drain, "yes")
	if _, still := sc.app.subs.cfg.Orchestrator.Roles["executor"]; still {
		t.Fatal("confirmed '-' delete did not remove executor role")
	}
}

func currentSelectorTitle(sc *uiScenario) string {
	sel := sc.engine.ActiveSelector()
	if sel == nil {
		return ""
	}
	lines := sel.Render(120)
	if len(lines) == 0 {
		return ""
	}
	return strings.TrimSpace(ansi.Strip(lines[0]))
}

func setupRolePresetScenario(t *testing.T, width, height int) *uiScenario {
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
		"legacy-coder": {Model: "m2", Provider: "p2", ThinkingLevel: "medium", Prompt: "legacy coder"},
	}
	inp := sc.editor
	subs.inputEditor = inp
	inp.SetOnSubmit(sc.app.makeSubmitHandler(sc.engine, sc.chat))
	return sc
}

func filmPressSelectorValue(t *testing.T, sc *uiScenario, drain func(), value string) {
	t.Helper()
	sel := sc.engine.ActiveSelector()
	if sel == nil {
		t.Fatalf("no active selector to choose %q (pendingInput=%v)", value, sc.app.pendingInput != nil)
	}
	filmFocusValue(t, sc, value)
	sc.engine.SendKey(tui.KeyEnter)
	drain()
}

func filmFocusValue(t *testing.T, sc *uiScenario, value string) {
	t.Helper()
	sel := sc.engine.ActiveSelector()
	if sel == nil {
		t.Fatalf("no active selector to focus %q", value)
	}
	items := sel.Items()
	curIdx, targetIdx := 0, -1
	for i, it := range items {
		if it.Value == sel.SelectedValue() {
			curIdx = i
		}
		if it.Value == value {
			targetIdx = i
		}
	}
	if targetIdx < 0 {
		var vals []string
		for _, it := range items {
			vals = append(vals, it.Value)
		}
		t.Fatalf("selector has no value %q (values=%v)", value, vals)
	}
	for i, steps := 0, (targetIdx-curIdx+len(items))%len(items); i < steps; i++ {
		sc.engine.SendKey(tui.KeyDown)
	}
	if got := sel.SelectedValue(); got != value {
		t.Fatalf("after Down keys SelectedValue = %q, want %q", got, value)
	}
}

func filmSubmitMainInput(t *testing.T, sc *uiScenario, drain func(), text string) {
	t.Helper()
	if sc.app.pendingInput == nil {
		t.Fatal("no pending main input to submit")
	}
	inp := sc.editor
	inp.SetText("")
	for _, r := range text {
		inp.HandleInput(string(r))
	}
	inp.HandleInput(tui.KeyEnter)
	drainFlashesToScenarioChat(sc)
	drain()
}

func assertPresetScreenOrder(t *testing.T, visible []string, labels ...string) {
	t.Helper()
	prev := -1
	for _, label := range labels {
		idx := -1
		for i, line := range visible {
			if strings.Contains(line, label+"  ") {
				idx = i
				break
			}
		}
		if idx < 0 {
			t.Errorf("screen missing label %q:\n%s", label, strings.Join(visible, "\n"))
			continue
		}
		if prev >= 0 && idx <= prev {
			t.Errorf("screen order violated at %q (line %d after %d):\n%s", label, idx, prev, strings.Join(visible, "\n"))
		}
		prev = idx
	}
}
