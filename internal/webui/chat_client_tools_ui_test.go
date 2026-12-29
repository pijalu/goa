// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strings"
	"testing"
)

// chatToolsFixtureJS installs a three-tool authoritative catalogue covering the
// enabled/available, enabled-but-gated, and restart-required states.
const chatToolsFixtureJS = `
  var G = window.GoaChat, U = G.ui, M = G.modal, T = window.__t, doc = window.document;
  function installTools() {
    T.batch("tools.changed", { tools: [
      { name: "read_file", label: "Read File", description: "Read a file from disk",
        enabled: true, available: true, restart_required: false },
      { name: "generate_image", label: "Generate Image", description: "Create images from a prompt",
        enabled: true, available: false, gate_reason: "no image provider configured", restart_required: false },
      { name: "agent", label: "Agent", description: "Delegate work to a sub-agent",
        enabled: false, available: false, restart_required: true }
    ] });
  }
  function rowByName(name) {
    var list = doc.getElementById("gchat-tools-list");
    if (!list) return null;
    var rows = list.querySelectorAll("li.gchat-tool-row");
    for (var i = 0; i < rows.length; i++) {
      if (rows[i].getAttribute("data-tool-name") === name) return rows[i];
    }
    return null;
  }
  function switchOf(name) {
    var row = rowByName(name);
    return row ? row.querySelector("button.gchat-switch") : null;
  }
  function setFilter(v) {
    var f = doc.getElementById("gchat-tools-filter");
    f.value = v;
    f.dispatchEvent(new window.Event("input", { bubbles: true }));
  }
  function toolsBadge() {
    return doc.querySelector("#gchat-tools-btn .gchat-tool-count");
  }
  function toolsBadgeText() {
    var b = toolsBadge();
    return b ? String(b.textContent || "") : "";
  }
  function toolsTitle() {
    var btn = doc.getElementById("gchat-tools-btn");
    return btn ? String(btn.getAttribute("title") || "") : "";
  }
  function toolsBtnText() {
    var btn = doc.getElementById("gchat-tools-btn");
    return btn ? String(btn.textContent || "") : "";
  }
`

