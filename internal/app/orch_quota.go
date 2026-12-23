// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"sync"
	"time"

	"github.com/pijalu/goa/plugins"
)

// defaultOrchQuotaTTL bounds how often a footer row's per-provider quota segment
// may enter goja (RenderProviderStatus) in response to orchestration events.
const defaultOrchQuotaTTL = 5 * time.Second

// quotaCacheEntry is a last-good quota string with its TTL expiry timestamp.
type quotaCacheEntry struct {
	text      string
	expiresAt time.Time
}

// orchQuotaStatusCache keeps last-good per-provider quota status strings so a
// skipped or failed plugin render (busy goja frame, transient throw) never
// blanks a role row's quota. Authoritative renders (ok=true), including an
// intentional empty string (no_api_key / unsupported provider), replace the
// cached entry.
//
// When ttl > 0 (production footer default), ok=true results also serve repeat
// lookups from cache until expiresAt so token-chunk-driven footer work never
// enters goja per chunk. Only ok=true renders are cached (a skipped ok=false
// render returns last-good text without extending TTL, so the next lookup
// retries). A ttl <= 0 (zero value) disables TTL caching (always render) and
// preserves plain last-good behavior. render/now are injectable for tests;
// replacing the UIBridge or calling reset invalidates the TTL cache.
type orchQuotaStatusCache struct {
	mu     sync.Mutex
	byProv map[string]quotaCacheEntry
	render func(string) (string, bool)
	now    func() time.Time
	ttl    time.Duration
	ui     *plugins.UIBridge
}

// forProvider returns the cached or freshly rendered quota status for pid.
func (c *orchQuotaStatusCache) forProvider(pid string, ui *plugins.UIBridge) string {
	return c.forProviderMode(pid, ui, false)
}

// forProviderFresh bypasses TTL freshness and renders now (still falling back
// to last-good on ok=false). Used by explicit plugin segment refresh ticks.
func (c *orchQuotaStatusCache) forProviderFresh(pid string, ui *plugins.UIBridge) string {
	return c.forProviderMode(pid, ui, true)
}

// reset clears cached entries (call on provider/config change).
func (c *orchQuotaStatusCache) reset() {
	c.mu.Lock()
	c.byProv = nil
	c.mu.Unlock()
}

func (c *orchQuotaStatusCache) renderer(ui *plugins.UIBridge) func(string) (string, bool) {
	if c.render != nil {
		return c.render
	}
	if ui == nil {
		return nil
	}
	return func(pid string) (string, bool) { return ui.RenderProviderStatus("quota", pid) }
}

func (c *orchQuotaStatusCache) clockNow() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// forProviderMode implements the TTL + last-good policy. Rendering runs outside
// c.mu so concurrent callers never hold the cache mutex across goja/bridge calls.
func (c *orchQuotaStatusCache) forProviderMode(pid string, ui *plugins.UIBridge, force bool) string {
	pid = strings.TrimSpace(pid)
	if pid == "" {
		return ""
	}
	render := c.renderer(ui)
	if render == nil {
		return ""
	}

	c.mu.Lock()
	if ui != nil && c.ui != ui {
		c.byProv = nil
		c.ui = ui
	}
	now := c.clockNow()
	if !force && c.ttl > 0 {
		if e, ok := c.byProv[pid]; ok && now.Before(e.expiresAt) {
			c.mu.Unlock()
			return e.text
		}
	}
	c.mu.Unlock()

	text, ok := render(pid)
	c.mu.Lock()
	defer c.mu.Unlock()
	if ok {
		if c.byProv == nil {
			c.byProv = make(map[string]quotaCacheEntry)
		}
		c.byProv[pid] = quotaCacheEntry{text: text, expiresAt: now.Add(c.ttl)}
		return text
	}
	return c.byProv[pid].text
}

// orchQuotaForProvider returns the per-provider quota segment for an explicit
// provider ID ("" when plugins are not loaded or pid is empty).
func (a *App) orchQuotaForProvider(pid string) string {
	return a.orchQuotaForProviderMode(pid, false)
}

// orchQuotaForProviderFresh renders quota bypassing TTL (explicit refresh ticks).
func (a *App) orchQuotaForProviderFresh(pid string) string {
	return a.orchQuotaForProviderMode(pid, true)
}

func (a *App) orchQuotaForProviderMode(pid string, forceFresh bool) string {
	if a.subs == nil {
		return ""
	}
	rt := a.subs.getPluginRT()
	if rt == nil || rt.ui == nil {
		return ""
	}
	if forceFresh {
		return a.subs.orchQuota.forProviderFresh(pid, rt.ui)
	}
	return a.subs.orchQuota.forProvider(pid, rt.ui)
}
