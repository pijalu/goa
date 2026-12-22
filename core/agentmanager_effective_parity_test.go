// SPDX-License-Identifier: GPL-3.0-or-later

package core

import (
	"fmt"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic"
)

// This file pins buildCompressionConfig's exact pre-refactor runtime semantics
// with a frozen reference oracle (written verbatim from the pre-G2 fold logic,
// independent of production overlay/resolver helpers) and asserts that
// cfg.EffectiveCompressionForModel agrees with the runtime output.

type preRefactorOverlay struct {
	maxTokens           int
	strategy            string
	preserveRecentTurns int
	thresholds          config.CompressionThresholdsConfig
	strategies          config.CompressionLayerStrategiesConfig
	cacheGate           string
	legacyTrigger       int
	idleSummarize       config.IdleSummarizeSettings
}

func preRefactorMergeThresholds(dst *config.CompressionThresholdsConfig, o config.CompressionThresholdsConfig) {
	if o.SoftPercent != 0 {
		dst.SoftPercent = o.SoftPercent
	}
	if o.TriggerPercent != 0 {
		dst.TriggerPercent = o.TriggerPercent
	}
	if o.HardPercent != 0 {
		dst.HardPercent = o.HardPercent
	}
}

func preRefactorMergeStrategies(dst *config.CompressionLayerStrategiesConfig, s config.CompressionLayerStrategiesConfig) {
	if s.Soft != "" {
		dst.Soft = s.Soft
	}
	if s.Trigger != "" {
		dst.Trigger = s.Trigger
	}
	if s.Hard != "" {
		dst.Hard = s.Hard
	}
}

func preRefactorMergeScalars(ov *preRefactorOverlay, o config.ModelCompressionOverride) {
	if o.MaxTokens != 0 {
		ov.maxTokens = o.MaxTokens
	}
	if o.Strategy != "" {
		ov.strategy = o.Strategy
	}
	if o.PreserveRecentTurns != 0 {
		ov.preserveRecentTurns = o.PreserveRecentTurns
	}
	if o.ThresholdPercent != 0 {
		ov.legacyTrigger = o.ThresholdPercent
	}
	if o.CacheGate != "" {
		ov.cacheGate = o.CacheGate
	}
}

func preRefactorOverlayForModel(cc config.ContextCompressionConfig, modelID string) preRefactorOverlay {
	ov := preRefactorOverlay{
		maxTokens:           cc.MaxTokens,
		strategy:            cc.Strategy,
		preserveRecentTurns: cc.PreserveRecentTurns,
		thresholds:          cc.Thresholds,
		strategies:          cc.Strategies,
		cacheGate:           cc.CacheGate,
		legacyTrigger:       cc.ThresholdPercent,
		idleSummarize:       cc.IdleSummarize,
	}
	if modelID == "" {
		return ov
	}
	o, ok := cc.PerModel[modelID]
	if !ok {
		return ov
	}
	preRefactorMergeScalars(&ov, o)
	preRefactorMergeThresholds(&ov.thresholds, o.Thresholds)
	preRefactorMergeStrategies(&ov.strategies, o.Strategies)
	if o.IdleSummarize.TriggerPercent != nil {
		ov.idleSummarize.TriggerPercent = o.IdleSummarize.TriggerPercent
	}
	if o.IdleSummarize.DelaySeconds != nil {
		ov.idleSummarize.DelaySeconds = o.IdleSummarize.DelaySeconds
	}
	return ov
}

func preRefactorModelKey(cfg *config.Config, modelName string) string {
	if cfg == nil || modelName == "" {
		return modelName
	}
	for i := range cfg.Models {
		if cfg.Models[i].ID == modelName {
			return modelName
		}
	}
	for i := range cfg.Models {
		if cfg.Models[i].Model == modelName && cfg.Models[i].ID != "" {
			return cfg.Models[i].ID
		}
	}
	return modelName
}

