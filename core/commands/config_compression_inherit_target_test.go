// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"testing"

	"github.com/pijalu/goa/config"
)

// TestPerModelFieldClearTargetHintsIgnoreCurrentOverride pins the value promised
// on the "inherit (clear)" picker row and in free-text "empty = inherit <value>"
// prompts: it must be the value inherited AFTER clearing that field's override
// (with all other per-model overrides on the model kept intact), never the
// current override's own value echoed back from the merged effective config.
type perModelClearTargetCase struct {
	name      string
	mutGlobal func(cc *config.ContextCompressionConfig)
	ov        config.ModelCompressionOverride
	field     string
	wantDesc  string // picker inherit (clear) Description ("inherit: <value>")
	wantTitle string // free-text prompt title (non-empty for prompt fields)
}

func TestPerModelFieldClearTargetHintsIgnoreCurrentOverride(t *testing.T) {
	for _, tc := range perModelClearTargetCases() {
		t.Run(tc.name, func(t *testing.T) {
			runPerModelClearTargetCase(t, tc)
		})
	}
}

func runPerModelClearTargetCase(t *testing.T, tc perModelClearTargetCase) {
	t.Helper()
	cfg, _, sr, ir, menu := newPerModelMenuHarness(t)
	cc := config.ContextCompressionConfig{
		Thresholds: config.CompressionThresholdsConfig{SoftPercent: 60, HardPercent: 95},
		Strategies: config.CompressionLayerStrategiesConfig{Soft: "micro", Hard: "hybrid"},
		Strategy:   "selective",
		MaxTokens:  65536,
		CacheGate:  "on",
	}
	if tc.mutGlobal != nil {
		tc.mutGlobal(&cc)
	}
	cfg.ContextCompression = cc
	cfg.ContextCompression.PerModel = map[string]config.ModelCompressionOverride{"qwen": tc.ov}

	openFieldViaEditor(t, menu, sr, "qwen", tc.field)

	if tc.wantTitle != "" {
		if ir.prompt != tc.wantTitle {
			t.Errorf("%s prompt = %q, want %q", tc.field, ir.prompt, tc.wantTitle)
		}
		if ir.current != "" {
			t.Errorf("%s prompt prefill = %q, want empty", tc.field, ir.current)
		}
		return
	}

	if len(sr.options) == 0 || sr.options[0].Label != "inherit (clear)" {
		t.Fatalf("%s first option = %+v, want inherit (clear) row", tc.field, sr.options)
	}
	if got := sr.options[0].Description; got != tc.wantDesc {
		t.Errorf("%s inherit (clear) Description = %q, want %q (override=%q)", tc.field, got, tc.wantDesc, sr.current)
	}
	if got := sr.options[0].CompactDescription; got != tc.wantDesc {
		t.Errorf("%s inherit (clear) CompactDescription = %q, want %q", tc.field, got, tc.wantDesc)
	}
	// With an active override on the field itself, ✓ belongs to that override's
	// row, never to inherit (clear) (YAML alias row uses inheritClearValue).
	if tc.ov.ThresholdPercent == 0 && (sr.current == "" || sr.current == inheritClearValue) {
		t.Errorf("%s current = %q, want non-inherit current while override set", tc.field, sr.current)
	}
}

