// SPDX-License-Identifier: GPL-3.0-or-later

package agentic

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/agentic/provider/hooks"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// sessionCapturingProvider records StreamOptions.SessionID per stream open.
type sessionCapturingProvider struct {
	api                provider.Api
	mu                 sync.Mutex
	sessions           []string
	lastOpenCodeHeader string
}

func (p *sessionCapturingProvider) API() provider.Api { return p.api }

func (p *sessionCapturingProvider) Stream(_ provider.Model, _ provider.Context, opts provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	p.mu.Lock()
	p.sessions = append(p.sessions, opts.SessionID)
	lastHeaders := hooks.RequestContext{
		Model:   provider.Model{Provider: provider.ProviderOpenCodeGo, Api: p.api},
		Options: opts,
		Headers: map[string]string{"Authorization": "Bearer sk-test"},
	}
	h := &hooks.AuthHook{}
	if err := h.Init(provider.VariantProfile{Auth: schema.AuthConfig{Header: "Authorization", Prefix: "Bearer "}}); err == nil {
		_ = h.ApplyRequest(&lastHeaders)
		p.lastOpenCodeHeader = lastHeaders.Headers["x-opencode-session"]
	}
	p.mu.Unlock()
	stream := provider.NewAssistantMessageEventStream(4)
	go func() { stream.End(&provider.AssistantMessage{}) }()
	return stream, nil
}

func (p *sessionCapturingProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, ctx, provider.StreamOptions{SessionID: opts.SessionID})
}

func (p *sessionCapturingProvider) recordedSessions() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.sessions...)
}

// TestAgentStreamStampsSessionIDFallback pins the OpenCode gateway fix: agents
// whose caller did not set StreamOptions.SessionID (orchestrator sub-agents,
// ephemeral pool agents) must still send a non-empty x-opencode-session header.
// Every distinct agent context gets its OWN session id (Hard Rule 7), the id
// stays stable across append-only turns, and rotates on non-append rewrites.
func TestAgentStreamStampsSessionIDFallback(t *testing.T) {
	p := newSessionCapturingProvider()
	model := provider.Model{ID: "m", Api: p.API(), Provider: provider.ProviderCustom}

	a1 := NewAgent(Config{Model: model, SystemPrompt: "sys", Logger: NewLogger(Error)})
	a2 := NewAgent(Config{Model: model, SystemPrompt: "sys", Logger: NewLogger(Error)})

	for _, a := range []*Agent{a1, a2} {
		mustStreamAndDrain(t, a, model, "stream", provider.StreamOptions{})
	}
	assertOpenCodeHeaderStamped(t, p, a2, model)
	assertTwoDistinctNonEmptySessions(t, p)

	// Append-only turn on a1: same SessionID.
	mustStreamAndDrain(t, a1, model, "append stream", provider.StreamOptions{})

	// Non-append rewrite on a1: generation bumps, SessionID must rotate.
	a1.SetHistory([]Message{{Role: User, Content: "replacement context"}})
	mustStreamAndDrain(t, a1, model, "post-rewrite stream", provider.StreamOptions{})
	assertRewriteRotation(t, p)

	// Explicit SessionID is never overwritten.
	mustStreamAndDrain(t, a1, model, "explicit stream", provider.StreamOptions{SessionID: "explicit-session"})
	assertExplicitSessionIDPreserved(t, p)
}

func newSessionCapturingProvider() *sessionCapturingProvider {
	p := &sessionCapturingProvider{api: provider.Api(fmt.Sprintf("test-session-fallback-%d", time.Now().UnixNano()))}
	provider.RegisterApiProvider(p)
	return p
}

func mustStreamAndDrain(t *testing.T, a *Agent, model provider.Model, label string, opts provider.StreamOptions) {
	t.Helper()
	s, err := a.stream(model, provider.Context{}, opts)
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	_ = s.Result()
}

func assertOpenCodeHeaderStamped(t *testing.T, p *sessionCapturingProvider, a *Agent, model provider.Model) {
	t.Helper()
	want := a.cacheSeqID(model)
	if p.lastOpenCodeHeader == "" || p.lastOpenCodeHeader != want {
		t.Fatalf("OpenCode x-opencode-session header = %q, want stamped SessionID %q", p.lastOpenCodeHeader, want)
	}
}

func assertTwoDistinctNonEmptySessions(t *testing.T, p *sessionCapturingProvider) {
	t.Helper()
	got := p.recordedSessions()
	if len(got) != 2 || got[0] == "" || got[1] == "" {
		t.Fatalf("expected two non-empty SessionIDs, got %v", got)
	}
	if got[0] == got[1] {
		t.Fatalf("two distinct agents shared SessionID %q (Rule 7 violation)", got[0])
	}
}

func assertRewriteRotation(t *testing.T, p *sessionCapturingProvider) {
	t.Helper()
	got := p.recordedSessions()
	if got[2] != got[0] {
		t.Fatalf("append-only turn changed SessionID: %q -> %q", got[0], got[2])
	}
	if got[3] == got[2] {
		t.Fatalf("generation bump did not rotate SessionID %q", got[3])
	}
}

func assertExplicitSessionIDPreserved(t *testing.T, p *sessionCapturingProvider) {
	t.Helper()
	got := p.recordedSessions()
	if got[4] != "explicit-session" {
		t.Fatalf("explicit SessionID overwritten: got %q", got[4])
	}
}

// TestRemoteCompactOptions_SessionIDFallback verifies the remote compaction
// request carries the same fallback SessionID policy as a.stream.
func TestRemoteCompactOptions_SessionIDFallback(t *testing.T) {
	model := provider.Model{ID: "m", Provider: provider.ProviderCustom}
	a := NewAgent(Config{Model: model, Logger: NewLogger(Error)})
	opts := a.remoteCompactOptions()
	if opts.SessionID == "" {
		t.Fatal("remoteCompactOptions left SessionID empty for agent without explicit SessionID")
	}
	want := a.cacheSeqID(model)
	if opts.SessionID != want {
		t.Fatalf("remoteCompactOptions SessionID = %q, want cache sequence id %q", opts.SessionID, want)
	}

	a2 := NewAgent(Config{Model: model, Logger: NewLogger(Error), StreamOptions: provider.StreamOptions{SessionID: "keep-me"}})
	if got := a2.remoteCompactOptions().SessionID; got != "keep-me" {
		t.Fatalf("remoteCompactOptions overwrote explicit SessionID: got %q", got)
	}
}
