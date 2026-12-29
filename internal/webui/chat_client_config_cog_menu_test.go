// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

// TestConfigCogMenuLivesInTitleBarAndRunsConfig pins the cog entry point in the
// title bar icon group, its menu mounted outside #gchat-topbar, and the
// `/config` command.run dispatch without touching the composer draft.
func TestConfigCogMenuLivesInTitleBarAndRunsConfig(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;
  var bar = doc.getElementById("gchat-topbar");
  var sb = doc.getElementById("gchat-sidebar");
  var main = doc.querySelector(".gchat-main");
  if (!bar || !main) return T.fail("topbar or .gchat-main missing");

  var cog = doc.getElementById("gchat-config-btn");
  if (!cog || !bar.contains(cog)) return T.fail("cog button #gchat-config-btn must be inside #gchat-topbar");
  var group = cog.parentNode;
  if (!group || String(group.className || "").indexOf("gchat-topbar-group") === -1) {
    return T.fail("cog must live inside a .gchat-topbar-group icon group");
  }
  var tools = doc.getElementById("gchat-tools-btn");
  var diag = doc.getElementById("gchat-diagnostics-btn");
  var disc = doc.getElementById("gchat-disclosure-toggle");
  if (!tools || group !== tools.parentNode) return T.fail("Tools button must share the topbar icon group with cog");
  if (!diag || group !== diag.parentNode) return T.fail("Diagnostics button must share the topbar icon group with cog");
  var dispMenu = doc.getElementById("gchat-display-menu");
  if (!disc || !dispMenu || !dispMenu.contains(disc) || bar.contains(disc)) {
    return T.fail("#gchat-disclosure-toggle must live inside #gchat-display-menu outside #gchat-topbar");
  }
  var ro = doc.getElementById("gchat-readonly-badge");
  if (!ro || ro.parentNode !== bar) return T.fail("#gchat-readonly-badge must live directly in #gchat-topbar");

  if (cog.getAttribute("type") !== "button") return T.fail("cog must be type=button");
  if (cog.getAttribute("aria-haspopup") !== "true") return T.fail("cog must have aria-haspopup=true");
  if (cog.getAttribute("aria-expanded") !== "false") return T.fail("cog must start aria-expanded=false");
  if (cog.getAttribute("aria-controls") !== "gchat-config-menu") return T.fail("cog aria-controls must reference gchat-config-menu");
  var svg = cog.querySelector("svg");
  if (!svg || !svg.querySelector("path")) return T.fail("cog must render a gear inline <svg> with path");

  if (bar.querySelectorAll("select").length !== 0) return T.fail("#gchat-topbar must never contain a <select>");

  var menu = doc.getElementById("gchat-config-menu");
  if (!menu) return T.fail("missing #gchat-config-menu");
  if (bar.contains(menu)) return T.fail("#gchat-config-menu must live outside #gchat-topbar");
  if (menu.parentNode !== main) return T.fail("#gchat-config-menu must be appended to .gchat-main");
  if (menu.hidden !== true) return T.fail("cog menu must start hidden");

  var themeSel = doc.getElementById("gchat-theme-select");
  var chk = doc.getElementById("gchat-show-reasoning");
  var cmdBtn = doc.getElementById("gchat-config-open-cmd");
  if (!themeSel || !menu.contains(themeSel)) return T.fail("#gchat-theme-select must live inside cog menu");
  if (themeSel.hidden === true || themeSel.hasAttribute("hidden")) return T.fail("theme select own .hidden must stay false");
  if (!chk || !menu.contains(chk)) return T.fail("#gchat-show-reasoning must live inside cog menu");
  var lbl = chk.parentNode;
  if (!lbl || lbl.tagName !== "LABEL" || lbl.getAttribute("for") !== "gchat-show-reasoning" ||
      String(lbl.className || "").indexOf("gchat-toggle") === -1 || (lbl.textContent || "").indexOf("Show reasoning") === -1) {
    return T.fail("Show reasoning checkbox must be inside label.gchat-toggle[for=gchat-show-reasoning]");
  }
  if (!cmdBtn || cmdBtn.tagName !== "BUTTON" || !menu.contains(cmdBtn)) return T.fail("menu missing #gchat-config-open-cmd button");
  if ((cmdBtn.textContent || "").indexOf("/config") === -1) return T.fail("/config button must show /config label");

  // Clicking /config closes menu once, sends one command.run, keeps draft intact.
  var input = doc.getElementById("gchat-input");
  input.value = "draft text keep me";
  cog.click();
  if (menu.hidden !== false || cog.getAttribute("aria-expanded") !== "true") {
    return T.fail("clicking cog must open menu and set aria-expanded=true");
  }
  cmdBtn.click();
  if (menu.hidden !== true || cog.getAttribute("aria-expanded") !== "false") {
    return T.fail("/config click must close cog menu once");
  }
  var cmds = T.actionsOf("command.run");
  if (cmds.length !== 1) return T.fail("expected exactly one command.run, got " + cmds.length);
  var body = cmds[0].bodyData && cmds[0].bodyData.body;
  if (!body || body.command !== "/config" || body.args !== "") {
    return T.fail("command.run body must be {command:'/config', args:''}, got " + JSON.stringify(body));
  }
  if (input.value !== "draft text keep me") return T.fail("/config click must not clear composer draft, got " + JSON.stringify(input.value));
  if (T.actionsOf("prompt.submit").length !== 0) return T.fail("/config must not send prompt.submit");

  // Reopening and running again works cleanly once per click.
  cog.click();
  if (menu.hidden !== false) return T.fail("second cog click must reopen menu");
  cmdBtn.click();
  if (T.actionsOf("command.run").length !== 2 || menu.hidden !== true) {
    return T.fail("second /config click must send one more command.run and close menu");
  }

  if (sb && (sb.contains(cog) || sb.contains(tools) || sb.contains(diag) || sb.contains(themeSel) || sb.contains(chk))) {
    return T.fail("sidebar must not contain titlebar or config-menu controls");
  }
  return T.ok();
  `)
}

// TestConfigCogMenuDismissalAndFocusHandling pins Escape (with focus returned
// to the cog and no turn cancellation leak), outside pointerdown dismissal,
// inside-menu pointerdown safety, and document listener non-multiplication.
func TestConfigCogMenuDismissalAndFocusHandling(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;
  var cog = doc.getElementById("gchat-config-btn");
  var menu = doc.getElementById("gchat-config-menu");
  var themeSel = doc.getElementById("gchat-theme-select");
  var chk = doc.getElementById("gchat-show-reasoning");
  var input = doc.getElementById("gchat-input");

  var downCount0 = (doc._listeners && doc._listeners.pointerdown || []).length;
  var keyCount0 = (doc._listeners && doc._listeners.keydown || []).length;

  cog.click();
  if (menu.hidden !== false) return T.fail("menu must open");

  // Pointerdown inside menu must NOT close it.
  menu.dispatchEvent(new window.Event("pointerdown", { bubbles: true }));
  chk.dispatchEvent(new window.Event("pointerdown", { bubbles: true }));
  if (menu.hidden !== false) return T.fail("pointerdown inside menu must not close it");

  // Controls inside the menu work unchanged while menu stays open.
  themeSel.value = "dark";
  themeSel.dispatchEvent(new window.Event("change", { bubbles: true }));
  if (doc.documentElement.dataset.theme !== "dark") return T.fail("theme select inside menu must apply dark theme");
  var beforeChk = chk.checked;
  chk.click();
  if (chk.checked === beforeChk) return T.fail("Show reasoning checkbox inside menu must toggle");
  chk.click();

  // Outside pointerdown closes menu without stealing focus from clicked target.
  input.focus();
  input.dispatchEvent(new window.Event("pointerdown", { bubbles: true }));
  if (menu.hidden !== true || cog.getAttribute("aria-expanded") !== "false") {
    return T.fail("outside pointerdown must close cog menu and set aria-expanded=false");
  }
  if (doc.activeElement !== input) return T.fail("outside pointerdown must not hijack focus to cog");

  // Escape while menu open closes it, focuses cog, and never leaks to turn.cancel.
  T.batch("turn.started", { turn_id: "t_menu_esc" });
  cog.click();
  if (menu.hidden !== false) return T.fail("menu must reopen for Escape test");
  chk.focus();
  T.key(chk, "Escape");
  if (menu.hidden !== true || cog.getAttribute("aria-expanded") !== "false") {
    return T.fail("Escape must close cog menu");
  }
  if (doc.activeElement !== cog) return T.fail("Escape must return focus to cog");
  if (T.actionsOf("turn.cancel").length !== 0) return T.fail("Escape closing cog menu must not cancel active turn");

  // Clicking cog twice toggles closed without leaving it open.
  cog.click();
  cog.click();
  if (menu.hidden !== true) return T.fail("second cog click must close menu");

  // Re-renders and open/close cycles never accumulate document listeners.
  for (var i = 0; i < 3; i++) {
    G.ui.render(T.ctx());
    cog.click();
    cog.click();
  }
  var downCount1 = (doc._listeners && doc._listeners.pointerdown || []).length;
  var keyCount1 = (doc._listeners && doc._listeners.keydown || []).length;
  if (downCount1 !== downCount0 || keyCount1 !== keyCount0) {
    return T.fail("document listeners multiplied: pointerdown " + downCount0 + "->" + downCount1 + ", keydown " + keyCount0 + "->" + keyCount1);
  }
  return T.ok();
  `)
}

