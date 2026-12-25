// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package multiagent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider"
	gorole "github.com/pijalu/goa/internal/role"
)

var abortedStreamAPINonce atomic.Uint64

type abortedStreamPlan struct {
	chunks     []string
	holdCancel bool
	reply      string
}

type abortedStreamProvider struct {
	api     provider.Api
	mu      sync.Mutex
	onCall  func(n int, userText string) abortedStreamPlan
	calls   int
	lastUsr map[int]string
}

func (p *abortedStreamProvider) API() provider.Api { return p.api }

func lastUserText(msgs []provider.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != provider.RoleUser {
			continue
		}
		var b strings.Builder
		for _, cb := range msgs[i].Content {
			b.WriteString(cb.Text)
		}
		return b.String()
	}
	return ""
}

func (p *abortedStreamProvider) Stream(model provider.Model, sc provider.Context, opts provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	p.mu.Lock()
	p.calls++
	n := p.calls
	lu := lastUserText(sc.Messages)
	p.lastUsr[n] = lu
	p.mu.Unlock()

	plan := p.onCall(n, lu)
	result := provider.NewAssistantMessageEventStream(64)
	go func() {
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextStart, ContentIndex: 0})
		if plan.holdCancel {
			for _, ch := range plan.chunks {
				result.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: ch})
			}
			<-sc.Context.Done()
			result.CloseWithError(sc.Context.Err())
			return
		}
		text := plan.reply
		if text == "" {
			text = strings.Join(plan.chunks, "")
		}
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: text})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextEnd, ContentIndex: 0})
		result.End(&provider.AssistantMessage{Content: []provider.ContentBlock{{Type: provider.ContentBlockText, Text: text}}})
	}()
	return result, nil
}

func (p *abortedStreamProvider) StreamSimple(model provider.Model, sc provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, sc, provider.BuildSimpleOptions(model, opts))
}

func (p *abortedStreamProvider) lastUserForCall(n int) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastUsr[n]
}

func newAbortedStreamOrchestrator(t *testing.T, onCall func(n int, userText string) abortedStreamPlan) (*ForegroundOrchestrator, *abortedStreamProvider) {
	t.Helper()
	api := provider.Api(fmt.Sprintf("test-aborted-stream-%d", abortedStreamAPINonce.Add(1)))
	cp := &abortedStreamProvider{
		api:     api,
		onCall:  onCall,
		lastUsr: make(map[int]string),
	}
	provider.RegisterApiProvider(cp)
	mdl := provider.Model{
		ID: "aborted-stream-model", Name: "aborted-stream-model", Api: api,
		Provider: provider.ProviderCustom, InputTypes: []string{"text"},
		BaseURL: "http://localhost:9999/v1/chat/completions",
	}
	pool := NewAgentPool(mdl, provider.StreamOptions{}, nil)
	return NewForegroundOrchestrator(pool), cp
}

// drainOrchEvents collects currently queued orchestrator messages without blocking.
func drainOrchEvents(o *ForegroundOrchestrator) []OrchestratorMessage {
	var out []OrchestratorMessage
	for {
		select {
		case m := <-o.Events():
			out = append(out, m)
		default:
			return out
		}
	}
}

func countStreamEnd(msgs []OrchestratorMessage, from string) int {
	n := 0
	for _, m := range msgs {
		if m.To == "stream_end" && m.From == from {
			n++
		}
	}
	return n
}

