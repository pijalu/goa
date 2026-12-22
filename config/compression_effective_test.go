// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"testing"
)

func intPtrVal(v int) *int { return &v }

func effBase() EffectiveCompression {
	return EffectiveCompression{
		Enabled:             true,
		SoftStrategy:        AgenticCompressionMicro,
		HardStrategy:        AgenticCompressionSummarize,
		CacheGate:           "on",
		PreserveRecentTurns: 2,
		IdleTriggerPercent:  10,
		IdleDelaySeconds:    240,
	}
}

func expEff(mutate func(*EffectiveCompression)) EffectiveCompression {
	e := effBase()
	if mutate != nil {
		mutate(&e)
	}
	return e
}

type effectiveCase struct {
	name      string
	globalCC  ContextCompressionConfig
	tokenCrit int
	modelID   string
	want      EffectiveCompression
}

func (tc effectiveCase) withOverride(o ModelCompressionOverride) effectiveCase {
	if tc.globalCC.PerModel == nil {
		tc.globalCC.PerModel = map[string]ModelCompressionOverride{}
	}
	id := tc.modelID
	if id == "" {
		id = "m1"
		tc.modelID = id
	}
	tc.globalCC.PerModel[id] = o
	return tc
}

func assertEffectiveEqual(t *testing.T, got, want EffectiveCompression) {
	t.Helper()
	fields := []struct {
		name      string
		got, want any
	}{
		{"Enabled", got.Enabled, want.Enabled},
		{"EnabledViaCeilingOptIn", got.EnabledViaCeilingOptIn, want.EnabledViaCeilingOptIn},
		{"MaxTokens", got.MaxTokens, want.MaxTokens},
		{"SoftPercent", got.SoftPercent, want.SoftPercent},
		{"HardPercent", got.HardPercent, want.HardPercent},
		{"SoftStrategy", got.SoftStrategy, want.SoftStrategy},
		{"HardStrategy", got.HardStrategy, want.HardStrategy},
		{"TriggerPercent", got.TriggerPercent, want.TriggerPercent},
		{"LegacyThresholdPercent", got.LegacyThresholdPercent, want.LegacyThresholdPercent},
		{"CacheGate", got.CacheGate, want.CacheGate},
		{"PreserveRecentTurns", got.PreserveRecentTurns, want.PreserveRecentTurns},
		{"IdleTriggerPercent", got.IdleTriggerPercent, want.IdleTriggerPercent},
		{"IdleDelaySeconds", got.IdleDelaySeconds, want.IdleDelaySeconds},
		{"TokenCriticalFallback", got.TokenCriticalFallback, want.TokenCriticalFallback},
	}
	for _, f := range fields {
		if f.got != f.want {
			t.Errorf("%s = %v, want %v", f.name, f.got, f.want)
		}
	}
}

func effectiveEnableCases() []effectiveCase {
	mk := func(name string, globalEnabled *bool, o *ModelCompressionOverride, wantEnabled, viaOptIn bool, tweak func(*EffectiveCompression)) effectiveCase {
		tc := effectiveCase{
			name:     name,
			globalCC: ContextCompressionConfig{Enabled: globalEnabled},
			modelID:  "m1",
			want: expEff(func(e *EffectiveCompression) {
				e.Enabled = wantEnabled
				e.EnabledViaCeilingOptIn = viaOptIn
				if tweak != nil {
					tweak(e)
				}
			}),
		}
		if o != nil {
			tc = tc.withOverride(*o)
		}
		return tc
	}
	ov := func(o ModelCompressionOverride) *ModelCompressionOverride { return &o }
	return []effectiveCase{
		mk("global nil default on, no override", nil, nil, true, false, nil),
		mk("global true explicit, no override", boolPtr(true), nil, true, false, nil),
		mk("global false, no override", boolPtr(false), nil, false, false, nil),
		mk("global true, override without enabled inherits on", boolPtr(true), ov(ModelCompressionOverride{MaxTokens: 8192}), true, false, func(e *EffectiveCompression) { e.MaxTokens = 8192 }),
		mk("global false, override without threshold or enabled stays off", boolPtr(false), ov(ModelCompressionOverride{MaxTokens: 8192}), false, false, func(e *EffectiveCompression) { e.MaxTokens = 8192 }),
		mk("global true, per-model explicit false wins", boolPtr(true), ov(ModelCompressionOverride{Enabled: boolPtr(false)}), false, false, nil),
		mk("global false, per-model explicit true wins", boolPtr(false), ov(ModelCompressionOverride{Enabled: boolPtr(true)}), true, false, nil),
	}
}

