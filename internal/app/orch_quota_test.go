// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/plugins"
	"github.com/pijalu/goa/tui"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

func TestOrchQuotaStatusCache_LastGoodSemantics(t *testing.T) {
	var c orchQuotaStatusCache
	ui := plugins.NewUIBridge()

	if got := c.forProvider("", ui); got != "" {
		t.Fatalf("empty pid must return empty, got %q", got)
	}
	if got := c.forProvider("kimi-code", nil); got != "" {
		t.Fatalf("nil ui must return empty, got %q", got)
	}
	if got := c.forProvider("kimi-code", ui); got != "" {
		t.Fatalf("cold cache with unregistered renderer must return empty, got %q", got)
	}

	ui.RegisterProviderStatus("quota", func(string) (string, bool) { return "[10%]", true })
	if got := c.forProvider("kimi-code", ui); got != "[10%]" {
		t.Fatalf("fresh render got %q, want %q", got, "[10%]")
	}

	// Skipped render (busy VM / error) keeps last-good, ignoring returned text.
	ui.RegisterProviderStatus("quota", func(string) (string, bool) { return "[99%]", false })
	if got := c.forProvider("kimi-code", ui); got != "[10%]" {
		t.Fatalf("skipped render must keep last-good %q, got %q", "[10%]", got)
	}

	// Authoritative empty (no_api_key / unsupported provider) overwrites cache.
	ui.RegisterProviderStatus("quota", func(string) (string, bool) { return "", true })
	if got := c.forProvider("kimi-code", ui); got != "" {
		t.Fatalf("authoritative empty must overwrite cache, got %q", got)
	}
	ui.RegisterProviderStatus("quota", func(string) (string, bool) { return "", false })
	if got := c.forProvider("kimi-code", ui); got != "" {
		t.Fatalf("subsequent skip must keep authoritative empty, got %q", got)
	}
}

func TestOrchQuotaStatusCache_ConcurrentAccess(t *testing.T) {
	var c orchQuotaStatusCache
	ui := plugins.NewUIBridge()
	ui.RegisterProviderStatus("quota", func(pid string) (string, bool) { return "[" + pid + "]", true })

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				c.forProvider("prov-"+strings.Repeat("x", n%3), ui)
			}
		}(i)
	}
	wg.Wait()
}

func TestAppOrchQuotaForProvider_PluginRuntimeLookup(t *testing.T) {
	emptyApp := &App{}
	if got := emptyApp.orchQuotaForProvider("kimi-code"); got != "" {
		t.Fatalf("nil subs must return empty, got %q", got)
	}

	subs := testSubsystems()
	a := &App{subs: subs}
	if got := a.orchQuotaForProvider("kimi-code"); got != "" {
		t.Fatalf("nil plugin RT must return empty, got %q", got)
	}

	ui := plugins.NewUIBridge()
	ui.RegisterProviderStatus("quota", func(pid string) (string, bool) {
		if pid == "kimi-code" {
			return "[42%|18%]", true
		}
		return "[15%]", true
	})
	subs.setPluginRT(&pluginRuntime{ui: ui})

	if got := a.orchQuotaForProvider("kimi-code"); got != "[42%|18%]" {
		t.Errorf("orchQuotaForProvider(kimi-code) = %q, want [42%%|18%%]", got)
	}
	if got := a.orchQuotaForProvider("opencode-go"); got != "[15%]" {
		t.Errorf("orchQuotaForProvider(opencode-go) = %q, want [15%%]", got)
	}
}

func seedOrchViewRoles(v *orchpanel.MultiAgentView) {
	v.ApplyEvent(orchpanel.AgentViewEvent{
		Kind: orchpanel.EvAgentStarted, AgentID: "o-1", Role: "orchestrator",
		Provider: "kimi-code", Model: "k3-1-pro", Thinking: "xhigh", Status: "running",
		Stats: &orchpanel.AgentStatsDelta{TokensIn: 118200, TokensOut: 3900},
	})
	v.ApplyEvent(orchpanel.AgentViewEvent{
		Kind: orchpanel.EvAgentStarted, AgentID: "e-1", Role: "executor",
		Provider: "opencode-go", Model: "deepseek-v4-1-flash", Thinking: "xhigh", Status: "idle",
		Stats: &orchpanel.AgentStatsDelta{TokensIn: 5000, TokensOut: 1200},
	})
}

