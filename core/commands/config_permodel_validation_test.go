// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
)

var allPerModelLayerStrategies = []string{
	"", "tool_elision", "selective", "summarize", "hybrid", "micro", "fresh_window",
}

type perModelLevelCase struct {
	name         string
	value        string
	allowDisable bool
	want         int
	wantErr      bool
}

func TestSetPerModelLevel_Boundaries(t *testing.T) {
	cases := []perModelLevelCase{
		{name: "empty inherits", value: "", allowDisable: true, want: 0},
		{name: "zero inherits", value: "0", allowDisable: true, want: 0},
		{name: "minus one soft disables", value: "-1", allowDisable: true, want: -1},
		{name: "five allowed on soft", value: "5", allowDisable: true, want: 5},
		{name: "ten allowed on soft", value: "10", allowDisable: true, want: 10},
		{name: "ninety five allowed on soft", value: "95", allowDisable: true, want: 95},
		{name: "hundred allowed on soft", value: "100", allowDisable: true, want: 100},
		{name: "empty trigger inherits", value: "", allowDisable: false, want: 0},
		{name: "zero trigger inherits", value: "0", allowDisable: false, want: 0},
		{name: "minus one rejected on trigger", value: "-1", allowDisable: false, wantErr: true},
		{name: "minus one rejected on hard", value: "-1", allowDisable: false, wantErr: true},
		{name: "five allowed on trigger", value: "5", allowDisable: false, want: 5},
		{name: "hundred allowed on hard", value: "100", allowDisable: false, want: 100},
		{name: "minus two rejected", value: "-2", allowDisable: true, wantErr: true},
		{name: "one rejected below min", value: "1", allowDisable: true, wantErr: true},
		{name: "four rejected below min", value: "4", allowDisable: true, wantErr: true},
		{name: "six rejected off step", value: "6", allowDisable: true, wantErr: true},
		{name: "twelve rejected off step", value: "12", allowDisable: true, wantErr: true},
		{name: "ninety nine rejected off step", value: "99", allowDisable: true, wantErr: true},
		{name: "hundred five rejected above max", value: "105", allowDisable: true, wantErr: true},
		{name: "non numeric rejected", value: "abc", allowDisable: true, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { assertPerModelLevelCase(t, tc) })
	}
}

func assertPerModelLevelCase(t *testing.T, tc perModelLevelCase) {
	t.Helper()
	dst := 50
	err := setPerModelLevel(&dst, "thresholds.soft_percent", tc.value, tc.allowDisable)
	if tc.wantErr {
		if err == nil {
			t.Fatalf("setPerModelLevel(%q, allowDisable=%v) expected error, got nil (dst=%d)", tc.value, tc.allowDisable, dst)
		}
		if dst != 50 {
			t.Fatalf("failed setPerModelLevel(%q) mutated dst to %d, want unchanged 50", tc.value, dst)
		}
		return
	}
	if err != nil {
		t.Fatalf("setPerModelLevel(%q, allowDisable=%v) unexpected error: %v", tc.value, tc.allowDisable, err)
	}
	if dst != tc.want {
		t.Fatalf("setPerModelLevel(%q) dst = %d, want %d", tc.value, dst, tc.want)
	}
}

func TestSetPerModelLayerStrategy_AllSixOnEveryLayer(t *testing.T) {
	fields := []string{"strategies.soft", "strategies.trigger", "strategies.hard"}
	for _, field := range fields {
		for _, strategy := range allPerModelLayerStrategies {
			t.Run(field+"="+strategy, func(t *testing.T) {
				assertPerModelLayerStrategyField(t, field, strategy)
			})
		}
	}
}

