// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package plugins

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/ansi"
)

func TestUIBridge_ProviderStatusRegistryContract(t *testing.T) {
	b := NewUIBridge()
	if txt, ok := b.RenderProviderStatus("quota", "kimi-code"); ok || txt != "" {
		t.Fatalf("unregistered kind must return (\"\", false), got (%q, %v)", txt, ok)
	}
	b.RegisterProviderStatus("quota", nil)
	if _, ok := b.RenderProviderStatus("quota", "kimi-code"); ok {
		t.Fatal("nil renderer must be ignored")
	}

	b.RegisterProviderStatus("quota", func(pid string) (string, bool) { return "v1:" + pid, true })
	if txt, ok := b.RenderProviderStatus("quota", "kimi-code"); !ok || txt != "v1:kimi-code" {
		t.Fatalf("registered renderer got (%q, %v), want (\"v1:kimi-code\", true)", txt, ok)
	}

	// Replacement for same kind; other kinds stay isolated.
	b.RegisterProviderStatus("quota", func(pid string) (string, bool) { return "v2", true })
	b.RegisterProviderStatus("other", func(pid string) (string, bool) { return "other:" + pid, true })
	if txt, _ := b.RenderProviderStatus("quota", "kimi-code"); txt != "v2" {
		t.Fatalf("replacement renderer not used: %q", txt)
	}
	if txt, _ := b.RenderProviderStatus("other", "p"); txt != "other:p" {
		t.Fatalf("other kind clobbered: %q", txt)
	}
}

func TestUIBridge_ProviderStatusRunsOutsideLockAndRecoversPanic(t *testing.T) {
	b := NewUIBridge()
	b.AddSegment(UISegmentDef{ID: "existing", Render: func() (string, bool) { return "s", true }})

	// Renderer re-enters UIBridge read and write methods. If RenderProviderStatus
	// held b.mu while invoking r, these calls would deadlock (writer inside RLock
	// or RLock re-entry under writer starvation). Bound with timeout.
	b.RegisterProviderStatus("quota", func(pid string) (string, bool) {
		segs := b.Segments()
		b.RegisterProviderStatus("nested-"+pid, func(string) (string, bool) { return "nested", true })
		return pid + ":" + segs[0].ID, true
	})

	done := make(chan string, 1)
	go func() {
		txt, ok := b.RenderProviderStatus("quota", "kimi-code")
		if !ok {
			txt = "NOT-OK"
		}
		done <- txt
	}()
	select {
	case got := <-done:
		if got != "kimi-code:existing" {
			t.Fatalf("re-entrant render got %q, want %q", got, "kimi-code:existing")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RenderProviderStatus deadlocked on re-entrant UIBridge call (lock held during callback)")
	}

	b.RegisterProviderStatus("quota", func(string) (string, bool) { panic("renderer blew up") })
	if txt, ok := b.RenderProviderStatus("quota", "kimi-code"); ok || txt != "" {
		t.Fatalf("panicking renderer must be recovered to (\"\", false), got (%q, %v)", txt, ok)
	}
}

func TestUIBridge_ProviderStatusConcurrentAccess(t *testing.T) {
	b := NewUIBridge()
	b.RegisterProviderStatus("quota", func(pid string) (string, bool) { return pid, true })

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				id := string(rune('a' + (n+j)%5))
				b.RegisterProviderStatus("quota", func(p string) (string, bool) { return p + id, true })
			}
		}(i)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				b.RenderProviderStatus("quota", "p")
				b.Segments()
			}
		}()
	}
	wg.Wait()
}

func newProviderStatusJSBridge(t *testing.T, src string) (*JSBridge, *UIBridge) {
	t.Helper()
	ctx := newExtendedContext(t, t.TempDir(), NewHTTPBridge())
	ctx.Extended.SegmentColor = func(name string) string {
		if name == "ok" {
			return "#3fb950"
		}
		return "#8b949e"
	}
	bridge := NewJSBridge(PluginDef{ID: "test", Entry: "plugin.js"}, ctx)
	if src != "" {
		unlock := bridge.enterFrame()
		if _, err := bridge.vm.RunString(src); err != nil {
			unlock()
			t.Fatalf("register provider status JS: %v", err)
		}
		unlock()
	}
	return bridge, ctx.Extended.UI
}

func TestJSBridge_RegisterProviderStatusResultsAndErrors(t *testing.T) {
	bridge, ui := newProviderStatusJSBridge(t, `
		goa.__ok = goa.ui.registerProviderStatus("quota", function(providerId) {
			if (providerId === "empty") { return ""; }
			if (providerId === "boom") { throw new Error("kaput"); }
			if (providerId === "obj") { return { text: "[15%]", color: "ok" }; }
			return "[q:" + providerId + "]";
		});
		goa.__badKind = goa.ui.registerProviderStatus("", function() { return "x"; });
		goa.__badFn = goa.ui.registerProviderStatus("badkind", 123);
	`)

	if got := goaResult(t, bridge, "__ok").String(); got != "provider status registered: quota" {
		t.Fatalf("register ok message = %q", got)
	}
	for _, prop := range []string{"__badKind", "__badFn"} {
		if got := goaResult(t, bridge, prop).String(); !strings.HasPrefix(got, "error:") {
			t.Errorf("expected error string for %s, got %q", prop, got)
		}
	}
	if _, ok := ui.RenderProviderStatus("badkind", "p"); ok {
		t.Fatal("invalid registration must not register renderer")
	}

	assertProviderStatusRender(t, ui, "kimi-code", true, "[q:kimi-code]")
	assertProviderStatusRender(t, ui, "empty", true, "")
	assertProviderStatusRender(t, ui, "boom", false, "")

	txt, ok := ui.RenderProviderStatus("quota", "obj")
	if !ok || ansi.Strip(txt) != "[15%]" || !strings.Contains(txt, ansi.Fg("#3fb950")) {
		t.Fatalf("{text,color} render got (%q, %v), want green %q", txt, ok, "[15%]")
	}
}

func assertProviderStatusRender(t *testing.T, ui *UIBridge, pid string, wantOK bool, wantText string) {
	t.Helper()
	txt, ok := ui.RenderProviderStatus("quota", pid)
	if ok != wantOK || txt != wantText {
		t.Errorf("RenderProviderStatus(quota, %q) = (%q, %v), want (%q, %v)", pid, txt, ok, wantText, wantOK)
	}
}

func TestJSBridge_ProviderStatusSkipsNonBlockingWhileVMFrameBusy(t *testing.T) {
	bridge, ui := newProviderStatusJSBridge(t, `
		goa.ui.registerProviderStatus("quota", function(providerId) {
			return "q:" + providerId;
		});
	`)

	leave, entered := bridge.tryEnterFrame()
	if !entered {
		t.Fatal("could not acquire VM frame for busy test")
	}

	type res struct {
		txt string
		ok  bool
	}
	ch := make(chan res, 1)
	go func() {
		txt, ok := ui.RenderProviderStatus("quota", "kimi-code")
		ch <- res{txt: txt, ok: ok}
	}()

	select {
	case r := <-ch:
		if r.ok || r.txt != "" {
			leave()
			t.Fatalf("busy VM must skip with (\"\", false), got (%q, %v)", r.txt, r.ok)
		}
	case <-time.After(2 * time.Second):
		leave()
		t.Fatal("RenderProviderStatus blocked on busy VM frame instead of skipping via tryEnterFrame")
	}
	leave()

	assertProviderStatusRender(t, ui, "kimi-code", true, "q:kimi-code")
}
