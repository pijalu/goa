// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/agentic"
)

// TestSpecialistSystemPrompt_RendersRole pins C2: a delegated specialist gets
// the hub_specialist role prompt naming its role and the reporting contract
// (self-contained result for the orchestrator); the orchestrator role gets no
// override so the pool's own role-prompt resolution applies.
func TestSpecialistSystemPrompt_RendersRole(t *testing.T) {
	reviewer := specialistSystemPrompt("reviewer", "")
	if !strings.Contains(reviewer, `"reviewer"`) {
		t.Errorf("specialist prompt should name the role; got:\n%s", reviewer)
	}
	for _, want := range []string{"orchestrator", "final message"} {
		if !strings.Contains(reviewer, want) {
			t.Errorf("specialist prompt missing %q; got:\n%s", want, reviewer)
		}
	}
	if got := specialistSystemPrompt("orchestrator", ""); got != "" {
		t.Errorf("orchestrator role must not get the specialist prompt; got %q", got)
	}
	if got := specialistSystemPrompt("coder", "/nonexistent-prompt-dir"); !strings.Contains(got, `"coder"`) {
		t.Errorf("embedded template should render without a user prompt dir; got %q", got)
	}
}

// TestRuntimeAgentFactory_AgentConfigCarriesRolePromptAndBinding verifies the
// per-role agent config the factory hands to the pool: a specialist carries
// the role system prompt plus its provider/model/allowed-tools binding, while
// the orchestrator role leaves the prompt to the hub orchestrator template.
func TestRuntimeAgentFactory_AgentConfigCarriesRolePromptAndBinding(t *testing.T) {
	oCfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "glm-5-4", Provider: "zai"},
			"reviewer":     {Model: "k3-1-pro", Provider: "kimi-code", AllowedTools: []string{"read", "search"}},
		},
	}
	var rt *orchestrator.Runtime
	f := newRuntimeAgentFactory(NewOrchestratorAdapter(newMockPool(t), &config.Config{}, ""), oCfg, &rt)

	reviewer := f.agentConfig("reviewer", "k3-1-pro")
	if reviewer.ModelName != "k3-1-pro" || reviewer.ProviderID != "kimi-code" {
		t.Errorf("reviewer binding = %s@%s, want k3-1-pro@kimi-code", reviewer.ModelName, reviewer.ProviderID)
	}
	if len(reviewer.AllowedTools) != 2 {
		t.Errorf("reviewer allowed tools = %v, want [read search]", reviewer.AllowedTools)
	}
	if !strings.Contains(reviewer.SystemPrompt, `"reviewer"`) {
		t.Errorf("reviewer system prompt should be the hub specialist prompt; got %q", reviewer.SystemPrompt)
	}

	orch := f.agentConfig("orchestrator", "glm-5-4")
	if orch.SystemPrompt != "" {
		t.Errorf("orchestrator system prompt should be left to the pool; got %q", orch.SystemPrompt)
	}
	if orch.ProviderID != "zai" {
		t.Errorf("orchestrator provider = %q, want zai", orch.ProviderID)
	}
}

// TestApplyToolCall_DeltasDoNotInflateToolCallCount pins the stats fix that
// accompanied F6: streamed input deltas are chunks of ONE tool call and must
// not be counted as tool calls (a single delegate call reported 54).
func TestApplyToolCall_DeltasDoNotInflateToolCallCount(t *testing.T) {
	h := orchestrator.NewAgentHandle("orchestrator-1", "orchestrator", "m")
	for _, chunk := range []string{`{"role":"co`, `der","task":"`, `write"}`} {
		applyToolCall(h, nil, agentic.OutputEvent{Type: agentic.EventToolCall, ToolName: "delegate", ToolInput: chunk, ToolCallID: "c1", IsDelta: true})
	}
	applyToolCall(h, nil, agentic.OutputEvent{Type: agentic.EventToolCall, ToolName: "delegate", ToolInput: `{"role":"coder","task":"write"}`, ToolCallID: "c1"})
	if got := h.Stats.Snapshot().ToolCalls; got != 1 {
		t.Errorf("ToolCalls = %d, want 1 (deltas are not calls)", got)
	}
}
