// SPDX-License-Identifier: GPL-3.0-or-later

package multiagent

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
)

// cancelObservingProvider opens a provider stream that stays open until the
// request context is cancelled — mirroring a real model stream during a turn.
type cancelObservingProvider struct {
	api provider.Api

	once    sync.Once
	started chan struct{}
}

func (p *cancelObservingProvider) API() provider.Api { return p.api }

func (p *cancelObservingProvider) Stream(_ provider.Model, ctx provider.Context, _ provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	goCtx := ctx.GoContext()
	stream := provider.NewAssistantMessageEventStream(8)
	p.once.Do(func() { close(p.started) })
	go func() {
		<-goCtx.Done()
		stream.CloseWithError(goCtx.Err())
	}()
	return stream, nil
}

func (p *cancelObservingProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, ctx, provider.StreamOptions{SessionID: opts.SessionID})
}

var _ agentic.ContextTool = (*AgentTool)(nil)

// TestAgentToolForegroundHonoursExecuteContext proves the `agent` tool's
// foreground child model run inherits the caller's context (so agentic's tool
// dispatcher cancelling execCtx on ESC / turn stop stops the child model).
func TestAgentToolForegroundHonoursExecuteContext(t *testing.T) {
	p := &cancelObservingProvider{
		api:     provider.Api(fmt.Sprintf("agent-tool-cancel-%d", time.Now().UnixNano())),
		started: make(chan struct{}),
	}
	provider.RegisterApiProvider(p)
	mdl := provider.Model{ID: "cancel-model", Name: "cancel-model", Api: p.API(), Provider: provider.ProviderCustom}

	pool := NewAgentPool(mdl, provider.StreamOptions{}, []agentic.Tool{})
	pool.ModelFactory = func(string) (provider.Model, error) { return mdl, nil }

	tool := &AgentTool{
		Pool:        pool,
		CurrentMode: func() internal.ModeState { return internal.ModeState{} },
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := tool.ExecuteContext(ctx, `{"prompt":"do work","description":"cancel me"}`)
		done <- err
	}()

	select {
	case <-p.started:
	case <-time.After(2 * time.Second):
		t.Fatal("child sub-agent model stream never started")
	}

	// Give the child turn a moment inside the blocking provider stream.
	time.Sleep(20 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("foreground child model returned before ctx cancellation")
	default:
	}

	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected cancellation error from foreground sub-agent")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("foreground sub-agent model did NOT stop after ExecuteContext ctx cancellation")
	}
}

// TestForegroundOrchestratorCancelStopsRunAndStage verifies Cancel() aborts the
// armed run context and stage context together, and Running() reflects state.
func TestForegroundOrchestratorCancelStopsRunAndStage(t *testing.T) {
	pool := NewAgentPool(provider.Model{}, provider.StreamOptions{}, nil)
	o := NewForegroundOrchestrator(pool)
	if o.Running() {
		t.Fatal("new orchestrator should not report Running before start")
	}
	ctx := o.startRunContext(context.Background())
	defer o.finishRunContext()
	if !o.Running() {
		t.Fatal("orchestrator should report Running after startRunContext")
	}
	stageCancelled := false
	o.setStageCancel(func() { stageCancelled = true })

	o.Cancel()
	if ctx.Err() != context.Canceled {
		t.Fatalf("run context Err = %v, want context.Canceled", ctx.Err())
	}
	if !stageCancelled {
		t.Fatal("Cancel() did not invoke active stage cancel")
	}
}