func preRefactorThresholds(t config.CompressionThresholdsConfig, legacyTrigger, tokenCritical int) agentic.CompressionThresholds {
	out := agentic.CompressionThresholds{SoftPercent: t.SoftPercent, HardPercent: t.HardPercent}
	if out.HardPercent == 0 && legacyTrigger > 0 {
		out.HardPercent = legacyTrigger
	}
	if out.HardPercent == 0 && t.TriggerPercent > 0 {
		out.HardPercent = t.TriggerPercent
	}
	if out.HardPercent == 0 && tokenCritical > 0 {
		out.HardPercent = tokenCritical
	}
	return out
}

func preRefactorLayerStrategies(s config.CompressionLayerStrategiesConfig, legacyStrategy string) agentic.CompressionLayerStrategies {
	out := agentic.CompressionLayerStrategies{
		Soft: agentic.CompressionStrategy(s.Soft),
		Hard: agentic.CompressionStrategy(s.Hard),
	}
	if out.Hard == "" && legacyStrategy != "" {
		out.Hard = agentic.CompressionStrategy(legacyStrategy)
	}
	return out
}

// preRefactorBuildCompressionConfig is the frozen pre-G2 buildCompressionConfig
// body (minus the once-per-process deprecation log side effect).
func preRefactorBuildCompressionConfig(cfg *config.Config, modelID string) agentic.ContextCompressionConfig {
	modelKey := preRefactorModelKey(cfg, modelID)
	ov := preRefactorOverlayForModel(cfg.ContextCompression, modelKey)
	thresholds := preRefactorThresholds(ov.thresholds, ov.legacyTrigger, cfg.Execution.TokenCritical)
	compressionEnabled := cfg.ContextCompression.CompressionEnabledForModel(modelKey)
	if !compressionEnabled {
		thresholds = agentic.CompressionThresholds{}
	}
	idleSummarize := agentic.IdleSummarizeConfig{
		TriggerPercent: ov.idleSummarize.TriggerPercentValue(),
		Delay:          time.Duration(ov.idleSummarize.DelaySecondsValue()) * time.Second,
	}
	if !compressionEnabled {
		idleSummarize.Delay = 0
	}
	return agentic.ContextCompressionConfig{
		MaxTokens:           ov.maxTokens,
		Thresholds:          thresholds,
		OnContextError:      cfg.ContextCompression.OnContextError,
		OnErrorStrategy:     agentic.CompressionStrategy(cfg.ContextCompression.OnErrorStrategy),
		Strategies:          preRefactorLayerStrategies(ov.strategies, ov.strategy),
		DisableCacheGate:    ov.cacheGate == "off",
		PreserveRecentTurns: ov.preserveRecentTurns,
		MicroCompaction:     buildMicroCompactionConfig(cfg.ContextCompression.MicroCompaction),
		ToolResultPruning:   buildToolResultPruningConfig(cfg.ContextCompression.ToolResultPruning),
		FreshWindow:         buildFreshWindowConfig(cfg.ContextCompression.FreshWindow),
		IdleSummarize:       idleSummarize,
	}
}

func parityCaseLabel(cfg *config.Config, inputModel string) string {
	modelKey := compressionModelConfigID(cfg, inputModel)
	cc := cfg.ContextCompression
	return fmt.Sprintf("input=%q key=%q enabled=%v soft=%d hard=%d trig=%d legacy=%d strat=%q sHard=%q sSoft=%q gate=%q tc=%d",
		inputModel, modelKey, cc.EnabledValue(), cc.Thresholds.SoftPercent, cc.Thresholds.HardPercent,
		cc.Thresholds.TriggerPercent, cc.ThresholdPercent, cc.Strategy, cc.Strategies.Hard, cc.Strategies.Soft,
		cc.CacheGate, cfg.Execution.TokenCritical)
}

