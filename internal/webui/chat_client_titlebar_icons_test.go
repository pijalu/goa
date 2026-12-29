// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

// Title-bar controls are icon-first: every control is a native button with an
// inline SVG child, an accessible name, a matching tooltip, and no bare text
// label. The icons are local DOM nodes created through createElementNS — no
// remote asset, no inline style, no inline event handler — so the strict CSP
// stays untouched.

import (
	"strings"
	"testing"
)

// titlebarIconControlsJS is the in-DOM assertion block shared by the icon
// control tests: it walks the three required title-bar controls and checks the
// icon/accessible-name/no-text-label contract on each.
const titlebarIconControlsJS = `
  var doc = window.document, T = window.__t;
  var controls = [
    { id: "gchat-sidebar-toggle", label: "Toggle sidebar" },
    { id: "gchat-tools-btn", label: "Configure tools" },
    { id: "gchat-diagnostics-btn", label: "Open diagnostics" },
    { id: "gchat-config-btn", label: "Settings" }
  ];
  for (var i = 0; i < controls.length; i++) {
    var want = controls[i];
    var b = doc.getElementById(want.id);
    if (!b) return T.fail("title bar missing #" + want.id);
    if (b.tagName !== "BUTTON") return T.fail(want.id + " must be a native button");
    if (b.getAttribute("type") !== "button") return T.fail(want.id + " must be type=button");
    if (b.getAttribute("aria-label") !== want.label) {
      return T.fail(want.id + " accessible name must be " + want.label + ", got " + b.getAttribute("aria-label"));
    }
    var title = String(b.getAttribute("title") || "");
    if (title.indexOf(want.label) !== 0) {
      return T.fail(want.id + " tooltip must start with " + want.label + ", got " + title);
    }
    var svg = b.querySelector("svg");
    if (!svg) return T.fail(want.id + " must carry an inline <svg> icon child");
    if (svg.getAttribute("aria-hidden") !== "true") return T.fail(want.id + " icon must be aria-hidden");
    if (svg.getAttribute("viewBox") !== "0 0 24 24") return T.fail(want.id + " icon must declare a viewBox");
    if (!svg.querySelector("path")) return T.fail(want.id + " icon must draw at least one path");
    // No bare text label: the only allowed text is the numeric count badge.
    if (!/^[0-9]*$/.test(String(b.textContent || ""))) {
      return T.fail(want.id + " must not carry a bare text label, got " + b.textContent);
    }
  }
`

func TestGoalIndicatorMarkersTooltipAndDetails(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;
  T.batch("goal.upsert", { goal: { goal_id: "g1", title: "Active plan", status: "active", updated_at_ms: 2, todos: [
    { title: "First", status: "done" }, { title: "Second", status: "pending" }, { title: "Third", status: "pending" }, { title: "Fourth", status: "pending" }, { title: "Fifth", status: "pending" }
  ] } });
  T.batch("goal.upsert", { goal: { goal_id: "g2", name: "Queued plan", status: "queued", updated_at_ms: 1, todos: [] } });
  var indicator = doc.getElementById("gchat-goal-indicator");
  if (!indicator || indicator.hidden) return T.fail("active goal indicator missing");
  if (indicator.getAttribute("title").indexOf("Active plan") === -1) return T.fail("hover title must show active goal: " + indicator.getAttribute("title") + " / " + JSON.stringify(G.getState().goalCardsByID));
  if (indicator.querySelector(".gchat-goal-markers").textContent !== "◈◈") return T.fail("goal count marker mismatch");
  if (indicator.querySelector(".gchat-goal-todo-markers").textContent !== "⬩⬩⬩+1") return T.fail("todo marker overflow mismatch");
  indicator.click();
  var panel = doc.getElementById("gchat-goal-details");
  if (!panel || panel.hidden) return T.fail("click must open goal details");
  if (panel.querySelectorAll(".gchat-goal-details-item").length !== 2) return T.fail("detail list must show both goals");
  if (panel.textContent.indexOf("Fifth") === -1) return T.fail("detail list must show full todo titles");
  return T.ok();
  `)
}

func TestPluginSegmentsRenderInWebUIStatusArea(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
 var T = window.__t, doc = window.document;
 // Quota segments render inline in the model summary line (W8); the standalone
 // status area stays hidden so the value never appears twice.
 T.batch("plugin_segments.changed", { segments: [{ id: "quota", text: "[5h:42%]", priority: 10 }] });
 var area = doc.getElementById("gchat-plugin-segments");
 if (!area || !area.hidden || area.textContent !== "") return T.fail("quota must not duplicate in the status area: " + (area && area.textContent));
 var quota = doc.getElementById("gchat-model-line-quota");
 if (!quota || quota.textContent.indexOf("[5h:42%]") === -1) return T.fail("quota must render in the summary line: " + (quota && quota.textContent));
 // A non-quota segment keeps the status area.
 T.batch("plugin_segments.changed", { segments: [{ id: "ctx", text: "ctx 25%", priority: 20 }] });
 if (area.hidden || area.textContent !== "ctx 25%") return T.fail("plain segment must render in status area: " + area.textContent);
 T.batch("plugin_segments.changed", { segments: [] });
 if (!area.hidden || area.textContent !== "") return T.fail("empty plugin segment update must clear status area");
 return T.ok();
 `)
}

