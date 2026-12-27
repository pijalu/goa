// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dop251/goja"
)

var chatPinnedInlineBootstrap = `(function(){try{var d=document.documentElement,t=localStorage.getItem("goa.chat.theme");if(t!=="dark"&&t!=="light"&&t!=="system"&&t!=="server")t="server";d.dataset.themePref=t;if(t==="dark"||t==="light")d.dataset.theme=t;else if(t==="system")d.dataset.theme=window.matchMedia("(prefers-color-scheme: light)").matches?"light":"dark";}catch(e){}})();`

func TestChatScriptsStaticCSPGrep(t *testing.T) {
	t.Parallel()
	checkChatScriptsForbiddenTokens(t)
	checkChatHTMLScriptOrder(t)
	checkChatAssetAllowlist(t)
}

func checkChatScriptsForbiddenTokens(t *testing.T) {
	t.Helper()
	forbidden := []string{
		"innerHTML", "outerHTML", "insertAdjacentHTML", "eval(", "new Function",
		".style.", "document.write", "style=", "new URL", "URLSearchParams", "execCommand",
	}
	for _, name := range chatScriptNames {
		src, err := chatStaticAssets.ReadFile("assets/" + name)
		if err != nil {
			t.Fatalf("read embedded %s: %v", name, err)
		}
		if len(src) < 1000 {
			t.Errorf("embedded %s looks like a placeholder (%d bytes)", name, len(src))
		}
		reportForbiddenTokens(t, name, string(src), forbidden)
	}
}

func reportForbiddenTokens(t *testing.T, name, text string, needles []string) {
	t.Helper()
	for _, needle := range needles {
		if idx := strings.Index(text, needle); idx >= 0 {
			line := 1 + strings.Count(text[:idx], "\n")
			t.Errorf("%s contains forbidden token %q at line %d", name, needle, line)
		}
	}
}

func checkChatHTMLScriptOrder(t *testing.T) {
	t.Helper()
	if !strings.Contains(chatHTMLTemplateText, `<html lang="en" data-theme="{{.Theme}}" data-theme-pref="server">`) {
		t.Error("chat.html missing verbatim <html> data-theme attributes")
	}
	if !strings.Contains(chatHTMLTemplateText, `<style nonce="{{.Nonce}}" id="gchat-theme">{{.ThemeCSS}}</style>`) {
		t.Error("chat.html missing verbatim #gchat-theme style element")
	}
	prev := -1
	for _, name := range chatScriptNames {
		needle := `<script defer src="/assets/` + name + `?v={{.ChatAssetV}}"></script>`
		pos := strings.Index(chatHTMLTemplateText, needle)
		if pos < 0 {
			t.Fatalf("chat.html missing script tag %s", needle)
		}
		if pos <= prev {
			t.Fatalf("chat.html script %s out of fixed load order", name)
		}
		prev = pos
	}
}

func checkChatAssetAllowlist(t *testing.T) {
	t.Helper()
	page := NewChatHTMLPage()
	for _, name := range []string{"chat.css", "chat-md.js", "chat-modal.js", "chat-ui.js", "chat.js"} {
		data, _, ok := page.Asset(name)
		if !ok || len(data) == 0 {
			t.Errorf("page.Asset(%q) failed or empty", name)
		}
	}
	for _, denied := range []string{"chat.html", "../chat.html", "assets/chat.js", "app.js", ""} {
		if _, _, ok := page.Asset(denied); ok {
			t.Errorf("page.Asset(%q) must be denied", denied)
		}
	}
}

func TestChatScriptsLoadOrderNoAutoBoot(t *testing.T) {
	t.Parallel()
	vm := loadScriptsInBareVM(t)

	var probe struct {
		Booted     bool   `json:"booted"`
		HasCtrl    bool   `json:"hasCtrl"`
		BootType   string `json:"bootType"`
		ReduceType string `json:"reduceType"`
		MDType     string `json:"mdType"`
		ModalType  string `json:"modalType"`
		UIType     string `json:"uiType"`
	}
	v, err := vm.RunString(`JSON.stringify({
		booted: window.GoaChat._booted === true,
		hasCtrl: window.GoaChat._controller !== null && window.GoaChat._controller !== undefined,
		bootType: typeof window.GoaChat.boot,
		reduceType: typeof window.GoaChat.protocol.reduceEnvelope,
		mdType: typeof window.GoaChat.md.renderMarkdown,
		modalType: typeof window.GoaChat.modal,
		uiType: typeof window.GoaChat.ui
	})`)
	if err != nil {
		t.Fatalf("probe scripts: %v", err)
	}
	if err := json.Unmarshal([]byte(v.String()), &probe); err != nil {
		t.Fatalf("decode probe: %v", err)
	}
	if probe.Booted || probe.HasCtrl {
		t.Fatalf("auto-boot ran despite _noAutoBoot=true: %+v", probe)
	}
	wantTypes := []string{"function", "function", "function", "object", "object"}
	gotTypes := []string{probe.BootType, probe.ReduceType, probe.MDType, probe.ModalType, probe.UIType}
	for i := range wantTypes {
		if gotTypes[i] != wantTypes[i] {
			t.Fatalf("GoaChat namespace types wrong: %+v", probe)
		}
	}

	h := newChatHarness(t)
	assertChatExprs(t, h, map[string]any{
		"window.GoaChat._booted":                          false,
		"window.__sockets.length":                         0,
		"document.getElementById('gchat-input') === null": true,
	})
}