func assertAgenticCompressionEqual(t *testing.T, cfg *config.Config, inputModel string, got, want agentic.ContextCompressionConfig) {
	t.Helper()
	if got != want {
		t.Errorf("%s buildCompressionConfig mismatch:\n got: %+v\nwant: %+v", parityCaseLabel(cfg, inputModel), got, want)
	}
}

type namedValue struct {
	name      string
	got, want any
}

func assertNamedValues(t *testing.T, label string, fields []namedValue) {
	t.Helper()
	for _, f := range fields {
		if f.got != f.want {
			t.Errorf("%s: %s = %v, want %v", label, f.name, f.got, f.want)
		}
	}
}

func defaultStratOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func sdkFoldPreserve(v int) int {
	if v == 0 {
		return 2
	}
	return v
}

func assertEffectiveAgreesWithRuntime(t *testing.T, cfg *config.Config, inputModel string, eff config.EffectiveCompression, cc config.ContextCompressionConfig, got agentic.ContextCompressionConfig) {
	t.Helper()
	modelKey := compressionModelConfigID(cfg, inputModel)
	label := parityCaseLabel(cfg, inputModel)
	assertNamedValues(t, label, []namedValue{
		{"Enabled == CompressionEnabledForModel", eff.Enabled, cc.CompressionEnabledForModel(modelKey)},
		{"MaxTokens", eff.MaxTokens, got.MaxTokens},
		{"SoftStrategy (default micro)", eff.SoftStrategy, defaultStratOr(string(got.Strategies.Soft), config.AgenticCompressionMicro)},
		{"HardStrategy (default summarize)", eff.HardStrategy, defaultStratOr(string(got.Strategies.Hard), config.AgenticCompressionSummarize)},
		{"CacheGate off == DisableCacheGate", eff.CacheGate == "off", got.DisableCacheGate},
		{"PreserveRecentTurns (0->2 SDK fold)", eff.PreserveRecentTurns, sdkFoldPreserve(got.PreserveRecentTurns)},
		{"IdleTriggerPercent", eff.IdleTriggerPercent, got.IdleSummarize.TriggerPercent},
	})
	assertEffectiveProactiveGate(t, label, eff, got)
}

func assertEffectiveProactiveGate(t *testing.T, label string, eff config.EffectiveCompression, got agentic.ContextCompressionConfig) {
	t.Helper()
	if !eff.Enabled {
		if got.Thresholds != (agentic.CompressionThresholds{}) || got.IdleSummarize.Delay != 0 {
			t.Errorf("%s: disabled model must zero proactive thresholds and idle delay, got %+v", label, got)
		}
		return
	}
	if eff.SoftPercent != got.Thresholds.SoftPercent || eff.HardPercent != got.Thresholds.HardPercent {
		t.Errorf("%s: enabled eff thresholds (%d, %d) != runtime thresholds %+v", label, eff.SoftPercent, eff.HardPercent, got.Thresholds)
	}
	if time.Duration(eff.IdleDelaySeconds)*time.Second != got.IdleSummarize.Delay {
		t.Errorf("%s: enabled eff IdleDelaySeconds %d != runtime %v", label, eff.IdleDelaySeconds, got.IdleSummarize.Delay)
	}
}

func effectiveParityOverrideCases() []config.ModelCompressionOverride {
	return []config.ModelCompressionOverride{
		{},
		{Enabled: parityBoolPtr(true)},
		{Enabled: parityBoolPtr(false)},
		{Enabled: parityBoolPtr(false), Thresholds: config.CompressionThresholdsConfig{HardPercent: 20}},
		{Thresholds: config.CompressionThresholdsConfig{HardPercent: 88}},
		{Thresholds: config.CompressionThresholdsConfig{SoftPercent: 35, TriggerPercent: 65}},
		{ThresholdPercent: 55, Strategies: config.CompressionLayerStrategiesConfig{Hard: "hybrid"}, Strategy: "selective"},
		{Thresholds: config.CompressionThresholdsConfig{HardPercent: -1, SoftPercent: -1}, Strategy: "tool_elision", MaxTokens: 32768},
		{Strategy: "selective", CacheGate: "off", PreserveRecentTurns: 5, IdleSummarize: config.IdleSummarizeSettings{TriggerPercent: parityIntPtr(0), DelaySeconds: parityIntPtr(0)}},
		{CacheGate: "on", Strategies: config.CompressionLayerStrategiesConfig{Soft: "summarize", Trigger: "fresh_window"}, IdleSummarize: config.IdleSummarizeSettings{DelaySeconds: parityIntPtr(45)}},
	}
}

