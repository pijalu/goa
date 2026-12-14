// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package provider

import (
	agenticprovider "github.com/pijalu/goa/internal/agentic/provider"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic/provider/models"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// ModelDetails is the display-facing metadata the catalog holds for one model
// on one provider. It exists so model pickers can show more than the bare
// model id (display name, context window, price, capabilities) without the UI
// layer reaching into the catalog itself.
type ModelDetails struct {
	ID            string
	Name          string
	ContextWindow int
	MaxTokens     int
	// Cost is USD per million tokens — the unit catalogs (models.dev) quote
	// in, and the unit a user reads prices in.
	InputCost  float64
	OutputCost float64
	CacheRead  float64
	Reasoning  bool
	Vision     bool
}

// CatalogModelDetails resolves catalog metadata for a model served by a
// configured provider. Source priority: the registry (embedded models.dev
// snapshot plus the hand-curated overrides, which alone are provider-exact),
// then the runtime models.dev catalog refreshed at startup. Returns nil when
// neither knows the model — custom and local endpoints are expected to land
// there, and callers must render the bare id in that case.
func CatalogModelDetails(pCfg config.ProviderConfig, modelID string) *ModelDetails {
	prov, _ := inferProviderIdentity(pCfg)
	// Same alias ListRegistryModels applies: the Codex subscription endpoint
	// has no catalog identity of its own and is served by the openai entries.
	if prov == schema.ProviderOpenAICodex {
		prov = schema.ProviderOpenAI
	}
	m := models.GetModelForProvider(prov, modelID)
	if m == nil {
		m = models.GetRuntimeModel(prov, modelID)
	}
	if m == nil {
		return nil
	}
	return modelDetailsFrom(m)
}

// modelDetailsFrom converts a catalog entry into its display form.
func modelDetailsFrom(m *agenticprovider.Model) *ModelDetails {
	return &ModelDetails{
		ID:            m.ID,
		Name:          m.Name,
		ContextWindow: m.ContextWindow,
		MaxTokens:     m.MaxTokens,
		InputCost:     m.Cost.Input * 1e6,
		OutputCost:    m.Cost.Output * 1e6,
		CacheRead:     m.Cost.CacheRead * 1e6,
		Reasoning:     m.Reasoning,
		Vision:        m.IsVisionModel || hasImageInput(m.InputTypes),
	}
}

// hasImageInput reports whether a catalog entry accepts image input.
func hasImageInput(types []string) bool {
	for _, t := range types {
		if t == "image" {
			return true
		}
	}
	return false
}

// ModelDetails returns catalog metadata for a model on a configured provider,
// or nil when the provider or the model is unknown to the catalog.
func (pm *ProviderManager) ModelDetails(providerID, modelID string) *ModelDetails {
	pCfg := pm.cfg.Load().GetProviderByID(providerID)
	if pCfg == nil {
		return nil
	}
	return CatalogModelDetails(*pCfg, modelID)
}
