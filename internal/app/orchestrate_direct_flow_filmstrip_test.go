// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/tui"
)

// filmstripDirectBuilder builds a real orchestrator.Runtime backed by in-memory
// fake agent handles (no network) and records the resolved config it received.
type filmstripDirectBuilder struct {
	gotCfg config.OrchestratorConfig
	called bool
}

func (b *filmstripDirectBuilder) NewRuntime(cfg config.OrchestratorConfig, rootDir string) (*orchestrator.Runtime, error) {
	b.called = true
	b.gotCfg = cfg
	factory := func(role, model string, _ orchestrator.AcquireOptions) (*orchestrator.AgentHandle, error) {
		h := orchestrator.NewAgentHandle("", role, model)
		h.Run = func(_ context.Context, _ string) error {
			h.AppendMessage("FINAL: simulated completion from " + role)
			return nil
		}
		return h, nil
	}
	return orchestrator.NewRuntime(cfg, orchestrator.NewBoundedAgentPool(cfg, factory), nil, rootDir)
}

func setupDirectFlowUIScenario(t *testing.T, width int) *uiScenario {
	t.Helper()
	sc := newUIScenario(t, width, 36)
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
	subs.cfg.Orchestrator.Templates = map[string]config.OrchestratorTemplate{
		"review": {
			Topology: "hub",
			Roles: map[string]config.OrchestratorRole{
				"orchestrator": {Model: "m2", Provider: "p2"},
				"worker":       {Model: "m2", Provider: "p2"},
			},
		},
	}
	return sc
}

// directSelectorPump replaces the async selector delivery goroutine with a
// deterministic single-goroutine pump over real tui.Selector overlays.
func directSelectorPump(sc *uiScenario, ctx *core.Context) func() {
	type selReq struct {
		ch <-chan string
		cb func(string, bool)
	}
	var queue []selReq
	ctx.SelectOptionFunc = func(title string, opts []tui.SelectorItem, current string, cb func(string, bool)) {
		queue = append(queue, selReq{ch: sc.engine.ShowSelector(title, opts, current), cb: cb})
	}
	return func() {
		for len(queue) > 0 {
			select {
			case v, ok := <-queue[0].ch:
				req := queue[0]
				queue = queue[1:]
				req.cb(v, ok && v != "")
			default:
				return
			}
		}
	}
}

func drainFlashesToScenarioChat(sc *uiScenario) {
	subs := sc.app.subs
	for {
		select {
		case ev := <-subs.events.Chat:
			if ev.Flash != nil {
				txt := strings.TrimSpace(ev.Flash.Text)
				sc.engine.ApplySync(func() { sc.chat.AddSystemMessage(txt) })
			}
		default:
			return
		}
	}
}

func TestOrchestrateDirectFlow_Filmstrip(t *testing.T) {
	for _, width := range []int{80, 153} {
		t.Run(fmt.Sprintf("width=%d", width), func(t *testing.T) {
			sc := setupDirectFlowUIScenario(t, width)
			subs := sc.app.subs
			film := sc.filmstrip()
			sc.engine.ApplySync(func() { sc.chat.AddUserMessage("Let's run a structured orchestration") })
			sc.engine.RenderNow()
			film.Capture("before-orchestrate", sc.engine.AgentFrame(), "")

			ctx := coreContextForCommand(subs, sc.app)
			drain := directSelectorPump(sc, &ctx)
			inp := sc.editor
			subs.inputEditor = inp
			inp.SetOnSubmit(sc.app.makeSubmitHandler(sc.engine, sc.chat))

			fb := &filmstripDirectBuilder{}
			cmd := &commands.OrchestrateCommand{Builder: fb, Active: orchestrator.NewActiveRuntime(), RootDir: t.TempDir()}
			t.Cleanup(func() {
				if rt := cmd.Active.Get(); rt != nil {
					rt.Cancel()
				}
			})

			runDirectPickerToRunStages(t, sc, inp, drain, cmd, ctx, fb, film)
			assertDirectRunConfig(t, fb, subs)

			runManageMenuFilmstripStage(t, sc, drain, cmd, ctx, film)
			t.Logf("filmstrip width=%d:\n%s", width, film.Render())
		})
	}
}

func captureStage(film *tui.Filmstrip, sc *uiScenario, label string) tui.AgentFrame {
	sc.engine.RenderNow()
	frame := sc.engine.AgentFrame()
	film.Capture(label, frame, sc.status.Text())
	return frame
}

