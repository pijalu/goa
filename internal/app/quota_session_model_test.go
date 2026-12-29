// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	agentic "github.com/pijalu/goa/internal/agentic"
	agenticprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/provider"
)

func quotaDivergentConfig() *config.Config {
	return &config.Config{
		ActiveProvider: "alt",
		ActiveModel:    "alt-model",
		Providers: []config.ProviderConfig{
			{ID: "alt", Name: "Alt", Provider: "anthropic", Endpoint: "https://alt.example.com/v1", APIKey: "alt-key"},
			{ID: "local", Name: "Local", Provider: "openai", Endpoint: "https://local.example.com/v1", APIKey: "local-key"},
		},
		Models: []config.ModelConfig{
			{ID: "alt-model", ProviderID: "alt", Model: "alt-wire"},
			{ID: "main-model", ProviderID: "local", Model: "wire-main"},
		},
	}
}

func quotaBoundAgentMgr() *core.AgentManager {
	am := core.NewAgentManager(&config.Config{}, nil, nil, nil, event.MakeBus(4, 4, 4, 4), "")
	am.SetActiveAgentForTest(agentic.NewAgent(agentic.Config{
		Model: agenticprovider.Model{
			ID:      "main-model",
			Name:    "main-model",
			BaseURL: "https://local.example.com/v1/chat/completions",
		},
	}))
	return am
}

func TestPluginConfigReflectsBoundSessionModel(t *testing.T) {
	subs := testSubsystems()
	subs.cfg = quotaDivergentConfig()
	subs.providerMgr = provider.NewProviderManager(subs.cfg)
	subs.agentMgr = quotaBoundAgentMgr()

	// Another instance hot-reloaded/persisted a different default and added a
	// new provider profile: liveConfig() changes, s.cfg stays at boot.
	external := subs.cfg.DeepCopy()
	external.ActiveProvider = "alt"
	external.ActiveModel = "alt-model"
	external.Providers = append(external.Providers, config.ProviderConfig{
		ID: "added-hot", Name: "Hot", Provider: "openai",
		Endpoint: "https://added.example.com/v1", APIKey: "hot-key",
	})
	subs.publishConfigSnapshot(external)

	pcfg := pluginConfigFor(subs)
	if got := pcfg["activeProvider"]; got != "local" {
		t.Errorf("pluginConfigFor activeProvider = %v, want session bound provider %q", got, "local")
	}
	if got := pcfg["activeModel"]; got != "main-model" {
		t.Errorf("pluginConfigFor activeModel = %v, want session bound model %q", got, "main-model")
	}
	providers := pluginProvidersMap(subs)
	if _, ok := providers["added-hot"]; !ok {
		t.Errorf("pluginProvidersMap missing hot-added provider 'added-hot' (read stale s.cfg.Providers?): keys=%v", keysOfProviders(providers))
	}

	subs.cfg = nil // boot pointer cleared: live snapshot must still serve plugins
	pcfgNilBoot := pluginConfigFor(subs)
	if got := pcfgNilBoot["activeProvider"]; got != "local" {
		t.Errorf("with nil boot cfg, pluginConfigFor activeProvider = %v, want %q", got, "local")
	}
}

func keysOfProviders(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestPluginConfigUnboundUsesLiveSessionSelection(t *testing.T) {
	subs := testSubsystems()
	boot := quotaDivergentConfig()
	subs.cfg = boot
	pm := provider.NewProviderManager(boot.DeepCopy())
	subs.providerMgr = pm
	// Publish a snapshot with alt/alt-model so pm.SetActive mutates only pm's
	// config, leaving cfgStore and s.cfg on alt (external instance default).
	liveSnap := boot.DeepCopy()
	subs.publishConfigSnapshot(liveSnap)
	if err := pm.SetActive("local", "main-model"); err != nil {
		t.Fatalf("SetActive: %v", err)
	}

	pcfg := pluginConfigFor(subs)
	if got := pcfg["activeProvider"]; got != "local" {
		t.Errorf("unbound activeProvider = %v, want live session provider %q", got, "local")
	}
	if got := pcfg["activeModel"]; got != "main-model" {
		t.Errorf("unbound activeModel = %v, want live session model %q (not stale alt-model)", got, "main-model")
	}
}

func TestBoundProviderIDUsesLiveConfigEndpoints(t *testing.T) {
	subs := testSubsystems()
	subs.cfg = quotaDivergentConfig()
	subs.cfg.Providers = subs.cfg.Providers[:1] // only alt in static boot cfg
	subs.providerMgr = provider.NewProviderManager(subs.cfg)
	subs.agentMgr = quotaBoundAgentMgr()

	live := subs.cfg.DeepCopy()
	live.Providers = append([]config.ProviderConfig(nil), quotaDivergentConfig().Providers...)
	subs.publishConfigSnapshot(live)

	mdl := subs.agentMgr.ActiveModel()
	if got := boundProviderID(subs, mdl); got != "local" {
		t.Errorf("boundProviderID = %q, want %q resolved from liveConfig endpoints", got, "local")
	}
}

func TestSessionUsageSnapshotIncludesSessionModel(t *testing.T) {
	subs := testSubsystems()
	subs.cfg = quotaDivergentConfig()
	subs.providerMgr = provider.NewProviderManager(subs.cfg)
	subs.agentMgr = quotaBoundAgentMgr()

	a := New(subs)
	snap := a.sessionUsageSnapshot()
	if got := snap["provider"]; got != "local" {
		t.Errorf("sessionUsage provider = %v, want %q", got, "local")
	}
	if got := snap["model"]; got != "main-model" {
		t.Errorf("sessionUsage model = %v, want %q", got, "main-model")
	}
	md, _ := snap["modelDisplay"].(string)
	if !strings.Contains(md, "main-model") || !strings.Contains(md, "local") {
		t.Errorf("sessionUsage modelDisplay = %q, want status-bar model display %q", md, activeModelDisplay(subs))
	}
}
