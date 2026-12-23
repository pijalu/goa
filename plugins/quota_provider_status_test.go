// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package plugins

import (
	"fmt"
	"testing"

	"github.com/pijalu/goa/internal/ansi"
)

// loadQuotaEnvForProviderStatus configures several providers mapping to
// different fetchers (plus two aliases of the SAME fetcher to prove determinism)
// and seeds deterministic cache entries so no network is involved.
func loadQuotaEnvForProviderStatus(t *testing.T) *quotaTestEnv {
	t.Helper()
	env := newQuotaTestEnv(t)
	// Active provider deliberately differs from most queried providers so tests
	// prove explicit-provider rendering does not read activeProvider.
	env.setActiveProvider("opencode-go")
	env.setProvider("kimi-code", map[string]any{"id": "kimi-code", "provider": "kimi-code", "apiKey": "sk-kimi"})
	env.setProvider("my-kimi", map[string]any{"id": "my-kimi", "provider": "kimi"})
	env.setProvider("other-kimi", map[string]any{"id": "other-kimi", "provider": "kimi-code"})
	env.setProvider("opencode-go", map[string]any{"id": "opencode-go", "provider": "opencode-go", "apiKey": "sk-oc"})
	env.setProvider("local-llama", map[string]any{"id": "local-llama", "provider": "lm-studio", "endpoint": "http://localhost:1234/v1"})
	env.setProvider("custom-nq", map[string]any{"id": "custom-nq", "provider": "custom-nq", "apiKey": "sk-cq", "endpoint": "https://proxy.example.com/v1"})
	env.load(t)

	// Seed _cache directly: kimi windows intentionally unsorted (week first,
	// session second) to prove colorizedSegment sorts shortest-period first.
	// Limits use {used, limit, periodMs} entries as real fetchers produce.
	env.evalJS(t, `
		_cache["kimi"] = {
			plan: "kimi",
			limits: [
				{ label: "week", used: 18, limit: 100, periodMs: 604800000 },
				{ label: "5h", used: 42, limit: 100, periodMs: 18000000 }
			]
		};
		_cache["opencode"] = {
			plan: "opencode",
			limits: [
				{ label: "5h", used: 15, limit: 100, periodMs: 18000000 }
			]
		};
	`)
	return env
}

func renderQuotaStatusOK(t *testing.T, env *quotaTestEnv, pid string) string {
	t.Helper()
	txt, ok := env.segments.RenderProviderStatus("quota", pid)
	if !ok {
		t.Fatalf("RenderProviderStatus(quota, %q) returned ok=false, want authoritative render", pid)
	}
	return ansi.Strip(txt)
}

func TestQuotaProviderStatus_ExplicitProviderRendering(t *testing.T) {
	env := loadQuotaEnvForProviderStatus(t)

	cases := []struct {
		pid  string
		want string
	}{
		{"kimi-code", "[42%|18%]"},
		{"my-kimi", "[42%|18%]"},
		{"opencode-go", "[15%]"},
		{"local-llama", "[∞]"},
		{"custom-nq", ""}, // non-local provider with no quota fetcher: omit cleanly
	}
	for _, tc := range cases {
		t.Run(tc.pid, func(t *testing.T) {
			got := renderQuotaStatusOK(t, env, tc.pid)
			if got != tc.want {
				t.Errorf("RenderProviderStatus(quota, %q) = %q, want %q", tc.pid, got, tc.want)
			}
		})
	}

	// Switching active provider must NOT change explicit per-provider output,
	// while the active-provider segment tracks the active provider.
	before := renderQuotaStatusOK(t, env, "kimi-code")
	env.setActiveProvider("opencode-go")
	if after := renderQuotaStatusOK(t, env, "kimi-code"); after != before || after != "[42%|18%]" {
		t.Errorf("active provider switch changed kimi-code quota: before %q after %q", before, after)
	}
	if activeTxt := ansi.Strip(env.renderSegment()); activeTxt != "[15%]" {
		t.Errorf("active segment after switch = %q, want %q", activeTxt, "[15%]")
	}
}

func TestQuotaProviderStatus_FetcherIdForProviderDeterministic(t *testing.T) {
	env := loadQuotaEnvForProviderStatus(t)

	cases := []struct {
		in   string
		want string
	}{
		{"kimi-code", "kimi"},
		{"my-kimi", "kimi"},
		{"other-kimi", "kimi"},
		{"opencode-go", "opencode"},
		{"z.ai", "zai"},
		{"custom-nq", ""},
		{"local-llama", ""}, // fallback fetcher excluded from per-provider fetcher match
		{"", ""},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			// Repeat multiple times to catch map-iteration-order dependence.
			for i := 0; i < 20; i++ {
				expr := fmt.Sprintf("fetcherIdForProvider(%q)", tc.in)
				if got := env.evalJSValue(t, expr); got != tc.want {
					t.Fatalf("fetcherIdForProvider(%q) iter %d = %q, want %q", tc.in, i, got, tc.want)
				}
			}
		})
	}
}
