// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

// Issue 3: the TUI modeline collapses into ONE chat status line mounted at
// the top of the composer region — model summary + usage numbers, persona
// and autonomy selects, steering slot. It lives in the main chat panel so it
// stays visible with the sidebar closed, and never in the collapsible
// sidebar (which keeps only sessions and the tools/diagnostics controls).

func TestStatusBarMountsInComposerRegion(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  var bar = doc.getElementById("gchat-status-bar");
  if (!bar) return T.fail("status bar missing");
  if (bar.getAttribute("role") !== "status") return T.fail("status bar must be role=status");
  var region = doc.getElementById("gchat-composer-region");
  if (!region || !region.contains(bar)) return T.fail("status bar must live in the composer region");
  if (region.children[0] !== bar) return T.fail("status bar must be the first row of the composer region");
  var sb = doc.getElementById("gchat-sidebar");
  if (sb && sb.contains(bar)) return T.fail("status bar must not live in the sidebar");
  var top = doc.getElementById("gchat-topbar");
  if (top && top.contains(bar)) return T.fail("status bar must not live in the topbar");
  var composer = region.querySelector(".gchat-composer");
  if (!composer || !composer.contains(doc.getElementById("gchat-input"))) return T.fail("composer input must survive the rework");
  var summary = doc.getElementById("gchat-model-summary");
  if (!summary || !bar.contains(summary)) return T.fail("model summary must live in the status bar");
  if (summary.childNodes.length !== 1 || summary.children[0] !== doc.getElementById("gchat-model-line")) {
    return T.fail("model summary must have #gchat-model-line as its only child");
  }
  var modelLine = doc.getElementById("gchat-model-line");
  var inlineIds = ["gchat-model-line-provider", "gchat-model-line-name", "gchat-model-line-level", "gchat-model-line-quota", "gchat-usage-line", "gchat-context-indicator"];
  for (var i = 0; i < inlineIds.length; i++) {
    var part = bar.querySelector("#" + inlineIds[i]);
    if (!part || part.parentNode !== modelLine) return T.fail("#" + inlineIds[i] + " must be a direct child of #gchat-model-line");
  }
  for (var j = 0; j < ["gchat-context-progress", "gchat-context-text"].length; j++) {
    var sub = bar.querySelector("#" + ["gchat-context-progress", "gchat-context-text"][j]);
    if (!sub || sub.parentNode !== doc.getElementById("gchat-context-indicator") || !modelLine.contains(sub)) {
      return T.fail("context progress/text must live inside the inline #gchat-context-indicator");
    }
  }
  if (!bar.querySelector("#gchat-steer-target-slot")) return T.fail("status bar missing #gchat-steer-target-slot");
  // Issue 9: the brand wordmark stays in the main topbar, outside the sidebar.
  var title = doc.getElementById("gchat-topbar-title");
  if (!title || !top || !top.contains(title)) return T.fail("topbar wordmark missing");
  if (sb && sb.contains(title)) return T.fail("wordmark must not live in the sidebar");
  return T.ok();
  `)
}

// The usage line mirrors the TUI footer numbers, and the persona/autonomy
// selects still send mode.set from their new home in the status bar.
func TestStatusBarUsageAndPersonaActions(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  T.batch("status.changed", { total_input_tokens: 1500, total_output_tokens: 45500, speed_tok_per_sec: 12.5, tool_calls: 3, context_tokens: 5000, context_max_tokens: 10000 });
  var usage = doc.getElementById("gchat-usage-line");
  if (!usage) return T.fail("usage line missing");
  if (usage.hidden) return T.fail("usage line must become visible once data arrives");
  var text = usage.textContent;
  if (text.indexOf("↑1.5K") === -1) return T.fail("usage must show input tokens, got " + text);
  if (text.indexOf("↓45.5K") === -1) return T.fail("usage must show output tokens, got " + text);
  if (text.indexOf("12.5 tok/s") === -1) return T.fail("usage must show speed, got " + text);
  if (text.indexOf("TC:3") === -1) return T.fail("usage must show tool calls, got " + text);
  if (text.indexOf("50%/10K") === -1) return T.fail("usage must show context percent, got " + text);
  var line = doc.getElementById("gchat-model-line");
  if (!line) return T.fail("model line missing");
  var prov = doc.getElementById("gchat-model-line-provider");
  var name = doc.getElementById("gchat-model-line-name");
  if (!prov || !name || prov.textContent !== "" || name.textContent === "") return T.fail("model line must render the live model");

  var persona = doc.getElementById("gchat-mode-select");
  var autonomy = doc.getElementById("gchat-autonomy-select");
  if (!persona || !autonomy) return T.fail("persona/autonomy selects missing");
  persona.value = "coder";
  persona.dispatchEvent(new window.Event("change", { bubbles: true }));
  var acts = T.actionsOf("mode.set");
  if (acts.length !== 1) return T.fail("persona change must send one mode.set, got " + acts.length);
  var body = acts[0].bodyData && acts[0].bodyData.body;
  if (!body || body.mode !== "coder") return T.fail("mode.set must carry the major: " + JSON.stringify(body));
  autonomy.value = "solo";
  autonomy.dispatchEvent(new window.Event("change", { bubbles: true }));
  acts = T.actionsOf("mode.set");
  if (acts.length !== 2) return T.fail("autonomy change must send a second mode.set, got " + acts.length);
  body = acts[1].bodyData && acts[1].bodyData.body;
  if (!body || body.autonomy !== "solo") return T.fail("mode.set must carry autonomy: " + JSON.stringify(body));
  return T.ok();
  `)
}
