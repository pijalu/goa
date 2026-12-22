// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
)

func TestValidatePerModelFieldValue_Strategies(t *testing.T) {
	allStrategies := []string{"", "tool_elision", "selective", "summarize", "hybrid", "micro", "fresh_window", "SUMMARIZE"}
	for _, field := range []string{"strategies.soft", "strategies.trigger", "strategies.hard"} {
		for _, v := range allStrategies {
			if err := validatePerModelFieldValue(field, v); err != nil {
				t.Errorf("validatePerModelFieldValue(%q, %q) = %v, want nil", field, v, err)
			}
		}
		if err := validatePerModelFieldValue(field, "nope"); err == nil {
			t.Errorf("validatePerModelFieldValue(%q, nope) expected error", field)
		}
	}
}

func TestValidatePerModelFieldValue_Fields(t *testing.T) {
	cases := []struct {
		field   string
		value   string
		wantErr bool
	}{
		{"enabled", "", false},
		{"enabled", "true", false},
		{"enabled", "false", false},
		{"enabled", "on", false},
		{"enabled", "off", false},
		{"enabled", "maybe", true},
		{"strategy", "", false},
		{"strategy", "hybrid", false},
		{"strategy", "fresh_window", false},
		{"strategy", "bogus", true},
		{"thresholds.soft_percent", "", false},
		{"thresholds.soft_percent", "0", false},
		{"thresholds.soft_percent", "-1", false},
		{"thresholds.soft_percent", "5", false},
		{"thresholds.soft_percent", "100", false},
		{"thresholds.soft_percent", "4", true},
		{"thresholds.soft_percent", "7", true},
		{"thresholds.soft_percent", "101", true},
		{"thresholds.trigger_percent", "0", false},
		{"thresholds.trigger_percent", "-1", true},
		{"thresholds.trigger_percent", "5", false},
		{"thresholds.trigger_percent", "100", false},
		{"thresholds.trigger_percent", "63", true},
		{"thresholds.hard_percent", "-1", true},
		{"thresholds.hard_percent", "100", false},
		{"thresholds.hard_percent", "99", true},
		{"max_tokens", "", false},
		{"max_tokens", "0", false},
		{"max_tokens", "8192", false},
		{"max_tokens", "-1", true},
		{"cache_gate", "", false},
		{"cache_gate", "on", false},
		{"cache_gate", "off", false},
		{"cache_gate", "bogus", true},
		{"preserve_recent_turns", "", false},
		{"preserve_recent_turns", "0", false},
		{"preserve_recent_turns", "100", false},
		{"preserve_recent_turns", "-1", true},
		{"preserve_recent_turns", "101", true},
		{"idle_summarize.trigger_percent", "", false},
		{"idle_summarize.trigger_percent", "0", false},
		{"idle_summarize.trigger_percent", "100", false},
		{"idle_summarize.trigger_percent", "-1", true},
		{"idle_summarize.trigger_percent", "101", true},
		{"idle_summarize.delay_seconds", "", false},
		{"idle_summarize.delay_seconds", "0", false},
		{"idle_summarize.delay_seconds", "240", false},
		{"idle_summarize.delay_seconds", "-1", true},
		{"unknown_field", "1", true},
	}
	for _, tc := range cases {
		err := validatePerModelFieldValue(tc.field, tc.value)
		if (err != nil) != tc.wantErr {
			t.Errorf("validatePerModelFieldValue(%q, %q) err = %v, wantErr %v", tc.field, tc.value, err, tc.wantErr)
		}
	}
}

func mustPreviewOK(t *testing.T, cfg *config.Config, key, value string) *config.Config {
	t.Helper()
	cand, err := previewConfigSet(cfg, key, value)
	if err != nil {
		t.Fatalf("previewConfigSet(%s, %s) unexpected error: %v", key, value, err)
	}
	if cand == nil {
		t.Fatalf("previewConfigSet(%s, %s) returned nil candidate with nil error", key, value)
	}
	return cand
}

