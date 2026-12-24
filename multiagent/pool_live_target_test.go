// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package multiagent

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	providermgr "github.com/pijalu/goa/provider"
)

var liveTargetAPICounter atomic.Int64

type liveTargetWireCall struct {
	modelID string
	opts    provider.StreamOptions
}

// liveTargetWireProvider records the exact API model name and StreamOptions
// reaching the wire on every real agent.Run turn.
type liveTargetWireProvider struct {
	api provider.Api
	mu  sync.Mutex
	log []liveTargetWireCall
}

func (p *liveTargetWireProvider) API() provider.Api { return p.api }

func (p *liveTargetWireProvider) Stream(model provider.Model, _ provider.Context, opts provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	p.mu.Lock()
	p.log = append(p.log, liveTargetWireCall{modelID: model.ID, opts: opts})
	p.mu.Unlock()
	result := provider.NewAssistantMessageEventStream(64)
	go func() {
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextStart, ContentIndex: 0})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: "ok"})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextEnd, ContentIndex: 0})
		result.End(&provider.AssistantMessage{
			Content:    []provider.ContentBlock{{Type: provider.ContentBlockText, Text: "ok"}},
			StopReason: provider.StopReasonEndTurn,
		})
	}()
	return result, nil
}

func (p *liveTargetWireProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, ctx, provider.BuildSimpleOptions(model, opts))
}

func (p *liveTargetWireProvider) lastCall(t *testing.T) liveTargetWireCall {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.log) == 0 {
		t.Fatal("no wire request recorded")
	}
	return p.log[len(p.log)-1]
}

func newLiveTargetWireProvider(t *testing.T) *liveTargetWireProvider {
	t.Helper()
	p := &liveTargetWireProvider{api: provider.Api(fmt.Sprintf("pool-live-wire-%d", liveTargetAPICounter.Add(1)))}
	provider.RegisterApiProvider(p)
	return p
}

// liveTargetGoaConfig orders cfg-first BEFORE cfg-start on prov-one and
// cfg-p2-first BEFORE cfg-live on prov-two so any "first configured model"
// fallback is immediately visible in StreamOptions.
func liveTargetGoaConfig(api provider.Api) *config.Config {
	return &config.Config{
		ActiveProvider: "prov-one",
		ActiveModel:    "cfg-start",
		ThinkingLevels: config.ThinkingLevelConfig{Default: "low", MainAgent: "low"},
		Providers: []config.ProviderConfig{
			{ID: "prov-one", Provider: string(provider.ProviderCustom), Endpoint: "http://127.0.0.1:9/v1", API: string(api), APIKey: "key-one"},
			{ID: "prov-two", Provider: string(provider.ProviderCustom), Endpoint: "http://127.0.0.1:8/v1", API: string(api), APIKey: "key-two"},
		},
		Models: []config.ModelConfig{
			{ID: "cfg-first", ProviderID: "prov-one", Model: "first-api-model", API: string(api), ThinkingLevel: "low", MaxTokens: 111, Headers: map[string]string{"X-Target-Model": "first-api-model"}},
			{ID: "cfg-start", ProviderID: "prov-one", Model: "start-api-model", API: string(api), ThinkingLevel: "low", MaxTokens: 222, Headers: map[string]string{"X-Target-Model": "start-api-model"}},
			{ID: "cfg-p2-first", ProviderID: "prov-two", Model: "p2-first-api-model", API: string(api), ThinkingLevel: "minimal", MaxTokens: 333, Headers: map[string]string{"X-Target-Model": "p2-first-api-model"}},
			{ID: "cfg-live", ProviderID: "prov-two", Model: "live-api-model", API: string(api), ThinkingLevel: "high", MaxTokens: 777, Headers: map[string]string{"X-Target-Model": "live-api-model"}},
		},
	}
}

