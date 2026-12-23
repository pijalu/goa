// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"gopkg.in/yaml.v3"
)

type defaultModelsFilm struct {
	t     *testing.T
	sc    *uiScenario
	drain func()
	ctx   core.Context
	w, h  int
}

func newDefaultModelsFilm(t *testing.T, width, height int) *defaultModelsFilm {
	t.Helper()
	sc := newUIScenario(t, width, height)
	subs := sc.app.subs
	homeDir := t.TempDir()
	t.Setenv("GOA_HOME", homeDir)
	subs.loader = config.NewCascadeLoader(t.TempDir(), "", nil)

	seedF3HomeConfigYAML(t, homeDir)
	loaded, err := subs.loader.Load()
	if err != nil {
		t.Fatalf("seed loader.Load: %v", err)
	}
	subs.cfg.Providers = loaded.Providers
	subs.cfg.Models = loaded.Models
	subs.cfg.ActiveProvider = loaded.ActiveProvider
	subs.cfg.ActiveModel = loaded.ActiveModel
	subs.cfg.Orchestrator = loaded.Orchestrator
	subs.inputEditor = sc.editor
	sc.editor.SetOnSubmit(sc.app.makeSubmitHandler(sc.engine, sc.chat))

	f := &defaultModelsFilm{t: t, sc: sc, w: width, h: height}
	f.ctx = coreContextForCommand(subs, sc.app)
	f.drain = directSelectorPump(sc, &f.ctx)
	return f
}

