// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/multiagent"
)

func intPtrApp(v int) *int { return &v }

func TestOrchestratorIdleSummarizeConfig(t *testing.T) {
	cases := []struct {
		name      string
		orch      *int
		global    *int
		wantDelay time.Duration
	}{
		{"default 5min when nothing set", nil, nil, 5 * time.Minute},
		{"orchestrator override wins", intPtrApp(45), nil, 45 * time.Second},
		{"explicit zero disables", intPtrApp(0), intPtrApp(120), 0},
		{"explicit global delay honored when orchestrator nil", nil, intPtrApp(120), 120 * time.Second},
		{"orchestrator beats global", intPtrApp(30), intPtrApp(120), 30 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			oCfg := config.OrchestratorConfig{Defaults: config.OrchestratorDefaultsConfig{IdleSummarizeSeconds: tc.orch}}
			cfg := &config.Config{}
			cfg.ContextCompression.IdleSummarize.DelaySeconds = tc.global
			got := orchestratorIdleSummarizeConfig(oCfg, cfg)
			if got.Delay != tc.wantDelay || got.TriggerPercent != 0 {
				t.Fatalf("got %+v, want Delay=%v TriggerPercent=0", got, tc.wantDelay)
			}
		})
	}

	// Nil cfg is safe.
	if got := orchestratorIdleSummarizeConfig(config.OrchestratorConfig{}, nil); got.Delay != 5*time.Minute {
		t.Fatalf("nil global cfg: got %v", got.Delay)
	}
}

// TestRuntimeAgentFactory_IdleSummarizeArmedOnOrchestrationAgents proves agents
// built by the orchestrator factory (both coordinator and specialists) actually
// arm the 5-minute idle summarize timer after a turn completes.
func TestRuntimeAgentFactory_IdleSummarizeArmedOnOrchestrationAgents(t *testing.T) {
	wp := &wirePromptProvider{api: provider.Api(fmt.Sprintf("idle-factory-%d", time.Now().UnixNano()))}
	provider.RegisterApiProvider(wp)
	mdl := provider.Model{ID: "wire-model", Name: "wire-model", Api: wp.API(), Provider: provider.ProviderCustom, ContextWindow: 200_000}
	pool := multiagent.NewAgentPool(mdl, provider.StreamOptions{}, nil)
	pool.ModelFactory = func(string) (provider.Model, error) { return mdl, nil }

	oCfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "wire-model"},
			"executor":     {Model: "wire-model"},
		},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub"},
	}
	cfg := &config.Config{ActiveProvider: "wire", ActiveModel: "wire-model"}
	var rt *orchestrator.Runtime
	f := newRuntimeAgentFactory(NewOrchestratorAdapter(pool, cfg, ""), oCfg, &rt)

	for _, role := range []string{"orchestrator", "executor"} {
		agent, err := pool.CreateEphemeralAgent(role, f.agentConfig(role, "wire-model"))
		if err != nil {
			t.Fatalf("CreateEphemeralAgent %s: %v", role, err)
		}
		if err := agent.Run(context.Background(), "brief initial task"); err != nil {
			t.Fatalf("Run %s: %v", role, err)
		}
		delay, armed := agent.IdleSummarizeState()
		if !armed || delay != 5*time.Minute {
			t.Fatalf("%s IdleSummarizeState after turn = (%v, %v), want (5m, true)", role, delay, armed)
		}
	}

	// Explicit 0 disables idle timer for orchestration roles.
	zero := 0
	oCfg.Defaults.IdleSummarizeSeconds = &zero
	f0 := newRuntimeAgentFactory(NewOrchestratorAdapter(pool, cfg, ""), oCfg, &rt)
	agent, err := pool.CreateEphemeralAgent("executor", f0.agentConfig("executor", "wire-model"))
	if err != nil {
		t.Fatalf("CreateEphemeralAgent disabled: %v", err)
	}
	if err := agent.Run(context.Background(), "brief task"); err != nil {
		t.Fatalf("Run disabled: %v", err)
	}
	if _, armed := agent.IdleSummarizeState(); armed {
		t.Fatal("IdleSummarizeSeconds=0 must leave idle summarize timer disarmed")
	}
}