func TestToolsButtonOpensToolsModal(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, chatToolsFixtureJS+`
  var btn = doc.getElementById("gchat-tools-btn");
  if (!btn) return T.fail("topbar must contain #gchat-tools-btn");
  if (btn.tagName !== "BUTTON") return T.fail("Tools trigger must be a native button for Enter/Space activation");
  if (btn.getAttribute("type") !== "button") return T.fail("Tools trigger must be type=button");
  if (btn.getAttribute("aria-label") !== "Configure tools") return T.fail("Tools button accessible name must be Configure tools");
  if (!btn.querySelector("svg")) return T.fail("Tools button must carry an inline SVG icon");
  if (!/^[0-9]*$/.test(toolsBtnText())) {
    return T.fail("Tools button must not carry a bare text label, got " + toolsBtnText());
  }
  if (toolsTitle() !== "Configure tools") return T.fail("empty catalogue tooltip must stay Configure tools, got " + toolsTitle());

  // Empty catalogue: no invented count in the badge or the tooltip.
  if (toolsBadgeText() !== "") {
    return T.fail("empty catalogue must not show an enabled count, got " + toolsBadgeText());
  }

  installTools();
  if (toolsBadgeText() !== "2") {
    return T.fail("Tools badge must show the enabled count 2, got " + toolsBadgeText());
  }
  if (toolsTitle().indexOf("2 enabled") === -1) {
    return T.fail("Tools tooltip must spell out the enabled count, got " + toolsTitle());
  }
  if (T.actionsOf("tool.set").length !== 0) return T.fail("installing a catalogue must not send actions");

  btn.focus();
  btn.click();
  var rec = M.topOpenRecord();
  if (!rec) return T.fail("Tools button must open a modal");
  if (!rec.isLocal || rec.kind !== "local_tools") return T.fail("Tools modal must be a local modal record, got " + rec.kind);
  if (rec.isViewModal || rec.isBroker) return T.fail("Tools modal must not be a view or broker modal");
  var title = rec.dlg.querySelector("h2");
  if (!title || title.textContent !== "Tools") return T.fail("Tools modal title must be Tools, got " + (title && title.textContent));
  if (rec.dlg.getAttribute("aria-labelledby") !== title.getAttribute("id")) {
    return T.fail("Tools modal must be labelled by its title");
  }

  var filter = doc.getElementById("gchat-tools-filter");
  if (!filter) return T.fail("Tools modal must contain the filter input");
  if (filter.getAttribute("aria-label") !== "Filter tools") return T.fail("filter accessible name must be Filter tools");
  if (doc.activeElement !== filter) return T.fail("filter input must receive focus when the modal opens");

  var count = doc.getElementById("gchat-tools-count");
  if (!count) return T.fail("Tools modal must contain the result count");
  if (count.getAttribute("aria-live") !== "polite") return T.fail("result count must be a polite live region");
  if (count.textContent !== "3 tools") return T.fail("unfiltered count must read 3 tools, got " + count.textContent);

  var rows = doc.getElementById("gchat-tools-list").querySelectorAll("li.gchat-tool-row");
  if (rows.length !== 3) return T.fail("Tools modal must render one row per tool, got " + rows.length);
  var order = [rows[0].getAttribute("data-tool-name"), rows[1].getAttribute("data-tool-name"), rows[2].getAttribute("data-tool-name")];
  if (order.join(",") !== "read_file,generate_image,agent") {
    return T.fail("rows must keep canonical catalogue order, got " + order.join(","));
  }

  var rf = rowByName("read_file");
  if ((rf.textContent || "").indexOf("Read File") === -1) return T.fail("row must show the human label");
  if ((rf.textContent || "").indexOf("read_file") === -1) return T.fail("row must show the canonical tool name");
  if ((rf.textContent || "").indexOf("Read a file from disk") === -1) return T.fail("row must show the description");
  if (rf.querySelector(".gchat-tool-avail").textContent !== "Available") return T.fail("available tool must read Available");
  var rfSw = rf.querySelector("button.gchat-switch");
  if (!rfSw) return T.fail("row must contain an enabled switch");
  if (rfSw.getAttribute("role") !== "switch") return T.fail("switch must have role=switch");
  if (rfSw.getAttribute("aria-checked") !== "true") return T.fail("enabled tool switch must be aria-checked=true");
  if (rfSw.getAttribute("aria-label") !== "Read File enabled") {
    return T.fail("switch accessible name wrong: " + rfSw.getAttribute("aria-label"));
  }

  var gi = rowByName("generate_image");
  if (gi.querySelector(".gchat-tool-avail").textContent !== "Not available") {
    return T.fail("gated tool must read Not available");
  }
  var gate = gi.querySelector(".gchat-tool-gate");
  if (!gate || gate.textContent !== "no image provider configured") {
    return T.fail("gated tool must show the real gate reason, got " + (gate && gate.textContent));
  }
  if (gi.querySelector("button.gchat-switch").getAttribute("aria-checked") !== "true") {
    return T.fail("enabled-but-gated tool remains configured enabled");
  }

  var ag = rowByName("agent");
  var restart = ag.querySelector(".gchat-tool-restart");
  if (!restart || restart.textContent !== "Restart required") return T.fail("restart-required tool must say so");
  if (ag.querySelector("button.gchat-switch").getAttribute("aria-checked") !== "false") {
    return T.fail("disabled tool switch must be aria-checked=false");
  }
  if (ag.querySelector(".gchat-tool-gate")) return T.fail("tool without a gate reason must not render one");

  // Close button.
  var closeB = doc.getElementById("gchat-tools-close");
  if (!closeB || closeB.textContent !== "Close") return T.fail("Tools modal must expose a Close button");
  closeB.click();
  if (M.topOpenRecord()) return T.fail("Close must close the Tools modal");
  if (doc.activeElement !== btn) return T.fail("closing the Tools modal must restore focus to the trigger");

  // Escape closes and restores focus too.
  btn.click();
  if (!M.topOpenRecord()) return T.fail("Tools modal must reopen");
  var esc = T.key(M.topOpenRecord().dlg, "Escape");
  if (esc.defaultPrevented !== true) return T.fail("Escape on the Tools modal must be defaultPrevented");
  if (M.topOpenRecord()) return T.fail("Escape must close the Tools modal");
  if (doc.activeElement !== btn) return T.fail("Escape close must restore focus to the trigger");
  if (T.actionsOf("tool.set").length !== 0) return T.fail("opening/closing the palette must not send actions");
  return T.ok();
`)
}

