// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/tui"
)

func newToolingModalScenario(t *testing.T) *prodInputScenario {
	t.Helper()
	p := newProductionInputScenario(t)
	p.cfg.ActiveProvider = "p1"
	p.cfg.ActiveModel = "initial-model"
	p.cfg.Providers = []config.ProviderConfig{
		{ID: "p1", Name: "Provider One"},
		{ID: "p2", Name: "Provider Two"},
	}
	p.cfg.Models = append(p.cfg.Models,
		config.ModelConfig{ID: "gemma-local", ProviderID: "p1", Model: "gemma-local"},
		config.ModelConfig{ID: "glm-p2", ProviderID: "p2", Model: "glm-p2"},
	)
	if err := p.loader.SaveHomeProvidersAndModels(p.cfg); err != nil {
		t.Fatalf("seed home providers/models: %v", err)
	}
	if err := p.cfg.Validate(); err != nil {
		t.Fatalf("enriched tooling fixture Validate: %v", err)
	}
	return p
}

func captureToolingFilmstrip(p *prodInputScenario, label string) tui.Snapshot {
	p.sc.engine.RenderNow()
	frame := p.sc.engine.AgentFrame()
	return p.sc.film.Capture(label, frame, p.sc.status.Text())
}

func assertFilmLastLabels(t *testing.T, film *tui.Filmstrip, wantLabel string, labels ...string) {
	t.Helper()
	last := film.Last()
	if last == nil || last.Label != wantLabel {
		t.Fatalf("filmstrip last label = %+v, want %q", last, wantLabel)
	}
	text := strings.Join(last.Frame.Visible, "\n")
	for _, l := range labels {
		if !strings.Contains(text, l) {
			t.Errorf("filmstrip frame %q missing %q:\n%s", wantLabel, l, text)
		}
	}
}

func pickToolingRow(p *prodInputScenario, value string) {
	p.t.Helper()
	p.selectHighlightedValue(value)
	p.key(tui.KeyEnter)
}

func assertOneCapturingOverlay(t *testing.T, s modalSnap, title string) {
	t.Helper()
	if s.overlayTotal != 1 || s.overlayCap != 1 || s.activeSel == nil {
		t.Fatalf("%s: expected exactly one capturing selector, got total=%d cap=%d activeSel=%v\n%s",
			title, s.overlayTotal, s.overlayCap, s.activeSel != nil, s.frameText)
	}
}

func waitToolingTitle(p *prodInputScenario, title string) modalSnap {
	p.t.Helper()
	return p.waitFor(title, func(s modalSnap) bool {
		return !s.pending && s.activeSel != nil && strings.Contains(s.frameText, title)
	})
}

func closeConfigMenuByEsc(t *testing.T, p *prodInputScenario, titles []string) {
	t.Helper()
	for _, title := range titles {
		p.key(tui.KeyEscape)
		waitToolingTitle(p, title)
	}
	p.key(tui.KeyEscape)
	s := p.waitFor("menu closed", func(s modalSnap) bool { return s.overlayTotal == 0 && s.activeSel == nil })
	if s.overlayCap != 0 || s.pending {
		t.Fatalf("menu close left cap=%d pending=%v", s.overlayCap, s.pending)
	}
}

func reloadToolingHomeConfig(t *testing.T, p *prodInputScenario) *config.Config {
	t.Helper()
	reloaded, rep, err := config.NewCascadeLoader(p.projectDir, "", nil).LoadWithReport()
	if err != nil || rep.UsedDefaults {
		t.Fatalf("reload failed (UsedDefaults=%v): err=%v fallback=%v", rep.UsedDefaults, err, rep.FallbackErr)
	}
	return reloaded
}

func assertMultiAgentOverviewScroll(t *testing.T, p *prodInputScenario, film *tui.Filmstrip) {
	t.Helper()
	assertFilmLastLabels(t, film, "02-multi-agent",
		"Multi-agent enabled", "Pattern", "Max companion cycles",
		"Companion model & provider", "Companion thinking",
		"Planner model & provider", "Planner thinking",
		"Coder model & provider", "(4 more)")

	for _, scroll := range []struct {
		value, label, text string
	}{
		{"explore_model", "02b-multi-agent-explore-visible", "Explore model & provider"},
		{"tool_bindings", "02c-multi-agent-tool-bindings-visible", "Tool model bindings"},
	} {
		p.selectHighlightedValue(scroll.value)
		s := p.assertInvariants(scroll.label)
		assertOneCapturingOverlay(t, s, scroll.label)
		captureToolingFilmstrip(p, scroll.label)
		assertFilmLastLabels(t, film, scroll.label, scroll.text)
	}
}

