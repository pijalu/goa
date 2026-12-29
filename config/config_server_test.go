// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal"
)

func writeProjectConfigYAML(t *testing.T, dir, content string) {
	t.Helper()
	cfgDir := filepath.Join(dir, ".goa")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", cfgDir, err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte(content), 0o600); err != nil {
		t.Fatalf("write project config: %v", err)
	}
}

func isolatedServerUICascade(t *testing.T, projectDir string, cli map[string]string) *CascadeLoader {
	t.Helper()
	t.Setenv("GOA_HOME", t.TempDir())
	t.Setenv("GOA_SERVER_UI", "")
	return NewCascadeLoader(projectDir, "", cli)
}

func TestServerUIDefaultsToChat(t *testing.T) {
	cl := isolatedServerUICascade(t, t.TempDir(), nil)
	cfg, err := cl.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.UI != "chat" {
		t.Fatalf("Server.UI = %q, want default %q", cfg.Server.UI, "chat")
	}
}

func TestServerUIYAMLAndLocalLayerMerge(t *testing.T) {
	proj := t.TempDir()
	writeProjectConfigYAML(t, proj, "server:\n  ui: \"chat\"\n")
	cl := isolatedServerUICascade(t, proj, nil)
	cfg, err := cl.Load()
	if err != nil {
		t.Fatalf("Load with server.ui chat: %v", err)
	}
	if cfg.Server.UI != "chat" {
		t.Fatalf("Server.UI = %q, want chat", cfg.Server.UI)
	}

	// Local project layer overrides project layer; untouched UI would keep chat.
	if err := os.WriteFile(filepath.Join(proj, ".goa", "config.local.yaml"), []byte("server:\n  ui: \"cells\"\n"), 0o600); err != nil {
		t.Fatalf("write local config: %v", err)
	}
	cl = NewCascadeLoader(proj, "", nil)
	cfg, err = cl.Load()
	if err != nil {
		t.Fatalf("Load with local server.ui cells: %v", err)
	}
	if cfg.Server.UI != "cells" {
		t.Fatalf("Server.UI = %q, want cells from local layer", cfg.Server.UI)
	}
}

func TestServerUIEnvAndCLIPrecedence(t *testing.T) {
	proj := t.TempDir()
	writeProjectConfigYAML(t, proj, "server:\n  ui: \"cells\"\n")

	// Env beats YAML and normalizes case.
	t.Setenv("GOA_HOME", t.TempDir())
	t.Setenv("GOA_SERVER_UI", "CHAT")
	cfg, err := NewCascadeLoader(proj, "", nil).Load()
	if err != nil {
		t.Fatalf("Load env override: %v", err)
	}
	if cfg.Server.UI != "chat" {
		t.Fatalf("Server.UI = %q, want env GOA_SERVER_UI=CHAT -> chat", cfg.Server.UI)
	}

	// CLI override beats env and YAML.
	cfg, err = NewCascadeLoader(proj, "", map[string]string{"server_ui": "BLOCKS"}).Load()
	if err != nil {
		t.Fatalf("Load cli override: %v", err)
	}
	if cfg.Server.UI != "blocks" {
		t.Fatalf("Server.UI = %q, want CLI server_ui=BLOCKS -> blocks", cfg.Server.UI)
	}

	// Case/space normalization via CLI too.
	t.Setenv("GOA_SERVER_UI", "")
	cfg, err = NewCascadeLoader(proj, "", map[string]string{"server_ui": "  Chat "}).Load()
	if err != nil {
		t.Fatalf("Load mixed case CLI: %v", err)
	}
	if cfg.Server.UI != "chat" {
		t.Fatalf("Server.UI = %q, want normalized chat", cfg.Server.UI)
	}
}

func TestServerUIValidationRejectsInvalidWithoutCoercing(t *testing.T) {
	// Direct validation table on the server section.
	assertServerUIValidValuesAccepted(t)
	assertServerUIInvalidValuesRejected(t)

	// Invalid YAML layer: cascade reports fallback to defaults, never chat,
	// and records the server.ui validation failure.
	assertServerUIInvalidYAMLLayerFallsBack(t)

	// Invalid GOA_SERVER_UI applies to the fallback cascade too, so the load
	// returns a real error naming server.ui, and an invalid CLI server_ui
	// likewise fails loudly.
	assertServerUIInvalidEnvAndCLIError(t)
}

func assertServerUIValidValuesAccepted(t *testing.T) {
	t.Helper()
	for _, valid := range []string{"", "blocks", "chat", "cells", "CHAT"} {
		c := &Config{Server: ServerConfig{UI: valid}}
		ve := &internal.ValidationError{}
		c.validateServer(ve)
		if ve.HasErrors() {
			t.Errorf("valid server.ui %q rejected: %v", valid, ve)
		}
	}
}

