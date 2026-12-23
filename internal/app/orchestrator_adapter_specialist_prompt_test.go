// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/agentic"
)

// TestSpecialistSystemPrompt_RoleInstructions is the review-#6 regression:
// a user-defined role (e.g. a tester that runs the suite) carries its OWN
// instructions. Source of truth: orchestrator.roles.<role>.prompt (inline),
// else a user override file <promptDir>/orchestrate/roles/<role>.md. Both are
// appended AFTER the hub specialist base (team membership + reporting contract
// must survive), inline wins over the file, and a role with neither is
// unchanged. The orchestrator role never gets a specialist prompt.
func TestSpecialistSystemPrompt_RoleInstructions(t *testing.T) {
	base := specialistSystemPrompt("tester", "", "")
	if !strings.Contains(base, `"tester"`) || !strings.Contains(base, "final message") {
		t.Fatalf("base prompt should still be the hub specialist template; got:\n%s", base)
	}

	inline := specialistSystemPrompt("tester", "", "Run `go test -race ./...` and report the failing packages.")
	if !strings.Contains(inline, "go test -race") {
		t.Errorf("inline role prompt missing; got:\n%s", inline)
	}
	assertAppendedAfterBase(t, inline, base, "inline")

	// User override file: <promptDir>/orchestrate/roles/<role>.md.
	dir := t.TempDir()
	filePrompt := "You are the release gate: run the full test suite twice and diff the results."
	writeSpecialistRoleFile(t, dir, "tester", filePrompt)
	fromFile := specialistSystemPrompt("tester", dir, "")
	if !strings.Contains(fromFile, filePrompt) {
		t.Errorf("role prompt file not picked up; got:\n%s", fromFile)
	}
	assertAppendedAfterBase(t, fromFile, base, "file")

	// Inline wins over the file when both are present.
	both := specialistSystemPrompt("tester", dir, "INLINE-WINS")
	if !strings.Contains(both, "INLINE-WINS") || strings.Contains(both, filePrompt) {
		t.Errorf("inline role prompt should take precedence over the file; got:\n%s", both)
	}

	// A role without instructions is exactly the base; the orchestrator stays empty.
	if got := specialistSystemPrompt("coder", dir, ""); got != specialistSystemPrompt("coder", "", "") {
		t.Errorf("a role without a role file must be unchanged; got %q", got)
	}
	if got := specialistSystemPrompt("orchestrator", dir, "should be ignored"); got != "" {
		t.Errorf("orchestrator role must not get a specialist prompt; got %q", got)
	}
}

