// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// hostedConfig is a Codex account: no `api:` needed (the endpoint host names the
// family), no image model to name, and the chat model generates (§7.5). It is the one
// provider shape whose image model set cannot come from a route default, so it is the
// shape that used to leave the gate closed on an otherwise capable machine.
func hostedConfig(models ...string) *config.Config {
	enabled := true
	configured := make([]config.ModelConfig, 0, len(models))
	for _, id := range models {
		configured = append(configured, config.ModelConfig{ID: id, ProviderID: "openai-codex"})
	}
	return &config.Config{
		Providers: []config.ProviderConfig{{
			ID:       "openai-codex",
			Endpoint: "https://chatgpt.com/backend-api",
		}},
		Models: configured,
		Tools:  config.ToolsConfig{ImageGeneration: config.ImageGenConfig{Enabled: &enabled}},
	}
}

// anyCreds resolves a credential for every provider.
var anyCreds = CredentialsFunc(func(string) (Credential, bool) {
	return Credential{APIKey: "sk-test", AccountID: "account-1"}, true
})

// TestHostedRouteServesConfiguredModels is §10.2 rule 3: the hosted route's set is
// exactly the provider's configured models, in config order, all on the hosted protocol.
func TestHostedRouteServesConfiguredModels(t *testing.T) {
	set := Evaluate(hostedConfig("gpt-6-luna", "gpt-5.6-luna"), anyCreds).Set
	if len(set.Refs) != 2 {
		t.Fatalf("refs = %v, want the two configured models", refStrings(set.Refs))
	}
	for i, want := range []string{"openai-codex/gpt-6-luna", "openai-codex/gpt-5.6-luna"} {
		if got := refStrings(set.Refs)[i]; got != want {
			t.Fatalf("refs[%d] = %q, want %q (config order is the priority order)", i, got, want)
		}
		if set.Refs[i].API != schema.ApiOpenAIResponsesImages {
			t.Fatalf("refs[%d].API = %q, want %q", i, set.Refs[i].API, schema.ApiOpenAIResponsesImages)
		}
	}
	if !set.Refs[0].Default || set.Refs[1].Default {
		t.Fatalf("default flags = %v/%v, want only the first ref default",
			set.Refs[0].Default, set.Refs[1].Default)
	}
}

// TestHostedRouteOpensTheGate is the consequence the user sees: a Codex account alone
// enables the tool, which is what "any provider that supports images" means.
func TestHostedRouteOpensTheGate(t *testing.T) {
	available, reason := ImageGenAvailable(hostedConfig("gpt-6-luna"), anyCreds)
	if !available {
		t.Fatalf("ImageGenAvailable() = false (%s), want true for a credentialed hosted route", reason)
	}
}

// TestHostedRouteWithoutModelsReportsTheFix covers the other side: an account with no
// model listed cannot be called, and the reason names the config line that fixes it.
func TestHostedRouteWithoutModelsReportsTheFix(t *testing.T) {
	available, reason := ImageGenAvailable(hostedConfig(), anyCreds)
	if available {
		t.Fatal("ImageGenAvailable() = true, want closed when no model id can be sent")
	}
	if !strings.Contains(reason, "no models configured") || !strings.Contains(reason, "providers.openai-codex") {
		t.Fatalf("reason = %q, want it to name the missing models and the provider to edit", reason)
	}
}

// TestHostedRouteStillNeedsCredential is gate condition 3 for the hosted shape: an
// account whose login expired must not leave the tool armed.
func TestHostedRouteStillNeedsCredential(t *testing.T) {
	available, reason := ImageGenAvailable(hostedConfig("gpt-6-luna"), noCreds)
	if available {
		t.Fatal("ImageGenAvailable() = true, want closed without a credential")
	}
	if !strings.Contains(reason, "openai-codex") || !strings.Contains(reason, "credential") {
		t.Fatalf("reason = %q, want it to name the provider and the missing credential", reason)
	}
}

// TestHostedRouteRespectsDisabledModels keeps the disable list authoritative: the
// expansion must not smuggle back a model the user turned off.
func TestHostedRouteRespectsDisabledModels(t *testing.T) {
	cfg := hostedConfig("gpt-6-luna", "gpt-5.6-luna")
	cfg.Tools.ImageGeneration.DisabledModels = []string{"openai-codex/gpt-5.6-luna"}
	set := Evaluate(cfg, anyCreds).Set
	if len(set.Refs) != 1 || set.Refs[0].Model != "gpt-6-luna" {
		t.Fatalf("refs = %v, want only the model that is not disabled", refStrings(set.Refs))
	}
}

// TestHostedRoutePrefersTheExplicitList is the priority rule of §10.1: a pin wins over
// detection, so the hosted expansion must not add entries the user did not list.
func TestHostedRoutePrefersTheExplicitList(t *testing.T) {
	cfg := hostedConfig("gpt-6-luna", "gpt-5.6-luna")
	cfg.Tools.ImageGeneration.Models = []string{"openai-codex/gpt-5.6-luna"}
	set := Evaluate(cfg, anyCreds).Set
	if len(set.Refs) != 1 || set.Refs[0].Model != "gpt-5.6-luna" {
		t.Fatalf("refs = %v, want exactly the pinned model", refStrings(set.Refs))
	}
	if set.Refs[0].API != schema.ApiOpenAIResponsesImages {
		t.Fatalf("pinned ref API = %q, want the hosted protocol", set.Refs[0].API)
	}
}

// TestFixedRouteIgnoresConfiguredModels is the mirror of the hosted rule: a fixed route
// serves its own default model, so listing chat models on that provider must not add
// them as image models.
func TestFixedRouteIgnoresConfiguredModels(t *testing.T) {
	enabled := true
	cfg := &config.Config{
		Providers: []config.ProviderConfig{{
			ID:      "openai",
			API:     "openai",
			BaseURL: "https://api.openai.com/v1",
		}},
		Models: []config.ModelConfig{{ID: "gpt-5.6-luna", ProviderID: "openai"}},
		Tools:  config.ToolsConfig{ImageGeneration: config.ImageGenConfig{Enabled: &enabled}},
	}
	set := Evaluate(cfg, anyCreds).Set
	if len(set.Refs) != 1 || set.Refs[0].Model != images.DefaultOpenAIImagesModel {
		t.Fatalf("refs = %v, want only the route default %q", refStrings(set.Refs), images.DefaultOpenAIImagesModel)
	}
}

// refStrings renders each ref as `provider/model`: the pinned form a user writes in
// `models:` and `disabled_models:` (§10.1), so a failure message matches what the user
// would type.
func refStrings(refs []schema.ImageModelRef) []string {
	out := make([]string, len(refs))
	for i, ref := range refs {
		out[i] = ref.Provider + "/" + ref.Model
	}
	return out
}
