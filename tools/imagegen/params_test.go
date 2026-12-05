// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// shapeDefaultsConfig is a config whose shape defaults are both set, so a missing
// default is unambiguous: it was dropped, not absent.
func shapeDefaultsConfig() *config.Config {
	enabled := true
	return &config.Config{
		Tools: config.ToolsConfig{ImageGeneration: config.ImageGenConfig{
			Enabled:           &enabled,
			DefaultAspect:     "16:9",
			DefaultResolution: "2K",
		}},
	}
}

// TestApplyDefaultsRespectsRouteCapabilities is the rule behind §7.8: the tool's own
// default is a suggestion, so it is only sent to a route that publishes the knob. A
// size-only route (the hosted Responses tool) must receive no aspect at all, or every
// call would be rejected before the user chose anything.
func TestApplyDefaultsRespectsRouteCapabilities(t *testing.T) {
	cfg := shapeDefaultsConfig()
	cases := []struct {
		name       string
		caps       schema.ImageCapabilities
		requested  params
		wantAspect string
		wantRes    string
	}{
		{
			name:       "both supported",
			caps:       schema.ImageCapabilities{Size: true, Aspect: true, Resolution: true},
			wantAspect: "16:9",
			wantRes:    "2K",
		},
		{
			name: "size only",
			caps: schema.ImageCapabilities{Size: true},
		},
		{
			name:       "aspect only",
			caps:       schema.ImageCapabilities{Aspect: true},
			wantAspect: "16:9",
		},
		{
			name:    "resolution only",
			caps:    schema.ImageCapabilities{Resolution: true},
			wantRes: "2K",
		},
		{
			name:      "explicit size wins over every default",
			caps:      schema.ImageCapabilities{Size: true, Aspect: true, Resolution: true},
			requested: params{Size: "1024x1024"},
		},
		{
			name:       "explicit aspect is kept for the validator to judge",
			caps:       schema.ImageCapabilities{Size: true},
			requested:  params{Aspect: "3:2"},
			wantAspect: "3:2",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.requested.applyDefaults(cfg, tc.caps)
			if got.Aspect != tc.wantAspect {
				t.Fatalf("aspect = %q, want %q", got.Aspect, tc.wantAspect)
			}
			if got.Resolution != tc.wantRes {
				t.Fatalf("resolution = %q, want %q", got.Resolution, tc.wantRes)
			}
			if tc.requested.Size != "" && got.Size != tc.requested.Size {
				t.Fatalf("size = %q, want the requested %q kept", got.Size, tc.requested.Size)
			}
		})
	}
}

// hostedToolConfig is a Codex account with one configured model, which is the shape
// whose protocol publishes size but not aspect.
func hostedToolConfig(t *testing.T) *config.Config {
	t.Helper()
	enabled := true
	return &config.Config{
		Providers: []config.ProviderConfig{{
			ID:       "openai-codex",
			Endpoint: "https://chatgpt.com/backend-api",
		}},
		Models: []config.ModelConfig{{ID: "gpt-6-luna", ProviderID: "openai-codex"}},
		Tools: config.ToolsConfig{ImageGeneration: config.ImageGenConfig{
			Enabled:       &enabled,
			Models:        []string{"openai-codex/gpt-6-luna"},
			DefaultAspect: "16:9",
		}},
	}
}

// TestPrepareOmitsDefaultsTheRouteCannotHonour is the end-to-end regression: a call
// that names no shape must reach the hosted codec without an aspect, so validation
// passes at prepare time instead of failing on every call.
func TestPrepareOmitsDefaultsTheRouteCannotHonour(t *testing.T) {
	cfg := hostedToolConfig(t)
	dir := t.TempDir()
	tool := NewTool(Environment{
		Config:      func() *config.Config { return cfg },
		Credentials: anyCreds,
		ProjectDir:  func() string { return dir },
	})

	call, err := tool.prepare(cfg, params{Prompt: "a red fox in snow", Model: "openai-codex/gpt-6-luna"})
	if err != nil {
		t.Fatalf("prepare() error: %v", err)
	}
	if call.request.Aspect != "" || call.request.Resolution != "" {
		t.Fatalf("request carries aspect=%q resolution=%q, want neither on a hosted route",
			call.request.Aspect, call.request.Resolution)
	}
	if call.ref.API != schema.ApiOpenAIResponsesImages {
		t.Fatalf("ref.API = %q, want the hosted protocol", call.ref.API)
	}
}

// TestPrepareKeepsDefaultsOnCapableRoutes is the other half: dropping an unsupported
// default must not silently disable the feature on routes that do support it.
func TestPrepareKeepsDefaultsOnCapableRoutes(t *testing.T) {
	cfg := hostedToolConfig(t)
	cfg.Providers = []config.ProviderConfig{{ID: "openai", API: "openai", BaseURL: "https://api.openai.com/v1"}}
	cfg.Models = []config.ModelConfig{{ID: "gpt-image-1", ProviderID: "openai"}}
	cfg.Tools.ImageGeneration.Models = []string{"openai/gpt-image-1"}
	dir := t.TempDir()
	tool := NewTool(Environment{
		Config:      func() *config.Config { return cfg },
		Credentials: anyCreds,
		ProjectDir:  func() string { return dir },
	})

	call, err := tool.prepare(cfg, params{Prompt: "a red fox in snow", Model: "openai/gpt-image-1"})
	if err != nil {
		t.Fatalf("prepare() error: %v", err)
	}
	if call.request.Aspect != "16:9" {
		t.Fatalf("aspect = %q, want the configured default on a route that publishes it", call.request.Aspect)
	}
}
