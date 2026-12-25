// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package agentic

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/agentic/provider/protocol"
)

func newReasoningEffortWireTestAgent() *Agent {
	return NewAgent(Config{
		Model: provider.Model{
			ID:            "reasoning-wire-test",
			Api:           provider.ApiOpenAICompletions,
			Provider:      "custom",
			BaseURL:       "https://custom.example.com/v1",
			Reasoning:     true,
			ContextWindow: 128000,
		},
		StreamOptions: provider.StreamOptions{
			APIKey:    "test-key",
			MaxTokens: 64,
			Reasoning: provider.ThinkingHigh,
		},
		SystemPrompt: "You are a test assistant.",
	})
}

func buildReasoningEffortWireBody(t *testing.T, a *Agent) map[string]any {
	t.Helper()
	model, opts, pCtx := a.prepareTurn(context.Background())
	body, err := protocol.ForAPI(model.Api).BuildRequest(model, pCtx, opts, provider.ResolveProfile(model))
	if err != nil {
		t.Fatalf("BuildRequest failed: %v", err)
	}
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("unmarshal request body: %v", err)
	}
	return req
}

func TestSetReasoningEffortUpdatesNextTurnWireReasoningEffort(t *testing.T) {
	a := newReasoningEffortWireTestAgent()

	initial := buildReasoningEffortWireBody(t, a)
	if got := initial["reasoning_effort"]; got != "high" {
		t.Fatalf("sanity: initial wire reasoning_effort = %v, want high", got)
	}

	a.SetReasoningEffort(ReasoningEffortMedium)

	if got := a.ReasoningEffort(); got != ReasoningEffortMedium {
		t.Errorf("ReasoningEffort() = %q, want %q", got, ReasoningEffortMedium)
	}
	if got := a.StreamOptions().Reasoning; got != provider.ThinkingMedium {
		t.Errorf("StreamOptions().Reasoning = %q, want %q", got, provider.ThinkingMedium)
	}
	req := buildReasoningEffortWireBody(t, a)
	if got := req["reasoning_effort"]; got != "medium" {
		t.Errorf("wire reasoning_effort after SetReasoningEffort(medium) = %v, want medium (full body: %v)", got, req)
	}
}

func TestSetReasoningEffortOffOmitsWireReasoningEffort(t *testing.T) {
	a := newReasoningEffortWireTestAgent()
	a.SetReasoningEffort(ReasoningEffortOff)

	if got := a.StreamOptions().Reasoning; got != provider.ThinkingOff {
		t.Errorf("StreamOptions().Reasoning = %q, want %q", got, provider.ThinkingOff)
	}
	req := buildReasoningEffortWireBody(t, a)
	if got, ok := req["reasoning_effort"]; ok {
		t.Errorf("wire reasoning_effort after SetReasoningEffort(off) = %v, want omitted", got)
	}
}

func TestSetStreamOptionsKeepsReasoningEffortConsistent(t *testing.T) {
	a := newReasoningEffortWireTestAgent()
	a.SetReasoningEffort(ReasoningEffortLow)

	// Model switch supplies fresh StreamOptions built for the new model.
	switched := a.StreamOptions()
	switched.Reasoning = provider.ThinkingHigh
	a.SetStreamOptions(switched)

	if got := a.ReasoningEffort(); got != ReasoningEffortHigh {
		t.Errorf("ReasoningEffort() after SetStreamOptions(high) = %q, want high", got)
	}
	if got := buildReasoningEffortWireBody(t, a)["reasoning_effort"]; got != "high" {
		t.Errorf("wire reasoning_effort after SetStreamOptions(high) = %v, want high", got)
	}

	// Partial option updates without Reasoning must not wipe the session level.
	partial := a.StreamOptions()
	partial.Reasoning = ""
	partial.MaxTokens = 128
	a.SetStreamOptions(partial)

	if got := a.ReasoningEffort(); got != ReasoningEffortHigh {
		t.Errorf("ReasoningEffort() after partial SetStreamOptions = %q, want high", got)
	}
	if got := buildReasoningEffortWireBody(t, a)["reasoning_effort"]; got != "high" {
		t.Errorf("wire reasoning_effort after partial SetStreamOptions = %v, want high", got)
	}
}
