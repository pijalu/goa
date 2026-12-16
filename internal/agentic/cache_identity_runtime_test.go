package agentic

import (
	"context"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider"
)

func TestAgentCacheKeyRotatesOnClear(t *testing.T) {
	a := NewAgent(Config{Model: provider.Model{ID: "model", Provider: provider.ProviderOpenAI}})
	first := a.cacheKey(a.cfg.Model)
	a.Clear()
	if got := a.cacheKey(a.cfg.Model); got == first {
		t.Fatal("clear retained cache identity")
	}
}

func TestAgentCacheKeyKeepsAppendIdentityAndRotatesOnReplacement(t *testing.T) {
	a := NewAgent(Config{Model: provider.Model{ID: "model", Provider: provider.ProviderOpenAI}})
	first := a.cacheKey(a.cfg.Model)
	if first == "" {
		t.Fatal("cache key is empty")
	}
	a.history = append(a.history, Message{Role: User, Content: "append"})
	if got := a.cacheKey(a.cfg.Model); got != first {
		t.Fatal("ordinary append rotated cache identity")
	}
	a.SetHistory([]Message{{Role: User, Content: "replacement"}})
	if got := a.cacheKey(a.cfg.Model); got == first {
		t.Fatal("history replacement retained cache identity")
	}
}

func TestBuildProviderHistoryDoesNotMutateAgentHistory(t *testing.T) {
	a := NewAgent(Config{SystemPrompt: "system"})
	a.SetHistory([]Message{
		{Role: System, Content: "system"},
		{Role: System, Content: "runtime note"},
	})
	before := a.GetHistory()
	_ = a.buildProviderContext(context.Background())
	after := a.GetHistory()
	if len(before) != len(after) || before[1].Role != after[1].Role {
		t.Fatalf("provider projection mutated history: before=%#v after=%#v", before, after)
	}
}

func TestProviderContextSnapshotSurvivesLaterHistoryMutation(t *testing.T) {
	a := NewAgent(Config{Model: provider.Model{ID: "model"}})
	a.SetHistory([]Message{{Role: User, Content: "original"}})
	ctx := a.buildProviderContext(context.Background())
	a.SetHistory([]Message{{Role: User, Content: "replacement"}})
	if got := ctx.Messages[0].Content[0].Text; got != "original" {
		t.Fatalf("recorded provider context changed after replacement: %q", got)
	}
}

// TestAgentCacheKeyRotatesOnCeilingDrop covers the destructive hard-ceiling
// fallback: like every other drop-oldest compaction path it must rotate the
// cache identity, because the provider-cached prefix no longer matches the
// shortened history (Hard Rule 7).
func TestAgentCacheKeyRotatesOnCeilingDrop(t *testing.T) {
	a := NewAgent(Config{Model: provider.Model{ID: "model", Provider: provider.ProviderOpenAI}})
	a.SetHistory([]Message{
		{Role: System, Content: "system"},
		{Role: User, Content: strings.Repeat("old question ", 50)},
		{Role: Assistant, Content: strings.Repeat("old answer ", 50)},
		{Role: User, Content: "recent"},
	})
	before := a.cacheKey(a.cfg.Model)

	a.mu.Lock()
	tok := make([]int, len(a.history))
	total := 0
	for i := range a.history {
		tok[i] = messageTokenCount(&a.history[i])
		total += tok[i]
	}
	// Ceiling that only system + the recent tail fits: forces a front cut.
	ceiling := tok[0] + tok[3]
	a.dropOldestToCeilingLocked(a.history, tok, total, ceiling, ceiling)
	a.mu.Unlock()

	if got := len(a.GetHistory()); got != 2 {
		t.Fatalf("ceiling drop kept %d messages, want 2 (system + recent)", got)
	}
	if got := a.cacheKey(a.cfg.Model); got == before {
		t.Fatal("ceiling drop retained cache identity")
	}
}

// TestAgentCacheKeyIsolatedPerAgent is the orchestration cache-isolation
// guarantee: two agents (e.g. an orchestrator and a specialist, or two
// specialists of the same role/model) built with byte-identical prompts and
// histories must NOT share a cache identity — a shared id would make one
// agent's requests evict/miss the other's provider prefix. Within one agent
// the key is stable across ordinary appends (the hub orchestrator's turns).
func TestAgentCacheKeyIsolatedPerAgent(t *testing.T) {
	mdl := provider.Model{ID: "model", Provider: provider.ProviderOpenAI}
	cfg := Config{Model: mdl, SystemPrompt: "same system prompt"}
	history := []Message{{Role: User, Content: "same question"}, {Role: Assistant, Content: "same answer"}}

	a := NewAgent(cfg)
	b := NewAgent(cfg)
	a.SetHistory(history)
	b.SetHistory(history)

	ka, kb := a.CacheKey(), b.CacheKey()
	if ka == "" || kb == "" {
		t.Fatal("cache key empty")
	}
	if ka == kb {
		t.Fatalf("two agents with identical history share the cache key %q — cache pollution between agents", ka)
	}
	// Same agent, append-only turn: identity preserved (prefix reuse).
	before := a.CacheKey()
	a.history = append(a.history, Message{Role: User, Content: "next turn"})
	if got := a.CacheKey(); got != before {
		t.Fatalf("append-only turn rotated the cache identity: %q -> %q", before, got)
	}
}
