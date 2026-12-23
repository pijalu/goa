// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/plugins"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestOrchQuotaStatusCache_TTLFakeClock(t *testing.T) {
	t.Run("500_chunks_o1_renders", testQuotaTTL500ChunksO1)
	t.Run("per_provider_isolated_and_ttl_expiry", testQuotaTTLPerProviderExpiry)
	t.Run("last_good_and_authoritative_empty_semantics", testQuotaTTLLastGoodAndEmpty)
	t.Run("fresh_and_reset_and_bridge_change", testQuotaTTLFreshResetBridgeChange)
}

func testQuotaTTL500ChunksO1(t *testing.T) {
	clk := &fakeClock{now: time.Unix(5000, 0)}
	calls := 0
	c := orchQuotaStatusCache{
		ttl: 5 * time.Second,
		now: clk.Now,
		render: func(pid string) (string, bool) {
			calls++
			return "[42%]", true
		},
	}
	for i := 0; i < 500; i++ {
		if got := c.forProvider("kimi-code", nil); got != "[42%]" {
			t.Fatalf("call %d: forProvider = %q, want [42%%]", i, got)
		}
	}
	if calls != 1 {
		t.Errorf("render calls for 500 cached lookups at fixed clock = %d, want 1 (O(1), <= 2)", calls)
	}

	// Also verify through App footer build path with cached rows (multi-role).
	subs := testSubsystems()
	subs.orchQuota.ttl = c.ttl
	subs.orchQuota.now = c.now
	subs.orchQuota.render = c.render
	app := &App{subs: subs}
	v := orchpanel.NewMultiAgentView("orchestration")
	seedOrchViewRoles(v)
	subs.agentView = v
	before := calls
	for i := 0; i < 500; i++ {
		app.buildOrchFooterRow(v.Rows()[0])
	}
	if delta := calls - before; delta != 0 {
		t.Errorf("render calls during 500 buildOrchFooterRow calls within TTL = %d, want 0", delta)
	}
}

func testQuotaTTLPerProviderExpiry(t *testing.T) {
	clk := &fakeClock{now: time.Unix(6000, 0)}
	counts := map[string]int{}
	c := orchQuotaStatusCache{
		ttl: 5 * time.Second,
		now: clk.Now,
		render: func(pid string) (string, bool) {
			counts[pid]++
			return "[" + pid + "]", true
		},
	}

	c.forProvider("prov-a", nil)
	c.forProvider("prov-b", nil)
	if counts["prov-a"] != 1 || counts["prov-b"] != 1 {
		t.Fatalf("cold render counts = %v, want 1 each (cached separately)", counts)
	}

	clk.Advance(4 * time.Second)
	c.forProvider("prov-a", nil)
	c.forProvider("prov-b", nil)
	if counts["prov-a"] != 1 || counts["prov-b"] != 1 {
		t.Fatalf("counts before TTL expiry = %v, want still 1 each", counts)
	}

	clk.Advance(2 * time.Second) // now 6s since cold fill > 5s TTL
	if got := c.forProvider("prov-a", nil); got != "[prov-a]" {
		t.Errorf("after expiry forProvider(prov-a) = %q, want [prov-a]", got)
	}
	if counts["prov-a"] != 2 {
		t.Errorf("prov-a renders after expiry = %d, want 2", counts["prov-a"])
	}
}

func testQuotaTTLLastGoodAndEmpty(t *testing.T) {
	clk := &fakeClock{now: time.Unix(7000, 0)}
	calls := 0
	renderer := func(pid string) (string, bool) { return "[10%]", true }
	c := orchQuotaStatusCache{
		ttl:    5 * time.Second,
		now:    clk.Now,
		render: func(pid string) (string, bool) { calls++; return renderer(pid) },
	}

	c.forProvider("kimi", nil)
	clk.Advance(6 * time.Second)
	renderer = func(pid string) (string, bool) { return "[99%]", false } // busy goja frame / skip
	if got := c.forProvider("kimi", nil); got != "[10%]" {
		t.Errorf("skipped refresh must return last-good [10%%], got %q", got)
	}
	beforeRetry := calls
	c.forProvider("kimi", nil) // failed refresh must not extend TTL
	if calls != beforeRetry+1 {
		t.Errorf("expected immediate retry render after failed refresh, calls %d -> %d", beforeRetry, calls)
	}

	// Authoritative empty overwrites last-good once TTL expired.
	clk.Advance(6 * time.Second)
	renderer = func(pid string) (string, bool) { return "", true }
	if got := c.forProvider("kimi", nil); got != "" {
		t.Errorf("authoritative empty after TTL expiry = %q, want empty", got)
	}
	if got := c.forProvider("kimi", nil); got != "" {
		t.Errorf("cached authoritative empty = %q, want empty", got)
	}
}

func testQuotaTTLFreshResetBridgeChange(t *testing.T) {
	clk := &fakeClock{now: time.Unix(8000, 0)}
	calls := 0
	text := "[10%]"
	c := orchQuotaStatusCache{
		ttl: 5 * time.Second,
		now: clk.Now,
		render: func(pid string) (string, bool) {
			calls++
			return text, true
		},
	}
	c.forProvider("kimi", nil)
	text = "[20%]"
	if got := c.forProviderFresh("kimi", nil); got != "[20%]" {
		t.Errorf("forProviderFresh = %q, want immediate [20%%]", got)
	}
	if got := c.forProvider("kimi", nil); got != "[20%]" {
		t.Errorf("forProvider after Fresh = %q, want updated cached [20%%]", got)
	}
	c.reset()
	c.forProvider("kimi", nil)
	if calls != 3 {
		t.Errorf("render calls after reset = %d, want 3 (cold then fresh then post-reset)", calls)
	}

	// Bridge pointer replacement invalidates cached TTL entries automatically.
	ui1 := plugins.NewUIBridge()
	ui1.RegisterProviderStatus("quota", func(string) (string, bool) { return "[ui1]", true })
	ui2 := plugins.NewUIBridge()
	ui2.RegisterProviderStatus("quota", func(string) (string, bool) { return "[ui2]", true })
	var c2 orchQuotaStatusCache
	if got := c2.forProvider("p", ui1); got != "[ui1]" {
		t.Fatalf("ui1 initial = %q, want [ui1]", got)
	}
	c2.ttl = 5 * time.Second
	if got := c2.forProvider("p", ui2); got != "[ui2]" {
		t.Errorf("ui2 after bridge switch = %q, want [ui2] (cache reset on bridge change)", got)
	}
}