func parityBoolPtr(v bool) *bool { return &v }
func parityIntPtr(v int) *int    { return &v }

func assertOverlayMatchesMerge(t *testing.T, cfg *config.Config, inputModel string, ov compressionOverlay, m config.MergedCompression) {
	t.Helper()
	if ov.maxTokens != m.MaxTokens || ov.strategy != m.Strategy || ov.preserveRecentTurns != m.PreserveRecentTurns ||
		ov.thresholds != m.Thresholds || ov.strategies != m.Strategies || ov.cacheGate != m.CacheGate ||
		ov.legacyTrigger != m.LegacyTrigger {
		t.Errorf("%s overlayCompressionForModel %+v != MergeForModel %+v", parityCaseLabel(cfg, inputModel), ov, m)
	}
	if ov.idleSummarize.TriggerPercentValue() != m.IdleSummarize.TriggerPercentValue() ||
		ov.idleSummarize.DelaySecondsValue() != m.IdleSummarize.DelaySecondsValue() {
		t.Errorf("%s overlay idle %+v != merge idle %+v", parityCaseLabel(cfg, inputModel), ov.idleSummarize, m.IdleSummarize)
	}
}

func runEffectiveParityCase(t *testing.T, cfg *config.Config, inputModel string) {
	t.Helper()
	am := NewAgentManager(cfg, nil, nil, nil, nil, "")
	got := am.buildCompressionConfig(cfg, inputModel, 32768)
	want := preRefactorBuildCompressionConfig(cfg, inputModel)
	modelKey := compressionModelConfigID(cfg, inputModel)
	assertAgenticCompressionEqual(t, cfg, inputModel, got, want)
	eff := cfg.EffectiveCompressionForModel(modelKey)
	assertEffectiveAgreesWithRuntime(t, cfg, inputModel, eff, cfg.ContextCompression, got)
	assertOverlayMatchesMerge(t, cfg, inputModel, overlayCompressionForModel(cfg.ContextCompression, modelKey), cfg.ContextCompression.MergeForModel(modelKey))
}

type parityThresholdCase struct {
	legacy     int
	thresholds config.CompressionThresholdsConfig
	pressure   int
}

func parityBaseConfigs() []*config.Config {
	enabledValues := []*bool{nil, parityBoolPtr(true), parityBoolPtr(false)}
	thCases := []parityThresholdCase{
		{0, config.CompressionThresholdsConfig{}, 0},
		{0, config.CompressionThresholdsConfig{HardPercent: 95}, 0},
		{0, config.CompressionThresholdsConfig{TriggerPercent: 80}, 85},
		{70, config.CompressionThresholdsConfig{TriggerPercent: 80}, 85},
		{0, config.CompressionThresholdsConfig{}, 85},
		{-25, config.CompressionThresholdsConfig{SoftPercent: 45, TriggerPercent: -40}, -15},
	}
	var out []*config.Config
	for _, en := range enabledValues {
		for _, th := range thCases {
			out = append(out, &config.Config{
				Models: []config.ModelConfig{{ID: "m1", Model: "wire-m1"}},
				Execution: config.ExecutionConfig{
					TokenCritical: th.pressure,
				},
				ContextCompression: config.ContextCompressionConfig{
					Enabled:          en,
					ThresholdPercent: th.legacy,
					Thresholds:       th.thresholds,
					OnContextError:   true,
					OnErrorStrategy:  "hybrid",
				},
			})
		}
	}
	return out
}

