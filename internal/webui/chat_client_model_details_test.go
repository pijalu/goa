// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

func TestModelDetailsDialogShowsActiveModelCapabilities(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  T.batch("model.changed", {
    model: { provider: "p1", model: "m1", label: "Model One", context_window: 128000, vision: true },
    available_models: [{ provider: "p1", model: "m1", label: "Model One", context_window: 128000, vision: true }]
  });
  T.batch("status.changed", { context_tokens: 2500, context_max_tokens: 10000 });
  T.batch("plugin_segments.changed", { segments: [{ id: "quota", text: "[\u001b[38;2;63;185;80m42%\u001b[0m]", priority: 10 }] });
  var btn = doc.getElementById("gchat-model-details-btn");
  if (btn) return T.fail("model details compact button was replaced by the summary/picker");
  var M = window.GoaChat && window.GoaChat.modal;
  if (!M || !M.openModelDetails) return T.fail("openModelDetails API must remain for the details dialog");
  M.openModelDetails(window.__t.ctx());
  var dlg = doc.querySelector("dialog.gchat-modal");
  if (!dlg || !dlg.open) return T.fail("model details button must open a dialog");
  if (!dlg.querySelector(".gchat-modal-title") || dlg.querySelector(".gchat-modal-title").textContent !== "Model One") return T.fail("dialog title must identify active model");
  if (dlg.textContent.indexOf("Provider") === -1 || dlg.textContent.indexOf("p1") === -1) return T.fail("provider detail missing");
  if (dlg.textContent.indexOf("128000 tokens") === -1) return T.fail("context window detail missing");
  if (dlg.textContent.indexOf("25% (2500 / 10000 tokens)") === -1) return T.fail("context usage detail missing");
  var quota = dlg.querySelector(".gchat-model-quota .gchat-quota-value");
  if (!quota || quota.textContent !== "42%" || quota.getAttribute("data-quota-tone") !== "ok") return T.fail("quota must retain readable green status");
  var head = dlg.querySelector(".gchat-modal-head");
  if (!head || head.getAttribute("data-quota-tone") !== "ok") return T.fail("dialog title bar must reflect quota color");
  if (dlg.textContent.indexOf("Supported") === -1) return T.fail("vision capability missing");
  return T.ok();
  `)
}
