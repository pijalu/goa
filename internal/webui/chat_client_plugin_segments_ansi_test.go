// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

// The provider-quota plugin wraps each window percentage in an SGR RGB
// sequence (via goa.segmentColor) so the terminal footer can color it. Quota
// segments now render inline in the model summary line (W8) — the standalone
// status area must not duplicate them — while other segments keep the
// readable-span rendering and an empty update clears.
func TestPluginSegmentsQuotaANSIRendersReadableColors(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  var area = doc.getElementById("gchat-plugin-segments");
  if (!area) return T.fail("plugin status area missing");
  var summaryQuota = doc.getElementById("gchat-model-line-quota");
  if (!summaryQuota) return T.fail("model summary quota slot missing");

  T.batch("plugin_segments.changed", { segments: [
    { id: "quota", text: "[\u001b[38;2;63;185;80m11%\u001b[0m|\u001b[38;2;248;81;73m3%\u001b[0m]", priority: 10 }
  ] });
  if (!area.hidden || area.textContent !== "") {
    return T.fail("quota-only update must hide the standalone status area, got " + JSON.stringify(area.textContent));
  }
  var spans = summaryQuota.querySelectorAll(".gchat-quota-value[data-quota-tone]");
  if (spans.length !== 2) return T.fail("each colored window must be a quota span in the summary line, got " + spans.length);
  if (spans[0].textContent !== "11%" || spans[0].getAttribute("data-quota-tone") !== "ok") {
    return T.fail("green window must render as ok tone, got " + JSON.stringify(spans[0].textContent) + "/" + spans[0].getAttribute("data-quota-tone"));
  }
  if (spans[1].textContent !== "3%" || spans[1].getAttribute("data-quota-tone") !== "critical") {
    return T.fail("red window must render as critical tone, got " + JSON.stringify(spans[1].textContent) + "/" + spans[1].getAttribute("data-quota-tone"));
  }

  // Non-quota segments keep the status area; quota stays summary-only.
  T.batch("plugin_segments.changed", { segments: [
    { id: "ctx", text: "ctx 25%", priority: 20 },
    { id: "quota", text: "[\u001b[38;2;210;153;34m19%\u001b[0m]", priority: 10 }
  ] });
  if (area.hidden) return T.fail("non-quota segments must keep the status area visible");
  if (area.textContent.indexOf("ctx 25%") === -1) {
    return T.fail("plain segment must render in status area, got " + JSON.stringify(area.textContent));
  }
  if (area.textContent.indexOf("19%") !== -1 || area.textContent.indexOf("\u001b") !== -1) {
    return T.fail("quota must not duplicate into the status area, got " + JSON.stringify(area.textContent));
  }
  var warn = summaryQuota.querySelector(".gchat-quota-value[data-quota-tone='warn']");
  if (!warn || warn.textContent !== "19%") return T.fail("orange window must render as warn tone in summary line");

  T.batch("plugin_segments.changed", { segments: [] });
  if (!area.hidden || area.textContent !== "") return T.fail("empty segment update must clear status area");
  return T.ok();
  `)
}

// The model-details dialog and the status area share one quota parser, so the
// dialog keeps its readable colored quota after the parser moved to chat-ui.js.
func TestModelDetailsDialogQuotaUsesSharedANSIParser(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  if (!window.GoaChat.ui || typeof window.GoaChat.ui.quotaStatusFragment !== "function") {
    return T.fail("shared quota parser must be exposed on GoaChat.ui");
  }
  T.batch("plugin_segments.changed", { segments: [{ id: "quota", text: "[\u001b[38;2;63;185;80m42%\u001b[0m]", priority: 10 }] });
  var M = window.GoaChat.modal;
  var rec = M.openModelDetails(window.__t.ctx());
  var dlg = rec.dlg;
  var quota = dlg.querySelector(".gchat-model-quota .gchat-quota-value");
  if (!quota || quota.textContent !== "42%" || quota.getAttribute("data-quota-tone") !== "ok") {
    return T.fail("dialog quota must render through the shared parser");
  }
  if (dlg.textContent.indexOf("\u001b") !== -1) return T.fail("dialog must not print raw ANSI escapes");
  M.closeDialogProgrammatic(dlg);
  return T.ok();
  `)
}
