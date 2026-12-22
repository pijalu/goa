// SPDX-License-Identifier: GPL-3.0-or-later

package core

import (
	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic"
)

// compressionOverlay holds the merged per-model compression settings before
// SDK default folds, populated from config.MergeForModel so core never merges
// per-model overrides in parallel with the shared config resolver.
type compressionOverlay struct {
	maxTokens           int
	strategy            string
	preserveRecentTurns int
	thresholds          config.CompressionThresholdsConfig
	strategies          config.CompressionLayerStrategiesConfig
	cacheGate           string
	legacyTrigger       int
	idleSummarize       config.IdleSummarizeSettings
}

// overlayCompressionForModel resolves the raw per-model overlay from the single
// shared merge primitive (config.ContextCompression.MergeForModel). Runtime
// enablement gating and default folds live on EffectiveCompressionForModel and
// buildCompressionConfig; raw strategy/preserve fields stay unfolded here so
// agenticLayerStrategies and the SDK receive exact pre-default values.
func overlayCompressionForModel(cc config.ContextCompressionConfig, modelID string) compressionOverlay {
	m := cc.MergeForModel(modelID)
	return compressionOverlay{
		maxTokens:           m.MaxTokens,
		strategy:            m.Strategy,
		preserveRecentTurns: m.PreserveRecentTurns,
		thresholds:          m.Thresholds,
		strategies:          m.Strategies,
		cacheGate:           m.CacheGate,
		legacyTrigger:       m.LegacyTrigger,
		idleSummarize:       m.IdleSummarize,
	}
}

// compressionModelConfigID maps the runtime/API model name back to the stable
// config ID used by context_compression.per_model. If no configured model
// matches, the runtime value is already the best available key.
func compressionModelConfigID(cfg *config.Config, modelName string) string {
	if cfg == nil || modelName == "" {
		return modelName
	}
	// A caller may still provide the stable ID directly; preserve that exact
	// key before searching API names (which can be shared by multiple entries).
	for i := range cfg.Models {
		if cfg.Models[i].ID == modelName {
			return modelName
		}
	}
	for i := range cfg.Models {
		m := cfg.Models[i]
		if m.Model == modelName && m.ID != "" {
			return m.ID
		}
	}
	return modelName
}

// agenticLayerStrategies maps the config layer strategies to the SDK type;
// only Soft and Hard map to the SDK (soft/hard model — legacy strategies.trigger
// is never consumed). Empty fields stay empty so the SDK defaults
// (micro / summarize) apply without switching explicit-micro detection in
// agent.NewAgent on or off unintentionally.
func agenticLayerStrategies(s config.CompressionLayerStrategiesConfig) agentic.CompressionLayerStrategies {
	return agentic.CompressionLayerStrategies{
		Soft: agentic.CompressionStrategy(s.Soft),
		Hard: agentic.CompressionStrategy(s.Hard),
	}
}
