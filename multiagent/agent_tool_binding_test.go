// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package multiagent

import (
	"strings"
	"sync"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
)

type bindingCaptureModeResolver struct{}

func (bindingCaptureModeResolver) Resolve(major string) (ModeSpec, error) {
	return ModeSpec{
		Name:         major,
		Body:         "MODE-PROMPT-" + major,
		AllowedTools: []string{"read", "grep"},
		Temperature:  0.35,
	}, nil
}

type capturedTaskAgent struct {
	role    string
	cfg     AgentConfig
	modelID string
}

func newBindingCapturePool(t *testing.T, lcfg *config.Config) (*AgentPool, func() []capturedTaskAgent) {
	t.Helper()
	pool := NewAgentPool(testModel("live-main-api"), provider.StreamOptions{}, nil)
	pool.SetGoaConfig(lcfg)
	pool.ModelFactory = func(modelName string) (provider.Model, error) {
		return testModel("resolved-" + modelName), nil
	}
	pool.ProviderModelFactory = func(providerID, modelName string) (provider.Model, error) {
		return testModel("resolved-" + providerID + "-" + modelName), nil
	}
	var mu sync.Mutex
	var captured []capturedTaskAgent
	pool.OnAgentCreated = func(role string, a *agentic.Agent) {
		mu.Lock()
		captured = append(captured, capturedTaskAgent{role: role, cfg: pool.RoleConfig(role), modelID: a.Model().ID})
		mu.Unlock()
	}
	snapshot := func() []capturedTaskAgent {
		mu.Lock()
		defer mu.Unlock()
		out := make([]capturedTaskAgent, len(captured))
		copy(out, captured)
		return out
	}
	return pool, snapshot
}

func bindingLcfg() *config.Config {
	return &config.Config{
		ActiveProvider: "prov-live",
		ActiveModel:    "m-main",
		ThinkingLevels: config.ThinkingLevelConfig{
			Default:  "low",
			Planner:  "xhigh",
			Coder:    "medium",
			Explore:  "medium",
		},
		MultiAgent: config.MultiAgentConfig{
			CoderModel:      "m-multi-coder",
			CoderProvider:   "prov-multi-coder",
			PlannerModel:    "m-plan-role",
			PlannerProvider: "prov-plan-role",
		},
		Providers: []config.ProviderConfig{
			{ID: "prov-live"}, {ID: "prov-tool"}, {ID: "prov-explore"},
			{ID: "prov-plan-role"}, {ID: "prov-multi-coder"},
		},
		Models: []config.ModelConfig{
			{ID: "m-main", ProviderID: "prov-live", Model: "api-main", ThinkingLevel: "low"},
			{ID: "m-tool", ProviderID: "prov-tool", Model: "api-tool", ThinkingLevel: "low"},
			{ID: "m-explore", ProviderID: "prov-explore", Model: "api-explore", ThinkingLevel: "low"},
			{ID: "m-plan-role", ProviderID: "prov-plan-role", Model: "api-plan", ThinkingLevel: "low"},
			{ID: "m-multi-coder", ProviderID: "prov-multi-coder", Model: "api-multi-coder", ThinkingLevel: "low"},
		},
	}
}

func runAgentToolForBinding(t *testing.T, lcfg *config.Config, subagentType string) capturedTaskAgent {
	t.Helper()
	pool, snapshot := newBindingCapturePool(t, lcfg)
	tool := &AgentTool{
		Pool:         pool,
		ModeResolver: bindingCaptureModeResolver{},
	}
	in := `{"prompt":"do the task","description":"binding test","subagent_type":"` + subagentType + `"}`
	out, err := tool.Execute(in)
	if err != nil {
		t.Fatalf("agent.Execute(%q): %v (out=%q)", subagentType, err, out)
	}
	got := snapshot()
	if len(got) != 1 {
		t.Fatalf("expected exactly 1 created sub-agent for %q, got %d", subagentType, len(got))
	}
	return got[0]
}

