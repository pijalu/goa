// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/multiagent"
)

// wirePromptProvider records the system prompt and tool names that reach the
// provider layer so tests assert what the model ACTUALLY receives on the wire,
// not just intermediate structs.
type wirePromptProvider struct {
	api provider.Api

	mu     sync.Mutex
	prompt []string
	tools  [][]string
}

func (p *wirePromptProvider) API() provider.Api { return p.api }

func (p *wirePromptProvider) Stream(_ provider.Model, ctx provider.Context, _ provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	names := make([]string, 0, len(ctx.Tools))
	for _, t := range ctx.Tools {
		names = append(names, t.Name)
	}
	p.mu.Lock()
	p.prompt = append(p.prompt, ctx.SystemPrompt)
	p.tools = append(p.tools, names)
	p.mu.Unlock()

	stream := provider.NewAssistantMessageEventStream(8)
	go func() {
		msg := &provider.AssistantMessage{Content: []provider.ContentBlock{{Type: provider.ContentBlockText, Text: "done"}}}
		stream.End(msg)
	}()
	return stream, nil
}

func (p *wirePromptProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, ctx, provider.StreamOptions{})
}

func hasToolName(tools []string, name string) bool {
	for _, t := range tools {
		if t == name {
			return true
		}
	}
	return false
}

func countToolName(tools []string, name string) int {
	n := 0
	for _, t := range tools {
		if t == name {
			n++
		}
	}
	return n
}