func stubQuotaUIBridge() *plugins.UIBridge {
	ui := plugins.NewUIBridge()
	ui.RegisterProviderStatus("quota", func(pid string) (string, bool) {
		switch pid {
		case "kimi-code":
			return "[42%]", true
		case "opencode-go":
			return "[15%]", true
		}
		return "", true
	})
	return ui
}

func TestUpdateOrchFooterStats_StructuredRowsAndClear(t *testing.T) {
	subs := testSubsystems()
	a := &App{subs: subs}
	subs.footer.SetData(tui.FooterData{Workdir: "/srv/goa", Mode: "yolo", Profile: "coding"})
	subs.footer.SetGitInfo(tui.GitInfo{Branch: "feat/orchestration"})
	subs.setPluginRT(&pluginRuntime{ui: stubQuotaUIBridge()})

	v := orchpanel.NewMultiAgentView("orchestration")
	seedOrchViewRoles(v)
	subs.agentView = v
	a.updateOrchFooterStats()

	assertActiveOrchFooterRows(t, subs.footer)
	subs.agentView = orchpanel.NewMultiAgentView("orchestration")
	a.updateOrchFooterStats()

	if subs.footer.OrchestrationActive() {
		t.Fatal("footer still OrchestrationActive after inactive view update")
	}
	lines := subs.footer.Render(140)
	if len(lines) != 2 {
		t.Fatalf("expected 2 chrome lines after run ends, got %d: %q", len(lines), lines)
	}
	if strings.Contains(ansi.Strip(strings.Join(lines, "\n")), "Orchestrator:") {
		t.Errorf("role labels leaked into cleared footer: %q", lines)
	}
}

func assertActiveOrchFooterRows(t *testing.T, f *tui.Footer) {
	t.Helper()
	data := f.Data()
	if !f.OrchestrationActive() {
		t.Fatal("footer must report OrchestrationActive")
	}
	if len(data.OrchestrationRows) != 2 {
		t.Fatalf("expected 2 structured rows, got %d", len(data.OrchestrationRows))
	}
	if data.OrchestrationStats != "" {
		t.Errorf("legacy OrchestrationStats should be empty on structured path: %q", data.OrchestrationStats)
	}
	assertOrchFooterRowStructs(t, data.OrchestrationRows)
	assertOrchFooterRenderedLines(t, f, 140)
}

func assertOrchFooterRowStructs(t *testing.T, rows []tui.OrchestrationRow) {
	t.Helper()
	want := []struct {
		label, quota string
		busy         bool
	}{
		{"Orchestrator:", "[42%]", true},
		{"Executor:", "[15%]", false},
	}
	for i, w := range want {
		r := rows[i]
		if r.Label != w.label || r.Quota != w.quota {
			t.Errorf("row %d label/quota = %q/%q, want %q/%q", i, r.Label, r.Quota, w.label, w.quota)
		}
		if r.Busy != w.busy || r.Active != w.busy {
			t.Errorf("row %d busy/active = %v/%v, want %v", i, r.Busy, r.Active, w.busy)
		}
	}
}

func assertOrchFooterRenderedLines(t *testing.T, f *tui.Footer, width int) {
	t.Helper()
	lines := f.Render(width)
	if len(lines) != 3 {
		t.Fatalf("expected 3 footer lines, got %d", len(lines))
	}
	for i, l := range lines {
		if ansi.Width(l) != width {
			t.Errorf("line %d width = %d, want %d", i, ansi.Width(l), width)
		}
	}
	assertOrchRenderedRoleSuffixes(t, ansi.Strip(lines[1]), ansi.Strip(lines[2]))
}