func assertPerModelLayerStrategyField(t *testing.T, field, strategy string) {
	t.Helper()
	ov := config.ModelCompressionOverride{}
	ov.Strategies.Soft, ov.Strategies.Trigger, ov.Strategies.Hard = "micro", "micro", "micro"
	if err := setPerModelLayerStrategy(&ov, field, strategy); err != nil {
		t.Fatalf("setPerModelLayerStrategy(%s, %q) unexpected error: %v", field, strategy, err)
	}
	got := map[string]string{
		"strategies.soft":    ov.Strategies.Soft,
		"strategies.trigger": ov.Strategies.Trigger,
		"strategies.hard":    ov.Strategies.Hard,
	}
	for f, v := range got {
		want := "micro"
		if f == field {
			want = strategy
		}
		if v != want {
			t.Errorf("%s = %q, want %q", f, v, want)
		}
	}
}

func TestSetPerModelLayerStrategy_CaseAndInvalid(t *testing.T) {
	ov := config.ModelCompressionOverride{Strategies: config.CompressionLayerStrategiesConfig{Soft: "micro"}}
	if err := setPerModelLayerStrategy(&ov, "strategies.soft", "SUMMARIZE"); err != nil {
		t.Fatalf("uppercase SUMMARIZE on soft errored: %v", err)
	}
	if ov.Strategies.Soft != "summarize" {
		t.Fatalf("uppercase SUMMARIZE on soft = %q, want summarize", ov.Strategies.Soft)
	}
	if err := setPerModelLayerStrategy(&ov, "strategies.soft", "bogus"); err == nil {
		t.Fatal("invalid strategy should fail")
	}
	if ov.Strategies.Soft != "summarize" {
		t.Fatalf("invalid strategy mutated soft to %q", ov.Strategies.Soft)
	}
}

func TestApplyPerModelField_NoMutationOnInvalidValue(t *testing.T) {
	trigger := 25
	base := config.ModelCompressionOverride{
		Enabled:  boolPtr(false),
		Strategy: "hybrid",
		Strategies: config.CompressionLayerStrategiesConfig{
			Soft: "micro",
		},
		Thresholds: config.CompressionThresholdsConfig{SoftPercent: 30, TriggerPercent: 60, HardPercent: 90},
		IdleSummarize: config.IdleSummarizeSettings{
			TriggerPercent: &trigger,
		},
	}
	cases := []struct{ field, value string }{
		{"thresholds.soft_percent", "7"},
		{"thresholds.soft_percent", "4"},
		{"thresholds.trigger_percent", "-1"},
		{"thresholds.hard_percent", "-1"},
		{"thresholds.hard_percent", "101"},
		{"strategies.soft", "bogus"},
		{"strategy", "bogus"},
		{"enabled", "maybe"},
		{"idle_summarize.trigger_percent", "-1"},
		{"idle_summarize.delay_seconds", "-5"},
		{"bogus_field", "1"},
	}
	for _, tc := range cases {
		t.Run(tc.field+"="+tc.value, func(t *testing.T) {
			got := base
			got.IdleSummarize.TriggerPercent = intPtrCopy(*base.IdleSummarize.TriggerPercent)
			before := got
			before.IdleSummarize.TriggerPercent = intPtrCopy(*got.IdleSummarize.TriggerPercent)
			if err := applyPerModelField(&got, tc.field, tc.value); err == nil {
				t.Fatalf("applyPerModelField(%s, %q) expected error", tc.field, tc.value)
			}
			if !reflect.DeepEqual(got, before) {
				t.Fatalf("applyPerModelField mutated ov on error: got %+v, want %+v", got, before)
			}
		})
	}
}

func intPtrCopy(v int) *int { return &v }

func TestPerModelIdlePointerSetters_ZeroStaysExplicit(t *testing.T) {
	ov := config.ModelCompressionOverride{}
	if err := applyPerModelField(&ov, "idle_summarize.trigger_percent", "0"); err != nil {
		t.Fatalf("idle trigger 0: %v", err)
	}
	if ov.IdleSummarize.TriggerPercent == nil || *ov.IdleSummarize.TriggerPercent != 0 {
		t.Fatalf("idle trigger 0 must materialize explicit 0 pointer, got %v", ov.IdleSummarize.TriggerPercent)
	}
	if err := applyPerModelField(&ov, "idle_summarize.trigger_percent", ""); err != nil {
		t.Fatalf("idle trigger clear: %v", err)
	}
	if ov.IdleSummarize.TriggerPercent != nil {
		t.Fatalf("idle trigger clear must set nil, got %v", ov.IdleSummarize.TriggerPercent)
	}
}