func TestToolsModalFilteringAndCounts(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, chatToolsFixtureJS+`
  var btn = doc.getElementById("gchat-tools-btn");
  installTools();
  btn.click();
  if (!M.topOpenRecord()) return T.fail("Tools modal must open");

  // Case-insensitive filter over name and description.
  setFilter("GENERATE");
  var rows = doc.getElementById("gchat-tools-list").querySelectorAll("li.gchat-tool-row");
  if (rows.length !== 1) return T.fail("filter must match Generate case-insensitively, got " + rows.length);
  if (rows[0].getAttribute("data-tool-name") !== "generate_image") return T.fail("wrong filtered row");
  var count = doc.getElementById("gchat-tools-count");
  if (count.textContent !== "1 of 3 tools") return T.fail("filtered count wrong: " + count.textContent);

  // Description text matches too.
  setFilter("disk");
  rows = doc.getElementById("gchat-tools-list").querySelectorAll("li.gchat-tool-row");
  if (rows.length !== 1 || rows[0].getAttribute("data-tool-name") !== "read_file") {
    return T.fail("filter must match description text, got " + rows.length);
  }

  // Empty state row + zero count.
  setFilter("zzzz-nothing");
  rows = doc.getElementById("gchat-tools-list").querySelectorAll("li.gchat-tool-row");
  if (rows.length !== 0) return T.fail("non-matching filter must render no rows, got " + rows.length);
  var empty = doc.querySelector("li.gchat-tool-empty");
  if (!empty || empty.textContent !== "No tools match") return T.fail("empty filter must show No tools match");
  if (count.textContent !== "0 of 3 tools") return T.fail("empty filtered count wrong: " + count.textContent);

  // Clearing restores the canonical list and the counts.
  setFilter("");
  rows = doc.getElementById("gchat-tools-list").querySelectorAll("li.gchat-tool-row");
  if (rows.length !== 3) return T.fail("clearing the filter must restore all rows, got " + rows.length);
  if (doc.querySelector("li.gchat-tool-empty")) return T.fail("empty row must disappear when the filter clears");
  if (count.textContent !== "3 tools") return T.fail("unfiltered count must return to 3 tools, got " + count.textContent);

  // Filtering never reorders enabled state or sends actions.
  setFilter("a");
  var ordered = [];
  rows = doc.getElementById("gchat-tools-list").querySelectorAll("li.gchat-tool-row");
  for (var i = 0; i < rows.length; i++) ordered.push(rows[i].getAttribute("data-tool-name"));
  setFilter("");
  var full = doc.getElementById("gchat-tools-list").querySelectorAll("li.gchat-tool-row");
  var fullNames = [];
  for (var j = 0; j < full.length; j++) fullNames.push(full[j].getAttribute("data-tool-name"));
  for (var k = 0; k < ordered.length; k++) {
    if (fullNames.indexOf(ordered[k]) === -1) return T.fail("filtered row not present in canonical order");
  }
  var idx = -1;
  for (var m = 0; m < ordered.length; m++) {
    var pos = fullNames.indexOf(ordered[m]);
    if (pos < idx) return T.fail("filter must not reorder rows");
    idx = pos;
  }
  if (T.actionsOf("tool.set").length !== 0) return T.fail("filtering must never send tool.set");
  return T.ok();
`)
}

