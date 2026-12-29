// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

// modalOutsideSnapshotJS captures outside-chrome DOM node references and the
// conversation scroller position so modal-only renders can prove they left the
// stream, session list, topbar and composer untouched.
const modalOutsideSnapshotJS = `
  var G = window.GoaChat, U = G.ui, M = G.modal, T = window.__t, doc = window.document;
  function seedChatOutside() {
    T.batch("sessions.changed", { sessions: [
      { name: "alpha", active: true, first_message: "Alpha topic" },
      { name: "beta", active: false, first_message: "Beta topic" }
    ] });
    T.batch("message.upsert", { item: { id: "u1", kind: "user", markdown: "hello question", turn_id: "t1" } });
    T.batch("message.upsert", { item: { id: "a1", kind: "assistant", markdown: "hello answer", turn_id: "t1", streaming: false } });
    U.render(T.ctx());
  }
  function snapshotOutside() {
    var scroller = doc.getElementById("gchat-scroll");
    var ol = doc.getElementById("gchat-stream");
    var sessionList = doc.getElementById("gchat-session-list");
    var topbar = doc.getElementById("gchat-topbar");
    var input = doc.getElementById("gchat-input");
    for (var i = 0; i < ol.children.length; i++) ol.children[i].__setHeight(120);
    for (var j = 0; j < sessionList.children.length; j++) sessionList.children[j].__setHeight(40);
    scroller.clientHeight = 200;
    scroller._minH = 1200;
    U.setStickToBottom(true);
    scroller.scrollTop = 123;
    U.setStickToBottom(true);
    input.value = "keep my composer draft";
    input.setSelectionRange(7, 7);
    var streamLis = [];
    for (var s = 0; s < ol.children.length; s++) streamLis.push(ol.children[s]);
    var sessionLis = [];
    for (var k = 0; k < sessionList.children.length; k++) sessionLis.push(sessionList.children[k]);
    var topKids = [];
    for (var t = 0; t < topbar.childNodes.length; t++) topKids.push(topbar.childNodes[t]);
    if (scroller.scrollTop !== 123) return T.fail("setup: scroller scrollTop did not reach 123, got " + scroller.scrollTop);
    return {
      initialScrollTop: scroller.scrollTop,
      scroller: scroller, ol: ol, streamLis: streamLis,
      sessionLis: sessionLis, topKids: topKids, input: input,
      composerParentKids: Array.prototype.slice.call(input.parentNode.childNodes)
    };
  }
  function assertOutsideUnchanged(snap) {
    var ol = doc.getElementById("gchat-stream");
    if (ol !== snap.ol) return "stream <ol> node replaced";
    if (ol.children.length !== snap.streamLis.length) return "stream <li> count changed: " + ol.children.length + " vs " + snap.streamLis.length;
    for (var i = 0; i < snap.streamLis.length; i++) {
      if (ol.children[i] !== snap.streamLis[i]) return "stream <li> at " + i + " was rebuilt";
    }
    var sessionList = doc.getElementById("gchat-session-list");
    if (sessionList.children.length !== snap.sessionLis.length) return "session row count changed";
    for (var j = 0; j < snap.sessionLis.length; j++) {
      if (sessionList.children[j] !== snap.sessionLis[j]) return "session row " + j + " was rebuilt";
    }
    var topbar = doc.getElementById("gchat-topbar");
    if (topbar.childNodes.length !== snap.topKids.length) return "topbar child count changed";
    for (var k = 0; k < snap.topKids.length; k++) {
      if (topbar.childNodes[k] !== snap.topKids[k]) return "topbar child " + k + " was replaced";
    }
    if (doc.getElementById("gchat-input") !== snap.input) return "composer input node replaced";
    var parentKids = snap.input.parentNode.childNodes;
    if (parentKids.length !== snap.composerParentKids.length) return "composer container children changed";
    for (var m = 0; m < snap.composerParentKids.length; m++) {
      if (parentKids[m] !== snap.composerParentKids[m]) return "composer child " + m + " was rebuilt";
    }
    if (snap.scroller.scrollTop !== snap.initialScrollTop) {
      return "conversation scroller scrollTop jumped from " + snap.initialScrollTop + " to " + snap.scroller.scrollTop +
        " (scrollHeight=" + snap.scroller.scrollHeight + " clientHeight=" + snap.scroller.clientHeight + ")";
    }
    if (U.isStickToBottom() !== true) return "stickMode was mutated by modal update";
    return "";
  }
  function installRenderSpies() {
    var origRender = U.render;
    var origReconcile = M.reconcile;
    var counts = { full: 0, modal: 0 };
    U.render = function (c) { counts.full++; return origRender.apply(U, arguments); };
    M.reconcile = function (c) { counts.modal++; return origReconcile.apply(M, arguments); };
    return {
      counts: counts,
      restore: function () { U.render = origRender; M.reconcile = origReconcile; }
    };
  }
  function sendOps(ops) {
    var st = G.getState();
    G.receiveEnvelope({ v: 1, t: "chat.events", epoch: st.epoch, seq: st.lastSeq + 1, ops: ops });
  }
`

