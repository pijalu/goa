// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"github.com/pijalu/goa/internal/testenv"
	"os"
	"path/filepath"
	"testing"
)

// TestToolMetaDefaultsLoaded pins the embedded default for the core `tool`
// proxy's nested-chain cap.
func TestToolMetaDefaultsLoaded(t *testing.T) {
	dir := t.TempDir()
	testenv.Home(t, dir)
	t.Setenv("USERPROFILE", dir)
	cfg, err := NewCascadeLoader(t.TempDir(), "", nil).Load()
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}
	if got := cfg.Tools.Tool.MaxChainDepth; got != 4 {
		t.Errorf("tools.tool.max_chain_depth = %d, want 4 (embedded default)", got)
	}
}

// A project layer overrides the cap; a layer that only touches other tools must
// not zero it.
func TestToolMetaMerge(t *testing.T) {
	dir := t.TempDir()
	testenv.Home(t, dir)
	t.Setenv("USERPROFILE", dir)
	projectDir := filepath.Join(dir, "project")
	if err := os.MkdirAll(filepath.Join(projectDir, ".goa"), 0755); err != nil {
		t.Fatal(err)
	}
	projectYAML := `
tools:
  bash:
    blocked_commands: []
  tool:
    max_chain_depth: 7
`
	if err := os.WriteFile(filepath.Join(projectDir, ".goa", "config.yaml"), []byte(projectYAML), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := NewCascadeLoader(projectDir, "", nil).Load()
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}
	if got := cfg.Tools.Tool.MaxChainDepth; got != 7 {
		t.Errorf("merged tools.tool.max_chain_depth = %d, want 7", got)
	}
}

// Direct unit check of the merge rule: a zero source value preserves the
// inherited cap instead of resetting it.
func TestMergeToolMetaPreservesInheritedCap(t *testing.T) {
	dst := ToolMetaConfig{MaxChainDepth: 4}
	mergeToolMeta(&dst, &ToolMetaConfig{})
	if dst.MaxChainDepth != 4 {
		t.Errorf("zero source zeroed the cap: %d", dst.MaxChainDepth)
	}
	mergeToolMeta(&dst, &ToolMetaConfig{MaxChainDepth: 9})
	if dst.MaxChainDepth != 9 {
		t.Errorf("explicit source cap not applied: %d", dst.MaxChainDepth)
	}
}
