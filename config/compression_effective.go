// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

// EffectiveCompression is the resolved per-model compression view shared by
// runtime builders and config menus, so menus never fold global and per-model
// settings differently from the agent runtime.
//
// Precedence follows the runtime model (soft / hard / on-error — there is no
// trigger layer):
//   - Per-model non-zero scalars, non-empty strings and non-nil idle pointers
//     override the global context_compression section; zero/empty values
//     inherit (MergeForModel exposes that raw merge before SDK default folds).
//   - Enabled reports whether proactive compression is active for the model
//     (CompressionEnabledForModel: explicit per-model enabled wins, then global
//     flag with implicit ceiling opt-in). Setting fields such as SoftPercent,
//     HardPercent and IdleDelaySeconds still report their resolved values when
//     Enabled is false; runtime zeroes proactive thresholds and idle delay on
//     disable, while menus show the inherited setting value.
//   - SoftStrategy and HardStrategy are fully defaulted for display (micro and
//     summarize); runtime keeps empty SDK strategy slots empty so SDK defaults
//     apply, which is equivalent.
//   - strategies.trigger is legacy and unconsumed: it is never mapped into
//     SoftStrategy, HardStrategy, or any runtime layer.
type EffectiveCompression struct {
	// Enabled is CompressionEnabledForModel(modelID) — whether proactive
	// compression is active for this model.
	Enabled bool
	// EnabledViaCeilingOptIn is true when Enabled is true only because a
	// per-model entry with Enabled unset states a non-zero ceiling
	// (soft_percent, trigger_percent, hard_percent, or legacy threshold_percent)
	// while the global Enabled flag is off.
	EnabledViaCeilingOptIn bool
	// MaxTokens is the merged compression max_tokens (0 = auto / model runtime
	// context window).
	MaxTokens int
	// SoftPercent is the merged proactive soft-layer percent
	// (thresholds.soft_percent; 0 or negative = off).
	SoftPercent int
	// HardPercent is the resolved proactive hard-layer percent (0 or negative
	// = off). It merges thresholds.hard_percent (per-model non-zero over
	// global); only when that merged value is 0, it folds in precedence order
	// legacy threshold_percent (>0), merged thresholds.trigger_percent (>0),
	// and execution.token_critical (>0). An explicit negative hard_percent is
	// kept as an explicit opt-out and never replaced by a fallback. The SDK's
	// reactive 95% effectiveHard safety net is NOT applied here.
	HardPercent int
	// SoftStrategy is the effective soft-layer strategy (default "micro").
	SoftStrategy string
	// HardStrategy is the effective hard-layer strategy:
	// per-model strategies.hard → global strategies.hard → per-model strategy
	// (legacy alias) → global strategy → "summarize".
	HardStrategy string
	// TriggerPercent is the merged thresholds.trigger_percent knob.
	TriggerPercent int
	// LegacyThresholdPercent is the merged legacy threshold_percent alias
	// (per-model non-zero over global).
	LegacyThresholdPercent int
	// CacheGate is the resolved cache gate ("on" or "off"; empty → "on").
	CacheGate string
	// PreserveRecentTurns is the effective preservation count with the SDK's
	// 0→2 fold applied (matching tool-elision/selective defaults).
	PreserveRecentTurns int
	// IdleTriggerPercent is the merged idle_summarize.trigger_percent value
	// (default 10 when unset; explicit 0 stays 0).
	IdleTriggerPercent int
	// IdleDelaySeconds is the merged idle_summarize.delay_seconds setting value
	// (default 240 when unset; explicit 0 disables). Reported regardless of
	// Enabled so inherit hints show the setting value; runtime zeroes the timer
	// delay when Enabled is false.
	IdleDelaySeconds int
	// TokenCriticalFallback reports whether deprecated execution.token_critical
	// supplied HardPercent (used by runtime for its once-per-process warning).
	TokenCriticalFallback bool
}

// MergedCompression holds the per-model override merged onto the global
// context_compression section before SDK default folds (strategy names still
// empty when unset, PreserveRecentTurns still 0 when unset). Runtime and menu
// resolvers both start from this one merge so field-inheritance rules live in
// exactly one place.
type MergedCompression struct {
	MaxTokens           int
	Strategy            string // legacy whole-config strategy (hard fallback)
	PreserveRecentTurns int    // raw merged; SDK maps 0 -> 2
	Thresholds          CompressionThresholdsConfig
	Strategies          CompressionLayerStrategiesConfig
	CacheGate           string
	LegacyTrigger       int // merged legacy threshold_percent alias
	IdleSummarize       IdleSummarizeSettings
}

// MergeForModel resolves the raw per-model merge over global context_compression.
// Scalar merges use != 0 / != "" and idle merges use non-nil pointers (explicit
// zero pointers override). modelID == "" (or an absent per_model entry) returns
// the raw globals.
func (cc ContextCompressionConfig) MergeForModel(modelID string) MergedCompression {
	m := MergedCompression{
		MaxTokens:           cc.MaxTokens,
		Strategy:            cc.Strategy,
		PreserveRecentTurns: cc.PreserveRecentTurns,
		Thresholds:          cc.Thresholds,
		Strategies:          cc.Strategies,
		CacheGate:           cc.CacheGate,
		LegacyTrigger:       cc.ThresholdPercent,
		IdleSummarize:       cc.IdleSummarize,
	}
	if modelID == "" {
		return m
	}
	o, ok := cc.PerModel[modelID]
	if !ok {
		return m
	}
	mergePerModelScalars(&m, o)
	mergePerModelThresholds(&m.Thresholds, o.Thresholds)
	mergePerModelStrategies(&m.Strategies, o.Strategies)
	mergePerModelIdleSummarize(&m.IdleSummarize, o.IdleSummarize)
	return m
}