func effectiveCeilingOptInCases() []effectiveCase {
	mk := func(name string, globalEnabled bool, o ModelCompressionOverride, wantEnabled, viaOptIn bool, tweak func(*EffectiveCompression)) effectiveCase {
		return effectiveCase{
			name:     name,
			globalCC: ContextCompressionConfig{Enabled: boolPtr(globalEnabled)},
			modelID:  "m1",
			want: expEff(func(e *EffectiveCompression) {
				e.Enabled = wantEnabled
				e.EnabledViaCeilingOptIn = viaOptIn
				if tweak != nil {
					tweak(e)
				}
			}),
		}.withOverride(o)
	}
	return []effectiveCase{
		mk("global false + soft_percent opt-in", false, ModelCompressionOverride{Thresholds: CompressionThresholdsConfig{SoftPercent: 40}}, true, true, func(e *EffectiveCompression) { e.SoftPercent = 40 }),
		mk("global false + trigger_percent opt-in", false, ModelCompressionOverride{Thresholds: CompressionThresholdsConfig{TriggerPercent: 55}}, true, true, func(e *EffectiveCompression) { e.TriggerPercent = 55; e.HardPercent = 55 }),
		mk("global false + hard_percent opt-in", false, ModelCompressionOverride{Thresholds: CompressionThresholdsConfig{HardPercent: 90}}, true, true, func(e *EffectiveCompression) { e.HardPercent = 90 }),
		mk("global false + legacy threshold_percent opt-in", false, ModelCompressionOverride{ThresholdPercent: 60}, true, true, func(e *EffectiveCompression) { e.LegacyThresholdPercent = 60; e.HardPercent = 60 }),
		mk("global false + negative soft_percent still non-zero opt-in", false, ModelCompressionOverride{Thresholds: CompressionThresholdsConfig{SoftPercent: -5}}, true, true, func(e *EffectiveCompression) { e.SoftPercent = -5 }),
		mk("global false + max_tokens alone is not ceiling opt-in", false, ModelCompressionOverride{MaxTokens: 8192}, false, false, func(e *EffectiveCompression) { e.MaxTokens = 8192 }),
		mk("global false + cache_gate alone is not ceiling opt-in", false, ModelCompressionOverride{CacheGate: "off"}, false, false, func(e *EffectiveCompression) { e.CacheGate = "off" }),
		mk("global false + idle delay alone is not ceiling opt-in", false, ModelCompressionOverride{IdleSummarize: IdleSummarizeSettings{DelaySeconds: intPtrVal(60)}}, false, false, func(e *EffectiveCompression) { e.IdleDelaySeconds = 60 }),
		mk("global true + override without enabled not ceiling opt-in", true, ModelCompressionOverride{Thresholds: CompressionThresholdsConfig{HardPercent: 90}}, true, false, func(e *EffectiveCompression) { e.HardPercent = 90 }),
		mk("global false + explicit enabled true with threshold is not ceiling opt-in", false, ModelCompressionOverride{Enabled: boolPtr(true), Thresholds: CompressionThresholdsConfig{HardPercent: 90}}, true, false, func(e *EffectiveCompression) { e.HardPercent = 90 }),
		mk("global true + explicit enabled false beats stated threshold", true, ModelCompressionOverride{Enabled: boolPtr(false), Thresholds: CompressionThresholdsConfig{HardPercent: 20}}, false, false, func(e *EffectiveCompression) { e.HardPercent = 20 }),
		mk("global false + explicit enabled false beats stated threshold", false, ModelCompressionOverride{Enabled: boolPtr(false), Thresholds: CompressionThresholdsConfig{HardPercent: 20}}, false, false, func(e *EffectiveCompression) { e.HardPercent = 20 }),
	}
}

