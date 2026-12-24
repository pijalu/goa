// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package swarm

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/multiagent"
	providermgr "github.com/pijalu/goa/provider"
)

type swarmBindingCall struct {
	modelID      string
	reasoning    provider.ThinkingLevel
	apiKey       string
	systemPrompt string
}

type swarmBindingProvider struct {
	api provider.Api
	mu  sync.Mutex
	log []swarmBindingCall
}

func (p *swarmBindingProvider) API() provider.Api { return p.api }

func (p *swarmBindingProvider) Stream(model provider.Model, ctx provider.Context, opts provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	p.mu.Lock()
	p.log = append(p.log, swarmBindingCall{
		modelID:      model.ID,
		reasoning:    opts.Reasoning,
		apiKey:       opts.APIKey,
		systemPrompt: ctx.SystemPrompt,
	})
	p.mu.Unlock()
	result := provider.NewAssistantMessageEventStream(64)
	go func() {
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextStart, ContentIndex: 0})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: "swarm-ok"})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextEnd, ContentIndex: 0})
		result.End(&provider.AssistantMessage{
			Content:    []provider.ContentBlock{{Type: provider.ContentBlockText, Text: "swarm-ok"}},
			StopReason: provider.StopReasonEndTurn,
		})
	}()
	return result, nil
}

func (p *swarmBindingProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, ctx, provider.BuildSimpleOptions(model, opts))
}

func (p *swarmBindingProvider) snapshot() []swarmBindingCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]swarmBindingCall, len(p.log))
	copy(out, p.log)
	return out
}

func newSwarmBindingRig(t *testing.T) (*swarmBindingProvider, *multiagent.AgentPool, *config.Config) {
	t.Helper()
	p := &swarmBindingProvider{api: provider.Api(fmt.Sprintf("test-swarm-binding-%d", testProviderCounter.Add(1)))}
	provider.RegisterApiProvider(p)

	cfg := &config.Config{
		ActiveProvider: "prov-main",
		ActiveModel:    "m-main",
		ThinkingLevels: config.ThinkingLevelConfig{Default: "low"},
		Providers: []config.ProviderConfig{
			{ID: "prov-main", Provider: string(provider.ProviderCustom), Endpoint: "http://127.0.0.1:7/v1", API: string(p.api), APIKey: "key-main"},
			{ID: "prov-tool", Provider: string(provider.ProviderCustom), Endpoint: "http://127.0.0.1:7/v1", API: string(p.api), APIKey: "key-tool"},
			{ID: "prov-plan", Provider: string(provider.ProviderCustom), Endpoint: "http://127.0.0.1:7/v1", API: string(p.api), APIKey: "key-plan"},
		},
		Models: []config.ModelConfig{
			{ID: "m-main", ProviderID: "prov-main", Model: "api-main", API: string(p.api), ThinkingLevel: "low"},
			{ID: "m-tool", ProviderID: "prov-tool", Model: "api-tool", API: string(p.api), ThinkingLevel: "low"},
			{ID: "m-plan", ProviderID: "prov-plan", Model: "api-plan", API: string(p.api), ThinkingLevel: "high"},
		},
	}
	pm := providermgr.NewProviderManager(cfg)
	startMdl, err := pm.ResolveActiveModel()
	if err != nil {
		t.Fatalf("ResolveActiveModel: %v", err)
	}
	pool := multiagent.NewAgentPool(startMdl, pm.BuildStreamOptions(), nil)
	pool.SetGoaConfig(cfg)
	pool.ModelFactory = pm.ResolveModelByID
	pool.ProviderModelFactory = pm.ResolveModelForProvider
	pool.StreamOptionsForRole = pm.BuildStreamOptionsFor
	return p, pool, cfg
}