// TestSidebarIsSessionsOnlyAndSegmentsInStatusBar pins the retired sidebar
// controls block and the relocation of non-quota plugin segments into
// #gchat-status-bar.
func TestSidebarIsSessionsOnlyAndSegmentsInStatusBar(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  var sb = doc.getElementById("gchat-sidebar");
  var bar = doc.getElementById("gchat-status-bar");
  var top = doc.getElementById("gchat-topbar");
  if (!sb || !bar) return T.fail("sidebar or status bar missing");
  if (!sb.querySelector("#gchat-sidebar-sessions")) return T.fail("sidebar must keep sessions");
  if (doc.querySelector(".gchat-sidebar-controls-section")) return T.fail("obsolete sidebar controls section must be retired");

  var segs = doc.getElementById("gchat-plugin-segments");
  if (!segs || segs.parentNode !== bar) return T.fail("#gchat-plugin-segments must live directly inside #gchat-status-bar");
  if (top && top.contains(segs)) return T.fail("#gchat-plugin-segments must not remain in #gchat-topbar");

  T.batch("plugin_segments.changed", { segments: [
    { id: "quota", text: "[5h:42%]", priority: 10 },
    { id: "repo", text: "branch main", priority: 20 }
  ] });
  if (segs.hidden || segs.textContent !== "branch main") {
    return T.fail("non-quota segment must render in status bar, got hidden=" + segs.hidden + " text=" + JSON.stringify(segs.textContent));
  }
  var quota = doc.getElementById("gchat-model-line-quota");
  if (!quota || quota.textContent.indexOf("[5h:42%]") === -1) return T.fail("quota must still render in model summary");

  var ro = doc.getElementById("gchat-readonly-badge");
  if (ro.hidden !== true) return T.fail("read-only badge must stay hidden in writable session");
  return T.ok();
  `)
}
