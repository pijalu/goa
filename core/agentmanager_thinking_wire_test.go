// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	agenticprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/event"
)

func TestSessionThinkingLevelUpdatesNextTurnStreamOptionsReasoning(t *testing.T) {
	cfg := &config.Config{}
	sessionState := NewSessionState(internal.ModeState{Major: internal.MajorCoder, Autonomy: internal.AutonomySolo})
	tuiEvents := event.MakeBus(16, 16, 16, 16)
	am := NewAgentManager(cfg, nil, nil, sessionState, tuiEvents, "")

	mdl := agenticprovider.Model{
		ID:            "test-model",
		Api:           agenticprovider.ApiOpenAICompletions,
		Provider:      "custom",
		BaseURL:       "https://custom.example.com/v1",
		InputTypes:    []string{"text"},
		Reasoning:     true,
		ContextWindow: 128000,
	}
	opts := agenticprovider.StreamOptions{MaxTokens: 256, Reasoning: agenticprovider.ThinkingHigh}
	if _, err := am.StartSession(mdl, opts, "You are a test assistant.", nil, cfg); err != nil {
		t.Fatalf("StartSession failed: %v", err)
	}

	if err := am.SetSessionThinkingLevel("medium"); err != nil {
		t.Fatalf("SetSessionThinkingLevel(medium): %v", err)
	}
	// Deferred semantics: before the next turn applies the pending level, the
	// active agent still streams with the previous level.
	if got := am.activeAgent.StreamOptions().Reasoning; got != agenticprovider.ThinkingHigh {
		t.Fatalf("before applyPendingThinkingLevel StreamOptions().Reasoning = %q, want high (deferred)", got)
	}

	am.applyPendingThinkingLevel()

	if got := am.activeAgent.ReasoningEffort(); got != agentic.ReasoningEffortMedium {
		t.Errorf("ReasoningEffort() after apply = %q, want medium", got)
	}
	if got := am.activeAgent.StreamOptions().Reasoning; got != agenticprovider.ThinkingMedium {
		t.Errorf("StreamOptions().Reasoning after SetSessionThinkingLevel(medium) + apply = %q, want medium", got)
	}

	if err := am.SetSessionThinkingLevel("off"); err != nil {
		t.Fatalf("SetSessionThinkingLevel(off): %v", err)
	}
	am.applyPendingThinkingLevel()

	if got := am.activeAgent.StreamOptions().Reasoning; got != agenticprovider.ThinkingOff {
		t.Errorf("StreamOptions().Reasoning after SetSessionThinkingLevel(off) + apply = %q, want off", got)
	}
}
