// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"github.com/pijalu/goa/internal/testenv"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/team"
)

// TestModelChange_PersistsAcrossRestart verifies that changing the model with
// /model survives a restart when the project config has auto_save_model: true.
func TestModelChange_PersistsAcrossRestart(t *testing.T) {
	homeDir := t.TempDir()
	projectDir := t.TempDir()
	testenv.Home(t, homeDir)

	homePath := filepath.Join(homeDir, ".goa", "config.yaml")
	projectPath := filepath.Join(projectDir, ".goa", "config.yaml")

	// Simulate the user's actual config:
	// Project config has active_model: deepseek-v4-flash and auto_save_model: true
	writeTestConfig(t, projectPath, `active_provider: deepseek
active_model: deepseek-v4-flash
execution:
    auto_save_model: true
providers:
  - id: deepseek
    endpoint: http://deepseek.example.com/v1
models:
  - id: deepseek-v4-flash
    provider: deepseek
    model: deepseek-chat
`)

	// Home config has no active_model (it inherits from project)
	writeTestConfig(t, homePath, ``)

	// Load config (simulates first start)
	loader := config.NewCascadeLoader(projectDir, "", nil)
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// Verify initial state
	if cfg.ActiveModel != "deepseek-v4-flash" {
		t.Fatalf("Initial model: got %q, want deepseek-v4-flash", cfg.ActiveModel)
	}

	// Add a second model to the config (simulating gemma being configured)
	cfg.Models = append(cfg.Models, config.ModelConfig{
		ID:         "gemma",
		ProviderID: "deepseek",
		Model:      "gemma-2-27b",
	})

	// Create context
	var buf strings.Builder
	ctx := core.Context{
		OutputBuffer:    &buf,
		Config:          cfg,
		ConfigSaver:     loader,
		ProviderManager: newTestProviderManager(),
	}

	// Simulate user running: /model gemma
	cmd := &ModelCommand{}
	err = cmd.Run(ctx, []string{"gemma"})
	if err != nil {
		t.Fatalf("Run /model gemma failed: %v", err)
	}

	if cfg.ActiveModel != "gemma" {
		t.Errorf("After /model gemma: ActiveModel = %q, want gemma", cfg.ActiveModel)
	}

	// Verify output mentions success
	if !strings.Contains(buf.String(), "Switched to model: gemma") {
		t.Errorf("Output should contain 'Switched to model: gemma', got %q", buf.String())
	}

	// Now simulate a restart: load config again from disk
	loader2 := config.NewCascadeLoader(projectDir, "", nil)
	cfg2, err := loader2.Load()
	if err != nil {
		t.Fatalf("Reload failed: %v", err)
	}

	// The model change should have persisted to the project config
	if cfg2.ActiveModel != "gemma" {
		t.Errorf("After restart, ActiveModel = %q, want gemma (model change did not persist)", cfg2.ActiveModel)
	}

	// Verify the project config file was updated
	projectData := readTestFile(t, projectPath)
	if !strings.Contains(projectData, "active_model: gemma") {
		t.Errorf("Project config should have active_model: gemma, got:\n%s", projectData)
	}

	// Home must stay untouched (bugs.md model-scope design): a model change
	// in one project persists to the project pin ONLY; ~/.goa is written
	// exclusively when the project layer cannot be changed.
	homeData := readTestFile(t, homePath)
	if strings.Contains(homeData, "active_model: gemma") {
		t.Errorf("Home config must NOT receive the project-scoped model change, got:\n%s", homeData)
	}
}