func mustPreviewErr(t *testing.T, cfg *config.Config, key, value string) error {
	t.Helper()
	cand, err := previewConfigSet(cfg, key, value)
	if err == nil {
		t.Fatalf("previewConfigSet(%s, %s) expected error, got candidate %+v", key, value, cand)
	}
	if cand != nil {
		t.Fatalf("previewConfigSet(%s, %s) returned non-nil candidate on error", key, value)
	}
	return err
}

func TestPreviewConfigSet_NilAndNonCommitting(t *testing.T) {
	if cand, err := previewConfigSet(nil, "context_compression.enabled", "true"); err == nil || cand != nil {
		t.Fatalf("previewConfigSet(nil cfg) = (%v, %v), want (nil, error)", cand, err)
	}

	cfg := cfgWithModel("qwen")
	cfg.ContextCompression.PerModel = map[string]config.ModelCompressionOverride{
		"qwen": {Thresholds: config.CompressionThresholdsConfig{SoftPercent: 30, TriggerPercent: 60, HardPercent: 90}},
	}
	ctx, _, _, bus := newMenuTestContext(t, cfg)
	before := cfg.DeepCopy()

	cand := mustPreviewOK(t, cfg, "context_compression.per_model.qwen.thresholds.soft_percent", "5")
	if cand == cfg {
		t.Fatal("previewConfigSet returned the input config pointer instead of a candidate copy")
	}
	if got := cand.ContextCompression.PerModel["qwen"].Thresholds.SoftPercent; got != 5 {
		t.Fatalf("candidate SoftPercent = %d, want 5", got)
	}
	if got := cand.ContextCompression.PerModel["qwen"].Thresholds.TriggerPercent; got != 60 {
		t.Fatalf("candidate TriggerPercent = %d, want preserved 60", got)
	}
	if !reflect.DeepEqual(cfg, before) {
		t.Fatal("previewConfigSet mutated input cfg")
	}
	if len(drainFlashes(t, ctx)) != 0 {
		t.Fatal("previewConfigSet must not emit flashes on its own")
	}
	select {
	case ev := <-bus.Chat:
		t.Fatalf("unexpected chat event from preview: %+v", ev)
	default:
	}
}

func TestPreviewConfigSet_ExecutionModeDefault(t *testing.T) {
	cfg := cfgWithModel("qwen")
	ctx, _, _, _ := newMenuTestContext(t, cfg)
	before := cfg.DeepCopy()
	cand := mustPreviewOK(t, cfg, "execution.mode", "yolo")
	major := cand.DefaultModeState().Major
	if got := cand.Mode.Defaults[major]; string(got) != "yolo" {
		t.Fatalf("candidate Mode.Defaults[%s] = %q, want yolo", major, got)
	}
	if cfg.Execution.Mode != before.Execution.Mode || len(cfg.Mode.Defaults) != len(before.Mode.Defaults) {
		t.Fatal("previewConfigSet mutated live cfg on execution.mode preview")
	}
	if len(drainFlashes(t, ctx)) != 0 {
		t.Fatal("unexpected flash from preview")
	}
}

func TestPreviewConfigSet_StallPairPolicy(t *testing.T) {
	cfg := cfgWithModel("qwen")
	cfg.Execution.ActivityTimeout = "2m"
	cfg.Execution.ActivityWarnAfter = "1m20s"
	ctx, _, _, _ := newMenuTestContext(t, cfg)

	cand := mustPreviewOK(t, cfg, "execution.activity_timeout", "50s")
	if cand.Execution.ActivityTimeout != "50s" {
		t.Fatalf("candidate ActivityTimeout = %q, want 50s", cand.Execution.ActivityTimeout)
	}
	if cand.Execution.ActivityWarnAfter != "" {
		t.Fatalf("candidate stranded warn lead = %q, want dropped to empty", cand.Execution.ActivityWarnAfter)
	}
	if cfg.Execution.ActivityWarnAfter != "1m20s" || cfg.Execution.ActivityTimeout != "2m" {
		t.Fatalf("preview mutated input cfg stall pair: %q / %q", cfg.Execution.ActivityTimeout, cfg.Execution.ActivityWarnAfter)
	}

	err := mustPreviewErr(t, cfg, "execution.activity_warn_after", "100s")
	if !strings.Contains(err.Error(), "stall") && !strings.Contains(err.Error(), "warn") {
		t.Fatalf("stall refusal error should explain reason, got %q", err.Error())
	}
	if len(drainFlashes(t, ctx)) != 0 {
		t.Fatal("previewConfigSet must not flash on stall refusal")
	}
}

