// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"testing"

	"gopkg.in/yaml.v3"
)

// TestSetBoolFlag_ToolEnabledRecordsExplicitSet verifies that writing a
// tools.enabled.* switch through SetBoolFlag (used by config.SetConfigField for
// /config:set and goa config set) marks the key as explicitly set so a later
// DeepMerge of this config into another layer never drops the override.
func TestSetBoolFlag_ToolEnabledRecordsExplicitSet(t *testing.T) {
	cases := []struct {
		path       string
		initialVal bool
		setVal     bool
		readField  func(c *Config) bool
	}{
		{"tools.enabled.goal", true, false, func(c *Config) bool { return c.Tools.Enabled.Goal }},
		{"tools.enabled.memento", false, true, func(c *Config) bool { return c.Tools.Enabled.Memento }},
		{"tools.enabled.clarify_disabled", false, true, func(c *Config) bool { return c.Tools.Enabled.ClarifyDisabled }},
		{"tools.enabled.webfetch", true, false, func(c *Config) bool { return c.Tools.Enabled.WebFetch }},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			assertSetBoolFlagMerges(t, tc.path, tc.initialVal, tc.setVal, tc.readField)
		})
	}
}

func assertSetBoolFlagMerges(t *testing.T, path string, initialVal, setVal bool, readField func(*Config) bool) {
	t.Helper()
	src := &Config{}
	if !SetBoolFlag(src, path, initialVal) {
		t.Fatalf("SetBoolFlag(%s, %v) failed", path, initialVal)
	}
	if !SetBoolFlag(src, path, setVal) {
		t.Fatalf("SetBoolFlag(%s, %v) failed", path, setVal)
	}
	if got := readField(src); got != setVal {
		t.Fatalf("field after SetBoolFlag(%s, %v) = %v, want %v", path, setVal, got, setVal)
	}

	dst := &Config{}
	if !SetBoolFlag(dst, path, initialVal) {
		t.Fatalf("SetBoolFlag on dst failed")
	}
	dst.DeepMerge(src)
	if got := readField(dst); got != setVal {
		t.Errorf("after DeepMerge, dst %s = %v, want %v (SetBoolFlag must record explicit set key)", path, got, setVal)
	}
}

// TestSetBoolFlag_SectionSwitchesDoNotTouchToolEnabledSet verifies non-tools.enabled
// switches still write their own sections and never touch ToolEnabledConfig.
func TestSetBoolFlag_SectionSwitchesDoNotTouchToolEnabledSet(t *testing.T) {
	cfg := &Config{}
	if !SetBoolFlag(cfg, "tools.smartsearch.enabled", true) {
		t.Fatal("SetBoolFlag(smartsearch) failed")
	}
	if !SetBoolFlag(cfg, "tools.image_generation.enabled", false) {
		t.Fatal("SetBoolFlag(image_generation) failed")
	}
	if !cfg.Tools.SmartSearch.Enabled {
		t.Error("SmartSearch.Enabled = false, want true")
	}
	if v, ok := BoolFlag(cfg, "tools.image_generation.enabled"); !ok || v {
		t.Errorf("image_generation.enabled = %v (ok=%v), want false", v, ok)
	}
	if len(cfg.Tools.Enabled.set) != 0 {
		t.Errorf("ToolEnabledConfig.set = %v, want empty for section switches", cfg.Tools.Enabled.set)
	}
}

// TestSetConfigField_ToolToggleSurvivesDeepMerge pins the end-to-end public
// setter path (SetConfigField, used by goa config set and config menus).
func TestSetConfigField_ToolToggleSurvivesDeepMerge(t *testing.T) {
	src := &Config{}
	if err := SetConfigField(src, "tools.enabled.goal", "false"); err != nil {
		t.Fatalf("SetConfigField failed: %v", err)
	}
	dst := &Config{}
	dst.Tools.Enabled.SetEnabled("goal", true)
	dst.DeepMerge(src)
	if dst.Tools.Enabled.Goal {
		t.Error("after DeepMerge, Goal = true, want false (SetConfigField override must merge)")
	}

	if err := SetConfigField(src, "tools.enabled.not_a_tool", "true"); err == nil {
		t.Error("SetConfigField with unknown tool must return an error")
	}
	if SetBoolFlag(src, "tools.enabled.not_a_tool", true) {
		t.Error("SetBoolFlag with unknown tools.enabled.* path must return false")
	}
}

// TestConfigDeepCopy_ToolEnabledSetMapIsolated verifies a DeepCopy never shares
// its ToolEnabledConfig.set map with the source config.
func TestConfigDeepCopy_ToolEnabledSetMapIsolated(t *testing.T) {
	cfg := &Config{}
	if err := yaml.Unmarshal([]byte("tools:\n  enabled:\n    goal: true\n"), cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	cp := cfg.DeepCopy()
	cp.Tools.Enabled.SetEnabled("memento", true)

	if cfg.Tools.Enabled.set["memento"] {
		t.Error("mutating DeepCopy set map also mutated original set map")
	}
	if !cp.Tools.Enabled.set["goal"] || !cp.Tools.Enabled.set["memento"] {
		t.Errorf("copy set map lost inherited key: %v", cp.Tools.Enabled.set)
	}
}