func TestModalUpdateDoesNotRefreshChatScreen(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, modalOutsideSnapshotJS+`
  seedChatOutside();
  var snap = snapshotOutside();
  var spies = installRenderSpies();
  try {
    T.batch("interaction.requested", {
      interaction: {
        request_id: "req_screen_1", version: 1, kind: "selector", scope: "session",
        title: "Choose profile", current: "a", allow_cancel: true,
        options: [
          { value: "a", label: "Alpha", description: "first" },
          { value: "b", label: "Beta", description: "second" }
        ]
      }
    });
    var rec = M.findRecByRequest("req_screen_1");
    if (!rec || rec.dlg.open !== true) return T.fail("selector modal must open on interaction.requested");
    if (spies.counts.full !== 0) return T.fail("interaction.requested ran full G.ui.render " + spies.counts.full + " times");
    if (spies.counts.modal === 0) return T.fail("interaction.requested must reconcile modals");
    var err = assertOutsideUnchanged(snap);
    if (err) return T.fail("after requested: " + err);

    var rowsBefore = rec.optionListEl.querySelectorAll(".gchat-option-row");
    var mainBtnsBefore = rec.optionListEl.querySelectorAll("button.gchat-option-main");
    T.batch("interaction.updated", {
      interaction: {
        request_id: "req_screen_1", version: 2, kind: "selector", scope: "session",
        title: "Choose profile v2", current: "b", allow_cancel: true,
        options: [
          { value: "a", label: "Alpha renamed", description: "first updated" },
          { value: "b", label: "Beta renamed", description: "second updated" },
          { value: "c", label: "Gamma new", description: "third" }
        ]
      },
      mode: "update"
    });
    if (spies.counts.full !== 0) return T.fail("interaction.updated ran full G.ui.render");
    err = assertOutsideUnchanged(snap);
    if (err) return T.fail("after updated: " + err);
    var mainBtns = rec.optionListEl.querySelectorAll("button.gchat-option-main");
    if (mainBtns.length !== 3) return T.fail("updated modal must show 3 options, got " + mainBtns.length);
    if (rowsBefore.length !== 2 || mainBtns[0] !== mainBtnsBefore[0] || mainBtns[1] !== mainBtnsBefore[1]) {
      return T.fail("interaction.updated must reuse existing option rows and buttons by value");
    }
    if (mainBtns[0].querySelector(".gchat-option-label").textContent !== "Alpha renamed" ||
        mainBtns[1].querySelector(".gchat-option-label").textContent !== "Beta renamed" ||
        mainBtns[2].querySelector(".gchat-option-label").textContent !== "Gamma new") {
      return T.fail("modal option labels did not update in modal render");
    }

    // User focuses second option and answers via interaction.respond.
    // Both queuing the response and receiving its ack must stay modal-only.
    mainBtns[1].focus();
    spies.counts.full = 0;
    var actionId = G.sendAction("interaction.respond", { request_id: "req_screen_1", action: "select", value: "b" });
    if (!actionId) return T.fail("interaction.respond action was not queued");
    T.ack(actionId, { ok: true, result: { open: true, resolved: false } });
    if (spies.counts.full !== 0) {
      return T.fail("interaction.respond ack with modal still open ran full G.ui.render " + spies.counts.full + " times");
    }
    if (!M.findRecByRequest("req_screen_1") || rec.dlg.open !== true) {
      return T.fail("open/resolved=false ack must keep dialog open");
    }
    err = assertOutsideUnchanged(snap);
    if (err) return T.fail("after respond ack: " + err);

    // Closing ack fast-path (dialog close via interaction.respond result).
    var closeAid = G.sendAction("interaction.respond", { request_id: "req_screen_1", action: "cancel" });
    spies.counts.full = 0;
    T.ack(closeAid, { ok: true, result: { resolved: true } });
    if (spies.counts.full !== 0) return T.fail("closing interaction.respond ack ran full G.ui.render");
    if (rec.dlg.open !== false || M.findRecByRequest("req_screen_1")) {
      return T.fail("resolved ack must close the broker dialog");
    }
    err = assertOutsideUnchanged(snap);
    if (err) return T.fail("after dialog close: " + err);

    // Server-driven interaction.resolved closes an open modal without full render.
    T.batch("interaction.requested", {
      interaction: {
        request_id: "req_screen_2", version: 1, kind: "confirm", scope: "session",
        title: "Confirm?", allow_cancel: true,
        options: [{ value: "yes", label: "Yes" }, { value: "no", label: "No" }]
      }
    });
    spies.counts.full = 0;
    T.batch("interaction.resolved", { request_id: "req_screen_2", reason: "resolved_elsewhere" });
    if (spies.counts.full !== 0) return T.fail("interaction.resolved ran full G.ui.render");
    if (M.findRecByRequest("req_screen_2")) return T.fail("interaction.resolved must close open modal record");
    err = assertOutsideUnchanged(snap);
    if (err) return T.fail("after interaction.resolved: " + err);
    return T.ok();
  } finally {
    spies.restore();
  }
  `)
}

