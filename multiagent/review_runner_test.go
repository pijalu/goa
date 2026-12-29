// SPDX-License-Identifier: GPL-3.0-or-later

package multiagent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider"
)

const roleReviewMockAPI provider.Api = "role-review-runner-mock-api"

var (
	roleReviewMockMu sync.Mutex
	roleReviewMockFn func(ctx context.Context, model provider.Model, msgs []provider.Message) string
)

type roleReviewMockProvider struct{}

func (roleReviewMockProvider) API() provider.Api { return roleReviewMockAPI }

func (roleReviewMockProvider) Stream(m provider.Model, c provider.Context, _ provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	out := provider.NewAssistantMessageEventStream(64)
	go func() {
		roleReviewMockMu.Lock()
		fn := roleReviewMockFn
		roleReviewMockMu.Unlock()
		text := "ok\nVERDICT: APPROVE"
		if fn != nil {
			text = fn(c.GoContext(), m, c.Messages)
		}
		out.Push(provider.AssistantMessageEvent{Type: provider.EventTextStart, ContentIndex: 0})
		out.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: text})
		out.Push(provider.AssistantMessageEvent{Type: provider.EventTextEnd, ContentIndex: 0})
		out.End(&provider.AssistantMessage{
			Content: []provider.ContentBlock{{Type: provider.ContentBlockText, Text: text}},
		})
	}()
	return out, nil
}

func (roleReviewMockProvider) StreamSimple(m provider.Model, c provider.Context, o provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return roleReviewMockProvider{}.Stream(m, c, provider.BuildSimpleOptions(m, o))
}

func init() {
	provider.RegisterApiProvider(roleReviewMockProvider{})
}

func setRoleReviewMock(fn func(context.Context, provider.Model, []provider.Message) string) {
	roleReviewMockMu.Lock()
	roleReviewMockFn = fn
	roleReviewMockMu.Unlock()
}

func lastUserPromptText(msgs []provider.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == provider.RoleUser {
			var sb strings.Builder
			for _, b := range msgs[i].Content {
				sb.WriteString(b.Text)
			}
			return sb.String()
		}
	}
	return ""
}

func TestRunRoleReviewRunsNamedPoolRoleWithQuorumPromptAndLock(t *testing.T) {
	setRoleReviewMock(func(_ context.Context, m provider.Model, msgs []provider.Message) string {
		if m.ID != "sec-model" {
			t.Errorf("model called = %s, want sec-model", m.ID)
		}
		if got := lastUserPromptText(msgs); !strings.Contains(got, "review the auth patch") || !strings.Contains(got, "VERDICT: APPROVE") {
			t.Errorf("reviewer prompt missing content or verdict instruction: %q", got)
		}
		return "Auth bypass in token check\nVERDICT: REQUEST_CHANGES"
	})
	defer setRoleReviewMock(nil)

	pool := NewAgentPool(testModel("default"), provider.StreamOptions{}, nil)
	pool.ModelFactory = func(modelName string) (provider.Model, error) {
		m := testModel(modelName)
		m.Api = roleReviewMockAPI
		return m, nil
	}
	pool.SetConfig("sec-reviewer", AgentConfig{ModelName: "sec-model", ProviderID: "custom"})
	// Non-companion role model resolution must work without ProviderModelFactory;
	// clear ProviderID so ModelFactory path is exercised deterministically.
	pool.SetConfig("sec-reviewer", AgentConfig{ModelName: "sec-model"})
	orch := NewForegroundOrchestrator(pool)

	// RequestReviewTool stays disabled: internal primitive must not depend on it.
	rrTool := &RequestReviewTool{Pool: pool, Enabled: false}
	_ = rrTool

	release := pool.LockRoleRun("sec-reviewer")
	type res struct {
		text string
		err  error
	}
	done := make(chan res, 1)
	go func() {
		txt, err := RunRoleReview(context.Background(), pool, orch, "sec-reviewer", "review the auth patch")
		done <- res{txt, err}
	}()

	select {
	case <-done:
		release()
		t.Fatal("RunRoleReview ran without acquiring role run lock")
	case <-time.After(30 * time.Millisecond):
	}
	release()

	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("RunRoleReview err: %v", r.err)
		}
		if !strings.Contains(r.text, "Auth bypass in token check") {
			t.Fatalf("RunRoleReview text = %q", r.text)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RunRoleReview timed out after lock release")
	}

	if _, err := RunRoleReview(context.Background(), nil, orch, "sec-reviewer", "x"); err == nil {
		t.Fatal("RunRoleReview with nil pool should error")
	}
}
