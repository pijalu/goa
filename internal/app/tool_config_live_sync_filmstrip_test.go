// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/tui"
)

type toolSyncFilmRig struct {
	t          *testing.T
	subs       *subsystems
	sc         *uiScenario
	cfg        *config.Config
	projectDir string
	film       *tui.Filmstrip
}

type toolSyncSurfaceWant struct {
	agent       bool
	rr          bool
	dt          bool
	agentDriven bool
	providerID  string
	modelID     string
}

type toolSyncModalState struct {
	overlayTotal int
	overlayCap   int
	activeSel    bool
	pending      bool
	editorText   string
	frameText    string
}

func toolSyncFilmConfig() *config.Config {
	prov := string(provider.ProviderCustom)
	api := string(provider.ApiOpenAICompletions)
	cfg := &config.Config{
		Providers: []config.ProviderConfig{
			{ID: "prov-alpha", Name: "Prov Alpha", Provider: prov, API: api, Endpoint: "http://127.0.0.1:1"},
			{ID: "prov-beta", Name: "Prov Beta", Provider: prov, API: api, Endpoint: "http://127.0.0.1:1"},
		},
		Models: []config.ModelConfig{
			{ID: "model-alpha", Name: "Alpha", ProviderID: "prov-alpha", Model: "model-alpha-api"},
			{ID: "model-alpha-alt", Name: "Alpha Alt", ProviderID: "prov-alpha", Model: "model-alpha-alt-api"},
			{ID: "model-beta", Name: "Beta", ProviderID: "prov-beta", Model: "model-beta-api"},
		},
		ActiveProvider: "prov-alpha",
		ActiveModel:    "model-alpha",
	}
	cfg.Tools.Enabled.Agent = true
	cfg.Tools.Enabled.RequestReview = false
	cfg.Tools.Enabled.DelegateTo = false
	return cfg
}

func startToolSyncSession(t *testing.T, subs *subsystems, cfg *config.Config) {
	t.Helper()
	mdl, err := subs.providerMgr.ResolveActiveModel()
	if err != nil {
		t.Fatalf("ResolveActiveModel: %v", err)
	}
	if _, err := subs.agentMgr.StartSession(mdl, subs.providerMgr.BuildStreamOptions(), "BASE-SYSTEM", subs.toolRegistry.All(), cfg); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
}

func attachToolSyncSubsToScenario(t *testing.T, subs *subsystems, sc *uiScenario) {
	t.Helper()
	old := sc.app.subs
	subs.chat = sc.chat
	subs.statusMsg = sc.status
	subs.footer = sc.footer
	subs.goalBubble = old.goalBubble
	subs.steeringChrome = old.steeringChrome
	subs.agentRegistry = old.agentRegistry
	subs.tuiEngine = sc.engine
	subs.inputEditor = sc.editor
	sc.app.subs = subs

	sc.editor.SetMaxLines(3)
	sc.editor.SetTUI(sc.engine)
	sc.app.attachInputHandlers(sc.editor, sc.engine)
	sc.editor.SetOnSubmit(sc.app.makeSubmitHandler(sc.engine, sc.chat))
	sc.engine.SetFocus(sc.editor)
	sc.engine.OnStopRequest = func() {}
	sc.app.commandCancel = func() {}
	sc.engine.RunLoops()
	t.Cleanup(func() {
		sc.engine.ApplySync(func() {
			if sc.app.pendingInput != nil {
				sc.app.cancelPendingMainInput()
			}
		})
	})
}

