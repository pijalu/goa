// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/agentic"
)

func TestRuntimeAgentFactory_CapitalizedRoleKeys(t *testing.T) {
	oCfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"Orchestrator": {Model: "m-orch", Provider: "p-orch", ThinkingLevel: "xhigh"},
			"Executor":     {Model: "m-exec", Provider: "p-exec", AllowedTools: []string{"read"}},
		},
	}
	var rt *orchestrator.Runtime
	f := newRuntimeAgentFactory(NewOrchestratorAdapter(newMockPool(t), &config.Config{}, ""), oCfg, &rt)

	orch := f.agentConfig("orchestrator", "m-orch")
	if orch.ProviderID != "p-orch" || orch.ReasoningEffort != agentic.ReasoningEffortXHigh {
		t.Fatalf("orchestrator binding not resolved from capitalized key: %+v", orch)
	}
	if !strings.Contains(orch.SystemPrompt, "Workflow stages") || strings.Contains(orch.SystemPrompt, "specialist of a multi-agent team") {
		t.Fatalf("orchestrator must get coordinator system prompt, not specialist prompt, got %q", orch.SystemPrompt)
	}
	exec := f.agentConfig("executor", "m-exec")
	if exec.ProviderID != "p-exec" || len(exec.AllowedTools) != 1 || exec.SystemPrompt == "" {
		t.Fatalf("executor binding not resolved from capitalized key: %+v", exec)
	}

	roles := delegateRoles(oCfg)
	if !reflect.DeepEqual(roles, []string{"executor"}) {
		t.Fatalf("delegateRoles = %v, want sorted non-orchestrator lowercase roles [executor]", roles)
	}

	// Factory role checks are case-insensitive too.
	if _, err := f.acquire("Orchestrator", orch, false); err == nil {
		// Mock pool may succeed; just ensure release does not pool orchestrator.
		f.release("Orchestrator", nil, orch)
	}
}