func TestToolsModalSwitchBusyAckAndAuthoritativeUpdate(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, chatToolsFixtureJS+`
  var btn = doc.getElementById("gchat-tools-btn");
  installTools();
  btn.click();
  var rec = M.topOpenRecord();
  if (!rec) return T.fail("Tools modal must open");
  if (rec.dlg.querySelector(".gchat-modal-error")) {
    return T.fail("Tools modal must not render an empty error element before any failure");
  }

  // Toggling a disabled tool sends exactly one structured action, never a raw command.
  var sw = switchOf("agent");
  sw.click();
  var acts = T.actionsOf("tool.set");
  if (acts.length !== 1) return T.fail("switch click must enqueue one tool.set, got " + acts.length);
  var body = acts[0].bodyData.body;
  if (body.name !== "agent" || body.enabled !== true) {
    return T.fail("tool.set body wrong: " + JSON.stringify(body));
  }
  if (T.actionsOf("command.run").length !== 0) return T.fail("palette must never send raw commands");
  var sentId = acts[0].id;

  // Row is busy; the switch does not flip before the authoritative list arrives.
  var row = rowByName("agent");
  if (row.getAttribute("aria-busy") !== "true") return T.fail("toggled row must be aria-busy=true while in flight");
  if (carefulChecked(row) !== "false") return T.fail("switch must not optimistically flip before acknowledgement");
  if (rowByName("read_file").getAttribute("aria-busy") === "true") {
    return T.fail("only the toggled row may be marked busy");
  }

  // A second click while busy must not enqueue another action.
  switchOf("agent").click();
  if (T.actionsOf("tool.set").length !== 1) return T.fail("busy row must ignore repeated activation");

  // Successful ack without an authoritative list yet: still no optimistic flip.
  T.ack(sentId, { ok: true, result: { name: "agent", enabled: true, available: false, outcome: "restart_required", message: "Restart to apply" } });
  row = rowByName("agent");
  if (row.getAttribute("aria-busy") === "true") return T.fail("ack must clear the row busy state");
  if (carefulChecked(row) !== "false") return T.fail("success comes from tools.changed, not from the ack");

  // Authoritative tools.changed converges the row and the topbar summary.
  T.batch("tools.changed", { tools: [
    { name: "read_file", label: "Read File", description: "Read a file from disk",
      enabled: true, available: true, restart_required: false },
    { name: "generate_image", label: "Generate Image", description: "Create images from a prompt",
      enabled: true, available: false, gate_reason: "no image provider configured", restart_required: false },
    { name: "agent", label: "Agent", description: "Delegate work to a sub-agent",
      enabled: true, available: false, restart_required: true }
  ] });
  if (carefulChecked(rowByName("agent")) !== "true") return T.fail("authoritative tools.changed must flip the switch");
  if (rowByName("agent").getAttribute("aria-busy") === "true") return T.fail("authoritative update must clear busy");
  if (toolsBadgeText() !== "3") {
    return T.fail("topbar badge must follow authoritative list, got " + toolsBadgeText());
  }

  // Failure keeps the prior checked state and shows a non-secret inline error.
  var sw2 = switchOf("read_file");
  sw2.focus();
  sw2.click();
  var acts2 = T.actionsOf("tool.set");
  if (acts2.length !== 1) return T.fail("second tool.set expected, got " + acts2.length);
  var id2 = acts2[0].id;
  var body2 = acts2[0].bodyData.body;
  if (body2.name !== "read_file" || body2.enabled !== false) {
    return T.fail("enabled tool must send enabled:false, got " + JSON.stringify(body2));
  }
  T.ack(id2, { ok: false, code: "internal_error", message: "Failed to save config: disk full" });
  row = rowByName("read_file");
  if (row.getAttribute("aria-busy") === "true") return T.fail("failed ack must clear busy");
  if (carefulChecked(row) !== "true") return T.fail("failed toggle must keep the prior checked state");
  var errEl = rec.dlg.querySelector(".gchat-modal-error");
  if (!errEl || errEl.getAttribute("role") !== "alert") return T.fail("failed toggle must surface an inline alert");
  if (errEl.textContent !== "Failed to save config: disk full") {
    return T.fail("inline error must carry the server message, got " + errEl.textContent);
  }
  if (doc.activeElement !== switchOf("read_file")) {
    return T.fail("re-render must keep focus on the operated switch");
  }
  if (G.getState().outbox.size !== 0) return T.fail("acks must leave no pending tool.set actions");
  return T.ok();

  function carefulChecked(r) {
    return r ? r.querySelector("button.gchat-switch").getAttribute("aria-checked") : "";
  }
`)
}