func bootToolSyncFilmRig(t *testing.T) *toolSyncFilmRig {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GOA_HOME", home)
	t.Setenv("USERPROFILE", home)

	projectDir := t.TempDir()
	cfg := toolSyncFilmConfig()
	loader := config.NewCascadeLoader(projectDir, "", nil)
	loader.SetDiagnosticSink(func(config.Diagnostic) {})
	if err := loader.SaveHomeProvidersAndModels(cfg); err != nil {
		t.Fatalf("seed home providers/models: %v", err)
	}
	if err := loader.SaveHomeFieldValue([]string{"active_provider"}, cfg.ActiveProvider); err != nil {
		t.Fatalf("seed active_provider: %v", err)
	}
	if err := loader.SaveHomeFieldValue([]string{"active_model"}, cfg.ActiveModel); err != nil {
		t.Fatalf("seed active_model: %v", err)
	}

	subs := InitSubsystems(cfg, loader, projectDir, RuntimeOptions{Plain: true, NoPlugins: true, NoMemory: true})
	if subs.agentMgr == nil || subs.cmdRouter == nil || subs.agentPool == nil || subs.toolRegistry == nil {
		t.Fatalf("InitSubsystems missing core pieces: agentMgr=%v cmdRouter=%v pool=%v reg=%v",
			subs.agentMgr != nil, subs.cmdRouter != nil, subs.agentPool != nil, subs.toolRegistry != nil)
	}
	if subs.agentMgr.CurrentAgent() == nil {
		startToolSyncSession(t, subs, cfg)
	}
	sc := newUIScenario(t, 120, 40)
	attachToolSyncSubsToScenario(t, subs, sc)
	return &toolSyncFilmRig{t: t, subs: subs, sc: sc, cfg: cfg, projectDir: projectDir, film: sc.filmstrip()}
}

func (r *toolSyncFilmRig) submitLine(line string) {
	r.t.Helper()
	var typed string
	r.sc.engine.ApplySync(func() {
		r.sc.editor.SetText("")
		r.sc.engine.SetFocus(r.sc.editor)
		for _, ch := range line {
			r.sc.engine.SendKey(string(ch))
		}
		typed = r.sc.editor.Text()
	})
	if typed != line {
		r.t.Fatalf("editor text before Enter = %q, want %q (keys did not reach editor)", typed, line)
	}
	r.sc.engine.ApplySync(func() { r.sc.engine.SendKey(tui.KeyEnter) })
	r.sc.engine.ApplySync(func() {})
}

func (r *toolSyncFilmRig) modalState() toolSyncModalState {
	r.t.Helper()
	r.sc.engine.RenderNow()
	var s toolSyncModalState
	r.sc.engine.ApplySync(func() {
		a := r.sc.app
		s.pending = a.pendingInput != nil
		s.editorText = r.sc.editor.Text()
		f := r.sc.engine
		v := reflect.ValueOf(f).Elem().FieldByName("overlayStack")
		s.overlayTotal = v.Len()
		for i := 0; i < v.Len(); i++ {
			if v.Index(i).Elem().FieldByName("opts").FieldByName("CaptureInput").Bool() {
				s.overlayCap++
			}
		}
		s.activeSel = f.ActiveSelector() != nil
		s.frameText = strings.Join(f.AgentFrame().Visible, "\n")
	})
	return s
}

func (r *toolSyncFilmRig) assertNoRejectionFlashes(label string) {
	r.t.Helper()
	if r.subs.events == nil {
		return
	}
	for {
		select {
		case ev := <-r.subs.events.Chat:
			if ev.Flash != nil && strings.Contains(ev.Flash.Text, "Rejected") {
				r.t.Errorf("%s: command emitted rejection flash: %s", label, ev.Flash.Text)
			}
		default:
			return
		}
	}
}

func (r *toolSyncFilmRig) assertCleanFrame(label string) string {
	r.t.Helper()
	r.assertNoRejectionFlashes(label)
	s := r.modalState()
	if s.overlayTotal != 0 || s.overlayCap != 0 || s.activeSel || s.pending {
		r.t.Fatalf("%s: expected no stacked overlays/prompts, got total=%d cap=%d sel=%v pending=%v\n%s",
			label, s.overlayTotal, s.overlayCap, s.activeSel, s.pending, s.frameText)
	}
	if strings.Contains(r.sc.status.Text(), "Rejected") {
		r.t.Fatalf("%s: command was rejected: %q", label, r.sc.status.Text())
	}
	r.film.Capture(label, r.sc.engine.AgentFrame(), r.sc.status.Text())
	return s.frameText
}