func perModelClearTargetCases() []perModelClearTargetCase {
	return []perModelClearTargetCase{
		{
			name:     "soft_percent 45 over global 60",
			ov:       config.ModelCompressionOverride{Thresholds: config.CompressionThresholdsConfig{SoftPercent: 45}},
			field:    "thresholds.soft_percent",
			wantDesc: "inherit: 60%",
		},
		{
			name:     "hard_percent 80 over global 95",
			ov:       config.ModelCompressionOverride{Thresholds: config.CompressionThresholdsConfig{HardPercent: 80}},
			field:    "thresholds.hard_percent",
			wantDesc: "inherit: 95%",
		},
		{
			name:     "trigger_percent 50 over global off",
			ov:       config.ModelCompressionOverride{Thresholds: config.CompressionThresholdsConfig{TriggerPercent: 50}},
			field:    "thresholds.trigger_percent",
			wantDesc: "inherit: off",
		},
		{
			name:     "cache_gate off over global on",
			ov:       config.ModelCompressionOverride{CacheGate: "off"},
			field:    "cache_gate",
			wantDesc: "inherit: on",
		},
		{
			name:     "enabled false override over global on",
			ov:       config.ModelCompressionOverride{Enabled: boolPtr(false)},
			field:    "enabled",
			wantDesc: "inherit: on",
		},
		{
			name: "enabled true override over global off",
			mutGlobal: func(cc *config.ContextCompressionConfig) {
				cc.Enabled = boolPtr(false)
			},
			ov:       config.ModelCompressionOverride{Enabled: boolPtr(true)},
			field:    "enabled",
			wantDesc: "inherit: off",
		},
		{
			name: "enabled cleared with other ceiling override still opts in",
			mutGlobal: func(cc *config.ContextCompressionConfig) {
				cc.Enabled = boolPtr(false)
			},
			ov: config.ModelCompressionOverride{
				Enabled:    boolPtr(true),
				Thresholds: config.CompressionThresholdsConfig{SoftPercent: 40},
			},
			field:    "enabled",
			wantDesc: "inherit: on",
		},
		{
			name: "legacy strategy over global strategy fallback",
			mutGlobal: func(cc *config.ContextCompressionConfig) {
				cc.Strategies.Hard = ""
				cc.Strategy = "selective"
			},
			ov:       config.ModelCompressionOverride{Strategy: "hybrid"},
			field:    "strategy",
			wantDesc: "inherit: selective",
		},
		{
			name:     "soft strategy override over global micro",
			ov:       config.ModelCompressionOverride{Strategies: config.CompressionLayerStrategiesConfig{Soft: "tool_elision"}},
			field:    "strategies.soft",
			wantDesc: "inherit: micro",
		},
		{
			name:     "hard strategy override over global hybrid",
			ov:       config.ModelCompressionOverride{Strategies: config.CompressionLayerStrategiesConfig{Hard: "summarize"}},
			field:    "strategies.hard",
			wantDesc: "inherit: hybrid",
		},
		{
			name:     "idle trigger 25 over global default 10",
			ov:       config.ModelCompressionOverride{IdleSummarize: config.IdleSummarizeSettings{TriggerPercent: perModelTestIntPtr(25)}},
			field:    "idle_summarize.trigger_percent",
			wantDesc: "inherit: 10%",
		},
		{
			name:     "idle delay explicit off pointer over global default 240s",
			ov:       config.ModelCompressionOverride{IdleSummarize: config.IdleSummarizeSettings{DelaySeconds: perModelTestIntPtr(0)}},
			field:    "idle_summarize.delay_seconds",
			wantDesc: "inherit: 240s",
		},
		{
			name:      "max_tokens 32768 prompt over global 65536",
			ov:        config.ModelCompressionOverride{MaxTokens: 32768},
			field:     "max_tokens",
			wantTitle: "Max tokens for qwen (empty = inherit 65536):",
		},
		{
			name: "max_tokens 32768 prompt over global auto",
			mutGlobal: func(cc *config.ContextCompressionConfig) {
				cc.MaxTokens = 0
			},
			ov:        config.ModelCompressionOverride{MaxTokens: 32768},
			field:     "max_tokens",
			wantTitle: "Max tokens for qwen (empty = inherit auto):",
		},
		{
			name:      "preserve_recent_turns 6 prompt over global SDK fold 2",
			ov:        config.ModelCompressionOverride{PreserveRecentTurns: 6},
			field:     "preserve_recent_turns",
			wantTitle: "Preserve recent turns for qwen (empty = inherit 2):",
		},
		{
			name: "yaml threshold_percent alias leaves non-empty global trigger hint",
			mutGlobal: func(cc *config.ContextCompressionConfig) {
				cc.Thresholds.TriggerPercent = 30
			},
			ov:       config.ModelCompressionOverride{ThresholdPercent: 50},
			field:    "thresholds.trigger_percent",
			wantDesc: "inherit: 30%",
		},
	}
}
