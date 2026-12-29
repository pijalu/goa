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
	f := newIdleSummarizeFixture()
	inherited := f.installInheritedPolicy()

	// nil override keeps pool-inherited compression policy.
	inheritAgent := f.mustEphemeral(t, "inherit", AgentConfig{ModelName: f.model.ID})
	assertInheritedIdleSummarize(t, inheritAgent, inherited)

	idle := agentic.IdleSummarizeConfig{TriggerPercent: 0, Delay: 50 * time.Millisecond}
	agent := f.mustEphemeral(t, "", AgentConfig{
		ModelName:     f.model.ID,
		SystemPrompt:  "You are executor.",
		IdleSummarize: &idle,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := agent.Run(ctx, strings.Repeat("initial task details ", 100)); err != nil {
		t.Fatalf("first turn failed: %v", err)
	}
	assertIdleSummarizeArmedAfterTurn(t, agent, idle)
	if calls := f.provider.count(); calls != 1 {
		t.Fatalf("expected 1 provider call before idle delay, got %d", calls)
	}
	f.awaitIdleSummarizeCall(t)

	// A subsequent turn on the summarized context must succeed cleanly.
	if err := agent.Run(ctx, "continue with next step"); err != nil {
		t.Fatalf("turn after idle summarize failed: %v", err)
	}
}

// idleSummarizeFixture bundles the provider, model and pool shared by the
// idle-summarize pool tests.
type idleSummarizeFixture struct {
	provider *idlePoolProvider
	model    provider.Model
	pool     *AgentPool
}

func newIdleSummarizeFixture() *idleSummarizeFixture {
	p := &idlePoolProvider{api: provider.Api(fmt.Sprintf("pool-idle-%d", time.Now().UnixNano()))}
	provider.RegisterApiProvider(p)
	mdl := provider.Model{ID: "idle-model", Name: "idle-model", Api: p.API(), Provider: provider.ProviderCustom, ContextWindow: 200_000}
	return &idleSummarizeFixture{provider: p, model: mdl, pool: NewAgentPool(mdl, provider.StreamOptions{}, nil)}
}

func (f *idleSummarizeFixture) installInheritedPolicy() agentic.IdleSummarizeConfig {
	inherited := agentic.IdleSummarizeConfig{TriggerPercent: 50, Delay: time.Hour}
	f.pool.CompressionConfigFor = func(string) agentic.ContextCompressionConfig {
		return agentic.ContextCompressionConfig{IdleSummarize: inherited}
	}
	return inherited
}

func (f *idleSummarizeFixture) mustEphemeral(t *testing.T, label string, cfg AgentConfig) *agentic.Agent {
	t.Helper()
	a, err := f.pool.CreateEphemeralAgent("executor", cfg)
	if err != nil {
		if label != "" {
			t.Fatalf("CreateEphemeralAgent (%s): %v", label, err)
		}
		t.Fatalf("CreateEphemeralAgent: %v", err)
	}
	return a
}

func assertInheritedIdleSummarize(t *testing.T, agent *agentic.Agent, inherited agentic.IdleSummarizeConfig) {
	t.Helper()
	if got := agent.CompressionConfig().IdleSummarize; got != inherited {
		t.Fatalf("nil override changed inherited IdleSummarize: got %+v, want %+v", got, inherited)
	}
}

func assertIdleSummarizeArmedAfterTurn(t *testing.T, agent *agentic.Agent, idle agentic.IdleSummarizeConfig) {
	t.Helper()
	if got := agent.CompressionConfig().IdleSummarize; got != idle {
		t.Fatalf("agent IdleSummarize = %+v, want override %+v", got, idle)
	}
	delay, armed := agent.IdleSummarizeState()
	if !armed || delay != 50*time.Millisecond {
		t.Fatalf("after turn completion IdleSummarizeState = (delay=%v, armed=%v), want (50ms, true)", delay, armed)
	}
}

func (f *idleSummarizeFixture) awaitIdleSummarizeCall(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && f.provider.count() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	if f.provider.count() < 2 {
		t.Fatal("idle summarize compression did NOT run after model waited past configured idle delay")
	}
}