func effectiveStrategyCases() []effectiveCase {
	mk := func(name string, cc ContextCompressionConfig, o ModelCompressionOverride, soft, hard string) effectiveCase {
		tc := effectiveCase{
			name:     name,
			globalCC: cc,
			modelID:  "m1",
			want:     expEff(func(e *EffectiveCompression) { e.SoftStrategy = soft; e.HardStrategy = hard }),
		}
		if o != (ModelCompressionOverride{}) {
			tc = tc.withOverride(o)
		}
		return tc
	}
	return []effectiveCase{
		mk("defaults micro and summarize", ContextCompressionConfig{}, ModelCompressionOverride{}, AgenticCompressionMicro, AgenticCompressionSummarize),
		mk("legacy strategies.trigger is never consumed", ContextCompressionConfig{
			Strategies: CompressionLayerStrategiesConfig{Trigger: AgenticCompressionSelective},
		}, ModelCompressionOverride{
			Strategies: CompressionLayerStrategiesConfig{Trigger: AgenticCompressionFreshWindow},
		}, AgenticCompressionMicro, AgenticCompressionSummarize),
		mk("global Strategy feeds hard fallback", ContextCompressionConfig{
			Strategy: AgenticCompressionToolElision,
		}, ModelCompressionOverride{}, AgenticCompressionMicro, AgenticCompressionToolElision),
		mk("global strategies.hard beats global Strategy", ContextCompressionConfig{
			Strategy:   AgenticCompressionToolElision,
			Strategies: CompressionLayerStrategiesConfig{Hard: AgenticCompressionHybrid},
		}, ModelCompressionOverride{}, AgenticCompressionMicro, AgenticCompressionHybrid),
		mk("per-model legacy strategy beats global Strategy when strategies.hard unset", ContextCompressionConfig{
			Strategy: AgenticCompressionToolElision,
		}, ModelCompressionOverride{Strategy: AgenticCompressionSelective}, AgenticCompressionMicro, AgenticCompressionSelective),
		mk("global strategies.hard beats per-model legacy strategy", ContextCompressionConfig{
			Strategy:   AgenticCompressionToolElision,
			Strategies: CompressionLayerStrategiesConfig{Hard: AgenticCompressionHybrid},
		}, ModelCompressionOverride{Strategy: AgenticCompressionSelective}, AgenticCompressionMicro, AgenticCompressionHybrid),
		mk("per-model strategies.hard beats per-model strategy and globals", ContextCompressionConfig{
			Strategy:   AgenticCompressionToolElision,
			Strategies: CompressionLayerStrategiesConfig{Hard: AgenticCompressionHybrid},
		}, ModelCompressionOverride{
			Strategy:   AgenticCompressionSelective,
			Strategies: CompressionLayerStrategiesConfig{Hard: AgenticCompressionFreshWindow},
		}, AgenticCompressionMicro, AgenticCompressionFreshWindow),
		mk("legacy Strategy never feeds soft layer", ContextCompressionConfig{
			Strategy: AgenticCompressionToolElision,
		}, ModelCompressionOverride{Strategy: AgenticCompressionSelective}, AgenticCompressionMicro, AgenticCompressionSelective),
		mk("soft strategy merge per-model over global", ContextCompressionConfig{
			Strategies: CompressionLayerStrategiesConfig{Soft: AgenticCompressionHybrid},
		}, ModelCompressionOverride{
			Strategies: CompressionLayerStrategiesConfig{Soft: AgenticCompressionSelective},
		}, AgenticCompressionSelective, AgenticCompressionSummarize),
	}
}

