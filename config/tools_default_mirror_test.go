// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"testing"

	"github.com/pijalu/goa/tools"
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
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cfg, err := NewCascadeLoader(t.TempDir(), "", nil).Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	for _, ct := range tools.ConfigurableTools() {
		stored, stated := BoolFlag(cfg, ct.FlagPath())
		if !stated {
			t.Fatalf("embedded default config states no value at %q for configurable tool %q",
				ct.FlagPath(), ct.Name)
		}
		want := ct.FlagValue(stored)
		if ct.Default != want {
			t.Errorf("ConfigurableTools() %s Default = %v, want %v (embedded default config %s = %v)",
				ct.Name, ct.Default, want, ct.FlagPath(), stored)
		}
	}
}