func TestPreviewConfigSet_InvalidCandidates(t *testing.T) {
	cases := []struct{ name, key, value string }{
		{"setter range", "context_compression.per_model.qwen.thresholds.trigger_percent", "63"},
		{"setter soft-only minus one", "context_compression.per_model.qwen.thresholds.trigger_percent", "-1"},
		{"setter bad strategy", "context_compression.per_model.qwen.strategy", "bogus"},
		{"unknown config key", "no.such.key", "1"},
		{"unknown model id", "context_compression.per_model.ghost.strategy", "hybrid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertPreviewRejectedPurely(t, tc.key, tc.value, strings.HasPrefix(tc.name, "setter ") || tc.name == "unknown config key")
		})
	}
}

func assertPreviewRejectedPurely(t *testing.T, key, value string, wantUnwrap bool) {
	t.Helper()
	cfg := cfgWithModel("qwen")
	ctx, _, _, _ := newMenuTestContext(t, cfg)
	before := cfg.DeepCopy()
	err := mustPreviewErr(t, cfg, key, value)
	if wantUnwrap && errors.Unwrap(err) == nil {
		t.Fatalf("setter rejection should unwrap to underlying setter error, got %T: %v", err, err)
	}
	if !reflect.DeepEqual(cfg, before) {
		t.Fatalf("input cfg mutated on rejected preview: %+v", cfg)
	}
	if flashes := drainFlashes(t, ctx); len(flashes) != 0 {
		t.Fatalf("previewConfigSet emitted flashes %v on rejection", flashes)
	}
}

func TestPreviewConfigSet_CrossFieldValidateAndApplyConfigSet(t *testing.T) {
	newCfg := func() *config.Config {
		cfg := cfgWithModel("qwen")
		cfg.ContextCompression.PerModel = map[string]config.ModelCompressionOverride{
			"qwen": {Thresholds: config.CompressionThresholdsConfig{SoftPercent: 30, TriggerPercent: 60, HardPercent: 90}},
		}
		return cfg
	}

	pcfg := newCfg()
	pctx, _, _, _ := newMenuTestContext(t, pcfg)
	mustPreviewErr(t, pcfg, "context_compression.per_model.qwen.thresholds.soft_percent", "80")
	if len(drainFlashes(t, pctx)) != 0 {
		t.Fatal("previewConfigSet flashed on Validate rejection")
	}

	cfg := newCfg()
	ctx, _, _, _ := newMenuTestContext(t, cfg)
	drainFlashes(t, ctx)
	// Validate() rejection via applyConfigSet must still return nil and flash.
	if err := applyConfigSet(*ctx, "context_compression.per_model.qwen.thresholds.soft_percent", "80"); err != nil {
		t.Fatalf("applyConfigSet Validate rejection must return nil, got %v", err)
	}
	if got := cfg.ContextCompression.PerModel["qwen"].Thresholds.SoftPercent; got != 30 {
		t.Fatalf("Validate rejection committed SoftPercent=%d, want unchanged 30", got)
	}
	if flashes := drainFlashes(t, ctx); len(flashes) == 0 {
		t.Fatal("expected refusal flash on Validate rejection")
	}
}
