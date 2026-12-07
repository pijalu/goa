// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
)

// noticeProbeTool is a minimal tool for SetTools diff tests.
type noticeProbeTool struct {
	agentic.BaseTool
	name string
}

func (t *noticeProbeTool) Schema() agentic.ToolSchema {
	return agentic.ToolSchema{Name: t.name, Description: "probe", Schema: map[string]interface{}{"type": "object"}}
}

func (t *noticeProbeTool) Execute(input string) (string, error) { return "ok", nil }

// noticeTestProvider satisfies the provider registry the same way
// busyBlockingProvider does, but never streams (SetTools must not need it).
type noticeTestProvider struct{ api provider.Api }

func (p *noticeTestProvider) API() provider.Api { return p.api }

func (p *noticeTestProvider) Stream(model provider.Model, ctx provider.Context, opts provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	result := provider.NewAssistantMessageEventStream(8)
	result.End(&provider.AssistantMessage{
		Content:    []provider.ContentBlock{{Type: provider.ContentBlockText, Text: "done"}},
		StopReason: provider.StopReasonEndTurn,
	})
	return result, nil
}

func (p *noticeTestProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, ctx, provider.StreamOptions{})
}

// startNoticeSession opens a session seeded with tools alpha and beta.
func startNoticeSession(t *testing.T) *AgentManager {
	t.Helper()
	p := &noticeTestProvider{api: provider.Api("test-toolnotice-" + time.Now().Format("150405.000000000"))}
	provider.RegisterApiProvider(p)
	cfg := &config.Config{}
	am := NewAgentManager(cfg, nil, nil, nil, nil, "")
	mdl := provider.Model{ID: "test-model", Name: "test-model", Api: p.api, Provider: provider.ProviderCustom}
	base := []agentic.Tool{&noticeProbeTool{name: "alpha"}, &noticeProbeTool{name: "beta"}}
	if _, err := am.StartSession(mdl, provider.StreamOptions{}, "sys", base, cfg); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	return am
}

// collectNotices drains user-role messages carrying MetaToolsetNotice.
func collectNotices(agent *agentic.Agent) []string {
	var notices []string
	for _, msg := range agent.GetHistory() {
		if msg.Role == agentic.User && msg.Metadata[agentic.MetaToolsetNotice] == "true" {
			notices = append(notices, msg.Content)
		}
	}
	return notices
}

// Toggling tools emits exactly ONE batched user-role notice listing the
// enabled/disabled names (bugs.md 2026-08-26).
func TestAgentManager_SetTools_EmitsBatchedNotice(t *testing.T) {
	am := startNoticeSession(t)
	next := []agentic.Tool{
		&noticeProbeTool{name: "beta"},  // kept
		&noticeProbeTool{name: "gamma"}, // added
		&noticeProbeTool{name: "delta"}, // added
	}
	if err := am.SetTools(next); err != nil {
		t.Fatalf("SetTools: %v", err)
	}

	notices := collectNotices(am.CurrentAgent())
	if len(notices) != 1 {
		t.Fatalf("got %d notices, want exactly 1: %v", len(notices), notices)
	}
	n := notices[0]
	if !strings.Contains(n, "[goa-tools]") {
		t.Errorf("notice missing [goa-tools] marker: %q", n)
	}
	for _, want := range []string{"Enabled:", "delta, gamma", "Disabled: alpha"} {
		if !strings.Contains(n, want) {
			t.Errorf("notice missing %q:\n%s", want, n)
		}
	}
}

// Disabling a tool is announced too — previously only enable notified.
func TestAgentManager_SetTools_NoticesDisable(t *testing.T) {
	am := startNoticeSession(t)
	if err := am.SetTools([]agentic.Tool{&noticeProbeTool{name: "beta"}}); err != nil {
		t.Fatalf("SetTools: %v", err)
	}
	n := collectNotices(am.CurrentAgent())
	if len(n) != 1 || !strings.Contains(n[0], "Disabled: alpha") {
		t.Fatalf("want one notice disabling alpha, got %v", n)
	}
}

// A SetTools call with an identical set is silent: no notice spam.
func TestAgentManager_SetTools_NoChangeNoNotice(t *testing.T) {
	am := startNoticeSession(t)
	same := []agentic.Tool{&noticeProbeTool{name: "alpha"}, &noticeProbeTool{name: "beta"}}
	if err := am.SetTools(same); err != nil {
		t.Fatalf("SetTools: %v", err)
	}
	if n := collectNotices(am.CurrentAgent()); len(n) != 0 {
		t.Errorf("identical toolset produced notices: %v", n)
	}
}

