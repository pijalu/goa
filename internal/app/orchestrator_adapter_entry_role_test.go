// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/agentic"
)

func toolNamesOf(tools []agentic.Tool) map[string]bool {
	out := map[string]bool{}
	for _, t := range tools {
		if t != nil {
			out[t.Schema().Name] = true
		}
	}
	return out
}

func assertToolsPresent(t *testing.T, agent *agentic.Agent, want []string) {
	t.Helper()
	names := toolNamesOf(agent.Tools())
	for _, w := range want {
		if !names[w] {
			t.Errorf("agent missing tool %q (tools=%v)", w, names)
		}
	}
}

func assertToolsAbsent(t *testing.T, agent *agentic.Agent, absent []string) {
	t.Helper()
	names := toolNamesOf(agent.Tools())
	for _, a := range absent {
		if names[a] {
			t.Errorf("agent must NOT have tool %q", a)
		}
	}
}

func newLeadEntryRoleFactory(t *testing.T) (*runtimeAgentFactory, config.OrchestratorConfig) {
	t.Helper()
	oCfg := config.OrchestratorConfig{
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub", EntryRole: "Lead"},
		Roles: map[string]config.OrchestratorRole{
			"lead":         {Model: "m-lead", Provider: "p1", Prompt: "Lead coordinator focus"},
			"worker":       {Model: "m-worker", Provider: "p1"},
			"orchestrator": {Model: "m-spec", Provider: "p1"},
		},
		Pool: config.OrchestratorPoolConfig{MaxTotalAgents: 4},
	}
	adapter := NewOrchestratorAdapter(newMockPool(t), &config.Config{ActiveModel: "mock-model", ActiveProvider: "mock"}, "")
	orchPool := orchestrator.NewBoundedAgentPool(oCfg, func(role, model string, _ orchestrator.AcquireOptions) (*orchestrator.AgentHandle, error) {
		return orchestrator.NewAgentHandle("", role, model), nil
	})
	rt, err := orchestrator.NewRuntime(oCfg, orchPool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rtPtr := rt
	return newRuntimeAgentFactory(adapter, oCfg, &rtPtr), oCfg
}

func TestRuntimeAgentFactory_CustomEntryRolePromptsAndDelegateRoles(t *testing.T) {
	f, oCfg := newLeadEntryRoleFactory(t)
	if f.coordinatorRole() != "lead" {
		t.Fatalf("factory coordinatorRole = %q, want lead", f.coordinatorRole())
	}
	leadCfg := f.agentConfig("Lead", "m-lead")
	if !leadCfg.ExactAllowedTools {
		t.Errorf("entry role must use ExactAllowedTools=true for read-only default tools")
	}
	if !strings.Contains(leadCfg.SystemPrompt, "Lead coordinator focus") || strings.Contains(leadCfg.SystemPrompt, "specialist of a multi-agent team") {
		t.Errorf("lead system prompt must be coordinator prompt with inline instructions, got:\n%s", leadCfg.SystemPrompt)
	}
	workerCfg := f.agentConfig("worker", "m-worker")
	if !strings.Contains(workerCfg.SystemPrompt, "specialist of a multi-agent team") || workerCfg.ExactAllowedTools {
		t.Errorf("worker must get specialist prompt and non-exact tools: %+v", workerCfg)
	}

	roles := strings.Join(delegateRoles(oCfg), ",")
	if strings.Contains(roles, "lead") || !strings.Contains(roles, "worker") || !strings.Contains(roles, "orchestrator") {
		t.Fatalf("delegateRoles for entry_role=lead = %v, want [orchestrator worker]", roles)
	}
}

func TestRuntimeAgentFactory_CustomEntryRoleHandleToolsAndRelease(t *testing.T) {
	f, _ := newLeadEntryRoleFactory(t)
	coordTools := []string{"delegate", "rework", "ask_user"}

	leadCfg := f.agentConfig("lead", "m-lead")
	leadAgent, err := f.acquire("lead", leadCfg, true)
	if err != nil {
		t.Fatalf("acquire lead agent: %v", err)
	}
	_ = f.newHandle("lead", "m-lead", leadAgent, leadCfg)
	assertToolsPresent(t, leadAgent, coordTools)

	workerCfg := f.agentConfig("worker", "m-worker")
	workerAgent, err := f.acquire("worker", workerCfg, true)
	if err != nil {
		t.Fatalf("acquire worker agent: %v", err)
	}
	_ = f.newHandle("worker", "m-worker", workerAgent, workerCfg)
	assertToolsAbsent(t, workerAgent, coordTools)

	f.release("lead", leadAgent, leadCfg)
	f.mu.Lock()
	_, leadPooled := f.pool["lead"]
	f.mu.Unlock()
	if leadPooled {
		t.Error("coordinator role lead must not be pooled on release")
	}
}
