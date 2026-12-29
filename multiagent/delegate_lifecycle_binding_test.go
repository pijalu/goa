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

func delegateGateEnabledForTest(d *DelegateTool) bool {
	if g, ok := any(d).(interface{ IsEnabled() bool }); ok {
		return g.IsEnabled()
	}
	return d.Enabled
}

func setDelegateGateForTest(d *DelegateTool, on bool) {
	if s, ok := any(d).(interface{ SetEnabled(bool) }); ok {
		s.SetEnabled(on)
		return
	}
	d.Enabled = on
}

func setReviewGateForTest(r *RequestReviewTool, on bool) {
	if s, ok := any(r).(interface{ SetEnabled(bool) }); ok {
		s.SetEnabled(on)
		return
	}
	r.Enabled = on
}

func reviewGateEnabledForTest(r *RequestReviewTool) bool {
	if g, ok := any(r).(interface{ IsEnabled() bool }); ok {
		return g.IsEnabled()
	}
	return r.Enabled
}

// TestDelegateToConcurrentToggleAndExecuteRaceClean exercises concurrent
// SetEnabled, SetRoleNamesFunc/Schema, and Execute on a single DelegateTool.
func TestDelegateToConcurrentToggleAndExecuteRaceClean(t *testing.T) {
	pool := NewAgentPool(testModel("default"), provider.StreamOptions{}, nil)
	dt := &DelegateTool{Pool: pool, Enabled: true}

	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan string, 32)

	wg.Add(1)
	go runDelegateToggleStressLoop(&wg, start, dt)
	wg.Add(1)
	go runDelegateSchemaStressLoop(&wg, start, dt)
	for w := 0; w < 3; w++ {
		wg.Add(1)
		go runDelegateExecuteStressLoop(&wg, start, dt, errCh)
	}

	close(start)
	wg.Wait()
	close(errCh)
	for msg := range errCh {
		t.Errorf("unexpected delegate error during toggle stress: %s", msg)
	}

	assertDelegateStaysDisabledAfterStress(t, dt)
}

func runDelegateToggleStressLoop(wg *sync.WaitGroup, start <-chan struct{}, dt *DelegateTool) {
	defer wg.Done()
	<-start
	for i := 0; i < 25; i++ {
		setDelegateGateForTest(dt, i%2 == 1)
	}
}

func runDelegateSchemaStressLoop(wg *sync.WaitGroup, start <-chan struct{}, dt *DelegateTool) {
	defer wg.Done()
	<-start
	for i := 0; i < 25; i++ {
		dt.SetRoleNamesFunc(func() []string { return []string{"coder"} })
		_ = dt.Schema()
		_ = dt.AllowedAgentNames()
	}
}

func runDelegateExecuteStressLoop(wg *sync.WaitGroup, start <-chan struct{}, dt *DelegateTool, errCh chan<- string) {
	defer wg.Done()
	<-start
	for i := 0; i < 6; i++ {
		_, err := dt.Execute(`{"agent":"coder","task":"ping"}`)
		if err != nil && !strings.Contains(err.Error(), "agent-driven workflows are disabled") {
			errCh <- err.Error()
		}
	}
}

func assertDelegateStaysDisabledAfterStress(t *testing.T, dt *DelegateTool) {
	t.Helper()
	setDelegateGateForTest(dt, false)
	if delegateGateEnabledForTest(dt) {
		t.Error("delegate gate still enabled after SetEnabled(false)")
	}
	if _, err := dt.Execute(`{"agent":"coder","task":"ping"}`); err == nil ||
		!strings.Contains(err.Error(), "agent-driven workflows are disabled") {
		t.Errorf("expected disabled error after SetEnabled(false), got %v", err)
	}
}

// TestRequestReviewToolConcurrentSetEnabledRaceClean toggles RequestReviewTool
// enabled state concurrently with gate reads and Execute gate checks.
func TestRequestReviewToolConcurrentSetEnabledRaceClean(t *testing.T) {
	rt := &RequestReviewTool{Enabled: true}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			setReviewGateForTest(rt, i%2 == 0)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = reviewGateEnabledForTest(rt)
			_, err := rt.Execute(`{"content":"code"}`)
			if err == nil {
				t.Error("RequestReviewTool with nil Pool returned nil error")
				return
			}
		}
	}()
	wg.Wait()
}

func newDelegateBindingPool(lcfg *config.Config) *AgentPool {
	pool := NewAgentPool(testModel("main-api"), provider.StreamOptions{}, nil)
	pool.SetGoaConfig(lcfg)
	pool.ModelFactory = func(modelName string) (provider.Model, error) {
		return testModel("model:" + modelName), nil
	}
	pool.ProviderModelFactory = func(providerID, modelName string) (provider.Model, error) {
		return testModel(providerID + ":" + modelName), nil
	}
	return pool
}

