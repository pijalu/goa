// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import "testing"

// Regression for bugs.md "/config tool fixes are not saved / do not survive
// next load": mergeExecution never copied AutoHealToolCalls, so a
// execution.auto_heal_tool_calls value persisted to any layer was silently
// dropped by every merge — /config's "Tool call fixing" toggle reported
// success but reverted on the next launch.
func TestMergeExecution_AutoHealToolCallsSurvivesCascade(t *testing.T) {
	base := &Config{Execution: ExecutionConfig{Mode: "yolo"}}
	overlay := &Config{Execution: ExecutionConfig{AutoHealToolCalls: true}}

	mergeExecution(&base.Execution, &overlay.Execution)

	if !base.Execution.AutoHealToolCalls {
		t.Fatal("mergeExecution dropped AutoHealToolCalls: overlay value lost")
	}
}

// End-to-end through the cascade: SaveHomeField writes the toggle; Load must
// return it (previously the merge dropped it).
func TestSaveHomeField_AutoHealToolCallsSurvivesReload(t *testing.T) {
	home := t.TempDir()
	cl := NewCascadeLoader(t.TempDir(), "", nil)
	cl.homeDir = home

	if err := cl.SaveHomeField([]string{"execution", "auto_heal_tool_calls"}, true); err != nil {
		t.Fatalf("save: %v", err)
	}
	cfg, err := cl.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !cfg.Execution.AutoHealToolCalls {
		t.Fatal("execution.auto_heal_tool_calls=true did not survive reload")
	}

	// And back off.
	if err := cl.SaveHomeField([]string{"execution", "auto_heal_tool_calls"}, false); err != nil {
		t.Fatalf("save off: %v", err)
	}
	cfg2, err := cl.Load()
	if err != nil {
		t.Fatalf("load 2: %v", err)
	}
	if cfg2.Execution.AutoHealToolCalls {
		t.Fatal("execution.auto_heal_tool_calls=false did not survive reload")
	}
}

func mustAutoHealValue(t *testing.T, cl *CascadeLoader, label string) bool {
	t.Helper()
	cfg, rep, err := cl.LoadWithReport()
	if err != nil {
		t.Fatalf("%s: LoadWithReport err=%v", label, err)
	}
	if rep != nil && rep.FallbackErr != nil {
		t.Fatalf("%s: fallback err=%v", label, rep.FallbackErr)
	}
	return cfg.Execution.AutoHealToolCalls
}

func TestAutoHealToolCallsOmittedHomePreservesEmbeddedDefault(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	cl := NewCascadeLoader(proj, "", nil)
	cl.SetHomeDir(home)
	writePersistLayerFixture(t, home+"/.goa/config.yaml", "thinking_levels:\n  coder: high\n")
	if got := mustAutoHealValue(t, cl, "home omits auto_heal_tool_calls"); !got {
		t.Errorf("embedded default auto_heal_tool_calls=true lost when home omits key: got %v, want true", got)
	}
}

func TestAutoHealToolCallsLocalOmissionPreservesProjectPin(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	cl := NewCascadeLoader(proj, "", nil)
	cl.SetHomeDir(home)
	writePersistLayerFixture(t, home+"/.goa/config.yaml", "thinking_levels:\n  coder: high\n")
	writePersistLayerFixture(t, proj+"/.goa/config.yaml", "execution:\n  auto_heal_tool_calls: true\n  activity_timeout: 3m\n")
	writePersistLayerFixture(t, proj+"/.goa/config.local.yaml", "teams:\n  active: crew\n")
	if got := mustAutoHealValue(t, cl, "local omits auto_heal_tool_calls over project true"); !got {
		t.Errorf("project auto_heal_tool_calls=true clobbered by local config.local.yaml omission: got %v, want true", got)
	}

	writePersistLayerFixture(t, proj+"/.goa/config.yaml", "execution:\n  auto_heal_tool_calls: false\n")
	if got := mustAutoHealValue(t, cl, "project explicit false under local omission"); got {
		t.Errorf("project explicit auto_heal_tool_calls=false flipped by omissions: got %v, want false", got)
	}
}
