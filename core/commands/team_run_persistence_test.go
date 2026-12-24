// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/team"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/multiagent"
)

// localActiveSaveSpy wraps a real CascadeLoader so local writes both land on
// disk and get recorded, while counting only teams.active local saves.
type localActiveSaveSpy struct {
	config.ConfigSaver
	mu        sync.Mutex
	activeSet []string
}

func (s *localActiveSaveSpy) SaveLocalFieldValue(keys []string, value any) error {
	if len(keys) == 2 && keys[0] == "teams" && keys[1] == "active" {
		s.mu.Lock()
		s.activeSet = append(s.activeSet, toStringVal(value))
		s.mu.Unlock()
	}
	return s.ConfigSaver.SaveLocalFieldValue(keys, value)
}

func toStringVal(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func (s *localActiveSaveSpy) activeSaves() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.activeSet...)
}

func newFailingFastOrchestrator() *multiagent.ForegroundOrchestrator {
	mdl := provider.Model{
		ID: "offline-model", Name: "offline-model", Api: provider.ApiOpenAICompletions,
		Provider: provider.ProviderCustom, InputTypes: []string{"text"},
		BaseURL: "http://127.0.0.1:1/v1",
	}
	pool := multiagent.NewAgentPool(mdl, provider.StreamOptions{}, nil)
	return multiagent.NewForegroundOrchestrator(pool)
}

func noRegistryPromptTeamConfig() *config.Config {
	// prompts:// URIs with no prompt registry on orchestrator fail before any
	// model Stream call — deterministic, offline, finishes in milliseconds.
	return &config.Config{
		Teams: config.TeamsConfig{
			Active: "beta",
			Definitions: map[string]config.TeamDefinition{
				"beta": {Main: &config.TeamMember{Model: "m0"}, Review: "off"},
				"qa-pair": {
					Members: map[string]config.TeamMember{
						"lead": {Model: "m1", Role: "main"},
						"rev":  {Model: "m2", Role: "reviewer"},
					},
					Review: "off",
					Workflow: []config.TeamWorkflowStage{
						{Member: "lead", Prompt: "prompts://missing-offline-prompt"},
						{Member: "rev", Prompt: "prompts://missing-offline-prompt"},
					},
				},
			},
		},
	}
}

func waitForTeamInterAgent(t *testing.T, bus *event.Bus) string {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		select {
		case ev := <-bus.Chat:
			if ev.InterAgent != nil {
				return ev.InterAgent.Content
			}
			if ev.SystemMessage != nil {
				return ev.SystemMessage.Text
			}
		case <-timer.C:
			t.Fatal("timed out waiting for async team workflow completion message")
			return ""
		}
	}
}

func TestTeamRunDoesNotPersistTeamsActiveLocally(t *testing.T) {
	projectDir := t.TempDir()
	loader := config.NewCascadeLoader(projectDir, "", nil)
	if err := loader.SaveLocalFieldValue([]string{"teams", "active"}, "beta"); err != nil {
		t.Fatalf("seed local teams.active: %v", err)
	}
	spy := &localActiveSaveSpy{ConfigSaver: loader}

	cfg := noRegistryPromptTeamConfig()
	m := team.NewManager(cfg, &stubSession{providerID: "p0", modelID: "m0"}, nil, nil, nil, nil)
	bus := event.MakeBus(32, 32, 32, 32)
	ctx := core.Context{
		Config:                 cfg,
		TeamManager:            m,
		ConfigSaver:            spy,
		EventBus:               bus,
		ForegroundOrchestrator: newFailingFastOrchestrator(),
	}
	var out strings.Builder
	ctx.OutputBuffer = &out

	if err := (&TeamCommand{}).Run(ctx, []string{"run", "qa-pair", "fix the thing"}); err != nil {
		t.Fatalf("Run /team:run: %v", err)
	}
	_ = waitForTeamInterAgent(t, bus)

	if got := spy.activeSaves(); len(got) != 0 {
		t.Fatalf("/team:run persisted teams.active locally: %v (want 0 saves)", got)
	}
	localPath := filepath.Join(projectDir, ".goa", "config.local.yaml")
	raw, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatalf("read local yaml: %v", err)
	}
	if !strings.Contains(string(raw), "beta") {
		t.Errorf("local yaml teams.active changed by /team:run:\n%s", string(raw))
	}
	if m.Active() != "qa-pair" {
		t.Errorf("session active team after /team:run = %q, want qa-pair (session-only activation)", m.Active())
	}
}

func TestTeamRunMissingTaskNonInteractiveReturnsUsageError(t *testing.T) {
	cases := []struct {
		name       string
		showInput  func(string, string, func(string, bool))
		nonInterac bool
	}{
		{"nil ShowInputFunc", nil, false},
		{"non-interactive context", func(string, string, func(string, bool)) {}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := noRegistryPromptTeamConfig()
			m := team.NewManager(cfg, &stubSession{providerID: "p0", modelID: "m0"}, nil, nil, nil, nil)
			ctx := core.Context{
				Config:                 cfg,
				TeamManager:            m,
				ForegroundOrchestrator: newFailingFastOrchestrator(),
				ShowInputFunc:          tc.showInput,
				NonInteractive:         tc.nonInterac,
			}
			var out strings.Builder
			ctx.OutputBuffer = &out
			err := (&TeamCommand{}).Run(ctx, []string{"run", "qa-pair"})
			if err == nil {
				t.Fatalf("non-interactive /team run without <task> returned nil error, want usage error (out=%q)", out.String())
			}
			if m.Active() != "" {
				t.Fatalf("non-interactive missing task activated session team %q", m.Active())
			}
		})
	}
}