func effectiveThresholdAndTokenCriticalCases() []effectiveCase {
	mk := func(name string, cc ContextCompressionConfig, tokenCrit int, o ModelCompressionOverride, soft, hard, trig, legacy int, tcFallback bool) effectiveCase {
		tc := effectiveCase{
			name:      name,
			globalCC:  cc,
			tokenCrit: tokenCrit,
			modelID:   "m1",
			want: expEff(func(e *EffectiveCompression) {
				e.SoftPercent = soft
				e.HardPercent = hard
				e.TriggerPercent = trig
				e.LegacyThresholdPercent = legacy
				e.TokenCriticalFallback = tcFallback
			}),
		}
		if o != (ModelCompressionOverride{}) {
			tc = tc.withOverride(o)
		}
		return tc
	}
	cases := []effectiveCase{
		mk("explicit hard_percent wins all fallbacks", ContextCompressionConfig{
			ThresholdPercent: 70,
			Thresholds:       CompressionThresholdsConfig{SoftPercent: 60, TriggerPercent: 55, HardPercent: 95},
		}, 85, ModelCompressionOverride{}, 60, 95, 55, 70, false),
		mk("legacy threshold_percent beats trigger_percent when hard is 0", ContextCompressionConfig{
			ThresholdPercent: 70,
			Thresholds:       CompressionThresholdsConfig{TriggerPercent: 55},
		}, 85, ModelCompressionOverride{}, 0, 70, 55, 70, false),
		mk("per-model threshold_percent overrides global threshold_percent", ContextCompressionConfig{
			ThresholdPercent: 70,
		}, 85, ModelCompressionOverride{ThresholdPercent: 65}, 0, 65, 0, 65, false),
		mk("trigger_percent beats TokenCritical when hard and legacy are 0", ContextCompressionConfig{
			Thresholds: CompressionThresholdsConfig{TriggerPercent: 55},
		}, 85, ModelCompressionOverride{}, 0, 55, 55, 0, false),
		mk("TokenCritical fallback when all else zero", ContextCompressionConfig{}, 85, ModelCompressionOverride{}, 0, 85, 0, 0, true),
		mk("per-model hard_percent zero inherits global zero then TokenCritical", ContextCompressionConfig{}, 88,
			ModelCompressionOverride{Thresholds: CompressionThresholdsConfig{HardPercent: 0}}, 0, 88, 0, 0, true),
		mk("negative TokenCritical ignored", ContextCompressionConfig{}, -85, ModelCompressionOverride{}, 0, 0, 0, 0, false),
		mk("negative per-model hard_percent opt-out survives legacy trigger and TokenCritical", ContextCompressionConfig{
			ThresholdPercent: 70,
			Thresholds:       CompressionThresholdsConfig{TriggerPercent: 55, HardPercent: 95},
		}, 85, ModelCompressionOverride{Thresholds: CompressionThresholdsConfig{HardPercent: -1}}, 0, -1, 55, 70, false),
		mk("negative legacy threshold_percent skipped by >0 fold then trigger_percent wins", ContextCompressionConfig{
			ThresholdPercent: -30,
			Thresholds:       CompressionThresholdsConfig{TriggerPercent: 55},
		}, 85, ModelCompressionOverride{}, 0, 55, 55, -30, false),
		mk("negative trigger_percent skipped by >0 fold then TokenCritical wins", ContextCompressionConfig{
			Thresholds: CompressionThresholdsConfig{TriggerPercent: -40},
		}, 88, ModelCompressionOverride{}, 0, 88, -40, 0, true),
		mk("negative per-model soft_percent overrides positive global soft", ContextCompressionConfig{
			Thresholds: CompressionThresholdsConfig{SoftPercent: 50},
		}, 0, ModelCompressionOverride{Thresholds: CompressionThresholdsConfig{SoftPercent: -20}}, -20, 0, 0, 0, false),
		mk("global Enabled false overridden by per-model Enabled true reports folded values", ContextCompressionConfig{
			Enabled:    boolPtr(false),
			Thresholds: CompressionThresholdsConfig{SoftPercent: 30},
		}, 80, ModelCompressionOverride{Enabled: boolPtr(true)}, 30, 80, 0, 0, true),
	}
	tcDisabled := mk("Enabled false still reports folded TokenCritical value (runtime zeroes separately)", ContextCompressionConfig{
		Enabled: boolPtr(false),
	}, 75, ModelCompressionOverride{}, 0, 75, 0, 0, true)
	tcDisabled.want.Enabled = false
	return append(cases, tcDisabled)
}

