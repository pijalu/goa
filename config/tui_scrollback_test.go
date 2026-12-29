// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTUIConfigMaxScrollbackLinesDefaultZeroAndLayerOverride(t *testing.T) {
	intPtr := func(n int) *int { return &n }

	t.Run("effective default when nil", func(t *testing.T) {
		var tc TUIConfig
		if tc.MaxScrollbackLines != nil {
			t.Fatalf("zero TUIConfig MaxScrollbackLines = %v, want nil", *tc.MaxScrollbackLines)
		}
		got := tc.EffectiveMaxScrollbackLines()
		if got != DefaultMaxScrollbackLines || got <= 0 {
			t.Fatalf("EffectiveMaxScrollbackLines() = %d, want DefaultMaxScrollbackLines (%d)", got, DefaultMaxScrollbackLines)
		}
	})

	t.Run("explicit zero overrides non-zero lower layer to unlimited", func(t *testing.T) {
		lower := &Config{TUI: TUIConfig{MaxScrollbackLines: intPtr(DefaultMaxScrollbackLines)}}
		higher := &Config{TUI: TUIConfig{MaxScrollbackLines: intPtr(0)}}
		lower.mergeTUI(higher)
		if got := lower.TUI.EffectiveMaxScrollbackLines(); got != 0 {
			t.Fatalf("EffectiveMaxScrollbackLines() = %d after overriding with 0, want 0 (unlimited)", got)
		}
	})

	t.Run("higher layer nil preserves lower value and merge copies pointer", func(t *testing.T) {
		lower := &Config{TUI: TUIConfig{MaxScrollbackLines: intPtr(25000)}}
		lower.mergeTUI(&Config{})
		if got := lower.TUI.EffectiveMaxScrollbackLines(); got != 25000 {
			t.Fatalf("EffectiveMaxScrollbackLines() = %d, want 25000", got)
		}

		higher := &Config{TUI: TUIConfig{MaxScrollbackLines: intPtr(12000)}}
		lower.mergeTUI(higher)
		*higher.TUI.MaxScrollbackLines = 999
		if got := lower.TUI.EffectiveMaxScrollbackLines(); got != 12000 {
			t.Fatalf("EffectiveMaxScrollbackLines() = %d after mutating source pointer, want 12000 (no aliasing)", got)
		}
	})
}

func TestLoadCascadeMaxScrollbackLinesFromYAML(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	proj := filepath.Join(root, "proj")
	homeCfgDir := filepath.Join(home, ".goa")
	if err := os.MkdirAll(homeCfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(proj, ".goa"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GOA_HOME", home)

	loadWithHomeLayer := func(homeYAML string) *Config {
		t.Helper()
		if err := os.WriteFile(filepath.Join(homeCfgDir, "config.yaml"), []byte(homeYAML), 0o644); err != nil {
			t.Fatal(err)
		}
		cl := NewCascadeLoader(proj, "", nil)
		cfg, rep, err := cl.LoadWithReport()
		if err != nil {
			t.Fatalf("LoadWithReport: %v (rep=%+v)", err, rep)
		}
		return cfg
	}

	t.Run("explicit zero means unlimited", func(t *testing.T) {
		cfg := loadWithHomeLayer("tui:\n  max_scrollback_lines: 0\n")
		if got := cfg.TUI.EffectiveMaxScrollbackLines(); got != 0 {
			t.Fatalf("YAML max_scrollback_lines: 0 -> Effective = %d, want 0 (unlimited)", got)
		}
	})

	t.Run("positive override", func(t *testing.T) {
		cfg := loadWithHomeLayer("tui:\n  max_scrollback_lines: 12345\n")
		if got := cfg.TUI.EffectiveMaxScrollbackLines(); got != 12345 {
			t.Fatalf("YAML max_scrollback_lines: 12345 -> Effective = %d, want 12345", got)
		}
	})

	t.Run("omitted uses Ghostty-sized default", func(t *testing.T) {
		cfg := loadWithHomeLayer("execution:\n  retries: 1\n")
		if got := cfg.TUI.EffectiveMaxScrollbackLines(); got != DefaultMaxScrollbackLines {
			t.Fatalf("omitted max_scrollback_lines -> Effective = %d, want default %d", got, DefaultMaxScrollbackLines)
		}
	})
}
