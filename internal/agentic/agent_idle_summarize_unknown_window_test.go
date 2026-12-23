// SPDX-License-Identifier: GPL-3.0-or-later

package agentic

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider"
)

// TestRunIdleSummarize_ZeroTriggerWorksWithUnknownContextWindow pins the guard
// fix: TriggerPercent == 0 means "any non-empty history" and must not be gated
// on effectiveMaxTokens() > 0, whereas positive thresholds still skip cleanly
// when the context window is unknown (no divide-by-zero or panic).
func TestRunIdleSummarize_ZeroTriggerWorksWithUnknownContextWindow(t *testing.T) {
	t.Run("trigger 0 summarizes with unknown window", func(t *testing.T) {
		p := &provenanceSummarizeProvider{
			api:   provider.Api(fmt.Sprintf("idle-unknown-zero-%d", testProviderCounter.Add(1))),
			reply: "compact summary",
		}
		agent := newProvenanceAgent(p, provenanceHistory())
		agent.contextWindow.Store(0)
		agent.mu.Lock()
		agent.cfg.Model.ContextWindow = 0
		agent.cfg.ContextCompression.MaxTokens = 0
		agent.cfg.ContextCompression.IdleSummarize = IdleSummarizeConfig{TriggerPercent: 0, Delay: time.Minute}
		agent.mu.Unlock()

		if mw := agent.effectiveMaxTokens(); mw != 0 {
			t.Fatalf("setup: expected unknown maxTokens 0, got %d", mw)
		}
		if err := agent.runIdleSummarize(context.Background()); err != nil {
			t.Fatalf("runIdleSummarize returned error: %v", err)
		}
		if p.callCount() != 1 {
			t.Fatalf("summarize calls = %d, want 1 (zero-trigger idle summarize skipped on unknown window)", p.callCount())
		}
	})

	t.Run("positive trigger with unknown window skips safely", func(t *testing.T) {
		p := &provenanceSummarizeProvider{
			api:   provider.Api(fmt.Sprintf("idle-unknown-pos-%d", testProviderCounter.Add(1))),
			reply: "should not run",
		}
		agent := newProvenanceAgent(p, provenanceHistory())
		agent.contextWindow.Store(0)
		agent.mu.Lock()
		agent.cfg.Model.ContextWindow = 0
		agent.cfg.ContextCompression.MaxTokens = 0
		agent.cfg.ContextCompression.IdleSummarize = IdleSummarizeConfig{TriggerPercent: 10, Delay: time.Minute}
		agent.mu.Unlock()

		if err := agent.runIdleSummarize(context.Background()); err != nil {
			t.Fatalf("runIdleSummarize returned error: %v", err)
		}
		if p.callCount() != 0 {
			t.Fatalf("positive trigger with unknown window must skip, got %d calls", p.callCount())
		}
	})
}
