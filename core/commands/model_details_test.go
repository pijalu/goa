// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/provider"
)

// opencodeGoConfig is a config with the opencode-go provider configured but no
// models added yet — the state a user is in when browsing models to add.
func opencodeGoConfig() *config.Config {
	return &config.Config{
		ActiveProvider: "opencode-go",
		Providers: []config.ProviderConfig{{
			ID:       "opencode-go",
			Endpoint: "https://opencode.ai/inference/go/openai/v1",
		}},
	}
}

// TestModelRowDescription_IncludesCatalogDetails is the display regression for
// "the picker shows only the short model id": a row must carry the provider,
// the catalog display name, the context window, the price and the capability
// flags, in that order.
func TestModelRowDescription_IncludesCatalogDetails(t *testing.T) {
	cfg := opencodeGoConfig()
	got := modelRowDescription(cfg, "opencode-go", "deepseek-v4.1-flash", "deepseek-v4.1-flash")
	for _, want := range []string{"opencode-go", "DeepSeek V4.1 Flash", "1M ctx", "$0.15/0.6", "reasoning", "vision"} {
		if !strings.Contains(got, want) {
			t.Errorf("modelRowDescription = %q, want it to contain %q", got, want)
		}
	}
}

// TestModelRowDescription_ShowsModelNameWhenRowIDDiffers covers a configured
// model the catalog does not know (a local/custom model) whose id is a slug of
// its name: the underlying name must stay visible, since nothing else
// describes the row.
func TestModelRowDescription_ShowsModelNameWhenRowIDDiffers(t *testing.T) {
	cfg := opencodeGoConfig()
	got := modelRowDescription(cfg, "opencode-go", "my-local-model", "my-local-model-slug")
	if got != "opencode-go · model=my-local-model" {
		t.Errorf("modelRowDescription = %q, want the bare provider plus the model name", got)
	}
}

// TestModelRowDescription_UnknownModelKeepsBareProvider pins the fallback: a
// model the catalog does not know (custom/local endpoint) renders as the bare
// provider id, with no empty detail fragments.
func TestModelRowDescription_UnknownModelKeepsBareProvider(t *testing.T) {
	cfg := opencodeGoConfig()
	if got := modelRowDescription(cfg, "opencode-go", "my-local-model", "my-local-model"); got != "opencode-go" {
		t.Errorf("modelRowDescription = %q, want %q", got, "opencode-go")
	}
}

func TestFormatContextWindow(t *testing.T) {
	cases := map[int]string{
		0:         "",
		1_000_000: "1M",
		200_000:   "200k",
		128_000:   "128k",
		8_192:     "8192",
		1_234:     "1234",
	}
	for in, want := range cases {
		if got := formatContextWindow(in); got != want {
			t.Errorf("formatContextWindow(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestFormatPrice(t *testing.T) {
	cases := []struct {
		in, out float64
		want    string
	}{
		{0, 0, ""},
		{0.15, 0.6, "$0.15/0.6"},
		{0.66, 1.98, "$0.66/1.98"},
		// Catalog prices round-trip through per-token rates; a value that
		// comes back with float noise must still print as "1.98".
		{1.98, 1.9800000000000002, "$1.98/1.98"},
	}
	for _, tc := range cases {
		if got := formatPrice(tc.in, tc.out); got != tc.want {
			t.Errorf("formatPrice(%v, %v) = %q, want %q", tc.in, tc.out, got, tc.want)
		}
	}
}

func TestFormatModelDetails_NilIsEmpty(t *testing.T) {
	if got := formatModelDetails(nil); len(got) != 0 {
		t.Errorf("formatModelDetails(nil) = %v, want no fragments", got)
	}
}

func TestFormatModelDetails_SkipsUnsetFragments(t *testing.T) {
	d := &provider.ModelDetails{ID: "m", Name: "m"} // name == id, nothing else known
	if got := formatModelDetails(d); len(got) != 0 {
		t.Errorf("formatModelDetails = %v, want no fragments for an id-only entry", got)
	}
}

// TestConfiguredModelItems_CarryDetails checks the /model picker rows (the
// "› ✓ <id> ... (active)" lines) end to end: the active row is last-suffixed
// and the description carries the catalog details.
func TestConfiguredModelItems_CarryDetails(t *testing.T) {
	cfg := opencodeGoConfig()
	cfg.ActiveModel = "deepseek-v4-1-flash"
	cfg.Models = []config.ModelConfig{{
		ID:         "deepseek-v4-1-flash",
		ProviderID: "opencode-go",
		Model:      "deepseek-v4.1-flash",
	}}

	items := configuredModelItems(cfg, cfg.ActiveModel)
	if len(items) != 1 {
		t.Fatalf("configuredModelItems = %d items, want 1", len(items))
	}
	desc := items[0].Description
	for _, want := range []string{"opencode-go", "DeepSeek V4.1 Flash", "1M ctx", "$0.15/0.6", "(active)"} {
		if !strings.Contains(desc, want) {
			t.Errorf("Description = %q, want it to contain %q", desc, want)
		}
	}
}

// TestModelSearchLabel_MatchesDisplayName verifies a filter on the catalog
// display name finds the row even when the id and model name never spell it.
func TestModelSearchLabel_MatchesDisplayName(t *testing.T) {
	cfg := opencodeGoConfig()
	label := modelSearchLabel(cfg, "deepseek-v4.1-flash", "opencode-go", "deepseek-v4.1-flash")
	if !strings.Contains(label, "DeepSeek V4.1 Flash") {
		t.Errorf("SearchLabel = %q, want the catalog display name in the search space", label)
	}
}