func assertPlannerModelAndThinkingPages(t *testing.T, p *prodInputScenario, film *tui.Filmstrip) {
	t.Helper()
	pickToolingRow(p, "planner_model")
	s := waitToolingTitle(p, "Select planner model:")
	assertOneCapturingOverlay(t, s, "planner model picker")
	captureToolingFilmstrip(p, "03-planner-model-picker")

	pickToolingRow(p, "glm-p2")
	s = waitToolingTitle(p, "Multi-agent settings:")
	assertOneCapturingOverlay(t, s, "multi-agent after planner model pick")
	if p.cfg.MultiAgent.PlannerModel != "glm-p2" || p.cfg.MultiAgent.PlannerProvider != "p2" {
		t.Fatalf("planner binding = %q/%q, want p2/glm-p2", p.cfg.MultiAgent.PlannerProvider, p.cfg.MultiAgent.PlannerModel)
	}
	captureToolingFilmstrip(p, "04-planner-bound")
	assertFilmLastLabels(t, film, "04-planner-bound", "p2 / glm-p2")

	pickToolingRow(p, "planner_thinking")
	s = waitToolingTitle(p, "Planner thinking level:")
	assertOneCapturingOverlay(t, s, "planner thinking picker")
	captureToolingFilmstrip(p, "05-planner-thinking")
	assertFilmLastLabels(t, film, "05-planner-thinking", "(inherit)", "low", "high", "xhigh")

	pickToolingRow(p, "xhigh")
	waitToolingTitle(p, "Multi-agent settings:")
	if p.cfg.ThinkingLevels.Planner != "xhigh" {
		t.Fatalf("planner thinking = %q, want xhigh", p.cfg.ThinkingLevels.Planner)
	}
}

func assertToolBindingSubpages(t *testing.T, p *prodInputScenario, film *tui.Filmstrip) {
	t.Helper()
	pickToolingRow(p, "tool_bindings")
	s := waitToolingTitle(p, "Tool model bindings:")
	assertOneCapturingOverlay(t, s, "tool model bindings")
	captureToolingFilmstrip(p, "06-tool-bindings")
	assertFilmLastLabels(t, film, "06-tool-bindings", "Agent", "Agent swarm", "Delegate to")

	pickToolingRow(p, "agent")
	s = waitToolingTitle(p, "Agent model binding:")
	assertOneCapturingOverlay(t, s, "agent model binding")
	captureToolingFilmstrip(p, "07-agent-binding")
	assertFilmLastLabels(t, film, "07-agent-binding", "Provider", "Model", "Thinking level")

	pickToolingRow(p, "model")
	s = waitToolingTitle(p, "Tool binding model:")
	assertOneCapturingOverlay(t, s, "tool binding model picker")
	pickToolingRow(p, "qwen-local")
	s = waitToolingTitle(p, "Agent model binding:")
	assertOneCapturingOverlay(t, s, "agent binding after model pick")
	if p.cfg.Tools.Agent.Model != "qwen-local" {
		t.Fatalf("tools.agent.model = %q, want qwen-local", p.cfg.Tools.Agent.Model)
	}
	captureToolingFilmstrip(p, "08-agent-binding-model")
}

func TestMultiAgentAndToolBindingPagesSingleOverlayFilmstrip(t *testing.T) {
	p := newToolingModalScenario(t)
	film := p.sc.filmstrip()

	startConfigCommandOnLoop(t, p.sc, p.ctx)
	waitToolingTitle(p, "Settings:")
	captureToolingFilmstrip(p, "01-settings")

	pickToolingRow(p, "multi_agent")
	s := waitToolingTitle(p, "Multi-agent settings:")
	assertOneCapturingOverlay(t, s, "multi-agent settings")
	captureToolingFilmstrip(p, "02-multi-agent")
	assertMultiAgentOverviewScroll(t, p, film)
	assertPlannerModelAndThinkingPages(t, p, film)
	assertToolBindingSubpages(t, p, film)

	closeConfigMenuByEsc(t, p, []string{"Tool model bindings:", "Multi-agent settings:", "Settings:"})
	captureToolingFilmstrip(p, "09-menu-closed")

	reloaded := reloadToolingHomeConfig(t, p)
	if reloaded.MultiAgent.PlannerModel != "glm-p2" || reloaded.MultiAgent.PlannerProvider != "p2" || reloaded.ThinkingLevels.Planner != "xhigh" {
		t.Errorf("reloaded multi-agent bindings = %+v thinking=%q", reloaded.MultiAgent, reloaded.ThinkingLevels.Planner)
	}
	if reloaded.Tools.Agent.Model != "qwen-local" {
		t.Errorf("reloaded tools.agent.model = %q, want qwen-local", reloaded.Tools.Agent.Model)
	}
}

