// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package provider

import (
	"sync"
	"testing"

	"github.com/pijalu/goa/config"
)

func concurrentActiveReaders(pm *ProviderManager, nReaders, iters int) *sync.WaitGroup {
	var wg sync.WaitGroup
	for g := 0; g < nReaders; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				if pc, model := pm.Active(); pc != nil {
					_ = pc.ID + model
				}
			}
		}()
	}
	return &wg
}

func concurrentSelectionConfig(base *config.Config, mid string) *config.Config {
	return &config.Config{
		ActiveProvider: "prov-a",
		ActiveModel:    mid,
		Providers:      base.Providers,
		Models:         base.Models,
	}
}

func runSelectionWrites(t *testing.T, pm *ProviderManager, base *config.Config, iters int) {
	t.Helper()
	for i := 0; i < iters; i++ {
		pid, mid := "prov-a", "model-a"
		if i%2 == 1 {
			pid, mid = "prov-b", "model-b"
		}
		if err := pm.SetActive(pid, mid); err != nil {
			t.Errorf("SetActive: %v", err)
			return
		}
		next := base
		if i%3 == 2 {
			next = concurrentSelectionConfig(base, mid)
		}
		pm.SetConfig(next)
	}
}

// TestProviderManagerActiveIsRaceFreeDuringConcurrentSetActive exercises the
// exact overlap behind `go test -race` in the TUI quota filmstrip: a background
// quota-plugin scheduler tick calls goa.config() -> sessionModelSelection() ->
// providerMgr.Active() on a timer goroutine while the user switches provider or
// model (SetActive) or a config reload lands (SetConfig -> applySelectionLocked).
func TestProviderManagerActiveIsRaceFreeDuringConcurrentSetActive(t *testing.T) {
	base := &config.Config{
		ActiveProvider: "prov-a",
		ActiveModel:    "model-a",
		Providers: []config.ProviderConfig{
			{ID: "prov-a", Name: "A", Provider: "kimi-code", Endpoint: "https://a.invalid/v1"},
			{ID: "prov-b", Name: "B", Provider: "zai", Endpoint: "https://b.invalid/v1"},
		},
		Models: []config.ModelConfig{
			{ID: "model-a", ProviderID: "prov-a", Model: "wire-a"},
			{ID: "model-b", ProviderID: "prov-b", Model: "wire-b"},
		},
	}
	pm := NewProviderManager(base)

	const iters = 300
	readers := concurrentActiveReaders(pm, 4, iters)
	var writer sync.WaitGroup
	writer.Add(1)
	go func() {
		defer writer.Done()
		runSelectionWrites(t, pm, base, iters)
	}()
	writer.Wait()
	readers.Wait()
}