func mergePerModelScalars(m *MergedCompression, o ModelCompressionOverride) {
	if o.MaxTokens != 0 {
		m.MaxTokens = o.MaxTokens
	}
	if o.Strategy != "" {
		m.Strategy = o.Strategy
	}
	if o.PreserveRecentTurns != 0 {
		m.PreserveRecentTurns = o.PreserveRecentTurns
	}
	if o.ThresholdPercent != 0 {
		m.LegacyTrigger = o.ThresholdPercent
	}
	if o.CacheGate != "" {
		m.CacheGate = o.CacheGate
	}
}

func mergePerModelThresholds(dst *CompressionThresholdsConfig, o CompressionThresholdsConfig) {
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

func mergePerModelStrategies(dst *CompressionLayerStrategiesConfig, s CompressionLayerStrategiesConfig) {
	if s.Soft != "" {
		dst.Soft = s.Soft
	}
	// Note: strategies.trigger is legacy/unconsumed by runtime (soft/hard only).
	// It is merged here only for MergedCompression struct fidelity.
	if s.Trigger != "" {
		dst.Trigger = s.Trigger
	}
	if s.Hard != "" {
		dst.Hard = s.Hard
	}
}

func mergePerModelIdleSummarize(dst *IdleSummarizeSettings, src IdleSummarizeSettings) {
	if src.TriggerPercent != nil {
		dst.TriggerPercent = src.TriggerPercent
	}
	if src.DelaySeconds != nil {
		dst.DelaySeconds = src.DelaySeconds
	}
}

// EffectiveCompressionForModel resolves the effective compression settings for
// modelID (a per_model / models[].id key; modelID == "" selects the global view).
// Runtime callers holding a wire/API model name map it to models[].id before
// calling. Pure — safe on a nil *Config.
func (c *Config) EffectiveCompressionForModel(modelID string) EffectiveCompression {
	var cc ContextCompressionConfig
	tokenCritical := 0
	if c != nil {
		cc = c.ContextCompression
		tokenCritical = c.Execution.TokenCritical
	}
	m := cc.MergeForModel(modelID)
	enabled := cc.CompressionEnabledForModel(modelID)
	hardPercent, fromTokenCritical := resolveProactiveHardPercent(
		m.Thresholds.HardPercent, m.LegacyTrigger, m.Thresholds.TriggerPercent, tokenCritical)
	return EffectiveCompression{
		Enabled:                enabled,
		EnabledViaCeilingOptIn: enabledViaCeilingOptIn(cc, modelID, enabled),
		MaxTokens:              m.MaxTokens,
		SoftPercent:            m.Thresholds.SoftPercent,
		HardPercent:            hardPercent,
		SoftStrategy:           firstNonEmptyString(m.Strategies.Soft, AgenticCompressionMicro),
		HardStrategy:           firstNonEmptyString(m.Strategies.Hard, m.Strategy, AgenticCompressionSummarize),
		TriggerPercent:         m.Thresholds.TriggerPercent,
		LegacyThresholdPercent: m.LegacyTrigger,
		CacheGate:              normalizeCacheGate(m.CacheGate),
		PreserveRecentTurns:    effectivePreserveTurns(m.PreserveRecentTurns),
		IdleTriggerPercent:     m.IdleSummarize.TriggerPercentValue(),
		IdleDelaySeconds:       m.IdleSummarize.DelaySecondsValue(),
		TokenCriticalFallback:  fromTokenCritical,
	}
}

// enabledViaCeilingOptIn mirrors the implicit-activation branch of
// CompressionEnabledForModel for menus ("on (inherit, ceiling opt-in)").
func enabledViaCeilingOptIn(cc ContextCompressionConfig, modelID string, enabled bool) bool {
	if modelID == "" || !enabled || cc.EnabledValue() {
		return false
	}
	o, ok := cc.PerModel[modelID]
	if !ok || o.Enabled != nil {
		return false
	}
	return overrideStatesThreshold(o)
}

// resolveProactiveHardPercent folds the hard ceiling with the legacy aliases and
// deprecated execution.token_critical fallback, matching the historical
// runtime resolveAgenticThresholds semantics:
// explicit merged hard_percent (!= 0, negative = explicit opt-out) →
// threshold_percent (>0) → trigger_percent (>0) → token_critical (>0) → 0 (off).
func resolveProactiveHardPercent(hard, legacyTrigger, triggerPercent, tokenCritical int) (int, bool) {
	if hard != 0 {
		return hard, false
	}
	if legacyTrigger > 0 {
		return legacyTrigger, false
	}
	if triggerPercent > 0 {
		return triggerPercent, false
	}
	if tokenCritical > 0 {
		return tokenCritical, true
	}
	return 0, false
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func normalizeCacheGate(v string) string {
	if v == "" {
		return "on"
	}
	return v
}

func effectivePreserveTurns(v int) int {
	if v == 0 {
		return 2
	}
	return v
}