func assertTaskAgentBinding(t *testing.T, got capturedTaskAgent, model, providerID string, effort agentic.ReasoningEffort) {
	t.Helper()
	if got.cfg.ModelName != model {
		t.Errorf("pool AgentConfig.ModelName = %q, want %q", got.cfg.ModelName, model)
	}
	if got.cfg.ProviderID != providerID {
		t.Errorf("pool AgentConfig.ProviderID = %q, want %q", got.cfg.ProviderID, providerID)
	}
	if got.cfg.ReasoningEffort != effort {
		t.Errorf("pool AgentConfig.ReasoningEffort = %q, want %q", got.cfg.ReasoningEffort, effort)
	}
	if got.modelID != "resolved-"+providerID+"-"+model && got.modelID != "resolved-"+model {
		t.Errorf("built agent Model().ID = %q does not reflect bound model %q on provider %q", got.modelID, model, providerID)
	}
	if !strings.Contains(got.cfg.SystemPrompt, "MODE-PROMPT-") {
		t.Errorf("mode SystemPrompt lost after binding merge: %q", got.cfg.SystemPrompt)
	}
	if len(got.cfg.AllowedTools) != 2 || got.cfg.Temperature != 0.35 {
		t.Errorf("mode AllowedTools/Temperature lost after binding merge: %+v", got.cfg)
	}
}

func TestAgentToolAppliesToolBindingModelProviderThinking(t *testing.T) {
	t.Run("explore role binding beats tool default and multi_agent", func(t *testing.T) {
		lcfg := bindingLcfg()
		lcfg.Tools.Agent = config.ToolModelBindingConfig{
			Provider:      "prov-tool",
			Model:         "m-tool",
			ThinkingLevel: "high",
			Roles: map[string]config.ModelBinding{
				"explore": {Model: "m-explore", Provider: "prov-explore", ThinkingLevel: "minimal"},
			},
		}
		got := runAgentToolForBinding(t, lcfg, "explore")
		assertTaskAgentBinding(t, got, "m-explore", "prov-explore", agentic.ReasoningEffort("minimal"))
		if got.cfg.SystemPrompt != "MODE-PROMPT-reviewer" {
			t.Errorf("explore SystemPrompt = %q, want reviewer mode prompt", got.cfg.SystemPrompt)
		}
	})

	t.Run("tool default beats multi_agent role default for coder", func(t *testing.T) {
		lcfg := bindingLcfg()
		lcfg.Tools.Agent = config.ToolModelBindingConfig{
			Provider:      "prov-tool",
			Model:         "m-tool",
			ThinkingLevel: "high",
		}
		got := runAgentToolForBinding(t, lcfg, "coder")
		assertTaskAgentBinding(t, got, "m-tool", "prov-tool", agentic.ReasoningEffort("high"))
		if got.cfg.SystemPrompt != "MODE-PROMPT-coder" {
			t.Errorf("coder SystemPrompt = %q, want coder mode prompt", got.cfg.SystemPrompt)
		}
	})

	t.Run("multi_agent role default and thinking_levels apply when tool bindings empty", func(t *testing.T) {
		lcfg := bindingLcfg()
		got := runAgentToolForBinding(t, lcfg, "plan")
		assertTaskAgentBinding(t, got, "m-plan-role", "prov-plan-role", agentic.ReasoningEffort("xhigh"))
		if got.cfg.SystemPrompt != "MODE-PROMPT-planner" {
			t.Errorf("plan SystemPrompt = %q, want planner mode prompt", got.cfg.SystemPrompt)
		}
	})
}

func TestAgentToolInheritsLiveMainModelWhenAllBindingsEmpty(t *testing.T) {
	lcfg := bindingLcfg()
	got := runAgentToolForBinding(t, lcfg, "explore")
	if got.cfg.ModelName != "m-main" && got.cfg.ModelName != "api-main" {
		t.Errorf("unbound agent ModelName = %q, want live main model (m-main / api-main)", got.cfg.ModelName)
	}
	if got.cfg.ProviderID != "prov-live" {
		t.Errorf("unbound agent ProviderID = %q, want live active provider prov-live", got.cfg.ProviderID)
	}
}