func agentPushedToolSet(am *core.AgentManager) map[string]bool {
	out := map[string]bool{}
	if am == nil || am.CurrentAgent() == nil {
		return out
	}
	for _, tl := range am.CurrentAgent().Tools() {
		out[tl.Schema().Name] = true
	}
	return out
}

func (r *toolSyncFilmRig) assertRegistryAndGates(w toolSyncSurfaceWant) {
	r.t.Helper()
	for _, tc := range []struct {
		name string
		want bool
	}{{"agent", w.agent}, {"request_review", w.rr}, {"delegate_to", w.dt}} {
		if _, ok := r.subs.toolRegistry.Get(tc.name); ok != tc.want {
			r.t.Errorf("registry presence of %q = %v, want %v", tc.name, ok, tc.want)
		}
	}
	assertToolInRegistry(r.t, r.subs, "request_review", r.subs.requestReviewTool, w.rr)
	assertToolInRegistry(r.t, r.subs, "delegate_to", r.subs.delegateTool, w.dt)
	if got := appReviewGateEnabled(r.subs.requestReviewTool); got != w.rr {
		r.t.Errorf("request_review gate = %v, want %v", got, w.rr)
	}
	if got := appDelegateGateEnabled(r.subs.delegateTool); got != w.dt {
		r.t.Errorf("delegate_to gate = %v, want %v", got, w.dt)
	}
}

func (r *toolSyncFilmRig) assertPushedAndPrompt(w toolSyncSurfaceWant) {
	r.t.Helper()
	pushed := agentPushedToolSet(r.subs.agentMgr)
	for _, tc := range []struct {
		name string
		want bool
	}{{"agent", w.agent}, {"request_review", w.rr}, {"delegate_to", w.dt}} {
		if pushed[tc.name] != tc.want {
			r.t.Errorf("pushed agent tools contain %q = %v, want %v", tc.name, pushed[tc.name], tc.want)
		}
	}
	sp := r.subs.agentMgr.SystemPrompt()
	if got, want := strings.Contains(sp, "request_review"), w.agentDriven && w.rr; got != want {
		r.t.Errorf("system prompt request_review mention = %v, want %v\nprompt:\n%s", got, want, sp)
	}
	if got, want := strings.Contains(sp, "delegate_to"), w.agentDriven && w.dt; got != want {
		r.t.Errorf("system prompt delegate_to mention = %v, want %v\nprompt:\n%s", got, want, sp)
	}
}

func assertFilmstripLiveActivePair(t *testing.T, live *config.Config, w toolSyncSurfaceWant) {
	t.Helper()
	if live == nil || live.ActiveProvider != w.providerID || live.ActiveModel != w.modelID {
		t.Errorf("live cfg active = %+v, want %s/%s", live, w.providerID, w.modelID)
	}
}

func (r *toolSyncFilmRig) assertModelAndPool(w toolSyncSurfaceWant) {
	r.t.Helper()
	// MG6: authoritative live config is subs.liveConfig() (immutable cfgStore
	// snapshots); the static boot r.cfg pointer is never swapped by transactions.
	assertFilmstripLiveActivePair(r.t, r.subs.liveConfig(), w)
	pCfg, _ := r.subs.providerMgr.Active()
	if pCfg == nil || pCfg.ID != w.providerID {
		r.t.Errorf("providerMgr active = %+v, want provider %s", pCfg, w.providerID)
	}
	wantMdl, err := r.subs.providerMgr.ResolveActiveModel()
	if err != nil {
		r.t.Fatalf("ResolveActiveModel: %v", err)
	}
	cur := r.subs.agentMgr.CurrentAgent()
	if cur == nil {
		r.t.Fatal("CurrentAgent is nil")
	}
	if cur.Model().ID != wantMdl.ID || wantMdl.ID == "" {
		r.t.Errorf("agent model = %+v, want ResolveActiveModel ID %q", cur.Model(), wantMdl.ID)
	}
	pc := r.subs.agentPool.GoaConfig()
	if pc == nil || pc.ActiveModel != w.modelID || pc.ActiveProvider != w.providerID {
		r.t.Errorf("pool GoaConfig active = %+v, want %s/%s", pc, w.providerID, w.modelID)
	}
}

