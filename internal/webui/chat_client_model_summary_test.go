// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

// The sidebar model summary is the TUI status-bar model line as one button:
// "(provider) model • level • [quota]" plus the usage line, opening the
// model picker on click.
func TestModelSummaryMirrorsTUIStatusLine(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  var summary = doc.getElementById("gchat-model-summary");
  if (!summary) return T.fail("sidebar must contain #gchat-model-summary");
  var prov = doc.getElementById("gchat-model-line-provider");
  var name = doc.getElementById("gchat-model-line-name");
  var level = doc.getElementById("gchat-model-line-level");
  var quota = doc.getElementById("gchat-model-line-quota");
  var usage = doc.getElementById("gchat-usage-line");
  if (!prov || !name || !level || !quota || !usage) return T.fail("summary line parts missing");

  T.batch("model.changed", {
    model: { provider: "zai", model: "glm-5.3-flash", label: "GLM-5.3-Flash" },
    thinking_levels: ["off", "low", "high", "xhigh"]
  });
  T.batch("status.changed", {
    thinking_level: "xhigh",
    total_input_tokens: 161900, total_output_tokens: 45500,
    speed_tok_per_sec: 78.8,
    cache_hit_seen: true, cache_hit_avg: 99.3, cache_hit_last: 100.0,
    tool_calls: 267, context_tokens: 25000, context_max_tokens: 1000000,
    micro_compacts: 0, compactions: 1
  });
  T.batch("plugin_segments.changed", { segments: [
    { id: "quota", text: "[\u001b[38;2;63;185;80m7%\u001b[0m|\u001b[38;2;63;185;80m12%\u001b[0m]", priority: 10 }
  ] });

  var line = doc.getElementById("gchat-model-line");
  var text = line.textContent;
  if (text.indexOf("(zai)") === -1) return T.fail("provider prefix missing: " + JSON.stringify(text));
  if (text.indexOf("glm-5.3-flash") === -1) return T.fail("model name missing: " + JSON.stringify(text));
  if (text.indexOf("xhigh") === -1) return T.fail("thinking level missing: " + JSON.stringify(text));
  if (text.indexOf("7%") === -1 || text.indexOf("12%") === -1) return T.fail("quota missing: " + JSON.stringify(text));
  if (text.indexOf("\u001b") !== -1) return T.fail("raw ANSI in summary line");
  var spans = quota.querySelectorAll(".gchat-quota-value[data-quota-tone='ok']");
  if (spans.length !== 2) return T.fail("quota windows must be colored spans, got " + spans.length);

  var usageText = usage.textContent;
  var wantParts = ["\u2191161.9K", "\u219345.5K", "78.8 tok/s", "CH:99%\u25b8100%", "TC:267", "2.5%/1M", "c:0m-1"];
  for (var i = 0; i < wantParts.length; i++) {
    if (usageText.indexOf(wantParts[i]) === -1) return T.fail("usage line missing " + wantParts[i] + ": " + JSON.stringify(usageText));
  }

  // Quota segments stay out of the standalone status area (they render in
  // the summary line now).
  var area = doc.getElementById("gchat-plugin-segments");
  if (area && !area.hidden && area.textContent.indexOf("7%") !== -1) {
    return T.fail("quota must not duplicate in the status area");
  }
  return T.ok();
  `)
}

// Clicking the summary opens the model picker: title (provider · model),
// search, rows with badges/staged check, and the effort slider. Picking a row
// stages it; ✓ confirm sends model.select; the slider stages the level.
func TestModelSummaryOpensModelPicker(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  T.batch("model.changed", {
    model: { provider: "zai", model: "glm-5.4", label: "GLM-5.4" },
    thinking_levels: ["off", "low", "high", "xhigh"],
    available_models: [
      { provider: "zai", model: "glm-5.4", label: "GLM-5.4", vision: true, context_window: 200000 },
      { provider: "zai", model: "glm-5.3-flash", label: "GLM-5.3-Flash", vision: true, context_window: 128000 },
      { provider: "kimi", model: "k3.1-pro", label: "K3.1 Pro", context_window: 256000 }
    ]
  });
  T.batch("status.changed", { thinking_level: "high" });

  var summary = doc.getElementById("gchat-model-summary");
  if (!summary) return T.fail("summary button missing");
  summary.click();
  var dlg = doc.querySelector("dialog.gchat-modal");
  if (!dlg || !dlg.open) return T.fail("summary click must open the model picker dialog");

  var title = dlg.querySelector(".gchat-modal-title");
  if (!title || title.textContent.indexOf("zai") === -1 || title.textContent.indexOf("GLM-5.4") === -1) {
    return T.fail("title must show provider · model, got " + (title && title.textContent));
  }
  var rows = dlg.querySelectorAll("#gchat-picker-list .gchat-picker-item");
  if (rows.length !== 3) return T.fail("picker must list every configured model, got " + rows.length);
  var active = dlg.querySelector("#gchat-picker-list .gchat-picker-item.is-active");
  if (!active || active.getAttribute("data-model") !== "glm-5.4") return T.fail("active model must carry the check");
  var badge = active.querySelector(".gchat-picker-badge");
  if (!badge || badge.textContent !== "Vision") return T.fail("vision badge missing on active model");

  // Search filters by label, model id and provider.
  var search = dlg.querySelector("#gchat-picker-search");
  if (!search) return T.fail("search field missing");
  search.value = "flash";
  search.dispatchEvent(new window.Event("input", { bubbles: true }));
  rows = dlg.querySelectorAll("#gchat-picker-list .gchat-picker-item");
  if (rows.length !== 1 || rows[0].getAttribute("data-model") !== "glm-5.3-flash") {
    return T.fail("search must filter to glm-5.3-flash, got " + rows.length);
  }
  search.value = "";
  search.dispatchEvent(new window.Event("input", { bubbles: true }));

  // Picking a row stages it and retitles; ✓ confirm sends model.select.
  rows = dlg.querySelectorAll("#gchat-picker-list .gchat-picker-item");
  var target = null;
  for (var i = 0; i < rows.length; i++) {
    if (rows[i].getAttribute("data-model") === "k3.1-pro") target = rows[i];
  }
  if (!target) return T.fail("k3.1-pro row missing");
  target.click();
  if (T.actionsOf("model.select").length !== 0) return T.fail("row click must STAGE, not send model.select");
  title = dlg.querySelector(".gchat-modal-title");
  if (!title || title.textContent.indexOf("kimi") === -1 || title.textContent.indexOf("K3.1 Pro") === -1) {
    return T.fail("title must follow staged kimi · K3.1 Pro, got " + (title && title.textContent));
  }
  var confirmB = dlg.querySelector(".gchat-picker-confirm");
  if (!confirmB) return T.fail("confirm ✓ button missing");
  confirmB.click();
  if (dlg.open !== false) return T.fail("confirm must close the dialog");
  var acts = T.actionsOf("model.select");
  if (acts.length !== 1) return T.fail("confirm must send one model.select, got " + acts.length);
  var body = acts[0].bodyData && acts[0].bodyData.body;
  if (!body || body.model !== "k3.1-pro" || body.provider !== "kimi") {
    return T.fail("model.select body wrong: " + JSON.stringify(body));
  }

  // Effort slider stages the level; thinking.set goes out only on confirm.
  summary.click();
  dlg = doc.querySelector("dialog.gchat-modal");
  if (!dlg || !dlg.open) return T.fail("summary click must reopen the picker");
  var slider = dlg.querySelector("#gchat-picker-range");
  var value = dlg.querySelector("#gchat-picker-effort-value");
  if (!slider || !value) return T.fail("effort slider missing");
  if (slider.max !== "3") return T.fail("slider must span 4 levels, got max " + slider.max);
  if (slider.value !== "2") return T.fail("slider must reflect current level high (index 2), got " + slider.value);
  if (value.textContent !== "high") return T.fail("effort value must read high, got " + value.textContent);
  slider.value = "3";
  slider.dispatchEvent(new window.Event("input", { bubbles: true }));
  if (value.textContent !== "xhigh") return T.fail("slider input must update the readout, got " + value.textContent);
  slider.dispatchEvent(new window.Event("change", { bubbles: true }));
  if (T.actionsOf("thinking.set").length !== 0) return T.fail("slider change must STAGE, not send thinking.set");
  var confirmB2 = dlg.querySelector(".gchat-picker-confirm");
  if (!confirmB2) return T.fail("confirm ✓ button missing");
  confirmB2.click();
  var think = T.actionsOf("thinking.set");
  if (think.length !== 1) return T.fail("confirm must send one thinking.set, got " + think.length);
  var tbody = think[0].bodyData && think[0].bodyData.body;
  if (!tbody || tbody.level !== "xhigh") return T.fail("thinking.set body wrong: " + JSON.stringify(tbody));
  return T.ok();
  `)
}