func TestApplyConfigSet_PerModelAcceptsBoundaries(t *testing.T) {
	cfg := cfgWithModel("qwen")
	ctx, _, _, _ := newMenuTestContext(t, cfg)
	cases := []struct {
		field string
		value string
		get   func(config.ModelCompressionOverride) any
		want  any
	}{
		{"thresholds.soft_percent", "5", func(ov config.ModelCompressionOverride) any { return ov.Thresholds.SoftPercent }, 5},
		{"thresholds.hard_percent", "100", func(ov config.ModelCompressionOverride) any { return ov.Thresholds.HardPercent }, 100},
		{"strategies.soft", "summarize", func(ov config.ModelCompressionOverride) any { return ov.Strategies.Soft }, "summarize"},
		{"strategies.soft", "hybrid", func(ov config.ModelCompressionOverride) any { return ov.Strategies.Soft }, "hybrid"},
		{"strategies.soft", "selective", func(ov config.ModelCompressionOverride) any { return ov.Strategies.Soft }, "selective"},
		{"thresholds.soft_percent", "-1", func(ov config.ModelCompressionOverride) any { return ov.Thresholds.SoftPercent }, -1},
	}
	for _, tc := range cases {
		key := "context_compression.per_model.qwen." + tc.field
		if err := applyConfigSet(*ctx, key, tc.value); err != nil {
			t.Fatalf("applyConfigSet(%s, %s) returned error: %v", key, tc.value, err)
		}
		ov, ok := cfg.ContextCompression.PerModel["qwen"]
		if !ok || tc.get(ov) != tc.want {
			t.Fatalf("applyConfigSet(%s, %s) => %+v (present=%v), want field %v", key, tc.value, ov, ok, tc.want)
		}
	}
}

func TestApplyConfigSet_PerModelSoftRejectionsFlash(t *testing.T) {
	cases := []struct {
		name  string
		key   string
		value string
	}{
		{"soft percent 1 below min", "context_compression.per_model.qwen.thresholds.soft_percent", "1"},
		{"soft percent 3 below min", "context_compression.per_model.qwen.thresholds.soft_percent", "3"},
		{"trigger minus one soft only", "context_compression.per_model.qwen.thresholds.trigger_percent", "-1"},
		{"hard minus one soft only", "context_compression.per_model.qwen.thresholds.hard_percent", "-1"},
		{"hard percent 101 above max", "context_compression.per_model.qwen.thresholds.hard_percent", "101"},
		{"bad setter strategy", "context_compression.per_model.qwen.strategy", "bogus"},
		{"unknown config key", "context_compression.bogus_key", "1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { assertSoftRejectionFlashes(t, tc.key, tc.value) })
	}
}

func assertSoftRejectionFlashes(t *testing.T, key, value string) {
	t.Helper()
	cfg := cfgWithModel("qwen")
	ctx, _, _, _ := newMenuTestContext(t, cfg)
	drainFlashes(t, ctx)
	if err := applyConfigSet(*ctx, key, value); err != nil {
		t.Fatalf("applyConfigSet soft rejection must return nil, got %v", err)
	}
	if len(cfg.ContextCompression.PerModel) != 0 {
		t.Fatalf("soft rejection mutated live PerModel: %+v", cfg.ContextCompression.PerModel)
	}
	joined := strings.Join(drainFlashes(t, ctx), "\n")
	if !strings.Contains(joined, "Rejected") || !strings.Contains(joined, key) {
		t.Fatalf("expected ctx.Flash rejection mentioning %q, got %q", key, joined)
	}
}