func TestToolsModalReadOnlyInspectable(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	chatBootCustom(h, "driver", true, map[string]any{"serverReadOnly": true}, map[string]any{
		"status": map[string]any{"read_only": true, "read_only_reason": "maintenance window"},
	})
	chatExpectModalJS(t, h, chatToolsFixtureJS+`
  if (!U.effectiveReadOnly(G.getState())) return T.fail("precondition: session must be read-only");
  var btn = doc.getElementById("gchat-tools-btn");
  if (!btn) return T.fail("Tools button must exist in read-only sessions");
  if (btn.disabled === true) return T.fail("read-only users may still open the Tools palette");
  installTools();
  btn.click();
  if (!M.topOpenRecord()) return T.fail("read-only user must be able to inspect the Tools palette");

  // Filtering still works for inspection.
  setFilter("image");
  var rows = doc.getElementById("gchat-tools-list").querySelectorAll("li.gchat-tool-row");
  if (rows.length !== 1) return T.fail("read-only filtering must work, got " + rows.length);
  setFilter("");
  rows = doc.getElementById("gchat-tools-list").querySelectorAll("li.gchat-tool-row");
  if (rows.length !== 3) return T.fail("read-only palette must list every tool, got " + rows.length);

  var switches = doc.querySelectorAll("li.gchat-tool-row button.gchat-switch");
  if (switches.length !== 3) return T.fail("read-only palette must render every switch, got " + switches.length);
  for (var i = 0; i < switches.length; i++) {
    if (switches[i].disabled !== true) return T.fail("read-only switch " + i + " must be disabled");
    if (switches[i].getAttribute("aria-disabled") !== "true") return T.fail("read-only switch " + i + " must be aria-disabled");
    if (switches[i].getAttribute("title") !== "Server is read-only: maintenance window") {
      return T.fail("disabled switch must carry the standard read-only reason, got " + switches[i].getAttribute("title"));
    }
    switches[i].click();
  }
  if (T.actionsOf("tool.set").length !== 0) return T.fail("read-only switches must never send tool.set");

  // A viewer-role tab (not the driver) is locked the same way.
  var sw = doc.querySelector("button.gchat-switch");
  if (sw.getAttribute("aria-checked") !== "true") return T.fail("read-only palette must still show authoritative state");
  if (rec0() !== true) return T.fail("open Tools record must stay local");
  return T.ok();

  function rec0() {
    var r = M.topOpenRecord();
    return !!(r && r.isLocal && r.kind === "local_tools");
  }
`)
}