func seedF3HomeConfigYAML(t *testing.T, homeDir string) {
	t.Helper()
	orch := config.OrchestratorConfig{
		DefaultTemplate: "review",
		Templates: map[string]config.OrchestratorTemplate{
			"review": {
				Topology: config.OrchestratorTopologyHub,
				Roles: map[string]config.OrchestratorRole{
					"orchestrator": {Model: "m1", Provider: "p1", ThinkingLevel: "xhigh", Prompt: "coordinate"},
					"worker":       {Model: "m2", Provider: "p2", ThinkingLevel: "medium", Prompt: "implement"},
				},
			},
		},
	}
	payload := map[string]any{
		"active_provider": "p1",
		"active_model":    "m-main",
		"providers":       []config.ProviderConfig{{ID: "p1"}, {ID: "p2"}},
		"models": []config.ModelConfig{
			{ID: "m-main", ProviderID: "p1", Model: "wire-main"},
			{ID: "m1", ProviderID: "p1", Model: "wire-1"},
			{ID: "m2", ProviderID: "p2", Model: "wire-2"},
		},
		"orchestrator": orch,
	}
	data, err := yaml.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	goaDir := filepath.Join(homeDir, ".goa")
	if err := os.MkdirAll(goaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(goaDir, "config.yaml"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *defaultModelsFilm) renderRows() (visible []string, termRows []string) {
	f.sc.engine.RenderNow()
	return f.sc.engine.AgentFrame().Visible, escapeFilmstripTermRows(f.sc, f.h, f.w)
}

func (f *defaultModelsFilm) assertBothHave(label string, subs ...string) {
	f.t.Helper()
	visible, termRows := f.renderRows()
	joinedVis := strings.Join(visible, "\n")
	joinedTerm := strings.Join(termRows, "\n")
	for _, sub := range subs {
		if !strings.Contains(joinedVis, sub) {
			f.t.Errorf("%s: AgentFrame.Visible missing %q:\n%s", label, sub, joinedVis)
		}
		if !strings.Contains(joinedTerm, sub) {
			f.t.Errorf("%s: TermEmulator missing %q:\n%s", label, sub, joinedTerm)
		}
	}
	f.sc.filmstrip().Capture(label, f.sc.engine.AgentFrame(), "")
}

func (f *defaultModelsFilm) assertBothMissing(label string, subs ...string) {
	f.t.Helper()
	visible, termRows := f.renderRows()
	joinedVis := strings.Join(visible, "\n")
	joinedTerm := strings.Join(termRows, "\n")
	for _, sub := range subs {
		if strings.Contains(joinedVis, sub) {
			f.t.Errorf("%s: AgentFrame.Visible unexpectedly has %q", label, sub)
		}
		if strings.Contains(joinedTerm, sub) {
			f.t.Errorf("%s: TermEmulator unexpectedly has %q", label, sub)
		}
	}
}

func (f *defaultModelsFilm) startConfigAndOpenDefaultPicker() {
	f.t.Helper()
	f.sc.engine.ApplySync(func() {
		if err := (&commands.ConfigCommand{}).Run(f.ctx, nil); err != nil {
			f.t.Fatalf("ConfigCommand.Run: %v", err)
		}
	})
	f.drain()
	filmPressSelectorValue(f.t, f.sc, f.drain, "orchestrator")
	if got := currentSelectorTitle(f.sc); got != "Orchestrator settings:" {
		f.t.Fatalf("expected Orchestrator settings, got %q", got)
	}
	filmPressSelectorValue(f.t, f.sc, f.drain, "templates")
	if got := currentSelectorTitle(f.sc); got != "Orchestrator templates:" {
		f.t.Fatalf("expected Orchestrator templates, got %q", got)
	}
	filmPressSelectorValue(f.t, f.sc, f.drain, "__default__")
	if got := currentSelectorTitle(f.sc); got != "Default template:" {
		f.t.Fatalf("expected Default template picker, got %q", got)
	}
	f.assertBothHave("default-template-customized-row", "Default template:", "customized", "(none)")
}

func (f *defaultModelsFilm) driveBulkMainAndRoleEdits() {
	f.t.Helper()
	filmPressSelectorValue(f.t, f.sc, f.drain, ":customized")
	if got := currentSelectorTitle(f.sc); got != "Customize models (review):" {
		f.t.Fatalf("customized did not open wizard on base review: %q", got)
	}
	f.assertBothHave("bindings-hub-initial", "Customize models (review):", "same as default for all roles", "Review & save…")

	// Bulk same-as-default via real keys: every role row shows main, no p1/ or p2/ binding.
	filmPressSelectorValue(f.t, f.sc, f.drain, ":all_main")
	if got := currentSelectorTitle(f.sc); got != "Customize models (review):" {
		f.t.Fatalf("bulk all_main left bindings hub: %q", got)
	}
	f.assertBothHave("after-all-main-bulk", "Customize models (review):")
	f.assertBothMissing("after-all-main-bulk", "p2/m2")

	// Custom per-role model (m2 on p2) + thinking level (high) via Down/Enter keys.
	filmPressSelectorValue(f.t, f.sc, f.drain, "role:worker")
	if got := currentSelectorTitle(f.sc); got != "Role model (worker):" {
		f.t.Fatalf("expected Role model (worker), got %q", got)
	}
	filmPressSelectorValue(f.t, f.sc, f.drain, "m2")
	filmPressSelectorValue(f.t, f.sc, f.drain, "high")
	f.assertBothHave("worker-custom-binding", "Customize models (review):", "p2/m2")

	// Orchestrator uses main (same as default) explicitly with thinking level high.
	filmPressSelectorValue(f.t, f.sc, f.drain, "role:orchestrator")
	filmPressSelectorValue(f.t, f.sc, f.drain, config.ModelMain)
	filmPressSelectorValue(f.t, f.sc, f.drain, "high")
	f.assertBothHave("mixed-main-and-p2m2-bindings", "Customize models (review):", "p2/m2")
}

func (f *defaultModelsFilm) reviewAndSaveAsNewDefault() {
	f.t.Helper()
	filmPressSelectorValue(f.t, f.sc, f.drain, ":review")
	got := currentSelectorTitle(f.sc)
	if !strings.HasPrefix(got, "Review & save models (review):") {
		f.t.Fatalf("expected Review & save models title, got %q", got)
	}
	// Multiline review summary must appear verbatim on BOTH AgentFrame and TermEmulator.
	f.assertBothHave("review-multiline-summary", "orchestrator: main · high", "worker: p2/m2 · high", "Save as new template & set default")

	filmPressSelectorValue(f.t, f.sc, f.drain, ":save_new_default")
	if f.sc.app.pendingInput == nil {
		f.t.Fatal("save as new did not open Template ID main input")
	}
	if f.sc.engine.ActiveSelector() != nil {
		f.t.Fatal("selector overlay still open on top of Template ID main input")
	}
	filmSubmitMainInput(f.t, f.sc, f.drain, "My Default Models")
	drainFlashesToScenarioChat(f.sc)
	if got := currentSelectorTitle(f.sc); got != "Orchestrator templates:" {
		f.t.Fatalf("after save expected Orchestrator templates page, got %q", got)
	}
	f.assertBothHave("after-custom-default-saved", "Orchestrator templates:", "My Default Models")
}

func (f *defaultModelsFilm) assertPersistedCustomDefault() {
	f.t.Helper()
	oCfg := f.sc.app.subs.cfg.Orchestrator
	tmpl, ok := oCfg.Templates["My Default Models"]
	if !ok {
		f.t.Fatalf("My Default Models missing in live Templates: %+v", oCfg.Templates)
	}
	if oCfg.DefaultTemplate != "My Default Models" || tmpl.Topology != config.OrchestratorTopologyHub {
		f.t.Fatalf("live default/template topology wrong: default=%q topo=%q", oCfg.DefaultTemplate, tmpl.Topology)
	}
	w := tmpl.Roles["worker"]
	if w.Model != "m2" || w.Provider != "p2" || w.ThinkingLevel != "high" {
		f.t.Errorf("persisted worker binding wrong: %+v", w)
	}
	orc := tmpl.Roles["orchestrator"]
	if orc.Model != config.ModelMain || orc.Provider != "" || orc.ThinkingLevel != "high" {
		f.t.Errorf("persisted orchestrator main binding wrong (provider must be cleared): %+v", orc)
	}
	f.assertSourceAndSessionUntouchedAndDiskReload()
}

func (f *defaultModelsFilm) assertSourceAndSessionUntouchedAndDiskReload() {
	f.t.Helper()
	f.assertSourceAndSessionUntouched()
	f.assertDiskReloadMatchesCustomDefault()
}

func (f *defaultModelsFilm) assertSourceAndSessionUntouched() {
	f.t.Helper()
	subs := f.sc.app.subs
	src := subs.cfg.Orchestrator.Templates["review"]
	if src.Roles["orchestrator"].Model != "m1" || src.Roles["orchestrator"].ThinkingLevel != "xhigh" ||
		src.Roles["worker"].ThinkingLevel != "medium" {
		f.t.Errorf("source review template mutated by wizard: %+v", src.Roles)
	}
	if subs.cfg.ActiveModel != "m-main" || subs.cfg.ActiveProvider != "p1" {
		f.t.Errorf("active session model/provider mutated: %q/%q", subs.cfg.ActiveModel, subs.cfg.ActiveProvider)
	}
}

func (f *defaultModelsFilm) assertDiskReloadMatchesCustomDefault() {
	f.t.Helper()
	disk, err := f.sc.app.subs.loader.Load()
	if err != nil {
		f.t.Fatalf("reload home config from disk: %v", err)
	}
	diskTmpl, ok := disk.Orchestrator.Templates["My Default Models"]
	if !ok || disk.Orchestrator.DefaultTemplate != "My Default Models" {
		f.t.Fatalf("disk reload missing persisted default template: default=%q ok=%v", disk.Orchestrator.DefaultTemplate, ok)
	}
	if diskTmpl.Roles["worker"].Model != "m2" || diskTmpl.Roles["worker"].Provider != "p2" ||
		diskTmpl.Roles["orchestrator"].Model != config.ModelMain || diskTmpl.Roles["orchestrator"].Provider != "" {
		f.t.Errorf("disk reload role bindings mismatch: %+v", diskTmpl.Roles)
	}
}

// F3 Rule-5 filmstrip: real keys through /config → Orchestrator → Templates →
// Default template → customized → same as default for all roles → per-role
// m2/p2 + high and main + high → Review & save… multiline summary (verified on
// AgentFrame.Visible and TermEmulator replay of raw ANSI) → save as free-form
// template "My Default Models" + set as default_template → persisted on disk,
// source template and active session model untouched.
func TestOrchestrateDefaultModelsCustomized_Filmstrip(t *testing.T) {
	for _, width := range []int{110, 153} {
		t.Run(fmt.Sprintf("width=%d", width), func(t *testing.T) {
			f := newDefaultModelsFilm(t, width, 48)
			f.startConfigAndOpenDefaultPicker()
			f.driveBulkMainAndRoleEdits()
			f.reviewAndSaveAsNewDefault()
			f.assertPersistedCustomDefault()
			t.Logf("filmstrip width=%d:\n%s", width, f.sc.filmstrip().Render())
		})
	}
}