// gatingProbeTool blocks inside Execute until released so the test can toggle
// the toolset strictly inside the open tool round.
type gatingProbeTool struct {
	agentic.BaseTool
	name    string
	started chan struct{}
	release chan struct{}
}

func (t *gatingProbeTool) Schema() agentic.ToolSchema {
	return agentic.ToolSchema{Name: t.name, Description: "gate", Schema: map[string]interface{}{"type": "object"}}
}

func (t *gatingProbeTool) Execute(input string) (string, error) {
	close(t.started)
	<-t.release
	return "gated", nil
}

// toolCallProvider streams one bash tool call on its first request and a
// text answer afterwards.
type toolCallProvider struct {
	api      provider.Api
	toolName string
	mu       sync.Mutex
	attempts int
}

func (p *toolCallProvider) API() provider.Api { return p.api }

func (p *toolCallProvider) Stream(model provider.Model, ctx provider.Context, opts provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	p.mu.Lock()
	p.attempts++
	attempt := p.attempts
	p.mu.Unlock()
	result := provider.NewAssistantMessageEventStream(64)
	go func() {
		if attempt == 1 {
			result.Push(provider.AssistantMessageEvent{
				Type:         provider.EventToolCallEnd,
				ContentIndex: 0,
				ToolCall: &provider.ContentBlock{
					Type:          provider.ContentBlockToolCall,
					ToolCallID:    "call_toggle",
					ToolName:      p.toolName,
					ToolArguments: `{}`,
				},
			})
		} else {
			result.Push(provider.AssistantMessageEvent{Type: provider.EventTextStart, ContentIndex: 0})
			result.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: "done."})
			result.Push(provider.AssistantMessageEvent{Type: provider.EventTextEnd, ContentIndex: 0})
		}
		result.End(&provider.AssistantMessage{
			Content:    []provider.ContentBlock{{Type: provider.ContentBlockText, Text: "done"}},
			StopReason: provider.StopReasonEndTurn,
		})
	}()
	return result, nil
}

func (p *toolCallProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, ctx, provider.StreamOptions{})
}

// Regression test for goa-export-20261207-142848: toggling tools in /config
// while a tool call is executing must not wedge the toolset notice between
// the assistant tool_calls message and its tool result (strict providers
// reject that shape with HTTP 400 and every later turn resends it). The
// notice lands right after the result instead.
func TestAgentManager_SetTools_DuringToolRound_NoticeFollowsResult(t *testing.T) {
	gate := &gatingProbeTool{name: "alpha", started: make(chan struct{}), release: make(chan struct{})}
	p := &toolCallProvider{api: provider.Api("test-toolnotice-round-" + time.Now().Format("150405.000000000")), toolName: "alpha"}
	provider.RegisterApiProvider(p)
	cfg := &config.Config{}
	am := NewAgentManager(cfg, nil, nil, nil, nil, "")
	mdl := provider.Model{ID: "test-model", Name: "test-model", Api: p.api, Provider: provider.ProviderCustom}
	if _, err := am.StartSession(mdl, provider.StreamOptions{}, "sys", []agentic.Tool{gate}, cfg); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	agent := am.CurrentAgent()

	errCh := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		errCh <- agent.Run(ctx, "do the work")
	}()

	<-gate.started
	if err := am.SetTools([]agentic.Tool{gate, &noticeProbeTool{name: "beta"}}); err != nil {
		t.Fatalf("SetTools: %v", err)
	}
	// The toggle is invisible to history while the round is open.
	h := agent.GetHistory()
	if tail := h[len(h)-1]; tail.Role != agentic.Assistant || len(tail.ToolCalls) == 0 {
		t.Errorf("history tail during open tool round = role %s, want the assistant tool_calls message", tail.Role)
	}
	close(gate.release)

	if err := <-errCh; err != nil {
		t.Fatalf("Run: %v", err)
	}
	var roles []agentic.Role
	for _, m := range agent.GetHistory() {
		roles = append(roles, m.Role)
	}
	want := []agentic.Role{agentic.Assistant, agentic.ToolRole, agentic.User, agentic.Assistant}
	if len(roles) < len(want) {
		t.Fatalf("history roles %v too short", roles)
	}
	got := roles[len(roles)-len(want):]
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("history tail roles = %v, want suffix %v (toolset notice wedged between call and result)", roles, want)
		}
	}
	if n := collectNotices(agent); len(n) != 1 || !strings.Contains(n[0], "Enabled: beta") {
		t.Errorf("want one notice enabling beta after the result, got %v", n)
	}
}
