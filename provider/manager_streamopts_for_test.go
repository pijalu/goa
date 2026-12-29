// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package provider

import (
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/stretchr/testify/assert"
)

// twoProviderConfig builds a config with an ACTIVE pair (opencode/big-pickle)
// and two other provider/model pairs, each with distinct keys, timeouts and
// thinking levels so a leak from the active pair is detectable per field.
func twoProviderConfig() *config.Config {
	return &config.Config{
		ActiveProvider: "opencode",
		ActiveModel:    "big-pickle",
		Providers: []config.ProviderConfig{
			{ID: "opencode", Endpoint: "https://opencode.ai/zen/v1", APIKey: "oc-active-key", Timeout: "3m"},
			{ID: "zai", Endpoint: "https://api.z.ai/api/coding/paas/v4", APIKey: "zai-key", Timeout: "7m", Headers: map[string]string{"X-Provider": "zai"}},
			{ID: "kimi-code", Endpoint: "https://api.kimi.com/coding/v1", APIKey: "kimi-key"},
		},
		Models: []config.ModelConfig{
			{ID: "big-pickle", ProviderID: "opencode", Model: "big-pickle", ThinkingLevel: "xhigh", Temperature: 0.3, MaxTokens: 4096},
			{ID: "glm-5-4", ProviderID: "zai", Model: "glm-5.4", ThinkingLevel: "high", Temperature: 0.1},
			{ID: "k3-1-pro", ProviderID: "kimi-code", Model: "k3.1-pro", ThinkingLevel: "low"},
		},
	}
}

// TestBuildStreamOptionsFor_UsesRoleProviderAndModel is the F1 regression
// test: a sub-agent bound to another provider than the active one must be
// built with ITS provider's API key/timeout/headers and ITS model's thinking
// level/temperature/max_tokens — never the active pair's. Before the fix the
// pool copied the active options verbatim and a zai orchestrator was sent the
// opencode key (401 token expired or incorrect).
func TestBuildStreamOptionsFor_UsesRoleProviderAndModel(t *testing.T) {
	pm := NewProviderManager(twoProviderConfig())

	active := pm.BuildStreamOptions()
	assert.Equal(t, "oc-active-key", active.APIKey, "precondition: active options carry the active provider key")

	zai := pm.BuildStreamOptionsFor("zai", "glm-5-4", "")
	assert.Equal(t, "zai-key", zai.APIKey, "role on zai must authenticate with the zai key")
	assert.Equal(t, "zai", zai.Headers["X-Provider"], "provider headers must come from the role's provider")
	assert.Equal(t, provider.ThinkingLevel("high"), zai.Reasoning, "thinking level must come from the role's model (glm-5-4: high), not the active xhigh")
	if assert.NotNil(t, zai.Temperature) {
		assert.Equal(t, 0.1, *zai.Temperature, "temperature must come from the role's model")
	}
	assert.Equal(t, 0, zai.MaxTokens, "max_tokens must come from the role's model (unset for glm-5-4), not the active 4096")

	kimi := pm.BuildStreamOptionsFor("kimi-code", "k3-1-pro", "")
	assert.Equal(t, "kimi-key", kimi.APIKey)
	assert.Equal(t, provider.ThinkingLevel("low"), kimi.Reasoning)
}

// TestBuildStreamOptionsFor_RoleLevelOverridesModel is the review-#2
// regression: two roles bound to the SAME model may run at different
// thinking levels (xhigh for review, high for work). A non-empty role level
// wins over the model's thinking_level on the wire; an empty role level leaves
// the model's level untouched.
func TestBuildStreamOptionsFor_RoleLevelOverridesModel(t *testing.T) {
	pm := NewProviderManager(twoProviderConfig())

	reviewer := pm.BuildStreamOptionsFor("opencode", "big-pickle", "xhigh")
	assert.Equal(t, provider.ThinkingLevel("xhigh"), reviewer.Reasoning, "role level xhigh")

	coder := pm.BuildStreamOptionsFor("opencode", "big-pickle", "high")
	assert.Equal(t, provider.ThinkingLevel("high"), coder.Reasoning, "same model, role level high must win over the model's xhigh")

	unset := pm.BuildStreamOptionsFor("opencode", "big-pickle", "")
	assert.Equal(t, provider.ThinkingLevel("xhigh"), unset.Reasoning, "empty role level falls back to the model's level")

	// The role level also applies when the model id is unknown (the fallback
	// model's level must not leak past an explicit role level).
	unknown := pm.BuildStreamOptionsFor("kimi-code", "not-a-model", "medium")
	assert.Equal(t, provider.ThinkingLevel("medium"), unknown.Reasoning)
	// Provider-scoped options are untouched by the role level.
	assert.Equal(t, "kimi-key", unknown.APIKey)
}

// TestBuildStreamOptionsFor_Fallbacks pins the resolution fallbacks: an
// unknown provider falls back to the active provider; an unknown model falls
// back to the provider's first configured model; an empty model leaves the
// provider defaults (no model-scoped overrides at all).
func TestBuildStreamOptionsFor_Fallbacks(t *testing.T) {
	pm := NewProviderManager(twoProviderConfig())

	unknownProvider := pm.BuildStreamOptionsFor("does-not-exist", "glm-5-4", "")
	assert.Equal(t, "oc-active-key", unknownProvider.APIKey, "unknown provider falls back to the active provider key")
	assert.Equal(t, provider.ThinkingLevel("high"), unknownProvider.Reasoning, "the model's thinking level still applies")

	unknownModel := pm.BuildStreamOptionsFor("zai", "not-a-model", "")
	assert.Equal(t, "zai-key", unknownModel.APIKey)
	assert.Equal(t, provider.ThinkingLevel("high"), unknownModel.Reasoning, "unknown model falls back to the provider's first configured model (glm-5-4)")

	emptyModel := pm.BuildStreamOptionsFor("kimi-code", "", "")
	assert.Equal(t, "kimi-key", emptyModel.APIKey)
	assert.Equal(t, provider.ThinkingLevel("low"), emptyModel.Reasoning, "empty model id falls back to the provider's first configured model")
}

// TestBuildStreamOptionsFor_ActivePairMatchesBuildStreamOptions guarantees the
// refactor is behaviour-preserving for the active pair.
func TestBuildStreamOptionsFor_ActivePairMatchesBuildStreamOptions(t *testing.T) {
	pm := NewProviderManager(twoProviderConfig())
	assert.Equal(t, pm.BuildStreamOptions(), pm.BuildStreamOptionsFor("opencode", "big-pickle", ""))
}

// TestBuildStreamOptionsFor_MatchesAPIModelName pins lookup by models[].model
// (the wire model name) when a role carries an API model name rather than its
// models[].id: provider-scoped match first, never the provider's first model.
func TestBuildStreamOptionsFor_MatchesAPIModelName(t *testing.T) {
	pm := NewProviderManager(twoProviderConfig())

	byAPIName := pm.BuildStreamOptionsFor("kimi-code", "k3.1-pro", "")
	assert.Equal(t, "kimi-key", byAPIName.APIKey)
	assert.Equal(t, provider.ThinkingLevel("low"), byAPIName.Reasoning,
		"API model name k3.1-pro must resolve k3-1-pro options, not the provider's first model")

	zaiByAPIName := pm.BuildStreamOptionsFor("zai", "glm-5.4", "")
	assert.Equal(t, "zai-key", zaiByAPIName.APIKey)
	assert.Equal(t, "zai", zaiByAPIName.Headers["X-Provider"])
}
