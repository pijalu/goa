// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"sync"

	"github.com/pijalu/goa/plugins"
)

// orchQuotaStatusCache keeps last-good per-provider quota status strings so a
// skipped or failed plugin render (busy goja frame, transient throw) never
// blanks a role row's quota. Authoritative renders (ok=true), including an
// intentional empty string (no_api_key / unsupported provider), replace the
// cached entry.
type orchQuotaStatusCache struct {
	mu     sync.Mutex
	byProv map[string]string
}

// forProvider returns the quota status for pid using ui's "quota" provider
// status renderer, falling back to last-good text when ok=false. Never blocks
// on a busy goja runtime (the bridge wrapper uses non-blocking tryEnterFrame).
func (c *orchQuotaStatusCache) forProvider(pid string, ui *plugins.UIBridge) string {
	pid = strings.TrimSpace(pid)
	if pid == "" || ui == nil {
		return ""
	}
	text, ok := ui.RenderProviderStatus("quota", pid)
	c.mu.Lock()
	defer c.mu.Unlock()
	if ok {
		if c.byProv == nil {
			c.byProv = make(map[string]string)
		}
		c.byProv[pid] = text
		return text
	}
	return c.byProv[pid]
}

// orchQuotaForProvider returns the per-provider quota segment for an explicit
// provider ID ("" when plugins are not loaded or pid is empty).
func (a *App) orchQuotaForProvider(pid string) string {
	if a.subs == nil {
		return ""
	}
	rt := a.subs.getPluginRT()
	if rt == nil || rt.ui == nil {
		return ""
	}
	return a.subs.orchQuota.forProvider(pid, rt.ui)
}