// TestModelChange_PersistsWithoutAutoSave verifies that an explicit
// execution.auto_save_model: false opt-out keeps the LEGACY home-only
// persistence: no per-project pin is written, ~/.goa carries the change.
func TestModelChange_PersistsWithoutAutoSave(t *testing.T) {
	homeDir := t.TempDir()
	projectDir := t.TempDir()
	testenv.Home(t, homeDir)

	homePath := filepath.Join(homeDir, ".goa", "config.yaml")
	projectPath := filepath.Join(projectDir, ".goa", "config.yaml")

	// Project config explicitly opts out of per-project model pinning.
	writeTestConfig(t, projectPath, `execution:
    mode: yolo
    auto_save_model: false
`)
	// Home config with initial model
	writeTestConfig(t, homePath, `active_provider: deepseek
active_model: deepseek-v4-flash
models:
  - id: deepseek-v4-flash
    provider: deepseek
    model: deepseek-chat
`)

	loader := config.NewCascadeLoader(projectDir, "", nil)
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// Add gemma model
	cfg.Models = append(cfg.Models, config.ModelConfig{
		ID:         "gemma",
		ProviderID: "deepseek",
		Model:      "gemma-2-27b",
	})

	ctx := core.Context{
		Config:          cfg,
		ConfigSaver:     loader,
		ProviderManager: newTestProviderManager(),
	}

	cmd := &ModelCommand{}
	err = cmd.Run(ctx, []string{"gemma"})
	if err != nil {
		t.Fatalf("Run /model gemma failed: %v", err)
	}

	// Simulate restart
	loader2 := config.NewCascadeLoader(projectDir, "", nil)
	cfg2, err := loader2.Load()
	if err != nil {
		t.Fatalf("Reload failed: %v", err)
	}

	if cfg2.ActiveModel != "gemma" {
		t.Errorf("After restart without auto_save, ActiveModel = %q, want gemma", cfg2.ActiveModel)
	}

	// Home config should have been updated (legacy opt-out path)
	homeData := readTestFile(t, homePath)
	if !strings.Contains(homeData, "active_model: gemma") {
		t.Errorf("Home config should have active_model: gemma, got:\n%s", homeData)
	}

	// Project must NOT carry the pin (auto_save_model: false opted out).
	projectData := readTestFile(t, projectPath)
	if strings.Contains(projectData, "active_model: gemma") {
		t.Errorf("Opt-out must not write a project pin, got:\n%s", projectData)
	}
}

// TestProviderChange_PersistsAcrossRestart verifies that switching providers
// persists across a restart with auto_save_model.
func TestProviderChange_PersistsAcrossRestart(t *testing.T) {
	homeDir := t.TempDir()
	projectDir := t.TempDir()
	testenv.Home(t, homeDir)

	projectPath := filepath.Join(projectDir, ".goa", "config.yaml")
	homePath := filepath.Join(homeDir, ".goa", "config.yaml")

	writeTestConfig(t, projectPath, `active_provider: openai
active_model: gpt-4
execution:
    auto_save_model: true
providers:
  - id: openai
    endpoint: http://openai.example.com/v1
  - id: anthropic
    endpoint: http://anthropic.example.com/v1
models:
  - id: gpt-4
    provider: openai
    model: gpt-4o
  - id: claude-3-5
    provider: anthropic
    model: claude-3-5-sonnet
`)
	writeTestConfig(t, homePath, ``)

	loader := config.NewCascadeLoader(projectDir, "", nil)
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if cfg.ActiveProvider != "openai" {
		t.Fatalf("Initial provider: got %q, want openai", cfg.ActiveProvider)
	}

	var buf strings.Builder
	ctx := core.Context{
		OutputBuffer:    &buf,
		Config:          cfg,
		ConfigSaver:     loader,
		ProviderManager: newTestProviderManager(),
	}

	cmd := &ProviderCommand{}
	err = cmd.Run(ctx, []string{"anthropic"})
	if err != nil {
		t.Fatalf("Run /provider anthropic failed: %v", err)
	}

	if cfg.ActiveProvider != "anthropic" {
		t.Errorf("After /provider anthropic: ActiveProvider = %q, want anthropic", cfg.ActiveProvider)
	}

	// Simulate restart
	loader2 := config.NewCascadeLoader(projectDir, "", nil)
	cfg2, err := loader2.Load()
	if err != nil {
		t.Fatalf("Reload failed: %v", err)
	}

	if cfg2.ActiveProvider != "anthropic" {
		t.Errorf("After restart, ActiveProvider = %q, want anthropic (provider change did not persist)", cfg2.ActiveProvider)
	}

	// Verify project config was updated
	projectData := readTestFile(t, projectPath)
	if !strings.Contains(projectData, "active_provider: anthropic") {
		t.Errorf("Project config should have active_provider: anthropic, got:\n%s", projectData)
	}
}