func TestContextUsageShowsPercentInChatWithTokenTooltip(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  T.batch("status.changed", { context_tokens: 2500, context_max_tokens: 10000 });
  var indicator = doc.getElementById("gchat-context-indicator");
  var pct = doc.getElementById("gchat-context-text");
  if (!indicator || !pct) return T.fail("context indicator missing");
  if (pct.textContent !== "25%") return T.fail("context usage must show percentage, got " + pct.textContent);
  if (pct.getAttribute("title") !== "2500 / 10000 tokens") return T.fail("token count must be available on hover");
  if (doc.getElementById("gchat-context-chat-slot")) return T.fail("floating context chat slot above #gchat-scroll must be removed");
  var modelLine = doc.getElementById("gchat-model-line");
  if (!modelLine || !modelLine.contains(indicator)) return T.fail("context indicator must live inside the model summary line");
  if (doc.getElementById("gchat-topbar").contains(indicator)) return T.fail("context indicator must not remain in titlebar");
  return T.ok();
  `)
}

func TestTitlebarIconControlsUseInlineSVGAndAccessibleNames(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, titlebarIconControlsJS+`
  // Icons are real DOM nodes built through createElementNS; nothing in the
  // title bar carries a policy-blocked inline style or event handler.
  var bar = doc.getElementById("gchat-topbar");
  var sidebar = doc.getElementById("gchat-sidebar");
  if (!bar || !sidebar) return T.fail("title bar or sidebar missing");
  var statusBar = doc.getElementById("gchat-status-bar");
  if (!statusBar) return T.fail("chat status bar missing");
  var tools = doc.getElementById("gchat-tools-btn");
  var diag = doc.getElementById("gchat-diagnostics-btn");
  var cfgBtn = doc.getElementById("gchat-config-btn");
  if (!bar.contains(tools) || !bar.contains(diag) || !bar.contains(cfgBtn)) {
    return T.fail("title bar must host tools, diagnostics and settings cog icons");
  }
  if (sidebar.querySelector(".gchat-sidebar-controls-section")) {
    return T.fail("sidebar must be sessions-only, without controls section");
  }
  // The persona/autonomy selects live in the chat status bar above the
  // composer (issue 3); the title bar keeps no selects.
  var selects = bar.querySelectorAll("select");
  if (selects.length !== 0) return T.fail("title bar must not carry configuration selects");
  if (!statusBar.querySelector("#gchat-mode-select") || !statusBar.querySelector("#gchat-autonomy-select")) {
    return T.fail("chat status bar must host the persona and autonomy selects");
  }
  var all = bar.querySelectorAll("*");
  for (var i = 0; i < all.length; i++) {
    var attrs = all[i]._attrOrder || [];
    for (var a = 0; a < attrs.length; a++) {
      var an = String(attrs[a]).toLowerCase();
      if (an.indexOf("on") === 0 || an === "style") {
        return T.fail("title bar element has policy-blocked attribute " + an);
      }
      if (an === "href") {
        return T.fail("title bar element must not link out: " + an);
      }
      // The wordmark logo is the one sanctioned same-origin asset load.
      if (an === "src" && String(all[i].className || "").indexOf("gchat-topbar-logo") === -1) {
        return T.fail("title bar element must not load a resource: " + an + " on ." + all[i].className);
      }
    }
  }
  return T.ok();
`)
}

// TestTitlebarIconControlsCarryEnabledCountBadge proves the Tools control keeps
// the authoritative enabled count as a numeric badge and spells it out in the
// tooltip, never inventing a count for a catalogue the server did not send.
func TestTitlebarIconControlsCarryEnabledCountBadge(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var doc = window.document, T = window.__t;
  var btn = doc.getElementById("gchat-tools-btn");
  var badge = btn.querySelector(".gchat-tool-count");
  if (!badge) return T.fail("Tools control must contain the count badge");
  if (badge.getAttribute("aria-hidden") !== "true") return T.fail("count badge must be decorative");
  if (String(badge.textContent || "") !== "") return T.fail("empty catalogue must not show a count");

  T.batch("tools.changed", { tools: [
    { name: "read_file", label: "Read File", description: "Read a file from disk",
      enabled: true, available: true, restart_required: false },
    { name: "agent", label: "Agent", description: "Delegate work to a sub-agent",
      enabled: false, available: true, restart_required: false }
  ] });
  if (String(badge.textContent || "") !== "1") {
    return T.fail("badge must show the enabled count 1, got " + badge.textContent);
  }
  if (String(btn.getAttribute("title") || "").indexOf("1 enabled") === -1) {
    return T.fail("tooltip must spell out 1 enabled, got " + btn.getAttribute("title"));
  }
  // The accessible name never changes with the count.
  if (btn.getAttribute("aria-label") !== "Configure tools") {
    return T.fail("accessible name must stay Configure tools, got " + btn.getAttribute("aria-label"));
  }
  if (!/^[0-9]*$/.test(String(btn.textContent || ""))) {
    return T.fail("Tools control must not carry a bare text label, got " + btn.textContent);
  }
  return T.ok();
`)
}

