// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

func TestThemeSelectOptionsAndLiveModes(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	changeJS := `
  function changeTheme(v) {
    sel.value = v;
    sel.dispatchEvent(new window.Event("change", { bubbles: true }));
  }
`
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t;
  var doc = window.document;
  var sel = doc.getElementById("gchat-theme-select");
  if (!sel) return T.fail("topbar must contain #gchat-theme-select");
  if (sel.getAttribute("aria-label") !== "Theme") return T.fail("theme select must be labelled Theme");
  if (sel.hidden === true || sel.hasAttribute("hidden")) return T.fail("theme select must be visible");

  var opts = sel.querySelectorAll("option");
  var wantVals = ["server", "system", "light", "dark"];
  var wantLabels = ["Server", "System", "Light", "Dark"];
  if (opts.length !== 4) return T.fail("theme select must expose exactly 4 options, got " + opts.length);
  for (var i = 0; i < 4; i++) {
    if (opts[i].value !== wantVals[i]) return T.fail("theme option " + i + " value=" + opts[i].value);
    if (opts[i].textContent !== wantLabels[i]) return T.fail("theme option " + i + " label=" + opts[i].textContent);
  }
  if (sel.value !== "server") return T.fail("boot must initialize theme select from server pref, got " + sel.value);
  `+changeJS+`

  // Authoritative server palette while in Server mode.
  T.batch("theme.changed", { theme: { mode: "dark", vars: { "--gchat-bg": "#101010" } } });
  var styleEl = doc.getElementById("gchat-theme");
  if (!styleEl) return T.fail("missing #gchat-theme style element");
  if (doc.documentElement.dataset.theme !== "dark") {
    return T.fail("server theme.changed must apply mode dark, got " + doc.documentElement.dataset.theme);
  }
  if (styleEl.textContent !== ":root{--gchat-bg:#101010;}") {
    return T.fail("server theme.changed must apply validated palette, got " + styleEl.textContent);
  }

  // Light override: immediate effect, persisted, server palette cleared.
  changeTheme("light");
  if (doc.documentElement.dataset.themePref !== "light") return T.fail("light pref must set data-theme-pref");
  if (doc.documentElement.dataset.theme !== "light") return T.fail("light pref must set data-theme light");
  if (window.localStorage.getItem("goa.chat.theme") !== "light") return T.fail("light pref must persist goa.chat.theme");
  if (styleEl.textContent !== "") return T.fail("light pref must clear server palette overrides, got " + styleEl.textContent);

  // Dark override.
  changeTheme("dark");
  if (doc.documentElement.dataset.themePref !== "dark") return T.fail("dark pref must set data-theme-pref");
  if (doc.documentElement.dataset.theme !== "dark") return T.fail("dark pref must set data-theme dark");
  if (window.localStorage.getItem("goa.chat.theme") !== "dark") return T.fail("dark pref must persist goa.chat.theme");
  if (styleEl.textContent !== "") return T.fail("dark pref must clear server palette overrides, got " + styleEl.textContent);

  // System override follows the media query.
  window.__setMediaMatches("(prefers-color-scheme: light)", true);
  changeTheme("system");
  if (doc.documentElement.dataset.themePref !== "system") return T.fail("system pref must set data-theme-pref");
  if (doc.documentElement.dataset.theme !== "light") return T.fail("system pref must follow light media query");
  if (window.localStorage.getItem("goa.chat.theme") !== "system") return T.fail("system pref must persist goa.chat.theme");
  if (styleEl.textContent !== "") return T.fail("system pref must clear server palette overrides, got " + styleEl.textContent);

  // A server theme event while locally overridden must not hijack the choice.
  T.batch("theme.changed", { theme: { mode: "dark", vars: { "--gchat-bg": "#202020" } } });
  if (doc.documentElement.dataset.theme !== "light") {
    return T.fail("server theme event must not override locally selected system pref");
  }
  if (styleEl.textContent !== "") {
    return T.fail("server theme event must not rewrite palette while overridden, got " + styleEl.textContent);
  }

  // Returning to Server applies the latest received palette, not stale startup CSS.
  changeTheme("server");
  if (doc.documentElement.dataset.theme !== "dark") {
    return T.fail("return to Server must apply latest theme mode, got " + doc.documentElement.dataset.theme);
  }
  if (styleEl.textContent !== ":root{--gchat-bg:#202020;}") {
    return T.fail("return to Server must apply latest palette, got " + styleEl.textContent);
  }
  if (window.localStorage.getItem("goa.chat.theme") !== "server") return T.fail("server pref must persist goa.chat.theme");
  return T.ok();
`)
}

func TestThemeSelectSystemListenerLifecycle(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t;
  var doc = window.document;
  var sel = doc.getElementById("gchat-theme-select");
  var mql = window.matchMedia("(prefers-color-scheme: light)");
  if (!mql || !mql._listeners) return T.fail("window.matchMedia must be instrumented");
  function listenerCount() { return mql._listeners.length; }
  function changeTheme(v) {
    sel.value = v;
    sel.dispatchEvent(new window.Event("change", { bubbles: true }));
  }

  if (listenerCount() !== 0) return T.fail("no system listener expected at boot, got " + listenerCount());
  changeTheme("system");
  if (listenerCount() !== 1) return T.fail("System must attach exactly one listener, got " + listenerCount());
  changeTheme("system");
  if (listenerCount() !== 1) return T.fail("repeated System selection must not accumulate listeners, got " + listenerCount());
  window.__setMediaMatches("(prefers-color-scheme: light)", true);
  if (doc.documentElement.dataset.theme !== "light") return T.fail("system listener must update theme on media change");
  window.__setMediaMatches("(prefers-color-scheme: light)", false);
  if (doc.documentElement.dataset.theme !== "dark") return T.fail("system listener must update dark on media change");

  changeTheme("light");
  if (listenerCount() !== 0) return T.fail("leaving System must remove the listener, got " + listenerCount());
  changeTheme("system");
  if (listenerCount() !== 1) return T.fail("returning to System must attach one listener, got " + listenerCount());
  var stale = mql._listeners[0];
  changeTheme("dark");
  if (listenerCount() !== 0) return T.fail("leaving System must remove the listener again, got " + listenerCount());
  if (typeof stale !== "function") return T.fail("captured system listener must be a function");
  var before = doc.documentElement.dataset.theme;
  stale({ type: "change", matches: true });
  if (doc.documentElement.dataset.theme !== before) {
    return T.fail("stale system callback must do nothing after leaving System");
  }
  changeTheme("server");
  if (listenerCount() !== 0) return T.fail("Server pref must not keep a system listener, got " + listenerCount());
  return T.ok();
`)
}

