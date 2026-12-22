// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"context"
	"fmt"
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

// TestWirePromptProbe_OrchestratorAndRolePrompts is an empirical probe of the
// system prompts and tools reaching the provider for hub roles.
func TestWirePromptProbe_OrchestratorAndRolePrompts(t *testing.T) {
	wp := &wirePromptProvider{api: provider.Api(fmt.Sprintf("wire-probe-%d", time.Now().UnixNano()))}
	provider.RegisterApiProvider(wp)

	baseTools := []agentic.Tool{
		&staticTool{name: "read", result: "ok"}, &staticTool{name: "search", result: "ok"},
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
	var rt *orchestrator.Runtime
	f := newRuntimeAgentFactory(NewOrchestratorAdapter(pool, cfg, ""), oCfg, &rt)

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
	t.Logf("ORCHESTRATOR wire SystemPrompt (%d chars): %q", len(wp.prompt[0]), wp.prompt[0])
	t.Logf("ORCHESTRATOR wire tools: %v", wp.tools[0])
	t.Logf("EXECUTOR wire SystemPrompt (%d chars): %q", len(wp.prompt[1]), wp.prompt[1])
	t.Logf("EXECUTOR wire tools: %v", wp.tools[1])
}
