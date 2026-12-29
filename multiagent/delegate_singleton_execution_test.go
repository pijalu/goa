// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package multiagent

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	gorole "github.com/pijalu/goa/internal/role"
)

const echoDelegateMockAPI provider.Api = "test-echo-delegate-singleton-api"

type echoDelegateMockProvider struct {
	mu       sync.Mutex
	gateTask string
	started  chan struct{}
	release  chan struct{}
}

var echoDelegateMock = &echoDelegateMockProvider{}

func init() {
	provider.RegisterApiProvider(echoDelegateMock)
}

func (m *echoDelegateMockProvider) API() provider.Api { return echoDelegateMockAPI }

func (m *echoDelegateMockProvider) armGate(gateTask string) (started <-chan struct{}, release chan<- struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	startedCh := make(chan struct{})
	releaseCh := make(chan struct{})
	m.gateTask = gateTask
	m.started = startedCh
	m.release = releaseCh
	return startedCh, releaseCh
}

func lastUserMessageText(ctx provider.Context) string {
	for i := len(ctx.Messages) - 1; i >= 0; i-- {
		msg := ctx.Messages[i]
		if msg.Role != provider.RoleUser {
			continue
		}
		var b strings.Builder
		for _, blk := range msg.Content {
			if blk.Type == provider.ContentBlockText {
				b.WriteString(blk.Text)
			}
		}
		return b.String()
	}
	return ""
}

func (m *echoDelegateMockProvider) Stream(_ provider.Model, ctx provider.Context, _ provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	text := lastUserMessageText(ctx)
	m.mu.Lock()
	gate := m.gateTask == text && m.release != nil
	startedCh := m.started
	releaseCh := m.release
	if gate {
		m.gateTask = "" // only gate the first matching request
	}
	m.mu.Unlock()
	if gate {
		close(startedCh)
		<-releaseCh
	}
	reply := "answer:" + text
	result := provider.NewAssistantMessageEventStream(64)
	go func() {
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextStart, ContentIndex: 0})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: reply})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextEnd, ContentIndex: 0})
		result.End(&provider.AssistantMessage{
			Content: []provider.ContentBlock{{Type: provider.ContentBlockText, Text: reply}},
		})
	}()
	return result, nil
}

func (m *echoDelegateMockProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return m.Stream(model, ctx, provider.BuildSimpleOptions(model, opts))
}

func newEchoDelegatePool() *AgentPool {
	mdl := testModel("echo-delegate")
	mdl.Api = echoDelegateMockAPI
	pool := NewAgentPool(mdl, provider.StreamOptions{}, nil)
	return pool
}

type delegateCallResult struct {
	out string
	err error
}

func executeDelegateAsync(dt *DelegateTool, payload string) <-chan delegateCallResult {
	ch := make(chan delegateCallResult, 1)
	go func() {
		out, err := dt.Execute(payload)
		ch <- delegateCallResult{out: out, err: err}
	}()
	return ch
}

func receiveDelegateResult(t *testing.T, what string, ch <-chan delegateCallResult) delegateCallResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		return delegateCallResult{}
	}
}

// Three independent delegated tasks that happen to produce the same short
// answer must not accumulate runaway-loop strikes against each other: each
// delegation is a fresh external instruction (like a new user turn).
func TestDelegateToSequentialTasksDoNotTripRunawayGuard(t *testing.T) {
	pool := NewAgentPool(testModel("default"), provider.StreamOptions{}, nil)
	dt := &DelegateTool{Pool: pool, Enabled: true}
	for i, task := range []string{"inspect auth", "inspect storage", "inspect billing"} {
		out, err := dt.Execute(fmt.Sprintf(`{"agent":"coder","task":%q}`, task))
		if err != nil {
			t.Fatalf("delegation %d (%s) failed with runaway/latch error: %v", i+1, task, err)
		}
		if !strings.Contains(out, `"status":"completed"`) {
			t.Errorf("delegation %d returned unexpected ack %q", i+1, out)
		}
	}
}