func TestViewModalOpenCloseDoesNotRefreshChatScreen(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, modalOutsideSnapshotJS+`
  seedChatOutside();
  var snap = snapshotOutside();
  var spies = installRenderSpies();
  try {
    T.batch("ui.modal", { modal: { modal_id: "0123456789abcd01", title: "Info dialog", content: "Details body", format: "plain" } });
    var rec = M.topOpenRecord();
    if (!rec || !rec.isViewModal || rec.dlg.open !== true) return T.fail("ui.modal must open view-only dialog");
    if (spies.counts.full !== 0) return T.fail("ui.modal open ran full G.ui.render " + spies.counts.full + " times");
    var err = assertOutsideUnchanged(snap);
    if (err) return T.fail("after ui.modal open: " + err);
    spies.counts.full = 0;
    var closeBtn = rec.closeXBtn;
    if (!closeBtn) return T.fail("view modal must have a close X button");
    closeBtn.click();
    if (rec.dlg.open !== false || M.topOpenRecord()) return T.fail("close button must close view modal");
    if (spies.counts.full !== 0) return T.fail("closing view modal ran full G.ui.render " + spies.counts.full + " times");
    err = assertOutsideUnchanged(snap);
    if (err) return T.fail("after view modal close: " + err);
    return T.ok();
  } finally {
    spies.restore();
  }
  `)
}

func TestModalDraftRestoreUpdatesOnlyComposerInput(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, modalOutsideSnapshotJS+`
  seedChatOutside();
  var snap = snapshotOutside();
  snap.input.value = "pre-prompt text";
  snap.input.setSelectionRange(13, 13);
  T.batch("interaction.requested", {
    interaction: {
      request_id: "req_comp_draft", version: 1, kind: "composer_prompt", scope: "session",
      title: "Type a name", allow_cancel: true
    }
  });
  if (G.modal.activeComposerPromptRequestID !== "req_comp_draft") {
    return T.fail("composer prompt banner must become active");
  }
  snap.input.value = "in-progress reply";
  var spies = installRenderSpies();
  try {
    T.batch("interaction.resolved", { request_id: "req_comp_draft", reason: "cancelled", restore_draft: true });
    if (spies.counts.full !== 0) {
      return T.fail("composer_prompt interaction.resolved with restore_draft ran full render " + spies.counts.full + " times");
    }
    if (snap.input.value !== "pre-prompt text") {
      return T.fail("draft must be restored narrowly to composer input, got " + JSON.stringify(snap.input.value));
    }
    if (G.modal.activeComposerPromptRequestID !== null || doc.getElementById("gchat-composer-banner")) {
      return T.fail("composer prompt banner must be removed on resolve");
    }
    snap.input.value = "keep my composer draft";
    var err = assertOutsideUnchanged(snap);
    if (err) return T.fail("outside DOM after draft restore: " + err);
    return T.ok();
  } finally {
    spies.restore();
  }
  `)
}