func assertMemberProviderSetAndModelKeep(t *testing.T, p *prodInputScenario, film *tui.Filmstrip) {
	t.Helper()
	pickToolingRow(p, "provider")
	s := waitToolingTitle(p, "Member provider:")
	assertOneCapturingOverlay(t, s, "member provider picker")
	captureToolingFilmstrip(p, "02-provider-picker")
	assertFilmLastLabels(t, film, "02-provider-picker", "(inherit)", "p1", "p2")

	pickToolingRow(p, "p2")
	s = waitToolingTitle(p, "Edit qa-pair.main:")
	assertOneCapturingOverlay(t, s, "member detail after provider set")
	if got := p.cfg.Teams.Definitions["qa-pair"].Main.Provider; got != "p2" {
		t.Fatalf("member.Provider after pick = %q, want p2", got)
	}
	captureToolingFilmstrip(p, "03-provider-override")

	// Model row preserves the explicit provider override.
	pickToolingRow(p, "model")
	waitToolingTitle(p, "Member model:")
	pickToolingRow(p, "qwen-local")
	s = waitToolingTitle(p, "Edit qa-pair.main:")
	assertOneCapturingOverlay(t, s, "member detail after model pick")
	mainMem := p.cfg.Teams.Definitions["qa-pair"].Main
	if mainMem.Model != "qwen-local" || mainMem.Provider != "p2" {
		t.Fatalf("member after model pick = %+v, want Model qwen-local Provider p2", *mainMem)
	}
	captureToolingFilmstrip(p, "04-model-keeps-provider")
}

func assertMemberProviderClear(t *testing.T, p *prodInputScenario, film *tui.Filmstrip) {
	t.Helper()
	pickToolingRow(p, "provider")
	waitToolingTitle(p, "Member provider:")
	pickToolingRow(p, "__inherit__") // core/commands inheritClearValue
	s := waitToolingTitle(p, "Edit qa-pair.main:")
	assertOneCapturingOverlay(t, s, "member detail after provider clear")
	mainMem := p.cfg.Teams.Definitions["qa-pair"].Main
	if mainMem.Provider != "" || mainMem.Model != "qwen-local" {
		t.Fatalf("member after provider clear = %+v, want Provider empty Model qwen-local", *mainMem)
	}
	captureToolingFilmstrip(p, "05-provider-cleared")
}

func TestMemberProviderRowSingleOverlayFilmstrip(t *testing.T) {
	p := newToolingModalScenario(t)
	film := p.sc.filmstrip()

	p.walkToMemberDetail()
	s := p.assertInvariants("member detail")
	if !strings.Contains(s.frameText, "Provider") {
		t.Fatalf("member detail frame missing Provider row:\n%s", s.frameText)
	}
	captureToolingFilmstrip(p, "01-member-detail")
	assertFilmLastLabels(t, film, "01-member-detail", "Edit qa-pair.main:", "Model", "Provider")

	assertMemberProviderSetAndModelKeep(t, p, film)
	assertMemberProviderClear(t, p, film)
	closeConfigMenuByEsc(t, p, []string{"Members of qa-pair:", "Edit team qa-pair:", "Teams:", "Settings:"})
	captureToolingFilmstrip(p, "06-menu-closed")

	rMain := reloadToolingHomeConfig(t, p).Teams.Definitions["qa-pair"].Main
	if rMain == nil || rMain.Provider != "" || rMain.Model != "qwen-local" {
		t.Errorf("reloaded qa-pair main after clear = %+v, want Provider empty Model qwen-local", rMain)
	}
}
