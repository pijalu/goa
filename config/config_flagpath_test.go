// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import "testing"

// TestBoolFlagReadsBooleanLeaves pins the read side of the yaml-path resolver
// for the three shapes a tool switch actually has: a plain bool under
// tools.enabled, an inverted bool under the same struct, and a *bool under a
// different tools.* section.
func TestBoolFlagReadsBooleanLeaves(t *testing.T) {
	off := false
	on := true
	cfg := &Config{}
	cfg.Tools.Enabled.Goal = true
	cfg.Tools.Enabled.ClarifyDisabled = false
	cfg.Tools.SmartSearch.Enabled = true
	cfg.Tools.ImageGeneration.Enabled = &off
	cfg.Tools.ImageGeneration.AutoDetect = &on

	cases := []struct {
		name   string
		path   string
		want   bool
		wantOK bool
	}{
		{name: "plain bool leaf", path: "tools.enabled.goal", want: true, wantOK: true},
		{name: "inverted flag field", path: "tools.enabled.clarify_disabled", want: false, wantOK: true},
		{name: "sibling section", path: "tools.smartsearch.enabled", want: true, wantOK: true},
		{name: "explicit false pointer", path: "tools.image_generation.enabled", want: false, wantOK: true},
		{name: "explicit true pointer", path: "tools.image_generation.auto_detect", want: true, wantOK: true},
		{name: "unstated pointer is not false", path: "tools.image_generation.jail", wantOK: false},
		{name: "unknown section", path: "tools.nope.enabled", wantOK: false},
		{name: "unknown leaf", path: "tools.enabled.nope", wantOK: false},
		{name: "non-boolean leaf", path: "tools.image_generation.output_dir", wantOK: false},
		{name: "truncated path", path: "tools", wantOK: false},
		{name: "empty path", path: "", wantOK: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := BoolFlag(cfg, tc.path)
			if ok != tc.wantOK {
				t.Fatalf("BoolFlag(%q) ok = %v, want %v", tc.path, ok, tc.wantOK)
			}
			if ok && got != tc.want {
				t.Fatalf("BoolFlag(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}

// TestBoolFlagNilConfig keeps the resolver total: the config menu is built before
// the cascade has loaded in a few startup paths, and a nil config must read as
// "unknown", never panic.
func TestBoolFlagNilConfig(t *testing.T) {
	if v, ok := BoolFlag(nil, "tools.enabled.goal"); ok || v {
		t.Fatalf("BoolFlag(nil) = (%v,%v), want (false,false)", v, ok)
	}
	if SetBoolFlag(nil, "tools.enabled.goal", true) {
		t.Fatal("SetBoolFlag(nil) = true, want false")
	}
}

// TestSetBoolFlagWritesEveryLeafShape covers the write side: plain bools, an
// inverted flag, and a nil *bool that must be allocated before it can hold the
// value (writing false into a nil pointer would otherwise be a silent no-op and
// leave the "not stated" state in place).
func TestSetBoolFlagWritesEveryLeafShape(t *testing.T) {
	cfg := &Config{}

	if !SetBoolFlag(cfg, "tools.enabled.goal", true) {
		t.Fatal("SetBoolFlag(tools.enabled.goal) = false, want true")
	}
	if !cfg.Tools.Enabled.Goal {
		t.Fatal("tools.enabled.goal was not set")
	}

	if !SetBoolFlag(cfg, "tools.enabled.clarify_disabled", true) {
		t.Fatal("SetBoolFlag(tools.enabled.clarify_disabled) = false, want true")
	}
	if !cfg.Tools.Enabled.ClarifyDisabled {
		t.Fatal("tools.enabled.clarify_disabled was not set")
	}

	if !SetBoolFlag(cfg, "tools.image_generation.enabled", false) {
		t.Fatal("SetBoolFlag(tools.image_generation.enabled) = false, want true")
	}
	if cfg.Tools.ImageGeneration.Enabled == nil {
		t.Fatal("tools.image_generation.enabled pointer still nil: an explicit false must be stated")
	}
	if *cfg.Tools.ImageGeneration.Enabled {
		t.Fatal("tools.image_generation.enabled = true, want false")
	}
	if got, ok := BoolFlag(cfg, "tools.image_generation.enabled"); !ok || got {
		t.Fatalf("round trip = (%v,%v), want (false,true)", got, ok)
	}

	if SetBoolFlag(cfg, "tools.nope.enabled", true) {
		t.Fatal("SetBoolFlag(unknown path) = true, want false")
	}
	if SetBoolFlag(cfg, "tools.image_generation.output_dir", true) {
		t.Fatal("SetBoolFlag(non-boolean leaf) = true, want false")
	}
}