func effectiveScalarAndIdleCases() []effectiveCase {
	mk := func(name string, cc ContextCompressionConfig, o *ModelCompressionOverride, mut func(*EffectiveCompression)) effectiveCase {
		tc := effectiveCase{name: name, globalCC: cc, modelID: "m1", want: expEff(mut)}
		if o != nil {
			tc = tc.withOverride(*o)
		}
		return tc
	}
	ov := func(o ModelCompressionOverride) *ModelCompressionOverride { return &o }
	return []effectiveCase{
		mk("cache gate empty inherits on", ContextCompressionConfig{}, nil, nil),
		mk("cache gate per-model off over global on", ContextCompressionConfig{CacheGate: "on"}, ov(ModelCompressionOverride{CacheGate: "off"}), func(e *EffectiveCompression) { e.CacheGate = "off" }),
		mk("cache gate per-model on over global off", ContextCompressionConfig{CacheGate: "off"}, ov(ModelCompressionOverride{CacheGate: "on"}), nil),
		mk("cache gate empty per-model inherits global off", ContextCompressionConfig{CacheGate: "off"}, ov(ModelCompressionOverride{}), func(e *EffectiveCompression) { e.CacheGate = "off" }),
		mk("max_tokens 0 is auto", ContextCompressionConfig{MaxTokens: 0}, nil, nil),
		mk("max_tokens per-model non-zero overrides global", ContextCompressionConfig{MaxTokens: 65536}, ov(ModelCompressionOverride{MaxTokens: 32768}), func(e *EffectiveCompression) { e.MaxTokens = 32768 }),
		mk("max_tokens merge uses !=0 so negative overrides", ContextCompressionConfig{MaxTokens: 65536}, ov(ModelCompressionOverride{MaxTokens: -1}), func(e *EffectiveCompression) { e.MaxTokens = -1 }),
		mk("preserve turns 0 folds to SDK default 2", ContextCompressionConfig{}, nil, nil),
		mk("preserve turns inherits global non-zero", ContextCompressionConfig{PreserveRecentTurns: 4}, nil, func(e *EffectiveCompression) { e.PreserveRecentTurns = 4 }),
		mk("preserve turns per-model non-zero overrides global", ContextCompressionConfig{PreserveRecentTurns: 4}, ov(ModelCompressionOverride{PreserveRecentTurns: 6}), func(e *EffectiveCompression) { e.PreserveRecentTurns = 6 }),
		mk("idle nil inherits 10 and 240 defaults", ContextCompressionConfig{}, nil, nil),
		mk("idle partial per-model pointer inherits global other pointer", ContextCompressionConfig{
			IdleSummarize: IdleSummarizeSettings{TriggerPercent: intPtrVal(25), DelaySeconds: intPtrVal(120)},
		}, ov(ModelCompressionOverride{IdleSummarize: IdleSummarizeSettings{DelaySeconds: intPtrVal(0)}}), func(e *EffectiveCompression) {
			e.IdleTriggerPercent = 25
			e.IdleDelaySeconds = 0
		}),
		mk("idle per-model explicit zero trigger is not default 10", ContextCompressionConfig{}, ov(ModelCompressionOverride{
			IdleSummarize: IdleSummarizeSettings{TriggerPercent: intPtrVal(0)},
		}), func(e *EffectiveCompression) { e.IdleTriggerPercent = 0 }),
		mk("idle explicit global zero stays 0 and inherits per-model", ContextCompressionConfig{
			IdleSummarize: IdleSummarizeSettings{TriggerPercent: intPtrVal(0)},
		}, ov(ModelCompressionOverride{}), func(e *EffectiveCompression) { e.IdleTriggerPercent = 0 }),
		{
			name: "empty modelID is global view ignoring per-model entries",
			globalCC: ContextCompressionConfig{Enabled: boolPtr(false), MaxTokens: 4096, PerModel: map[string]ModelCompressionOverride{
				"m1": {Enabled: boolPtr(true), MaxTokens: 99999, Thresholds: CompressionThresholdsConfig{HardPercent: 80}},
			}},
			modelID: "",
			want:    expEff(func(e *EffectiveCompression) { e.Enabled = false; e.MaxTokens = 4096 }),
		},
		{
			name: "unknown modelID gets global view",
			globalCC: ContextCompressionConfig{MaxTokens: 4096, PerModel: map[string]ModelCompressionOverride{
				"other": {MaxTokens: 99999},
			}},
			modelID: "m1",
			want:    expEff(func(e *EffectiveCompression) { e.MaxTokens = 4096 }),
		},
	}
}