// TestWirePrompt_OrchestratorAndRolePrompts verifies on the provider wire that
// the coordinator receives its real workflow system prompt + its own role
// prompt + base context and read-only + orchestration tools (no bash/edit/write),
// while specialists receive role contract + focus + their role prompt + base
// context + full tools.
func TestWirePrompt_OrchestratorAndRolePrompts(t *testing.T) {
	wp := &wirePromptProvider{api: provider.Api(fmt.Sprintf("wire-probe-%d", time.Now().UnixNano()))}
	provider.RegisterApiProvider(wp)

	baseTools := []agentic.Tool{
		&staticTool{name: "read", result: "ok"}, &staticTool{name: "search", result: "ok"},
		&staticTool{name: "grep", result: "ok"},
		&staticTool{name: "edit", result: "ok"}, &staticTool{name: "write", result: "ok"}, &staticTool{name: "bash", result: "ok"},
	}
	mdl := provider.Model{ID: "wire-model", Name: "wire-model", Api: wp.API(), Provider: provider.ProviderCustom}
	pool := multiagent.NewAgentPool(mdl, provider.StreamOptions{}, baseTools)
	pool.ModelFactory = func(modelName string) (provider.Model, error) { return mdl, nil }

	oCfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "wire-model", Provider: "wire", Prompt: "ORCH CUSTOM PROMPT"},
			"executor":     {Model: "wire-model", Provider: "wire", Prompt: "EXEC CUSTOM ROLE PROMPT"},
		},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub"},
	}
	cfg := &config.Config{ActiveProvider: "wire", ActiveModel: "wire-model"}
	adapter := NewOrchestratorAdapter(pool, cfg, "")
	const baseCtx = "<tool_usage>BASE TOOL USAGE RULES</tool_usage>\n\n<project_context>BASE AGENTS CONTEXT</project_context>"
	adapter.SetBasePromptBuilder(func(string) string { return baseCtx })

	var rt *orchestrator.Runtime
	f := newRuntimeAgentFactory(adapter, oCfg, &rt)

	// Static across turns / builds: identical system prompt bytes every time.
	orchSysA := f.agentConfig("orchestrator", "wire-model").SystemPrompt
	orchSysB := f.agentConfig("orchestrator", "wire-model").SystemPrompt
	if orchSysA == "" || orchSysA != orchSysB {
		t.Fatalf("coordinator system prompt must be non-empty and static across builds")
	}

	for _, role := range []string{"orchestrator", "executor"} {
		h, err := f.build(role, "wire-model", orchestrator.AcquireOptions{Fresh: true})
		if err != nil {
			t.Fatalf("build %s: %v", role, err)
		}
		if err := h.Run(context.Background(), "TASK FOR "+role); err != nil {
			t.Fatalf("run %s: %v", role, err)
		}
	}

	wp.mu.Lock()
	defer wp.mu.Unlock()
	if len(wp.prompt) != 2 {
		t.Fatalf("expected 2 provider calls, got %d", len(wp.prompt))
	}

	orchPrompt, execPrompt := wp.prompt[0], wp.prompt[1]
	orchTools, execTools := wp.tools[0], wp.tools[1]

	// Coordinator wire system prompt checks.
	for _, want := range []string{
		"ORCH CUSTOM PROMPT",
		"Workflow stages",
		"Passing information between agents",
		"STATUS: PASS", "STATUS: ISSUES", "STATUS: BLOCKED",
		"- executor:",
		"BASE TOOL USAGE RULES", "BASE AGENTS CONTEXT",
	} {
		if !strings.Contains(orchPrompt, want) {
			t.Errorf("orchestrator wire SystemPrompt missing %q (len=%d)", want, len(orchPrompt))
		}
	}
	if strings.Contains(orchPrompt, "Your role instructions:\n\nEXEC CUSTOM ROLE PROMPT") {
		t.Errorf("executor custom role instructions leaked into coordinator role instructions")
	}
	if strings.Contains(orchPrompt, "You are a orchestrator agent. Be concise and thorough.") {
		t.Errorf("orchestrator received generic 54-char pool fallback prompt on wire")
	}
	if !strings.Contains(orchPrompt, "Your coordinator role instructions\n\nORCH CUSTOM PROMPT") {
		t.Errorf("coordinator custom prompt not placed in coordinator instructions section:\n%s", orchPrompt)
	}

	for _, want := range []string{"delegate", "rework", "ask_user", "read", "search"} {
		if countToolName(orchTools, want) != 1 {
			t.Errorf("coordinator wire tools %v: want %q exactly once", orchTools, want)
		}
	}
	for _, forbidden := range []string{"bash", "edit", "write"} {
		if hasToolName(orchTools, forbidden) {
			t.Errorf("coordinator default tools must exclude mutating tool %q; got %v", forbidden, orchTools)
		}
	}

	// Specialist (executor) wire system prompt checks.
	for _, want := range []string{
		`"executor"`, "Role focus", "EXEC CUSTOM ROLE PROMPT",
		"STATUS: PASS", "STATUS: ISSUES", "STATUS: BLOCKED", "final message",
		"BASE TOOL USAGE RULES", "BASE AGENTS CONTEXT",
	} {
		if !strings.Contains(execPrompt, want) {
			t.Errorf("executor wire SystemPrompt missing %q; got:\n%s", want, execPrompt)
		}
	}
	if strings.Contains(execPrompt, "ORCH CUSTOM PROMPT") {
		t.Errorf("coordinator custom prompt leaked into executor prompt")
	}
	if strings.Index(execPrompt, "EXEC CUSTOM ROLE PROMPT") < strings.Index(execPrompt, "Handoff report contract") ||
		strings.Index(execPrompt, "EXEC CUSTOM ROLE PROMPT") > strings.Index(execPrompt, "BASE TOOL USAGE RULES") {
		t.Errorf("expected order: handoff contract -> role instructions -> base context; got indices %d / %d / %d",
			strings.Index(execPrompt, "Handoff report contract"),
			strings.Index(execPrompt, "EXEC CUSTOM ROLE PROMPT"),
			strings.Index(execPrompt, "BASE TOOL USAGE RULES"))
	}
	for _, want := range []string{"bash", "edit", "write", "read", "search"} {
		if !hasToolName(execTools, want) {
			t.Errorf("executor wire tools %v: missing expected tool %q", execTools, want)
		}
	}
	for _, forbidden := range []string{"delegate", "rework"} {
		if hasToolName(execTools, forbidden) {
			t.Errorf("specialist must not get coordinator orchestration tool %q; got %v", forbidden, execTools)
		}
	}
}
