// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
)

// noCreds is a resolver that never finds a credential, which is what a provider
// configured without a key or a login looks like.
var noCreds = CredentialsFunc(func(string) (Credential, bool) { return Credential{}, false })

// gateConfig is a config with one image-capable provider and no credential anywhere.
func gateConfig(tweak func(*config.ImageGenConfig)) *config.Config {
	enabled := true
	ig := config.ImageGenConfig{Enabled: &enabled}
	if tweak != nil {
		tweak(&ig)
	}
	return &config.Config{
		Providers: []config.ProviderConfig{{ID: "openai", API: "openai", BaseURL: "https://api.openai.com/v1"}},
		Tools:     config.ToolsConfig{ImageGeneration: ig},
	}
}

// TestGateNeedsCredentialOnDetectedSet is gate condition 3 for the detected path: a
// provider with routes but no credential contributes nothing, and the reason names the
// provider rather than the symptom.
func TestGateNeedsCredentialOnDetectedSet(t *testing.T) {
	available, reason := ImageGenAvailable(gateConfig(nil), noCreds)
	if available {
		t.Fatal("ImageGenAvailable() = true, want closed without a credential")
	}
	if !strings.Contains(reason, "openai") || !strings.Contains(reason, "credential") {
		t.Fatalf("reason = %q, want it to name the provider and the missing credential", reason)
	}
}

// TestGateNeedsCredentialOnExplicitList covers the same condition when the user pinned
// a model: naming a model does not make a key exist, and the tool would otherwise be
// offered and then fail on the first call, after the prompt was written.
func TestGateNeedsCredentialOnExplicitList(t *testing.T) {
	cfg := gateConfig(func(ig *config.ImageGenConfig) { ig.Models = []string{"openai/gpt-image-1"} })
	available, reason := ImageGenAvailable(cfg, noCreds)
	if available {
		t.Fatal("ImageGenAvailable() = true, want closed without a credential")
	}
	if !strings.Contains(reason, "openai") {
		t.Fatalf("reason = %q, want it to name the provider", reason)
	}
}

// TestGateExplicitListKeepsCredentialedRefs is the other half: one unauthenticated
// provider must not disable a set that still has a usable one.
func TestGateExplicitListKeepsCredentialedRefs(t *testing.T) {
	enabled := true
	cfg := &config.Config{
		Providers: []config.ProviderConfig{
			{ID: "openai", API: "openai", BaseURL: "https://api.openai.com/v1", APIKey: "sk-openai"},
			{ID: "google", API: "google", BaseURL: "https://generativelanguage.googleapis.com"},
		},
		Tools: config.ToolsConfig{ImageGeneration: config.ImageGenConfig{
			Enabled: &enabled,
			Models:  []string{"openai/gpt-image-1", "google/imagen-4.0-generate-001"},
		}},
	}
	onlyOpenAI := CredentialsFunc(func(providerID string) (Credential, bool) {
		if providerID == "openai" {
			return Credential{APIKey: "sk-openai"}, true
		}
		return Credential{}, false
	})

	evaluation := Evaluate(cfg, onlyOpenAI)
	if len(evaluation.Set.Refs) != 1 {
		t.Fatalf("refs = %v, want only the credentialed provider's ref", evaluation.Set.Refs)
	}
	if evaluation.Set.Refs[0].Provider != "openai" {
		t.Fatalf("ref provider = %q, want openai", evaluation.Set.Refs[0].Provider)
	}
	if evaluation.Reason() != "" {
		t.Fatalf("Reason() = %q, want empty while one ref is servable", evaluation.Reason())
	}
}

// TestGateNeedsCredentialOnRouteFallback covers the last-resort path. Detection yields
// nothing without a credential, so the routes' default models are substituted — and
// those defaults must not make an unauthenticated provider look available. The same
// filter guards the substitution for a route that only has defaults to offer.
func TestGateNeedsCredentialOnRouteFallback(t *testing.T) {
	cfg := gateConfig(nil)
	set := Evaluate(cfg, noCreds).Set
	if len(set.Refs) != 0 {
		t.Fatalf("refs = %v, want none from the route-default fallback without a credential", set.Refs)
	}
	if set.Fallback {
		t.Fatal("Fallback = true, want false: a fallback that resolves to nothing is not a fallback")
	}

	withCreds := CredentialsFunc(func(string) (Credential, bool) { return Credential{APIKey: "sk-test"}, true })
	set = Evaluate(cfg, withCreds).Set
	if len(set.Refs) == 0 {
		t.Fatal("refs = none, want the provider's default model once the credential resolves")
	}
}