// TestTitlebarIconsAreLocalInlineSvg pins the asset contract: the icon factory
// builds SVG nodes through createElementNS, injects no markup through
// innerHTML/outerHTML, and references no remote asset.
func TestTitlebarIconsAreLocalInlineSvg(t *testing.T) {
	t.Parallel()
	src, err := chatStaticAssets.ReadFile("assets/chat-ui.js")
	if err != nil {
		t.Fatalf("read embedded chat-ui.js: %v", err)
	}
	text := string(src)
	for _, needle := range []string{
		`createElementNS(ICON_NS, "svg")`,
		`createElementNS(ICON_NS, "path")`,
		`function svgIcon(`,
		`function iconBtn(`,
	} {
		if !strings.Contains(text, needle) {
			t.Errorf("chat-ui.js missing the inline-SVG icon factory piece %q", needle)
		}
	}
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML"} {
		if strings.Contains(text, bad) {
			t.Errorf("chat-ui.js must stay a local, markup-free icon builder; found %q", bad)
		}
	}
	// The only URL in the file is the SVG namespace constant: icons never
	// reference a remote asset.
	if got := strings.Count(text, "http"); got != 1 || !strings.Contains(text, `ICON_NS = "http://www.w3.org/2000/svg"`) {
		t.Errorf("chat-ui.js must reference no remote asset; found %d http occurrences", got)
	}
}