func TestMixedModalAndStreamBatchRefreshesChatScreen(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, modalOutsideSnapshotJS+`
  seedChatOutside();
  T.batch("interaction.requested", {
    interaction: {
      request_id: "req_mixed_1", version: 1, kind: "selector", scope: "session",
      title: "Mixed test", allow_cancel: true,
      options: [{ value: "a", label: "A" }, { value: "b", label: "B" }]
    }
  });
  var rec = M.findRecByRequest("req_mixed_1");
  var spies = installRenderSpies();
  try {
    sendOps([
      { op: "interaction.updated", data: { interaction: {
        request_id: "req_mixed_1", version: 2, kind: "selector", scope: "session",
        title: "Mixed updated", allow_cancel: true,
        options: [{ value: "a", label: "A2" }, { value: "b", label: "B2" }]
      } } },
      { op: "message.upsert", data: { item: { id: "u_mixed", kind: "user", markdown: "stream item in mixed batch", turn_id: "tm" } } }
    ]);
    if (spies.counts.full === 0) return T.fail("mixed modal + stream batch must still run full G.ui.render");
    var streamText = doc.getElementById("gchat-stream").textContent || "";
    if (streamText.indexOf("stream item in mixed batch") === -1) {
      return T.fail("mixed batch stream item must render in stream");
    }
    if (rec.titleEl.textContent !== "Mixed updated") {
      return T.fail("mixed batch must also update open modal title, got " + rec.titleEl.textContent);
    }
    return T.ok();
  } finally {
    spies.restore();
  }
  `)
}