func loadScriptsInBareVM(t *testing.T) *goja.Runtime {
	t.Helper()
	vm := goja.New()
	if _, err := vm.RunString(`globalThis.window = globalThis; window.GoaChat = { _noAutoBoot: true };`); err != nil {
		t.Fatalf("seed window: %v", err)
	}
	for _, name := range chatScriptNames {
		src, err := chatStaticAssets.ReadFile("assets/" + name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if _, err := vm.RunString(string(src)); err != nil {
			t.Fatalf("RunString %s without DOM: %v", name, err)
		}
	}
	return vm
}

func TestAutoBootAndExplicitBootIdempotent(t *testing.T) {
	t.Parallel()
	t.Run("explicit boot works with _noAutoBoot=true and is idempotent", checkExplicitBootIdempotent)
	t.Run("auto-boot immediate when readyState complete", checkAutoBootComplete)
	t.Run("auto-boot deferred to DOMContentLoaded when loading", checkAutoBootLoading)
}

func checkExplicitBootIdempotent(t *testing.T) {
	h := newChatHarness(t)
	h.run(`window.__c1 = window.GoaChat.boot(); window.__c2 = window.GoaChat.boot({});`)
	assertChatExprs(t, h, map[string]any{
		"window.__c1 === window.__c2":                      true,
		"window.__sockets.length":                          1,
		"document.querySelectorAll('#gchat-input').length": 1,
		"window.GoaChat.getState() !== null":               true,
	})
}

func checkAutoBootComplete(t *testing.T) {
	cfg := defaultChatHarnessConfig()
	cfg.AutoBoot = true
	cfg.ReadyState = "complete"
	h := newChatHarnessWith(t, cfg)
	assertChatExprs(t, h, map[string]any{
		"window.GoaChat._booted === true && window.GoaChat._controller !== null": true,
		"document.querySelectorAll('#gchat-input').length":                       1,
	})
}

func checkAutoBootLoading(t *testing.T) {
	cfg := defaultChatHarnessConfig()
	cfg.AutoBoot = true
	cfg.ReadyState = "loading"
	h := newChatHarnessWith(t, cfg)
	if h.boolVal("window.GoaChat._booted") {
		t.Fatal("must not boot synchronously while readyState is loading")
	}
	h.run(`document.dispatchEvent(new Event("DOMContentLoaded"));`)
	assertChatExprs(t, h, map[string]any{"window.GoaChat._booted": true})
}

func TestInlineBootstrapThemeScript(t *testing.T) {
	t.Parallel()
	const openTag = `<script nonce="{{.Nonce}}">`
	start := strings.Index(chatHTMLTemplateText, openTag)
	if start < 0 {
		t.Fatal("inline theme bootstrap script tag missing in chat.html")
	}
	start += len(openTag)
	end := strings.Index(chatHTMLTemplateText[start:], "</script>")
	if end < 0 {
		t.Fatal("inline theme bootstrap closing tag missing")
	}
	inlineSrc := chatHTMLTemplateText[start : start+end]
	if inlineSrc != chatPinnedInlineBootstrap {
		t.Fatalf("inline theme bootstrap must be verbatim static script:\ngot:  %s\nwant: %s", inlineSrc, chatPinnedInlineBootstrap)
	}

	cases := []struct {
		name        string
		pref        string
		htmlTheme   string
		mediaLight  bool
		throwStore  bool
		getterThrow bool
		wantPref    string
		wantTheme   string
	}{
		{name: "server default leaves prerendered theme", pref: "", htmlTheme: "light", wantPref: "server", wantTheme: "light"},
		{name: "dark pref", pref: "dark", htmlTheme: "light", wantPref: "dark", wantTheme: "dark"},
		{name: "light pref", pref: "light", htmlTheme: "dark", wantPref: "light", wantTheme: "light"},
		{name: "system light media", pref: "system", htmlTheme: "dark", mediaLight: true, wantPref: "system", wantTheme: "light"},
		{name: "system dark media", pref: "system", htmlTheme: "light", mediaLight: false, wantPref: "system", wantTheme: "dark"},
		{name: "invalid stored pref falls back server", pref: "neon", htmlTheme: "dark", wantPref: "server", wantTheme: "dark"},
		{name: "storage methods throwing swallowed by try/catch", pref: "light", htmlTheme: "dark", throwStore: true, wantPref: "server", wantTheme: "dark"},
		{name: "localStorage getter throwing swallowed by try/catch", pref: "light", htmlTheme: "dark", getterThrow: true, wantPref: "server", wantTheme: "dark"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := defaultChatHarnessConfig()
			cfg.Theme = tc.htmlTheme
			cfg.MediaLight = tc.mediaLight
			if tc.pref != "" {
				cfg.LocalStorage = map[string]string{"goa.chat.theme": tc.pref}
			}
			// Apply storage throw injection BEFORE running inline script (scripts load with _noAutoBoot=true).
			if tc.throwStore {
				cfg.PreGoaChatExtraJS = "__setStorageThrows(true);"
			} else if tc.getterThrow {
				cfg.PreGoaChatExtraJS = "__setStorageGetterThrows(true);"
			}
			h := newChatHarnessWith(t, cfg)
			h.run(inlineSrc)
			gotPref := h.str("document.documentElement.dataset.themePref")
			gotTheme := h.str("document.documentElement.dataset.theme")
			if gotPref != tc.wantPref || gotTheme != tc.wantTheme {
				t.Fatalf("bootstrap result themePref=%q theme=%q, want %q/%q", gotPref, gotTheme, tc.wantPref, tc.wantTheme)
			}
		})
	}
}