func TestThemeSelectBootSyncedFromStoredPreference(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		stored     string
		mediaLight bool
		wantPref   string
		wantSelect string
	}{
		{name: "no stored pref stays server", stored: "", wantPref: "server", wantSelect: "server"},
		{name: "stored dark", stored: "dark", wantPref: "dark", wantSelect: "dark"},
		{name: "stored light", stored: "light", wantPref: "light", wantSelect: "light"},
		{name: "stored system with light media", stored: "system", mediaLight: true, wantPref: "system", wantSelect: "system"},
		{name: "invalid stored pref falls back server", stored: "neon", wantPref: "server", wantSelect: "server"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := defaultChatHarnessConfig()
			cfg.Theme = "dark"
			cfg.MediaLight = tc.mediaLight
			if tc.stored != "" {
				cfg.LocalStorage = map[string]string{"goa.chat.theme": tc.stored}
			}
			h := newChatHarnessWith(t, cfg)
			chatBootCustom(h, "driver", false, nil, nil)
			if got := h.str(`window.document.getElementById("gchat-theme-select").value`); got != tc.wantSelect {
				t.Fatalf("theme select value = %q, want %q", got, tc.wantSelect)
			}
			if got := h.str(`window.document.documentElement.dataset.themePref`); got != tc.wantPref {
				t.Fatalf("data-theme-pref = %q, want %q", got, tc.wantPref)
			}
		})
	}
}

func TestThemeSelectReadOnlyAndInvalidValue(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	chatBootCustom(h, "driver", true, map[string]any{"serverReadOnly": true}, map[string]any{
		"status": map[string]any{"read_only": true, "read_only_reason": "maintenance window"},
	})
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t;
  var doc = window.document;
  var sel = doc.getElementById("gchat-theme-select");
  if (!sel) return T.fail("topbar must contain #gchat-theme-select in read-only");
  if (!U.effectiveReadOnly(G.getState())) return T.fail("precondition: session must be read-only");
  if (sel.disabled === true) return T.fail("Theme select is a local preference and must stay enabled in read-only");
  if (sel.getAttribute("aria-disabled") === "true") return T.fail("Theme select must not be aria-disabled in read-only");
  if (sel.getAttribute("aria-label") !== "Theme") return T.fail("Theme select must keep its accessible name in read-only");

  sel.value = "light";
  sel.dispatchEvent(new window.Event("change", { bubbles: true }));
  if (doc.documentElement.dataset.themePref !== "light") return T.fail("Theme change in read-only must apply");
  if (window.localStorage.getItem("goa.chat.theme") !== "light") return T.fail("Theme change in read-only must persist");

  // An invalid value handed to the control must not break the preference.
  sel.value = "neon";
  sel.dispatchEvent(new window.Event("change", { bubbles: true }));
  if (window.localStorage.getItem("goa.chat.theme") !== "server") {
    return T.fail("invalid theme value must fall back to server, got " + window.localStorage.getItem("goa.chat.theme"));
  }
  if (doc.documentElement.dataset.themePref !== "server") return T.fail("invalid theme value must apply server pref");
  if (G.ui.getThemePref() !== "server") return T.fail("getThemePref must report server after invalid value");
  return T.ok();
`)
}