func assertOrchRenderedRoleSuffixes(t *testing.T, s1, s2 string) {
	t.Helper()
	if strings.Contains(s1, " - ") || strings.Contains(s2, " - ") {
		t.Errorf("unexpected ' - ' separator in role rows: %q / %q", s1, s2)
	}
	if !strings.HasSuffix(s1, "(kimi-code) k3-1-pro • xhigh [42%]") {
		t.Errorf("row 1 right side = %q", s1)
	}
	if !strings.HasSuffix(s2, "(opencode-go) deepseek-v4-1-flash • xhigh [15%]") {
		t.Errorf("row 2 right side = %q", s2)
	}
}

func TestPushPluginSegments_RefreshesOrchestrationRowQuota(t *testing.T) {
	sc := newOrchViewScenario(t, 120, 40)
	subs := sc.app.subs
	ui := plugins.NewUIBridge()
	ui.AddSegment(plugins.UISegmentDef{
		ID: "seg-a", Priority: 1,
		Render: func() (string, bool) { return "seg-a-text", true },
	})
	quotaVal := "[10%]"
	ui.RegisterProviderStatus("quota", func(string) (string, bool) { return quotaVal, true })
	subs.setPluginRT(&pluginRuntime{ui: ui})

	subs.footer.SetData(tui.FooterData{Workdir: "/w", Mode: "yolo"})
	v := orchpanel.NewMultiAgentView("orchestration")
	seedOrchViewRoles(v)
	subs.agentView = v

	sc.engine.ApplySync(func() { sc.app.pushPluginSegments(sc.engine) })
	rows := subs.footer.Data().OrchestrationRows
	if len(rows) != 2 || rows[0].Quota != "[10%]" {
		t.Fatalf("initial push quota rows = %+v, want row 0 quota [10%%]", rows)
	}
	assertPluginSegmentPresent(t, subs.footer.Data().PluginSegments, "seg-a", "seg-a-text")

	quotaVal = "[20%]"
	sc.engine.ApplySync(func() { sc.app.pushPluginSegments(sc.engine) })
	rows = subs.footer.Data().OrchestrationRows
	if len(rows) != 2 || rows[0].Quota != "[20%]" {
		t.Fatalf("after refresh quota rows = %+v, want row 0 quota [20%%]", rows)
	}
	assertPluginSegmentPresent(t, subs.footer.Data().PluginSegments, "seg-a", "seg-a-text")
}

func assertPluginSegmentPresent(t *testing.T, segs []tui.PluginSegment, id, text string) {
	t.Helper()
	for _, s := range segs {
		if s.ID == id {
			if s.Text != text {
				t.Errorf("segment %s text = %q, want %q", id, s.Text, text)
			}
			return
		}
	}
	t.Errorf("segment %s missing from %+v", id, segs)
}

// TestOrchQuotaForProvider_RealBundledPlugin proves end-to-end wiring from App
// through UIBridge and non-blocking goja frame into the real provider-quota JS.
func TestOrchQuotaForProvider_RealBundledPlugin(t *testing.T) {
	sc := newQuotaFilmstripScenario(t)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := ansi.Strip(sc.app.orchQuotaForProvider("local-llama")); got == "[∞]" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := ansi.Strip(sc.app.orchQuotaForProvider("local-llama")); got != "[∞]" {
		t.Fatalf("real plugin local-llama quota = %q, want [∞]", got)
	}
	// anthropic configured without key -> no_api_key -> authoritative empty.
	// local-llama renders [∞] without consulting the plugin's async _cache, so
	// the local check above can finish before the prime-at-load timer has
	// populated _cache. Poll fresh (bypassing TTL cache of the pending "[…]")
	// until the anthropic entry resolves; never relax the final assertion.
	awaitQuotaFreshEmpty(sc.app, "anthropic")
	if got := sc.app.orchQuotaForProvider("anthropic"); got != "" {
		t.Errorf("real plugin keyless anthropic quota = %q, want empty", got)
	}
	if got := sc.app.orchQuotaForProvider(""); got != "" {
		t.Errorf("empty provider id quota = %q, want empty", got)
	}
}

func awaitQuotaFreshEmpty(a *App, pid string) {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if a.orchQuotaForProviderFresh(pid) == "" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}
