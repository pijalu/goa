// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

// TestModelSelectListsAvailableModelsAndSwitches drives the topbar Model select
// in the real chat scripts under goja: a model.changed op carrying
// available_models must populate every configured model, changing the select
// must send model.select with provider, and later catalogue ops must re-render.
func TestModelSelectListsAvailableModelsAndSwitches(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;
  var sel = doc.getElementById("gchat-model-select");
  if (!sel) return T.fail("sidebar must contain #gchat-model-select");

  T.batch("model.changed", {
    model: { provider: "p1", model: "m1", label: "Model One" },
    thinking_levels: ["off", "high"],
    available_models: [
      { provider: "p1", model: "m1", label: "Model One" },
      { provider: "p1", model: "m2", label: "Model Two" }
    ]
  });
  var opts = sel.querySelectorAll("option");
  if (opts.length !== 2) return T.fail("model select must list every configured model, got " + opts.length);
  if (opts[0].value !== "m1" || opts[0].textContent !== "Model One") {
    return T.fail("option 0 wrong: " + opts[0].value + "/" + opts[0].textContent);
  }
  if (opts[1].value !== "m2" || opts[1].textContent !== "Model Two") {
    return T.fail("option 1 wrong: " + opts[1].value + "/" + opts[1].textContent);
  }
  if (sel.value !== "m1") return T.fail("select must reflect the active model m1, got " + sel.value);
  if (opts[1].getAttribute("data-provider") !== "p1") return T.fail("option must carry data-provider");
  if (T.actionsOf("model.select").length !== 0) return T.fail("rendering the list must not send model.select");

  sel.value = "m2";
  sel.dispatchEvent(new window.Event("change", { bubbles: true }));
  var acts = T.actionsOf("model.select");
  if (acts.length !== 1) return T.fail("changing the Model select must send one model.select, got " + acts.length);
  var body = acts[0].bodyData && acts[0].bodyData.body;
  if (!body || body.model !== "m2" || body.provider !== "p1") {
    return T.fail("model.select body wrong: " + JSON.stringify(body));
  }

  // A later model.changed with an updated catalogue re-renders the list, including
  // a renamed label and a newly configured model.
  T.batch("model.changed", {
    model: { provider: "p1", model: "m2", label: "Model Two" },
    available_models: [
      { provider: "p1", model: "m1", label: "Model One" },
      { provider: "p1", model: "m2", label: "Model Two Renamed" },
      { provider: "p2", model: "m3", label: "Model Three" }
    ]
  });
  opts = sel.querySelectorAll("option");
  if (opts.length !== 3) return T.fail("updated catalogue must re-render 3 options, got " + opts.length);
  if (opts[1].textContent !== "Model Two Renamed") {
    return T.fail("renamed label must re-render, got " + opts[1].textContent);
  }
  if (sel.value !== "m2") return T.fail("select must keep m2 after catalogue update, got " + sel.value);

  // A model.changed without available_models keeps the rendered list.
  T.batch("model.changed", { model: { provider: "p1", model: "m1", label: "Model One" } });
  opts = sel.querySelectorAll("option");
  if (opts.length !== 3) return T.fail("absent available_models must keep the list, got " + opts.length);
  if (sel.value !== "m1") return T.fail("select must reflect m1, got " + sel.value);
  return T.ok();
  `)
}