func TestToolsModalEscapesMarkupAndTruncatesText(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, M = G.modal, T = window.__t, doc = window.document;
  var longDesc = new Array(400).join("x");
  T.batch("tools.changed", { tools: [
    { name: "sketchy", label: "<img src=x onerror=alert(1)>", description: "<script>alert(1)</script> " + longDesc,
      enabled: true, available: true, restart_required: false }
  ] });
  doc.getElementById("gchat-tools-btn").click();
  var rec = M.topOpenRecord();
  if (!rec) return T.fail("Tools modal must open");
  if (rec.dlg.querySelectorAll("img").length !== 0) return T.fail("markup in tool fields must never become elements");
  if (rec.dlg.querySelectorAll("script").length !== 0) return T.fail("script markup must never become an element");
  var row = doc.querySelector("li.gchat-tool-row");
  if (!row) return T.fail("row missing");
  if ((row.textContent || "").indexOf("<img src=x onerror=alert(1)>") === -1) {
    return T.fail("label markup must be rendered as literal text");
  }
  var desc = row.querySelector(".gchat-tool-desc");
  if ((desc.textContent || "").length > 241) {
    return T.fail("description must be bounded to 240 chars, got " + desc.textContent.length);
  }
  // The palette never exposes free-form command input.
  var fields = rec.dlg.querySelectorAll("input");
  if (fields.length !== 1) return T.fail("Tools modal must only contain the filter input, got " + fields.length);
  if (fields[0].getAttribute("aria-label") !== "Filter tools") {
    return T.fail("the only input must be the Filter tools field");
  }
  // No session credentials or unrelated state leak into the palette.
  var modalText = rec.dlg.textContent || "";
  var st = G.getState();
  if (st.sessionId && modalText.indexOf(st.sessionId) !== -1) {
    return T.fail("Tools palette must not render the session id");
  }
  if (st.clientToken && modalText.indexOf(st.clientToken) !== -1) {
    return T.fail("Tools palette must not render the client token");
  }
  if (modalText.indexOf("goa.chat.") !== -1) {
    return T.fail("Tools palette must not render local storage keys");
  }
  return T.ok();
`)
}

func TestToolsModalConvergesFromExternalChange(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, chatToolsFixtureJS+`
  var btn = doc.getElementById("gchat-tools-btn");
  installTools();
  btn.click();
  if (!M.topOpenRecord()) return T.fail("Tools modal must open");
  if (carefulChecked("agent") !== "false") return T.fail("precondition: agent disabled");

  // Another tab (or the TUI) turns the tool on: the open palette converges.
  T.batch("tools.changed", { tools: [
    { name: "read_file", label: "Read File", description: "Read a file from disk",
      enabled: true, available: true, restart_required: false },
    { name: "generate_image", label: "Generate Image", description: "Create images from a prompt",
      enabled: true, available: false, gate_reason: "no image provider configured", restart_required: false },
    { name: "agent", label: "Agent", description: "Delegate work to a sub-agent",
      enabled: true, available: true, restart_required: false }
  ] });
  if (carefulChecked("agent") !== "true") return T.fail("open palette must converge on external tools.changed");
  if (toolsBadgeText() !== "3") return T.fail("topbar badge must converge too, got " + toolsBadgeText());
  if (sesNoAction() !== true) return T.fail("external convergence must not enqueue actions");

  // A snapshot resync replaces the catalogue too.
  var st = G.getState();
  G.receiveEnvelope({
    v: 1, t: "chat.snapshot", epoch: st.epoch, seq: st.lastSeq + 1,
    data: {
      session_id: st.sessionId, epoch: st.epoch, seq: st.lastSeq + 1,
      items: [], status: {}, model: {}, theme: { mode: "dark", vars: {} },
      steer_targets: [{ name: "main", role: "main", status: "main" }],
      tools: [
        { name: "read_file", label: "Read File", description: "Read a file from disk",
          enabled: false, available: true, restart_required: false }
      ]
    }
  });
  if (rowByName("agent")) return T.fail("snapshot resync must replace the palette rows");
  if (carefulChecked("read_file") !== "false") return T.fail("snapshot resync must converge the remaining row");
  if (toolsBadgeText() !== "0") {
    return T.fail("snapshot resync must update the topbar badge, got " + toolsBadgeText());
  }
  return T.ok();

  function carefulChecked(name) {
    var r = rowByName(name);
    return r ? r.querySelector("button.gchat-switch").getAttribute("aria-checked") : "";
  }
  function sesNoAction() {
    return T.actionsOf("tool.set").length === 0;
  }
`)
}

// chatCSSMediaBlock returns the body of the first @media block whose prelude
// starts with query, using brace depth so nested blocks stay intact.
func chatCSSMediaBlock(css, query string) string {
	idx := strings.Index(css, query)
	if idx < 0 {
		return ""
	}
	open := strings.Index(css[idx:], "{")
	if open < 0 {
		return ""
	}
	start := idx + open
	depth := 0
	for i := start; i < len(css); i++ {
		switch css[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return css[start : i+1]
			}
		}
	}
	return ""
}

func TestToolsAndAppearanceStaticCSS(t *testing.T) {
	t.Parallel()
	src, err := chatStaticAssets.ReadFile("assets/chat.css")
	if err != nil {
		t.Fatalf("read embedded chat.css: %v", err)
	}
	css := string(src)
	required := []string{
		".gchat-toggle {",
		".gchat-toggle:hover {",
		".gchat-toggle-input {",
		".gchat-toggle-input:focus-visible {",
		".gchat-toggle-text {",
		".gchat-icon {",
		".gchat-icon-path {",
		".gchat-tool-count {",
		".gchat-tool-count:empty {",
		".gchat-tools-count {",
		".gchat-tool-list {",
		".gchat-tool-row {",
		`.gchat-tool-row[aria-busy="true"] {`,
		".gchat-tool-head {",
		".gchat-tool-label {",
		".gchat-tool-name {",
		".gchat-tool-desc {",
		".gchat-tool-meta {",
		".gchat-tool-gate,",
		".gchat-tool-restart {",
		".gchat-tool-empty {",
		".gchat-switch {",
		`.gchat-switch[aria-checked="true"] {`,
		".gchat-switch:disabled {",
		".gchat-switch-knob {",
		`.gchat-switch[aria-checked="true"] .gchat-switch-knob {`,
	}
	for _, needle := range required {
		if !strings.Contains(css, needle) {
			t.Errorf("chat.css missing required rule %q", needle)
		}
	}

	// Narrow layout must keep the new header controls inside the viewport.
	narrow := chatCSSMediaBlock(css, "@media (max-width: 860px)")
	if narrow == "" {
		t.Fatal("chat.css missing the max-width 860px narrow block")
	}
	for _, needle := range []string{
		".gchat-topbar {",
		".gchat-topbar-group {",
		".gchat-topbar-group .gchat-select",
		".gchat-topbar-group .gchat-btn",
		".gchat-topbar-group .gchat-toggle",
	} {
		if !strings.Contains(narrow, needle) {
			t.Errorf("narrow media block missing %q", needle)
		}
	}

	// Reduced motion must not animate the switch knob.
	reduced := chatCSSMediaBlock(css, "@media (prefers-reduced-motion: reduce)")
	if !strings.Contains(reduced, ".gchat-switch-knob") {
		t.Error("prefers-reduced-motion block must disable the switch knob transition")
	}

	// Zero external fetches remain a hard rule for the stylesheet.
	if strings.Contains(css, "url(") || strings.Contains(css, "@import") {
		t.Error("chat.css must not fetch external resources (url()/@import)")
	}
}

// TestToolsToggleFailureWithoutOpenPaletteToasts proves a failed tool.set while
// the palette is closed is still surfaced (never silent) via the standard toast.
func TestToolsToggleFailureWithoutOpenPaletteToasts(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, chatToolsFixtureJS+`
  var btn = doc.getElementById("gchat-tools-btn");
  installTools();
  btn.click();
  if (!M.topOpenRecord()) return T.fail("Tools modal must open");
  switchOf("agent").click();
  var acts = T.actionsOf("tool.set");
  if (acts.length !== 1) return T.fail("expected one pending tool.set, got " + acts.length);
  var id = acts[0].id;

  // User dismisses the palette before the acknowledgement arrives.
  var esc = T.key(M.topOpenRecord().dlg, "Escape");
  if (esc.defaultPrevented !== true) return T.fail("Escape must close the Tools modal");
  if (M.topOpenRecord()) return T.fail("palette must be closed");

  T.ack(id, { ok: false, code: "internal_error", message: "Failed to save config: permission denied" });
  if (G.getState().outbox.size !== 0) return T.fail("failed ack must clear the pending action");
  var toastText = window.__text("gchat-toasts");
  if ((toastText || "").indexOf("Failed to save config: permission denied") === -1) {
    return T.fail("a failure with the palette closed must surface a toast, got: " + toastText);
  }
  var agentState = G.getState().tools.filter(function (t) { return t && t.name === "agent"; })[0];
  if (!agentState || agentState.enabled !== false) {
    return T.fail("failed toggle must keep the prior authoritative state: " + JSON.stringify(agentState));
  }
  return T.ok();
`)
}