func delegateBindingLcfg() *config.Config {
	return &config.Config{
		ActiveProvider: "prov-main",
		ActiveModel:    "m-main",
		ThinkingLevels: config.ThinkingLevelConfig{Default: "low"},
		MultiAgent: config.MultiAgentConfig{
			CoderModel:    "m-ma-coder",
			CoderProvider: "prov-ma",
		},
		Teams: config.TeamsConfig{
			Active: "crew",
			Definitions: map[string]config.TeamDefinition{
				"crew": {Members: map[string]config.TeamMember{
					"helper": {Model: "m-member", Provider: "prov-member", ThinkingLevel: "minimal"},
				}},
				"other": {Members: map[string]config.TeamMember{
					"outside": {Model: "m-outside", Provider: "prov-outside", ThinkingLevel: "high"},
				}},
			},
		},
		Tools: config.ToolsConfig{
			DelegateTo: config.ToolModelBindingConfig{
				Provider:      "prov-tool",
				Model:         "m-tool",
				ThinkingLevel: "low",
				Roles: map[string]config.ModelBinding{
					"coder": {Model: "m-dlg-coder", Provider: "prov-dlg-coder", ThinkingLevel: "xhigh"},
				},
			},
		},
	}
}

func runDelegateAndConfig(t *testing.T, lcfg *config.Config, poolCfg AgentConfig, target string) (AgentConfig, *agentic.Agent) {
	t.Helper()
	pool := newDelegateBindingPool(lcfg)
	if poolCfg.ModelName != "" || poolCfg.SystemPrompt != "" || poolCfg.AllowedTools != nil {
		pool.SetConfig(target, poolCfg)
	}
	dt := &DelegateTool{
		Pool:          pool,
		Enabled:       true,
		RoleNamesFunc: func() []string { return []string{"helper", "outside"} },
	}
	out, err := dt.Execute(`{"agent":"` + target + `","task":"do delegated work"}`)
	if err != nil {
		t.Fatalf("delegate_to %q failed: %v (out=%q)", target, err, out)
	}
	return pool.RoleConfig(target), pool.Get(target)
}

func assertRoleBindingFields(t *testing.T, got AgentConfig, model, prov string, effort agentic.ReasoningEffort) {
	t.Helper()
	if got.ModelName != model {
		t.Errorf("RoleConfig.ModelName = %q, want %q", got.ModelName, model)
	}
	if got.ProviderID != prov {
		t.Errorf("RoleConfig.ProviderID = %q, want %q", got.ProviderID, prov)
	}
	if got.ReasoningEffort != effort {
		t.Errorf("RoleConfig.ReasoningEffort = %q, want %q", got.ReasoningEffort, effort)
	}
}

func TestDelegateToolAppliesRoleAndTeamMemberBindings(t *testing.T) {
	t.Run("roles.coder override wins and preserves prompt and tools", func(t *testing.T) {
		lcfg := delegateBindingLcfg()
		rc, agent := runDelegateAndConfig(t, lcfg, AgentConfig{
			AllowedTools: []string{"read"}, SystemPrompt: "coder-mode-sys", Temperature: 0.25,
		}, "coder")
		assertRoleBindingFields(t, rc, "m-dlg-coder", "prov-dlg-coder", agentic.ReasoningEffort("xhigh"))
		if len(rc.AllowedTools) != 1 || rc.AllowedTools[0] != "read" || rc.SystemPrompt != "coder-mode-sys" || rc.Temperature != 0.25 {
			t.Errorf("pool role policy fields clobbered by delegate binding: %+v", rc)
		}
		if agent == nil || agent.ReasoningEffort() != agentic.ReasoningEffort("xhigh") {
			t.Fatalf("created coder agent effort wrong: %+v", agent)
		}
	})

	t.Run("tool default beats team member default per binding chain", func(t *testing.T) {
		lcfg := delegateBindingLcfg()
		rc, _ := runDelegateAndConfig(t, lcfg, AgentConfig{}, "helper")
		assertRoleBindingFields(t, rc, "m-tool", "prov-tool", agentic.ReasoningEffort("low"))
	})

	t.Run("team member fields used as RoleDefault when tool defaults empty", func(t *testing.T) {
		lcfg := delegateBindingLcfg()
		lcfg.Tools.DelegateTo.Provider = ""
		lcfg.Tools.DelegateTo.Model = ""
		lcfg.Tools.DelegateTo.ThinkingLevel = ""
		rc, _ := runDelegateAndConfig(t, lcfg, AgentConfig{}, "helper")
		assertRoleBindingFields(t, rc, "m-member", "prov-member", agentic.ReasoningEffort("minimal"))
	})

	t.Run("member of non-active team in teams.definitions resolves as RoleDefault", func(t *testing.T) {
		lcfg := delegateBindingLcfg()
		lcfg.Tools.DelegateTo.Provider = ""
		lcfg.Tools.DelegateTo.Model = ""
		lcfg.Tools.DelegateTo.ThinkingLevel = ""
		rc, _ := runDelegateAndConfig(t, lcfg, AgentConfig{}, "outside")
		assertRoleBindingFields(t, rc, "m-outside", "prov-outside", agentic.ReasoningEffort("high"))
	})
}