func TestSelectorHighlightMoveReusesOptionButtons(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, M = G.modal, T = window.__t, doc = window.document;
  T.batch("interaction.requested", {
    interaction: {
      request_id: "req_hl", version: 1, kind: "selector", scope: "session",
      title: "Step one", description: "First page description", current: "b", allow_cancel: true,
      options: [
        { value: "a", label: "Alpha", description: "A desc" },
        { value: "b", label: "Beta", description: "B desc" },
        { value: "c", label: "Gamma", description: "C desc" },
        { value: "d", label: "Delta", description: "D desc" }
      ]
    }
  });
  var rec = M.findRecByRequest("req_hl");
  if (!rec || !rec.optionListEl) return T.fail("selector modal must open");
  var list = rec.optionListEl;
  function rowsNow() { return list.querySelectorAll(".gchat-option-row"); }
  function btnsNow() { return list.querySelectorAll("button.gchat-option-main"); }
  for (var r0 = 0; r0 < rowsNow().length; r0++) rowsNow()[r0].__setHeight(60);
  list.clientHeight = 90;
  list.scrollTop = 30;

  // 1. Highlight move while filter input is focused.
  var fi = rec.filterInput;
  fi.focus();
  var rowsBefore = rowsNow();
  var btnsBefore = btnsNow();
  var stBefore = list.scrollTop;
  T.key(fi, "ArrowDown");
  var rowsAfter = rowsNow();
  var btnsAfter = btnsNow();
  for (var i = 0; i < rowsBefore.length; i++) {
    if (rowsAfter[i] !== rowsBefore[i]) return T.fail("ArrowDown rebuilt option row " + i);
    if (btnsAfter[i] !== btnsBefore[i]) return T.fail("ArrowDown rebuilt option button " + i);
  }
  if (doc.activeElement !== fi) return T.fail("ArrowDown must keep focus on filter input");
  if (list.scrollTop !== stBefore) return T.fail("ArrowDown moved list.scrollTop when row visible: " + list.scrollTop);
  if (fi.getAttribute("aria-activedescendant") !== "gchat-mopt-2") {
    return T.fail("aria-activedescendant must follow highlight, got " + fi.getAttribute("aria-activedescendant"));
  }
  for (var j = 0; j < rowsAfter.length; j++) {
    var wantActive = j === 2;
    if (rowsAfter[j].getAttribute("aria-selected") !== (wantActive ? "true" : "false")) {
      return T.fail("row " + j + " aria-selected wrong after ArrowDown");
    }
    var hasActiveClass = rowsAfter[j].className.indexOf("is-active") !== -1;
    if (hasActiveClass !== wantActive) return T.fail("row " + j + " is-active class wrong after ArrowDown");
  }
  if (!rowsAfter[2].__lastScrollIntoView) return T.fail("highlight helper must scroll active row into view");

  // 2. Highlight move while option button itself is focused.
  T.key(fi, "ArrowUp");
  btnsAfter[1].focus();
  T.key(btnsAfter[1], "ArrowDown");
  if (doc.activeElement !== btnsAfter[1]) return T.fail("ArrowDown must not destroy or steal focus from focused option button");
  if (btnsNow()[1] !== btnsAfter[1]) return T.fail("ArrowUp/Down replaced focused option button");

  // 3. Option content update + page title/hint update preserves keyed nodes, scroll, focus and caret.
  fi.focus();
  list.scrollTop = 25;
  var titleBefore = rec.dlg.querySelector(".gchat-modal-title");
  var hintBefore = rec.dlg.querySelector(".gchat-modal-hint");
  T.batch("interaction.updated", {
    interaction: {
      request_id: "req_hl", version: 2, kind: "selector", scope: "session",
      title: "Step two details", description: "Second page description", current: "c", allow_cancel: true,
      options: [
        { value: "c", label: "Gamma v2", description: "C desc v2", checked: true },
        { value: "a", label: "Alpha v2" },
        { value: "d", label: "Delta v2", description: "D desc v2", disabled: true },
        { value: "b", label: "Beta v2", description: "B desc v2" }
      ]
    },
    mode: "update"
  });
  var titleAfter = rec.dlg.querySelector(".gchat-modal-title");
  var hintAfter = rec.dlg.querySelector(".gchat-modal-hint");
  if (!titleAfter || titleAfter.textContent !== "Step two details") {
    return T.fail("selector dialog title must update on page change, got " + (titleAfter && titleAfter.textContent));
  }
  if (titleAfter !== titleBefore) return T.fail("title element itself should update in place, not be replaced");
  if (!hintAfter || hintAfter.textContent !== "Second page description") {
    return T.fail("selector hint/description must update on page change, got " + (hintAfter && hintAfter.textContent));
  }
  if (hintBefore && hintAfter !== hintBefore) return T.fail("hint element must be reused in place");
  if (list.scrollTop !== 25) return T.fail("option update reset list.scrollTop: " + list.scrollTop);
  if (doc.activeElement !== fi) return T.fail("option update must preserve search input focus");
  var byVal = {};
  var rowsUpd = rowsNow();
  for (var k = 0; k < rowsUpd.length; k++) {
    var v = rowsUpd[k].getAttribute("data-option-value") || rowsUpd[k].querySelector("button").getAttribute("data-option-value");
    byVal[v] = rowsUpd[k];
  }
  if (byVal.c.querySelector("button.gchat-option-main") !== btnsBefore[2]) return T.fail("option c button must be reused across reorder/update");
  if (byVal.a.querySelector("button.gchat-option-main") !== btnsBefore[0]) return T.fail("option a button must be reused across reorder/update");
  if (byVal.d.querySelector("button.gchat-option-main") !== btnsBefore[3]) return T.fail("option d button must be reused across update");
  if (byVal.b.querySelector("button.gchat-option-main") !== btnsBefore[1]) return T.fail("option b button must be reused across reorder/update");
  var btnA = byVal.a.querySelector("button.gchat-option-main");
  var btnC = byVal.c.querySelector("button.gchat-option-main");
  var btnD = byVal.d.querySelector("button.gchat-option-main");
  if (btnA.childNodes.length !== 1 || btnA.textContent !== "Alpha v2") {
    return T.fail("removed description must leave single label span: " + btnA.textContent + " children=" + btnA.childNodes.length);
  }
  if (btnC.getAttribute("data-checked") !== "true") return T.fail("checked option must carry data-checked=true");
  if (btnD.disabled !== true || btnD.getAttribute("data-opt-disabled") !== "1") {
    return T.fail("disabled option switch/button disabled state not synced in place");
  }

  // 4. Removing the focused option's row moves focus to a sensible in-dialog target, never body.
  var btnCnow = byVal.c.querySelector("button.gchat-option-main");
  btnCnow.focus();
  T.batch("interaction.updated", {
    interaction: {
      request_id: "req_hl", version: 3, kind: "selector", scope: "session",
      title: "Step three", allow_cancel: true,
      options: [{ value: "a", label: "Alpha v3" }, { value: "b", label: "Beta v3" }]
    },
    mode: "update"
  });
  if (rec.dlg.contains(doc.activeElement) !== true || doc.activeElement === doc.body) {
    return T.fail("focus must stay inside dialog when focused option is removed");
  }
  return T.ok();
  `)
}

func TestToolsPaletteTogglePreservesRowsFocusScrollAndBadge(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, modalOutsideSnapshotJS+`
  T.batch("tools.changed", { tools: [
    { name: "read_file", label: "Read File", description: "Read files", enabled: true, available: true },
    { name: "agent", label: "Agent", description: "Delegate work", enabled: false, available: true },
    { name: "bash_tool", label: "Bash", description: "Run commands", enabled: true, available: true },
    { name: "webfetch", label: "Web Fetch", description: "Fetch URLs", enabled: false, available: true }
  ] });
  seedChatOutside();
  var outside = snapshotOutside();
  var toolsBtn = doc.getElementById("gchat-tools-btn");
  toolsBtn.focus();
  toolsBtn.click();
  var rec = M.topOpenRecord();
  if (!rec || rec.kind !== "local_tools") return T.fail("Tools palette must open");
  var list = doc.getElementById("gchat-tools-list");
  var badge = doc.querySelector("#gchat-tools-btn .gchat-tool-count");
  if (!badge) return T.fail("tools badge must exist");
  function rowOf(name) {
    var rows = list.querySelectorAll("li.gchat-tool-row");
    for (var i = 0; i < rows.length; i++) if (rows[i].getAttribute("data-tool-name") === name) return rows[i];
    return null;
  }
  var rows = list.querySelectorAll("li.gchat-tool-row");
  for (var r = 0; r < rows.length; r++) rows[r].__setHeight(50);
  list.clientHeight = 90;
  list.scrollTop = 20;

  var agRow0 = rowOf("agent");
  var agSw0 = agRow0.querySelector("button.gchat-switch");
  var rfRow0 = rowOf("read_file");
  var rfSw0 = rfRow0.querySelector("button.gchat-switch");
  agSw0.focus();
  var spies = installRenderSpies();
  try {
    agSw0.click();
    var acts = T.actionsOf("tool.set");
    if (acts.length !== 1) return T.fail("switch click must send one tool.set, got " + acts.length);
    if (agSw0.disabled === true) return T.fail("in-flight switch must stay enabled so focus is not dropped");
    if (doc.activeElement !== agSw0) return T.fail("switch click must keep focus on switch");
    if (rowOf("agent") !== agRow0) return T.fail("toggle click must not rebuild tool row");

    spies.counts.full = 0;
    T.ack(acts[0].id, { ok: true, result: { name: "agent", enabled: true, available: true } });
    if (spies.counts.full !== 0) return T.fail("handled tool.set ack in Tools palette must not run full G.ui.render");
    if (rowOf("agent") !== agRow0 || rowOf("agent").querySelector("button.gchat-switch") !== agSw0) {
      return T.fail("tool.set ack must preserve li and switch node identities");
    }
    if (agRow0.getAttribute("aria-busy") === "true") return T.fail("ack must clear row aria-busy");
    if (doc.activeElement !== agSw0) return T.fail("tool.set ack must keep focus on operated switch");
    if (list.scrollTop !== 20) return T.fail("tool.set ack must preserve list.scrollTop, got " + list.scrollTop);
    var outErr = assertOutsideUnchanged(outside);
    if (outErr) return T.fail("outside DOM after tool.set ack: " + outErr);

    // Authoritative tools.changed flips switch and topbar badge in place without
    // rebuilding the screen behind the open palette (this is the follow-up event
    // every real tool.set produces after its ack).
    spies.counts.full = 0;
    T.batch("tools.changed", { tools: [
      { name: "read_file", label: "Read File", description: "Read files", enabled: true, available: true },
      { name: "agent", label: "Agent", description: "Delegate work", enabled: true, available: true },
      { name: "bash_tool", label: "Bash", description: "Run commands", enabled: true, available: true },
      { name: "webfetch", label: "Web Fetch", description: "Fetch URLs", enabled: false, available: true }
    ] });
    if (agRow0.querySelector("button.gchat-switch").getAttribute("aria-checked") !== "true") {
      return T.fail("authoritative tools.changed must set switch aria-checked=true in place");
    }
    if (rowOf("agent") !== agRow0) return T.fail("tools.changed must not rebuild tool rows in place");
    if (rowOf("read_file") !== rfRow0 || rowOf("read_file").querySelector("button.gchat-switch") !== rfSw0) {
      return T.fail("tools.changed must preserve unrelated tool row and switch nodes");
    }
    if (badge.textContent !== "3") return T.fail("tools badge must show 3 enabled tools, got " + badge.textContent);
    if (toolsBtn.getAttribute("title").indexOf("3 enabled") === -1) {
      return T.fail("tools button tooltip must show 3 enabled, got " + toolsBtn.getAttribute("title"));
    }
    if (list.scrollTop !== 20) return T.fail("tools.changed must preserve list.scrollTop");
    if (spies.counts.full !== 0) return T.fail("tools.changed must not run full G.ui.render while converging Tools palette");
    outErr = assertOutsideUnchanged(outside);
    if (outErr) return T.fail("outside DOM after tools.changed: " + outErr);
    if (doc.activeElement !== agSw0) return T.fail("tools.changed must keep focus on switch agSw0");

    // Failure ack keeps switch state and focus while surfacing inline error.
    rfSw0.focus();
    rfSw0.click();
    var acts2 = T.actionsOf("tool.set");
    if (acts2.length !== 1) return T.fail("expected one new tool.set on read_file toggle");
    spies.counts.full = 0;
    T.ack(acts2[0].id, { ok: false, code: "internal_error", message: "Cannot persist" });
    if (spies.counts.full !== 0) return T.fail("handled failed tool.set ack in palette must not run full render");
    if (rowOf("read_file") !== rfRow0 || doc.activeElement !== rfSw0) {
      return T.fail("failed tool.set ack must preserve row and switch focus");
    }
    if (rfSw0.getAttribute("aria-checked") !== "true") return T.fail("failed toggle must keep prior aria-checked");
    var errEl = rec.dlg.querySelector(".gchat-modal-error");
    if (!errEl || errEl.textContent !== "Cannot persist") return T.fail("failed ack must render inline error");

    // Filter membership changes remove only non-matching rows and keep matching row nodes.
    var f = doc.getElementById("gchat-tools-filter");
    f.value = "agent";
    f.dispatchEvent(new window.Event("input", { bubbles: true }));
    var filteredRows = list.querySelectorAll("li.gchat-tool-row");
    if (filteredRows.length !== 1 || filteredRows[0] !== agRow0) {
      return T.fail("filtering must leave the matching li node intact and remove others");
    }
    f.value = "zzzz-no-match";
    f.dispatchEvent(new window.Event("input", { bubbles: true }));
    if (list.querySelectorAll("li.gchat-tool-row").length !== 0) return T.fail("no-match filter must render 0 tool rows");
    if (!list.querySelector("li.gchat-tool-empty")) return T.fail("no-match filter must render empty row");
    f.value = "";
    f.dispatchEvent(new window.Event("input", { bubbles: true }));
    if (rowOf("agent") !== agRow0 || rowOf("read_file") !== rfRow0 || rowOf("read_file").querySelector("button.gchat-switch") !== rfSw0) {
      return T.fail("restored filter must reuse retained li and switch nodes");
    }

    // Modal close still closes the palette and restores focus to tools button.
    doc.getElementById("gchat-tools-close").click();
    if (M.topOpenRecord() || rec.dlg.open !== false) return T.fail("Tools Close button must close palette");
    if (doc.activeElement !== toolsBtn) return T.fail("closing Tools palette must restore focus to tools trigger");
    return T.ok();
  } finally {
    spies.restore();
  }
  `)
}

func TestRenderModalsReconcilesOnlyModalsDirectly(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, modalOutsideSnapshotJS+`
  seedChatOutside();
  var snap = snapshotOutside();
  var spies = installRenderSpies();
  try {
    U.renderModals(T.ctx());
    if (spies.counts.full !== 0) return T.fail("ui.renderModals must never call full G.ui.render");
    if (spies.counts.modal !== 1) return T.fail("ui.renderModals must call G.modal.reconcile once, got " + spies.counts.modal);
    var err = assertOutsideUnchanged(snap);
    if (err) return T.fail("ui.renderModals touched outside DOM: " + err);
    return T.ok();
  } finally {
    spies.restore();
  }
  `)
}

func TestSelectorFilterInputKeepsCaretAcrossOptionUpdates(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, M = G.modal, T = window.__t, doc = window.document;
  T.batch("interaction.requested", {
    interaction: {
      request_id: "req_caret", version: 1, kind: "selector", scope: "session",
      title: "Pick color", current: "green", allow_cancel: true,
      options: [
        { value: "green", label: "green" },
        { value: "green_dark", label: "green dark" },
        { value: "red", label: "red" },
        { value: "green_bright", label: "green bright" }
      ]
    }
  });
  var rec = M.findRecByRequest("req_caret");
  var list = rec.optionListEl;
  var fi = rec.filterInput;
  for (var r = 0; r < list.children.length; r++) list.children[r].__setHeight(60);
  list.clientHeight = 80;
  fi.focus();
  fi.value = "green";
  fi.dispatchEvent(new window.Event("input", { bubbles: true }));
  fi.setSelectionRange(2, 4);
  list.scrollTop = 15;
  var rowsBefore = list.querySelectorAll(".gchat-option-row");
  if (rowsBefore.length !== 3) return T.fail("filter green must show 3 options, got " + rowsBefore.length);
  var scrollBefore = list.scrollTop;

  T.batch("interaction.updated", {
    interaction: {
      request_id: "req_caret", version: 2, kind: "selector", scope: "session",
      title: "Pick color v2", current: "green", allow_cancel: true,
      options: [
        { value: "green", label: "green forest" },
        { value: "green_dark", label: "green dark olive" },
        { value: "red", label: "red" },
        { value: "green_bright", label: "green bright lime" },
        { value: "green_mint", label: "green mint" }
      ]
    },
    mode: "update"
  });
  if (doc.activeElement !== fi) return T.fail("filter input must keep focus after option update");
  if (fi.selectionStart !== 2 || fi.selectionEnd !== 4) {
    return T.fail("filter input caret must be preserved, got " + fi.selectionStart + ".." + fi.selectionEnd);
  }
  if (fi.value !== "green") return T.fail("filter value must stay 'green', got " + fi.value);
  var rowsAfter = list.querySelectorAll(".gchat-option-row");
  if (rowsAfter.length !== 4) return T.fail("filtered update must show 4 matching options, got " + rowsAfter.length);
  if (rowsAfter[0] !== rowsBefore[0] || rowsAfter[1] !== rowsBefore[1]) {
    return T.fail("matching filtered option rows must be reused by value");
  }
  if (list.scrollTop !== scrollBefore) return T.fail("filter update changed list.scrollTop: " + list.scrollTop + " vs " + scrollBefore);
  return T.ok();
  `)
}
