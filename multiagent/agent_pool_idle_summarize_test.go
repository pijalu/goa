// SPDX-License-Identifier: GPL-3.0-or-later

package multiagent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
)

// idlePoolProvider answers every request with a short text reply and counts
// provider Stream calls so tests can observe an idle summarize actually running.
type idlePoolProvider struct {
	api provider.Api

	mu    sync.Mutex
	calls int
}

func (p *idlePoolProvider) API() provider.Api { return p.api }

func (p *idlePoolProvider) Stream(_ provider.Model, _ provider.Context, _ provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	s := provider.NewAssistantMessageEventStream(8)
	go func() {
		s.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, Delta: "checkpoint summary"})
		s.End(&provider.AssistantMessage{
			Content:    []provider.ContentBlock{{Type: provider.ContentBlockText, Text: "checkpoint summary"}},
			StopReason: provider.StopReasonEndTurn,
		})
	}()
	return s, nil
}

func (p *idlePoolProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, ctx, provider.BuildSimpleOptions(model, opts))
}

func (p *idlePoolProvider) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

// TestAgentPool_EphemeralIdleSummarizeOverrideRunsAfterIdle verifies the pool
// abstraction: non-nil AgentConfig.IdleSummarize overrides inherited policy,
// arms after a completed turn, and runs summarize compression once the model
// has been waiting/idle for the configured delay (avoiding cache TTL expiry).
func TestAgentPool_EphemeralIdleSummarizeOverrideRunsAfterIdle(t *testing.T) {
	p := &idlePoolProvider{api: provider.Api(fmt.Sprintf("pool-idle-%d", time.Now().UnixNano()))}
	provider.RegisterApiProvider(p)
	mdl := provider.Model{ID: "idle-model", Name: "idle-model", Api: p.API(), Provider: provider.ProviderCustom, ContextWindow: 200_000}

	pool := NewAgentPool(mdl, provider.StreamOptions{}, nil)
	inherited := agentic.IdleSummarizeConfig{TriggerPercent: 50, Delay: time.Hour}
	pool.CompressionConfigFor = func(string) agentic.ContextCompressionConfig {
		return agentic.ContextCompressionConfig{IdleSummarize: inherited}
	}

	// nil override keeps pool-inherited compression policy.
	inheritAgent, err := pool.CreateEphemeralAgent("executor", AgentConfig{ModelName: mdl.ID})
	if err != nil {
		t.Fatalf("CreateEphemeralAgent (inherit): %v", err)
	}
	if got := inheritAgent.CompressionConfig().IdleSummarize; got != inherited {
		t.Fatalf("nil override changed inherited IdleSummarize: got %+v, want %+v", got, inherited)
	}

	idle := agentic.IdleSummarizeConfig{TriggerPercent: 0, Delay: 50 * time.Millisecond}
	agent, err := pool.CreateEphemeralAgent("executor", AgentConfig{
		ModelName:     mdl.ID,
		SystemPrompt:  "You are executor.",
		IdleSummarize: &idle,
	})
	if err != nil {
		t.Fatalf("CreateEphemeralAgent: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := agent.Run(ctx, strings.Repeat("initial task details ", 100)); err != nil {
		t.Fatalf("first turn failed: %v", err)
	}
	if got := agent.CompressionConfig().IdleSummarize; got != idle {
		t.Fatalf("agent IdleSummarize = %+v, want override %+v", got, idle)
	}
	delay, armed := agent.IdleSummarizeState()
	if !armed || delay != 50*time.Millisecond {
		t.Fatalf("after turn completion IdleSummarizeState = (delay=%v, armed=%v), want (50ms, true)", delay, armed)
	}
	if calls := p.count(); calls != 1 {
		t.Fatalf("expected 1 provider call before idle delay, got %d", calls)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && p.count() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	if p.count() < 2 {
		t.Fatal("idle summarize compression did NOT run after model waited past configured idle delay")
	}

	// A subsequent turn on the summarized context must succeed cleanly.
	if err := agent.Run(ctx, "continue with next step"); err != nil {
		t.Fatalf("turn after idle summarize failed: %v", err)
	}
}