func (r *toolSyncFilmRig) step(label, line string, want toolSyncSurfaceWant) string {
	r.t.Helper()
	r.submitLine(line)
	surfaceLabel := label + "-surfaces"
	r.assertRegistryAndGates(want)
	r.assertPushedAndPrompt(want)
	r.assertModelAndPool(want)
	return r.assertCleanFrame(surfaceLabel)
}

func (r *toolSyncFilmRig) assertToolsListRendered(label string) {
	r.t.Helper()
	r.submitLine("/tools")
	frameText := r.assertCleanFrame(label)
	all, eager, deferred := 0, 0, 0
	for _, tl := range r.subs.toolRegistry.All() {
		all++
		if d, ok := tl.(agentic.Deferred); ok && d.Deferred() {
			deferred++
		} else {
			eager++
		}
	}
	wantLine := fmt.Sprintf("%d tool(s) available (%d in prompt, %d withheld)", all, eager, deferred)
	if !strings.Contains(frameText, wantLine) {
		r.t.Errorf("/tools rendered frame missing %q; frame:\n%s", wantLine, frameText)
	}
}

func runToolToggleAndModelSwitchSteps(r *toolSyncFilmRig) {
	initial := toolSyncSurfaceWant{agent: true, providerID: "prov-alpha", modelID: "model-alpha"}
	if got := r.step("01-initial", "/model?", initial); !strings.Contains(got, "model-alpha") {
		r.t.Errorf("initial /model? frame missing model-alpha:\n%s", got)
	}

	onDriven := initial
	onDriven.agentDriven, onDriven.rr, onDriven.dt = true, true, true
	r.step("02-agent-driven-on", "/config:set multi_agent.enabled true", onDriven)

	reviewOnly := onDriven
	reviewOnly.dt = false
	r.step("03-delegate-explicit-off", "/config:set tools.enabled.delegate_to false", reviewOnly)

	bothOffInDriven := reviewOnly
	bothOffInDriven.rr = false
	r.step("04-review-explicit-off", "/config:set tools.enabled.request_review false", bothOffInDriven)

	r.step("05-review-explicit-on", "/config:set tools.enabled.request_review true", reviewOnly)
	r.step("06-both-explicit-on", "/config:set tools.enabled.delegate_to true", onDriven)

	noAgent := onDriven
	noAgent.agent = false
	r.step("07-agent-off", "/config:set tools.enabled.agent false", noAgent)
	r.assertToolsListRendered("08-tools-list-while-agent-off")

	backAgent := onDriven
	r.step("09-agent-on-again", "/config:set tools.enabled.agent true", backAgent)
	r.assertToolsListRendered("10-tools-list-after-agent-on")

	runModelSwitchSteps(r, backAgent)
}