// writeSpecialistRoleFile creates <dir>/orchestrate/roles/<role>.md with body.
func writeSpecialistRoleFile(t *testing.T, dir, role, body string) {
	t.Helper()
	roles := filepath.Join(dir, "orchestrate", "roles")
	if err := os.MkdirAll(roles, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(roles, role+".md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// assertAppendedAfterBase fails unless got starts with the specialist base
// template, i.e. the role instructions were appended after it.
func assertAppendedAfterBase(t *testing.T, got, base, source string) {
	t.Helper()
	if !strings.HasPrefix(got, base) {
		t.Errorf("%s role instructions must be appended AFTER the specialist base:\n%s", source, got)
	}
}

// TestSpecialistSystemPrompt_RendersRole pins C2: a delegated specialist gets
// the hub_specialist role prompt naming its role and the reporting contract
// (self-contained result for the orchestrator); the orchestrator role gets no
// override so the pool's own role-prompt resolution applies.
func TestSpecialistSystemPrompt_RendersRole(t *testing.T) {
	reviewer := specialistSystemPrompt("reviewer", "", "")
	if !strings.Contains(reviewer, `"reviewer"`) {
		t.Errorf("specialist prompt should name the role; got:\n%s", reviewer)
	}
	for _, want := range []string{"orchestrator", "final message"} {
		if !strings.Contains(reviewer, want) {
			t.Errorf("specialist prompt missing %q; got:\n%s", want, reviewer)
		}
	}
	if got := specialistSystemPrompt("orchestrator", "", ""); got != "" {
		t.Errorf("orchestrator role must not get the specialist prompt; got %q", got)
	}
	if got := specialistSystemPrompt("coder", "/nonexistent-prompt-dir", ""); !strings.Contains(got, `"coder"`) {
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
	if orch.SystemPrompt == "" || !strings.Contains(orch.SystemPrompt, "Workflow stages") {
		t.Errorf("orchestrator system prompt must carry coordinator workflow; got %q", orch.SystemPrompt)
	}
	if !orch.ExactAllowedTools {
		t.Errorf("orchestrator must use ExactAllowedTools so read-only defaults never fall back to all pool tools")
	}
	if orch.ProviderID != "zai" {
		t.Errorf("orchestrator provider = %q, want zai", orch.ProviderID)
	}
}

// TestRuntimeAgentFactory_AgentConfigCarriesRoleInstructions is the review-#6
// adapter seam: orchestrator.roles.<role>.prompt reaches the role agent's
// system prompt (after the hub specialist base) in every topology, since the
// factory's agentConfig is topology-agnostic. A tester role can therefore be
// told to run the test suite without touching Go code.
func TestRuntimeAgentFactory_AgentConfigCarriesRoleInstructions(t *testing.T) {
	oCfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "m"},
			"tester":       {Model: "m", Prompt: "Run `go test -race ./...` and report failing packages.", AllowedTools: []string{"bash"}},
			"coder":        {Model: "m"},
		},
	}
	var rt *orchestrator.Runtime
	f := newRuntimeAgentFactory(NewOrchestratorAdapter(newMockPool(t), &config.Config{}, ""), oCfg, &rt)

	tester := f.agentConfig("tester", "m")
	if !strings.Contains(tester.SystemPrompt, "go test -race") {
		t.Errorf("tester system prompt missing the role's instructions; got %q", tester.SystemPrompt)
	}
	if !strings.Contains(tester.SystemPrompt, `"tester"`) || !strings.Contains(tester.SystemPrompt, "final message") {
		t.Errorf("tester system prompt must keep the hub specialist base; got %q", tester.SystemPrompt)
	}
	if len(tester.AllowedTools) != 1 || tester.AllowedTools[0] != "bash" {
		t.Errorf("tester allowed tools = %v, want [bash]", tester.AllowedTools)
	}
	coder := f.agentConfig("coder", "m")
	if strings.Contains(coder.SystemPrompt, "go test") {
		t.Errorf("role instructions leaked into another role: %q", coder.SystemPrompt)
	}
	if orch := f.agentConfig("orchestrator", "m"); orch.SystemPrompt == "" ||
		strings.Contains(orch.SystemPrompt, "Your role instructions:") ||
		strings.Contains(orch.SystemPrompt, "Your coordinator role instructions") {
		t.Errorf("orchestrator must get its own coordinator prompt without adopting tester instructions; got %q", orch.SystemPrompt)
	}
}

// TestRuntimeAgentFactory_AgentConfigCarriesRoleThinkingLevel is the review-#2
// adapter seam: orchestrator.roles.<role>.thinking_level becomes the role's
// explicit ReasoningEffort so two roles on the SAME model can run at different
// levels (xhigh for review, high for work). A role without a level leaves the
// field empty so the pool resolves the model's own level.
func TestRuntimeAgentFactory_AgentConfigCarriesRoleThinkingLevel(t *testing.T) {
	oCfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "m", ThinkingLevel: "high"},
			"reviewer":     {Model: "m", ThinkingLevel: "xhigh"},
			"coder":        {Model: "m"},
		},
	}
	var rt *orchestrator.Runtime
	f := newRuntimeAgentFactory(NewOrchestratorAdapter(newMockPool(t), &config.Config{}, ""), oCfg, &rt)

	if got := f.agentConfig("reviewer", "m").ReasoningEffort; got != agentic.ReasoningEffortXHigh {
		t.Errorf("reviewer ReasoningEffort = %q, want xhigh (role thinking_level)", got)
	}
	if got := f.agentConfig("coder", "m").ReasoningEffort; got != "" {
		t.Errorf("coder ReasoningEffort = %q, want empty (no role level → model level applies)", got)
	}
	if got := f.agentConfig("orchestrator", "m").ReasoningEffort; got != agentic.ReasoningEffortHigh {
		t.Errorf("orchestrator ReasoningEffort = %q, want high (role thinking_level)", got)
	}
}

// TestConfigureRoleModels_NoImplicitMedium pins the fix to the legacy
// planner/coder/companion wiring: when no thinking_levels.<role> is configured
// the role's ReasoningEffort stays EMPTY so the pool resolves the role model's
// own thinking level. GetThinkingLevel returned "medium" for an unset role,
// which the pool treated as an explicit override and never consulted the model.
func TestConfigureRoleModels_NoImplicitMedium(t *testing.T) {
	pool := newMockPool(t)
	cfg := &config.Config{Models: []config.ModelConfig{{ID: "m-coder", ThinkingLevel: "xhigh"}}}
	cfg.MultiAgent.CoderModel = "m-coder"
	cfg.MultiAgent.PlannerModel = "m-coder"
	cfg.MultiAgent.CompanionModel = "m-coder"
	cfg.ThinkingLevels.Planner = "low" // explicit role level still wins

	configureRoleModels(pool, cfg, nil)

	if coder := pool.RoleConfig("coder").ReasoningEffort; coder != "" {
		t.Errorf("coder ReasoningEffort = %q, want empty (no role level configured; model level xhigh must apply)", coder)
	}
	if planner := pool.RoleConfig("planner").ReasoningEffort; planner != agentic.ReasoningEffortLow {
		t.Errorf("planner ReasoningEffort = %q, want low (explicit thinking_levels.planner)", planner)
	}
	if companion := pool.RoleConfig("companion").ReasoningEffort; companion != agentic.ReasoningEffortXHigh {
		t.Errorf("companion ReasoningEffort = %q, want xhigh (companion falls back to ITS model's level, never the forced medium)", companion)
	}
	// Without any model level either, nothing is forced: the pool resolves it.
	cfg.Models[0].ThinkingLevel = ""
	cfg.ThinkingLevels.Planner = ""
	configureRoleModels(pool, cfg, nil)
	for _, role := range []string{"coder", "planner", "companion"} {
		if got := pool.RoleConfig(role).ReasoningEffort; got != "" {
			t.Errorf("%s ReasoningEffort = %q, want empty (no role or model level → per-model hook decides)", role, got)
		}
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