func TestPoolResolvesSameModelForAgentAndStreamOptionsAfterModelSwitch(t *testing.T) {
	wp := newLiveTargetWireProvider(t)
	cfg := liveTargetGoaConfig(wp.api)
	pm := providermgr.NewProviderManager(cfg)
	if err := pm.SetActive("prov-one", "cfg-start"); err != nil {
		t.Fatalf("SetActive startup: %v", err)
	}
	startMdl, err := pm.ResolveActiveModel()
	if err != nil {
		t.Fatalf("ResolveActiveModel startup: %v", err)
	}

	pool := NewAgentPool(startMdl, pm.BuildStreamOptions(), nil)
	pool.SetGoaConfig(cfg)
	pool.ModelFactory = pm.ResolveModelByID
	pool.ProviderModelFactory = pm.ResolveModelForProvider
	pool.StreamOptionsForRole = pm.BuildStreamOptionsFor
	pool.ReasoningEffortFor = func(modelID string) agentic.ReasoningEffort {
		return agentic.ReasoningEffort(cfg.ThinkingLevelForModel(modelID))
	}

	before, err := pool.GetOrCreate("planner")
	if err != nil {
		t.Fatalf("GetOrCreate before switch: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := before.Run(ctx, "before switch"); err != nil {
		t.Fatalf("Run before switch: %v", err)
	}
	if got := wp.lastCall(t).modelID; got != "start-api-model" {
		t.Fatalf("precondition: startup wire model = %q, want start-api-model", got)
	}

	// Switch live active pair to cfg-live on prov-two (like /model does).
	if err := pm.SetActive("prov-two", "cfg-live"); err != nil {
		t.Fatalf("SetActive switched: %v", err)
	}
	pool.SetGoaConfig(cfg.DeepCopy())

	after, err := pool.GetOrCreate("planner")
	if err != nil {
		t.Fatalf("GetOrCreate after switch: %v", err)
	}
	if got := after.Model().ID; got != "live-api-model" {
		t.Errorf("agent.Model().ID after live model switch = %q, want %q (live active model, not startup default)", got, "live-api-model")
	}
	if err := after.Run(ctx, "after switch"); err != nil {
		t.Fatalf("Run after switch: %v", err)
	}
	assertLiveSwitchWireTarget(t, wp.lastCall(t), after.Model().ID)
}

func assertLiveSwitchWireTarget(t *testing.T, call liveTargetWireCall, agentModelID string) {
	t.Helper()
	if call.modelID != agentModelID || call.modelID != "live-api-model" {
		t.Errorf("wire API model name = %q, agent model = %q; want both live-api-model", call.modelID, agentModelID)
	}
	if call.opts.APIKey != "key-two" {
		t.Errorf("StreamOptions APIKey = %q, want prov-two key-two (not prov-one key-one)", call.opts.APIKey)
	}
	if got := call.opts.Headers["X-Target-Model"]; got != "live-api-model" {
		t.Errorf("StreamOptions model header = %q, want live-api-model (not first-configured p2-first-api-model or startup start-api-model)", got)
	}
	if call.opts.MaxTokens != 777 {
		t.Errorf("StreamOptions MaxTokens = %d, want 777 from live-api-model (111/333 are first-model fallbacks)", call.opts.MaxTokens)
	}
	if call.opts.Reasoning != provider.ThinkingLevel("high") {
		t.Errorf("StreamOptions Reasoning = %q, want high (live model thinking level)", call.opts.Reasoning)
	}
}

func TestPoolRoleThinkingUsesLiveConfigNotBootSnapshot(t *testing.T) {
	pool := NewAgentPool(testModel("default-model"), provider.StreamOptions{}, nil)
	cfg := &config.Config{
		ActiveProvider: "prov-r",
		ActiveModel:    "m-role",
		ThinkingLevels: config.ThinkingLevelConfig{Default: "low"},
		Providers:      []config.ProviderConfig{{ID: "prov-r", APIKey: "k"}},
		Models:         []config.ModelConfig{{ID: "m-role", ProviderID: "prov-r", Model: "m-role", ThinkingLevel: "low"}},
	}
	pool.SetGoaConfig(cfg)
	pool.ProviderModelFactory = func(_, modelName string) (provider.Model, error) {
		return testModel(modelName), nil
	}
	pool.ReasoningEffortFor = func(modelID string) agentic.ReasoningEffort {
		c := pool.Config
		if c == nil {
			return ""
		}
		return agentic.ReasoningEffort(c.ThinkingLevelForModel(modelID))
	}
	pool.StreamOptionsForRole = func(_, _, roleLevel string) provider.StreamOptions {
		r := provider.ThinkingLevel(roleLevel)
		if r == "" {
			r = provider.ThinkingLevel("low")
		}
		return provider.StreamOptions{Reasoning: r}
	}
	pool.SetConfig("planner", AgentConfig{ModelName: "m-role"})

	a1, err := pool.GetOrCreate("planner")
	if err != nil {
		t.Fatalf("GetOrCreate initial: %v", err)
	}
	if got := a1.ReasoningEffort(); got != agentic.ReasoningEffortLow {
		t.Fatalf("precondition: initial effort = %q, want low", got)
	}

	updated := cfg.DeepCopy()
	updated.Models[0].ThinkingLevel = "high"
	updated.ThinkingLevels.Default = "high"
	pool.SetGoaConfig(updated)

	a2, err := pool.GetOrCreate("planner")
	if err != nil {
		t.Fatalf("GetOrCreate after thinking update: %v", err)
	}
	if a2 == a1 {
		t.Errorf("cached planner agent was not rebuilt after thinking_levels/model thinking changed")
	}
	if got := a2.ReasoningEffort(); got != agentic.ReasoningEffortHigh {
		t.Errorf("updated planner ReasoningEffort = %q, want high from live Goa config", got)
	}
	if got := a2.StreamOptions().Reasoning; got != provider.ThinkingLevel("high") {
		t.Errorf("updated planner StreamOptions.Reasoning = %q, want high (wire matches live thinking level)", got)
	}
}
