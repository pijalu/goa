// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package multiagent

import (
	"sync"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
)

func newConfigurableRolesPool() *AgentPool {
	p := NewAgentPool(testModel("default-model"), provider.StreamOptions{}, nil)
	p.ModelFactory = func(modelName string) (provider.Model, error) {
		return testModel(modelName), nil
	}
	p.ProviderModelFactory = func(providerID, modelName string) (provider.Model, error) {
		return testModel(providerID + "/" + modelName), nil
	}
	return p
}

func TestPoolConfigureRolesEvictsOnlyChangedRoleAgents(t *testing.T) {
	p := newConfigurableRolesPool()
	p.ConfigureRoles(map[string]AgentConfig{
		"companion": {ModelName: "comp-a", SystemPrompt: "comp prompt"},
		"coder":     {ModelName: "coder-a", SystemPrompt: "coder prompt"},
	})
	p.SetConfig("task-worker-1", AgentConfig{ModelName: "task-model"})

	comp1, err := p.GetOrCreate("companion")
	if err != nil {
		t.Fatal(err)
	}
	coder1, err := p.GetOrCreate("coder")
	if err != nil {
		t.Fatal(err)
	}
	task1, err := p.GetOrCreate("task-worker-1")
	if err != nil {
		t.Fatal(err)
	}

	// Identical config is a no-op: cached agents must be preserved.
	p.ConfigureRoles(map[string]AgentConfig{
		"companion": {ModelName: "comp-a", SystemPrompt: "comp prompt"},
		"coder":     {ModelName: "coder-a", SystemPrompt: "coder prompt"},
	})
	if p.Get("companion") != comp1 || p.Get("coder") != coder1 {
		t.Fatalf("ConfigureRoles with identical config evicted unchanged cached agents")
	}

	// Change only companion's model/provider/effort.
	p.ConfigureRoles(map[string]AgentConfig{
		"companion": {ModelName: "comp-b", ProviderID: "prov-b", ReasoningEffort: "high", SystemPrompt: "comp prompt"},
		"coder":     {ModelName: "coder-a", SystemPrompt: "coder prompt"},
	})
	if p.Get("companion") != nil {
		t.Errorf("changed companion role still cached in p.agents")
	}
	if p.Get("coder") != coder1 {
		t.Errorf("unchanged coder role was evicted by ConfigureRoles")
	}
	if p.Get("task-worker-1") != task1 {
		t.Errorf("non-managed task role was evicted by ConfigureRoles")
	}
	assertRebuiltCompanionTarget(t, p, comp1)
}

func assertRebuiltCompanionTarget(t *testing.T, p *AgentPool, old *agentic.Agent) {
	t.Helper()
	comp2, err := p.GetOrCreate("companion")
	if err != nil {
		t.Fatal(err)
	}
	if comp2 == old || comp2.Model().ID != "prov-b/comp-b" {
		t.Errorf("rebuilt companion = %p model %q, want new agent on prov-b/comp-b (old %p)", comp2, comp2.Model().ID, old)
	}
	if got := comp2.ReasoningEffort(); got != "high" {
		t.Errorf("rebuilt companion ReasoningEffort = %q, want high", got)
	}
}

func TestPoolConfigureRolesOmitsRemovedManagedRoles(t *testing.T) {
	p := newConfigurableRolesPool()
	p.ConfigureRoles(map[string]AgentConfig{
		"planner": {ModelName: "planner-a"},
		"coder":   {ModelName: "coder-a"},
	})
	if _, err := p.GetOrCreate("planner"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.GetOrCreate("coder"); err != nil {
		t.Fatal(err)
	}

	p.ConfigureRoles(map[string]AgentConfig{"coder": {ModelName: "coder-a"}})
	if p.Get("planner") != nil {
		t.Errorf("omitted managed role planner was not evicted")
	}
	if p.RoleConfig("planner").ModelName != "" {
		t.Errorf("omitted managed role planner config not removed: %+v", p.RoleConfig("planner"))
	}
	if p.Get("coder") == nil {
		t.Errorf("retained managed role coder should keep its cached agent")
	}
}

func TestPoolGetOrCreateRebuildsWhenInheritedLiveModelChanges(t *testing.T) {
	p := newConfigurableRolesPool()
	liveModel := testModel("main-v1")
	p.SetDefaultModelProvider(func() provider.Model { return liveModel })

	explicitBefore, err := p.GetOrCreate("explicit-role")
	if err != nil {
		t.Fatal(err)
	}
	p.SetConfig("explicit-role", AgentConfig{ModelName: "fixed-model"})
	explicit, err := p.GetOrCreate("explicit-role")
	if err != nil {
		t.Fatal(err)
	}
	if explicit == explicitBefore {
		t.Errorf("SetConfig did not evict cached explicit-role agent: still %p", explicit)
	}
	inherited, err := p.GetOrCreate("companion")
	if err != nil {
		t.Fatal(err)
	}
	if inherited.Model().ID != "main-v1" {
		t.Fatalf("inherited role model = %q, want main-v1", inherited.Model().ID)
	}

	liveModel = testModel("main-v2")
	againInherited, err := p.GetOrCreate("companion")
	if err != nil {
		t.Fatal(err)
	}
	if againInherited == inherited || againInherited.Model().ID != "main-v2" {
		t.Errorf("inherited role after live model switch = %p model %q, want rebuilt on main-v2", againInherited, againInherited.Model().ID)
	}
	againExplicit, err := p.GetOrCreate("explicit-role")
	if err != nil {
		t.Fatal(err)
	}
	if againExplicit != explicit {
		t.Errorf("explicitly bound role model was rebuilt on unrelated live main model switch")
	}
}

func TestPoolGoaConfigGetterReturnsStoredConfig(t *testing.T) {
	p := newConfigurableRolesPool()
	cfg := &config.Config{ActiveProvider: "prov-x"}
	p.SetGoaConfig(cfg)
	if got := p.GoaConfig(); got != cfg {
		t.Errorf("GoaConfig() = %p, want %p", got, cfg)
	}
}

func TestPoolConfigureRolesConcurrentGetOrCreateRaceClean(t *testing.T) {
	p := newConfigurableRolesPool()
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				if _, err := p.GetOrCreate("coder"); err != nil {
					t.Errorf("GetOrCreate: %v", err)
					return
				}
				_ = p.RoleConfig("coder")
			}
		}()
	}
	for i := 0; i < 30; i++ {
		name := "model-a"
		if i%2 == 1 {
			name = "model-b"
		}
		p.ConfigureRoles(map[string]AgentConfig{"coder": {ModelName: name}})
	}
	wg.Wait()
}
