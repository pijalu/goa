// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package team

import (
	"reflect"
	"sync"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
)

// sessionRestoreSpy distinguishes session-only runtime mutations from
// persisting setters so tests prove team activation/restore never touches
// persisted session state or model persistence.
type sessionRestoreSpy struct {
	mu          sync.Mutex
	providerID  string
	modelID     string
	mode        internal.ModeState
	thinking    string
	agentDriven bool
	suppressed  bool

	persistedMode     internal.ModeState
	persistedThinking string
	persistedAD       bool
	stateWrites       int
	modelSaves        int
}

func (s *sessionRestoreSpy) SwitchModel(pid, mid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.providerID, s.modelID = pid, mid
	if !s.suppressed {
		s.modelSaves++
	}
	return nil
}

func (s *sessionRestoreSpy) CurrentModel() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.providerID, s.modelID
}

func (s *sessionRestoreSpy) CurrentMode() internal.ModeState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode
}

func (s *sessionRestoreSpy) SetMode(ms internal.ModeState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mode = ms
	s.persistedMode = ms
	s.stateWrites++
	return nil
}

func (s *sessionRestoreSpy) SetSessionMode(ms internal.ModeState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mode = ms
	return nil
}

func (s *sessionRestoreSpy) SetThinkingLevel(l string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.thinking = l
	s.persistedThinking = l
	s.stateWrites++
	return nil
}

func (s *sessionRestoreSpy) SetSessionThinkingLevel(l string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.thinking = l
	return nil
}

func (s *sessionRestoreSpy) CurrentThinkingLevel() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.thinking
}

func (s *sessionRestoreSpy) AgentDrivenEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.agentDriven
}

func (s *sessionRestoreSpy) SetSessionAgentDrivenEnabled(enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agentDriven = enabled
	return nil
}

func (s *sessionRestoreSpy) SuppressModelPersistence(suppressed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.suppressed = suppressed
}

func (s *sessionRestoreSpy) persistedSnapshot() (internal.ModeState, string, bool, int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.persistedMode, s.persistedThinking, s.persistedAD, s.stateWrites, s.modelSaves
}

type sessionReviewSpy struct {
	session  *sessionRestoreSpy
	policy   string
	triggers []string
}

func (r *sessionReviewSpy) ApplyReview(policy string, triggers []string) error {
	r.policy, r.triggers = policy, append([]string(nil), triggers...)
	if r.session != nil {
		_ = r.session.SetSessionAgentDrivenEnabled(policy == ReviewApplyAgent)
	}
	return nil
}

func (r *sessionReviewSpy) CurrentReview() (string, []string) {
	return r.policy, append([]string(nil), r.triggers...)
}

func sessionRestoreConfig() *config.Config {
	return &config.Config{
		Models: []config.ModelConfig{
			{ID: "m-a", ProviderID: "pa", Model: "m-a"},
			{ID: "m-b", ProviderID: "pb", Model: "m-b", ThinkingLevel: "low"},
			{ID: "m-c", ProviderID: "pc", Model: "m-c"},
		},
		Teams: config.TeamsConfig{
			Definitions: map[string]config.TeamDefinition{
				"team-a": {
					Main:    &config.TeamMember{Model: "m-a", Provider: "pa", Mode: "planner", ThinkingLevel: "high"},
					Review:  "agent",
					Defaults: config.TeamDefaults{Autonomy: "yolo"},
				},
				"team-b": {
					Main:     &config.TeamMember{Model: "m-b", Provider: "pb"},
					Review:   "off",
					Defaults: config.TeamDefaults{Autonomy: "solo"},
				},
				"team-c": {
					Main:   &config.TeamMember{Model: "m-c", Provider: "pc"},
					Review: "off",
				},
			},
		},
	}
}

func newSessionRestoreManager(cfg *config.Config, userAD bool) (*Manager, *sessionRestoreSpy) {
	initialMode := internal.ModeState{Major: internal.MajorCoder, Autonomy: internal.AutonomySolo}
	spy := &sessionRestoreSpy{
		providerID: "user-p", modelID: "user-m",
		mode: initialMode, thinking: "medium", agentDriven: userAD,
		persistedMode: initialMode, persistedThinking: "medium", persistedAD: userAD,
	}
	rev := &sessionReviewSpy{session: spy}
	m := NewManager(cfg, spy, newFakePool(), rev, &fakeMemberApplier{}, nil)
	return m, spy
}