func runDirectPickerToRunStages(t *testing.T, sc *uiScenario, inp *tui.Editor, drain func(), cmd *commands.OrchestrateCommand, ctx core.Context, fb *filmstripDirectBuilder, film *tui.Filmstrip) {
	t.Helper()
	sc.engine.ApplySync(func() {
		if err := cmd.Run(ctx, nil); err != nil {
			t.Errorf("Run(nil) error: %v", err)
		}
	})
	drain()
	pickFrame := captureStage(film, sc, "template-picker")
	for _, want := range []string{"Orchestration template:", "default", "review", "Legacy roles"} {
		if !frameContains(pickFrame, want) {
			t.Errorf("template picker frame missing %q:\n%s", want, pickFrame.Dump())
		}
	}
	if frameContains(pickFrame, "Orchestrate manage:") {
		t.Errorf("bare /orchestrate opened management menu instead of direct flow:\n%s", pickFrame.Dump())
	}

	sc.engine.SendKey(tui.KeyEnter)
	drain()
	objFrame := captureStage(film, sc, "objective-prompt")
	// normalizeEditorTitle strips trailing colon for the titled border (┠ Objective ┠).
	if !frameContains(objFrame, "Objective") || inp.Title() != "Objective" {
		t.Errorf("Objective prompt not visible in editor title:\n%s", objFrame.Dump())
	}
	if sc.app.pendingInput == nil {
		t.Fatal("pendingInput not registered on app after template selection")
	}

	inp.SetText("")
	for _, r := range "Add rate limiting to auth endpoints" {
		inp.HandleInput(string(r))
	}
	inp.HandleInput(tui.KeyEnter)
	drainFlashesToScenarioChat(sc)
	drain()
	runFrame := captureStage(film, sc, "run-started")
	if !frameContains(runFrame, "Started orchestration") {
		t.Errorf("started-orchestration confirmation missing from terminal frame:\n%s", runFrame.Dump())
	}
}

func assertDirectRunConfig(t *testing.T, fb *filmstripDirectBuilder, subs *subsystems) {
	t.Helper()
	if !fb.called {
		t.Fatal("bare default flow did not build a runtime")
	}
	if fb.gotCfg.Defaults.EntryRole != "orchestrator" || fb.gotCfg.Defaults.Topology != "hub" {
		t.Errorf("run defaults wrong: %+v", fb.gotCfg.Defaults)
	}
	for _, role := range []string{"orchestrator", "executor", "reviewer"} {
		r := fb.gotCfg.Roles[role]
		if r.Model != "m-main" || r.Provider != "p1" {
			t.Errorf("role %q expected resolved main m-main/p1, got %+v", role, r)
		}
	}
	if subs.cfg.ActiveModel != "m-main" || subs.cfg.ActiveProvider != "p1" {
		t.Errorf("active session model/provider mutated: %q/%q", subs.cfg.ActiveModel, subs.cfg.ActiveProvider)
	}
	if _, leaked := subs.cfg.Orchestrator.Templates["default"]; leaked {
		t.Error("built-in default leaked into live user Templates map")
	}
}

func screenLineIndexOf(visible []string, substr string) int {
	for i, line := range visible {
		if strings.Contains(line, substr) {
			return i
		}
	}
	return -1
}

func assertManageMenuScreenOrder(t *testing.T, visible []string) {
	t.Helper()
	prev := -1
	for _, want := range []string{"Orchestrate manage:", "› new", "templates", "roles", "request role (entry_role)", "resume", "list", "delete", "browser"} {
		idx := screenLineIndexOf(visible, want)
		if idx < 0 {
			t.Errorf("manage screen missing %q:\n%s", want, strings.Join(visible, "\n"))
			continue
		}
		if prev >= 0 && idx <= prev {
			t.Errorf("manage screen order violated at %q (line %d after %d):\n%s", want, idx, prev, strings.Join(visible, "\n"))
		}
		prev = idx
	}
}

func runManageMenuFilmstripStage(t *testing.T, sc *uiScenario, drain func(), cmd *commands.OrchestrateCommand, ctx core.Context, film *tui.Filmstrip) {
	t.Helper()
	sc.engine.ApplySync(func() {
		if err := cmd.Run(ctx, []string{"manage"}); err != nil {
			t.Errorf("Run(manage) error: %v", err)
		}
	})
	drain()
	mgmtFrame := captureStage(film, sc, "manage-menu")
	assertManageMenuScreenOrder(t, mgmtFrame.Visible)
	for _, want := range []string{"Orchestrate manage:", "templates", "roles", "entry_role", "browser"} {
		if !frameContains(mgmtFrame, want) {
			t.Errorf("manage menu frame missing %q:\n%s", want, mgmtFrame.Dump())
		}
	}
	sc.engine.SendKey(tui.KeyEscape)
	drain()
	sc.engine.RenderNow()
	if sc.engine.ActiveSelector() != nil {
		t.Errorf("Escape did not close management selector overlay")
	}
}
