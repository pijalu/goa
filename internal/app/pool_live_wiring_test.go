// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
	agenticprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/prompts"
	"github.com/pijalu/goa/provider"
	"github.com/pijalu/goa/tools"
)

var poolLiveMockAPICounter atomic.Int64

type poolLiveMockProvider struct {
	api agenticprovider.Api
}

func (p *poolLiveMockProvider) API() agenticprovider.Api { return p.api }

func (p *poolLiveMockProvider) Stream(_ agenticprovider.Model, _ agenticprovider.Context, _ agenticprovider.StreamOptions) (*agenticprovider.AssistantMessageEventStream, error) {
	return poolLiveTextStream("ok"), nil
}

func (p *poolLiveMockProvider) StreamSimple(m agenticprovider.Model, c agenticprovider.Context, o agenticprovider.SimpleStreamOptions) (*agenticprovider.AssistantMessageEventStream, error) {
	return p.Stream(m, c, agenticprovider.BuildSimpleOptions(m, o))
}

func poolLiveTextStream(text string) *agenticprovider.AssistantMessageEventStream {
	result := agenticprovider.NewAssistantMessageEventStream(64)
	go func() {
		result.Push(agenticprovider.AssistantMessageEvent{Type: agenticprovider.EventTextStart, ContentIndex: 0})
		result.Push(agenticprovider.AssistantMessageEvent{Type: agenticprovider.EventTextDelta, ContentIndex: 0, Delta: text})
		result.Push(agenticprovider.AssistantMessageEvent{Type: agenticprovider.EventTextEnd, ContentIndex: 0})
		result.End(&agenticprovider.AssistantMessage{
			Content:    []agenticprovider.ContentBlock{{Type: agenticprovider.ContentBlockText, Text: text}},
			StopReason: agenticprovider.StopReasonEndTurn,
		})
	}()
	return result
}

func TestPoolWiringRoleProvidersAndInheritedRoles(t *testing.T) {
	pool := multiagent.NewAgentPool(agenticprovider.Model{ID: "boot-api"}, agenticprovider.StreamOptions{}, nil)
	cfg := &config.Config{
		ActiveProvider: "prov-active",
		ActiveModel:    "m-active",
		ThinkingLevels: config.ThinkingLevelConfig{Planner: "low"},
		Providers: []config.ProviderConfig{
			{ID: "prov-active"}, {ID: "prov-planner"}, {ID: "prov-coder"}, {ID: "prov-coder-model"},
		},
		Models: []config.ModelConfig{
			{ID: "m-active", ProviderID: "prov-active", Model: "api-active"},
			{ID: "m-planner", ProviderID: "prov-coder-model", Model: "api-planner"},
			{ID: "m-coder", ProviderID: "prov-coder-model", Model: "api-coder"},
		},
	}
	// Planner has explicit planner_provider on prov-planner even though its model is listed under another provider.
	cfg.MultiAgent.PlannerModel = "m-planner"
	cfg.MultiAgent.PlannerProvider = "prov-planner"
	// Coder has model only → provider derived from models[].provider.
	cfg.MultiAgent.CoderModel = "m-coder"
	// CompanionModel empty → companion role still configured with ModelName "" so it follows live main model.

	pool.SetGoaConfig(cfg)
	configureRoleModels(pool, cfg, nil)

	if got := pool.RoleConfig("planner").ProviderID; got != "prov-planner" {
		t.Errorf("planner ProviderID = %q, want prov-planner (explicit planner_provider)", got)
	}
	if got := pool.RoleConfig("planner").ModelName; got != "m-planner" {
		t.Errorf("planner ModelName = %q, want m-planner", got)
	}
	if got := pool.RoleConfig("coder").ProviderID; got != "prov-coder-model" {
		t.Errorf("coder ProviderID = %q, want prov-coder-model (provider of coder model in models[])", got)
	}
	companion := pool.RoleConfig("companion")
	if companion.ModelName != "" {
		t.Errorf("companion ModelName = %q with empty multi_agent.companion_model, want \"\" (inherit live main model)", companion.ModelName)
	}
	// Live main model switch must reach inherited companion role on next GetOrCreate.
	pool.ProviderModelFactory = func(_, modelName string) (agenticprovider.Model, error) {
		return agenticprovider.Model{ID: modelName}, nil
	}
	pool.ModelFactory = func(modelName string) (agenticprovider.Model, error) {
		return agenticprovider.Model{ID: modelName}, nil
	}
	a, err := pool.GetOrCreate("companion")
	if err != nil {
		t.Fatalf("GetOrCreate companion: %v", err)
	}
	if a.Model().ID != "m-active" && a.Model().ID != "api-active" {
		t.Errorf("companion inherited Model().ID = %q, want live active model", a.Model().ID)
	}
}

func TestCreateAgentPoolReasoningEffortUsesLiveGoaConfig(t *testing.T) {
	api := agenticprovider.Api(fmt.Sprintf("pool-live-wiring-mock-%d", poolLiveMockAPICounter.Add(1)))
	agenticprovider.RegisterApiProvider(&poolLiveMockProvider{api: api})

	cfg := &config.Config{
		ActiveProvider: "prov-r",
		ActiveModel:    "m-r",
		ThinkingLevels: config.ThinkingLevelConfig{Default: "low"},
		Providers: []config.ProviderConfig{
			{ID: "prov-r", Endpoint: "http://127.0.0.1:9/v1", APIKey: "k", API: string(api)},
		},
		Models: []config.ModelConfig{
			{ID: "m-r", ProviderID: "prov-r", Model: "api-r", API: string(api)},
		},
	}
	pm := provider.NewProviderManager(cfg)
	mdl, err := pm.ResolveActiveModel()
	if err != nil {
		t.Fatalf("ResolveActiveModel: %v", err)
	}
	promptReg := prompts.NewRegistry(prompts.EmbeddedFS(), t.TempDir(), t.TempDir())
	modeReg := core.NewModeRegistry(promptReg)
	pool := createAgentPool(mdl, pm, tools.NewToolRegistry(), promptReg, cfg, modeReg, nil, nil, nil, nil)

	a1, err := pool.CreateEphemeralAgent("reviewer-boot", multiagent.AgentConfig{ModelName: "m-r"})
	if err != nil {
		t.Fatalf("CreateEphemeralAgent initial: %v", err)
	}
	if got := a1.ReasoningEffort(); got != agentic.ReasoningEffortLow {
		t.Fatalf("precondition: initial effort = %q, want low", got)
	}

	updated := cfg.DeepCopy()
	updated.ThinkingLevels.Default = "xhigh"
	pool.SetGoaConfig(updated)

	a2, err := pool.CreateEphemeralAgent("reviewer-live", multiagent.AgentConfig{ModelName: "m-r"})
	if err != nil {
		t.Fatalf("CreateEphemeralAgent updated: %v", err)
	}
	if got := a2.ReasoningEffort(); got != agentic.ReasoningEffortXHigh {
		t.Errorf("ReasoningEffort after pool.SetGoaConfig = %q, want xhigh (ReasoningEffortFor must read pool.GoaConfig(), not boot cfg)", got)
	}
}