func TestRequestReviewSequentialReviewsDoNotTripRunawayGuard(t *testing.T) {
	pool := NewAgentPool(testModel("default"), provider.StreamOptions{}, nil)
	bus := agentic.NewAgentBus()
	mainInbox, err := bus.Register(gorole.Main)
	if err != nil {
		t.Fatalf("register main inbox: %v", err)
	}
	pool.SetAgentBus(bus)
	rt := &RequestReviewTool{Pool: pool, Enabled: true}
	for i := 0; i < 3; i++ {
		out, err := rt.Execute(fmt.Sprintf(`{"content":"diff revision %d"}`, i+1))
		if err != nil {
			t.Fatalf("review %d failed: %v", i+1, err)
		}
		if !strings.Contains(out, `"status":"review_complete"`) {
			t.Errorf("review %d returned unexpected output %q", i+1, out)
		}
		select {
		case <-mainInbox:
		default:
		}
	}
}

func drainDelegateStreamEndsAndCompleted(orch *ForegroundOrchestrator) (map[string]string, map[string]bool) {
	ends := map[string]string{}
	completed := map[string]bool{}
	for {
		select {
		case m := <-orch.Events():
			if m.From == gorole.Coder && m.To == "stream_end" {
				ends[m.Content] = m.DelegationID
			}
			if m.Kind == "delegation_state" && m.Content == DelegationCompleted+"|" {
				completed[m.DelegationID] = true
			}
		default:
			return ends, completed
		}
	}
}

func pollEarlyDelegateResult(ch <-chan delegateCallResult, yields int) *delegateCallResult {
	for i := 0; i < yields; i++ {
		select {
		case r := <-ch:
			return &r
		default:
			runtime.Gosched()
		}
	}
	return nil
}

func assertConcurrentDelegateAttribution(t *testing.T, res1, res2 delegateCallResult, orch *ForegroundOrchestrator) {
	t.Helper()
	if res1.err != nil || res2.err != nil {
		t.Fatalf("concurrent delegates returned errors: first=%v second=%v", res1.err, res2.err)
	}
	id1 := ackID(t, res1.out)
	id2 := ackID(t, res2.out)
	if id1 == "" || id2 == "" || id1 == id2 {
		t.Fatalf("delegation ids not distinct: %q vs %q", id1, id2)
	}
	ends, completed := drainDelegateStreamEndsAndCompleted(orch)
	if got, ok := ends["answer:first task"]; !ok || got != id1 {
		t.Errorf("stream_end for first task DelegationID = %q (present=%v), want own id %q (all ends=%v)", got, ok, id1, ends)
	}
	if got, ok := ends["answer:second task"]; !ok || got != id2 {
		t.Errorf("stream_end for second task DelegationID = %q (present=%v), want own id %q (all ends=%v)", got, ok, id2, ends)
	}
	if !completed[id1] || !completed[id2] {
		t.Errorf("completion lifecycle events missing: id1=%v id2=%v", completed[id1], completed[id2])
	}
}

// Concurrent same-role delegations on the singleton DelegateTool must each run
// to completion and attribute their streamed output and lifecycle to their own
// minted delegation id — never return early from another caller's turn queue.
func TestConcurrentDelegateToSameRoleKeepsRunsIsolatedAndAttributed(t *testing.T) {
	started, release := echoDelegateMock.armGate("first task")
	pool := newEchoDelegatePool()
	orch := NewForegroundOrchestrator(pool)
	pool.SetOrchestrator(orch)
	dt := &DelegateTool{Orchestrator: orch, Pool: pool, Enabled: true}

	// RoleNamesFunc runs inside isAllowedExecuteTarget, before per-role run lock
	// acquisition in fixed code and before GetOrCreate/Run in unfixed code.
	teamCalls := make(chan struct{}, 2)
	dt.SetRoleNamesFunc(func() []string {
		teamCalls <- struct{}{}
		return nil
	})

	ch1 := executeDelegateAsync(dt, `{"agent":"coder","task":"first task"}`)
	<-started
	ch2 := executeDelegateAsync(dt, `{"agent":"coder","task":"second task"}`)
	<-teamCalls // worker 1 already called RoleNamesFunc before first stream started
	<-teamCalls // worker 2 has now entered Execute and reached RoleNamesFunc

	early := pollEarlyDelegateResult(ch2, 5000)
	close(release)
	res1 := receiveDelegateResult(t, "first delegation", ch1)
	var res2 delegateCallResult
	if early != nil {
		res2 = *early
	} else {
		res2 = receiveDelegateResult(t, "second delegation", ch2)
	}
	assertConcurrentDelegateAttribution(t, res1, res2, orch)
}