func assertServerUIInvalidValuesRejected(t *testing.T) {
	t.Helper()
	for _, invalid := range []string{"fancy", "plain", "console", "terminal"} {
		c := &Config{Server: ServerConfig{UI: invalid}}
		err := c.Validate()
		if err == nil || !strings.Contains(err.Error(), "server.ui") {
			t.Errorf("invalid server.ui %q: err = %v, want error naming server.ui", invalid, err)
		}
	}
}

func assertServerUIInvalidYAMLLayerFallsBack(t *testing.T) {
	t.Helper()
	proj := t.TempDir()
	writeProjectConfigYAML(t, proj, "server:\n  ui: \"fancy\"\n")
	cl := isolatedServerUICascade(t, proj, nil)
	cfg, rep, err := cl.LoadWithReport()
	if err != nil {
		t.Fatalf("LoadWithReport should fall back to defaults for bad YAML layer, got %v", err)
	}
	if !rep.UsedDefaults || rep.FallbackErr == nil || !strings.Contains(rep.FallbackErr.Error(), "server.ui") {
		t.Fatalf("expected server.ui fallback report, got usedDefaults=%v fallbackErr=%v", rep.UsedDefaults, rep.FallbackErr)
	}
	if cfg.Server.UI != "chat" {
		t.Fatalf("fallback Server.UI = %q, want chat (the documented default)", cfg.Server.UI)
	}
}

func assertServerUIInvalidEnvAndCLIError(t *testing.T) {
	t.Helper()
	t.Setenv("GOA_SERVER_UI", "fancy")
	_, err := NewCascadeLoader(t.TempDir(), "", nil).Load()
	if err == nil || !strings.Contains(err.Error(), "server.ui") {
		t.Fatalf("invalid GOA_SERVER_UI err = %v, want non-nil naming server.ui", err)
	}
	t.Setenv("GOA_SERVER_UI", "")
	_, err = NewCascadeLoader(t.TempDir(), "", map[string]string{"server_ui": "fancy"}).Load()
	if err == nil || !strings.Contains(err.Error(), "server.ui") {
		t.Fatalf("invalid CLI server_ui err = %v, want non-nil naming server.ui", err)
	}
}

func TestServerUIDeepCopyAndScalarApplier(t *testing.T) {
	orig := &Config{Server: ServerConfig{UI: "chat"}}
	cp := orig.DeepCopy()
	if cp == nil || cp.Server != orig.Server {
		t.Fatalf("DeepCopy Server = %+v, want %+v", cp, orig.Server)
	}
	cp.Server.UI = "cells"
	if orig.Server.UI != "chat" {
		t.Fatalf("mutating DeepCopy.Server.UI changed original to %q", orig.Server.UI)
	}

	// Empty CLI override value is skipped like other scalar appliers.
	cfg := &Config{Server: ServerConfig{UI: "cells"}}
	scalarCLIAppliers["server_ui"](cfg, "")
	if cfg.Server.UI != "cells" {
		t.Fatalf("empty server_ui applier overwrote %q", cfg.Server.UI)
	}
	scalarCLIAppliers["server_ui"](cfg, "CHAT")
	if cfg.Server.UI != "chat" {
		t.Fatalf("server_ui applier result = %q, want chat", cfg.Server.UI)
	}
}

func TestServerUIFieldCatalogAndConfigSet(t *testing.T) {
	found := false
	for _, sp := range SettableKeySpecs() {
		if sp.Pattern == "server.ui" {
			found = true
			if sp.ExampleValue != "chat" || sp.Summary == "" {
				t.Errorf("unexpected server.ui spec: %+v", sp)
			}
		}
	}
	if !found {
		t.Fatal("SettableKeySpecs missing server.ui")
	}

	t.Setenv("GOA_HOME", t.TempDir())
	cfg := &Config{Server: ServerConfig{UI: "blocks"}}
	if err := SetConfigField(cfg, "server.ui", "chat"); err != nil {
		t.Fatalf("SetConfigField server.ui chat: %v", err)
	}
	if cfg.Server.UI != "chat" {
		t.Fatalf("after SetConfigField Server.UI = %q, want chat", cfg.Server.UI)
	}
	if err := ValidateSetCandidate(cfg, "server.ui"); err != nil {
		t.Fatalf("ValidateSetCandidate for chat: %v", err)
	}

	if err := SetConfigField(cfg, "server.ui", "fancy"); err != nil {
		t.Fatalf("SetConfigField server.ui fancy: %v", err)
	}
	if err := ValidateSetCandidate(cfg, "server.ui"); err == nil || !strings.Contains(err.Error(), "server.ui") {
		t.Fatalf("ValidateSetCandidate accepted fancy: %v", err)
	}
}
