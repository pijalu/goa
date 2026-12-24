// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package multiagent

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider"
)

var pipelineCtxAPINonce atomic.Uint64

type pipelineCtxProvider struct {
	api    provider.Api
	mu     sync.Mutex
	calls  int
	onCall func(n int, ctx context.Context) (string, error)
}

func (p *pipelineCtxProvider) API() provider.Api { return p.api }

func (p *pipelineCtxProvider) Stream(model provider.Model, sc provider.Context, opts provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	p.mu.Lock()
	p.calls++
	n := p.calls
	p.mu.Unlock()
	text, err := p.onCall(n, sc.Context)
	if err != nil {
		return nil, err
	}
	result := provider.NewAssistantMessageEventStream(64)
	go func() {
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextStart, ContentIndex: 0})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: text})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextEnd, ContentIndex: 0})
		result.End(&provider.AssistantMessage{Content: []provider.ContentBlock{{Type: provider.ContentBlockText, Text: text}}})
	}()
	return result, nil
}

func (p *pipelineCtxProvider) StreamSimple(model provider.Model, sc provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, sc, provider.BuildSimpleOptions(model, opts))
}

func (p *pipelineCtxProvider) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func newPipelineCtxOrchestrator(t *testing.T, onCall func(n int, ctx context.Context) (string, error)) (*ForegroundOrchestrator, *pipelineCtxProvider) {
	t.Helper()
	api := provider.Api(fmt.Sprintf("test-pipeline-ctx-%d", pipelineCtxAPINonce.Add(1)))
	cp := &pipelineCtxProvider{api: api, onCall: onCall}
	provider.RegisterApiProvider(cp)
	mdl := provider.Model{
		ID: "pipe-ctx-model", Name: "pipe-ctx-model", Api: api,
		Provider: provider.ProviderCustom, InputTypes: []string{"text"},
		BaseURL: "http://localhost:9999/v1/chat/completions",
	}
	pool := NewAgentPool(mdl, provider.StreamOptions{}, nil)
	return NewForegroundOrchestrator(pool), cp
}

func TestRunPipelineHonorsCallerContextCancellation(t *testing.T) {
	twoStage := &Pipeline{
		ID: "ctx-pipe",
		Stages: []PipelineStage{
			{ID: "s1", Name: "s1", Agent: "s1", Prompt: "do one"},
			{ID: "s2", Name: "s2", Agent: "s2", Prompt: "do two"},
		},
	}
	t.Run("cancel during stage aborts promptly with context error and starts no later stage", func(t *testing.T) {
		checkPipelineCancelDuringStage(t, twoStage)
	})
	t.Run("cancel between stages stops before starting next stage", func(t *testing.T) {
		checkPipelineCancelBetweenStages(t, twoStage)
	})
	t.Run("already cancelled context starts no stage", func(t *testing.T) {
		checkPipelinePreCancelledStartsNothing(t, twoStage)
	})
}

func checkPipelineCancelDuringStage(t *testing.T, twoStage *Pipeline) {
	t.Helper()
	started := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	orch, cp := newPipelineCtxOrchestrator(t, func(n int, sc context.Context) (string, error) {
		if n == 1 {
			close(started)
			<-sc.Done()
			// Simulate transport surfacing a non-context error on socket close.
			return "", errors.New("transport closed unexpectedly")
		}
		return "later stage should not run", nil
	})
	go func() {
		select {
		case <-started:
			cancel()
		case <-ctx.Done():
		}
	}()
	err := orch.RunPipeline(ctx, twoStage, "task")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunPipeline error = %v, want context.Canceled", err)
	}
	if got := cp.count(); got != 1 {
		t.Fatalf("provider Stream calls = %d, want 1 (stage 2 must not start)", got)
	}
}

func checkPipelineCancelBetweenStages(t *testing.T, twoStage *Pipeline) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	orch, cp := newPipelineCtxOrchestrator(t, func(n int, _ context.Context) (string, error) {
		if n == 1 {
			cancel() // parent cancelled right as stage 1 finishes producing output
		}
		return fmt.Sprintf("stage-%d-output", n), nil
	})
	var mu sync.Mutex
	var enteredStages []string
	orch.ModeSwitchCallback = func(agent string) {
		mu.Lock()
		enteredStages = append(enteredStages, agent)
		mu.Unlock()
	}
	err := orch.RunPipeline(ctx, twoStage, "task")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunPipeline error after between-stage cancel = %v, want context.Canceled", err)
	}
	if got := cp.count(); got != 1 {
		t.Fatalf("provider Stream calls after between-stage cancel = %d, want 1", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(enteredStages) != 1 || enteredStages[0] != "s1" {
		t.Fatalf("stages entered = %v, want only [s1] (no stage 2 entry/progress after cancel)", enteredStages)
	}
}

func checkPipelinePreCancelledStartsNothing(t *testing.T, twoStage *Pipeline) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	orch, cp := newPipelineCtxOrchestrator(t, func(n int, _ context.Context) (string, error) {
		return "should never run", nil
	})
	entered := 0
	orch.ModeSwitchCallback = func(string) { entered++ }
	err := orch.RunPipeline(ctx, twoStage, "task")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-cancelled RunPipeline error = %v, want context.Canceled", err)
	}
	if cp.count() != 0 || entered != 0 {
		t.Fatalf("pre-cancelled RunPipeline started work: Stream calls=%d stages entered=%d, want 0/0", cp.count(), entered)
	}
}