// The persona select lists the mode-registry majors with TUI labels and sends
// mode.set with the raw major; the autonomy select uses the raw TUI levels.
// Both live in the single chat status line above the composer (issue 3).
func TestPersonaAndAutonomySelectsMatchTUI(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  var persona = doc.getElementById("gchat-mode-select");
  var autonomy = doc.getElementById("gchat-autonomy-select");
  if (!persona || !autonomy) return T.fail("persona/autonomy selects missing");
  var statusBar = doc.getElementById("gchat-status-bar");
  if (!statusBar) return T.fail("chat status bar missing");
  if (!statusBar.contains(persona) || !statusBar.contains(autonomy)) return T.fail("persona/autonomy must live in the chat status bar");
  if (!persona.closest("#gchat-composer-region")) return T.fail("status bar must live in the composer region");
  if (persona.closest(".gchat-composer-toolbar")) return T.fail("persona must not sit in the composer toolbar");
  var sbNode = doc.getElementById("gchat-sidebar");
  if (sbNode && sbNode.contains(persona)) return T.fail("persona must not live in the sidebar anymore");
  var labelSpan = doc.querySelector(".gchat-persona-label");
  if (labelSpan) return T.fail("no visible Persona label may remain");

  T.batch("mode.changed", { mode: "normal", autonomy: "autonomous", major: "coding-posture", autonomy_level: "yolo" });
  T.batch("model.changed", { model: { provider: "p", model: "m1" }, available_models: [{ provider: "p", model: "m1" }] });
  // Snapshot-level majors arrive with the rotation; drive the same shape.
  var G = window.GoaChat;
  var st = G.getState();
  st.majors = [
    { major: "coder", name: "Coder" },
    { major: "planner", name: "Planner" },
    { major: "reviewer", name: "Reviewer" },
    { major: "coding-posture", name: "Coding Posture" }
  ];
  st.major = "coding-posture";
  st.autonomyLevel = "yolo";
  G.ui.render();

  var opts = persona.querySelectorAll("option");
  if (opts.length !== 4) return T.fail("persona must list 4 majors, got " + opts.length);
  if (persona.value !== "coding-posture") return T.fail("persona must show the live major, got " + persona.value);
  var labels = [];
  for (var i = 0; i < opts.length; i++) labels.push(opts[i].textContent);
  if (labels.join("|") !== "Coder|Planner|Reviewer|Coding Posture") {
    return T.fail("persona labels must use spec names, got " + labels.join("|"));
  }

  var autos = autonomy.querySelectorAll("option");
  if (autos.length !== 4) return T.fail("autonomy must list the 4 TUI levels, got " + autos.length);
  if (autonomy.value !== "yolo") return T.fail("autonomy must show yolo, got " + autonomy.value);
  if (autos[0].value !== "yolo" || autos[3].value !== "review") {
    return T.fail("autonomy levels wrong: " + autos[0].value + ".." + autos[3].value);
  }

  persona.value = "coder";
  persona.dispatchEvent(new window.Event("change", { bubbles: true }));
  var acts = T.actionsOf("mode.set");
  if (acts.length !== 1) return T.fail("persona change must send one mode.set, got " + acts.length);
  var body = acts[0].bodyData && acts[0].bodyData.body;
  if (!body || body.mode !== "coder") return T.fail("mode.set must carry the major, got " + JSON.stringify(body));

  autonomy.value = "solo";
  autonomy.dispatchEvent(new window.Event("change", { bubbles: true }));
  acts = T.actionsOf("mode.set");
  if (acts.length !== 2) return T.fail("autonomy change must send another mode.set, got " + acts.length);
  body = acts[1].bodyData && acts[1].bodyData.body;
  if (!body || body.autonomy !== "solo") return T.fail("mode.set must carry the raw level, got " + JSON.stringify(body));
  return T.ok();
  `)
}
