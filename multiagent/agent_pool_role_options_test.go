// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package multiagent

import (
	"context"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// roleOptionsPool builds a pool whose active pair is (opencode, big-pickle)
// with a per-role stream-options resolver that returns distinguishable
// options per (provider, model), mirroring the production wiring
// (ProviderManager.BuildStreamOptionsFor).
func roleOptionsPool() *AgentPool {
	active := provider.StreamOptions{APIKey: "oc-active-key", Reasoning: "xhigh", MaxRetries: 5}
	pool := NewAgentPool(testModel("big-pickle"), active, nil)
	pool.StreamOptionsForRole = func(providerID, modelID, _ string) provider.StreamOptions {
		switch providerID {
		case "zai":
			return provider.StreamOptions{APIKey: "zai-key", Reasoning: "high", MaxRetries: 5}
		case "kimi-code":
			return provider.StreamOptions{APIKey: "kimi-key", Reasoning: "low", MaxRetries: 9}
		}
		return active
	}
	return pool
}

// TestAgentPool_RoleAgentUsesOwnProviderOptions is the F1 regression test at
// the pool seam: an ephemeral role agent bound to another provider must be
// built with that provider's options, while a role on the active provider
// keeps the active options. Before the fix every role inherited
// defaultOpts verbatim.
func TestAgentPool_RoleAgentUsesOwnProviderOptions(t *testing.T) {
	pool := roleOptionsPool()
	pool.ProviderModelFactory = func(providerID, modelName string) (provider.Model, error) {
		return testModel(modelName), nil
	}

	zai, err := pool.CreateEphemeralAgent("orchestrator", AgentConfig{ProviderID: "zai", ModelName: "glm-5-4"})
	require.NoError(t, err)
	opts := zai.StreamOptions()
	assert.Equal(t, "zai-key", opts.APIKey)
	assert.Equal(t, provider.ThinkingLevel("high"), opts.Reasoning)

	kimi, err := pool.CreateEphemeralAgent("reviewer", AgentConfig{ProviderID: "kimi-code", ModelName: "k3-1-pro"})
	require.NoError(t, err)
	assert.Equal(t, "kimi-key", kimi.StreamOptions().APIKey)
	assert.Equal(t, 9, kimi.StreamOptions().MaxRetries, "provider-scoped retries must come from the role's provider")

	active, err := pool.CreateEphemeralAgent("coder", AgentConfig{ProviderID: "opencode", ModelName: "big-pickle"})
	require.NoError(t, err)
	assert.Equal(t, "oc-active-key", active.StreamOptions().APIKey)
}

// TestAgentPool_NoResolverKeepsDefaultOptions pins the legacy behaviour for
// hosts that do not wire StreamOptionsForRole: every role gets defaultOpts.
func TestAgentPool_NoResolverKeepsDefaultOptions(t *testing.T) {
	pool := NewAgentPool(testModel("big-pickle"), provider.StreamOptions{APIKey: "oc-active-key"}, nil)
	pool.ProviderModelFactory = func(providerID, modelName string) (provider.Model, error) {
		return testModel(modelName), nil
	}
	a, err := pool.CreateEphemeralAgent("reviewer", AgentConfig{ProviderID: "kimi-code", ModelName: "k3-1-pro"})
	require.NoError(t, err)
	assert.Equal(t, "oc-active-key", a.StreamOptions().APIKey)
}

// TestAgentPool_CompressionConfigForIsHonoured is the F2 regression test:
// with CompressionConfigFor wired, an ephemeral role agent must receive the
// per-model compression policy — including the idle-summarize timer that lets
// a waiting specialist summarise into a fresh window instead of paying a
// silent cache miss. The hook's model argument is the role's model id.
func TestAgentPool_CompressionConfigForIsHonoured(t *testing.T) {
	pool := roleOptionsPool()
	pool.SetGoaConfig(&config.Config{})
	seen := map[string]bool{}
	pool.CompressionConfigFor = func(modelID string) agentic.ContextCompressionConfig {
		seen[modelID] = true
		return agentic.ContextCompressionConfig{
			MaxTokens:     123000,
			IdleSummarize: agentic.IdleSummarizeConfig{TriggerPercent: 60, Delay: 90 * time.Second},
			MicroCompaction: agentic.MicroCompactionConfig{
				Enabled: true, KeepRecentMessages: 6, CacheMissThreshold: 5 * time.Minute,
			},
		}
	}
	pool.ProviderModelFactory = func(providerID, modelName string) (provider.Model, error) {
		return testModel(modelName), nil
	}

	a, err := pool.CreateEphemeralAgent("reviewer", AgentConfig{ProviderID: "kimi-code", ModelName: "k3-1-pro"})
	require.NoError(t, err)
	cc := a.ContextCompressionConfig()
	assert.Equal(t, 123000, cc.MaxTokens)
	assert.Equal(t, 90*time.Second, cc.IdleSummarize.Delay, "idle summarize must reach the sub-agent")
	assert.Equal(t, 60, cc.IdleSummarize.TriggerPercent)
	assert.True(t, cc.MicroCompaction.Enabled)
	assert.True(t, seen["k3-1-pro"], "compression policy must be resolved for the role's model id")
}

// TestAgentPool_LegacyCompressionCopyHasNoIdleSummarize documents the legacy
// path (no hook): only the global compression scalars are copied and the
// idle-summarize timer stays disabled — exactly the gap CompressionConfigFor
// closes.
func TestAgentPool_LegacyCompressionCopyHasNoIdleSummarize(t *testing.T) {
	pool := roleOptionsPool()
	pool.SetGoaConfig(&config.Config{})
	pool.Config.ContextCompression.Enabled = boolPtr(true)
	pool.Config.ContextCompression.MaxTokens = 50000
	pool.Config.ContextCompression.IdleSummarize.DelaySeconds = intPtr(120)
	pool.ProviderModelFactory = func(providerID, modelName string) (provider.Model, error) {
		return testModel(modelName), nil
	}

	a, err := pool.CreateEphemeralAgent("reviewer", AgentConfig{ProviderID: "kimi-code", ModelName: "k3-1-pro"})
	require.NoError(t, err)
	cc := a.ContextCompressionConfig()
	assert.Equal(t, 50000, cc.MaxTokens)
	assert.Equal(t, time.Duration(0), cc.IdleSummarize.Delay, "legacy copy never carried idle summarize")
}

// TestAgentPool_ReasoningEffortForIsPerModel is the F4 regression test: the
// displayed reasoning effort of a role agent must be ITS model's level when a
// resolver is wired, and the active model's level otherwise.
func TestAgentPool_ReasoningEffortForIsPerModel(t *testing.T) {
	pool := roleOptionsPool()
	pool.ProviderModelFactory = func(providerID, modelName string) (provider.Model, error) {
		return testModel(modelName), nil
	}
	pool.ReasoningEffortFor = func(modelID string) agentic.ReasoningEffort {
		if modelID == "k3-1-pro" {
			return agentic.ReasoningEffortLow
		}
		return agentic.ReasoningEffortHigh
	}
	reviewer, err := pool.CreateEphemeralAgent("reviewer", AgentConfig{ProviderID: "kimi-code", ModelName: "k3-1-pro"})
	require.NoError(t, err)
	assert.Equal(t, agentic.ReasoningEffortLow, reviewer.ReasoningEffort())

	// Without the resolver (and without a Goa config) no level is derived.
	legacy := NewAgentPool(testModel("big-pickle"), provider.StreamOptions{}, nil)
	legacy.ProviderModelFactory = func(providerID, modelName string) (provider.Model, error) {
		return testModel(modelName), nil
	}
	a, err := legacy.CreateEphemeralAgent("reviewer", AgentConfig{ProviderID: "kimi-code", ModelName: "k3-1-pro"})
	require.NoError(t, err)
	assert.Equal(t, agentic.ReasoningEffort(""), a.ReasoningEffort())
}

// TestAgentPool_RoleReasoningEffortReachesStreamOptions is the review-#2
// seam test: an explicit role level (AgentConfig.ReasoningEffort, set from
// orchestrator.roles.<role>.thinking_level) is handed to StreamOptionsForRole
// as the role level so the WIRE reasoning matches the DISPLAYED one; without
// a role level the hook gets "" and resolves the model's own level.
func TestAgentPool_RoleReasoningEffortReachesStreamOptions(t *testing.T) {
	seen := map[string]string{}
	pool := NewAgentPool(testModel("big-pickle"), provider.StreamOptions{APIKey: "k"}, nil)
	pool.StreamOptionsForRole = func(providerID, modelID, roleLevel string) provider.StreamOptions {
		seen[modelID] = roleLevel
		reasoning := provider.ThinkingLevel("xhigh") // the model's own level
		if roleLevel != "" {
			reasoning = provider.ThinkingLevel(roleLevel)
		}
		return provider.StreamOptions{APIKey: "k", Reasoning: reasoning}
	}
	pool.ProviderModelFactory = func(providerID, modelName string) (provider.Model, error) {
		return testModel(modelName), nil
	}

	// Two roles on the SAME model with different explicit levels.
	reviewer, err := pool.CreateEphemeralAgent("reviewer", AgentConfig{ModelName: "big-pickle", ReasoningEffort: agentic.ReasoningEffortXHigh})
	require.NoError(t, err)
	coder, err := pool.CreateEphemeralAgent("coder", AgentConfig{ModelName: "big-pickle", ReasoningEffort: agentic.ReasoningEffortHigh})
	require.NoError(t, err)
	assert.Equal(t, provider.ThinkingLevel("xhigh"), reviewer.StreamOptions().Reasoning, "reviewer wire level")
	assert.Equal(t, agentic.ReasoningEffortXHigh, reviewer.ReasoningEffort(), "reviewer display level")
	assert.Equal(t, provider.ThinkingLevel("high"), coder.StreamOptions().Reasoning, "coder wire level (same model, different role)")
	assert.Equal(t, agentic.ReasoningEffortHigh, coder.ReasoningEffort(), "coder display level")

	// No role level: the hook sees "" and the model's level applies.
	plain, err := pool.CreateEphemeralAgent("tester", AgentConfig{ModelName: "big-pickle"})
	require.NoError(t, err)
	assert.Equal(t, "", seen["big-pickle"], "last resolution must carry no role level")
	assert.Equal(t, provider.ThinkingLevel("xhigh"), plain.StreamOptions().Reasoning, "model level applies without a role level")
}

func boolPtr(b bool) *bool { return &b }

func intPtr(i int) *int { return &i }

// TestAgentPool_SubAgentArmsIdleSummarizeAfterTurn is the E4 proof that the
// per-model compression policy reaches a POOL-CREATED agent's runtime: with
// CompressionConfigFor wiring an idle-summarize delay, a specialist that has
// completed a turn (and is now waiting — e.g. for the orchestrator's next
// delegation) arms exactly one idle timer with that delay, so it summarises
// into a fresh window instead of paying a silent cache miss when the wait
// outlives the provider cache TTL. A new exchange disarms it and the next
// stop re-arms it.
func TestAgentPool_SubAgentArmsIdleSummarizeAfterTurn(t *testing.T) {
	pool := roleOptionsPool()
	pool.SetGoaConfig(&config.Config{})
	pool.CompressionConfigFor = func(string) agentic.ContextCompressionConfig {
		return agentic.ContextCompressionConfig{IdleSummarize: agentic.IdleSummarizeConfig{TriggerPercent: 10, Delay: time.Hour}}
	}
	a, err := pool.CreateEphemeralAgent("reviewer", AgentConfig{ProviderID: "kimi-code", ModelName: "k3-1-pro"})
	require.NoError(t, err)
	t.Cleanup(a.Stop)

	if delay, armed := a.IdleSummarizeState(); armed {
		t.Fatalf("idle timer armed before any turn (delay %s)", delay)
	}
	require.NoError(t, a.Run(context.Background(), "review the file"))
	delay, armed := a.IdleSummarizeState()
	if !armed || delay != time.Hour {
		t.Fatalf("after a completed turn: armed=%v delay=%s, want armed with 1h", armed, delay)
	}
	// A legacy pool (no hook) never arms: the stripped copy dropped idle summarize.
	legacy := roleOptionsPool()
	legacy.CompressionConfigFor = nil
	legacy.SetGoaConfig(&config.Config{})
	l, err := legacy.CreateEphemeralAgent("reviewer", AgentConfig{ProviderID: "kimi-code", ModelName: "k3-1-pro"})
	require.NoError(t, err)
	t.Cleanup(l.Stop)
	require.NoError(t, l.Run(context.Background(), "review the file"))
	if _, armed := l.IdleSummarizeState(); armed {
		t.Fatal("legacy pool armed an idle timer although idle summarize was never configured")
	}
}