func TestAgentSwarmRejectsUnknownSubagentTypeBeforeSpawning(t *testing.T) {
	p, pool, _ := newSwarmBindingRig(t)
	for _, tc := range []struct {
		name string
		pool *multiagent.AgentPool
	}{
		{"with pool", pool},
		{"nil pool still validates", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := &AgentSwarmTool{
				Pool:         tc.pool,
				ModeResolver: &modeResolverStub{Body: "You are a swarm worker."},
			}
			for _, bad := range []string{"reviewer", "bogus"} {
				_, err := tool.Execute(`{"task":"t","items":["one"],"subagent_type":"` + bad + `","prompt_template":"Do {{item}}"}`)
				assertUnknownSubagentTypeError(t, bad, err)
			}
		})
	}
	if got := len(p.snapshot()); got != 0 {
		t.Errorf("swarm spawned agents for invalid subagent_type: %d wire requests, want 0", got)
	}
}

func assertUnknownSubagentTypeError(t *testing.T, bad string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("Execute with subagent_type %q returned nil error, want ToolError", bad)
	}
	var toolErr *internal.ToolError
	if !errors.As(err, &toolErr) {
		t.Fatalf("error type = %T (%v), want *internal.ToolError", err, err)
	}
	msg := err.Error()
	for _, want := range []string{"subagent_type", "coder", "explore", "plan"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error for %q missing %q: %s", bad, want, msg)
		}
	}
}

func TestAgentSwarmUsesConfiguredBindingForSubagentType(t *testing.T) {
	p, pool, cfg := newSwarmBindingRig(t)
	cfg.Tools.AgentSwarm = config.ToolModelBindingConfig{
		Provider:      "prov-tool",
		Model:         "m-tool",
		ThinkingLevel: "minimal",
		Roles: map[string]config.ModelBinding{
			"plan": {Model: "m-plan", Provider: "prov-plan", ThinkingLevel: "xhigh"},
		},
	}
	pool.SetGoaConfig(cfg)
	tool := &AgentSwarmTool{
		Pool:         pool,
		ModeResolver: &modeResolverStub{Body: "SWARM-MODE-BODY", AllowedTools: []string{"read"}, Temperature: 0.4},
	}

	t.Run("roles.plan override for every item", func(t *testing.T) {
		start := len(p.snapshot())
		_, err := tool.Execute(`{"task":"plan work","items":["alpha","beta"],"subagent_type":"plan","prompt_template":"Plan {{item}}"}`)
		if err != nil {
			t.Fatalf("Execute plan swarm: %v", err)
		}
		calls := p.snapshot()[start:]
		assertSwarmCallsMatch(t, calls, 2, swarmBindingCall{modelID: "api-plan", reasoning: provider.ThinkingLevel("xhigh"), apiKey: "key-plan"})
	})

	t.Run("tool default binding for coder items", func(t *testing.T) {
		start := len(p.snapshot())
		_, err := tool.Execute(`{"task":"code work","items":["gamma","delta"],"subagent_type":"coder","prompt_template":"Code {{item}}"}`)
		if err != nil {
			t.Fatalf("Execute coder swarm: %v", err)
		}
		calls := p.snapshot()[start:]
		assertSwarmCallsMatch(t, calls, 2, swarmBindingCall{modelID: "api-tool", reasoning: provider.ThinkingLevel("minimal"), apiKey: "key-tool"})
	})
}

func assertSwarmCallsMatch(t *testing.T, calls []swarmBindingCall, wantN int, want swarmBindingCall) {
	t.Helper()
	if len(calls) != wantN {
		t.Fatalf("swarm wire call count = %d, want %d", len(calls), wantN)
	}
	for i, c := range calls {
		if c.modelID != want.modelID {
			t.Errorf("item call %d model.ID = %q, want %q", i, c.modelID, want.modelID)
		}
		if c.reasoning != want.reasoning {
			t.Errorf("item call %d StreamOptions.Reasoning = %q, want %q", i, c.reasoning, want.reasoning)
		}
		if c.apiKey != want.apiKey {
			t.Errorf("item call %d StreamOptions.APIKey = %q, want %q (provider must match model)", i, c.apiKey, want.apiKey)
		}
		if !strings.Contains(c.systemPrompt, "SWARM-MODE-BODY") {
			t.Errorf("item call %d SystemPrompt lost mode body: %q", i, c.systemPrompt)
		}
	}
}