func TestEffectiveCompressionForModel_Matrix(t *testing.T) {
	all := append([]effectiveCase{}, effectiveEnableCases()...)
	all = append(all, effectiveCeilingOptInCases()...)
	all = append(all, effectiveStrategyCases()...)
	all = append(all, effectiveThresholdAndTokenCriticalCases()...)
	all = append(all, effectiveScalarAndIdleCases()...)

	for _, tc := range all {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &Config{ContextCompression: tc.globalCC, Execution: ExecutionConfig{TokenCritical: tc.tokenCrit}}
			got := cfg.EffectiveCompressionForModel(tc.modelID)
			assertEffectiveEqual(t, got, tc.want)
		})
	}

	t.Run("nil receiver does not panic", func(t *testing.T) {
		var cfg *Config
		got := cfg.EffectiveCompressionForModel("m1")
		assertEffectiveEqual(t, got, effBase())
	})
}

func TestMergeForModel_RawMergeBeforeDefaultFolds(t *testing.T) {
	cc := ContextCompressionConfig{
		MaxTokens:           65536,
		PreserveRecentTurns: 0,
		CacheGate:           "",
		Thresholds:          CompressionThresholdsConfig{SoftPercent: 50, TriggerPercent: 60, HardPercent: 90},
		Strategies:          CompressionLayerStrategiesConfig{Soft: "", Hard: "", Trigger: AgenticCompressionSelective},
		Strategy:            AgenticCompressionSummarize,
		PerModel: map[string]ModelCompressionOverride{
			"m1": {
				MaxTokens:           0,
				PreserveRecentTurns: 5,
				CacheGate:           "off",
				Thresholds:          CompressionThresholdsConfig{SoftPercent: 0, TriggerPercent: 65, HardPercent: -1},
				Strategies:          CompressionLayerStrategiesConfig{Soft: AgenticCompressionHybrid, Trigger: AgenticCompressionHybrid},
			},
			"": {MaxTokens: 12345}, // ignored for empty modelID (global view)
		},
	}
	m := cc.MergeForModel("m1")
	checks := []struct {
		name      string
		got, want any
	}{
		{"merged MaxTokens", m.MaxTokens, 65536},
		{"merged PreserveRecentTurns", m.PreserveRecentTurns, 5},
		{"merged CacheGate", m.CacheGate, "off"},
		{"merged Strategy", m.Strategy, AgenticCompressionSummarize},
		{"merged SoftPercent", m.Thresholds.SoftPercent, 50},
		{"merged TriggerPercent", m.Thresholds.TriggerPercent, 65},
		{"merged HardPercent", m.Thresholds.HardPercent, -1},
		{"merged Strategies.Soft", m.Strategies.Soft, AgenticCompressionHybrid},
		{"merged Strategies.Hard", m.Strategies.Hard, ""},
		{"merged Strategies.Trigger", m.Strategies.Trigger, AgenticCompressionHybrid},
		{"merged LegacyTrigger", m.LegacyTrigger, 0},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}

	assertRawGlobalMergesUnfolded(t, cc)
	assertDefaultCompressionFolds(t)
	assertFirstNonEmptyStringSkipsEmpty(t)
}

func isRawGlobalMergeUnfolded(raw MergedCompression) bool {
	return raw.MaxTokens == 65536 && raw.PreserveRecentTurns == 0 && raw.Strategies.Soft == "" && raw.Thresholds.TriggerPercent == 60
}

func assertRawGlobalMergesUnfolded(t *testing.T, cc ContextCompressionConfig) {
	t.Helper()
	for _, raw := range []MergedCompression{cc.MergeForModel(""), cc.MergeForModel("absent-model")} {
		if !isRawGlobalMergeUnfolded(raw) {
			t.Errorf("empty/absent modelID must return raw globals before folds: %+v", raw)
		}
	}
}

func assertDefaultCompressionFolds(t *testing.T) {
	t.Helper()
	// EffectiveCompression applies display defaults on the same merges.
	cfg := &Config{ContextCompression: ContextCompressionConfig{}}
	eff := cfg.EffectiveCompressionForModel("m1")
	if eff.PreserveRecentTurns != 2 || eff.SoftStrategy != AgenticCompressionMicro || eff.CacheGate != "on" {
		t.Errorf("default folds missing: %+v", eff)
	}
}

func assertFirstNonEmptyStringSkipsEmpty(t *testing.T) {
	t.Helper()
	if got := firstNonEmptyString("", "", "z"); got != "z" {
		t.Errorf("firstNonEmptyString skip-empty = %q, want z", got)
	}
	if got := firstNonEmptyString("", ""); got != "" {
		t.Errorf("firstNonEmptyString all-empty = %q, want empty", got)
	}
}
