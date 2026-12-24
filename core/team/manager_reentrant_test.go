// SPDX-License-Identifier: GPL-3.0-or-later

package team

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
)

// reentrantSessionController records session agent-driven changes and fires a
// callback synchronously on state transitions, matching AgentDrivenGate firing
// its onChange callback inside SetSessionAgentDrivenEnabled.
type reentrantSessionController struct {
	provider string
	model    string
	ad       bool
	hook     func(ad bool)
}

func (s *reentrantSessionController) SwitchModel(providerID, modelID string) error {
	s.provider, s.model = providerID, modelID
	return nil
}

func (s *reentrantSessionController) CurrentModel() (string, string) {
	return s.provider, s.model
}

func (s *reentrantSessionController) CurrentMode() internal.ModeState {
	return internal.ModeState{}
}

func (s *reentrantSessionController) SetMode(ms internal.ModeState) error {
	return nil
}

func (s *reentrantSessionController) SetThinkingLevel(level string) error {
	return nil
}

func (s *reentrantSessionController) CurrentThinkingLevel() string {
	return ""
}

func (s *reentrantSessionController) AgentDrivenEnabled() bool {
	return s.ad
}

func (s *reentrantSessionController) SetSessionAgentDrivenEnabled(enabled bool) error {
	changed := s.ad != enabled
	s.ad = enabled
	if changed && s.hook != nil {
		s.hook(enabled)
	}
	return nil
}

// reentrantReviewController bridges review policy application to the session's
// agent-driven flag, mirroring teamReviewController.applySessionReviewPolicy.
type reentrantReviewController struct {
	sc       *reentrantSessionController
	policy   string
	triggers []string
}

func (r *reentrantReviewController) ApplyReview(policy string, triggers []string) error {
	r.policy = policy
	r.triggers = append([]string(nil), triggers...)
	return r.sc.SetSessionAgentDrivenEnabled(policy == ReviewApplyAgent)
}

func (r *reentrantReviewController) CurrentReview() (string, []string) {
	return r.policy, append([]string(nil), r.triggers...)
}

func reentrantTeamConfig() *config.Config {
	return &config.Config{
		Models: []config.ModelConfig{
			{ID: "m-one", ProviderID: "p-one", Model: "m-one"},
			{ID: "m-two", ProviderID: "p-one", Model: "m-two"},
		},
		Teams: config.TeamsConfig{
			Definitions: map[string]config.TeamDefinition{
				"crew": {
					Main: &config.TeamMember{Model: "m-one"},
				},
				"qa-pair": {
					Main:      &config.TeamMember{Model: "m-two"},
					Companion: &config.TeamMember{Model: "m-one"},
					Review:    "agent",
				},
			},
		},
	}
}

func runReentrantTeamTransitions(m *Manager) error {
	steps := []func() error{
		func() error { return m.Activate("crew") },
		func() error { return m.Activate("qa-pair") },
		func() error { return m.ApplyOverlay("crew") },
		func() error { return m.RemoveOverlay() },
		func() error { return m.Deactivate() },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

func TestTeamManagerReentrantReadsDuringApplyAndRestoreDoNotDeadlock(t *testing.T) {
	cfg := reentrantTeamConfig()
	sc := &reentrantSessionController{}
	rc := &reentrantReviewController{sc: sc}
	m := NewManager(cfg, sc, nil, rc, nil, nil)
	var hookCalls atomic.Int32
	sc.hook = func(bool) {
		hookCalls.Add(1)
		name := m.EffectiveTeam()
		_, _ = m.Resolve(name)
		_, _ = m.EffectiveDefinition()
	}

	done := make(chan error, 1)
	go func() { done <- runReentrantTeamTransitions(m) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("transition error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("team transitions deadlocked on re-entrant EffectiveTeam/Resolve/EffectiveDefinition under m.mu")
	}
	if hookCalls.Load() < 2 {
		t.Fatalf("re-entrant hook fired %d times, want >= 2 (transitions must exercise callbacks under m.mu)", hookCalls.Load())
	}
	if got := m.EffectiveTeam(); got != "" {
		t.Fatalf("EffectiveTeam after Deactivate = %q, want empty", got)
	}
	if def, ok := m.Resolve("qa-pair"); !ok || def.Main == nil || def.Main.Model != "m-two" {
		t.Fatalf("Resolve after Deactivate returned unexpected definition: ok=%v def=%+v", ok, def)
	}

	m.UpdateConfig(reentrantTeamConfigUpdated())
	if def, ok := m.Resolve("qa-pair"); !ok || def.Main == nil || def.Main.Model != "m-one" {
		t.Fatalf("Resolve after UpdateConfig did not observe swapped config: ok=%v def=%+v", ok, def)
	}
}

func reentrantTeamConfigUpdated() *config.Config {
	cfg := reentrantTeamConfig()
	def := cfg.Teams.Definitions["qa-pair"]
	def.Main = &config.TeamMember{Model: "m-one"}
	cfg.Teams.Definitions["qa-pair"] = def
	return cfg
}