// TestModelChange_NotPersistedWhileTeamActive is the regression test for team
// UI bug RC-5: with a team governing the session (teams.active set, manager
// activated), /model must apply the change session-only — NOTHING is written
// to home or project config, and the user is told why. Observed bug: the
// companion's model leaked into project.yaml as active_model.
func TestModelChange_NotPersistedWhileTeamActive(t *testing.T) {
	homeDir := t.TempDir()
	projectDir := t.TempDir()
	testenv.Home(t, homeDir)

	homePath := filepath.Join(homeDir, ".goa", "config.yaml")
	projectPath := filepath.Join(projectDir, ".goa", "config.yaml")

	// User config: active_model deepseek-v4-flash + auto_save_model (the exact
	// setup from the bug report, where the companion's model leaked).
	writeTestConfig(t, projectPath, `active_provider: deepseek
active_model: deepseek-v4-flash
execution:
    auto_save_model: true
providers:
  - id: deepseek
    endpoint: http://deepseek.example.com/v1
models:
  - id: deepseek-v4-flash
    provider: deepseek
    model: deepseek-chat
  - id: m-team
    provider: deepseek
    model: m-team-remote
  - id: m-rev
    provider: deepseek
    model: m-rev-remote
teams:
    definitions:
        pair:
            main:
                model: m-team
            companion:
                model: m-rev
            review: agent
`)
	writeTestConfig(t, homePath, ``)

	loader := config.NewCascadeLoader(projectDir, "", nil)
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// Activate the team through the manager (session-level governance).
	sess := &stubSession{providerID: "deepseek", modelID: "deepseek-v4-flash"}
	tm := team.NewManager(cfg, sess, nil, nil, nil, nil)
	if err := tm.Activate("pair"); err != nil {
		t.Fatalf("Activate team: %v", err)
	}

	var buf strings.Builder
	ctx := core.Context{
		OutputBuffer:    &buf,
		Config:          cfg,
		ConfigSaver:     loader,
		ProviderManager: newTestProviderManager(),
		TeamManager:     tm,
	}

	// User runs /model gemma while the team governs the session.
	cmd := &ModelCommand{}
	if err := cmd.Run(ctx, []string{"gemma"}); err != nil {
		t.Fatalf("Run /model gemma failed: %v", err)
	}

	// Session-level change still applies (next turn uses gemma).
	if cfg.ActiveModel != "gemma" {
		t.Errorf("After /model gemma: ActiveModel = %q, want gemma", cfg.ActiveModel)
	}

	// The user is told the change is session-only.
	if !strings.Contains(buf.String(), "governs the session model") {
		t.Errorf("Output should explain team governance, got %q", buf.String())
	}
	if !strings.Contains(buf.String(), "Switched to model: gemma") {
		t.Errorf("Output should confirm the switch, got %q", buf.String())
	}

	// Nothing was persisted: home and project configs keep the user's model.
	projectData := readTestFile(t, projectPath)
	if strings.Contains(projectData, "active_model: gemma") {
		t.Errorf("Project config must NOT contain the session-only model, got:\n%s", projectData)
	}
	if !strings.Contains(projectData, "active_model: deepseek-v4-flash") {
		t.Errorf("Project config should keep active_model: deepseek-v4-flash, got:\n%s", projectData)
	}
	homeData := readTestFile(t, homePath)
	if strings.Contains(homeData, "gemma") {
		t.Errorf("Home config must NOT contain the session-only model, got:\n%s", homeData)
	}
}