func assertPersistedBaselineUntouched(t *testing.T, spy *sessionRestoreSpy, wantMode internal.ModeState, wantThinking string, wantAD bool) {
	t.Helper()
	pm, pt, pad, writes, modelSaves := spy.persistedSnapshot()
	if !reflect.DeepEqual(pm, wantMode) || pt != wantThinking || pad != wantAD {
		t.Fatalf("persisted state changed: got mode=%+v thinking=%q ad=%v, want mode=%+v thinking=%q ad=%v", pm, pt, pad, wantMode, wantThinking, wantAD)
	}
	if writes != 0 || modelSaves != 0 {
		t.Fatalf("persisting session setters called: stateWrites=%d modelSaves=%d, want 0/0", writes, modelSaves)
	}
}

func runRestoreCase(t *testing.T, userAD bool, teamName string, wantActiveAD bool) {
	m, spy := newSessionRestoreManager(sessionRestoreConfig(), userAD)
	userMode := spy.CurrentMode()

	if err := m.Activate(teamName); err != nil {
		t.Fatalf("Activate(%s): %v", teamName, err)
	}
	if got := spy.AgentDrivenEnabled(); got != wantActiveAD {
		t.Fatalf("active session AgentDriven = %v, want %v", got, wantActiveAD)
	}
	assertPersistedBaselineUntouched(t, spy, userMode, "medium", userAD)

	if err := m.Deactivate(); err != nil {
		t.Fatalf("Deactivate: %v", err)
	}
	pid, mid := spy.CurrentModel()
	if pid != "user-p" || mid != "user-m" {
		t.Fatalf("restored model = %s/%s, want user-p/user-m", pid, mid)
	}
	if got := spy.CurrentMode(); !reflect.DeepEqual(got, userMode) {
		t.Fatalf("restored mode = %+v, want %+v", got, userMode)
	}
	if got := spy.CurrentThinkingLevel(); got != "medium" {
		t.Fatalf("restored thinking = %q, want medium", got)
	}
	if got := spy.AgentDrivenEnabled(); got != userAD {
		t.Fatalf("restored AgentDriven = %v, want user pre-team %v", got, userAD)
	}
	assertPersistedBaselineUntouched(t, spy, userMode, "medium", userAD)
}

func TestTeamActivateAndDeactivateRestoreSessionStateWithoutPersistingOverrides(t *testing.T) {
	cases := []struct {
		name        string
		userAD      bool
		teamName    string
		wantTeamAD  bool
	}{
		{"team agent enables session AD over user false", false, "team-a", true},
		{"team off disables session AD over user true", true, "team-b", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runRestoreCase(t, tc.userAD, tc.teamName, tc.wantTeamAD)
		})
	}
}

func TestTeamSwitchBaselineRestoresOriginalPreTeamState(t *testing.T) {
	cfg := sessionRestoreConfig()
	m, spy := newSessionRestoreManager(cfg, true)
	userMode := spy.CurrentMode()

	if err := m.Activate("team-a"); err != nil {
		t.Fatalf("Activate(team-a): %v", err)
	}
	if err := m.Activate("team-b"); err != nil {
		t.Fatalf("Activate(team-b): %v", err)
	}
	if err := m.Deactivate(); err != nil {
		t.Fatalf("Deactivate: %v", err)
	}
	pid, mid := spy.CurrentModel()
	if pid != "user-p" || mid != "user-m" {
		t.Fatalf("A->B->deactivate model = %s/%s, want user-p/user-m", pid, mid)
	}
	if got := spy.CurrentMode(); !reflect.DeepEqual(got, userMode) {
		t.Fatalf("A->B->deactivate mode = %+v, want %+v", got, userMode)
	}
	if got := spy.CurrentThinkingLevel(); got != "medium" {
		t.Fatalf("A->B->deactivate thinking = %q, want medium", got)
	}
	if got := spy.AgentDrivenEnabled(); !got {
		t.Fatalf("A->B->deactivate AgentDriven = false, want original true")
	}
	assertPersistedBaselineUntouched(t, spy, userMode, "medium", true)
}

func TestSwitchingTeamsWithEmptyThinkingClearsPriorTeamThinkingOverride(t *testing.T) {
	cfg := sessionRestoreConfig()
	m, spy := newSessionRestoreManager(cfg, false)
	sessions := []struct{ team string }{{"team-a"}, {"team-b"}, {"team-c"}}
	for _, s := range sessions {
		if err := m.Activate(s.team); err != nil {
			t.Fatalf("Activate(%s): %v", s.team, err)
		}
		def := cfg.Teams.Definitions[s.team]
		main, ok := def.MainMember()
		if !ok {
			t.Fatalf("team %s missing main", s.team)
		}
		want := cfg.TeamMemberEffectiveThinking(def, main)
		if want == "" {
			t.Fatalf("TeamMemberEffectiveThinking returned empty for %s", s.team)
		}
		if got := spy.CurrentThinkingLevel(); got != want {
			t.Fatalf("after Activate(%s) thinking = %q, want resolved %q (no leftover override)", s.team, got, want)
		}
	}
}
