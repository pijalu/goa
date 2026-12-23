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

type freeformFilmstrip struct {
	t          *testing.T
	sc         *uiScenario
	ctx        core.Context
	drain      func()
	cmd        *commands.OrchestrateCommand
	fb         *filmstripDirectBuilder
	router     *core.CommandRouter
	baseSubmit func(string)
	submitted  string
	w, h       int
}

func newFreeformFilmstrip(t *testing.T, width, height int) *freeformFilmstrip {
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
	subs.cfg.Orchestrator.Templates = map[string]config.OrchestratorTemplate{
		"My orchestrator": {
			Topology: "fanout",
			Roles: map[string]config.OrchestratorRole{
				"orchestrator": {Model: "m2", Provider: "p2"},
				"reviewer":     {Model: "m2", Provider: "p2"},
			},
		},
		"Équipe QA": {
			Topology: "hub",
			Roles: map[string]config.OrchestratorRole{
				"orchestrator": {Model: config.ModelMain},
				"worker":       {Model: config.ModelMain},
			},
		},
	}

	fb := &filmstripDirectBuilder{}
	cmd := &commands.OrchestrateCommand{Builder: fb, Active: orchestrator.NewActiveRuntime(), RootDir: t.TempDir()}
	t.Cleanup(func() {
		if rt := cmd.Active.Get(); rt != nil {
			rt.Cancel()
		}
	})
	reg := core.NewCommandRegistry()
	if err := reg.Register(cmd); err != nil {
		t.Fatalf("register orchestrate: %v", err)
	}
	ctx := coreContextForCommand(subs, sc.app)
	f := &freeformFilmstrip{
		t: t, sc: sc, ctx: ctx, cmd: cmd, fb: fb,
		router:     core.NewCommandRouter(reg, core.NewDocEngine(reg)),
		baseSubmit: sc.app.makeSubmitHandler(sc.engine, sc.chat),
		w:          width,
		h:          height,
	}
	f.drain = directSelectorPump(sc, &f.ctx)
	f.wireMainEditor()
	return f
}

func (f *freeformFilmstrip) wireMainEditor() {
	subs := f.sc.app.subs
	inp := f.sc.editor
	subs.inputEditor = inp
	cmdCompleter := tui.NewCommandCompleter([]string{"/orchestrate"}, map[string]string{"/orchestrate": f.cmd.ShortHelp()})
	cmdCompleter.SetArgCompleter(func(cmdName, argPrefix string) []tui.Completion {
		if cmdName != "/orchestrate" {
			return nil
		}
		comps := f.cmd.CompleteArgs(f.ctx, argPrefix)
		out := make([]tui.Completion, len(comps))
		for i, c := range comps {
			out[i] = tui.Completion{Value: c.Value, Description: c.Description}
		}
		return out
	})
	inp.SetCompleter(tui.NewCombinedCompleter(cmdCompleter, tui.NewFileCompleter(f.t.TempDir())))
	inp.SetText("")
	inp.SetOnSubmit(f.onSubmit)
}

func (f *freeformFilmstrip) onSubmit(text string) {
	if f.sc.app.pendingInput != nil {
		f.baseSubmit(text)
		return
	}
	f.submitted = text
	res := f.router.Parse(text)
	if res == nil || res.Command == nil {
		f.t.Errorf("router.Parse(%q) did not resolve a command", text)
		return
	}
	if err := res.Command.Run(f.ctx, res.Args); err != nil {
		f.t.Errorf("Run(%q) error: %v", res.Args, err)
	}
}

func (f *freeformFilmstrip) typeRunes(text string) {
	for _, r := range text {
		f.sc.editor.HandleInput(string(r))
	}
}

func (f *freeformFilmstrip) renderAndAssertLine(stage, want string) {
	f.t.Helper()
	f.sc.engine.RenderNow()
	frame := f.sc.engine.AgentFrame()
	termRows := escapeFilmstripTermRows(f.sc, f.h, f.w)
	if !frameContains(frame, want) {
		f.t.Errorf("%s: AgentFrame missing %q:\n%s", stage, want, frame.Dump())
	}
	foundTerm := false
	for _, line := range termRows {
		if strings.Contains(line, want) {
			foundTerm = true
			break
		}
	}
	if !foundTerm {
		f.t.Errorf("%s: TermEmulator missing %q:\n%s", stage, want, strings.Join(termRows, "\n"))
	}
	f.sc.filmstrip().Capture(stage, frame, "")
}

func (f *freeformFilmstrip) completeSpacedTemplate() {
	f.typeRunes("/orchestrate:template:My ")
	if !f.sc.editor.AutoCompActive() {
		f.t.Fatal("auto-completion popup did not open after space in template ID")
	}
	f.renderAndAssertLine("popup-after-space", "template:My orchestrator")

	f.typeRunes("orche")
	f.sc.editor.HandleInput(tui.KeyTab)
	const wantLine = "/orchestrate:template:My orchestrator"
	if got := f.sc.editor.Text(); got != wantLine {
		f.t.Fatalf("editor buffer after Tab = %q, want %q", got, wantLine)
	}
	f.renderAndAssertLine("completed-across-space", wantLine)

	f.sc.editor.HandleInput(tui.KeyEnter)
	f.drain()
	if f.submitted != wantLine {
		f.t.Fatalf("submitted line = %q, want %q", f.submitted, wantLine)
	}
}

func (f *freeformFilmstrip) submitObjectiveAndAssertRun() {
	if f.sc.app.pendingInput == nil || f.sc.editor.Title() != "Objective" {
		f.t.Fatalf("expected Objective prompt after spaced template command, pending=%v title=%q",
			f.sc.app.pendingInput != nil, f.sc.editor.Title())
	}
	filmSubmitMainInput(f.t, f.sc, f.drain, "Ship free-form template IDs")
	if !f.fb.called {
		f.t.Fatal("spaced template command did not build a runtime")
	}
	rev := f.fb.gotCfg.Roles["reviewer"]
	if f.fb.gotCfg.Defaults.Topology != "fanout" || rev.Model != "m2" || rev.Provider != "p2" {
		f.t.Fatalf("runtime built with wrong template config (want My orchestrator fanout/m2): topo=%q reviewer=%+v",
			f.fb.gotCfg.Defaults.Topology, rev)
	}
	if f.sc.app.subs.cfg.ActiveModel != "m-main" || f.sc.app.subs.cfg.ActiveProvider != "p1" {
		f.t.Errorf("active session model/provider mutated: %q/%q",
			f.sc.app.subs.cfg.ActiveModel, f.sc.app.subs.cfg.ActiveProvider)
	}
	f.renderAndAssertLine("run-started", "Started orchestration")
}

// F2 Rule-5 filmstrip: types a spaced template command into the real main editor
// (production CombinedCompleter wiring with the real OrchestrateCommand argument
// completer), verifies the auto-popup on BOTH AgentFrame.Visible and TermEmulator
// replay of raw ANSI, completes across the space with Tab without duplication,
// submits with Enter through a real core.CommandRouter, and verifies the run
// starts with the spaced template's config (not built-in default).
func TestOrchestrateFreeFormTemplateID_CompletionFilmstrip(t *testing.T) {
	for _, width := range []int{100, 153} {
		t.Run(fmt.Sprintf("width=%d", width), func(t *testing.T) {
			f := newFreeformFilmstrip(t, width, 40)
			f.completeSpacedTemplate()
			f.submitObjectiveAndAssertRun()
			t.Logf("filmstrip width=%d:\n%s", width, f.sc.filmstrip().Render())
		})
	}
}