func expandParityStrategies(bases []*config.Config) []*config.Config {
	strats := []config.CompressionLayerStrategiesConfig{
		{},
		{Soft: "", Trigger: "selective", Hard: ""},
		{Soft: "hybrid", Trigger: "tool_elision", Hard: "fresh_window"},
		{Soft: "summarize", Hard: "micro"},
	}
	legacyStrategies := []string{"", "micro", "selective"}
	var out []*config.Config
	for _, base := range bases {
		for _, s := range strats {
			for _, ls := range legacyStrategies {
				clone := *base
				clone.ContextCompression.Strategies = s
				clone.ContextCompression.Strategy = ls
				out = append(out, &clone)
			}
		}
	}
	return out
}

func expandParityScalarsAndOverrides(bases []*config.Config) []*config.Config {
	gates := [][2]int{{0, 0}, {1, 4}, {2, 0}, {0, 7}}
	gateNames := []string{"", "on", "off"}
	overrides := effectiveParityOverrideCases()
	var out []*config.Config
	for _, base := range bases {
		for gi, g := range gates {
			for oi, ov := range overrides {
				clone := *base
				clone.ContextCompression.MaxTokens = 0
				if (gi+oi)%2 == 1 {
					clone.ContextCompression.MaxTokens = 65536
				}
				clone.ContextCompression.CacheGate = gateNames[g[0]]
				clone.ContextCompression.PreserveRecentTurns = g[1]
				clone.ContextCompression.OnContextError = oi%2 == 0
				clone.ContextCompression.PerModel = map[string]config.ModelCompressionOverride{"m1": ov}
				out = append(out, &clone)
			}
		}
	}
	return out
}

func TestBuildCompressionConfig_EffectiveResolverCombinatorialParity(t *testing.T) {
	configs := expandParityScalarsAndOverrides(expandParityStrategies(parityBaseConfigs()))
	inputModels := []string{"m1", "wire-m1", "absent-model", ""}
	start := time.Now()
	for i, cfg := range configs {
		runEffectiveParityCase(t, cfg, inputModels[i%len(inputModels)])
	}
	elapsed := time.Since(start)
	t.Logf("combinatorial parity sweep: %d cases in %s", len(configs), elapsed)
	if len(configs) < 1000 {
		t.Fatalf("sweep too small: %d cases", len(configs))
	}
}

// TestEffectiveCompressionForModel_GlobalAndModelViewEdgeCases pins explicit
// global-view (modelID == "") and unknown-model runtime agreement alongside
// buildCompressionConfig.
func TestEffectiveCompressionForModel_GlobalAndModelViewEdgeCases(t *testing.T) {
	for _, tc := range []struct {
		name      string
		input     string
		globalOff bool
	}{
		{"global view enabled", "", false},
		{"global view disabled", "", true},
		{"unknown model enabled", "unknown", false},
		{"unknown model disabled", "unknown", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{
				ContextCompression: config.ContextCompressionConfig{
					Enabled:    parityBoolPtr(!tc.globalOff),
					Thresholds: config.CompressionThresholdsConfig{SoftPercent: 40, HardPercent: 90},
					PerModel: map[string]config.ModelCompressionOverride{
						"other": {Thresholds: config.CompressionThresholdsConfig{HardPercent: 25}},
					},
				},
			}
			runEffectiveParityCase(t, cfg, tc.input)
			eff := cfg.EffectiveCompressionForModel(tc.input)
			if eff.Enabled == tc.globalOff {
				t.Errorf("Enabled = %v, want %v for global/unknown model view", eff.Enabled, !tc.globalOff)
			}
			if tc.input == "" && eff.HardPercent != 90 {
				t.Errorf("global view HardPercent = %d, want 90 (never borrow other model's override)", eff.HardPercent)
			}
		})
	}
}
