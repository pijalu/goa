// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"testing"
	"time"

	"github.com/pijalu/goa/config"
)

// TestAgentManager_SubAgentCompressionConfig_PerModelOverlay verifies that a
// sub-agent's compression policy is resolved for ITS model: the global
// idle-summarize timer reaches the agent, a per-model override (keyed by the
// config id) replaces the global values for that model only, and the
// per-model disable is honoured. This is the policy the pool wires through
// CompressionConfigFor so a waiting specialist auto-summarises instead of
// paying a silent cache miss.
//
// Fixture ids are config-local and need no model catalog entry: the overlay
// is keyed by models[].id and the only model lookup is id ↔ wire-name mapping
// inside cfg.Models, so the test is independent of the shipped catalog.
func TestAgentManager_SubAgentCompressionConfig_PerModelOverlay(t *testing.T) {
	delay := func(i int) *int { return &i }
	cfg := &config.Config{
		Models: []config.ModelConfig{
			{ID: "fixture-a", Model: "fixture-a-wire"},
			{ID: "fixture-b", Model: "fixture-b-wire"},
		},
	}
	cfg.ContextCompression.Enabled = boolPtr(true)
	cfg.ContextCompression.IdleSummarize.DelaySeconds = delay(120)
	cfg.ContextCompression.IdleSummarize.TriggerPercent = delay(10)
	cfg.ContextCompression.PerModel = map[string]config.ModelCompressionOverride{
		"fixture-b": {
			MaxTokens:     64000,
			IdleSummarize: config.IdleSummarizeSettings{DelaySeconds: delay(45), TriggerPercent: delay(30)},
		},
	}
	am := NewAgentManager(cfg, nil, nil, nil, nil, "")

	a := am.SubAgentCompressionConfig("fixture-a")
	if a.IdleSummarize.Delay != 120*time.Second {
		t.Errorf("fixture-a idle summarize delay = %s, want 120s (global)", a.IdleSummarize.Delay)
	}
	if a.MaxTokens != 0 {
		t.Errorf("fixture-a MaxTokens = %d, want 0 (no override)", a.MaxTokens)
	}

	b := am.SubAgentCompressionConfig("fixture-b")
	if b.IdleSummarize.Delay != 45*time.Second {
		t.Errorf("fixture-b idle summarize delay = %s, want 45s (per-model override)", b.IdleSummarize.Delay)
	}
	if b.IdleSummarize.TriggerPercent != 30 {
		t.Errorf("fixture-b idle summarize trigger = %d, want 30 (per-model override)", b.IdleSummarize.TriggerPercent)
	}
	if b.MaxTokens != 64000 {
		t.Errorf("fixture-b MaxTokens = %d, want 64000 (per-model override)", b.MaxTokens)
	}

	// A wire model name is mapped back to its config id before the overlay.
	byWire := am.SubAgentCompressionConfig("fixture-b-wire")
	if byWire.MaxTokens != 64000 {
		t.Errorf("wire-name lookup MaxTokens = %d, want 64000 (mapped to fixture-b override)", byWire.MaxTokens)
	}
}

// TestAgentManager_SubAgentCompressionConfig_DisabledForModel pins that an
// explicit per-model enabled:false switches the proactive layers (and the
// idle-summarize timer) off for that model while other models keep them.
func TestAgentManager_SubAgentCompressionConfig_DisabledForModel(t *testing.T) {
	off := false
	delay := 120
	cfg := &config.Config{
		Models: []config.ModelConfig{{ID: "m-off"}, {ID: "m-on"}},
	}
	cfg.ContextCompression.Enabled = boolPtr(true)
	cfg.ContextCompression.IdleSummarize.DelaySeconds = &delay
	cfg.ContextCompression.PerModel = map[string]config.ModelCompressionOverride{
		"m-off": {Enabled: &off},
	}
	am := NewAgentManager(cfg, nil, nil, nil, nil, "")

	if got := am.SubAgentCompressionConfig("m-off").IdleSummarize.Delay; got != 0 {
		t.Errorf("m-off idle summarize delay = %s, want 0 (compression disabled per model)", got)
	}
	if got := am.SubAgentCompressionConfig("m-on").IdleSummarize.Delay; got != 120*time.Second {
		t.Errorf("m-on idle summarize delay = %s, want 120s", got)
	}
}

func boolPtr(b bool) *bool { return &b }