func runModelSwitchSteps(r *toolSyncFilmRig, base toolSyncSurfaceWant) {
	toBeta := base
	toBeta.providerID, toBeta.modelID = "prov-beta", "model-beta"
	if got := r.step("11-model-switch-beta", "/model:model-beta", toBeta); !strings.Contains(got, "Switched to model: model-beta") {
		r.t.Errorf("model switch frame missing confirmation text:\n%s", got)
	}
	r.assertToolsListRendered("12-tools-list-after-model-switch")

	toAlphaProv := base
	r.step("13-active-provider-alpha", "/config:set active_provider prov-alpha", toAlphaProv)

	toAlphaAlt := base
	toAlphaAlt.modelID = "model-alpha-alt"
	r.step("14-active-model-alpha-alt", "/config:set active_model model-alpha-alt", toAlphaAlt)
	r.step("15-switch-model-within-alpha", "/model:model-alpha-alt", toAlphaAlt)
	if got := r.step("16-model-status-visible", "/model?", toAlphaAlt); !strings.Contains(got, "model-alpha-alt") || !strings.Contains(got, "prov-alpha") {
		r.t.Errorf("final /model? frame missing active model/provider:\n%s", got)
	}
}

func assertToolSyncReloadedFlags(t *testing.T, projectDir string, cfg *config.Config) {
	t.Helper()
	reloaded, rep, err := config.NewCascadeLoader(projectDir, "", nil).LoadWithReport()
	if err != nil {
		t.Fatalf("reload cascade: %v", err)
	}
	if rep.UsedDefaults {
		t.Fatalf("reload unexpectedly used defaults: %+v", rep)
	}
	if reloaded.Tools.Enabled.Agent != cfg.Tools.Enabled.Agent ||
		reloaded.Tools.Enabled.RequestReview != cfg.Tools.Enabled.RequestReview ||
		reloaded.Tools.Enabled.DelegateTo != cfg.Tools.Enabled.DelegateTo {
		t.Errorf("reloaded tools.enabled = (agent=%v rr=%v dt=%v), want (%v %v %v)",
			reloaded.Tools.Enabled.Agent, reloaded.Tools.Enabled.RequestReview, reloaded.Tools.Enabled.DelegateTo,
			cfg.Tools.Enabled.Agent, cfg.Tools.Enabled.RequestReview, cfg.Tools.Enabled.DelegateTo)
	}
}

func TestToolConfigSetAndModelSwitchKeepsLiveToolsAndPromptsInSync(t *testing.T) {
	r := bootToolSyncFilmRig(t)
	runToolToggleAndModelSwitchSteps(r)

	baseAlt := toolSyncSurfaceWant{agent: true, rr: true, dt: true, agentDriven: true, providerID: "prov-alpha", modelID: "model-alpha-alt"}
	noAgentDriven := baseAlt
	noAgentDriven.agent = false
	r.step("17-turn-agent-off", "/config:set tools.enabled.agent false", noAgentDriven)

	noReviewDriven := noAgentDriven
	noReviewDriven.rr = false
	r.step("18-turn-review-off", "/config:set tools.enabled.request_review false", noReviewDriven)

	noToolsDriven := noReviewDriven
	noToolsDriven.dt = false
	r.step("19-turn-delegate-off", "/config:set tools.enabled.delegate_to false", noToolsDriven)

	offAll := noToolsDriven
	offAll.agentDriven = false
	r.step("20-turn-multi-agent-off", "/config:set multi_agent.enabled false", offAll)
	r.assertToolsListRendered("21-final-tools-list-all-three-off")

	if live := r.subs.liveConfig(); live == nil || live.Tools.Enabled.Agent || live.Tools.Enabled.RequestReview || live.Tools.Enabled.DelegateTo {
		t.Fatalf("final live config flags should all be false, got %+v", live)
	}
	assertToolSyncReloadedFlags(t, r.projectDir, r.subs.liveConfig())

	last := r.film.Last()
	if last == nil || last.Label != "21-final-tools-list-all-three-off" {
		t.Fatalf("filmstrip last label = %+v", last)
	}
	if strings.Contains(strings.Join(last.Frame.Visible, "\n"), "`delegate_to`") {
		t.Errorf("final rendered tool list still shows delegate_to row:\n%s", strings.Join(last.Frame.Visible, "\n"))
	}
}