// TestRunPipelineAbortedStageOutputDoesNotLeakIntoNextRun reproduces a workflow
// whose lead stage streams partial text ("SLOW_STA") and is cancelled via Esc
// (context cancel before EventEnd), then a fresh run on the same cached pool
// agents completes. The aborted run's partial bytes must neither leak into the
// next run's recorded lead output nor its critic's "Previous stage output", and
// the aborted stage's open stream must be closed for UI consumers.
func TestRunPipelineAbortedStageOutputDoesNotLeakIntoNextRun(t *testing.T) {
	pipe := &Pipeline{
		ID: "abort-leak-pipe",
		Stages: []PipelineStage{
			{ID: "stage-alpha", Name: "stage-alpha", Agent: "stage-alpha", Prompt: "AlphaPrompt: {{.UserInput}}"},
			{ID: "stage-beta", Name: "stage-beta", Agent: "stage-beta", Prompt: "BetaPrompt: {{.UserInput}}"},
		},
	}

	orch, cp := newAbortedStreamOrchestrator(t, func(n int, userText string) abortedStreamPlan {
		if strings.Contains(userText, "AlphaPrompt:") && n == 1 {
			return abortedStreamPlan{chunks: []string{"SLOW", "_STA"}, holdCancel: true}
		}
		if strings.Contains(userText, "AlphaPrompt:") {
			return abortedStreamPlan{reply: "FRESH_LEAD_OUTPUT"}
		}
		return abortedStreamPlan{reply: "FRESH_CRITIC_OUTPUT"}
	})

	runCancelledStageOnce(t, orch, pipe, "stage-alpha")

	// Second run reuses cached pool agents for stage-alpha and stage-beta.
	drainOrchEvents(orch)
	if err := orch.RunPipeline(context.Background(), pipe, "second task"); err != nil {
		t.Fatalf("second pipeline run failed: %v", err)
	}

	if got := orch.CollectLastMessage("stage-alpha"); got != "FRESH_LEAD_OUTPUT" {
		t.Errorf("lead output after rerun = %q, want %q (stale partial buffer leaked)", got, "FRESH_LEAD_OUTPUT")
	}

	criticUser := cp.lastUserForCall(cp.totalCalls())
	if !strings.Contains(criticUser, "FRESH_LEAD_OUTPUT") {
		t.Errorf("critic did not receive fresh lead output: %q", criticUser)
	}
	if strings.Contains(criticUser, "SLOW_STA") {
		t.Errorf("cancelled run partial output leaked into critic input: %q", criticUser)
	}
}

func (p *abortedStreamProvider) totalCalls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

// runCancelledStageOnce runs pipe until two stream chunks reach observers,
// cancels its context, and asserts abort error and stream_end cleanup events.
func runCancelledStageOnce(t *testing.T, orch *ForegroundOrchestrator, pipe *Pipeline, role string) {
	t.Helper()
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	cancelDone := make(chan struct{})
	go func() {
		defer close(cancelDone)
		waitNStreamChunks(orch.Events(), 2)
		time.Sleep(10 * time.Millisecond)
		cancel1()
	}()

	err1 := orch.RunPipeline(ctx1, pipe, "first task")
	cancel1()
	<-cancelDone
	if err1 == nil {
		t.Fatalf("expected first pipeline run to fail from cancellation")
	}
	time.Sleep(5 * time.Millisecond)
	if countStreamEnd(drainOrchEvents(orch), role) == 0 {
		t.Errorf("aborted stage emitted no stream_end cleanup for UI consumers")
	}
}

func waitNStreamChunks(ch <-chan OrchestratorMessage, n int) {
	seen := 0
	deadline := time.After(2 * time.Second)
	for seen < n {
		select {
		case ev := <-ch:
			if ev.To == "stream_chunk" {
				seen++
			}
		case <-deadline:
			return
		}
	}
}

// TestCompanionAbortedRunOutputDoesNotClearBuffers verifies that an aborted
// companion review does not leave partial text in lastOutputs for the next
// review cycle to read.
func TestCompanionAbortedRunOutputDoesNotClearBuffers(t *testing.T) {
	orch, _ := newAbortedStreamOrchestrator(t, func(n int, userText string) abortedStreamPlan {
		if n == 1 {
			return abortedStreamPlan{chunks: []string{"PARTIAL_", "REV"}, holdCancel: true}
		}
		return abortedStreamPlan{reply: "CLEAN_COMPANION_REVIEW"}
	})
	orch.SetMode(WorkflowCompanionMinor)

	ctx1, cancel1 := context.WithCancel(context.Background())
	go func() {
		// Wait until first companion stream started producing partial text.
		deadline := time.After(2 * time.Second)
		for {
			select {
			case ev := <-orch.Events():
				if ev.From == gorole.Companion && ev.To == "stream_chunk" {
					time.Sleep(10 * time.Millisecond)
					cancel1()
					return
				}
			case <-deadline:
				cancel1()
				return
			}
		}
	}()

	err1 := orch.AfterMainTurn(ctx1, "main answer one")
	cancel1()
	if err1 == nil {
		t.Fatalf("expected first companion run to be cancelled")
	}

	// Second run completes cleanly; sendCompanionMessageToMain fails only due
	// to no agent bus in this unit harness, after recording lastOutputs.
	_ = orch.AfterMainTurn(context.Background(), "main answer two")
	if got := orch.CollectLastMessage(gorole.Companion); got != "CLEAN_COMPANION_REVIEW" {
		t.Errorf("companion review after aborted run = %q, want %q", got, "CLEAN_COMPANION_REVIEW")
	}
}
