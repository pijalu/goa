// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

// TestModelPickerEffortStagesAndConfirms drives the picker's effort slider:
// moving it only stages the level (no thinking.set), the level label and the
// tick highlight follow the staged pick, ✓ confirm sends exactly one
// thinking.set on close, and cancel/✕ sends nothing.
func TestModelPickerEffortStagesAndConfirms(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;
  T.batch("model.changed", {
    model: { provider: "p1", model: "m1", label: "Model One" },
    thinking_levels: ["off", "low", "high"],
    available_models: [
      { provider: "p1", model: "m1", label: "Model One" }
    ]
  });
  T.batch("status.changed", { thinking_level: "high" });
  var summary = doc.getElementById("gchat-model-summary");
  if (!summary) return T.fail("summary button missing");
  summary.click();
  var dlg = doc.querySelector("dialog.gchat-modal");
  if (!dlg || !dlg.open) return T.fail("summary click must open the model picker");

  var slider = doc.getElementById("gchat-picker-range");
  var value = doc.getElementById("gchat-picker-effort-value");
  if (!slider || !value) return T.fail("effort slider/value missing");
  if (slider.value !== "2") return T.fail("slider must start at the live level high (idx 2), got " + slider.value);
  if (value.textContent !== "high") return T.fail("effort value must show the live level, got " + value.textContent);
  if (T.actionsOf("thinking.set").length !== 0) return T.fail("opening the picker must not send thinking.set");

  // Ticks sit below the slider and the live level is highlighted.
  var ticks = dlg.querySelectorAll("#gchat-picker-ticks .gchat-picker-tick");
  if (ticks.length !== 3) return T.fail("3 level ticks expected, got " + ticks.length);
  if (!ticks[2].classList.contains("is-active")) return T.fail("live level tick must be highlighted");

  // Move the slider: stages locally, no action.
  slider.value = "1";
  slider.dispatchEvent(new StubEvent("input", { bubbles: true }));
  slider.dispatchEvent(new StubEvent("change", { bubbles: true }));
  if (T.actionsOf("thinking.set").length !== 0) return T.fail("moving the slider must STAGE, not send thinking.set");
  if (value.textContent !== "low") return T.fail("effort value must follow the staged level, got " + value.textContent);
  if (!ticks[1].classList.contains("is-active") || ticks[2].classList.contains("is-active")) {
    return T.fail("staged level tick must be highlighted, live one cleared");
  }

  // Cancel ✕ discards: close, no thinking.set; reopen shows the live level.
  var cancelB = dlg.querySelector(".gchat-picker-cancel");
  if (!cancelB) return T.fail("cancel ✕ button missing");
  cancelB.click();
  if (dlg.open !== false) return T.fail("cancel must close the dialog");
  if (T.actionsOf("thinking.set").length !== 0) return T.fail("cancel must not send thinking.set");

  summary.click();
  dlg = doc.querySelector("dialog.gchat-modal");
  if (!dlg || !dlg.open) return T.fail("summary click must reopen the picker");
  slider = doc.getElementById("gchat-picker-range");
  value = doc.getElementById("gchat-picker-effort-value");
  if (slider.value !== "2" || value.textContent !== "high") {
    return T.fail("reopened picker must show the live level again, got idx=" + slider.value + " value=" + value.textContent);
  }

  // Stage low, confirm ✓: exactly one thinking.set with the staged level.
  slider.value = "1";
  slider.dispatchEvent(new StubEvent("input", { bubbles: true }));
  var confirmB = dlg.querySelector(".gchat-picker-confirm");
  if (!confirmB) return T.fail("confirm ✓ button missing");
  confirmB.click();
  if (dlg.open !== false) return T.fail("confirm must close the dialog");
  var acts = T.actionsOf("thinking.set");
  if (acts.length !== 1) return T.fail("confirm must send exactly one thinking.set, got " + acts.length);
  var body = acts[0].bodyData && acts[0].bodyData.body;
  if (!body || body.level !== "low") return T.fail("thinking.set body wrong: " + JSON.stringify(body));
  return T.ok();
  `)
}
