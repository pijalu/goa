// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/testenv"
	"github.com/pijalu/goa/tools"
	"gopkg.in/yaml.v3"
)

// TestConfigurableTools_AllDefaultsMirrorEmbeddedConfig generalizes the goal
// mirror (TestConfigurableTools_GoalDefaultMatchesEmbeddedConfig) to EVERY
// runtime-toggleable tool: the `Default` field ConfigurableTools reports must
// equal the state the embedded default config ships.
// /config, /docs completions and the Tools menu render these Defaults, so a
// stale Default lies to the user about the state of a fresh install
// (bugs.md B51: B46 flipped default.yaml but left the registry Defaults on
// the pre-B46 values).
//
// The shipped state is read from the tool's OWN switch (ConfigurableTool.FlagPath),
// so the three flag shapes are covered without a per-tool branch:
//
//   - tools.enabled.<name>                        (most tools)
//   - tools.enabled.clarify_disabled, inverted    (ask_user_question)
//   - tools.smartsearch.enabled,                  (own section)
//     tools.image_generation.enabled
//
// A configurable tool whose switch the embedded config does not state at all is a
// failure: "unset" means every surface has to guess, and the guess is not the
// shipped state.
func TestConfigurableTools_AllDefaultsMirrorEmbeddedConfig(t *testing.T) {
	home := t.TempDir()
	testenv.Home(t, home)
	t.Setenv("USERPROFILE", home)

	cfg, err := NewCascadeLoader(t.TempDir(), "", nil).Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	for _, ct := range tools.ConfigurableTools() {
		// BoolFlag walks struct fields, so an omitted non-pointer bool in
		// default.yaml still reports ok=true with its zero value. Assert the
		// embedded YAML itself states the switch explicitly before comparing.
		raw, inYAML := embeddedDefaultRawValue(t, ct.FlagPath())
		if !inYAML {
			t.Errorf("embedded default.yaml does not state %q for configurable tool %q",
				ct.FlagPath(), ct.Name)
			continue
		}
		storedYAML, isBool := raw.(bool)
		if !isBool {
			t.Errorf("embedded default.yaml value at %q is %T (%v), want bool", ct.FlagPath(), raw, raw)
			continue
		}
		stored, stated := BoolFlag(cfg, ct.FlagPath())
		if !stated || stored != storedYAML {
			t.Errorf("loaded embedded %s = %v (ok=%v), want YAML value %v", ct.FlagPath(), stored, stated, storedYAML)
			continue
		}
		if want := ct.FlagValue(stored); ct.Default != want {
			t.Errorf("ConfigurableTools() %s Default = %v, want %v (embedded default config %s = %v)",
				ct.Name, ct.Default, want, ct.FlagPath(), stored)
		}
	}
}

// embeddedDefaultRawValue reads a dotted YAML path directly from the embedded
// default.yaml document (before struct decoding or cascade merging).
func embeddedDefaultRawValue(t *testing.T, path string) (any, bool) {
	t.Helper()
	rawYAML, err := DefaultConfigYAML()
	if err != nil {
		t.Fatalf("DefaultConfigYAML failed: %v", err)
	}
	var root map[string]any
	if err := yaml.Unmarshal([]byte(rawYAML), &root); err != nil {
		t.Fatalf("unmarshal embedded default.yaml: %v", err)
	}
	var cur any = root
	for _, seg := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = m[seg]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

// TestToolEnabledConfigTagsMatchConfigurableTools pins the bijection between
// ToolEnabledConfig YAML fields and tools.enabled.* ConfigurableTools entries,
// so adding a switch to the struct without exposing it on toggle surfaces (or
// vice versa) fails immediately.
func TestToolEnabledConfigTagsMatchConfigurableTools(t *testing.T) {
	remaining := map[string]bool{}
	for _, ct := range tools.ConfigurableTools() {
		fp := ct.FlagPath()
		if !strings.HasPrefix(fp, "tools.enabled.") {
			continue
		}
		tag := strings.TrimPrefix(fp, "tools.enabled.")
		if remaining[tag] {
			t.Errorf("duplicate tools.enabled flag path tools.enabled.%s", tag)
		}
		remaining[tag] = true
	}

	st := reflect.TypeOf(ToolEnabledConfig{})
	for i := 0; i < st.NumField(); i++ {
		tag := strings.Split(st.Field(i).Tag.Get("yaml"), ",")[0]
		if tag == "" || tag == "-" {
			continue
		}
		if !remaining[tag] {
			t.Errorf("ToolEnabledConfig field %s (yaml %q) is missing from ConfigurableTools()", st.Field(i).Name, tag)
		}
		delete(remaining, tag)
	}
	for tag := range remaining {
		t.Errorf("ConfigurableTools() switch tools.enabled.%s has no field in ToolEnabledConfig", tag)
	}
}
