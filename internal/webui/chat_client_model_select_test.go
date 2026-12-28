// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

// TestModelPickerListsCatalogueAndFollowsUpdates drives the model picker behind
// the summary button in the real chat scripts under goja: a model.changed op
// carrying available_models must populate every configured model row, later
// catalogue ops must re-render the open picker, an op without available_models
// keeps the list, and picking a row sends model.select with provider.
func TestModelPickerListsCatalogueAndFollowsUpdates(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;
  T.batch("model.changed", {
    model: { provider: "p1", model: "m1", label: "Model One" },
    thinking_levels: ["off", "high"],
    available_models: [
      { provider: "p1", model: "m1", label: "Model One" },
      { provider: "p1", model: "m2", label: "Model Two" }
    ]
  });
  var summary = doc.getElementById("gchat-model-summary");
  if (!summary) return T.fail("summary button missing");
  var lineText = doc.getElementById("gchat-model-line").textContent;
  if (lineText.indexOf("(p1)") === -1 || lineText.indexOf("m1") === -1) {
    return T.fail("summary line must show the active model: " + JSON.stringify(lineText));
  }
  if (T.actionsOf("model.select").length !== 0) return T.fail("rendering the catalogue must not send model.select");

  summary.click();
  var dlg = doc.querySelector("dialog.gchat-modal");
  if (!dlg || !dlg.open) return T.fail("summary click must open the model picker");
  var rows = dlg.querySelectorAll("#gchat-picker-list .gchat-picker-item");
  if (rows.length !== 2) return T.fail("picker must list every configured model, got " + rows.length);
  if (rows[0].getAttribute("data-model") !== "m1" || rows[1].getAttribute("data-model") !== "m2") {
    return T.fail("picker rows wrong: " + rows[0].getAttribute("data-model") + "/" + rows[1].getAttribute("data-model"));
  }
  if (rows[0].textContent.indexOf("Model One") === -1) return T.fail("row must show the model label, got " + rows[0].textContent);
  if (!rows[0].classList.contains("is-active")) return T.fail("active model m1 must carry the check");

  // A later model.changed with an updated catalogue re-renders the open picker,
  // including a renamed label, a newly configured model and the new active row.
  T.batch("model.changed", {
    model: { provider: "p1", model: "m2", label: "Model Two" },
    available_models: [
      { provider: "p1", model: "m1", label: "Model One" },
      { provider: "p1", model: "m2", label: "Model Two Renamed" },
      { provider: "p2", model: "m3", label: "Model Three" }
    ]
  });
  rows = dlg.querySelectorAll("#gchat-picker-list .gchat-picker-item");
  if (rows.length !== 3) return T.fail("updated catalogue must re-render 3 rows, got " + rows.length);
  if (rows[1].textContent.indexOf("Model Two Renamed") === -1) {
    return T.fail("renamed label must re-render, got " + rows[1].textContent);
  }
  var active = dlg.querySelector("#gchat-picker-list .gchat-picker-item.is-active");
  if (!active || active.getAttribute("data-model") !== "m2") return T.fail("active row must follow the switched model");

  // A model.changed without available_models keeps the rendered list.
  T.batch("model.changed", { model: { provider: "p1", model: "m1", label: "Model One" } });
  rows = dlg.querySelectorAll("#gchat-picker-list .gchat-picker-item");
  if (rows.length !== 3) return T.fail("absent available_models must keep the list, got " + rows.length);
  active = dlg.querySelector("#gchat-picker-list .gchat-picker-item.is-active");
  if (!active || active.getAttribute("data-model") !== "m1") return T.fail("active row must reflect m1");
  lineText = doc.getElementById("gchat-model-line").textContent;
  if (lineText.indexOf("m1") === -1) return T.fail("summary line must reflect m1, got " + JSON.stringify(lineText));

  // Picking a row sends model.select with provider.
  var target = null;
  for (var i = 0; i < rows.length; i++) {
    if (rows[i].getAttribute("data-model") === "m3") target = rows[i];
  }
  if (!target) return T.fail("m3 row missing");
  target.click();
  var acts = T.actionsOf("model.select");
  if (acts.length !== 1) return T.fail("model row click must send one model.select, got " + acts.length);
  var body = acts[0].bodyData && acts[0].bodyData.body;
  if (!body || body.model !== "m3" || body.provider !== "p2") {
    return T.fail("model.select body wrong: " + JSON.stringify(body));
  }
  return T.ok();
  `)
}
