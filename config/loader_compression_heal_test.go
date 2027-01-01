// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"github.com/pijalu/goa/internal/testenv"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLoadDropsDanglingCompressionModel is the regression test for the bug
// where deleting a model left its context_compression.per_model override
// persisted in config, hard-failing startup validation
// ("context_compression.per_model.<id>: no model with id %q is configured").
// A dangling override can also arise from manual edits across the home/project
// layers, so Load() must heal it (drop + warn) instead of refusing to start.
func TestLoadDropsDanglingCompressionModel(t *testing.T) {
	homeDir, projectDir, cleanup := setupTestConfig(t)
	defer cleanup()
	testenv.Home(t, homeDir)

	// The home config defines one model and overrides for it and for a model
	// (ghost) that no longer exists — the desync the bug produced.
	writeConfig(t, filepath.Join(homeDir, ".goa", "config.yaml"), `
models:
  - id: m1
    provider: p
    model: m1
context_compression:
  enabled: true
  per_model:
    m1:
      strategy: summarize
    ghost:
      strategy: summarize
`)

	cfg, report, err := NewCascadeLoader(projectDir, "", nil).LoadWithReport()
	if err != nil {
		t.Fatalf("LoadWithReport must heal a dangling per_model override, got error: %v", err)
	}
	if len(report.Diagnostics) != 1 || report.Diagnostics[0].Severity != DiagnosticWarning || !strings.Contains(report.Diagnostics[0].Message, `per_model "ghost"`) {
		t.Fatalf("diagnostics = %q, want stale ghost override warning", report.Diagnostics)
	}
	if _, ok := cfg.ContextCompression.PerModel["ghost"]; ok {
		t.Errorf("ghost override survived the heal, per_model = %v", cfg.ContextCompression.PerModel)
	}
	// The override for the surviving model must be untouched.
	if ov := cfg.ContextCompression.PerModel["m1"]; ov.Strategy != "summarize" {
		t.Errorf("m1 override = %+v, want strategy summarize preserved", ov)
	}
}

func TestLoadWithReportCapturesHealingDiagnosticsAsTypedWarnings(t *testing.T) {
	homeDir, projectDir, cleanup := setupTestConfig(t)
	defer cleanup()
	testenv.Home(t, homeDir)
	writeConfig(t, filepath.Join(homeDir, ".goa", "config.yaml"), `
models:
  - id: live
    provider: p
    model: live
context_compression:
  per_model:
    ghost:
      strategy: summarize
execution:
  activity_timeout: 60
`)
	loader := NewCascadeLoader(projectDir, "", nil)
	var captured []Diagnostic
	loader.SetDiagnosticSink(func(d Diagnostic) { captured = append(captured, d) })
	_, report, err := loader.LoadWithReport()
	if err != nil {
		t.Fatalf("LoadWithReport: %v", err)
	}
	if len(report.Diagnostics) != 2 || len(captured) != 2 {
		t.Fatalf("report=%+v sink=%+v, want two diagnostics", report.Diagnostics, captured)
	}
	for i, diagnostic := range report.Diagnostics {
		if diagnostic.Severity != DiagnosticWarning || diagnostic != captured[i] {
			t.Errorf("diagnostic[%d] = %+v, captured %+v; want matching typed warning", i, diagnostic, captured[i])
		}
	}
}

// TestLoadKeepsConfiguredCompressionModel guards the heal against overreach:
// overrides for configured models must be preserved as-is.
func TestLoadKeepsConfiguredCompressionModel(t *testing.T) {
	homeDir, projectDir, cleanup := setupTestConfig(t)
	defer cleanup()
	testenv.Home(t, homeDir)

	writeConfig(t, filepath.Join(homeDir, ".goa", "config.yaml"), `
models:
  - id: m1
    provider: p
    model: m1
context_compression:
  enabled: true
  per_model:
    m1:
      thresholds:
        hard_percent: 90
`)

	cfg, err := NewCascadeLoader(projectDir, "", nil).Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	ov, ok := cfg.ContextCompression.PerModel["m1"]
	if !ok {
		t.Fatalf("m1 override dropped, per_model = %v", cfg.ContextCompression.PerModel)
	}
	if ov.Thresholds.HardPercent != 90 {
		t.Errorf("m1 hard_percent = %d, want 90 preserved", ov.Thresholds.HardPercent)
	}
}

// TestSanitizeDanglingCompressionModelsWarns verifies the heal emits a stderr
// warning naming the dropped model so the user knows why the override is gone.
func TestSanitizeDanglingCompressionModelsWarns(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	orig := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = orig }()

	cfg := &Config{}
	cfg.ContextCompression.PerModel = map[string]ModelCompressionOverride{
		"ghost": {Strategy: "summarize"},
	}
	cfg.sanitizeDanglingCompressionModels(nil)

	w.Close()
	out, _ := io.ReadAll(r)
	if _, ok := cfg.ContextCompression.PerModel["ghost"]; ok {
		t.Errorf("ghost override = %v, want dropped", cfg.ContextCompression.PerModel)
	}
	if !strings.Contains(string(out), "ghost") {
		t.Errorf("warning = %q, want it to name the dropped model", string(out))
	}
}

// TestSanitizeDanglingCompressionModelsEmptyMap verifies the heal is a no-op
// on a config without per-model overrides (nil map iteration).
func TestSanitizeDanglingCompressionModelsEmptyMap(t *testing.T) {
	cfg := &Config{}
	cfg.sanitizeDanglingCompressionModels(nil) // must not panic
	if len(cfg.ContextCompression.PerModel) != 0 {
		t.Errorf("per_model = %v, want untouched", cfg.ContextCompression.PerModel)
	}
}
