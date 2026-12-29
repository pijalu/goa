// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package plugins

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/ansi"
)

func TestQuotaSessionUsageShowsSessionModel(t *testing.T) {
	env := newQuotaTestEnv(t)
	env.load(t)

	env.evalJS(t, `goa.sessionUsage = function() {
		return { input: 1200, output: 345, turns: 7, provider: "local",
			model: "main-model", modelDisplay: "(local) main-model" };
	};`)
	out := env.callCommand("quota")

	for _, want := range []string{"Session Usage", "Model", "main-model", "Msgs", "Input", "Output"} {
		if !strings.Contains(out, want) {
			t.Errorf("/quota output missing %q:\n%s", want, out)
		}
	}

	// modelDisplay absent → falls back to model field without breaking table.
	env.evalJS(t, `goa.sessionUsage = function() {
		return { input: 10, output: 5, turns: 1, model: "bare-wire-model" };
	};`)
	table := env.evalJSValue(t, "renderSessionTable()")
	if !strings.Contains(table, "bare-wire-model") || !strings.Contains(table, "Msgs") {
		t.Errorf("renderSessionTable fallback missing bare model or Msgs column: %q", table)
	}
}

func TestQuotaStatusSegmentTracksSessionProviderSwitch(t *testing.T) {
	env := newQuotaTestEnv(t)
	env.setProvider("anthropic", map[string]any{"provider": "anthropic", "apiKey": "sk"})
	env.setProvider("zai", map[string]any{"provider": "zai", "apiKey": "zk"})
	env.setActiveProvider("anthropic")
	env.respond("api.anthropic.com/v1/usage", 200, `{"usage":{"session":{"used":37,"limit":100},"weekly":{"used":18,"limit":100}}}`)
	env.respond("api.z.ai/api/monitor/usage/quota/limit", 200, `{"data":{"level":"pro","limits":[
		{"type":"TOKENS_LIMIT","unit":6,"number":1,"percentage":71,"nextResetTime":1784656400096}
	]}}`)

	env.load(t)
	env.callCommand("quota", "refresh")
	segA := ansi.Strip(env.renderSegment())
	if !strings.Contains(segA, "37") {
		t.Fatalf("anthropic segment = %q, want 37", segA)
	}

	// Session switches provider (pluginConfigFor now reports session provider).
	env.setActiveProvider("zai")
	env.callCommand("quota", "refresh")
	segB := ansi.Strip(env.renderSegment())
	if !strings.Contains(segB, "71%") {
		t.Errorf("after switching session provider to zai, segment = %q, want 71%%", segB)
	}
	if strings.Contains(segB, "37%") {
		t.Errorf("segment still shows anthropic quota after session provider switch: %q", segB)
	}
}
