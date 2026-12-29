// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

// TestSteerTargetHeaderRendersTextForSingleTargetAndSelectForMany drives the
// header steering-target control in the real chat scripts under goja: a single
// target must render as plain text with no <select> element at all, multiple
// targets must render a <select> whose choice reaches prompt.submit, and going
// back to a single target (or an empty payload) must restore the text form.
func TestSteerTargetHeaderRendersTextForSingleTargetAndSelectForMany(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, U = G.ui, doc = window.document;

  function steerSelect() { return doc.getElementById("gchat-steer-target"); }
  function steerText() { return doc.getElementById("gchat-steer-target-text"); }
  function lastSteerTargetSent() {
    var acts = T.actionsOf("prompt.submit");
    if (!acts.length) return null;
    var body = acts[acts.length - 1].bodyData && acts[acts.length - 1].bodyData.body;
    return body ? body.steer_target : null;
  }
  function submit(text) {
    var input = doc.getElementById("gchat-input");
    input.value = text;
    return U.submitComposer();
  }

  // Single target: plain text, no select element at all.
  if (steerSelect() !== null) return T.fail("single steering target must not render a <select>");
  var only = steerText();
  if (!only) return T.fail("single steering target must render as text");
  if (only.textContent !== "main") return T.fail("single target text = " + JSON.stringify(only.textContent) + ", want main");
  submit("first");
  if (lastSteerTargetSent() !== "main") return T.fail("single-target submit must steer to main, got " + lastSteerTargetSent());

  // Multiple real orchestration targets: a select replaces the text label.
  T.batch("steer_targets.changed", { targets: [
    { name: "main", role: "main", status: "main" },
    { name: "all", role: "all", status: "running" },
    { name: "orchestrator-1", role: "orchestrator", status: "running" },
    { name: "executor-2", role: "executor", status: "running" }
  ] });
  var sel = steerSelect();
  if (!sel) return T.fail("multiple steering targets must render a <select>");
  if (steerText() !== null) return T.fail("multi-target state must not keep the single-target text label");
  var opts = sel.querySelectorAll("option");
  if (opts.length !== 4) return T.fail("select must list every target, got " + opts.length);
  var wantValues = ["main", "all", "orchestrator-1", "executor-2"];
  var wantLabels = ["main", "all", "orchestrator", "executor"];
  for (var i = 0; i < wantValues.length; i++) {
    if (opts[i].value !== wantValues[i]) return T.fail("option " + i + " value = " + opts[i].value + ", want " + wantValues[i]);
    if (opts[i].textContent !== wantLabels[i]) return T.fail("option " + i + " label = " + opts[i].textContent + ", want " + wantLabels[i]);
  }
  if (sel.value !== "main") return T.fail("select must default to main, got " + sel.value);

  // The chosen target must reach prompt.submit.
  sel.value = "executor-2";
  sel.dispatchEvent(new window.Event("change", { bubbles: true }));
  submit("second");
  if (lastSteerTargetSent() !== "executor-2") {
    return T.fail("prompt.submit steer_target = " + JSON.stringify(lastSteerTargetSent()) + ", want executor-2");
  }

  // An empty payload never blanks the targets: the select survives intact.
  T.batch("steer_targets.changed", {});
  if (!steerSelect() || steerSelect().querySelectorAll("option").length !== 4) {
    return T.fail("empty steer_targets.changed must not drop the targets");
  }

  // Back to a single target: the select disappears, text returns, steering resets to main.
  T.batch("steer_targets.changed", { targets: [{ name: "main", role: "main", status: "main" }] });
  if (steerSelect() !== null) return T.fail("returning to a single target must remove the <select>");
  var back = steerText();
  if (!back || back.textContent !== "main") return T.fail("single target text must be main again");
  submit("third");
  if (lastSteerTargetSent() !== "main") {
    return T.fail("after dropping orchestration targets, submit must steer to main, got " + lastSteerTargetSent());
  }
  return T.ok();
`)
}
