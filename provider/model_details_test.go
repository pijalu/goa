// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package provider

import (
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic/provider/models"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// opencodeGoProviderConfig is the provider config a user gets for the
// opencode-go subscription preset: the identity the catalog keys its models by
// comes from the preset/endpoint, not from a stored provider name.
func opencodeGoProviderConfig() config.ProviderConfig {
	return config.ProviderConfig{
		ID:       "opencode-go",
		Endpoint: "https://opencode.ai/inference/go/openai/v1",
	}
}

// TestCatalogModelDetails_OpenCodeGoDeepSeek verifies the detail source the
// model pickers use resolves the opencode-go DeepSeek models from the catalog:
// a display name, a context window, per-million prices and the reasoning flag.
// Without these the picker can only show the bare model id.
func TestCatalogModelDetails_OpenCodeGoDeepSeek(t *testing.T) {
	pCfg := opencodeGoProviderConfig()
	for _, id := range []string{"deepseek-v4-pro", "deepseek-v4.1-flash"} {
		d := CatalogModelDetails(pCfg, id)
		if d == nil {
			t.Fatalf("%s: CatalogModelDetails = nil, want catalog metadata", id)
		}
		if d.Name == "" || d.Name == id {
			t.Errorf("%s: Name = %q, want a catalog display name", id, d.Name)
		}
		if d.ContextWindow == 0 {
			t.Errorf("%s: ContextWindow = 0, want the catalog limit", id)
		}
		if d.InputCost == 0 || d.OutputCost == 0 {
			t.Errorf("%s: cost = %v/%v, want USD per million tokens", id, d.InputCost, d.OutputCost)
		}
		if !d.Reasoning {
			t.Errorf("%s: Reasoning = false, want true (both DeepSeek V4 models reason)", id)
		}
	}
}

// TestCatalogModelDetails_UnknownModelIsNil pins the contract callers rely on:
// a model the catalog does not know yields nil — never a zero-valued detail
// that would render as an empty "· ·" description.
func TestCatalogModelDetails_UnknownModelIsNil(t *testing.T) {
	pCfg := opencodeGoProviderConfig()
	if d := CatalogModelDetails(pCfg, "totally-custom-model-xyz"); d != nil {
		t.Errorf("CatalogModelDetails = %+v, want nil", d)
	}
}

// TestCatalogModelDetails_EveryPresetProviderServesDetails pins the "works for
// every provider, not just opencode-go" contract: for every shipped provider
// preset whose family the catalog knows, model details must resolve for that
// provider's own models from nothing but the preset (ID/Provider/Endpoint — what
// a user's config holds). A provider that resolves to a zero-valued detail is a
// picker row that could only ever show the bare model id.
func TestCatalogModelDetails_EveryPresetProviderServesDetails(t *testing.T) {
	checked := 0
	for _, preset := range config.AllProviderPresets() {
		prov := schema.Provider(preset.Provider)
		if prov == schema.ProviderOpenAICodex {
			prov = schema.ProviderOpenAI // catalog alias, as in CatalogModelDetails
		}
		catalog := models.GetModels(prov)
		if len(catalog) == 0 {
			continue
		}
		pCfg := config.ProviderConfig{
			ID:       preset.ID,
			Provider: preset.Provider,
			Endpoint: preset.Endpoint,
		}
		d := CatalogModelDetails(pCfg, catalog[0].ID)
		if d == nil {
			t.Errorf("%s: CatalogModelDetails(%s) = nil, want catalog metadata", preset.ID, catalog[0].ID)
			continue
		}
		if d.Name == "" && d.ContextWindow == 0 {
			t.Errorf("%s: details for %s are empty (%+v)", preset.ID, catalog[0].ID, *d)
			continue
		}
		checked++
	}
	// Guards a silent shrink: the embedded catalog covers most shipped presets,
	// so a sudden drop means the lookup stopped resolving providers.
	if checked < 300 {
		t.Fatalf("only %d preset providers resolved catalog details, want the shipped catalog coverage", checked)
	}
}

// TestModelDetailsManagerMethod checks the ProviderManager wrapper resolves the
// same metadata through the manager's own config (the path commands holding a
// manager rather than a config use).
func TestModelDetailsManagerMethod(t *testing.T) {
	pm := NewProviderManager(&config.Config{
		Providers: []config.ProviderConfig{opencodeGoProviderConfig()},
	})
	if d := pm.ModelDetails("opencode-go", "deepseek-v4.1-flash"); d == nil {
		t.Fatal("ModelDetails = nil for a catalog model on a configured provider")
	}
	if d := pm.ModelDetails("no-such-provider", "deepseek-v4.1-flash"); d != nil {
		t.Errorf("ModelDetails for an unconfigured provider = %+v, want nil", d)
	}
}
