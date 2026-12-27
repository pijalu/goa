// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

func chatSendCtrlOp(h *chatClientHarness, opName string, data map[string]any) {
	h.t.Helper()
	chatRecv(h, map[string]any{
		"v": 1, "t": "chat.ctrl",
		"data": map[string]any{"op": opName, "data": data},
	})
}

func TestSteeringRemoveUndoOrderPrefillFirst(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, M = G.modal, T = window.__t, U = G.ui;
  var input = window.document.getElementById("gchat-input");
  input.value = "";
  T.batch("steering.changed", { items: [ { index: 0, text: "undo text" } ], followups: [] });

  var aid = U.sendSteerEditToComposer({ index: 0, text: "undo text" });
  if (!aid || typeof aid !== "string") return T.fail("sendSteerEditToComposer must return action id");
  var rem = T.actionsOf("steering.remove");
  if (rem.length !== 1 || rem[0].id !== aid) return T.fail("steering.remove must be enqueued once");
  var rb = rem[0].bodyData.body;
  if (rb.index !== 0 || rb.return_to_composer !== true) return T.fail("steering.remove body wrong: " + JSON.stringify(rb));

  // Server prefill arrives BEFORE ack.
  T.batch("composer.prefill", { text: "undo text", mode: "append" }, { target_client_id: G.getState().clientId });
  if (input.value !== "undo text") return T.fail("prefill must populate composer with undo text, got: " + JSON.stringify(input.value));

  T.ack(aid, { ok: true, result: { removed: true, index: 0 } });
  if (U._getSteerUndo() !== null) return T.fail("prefill-first must NOT create steer undo slot on later ack");
  if (window.document.getElementById("gchat-undo-toast") !== null) return T.fail("prefill-first must not show undo toast");

  window.__advance(3000);
  if (U._getSteerUndo() !== null) return T.fail("no steer undo slot should appear after advancing time");
  if (window.document.getElementById("gchat-undo-toast") !== null) return T.fail("undo toast must not appear after 3s");
  var occurrences = input.value.split("undo text").length - 1;
  if (occurrences !== 1) return T.fail("undo text must appear exactly once, count=" + occurrences + " value=" + input.value);
  return T.ok();
`)
}

func TestSteeringRemoveUndoOrderTimeoutNoClickLatePrefillMergesOnce(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, U = G.ui;
  var input = window.document.getElementById("gchat-input");
  input.value = "";

  var aid = U.sendSteerEditToComposer({ index: 0, text: "undo text" });
  if (!aid) return T.fail("steer edit action must send");

  // Ack BEFORE prefill, window expires after 500ms with no click.
  T.ack(aid, { ok: true, result: { removed: true, index: 0 } });
  var slot = U._getSteerUndo();
  if (!slot || slot.undoUsed !== false) return T.fail("ok ack before prefill must create un-undone steer slot");
  if (window.document.getElementById("gchat-undo-toast") !== null) {
    return T.fail("undo toast must NOT appear before 500ms window expires");
  }
  window.__advance(499);
  if (window.document.getElementById("gchat-undo-toast") !== null) {
    return T.fail("undo toast must still be hidden at 499ms");
  }
  window.__advance(1); // exactly 500ms
  var toastEl = window.document.getElementById("gchat-undo-toast");
  if (!toastEl || !toastEl.parentNode) return T.fail("undo toast must appear at 500ms");
  var buttons = toastEl.querySelectorAll("button");
  var undoBtn = null;
  for (var i = 0; i < buttons.length; i++) {
    if (buttons[i].textContent === "Undo — restore to composer") undoBtn = buttons[i];
  }
  if (!undoBtn) return T.fail("undo toast must contain Undo — restore to composer button");

  // Late prefill arrives without user clicking Undo -> merges once and clears slot + toast.
  window.__advance(200);
  T.batch("composer.prefill", { text: "undo text", mode: "append" });
  if (input.value !== "undo text") return T.fail("late prefill must merge text into composer once, got: " + JSON.stringify(input.value));
  if (U._getSteerUndo() !== null) return T.fail("late prefill without click must clear steer undo slot");
  if (window.document.getElementById("gchat-undo-toast") !== null) {
    return T.fail("undo toast must be removed once late prefill merged");
  }
  window.__advance(10000);
  if (input.split === undefined) { /* noop */ }
  var cnt = input.value.split("undo text").length - 1;
  if (cnt !== 1) return T.fail("undo text must appear once after long advance, count=" + cnt + " value=" + input.value);
  if (U._getSteerUndo() !== null) return T.fail("steer undo slot must stay null");
  return T.ok();
`)
}

func TestSteeringRemoveUndoOrderTimeoutClickUndoLatePrefillSuppressed(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, U = G.ui;
  var input = window.document.getElementById("gchat-input");
  input.value = "";

  var aid = U.sendSteerEditToComposer({ index: 0, text: "undo text" });
  T.ack(aid, { ok: true, result: { removed: true, index: 0 } });
  window.__advance(500);
  var toastEl = window.document.getElementById("gchat-undo-toast");
  if (!toastEl) return T.fail("undo toast must appear at 500ms before click");
  var buttons = toastEl.querySelectorAll("button");
  var undoBtn = null;
  for (var i = 0; i < buttons.length; i++) {
    if (buttons[i].textContent === "Undo — restore to composer") undoBtn = buttons[i];
  }
  if (!undoBtn) return T.fail("undo button not found");
  undoBtn.click();

  if (input.value !== "undo text") return T.fail("clicking Undo must immediately append text to composer, got: " + JSON.stringify(input.value));
  if (window.document.getElementById("gchat-undo-toast") !== null) return T.fail("undo toast must be removed immediately after click");
  var slot = U._getSteerUndo();
  if (!slot || slot.undoUsed !== true) return T.fail("steer slot must remain tracked with undoUsed=true for late-prefill suppression window");

  window.__advance(1200);
  // Late server prefill arrives after Undo click -> suppressed by pre-merge gate.
  T.batch("composer.prefill", { text: "undo text", mode: "append" });
  var cnt = input.value.split("undo text").length - 1;
  if (cnt !== 1 || input.value !== "undo text") {
    return T.fail("late prefill after Undo click must be suppressed (no duplicate merge), value=" + JSON.stringify(input.value));
  }
  if (U._getSteerUndo() !== null) return T.fail("steer slot must be cleared once late prefill was suppressed");
  if (window.document.getElementById("gchat-undo-toast") !== null) return T.fail("undo toast must not reappear");

  // Unrelated text prefill (different text) must NOT be suppressed.
  T.batch("composer.prefill", { text: "other note", mode: "append" });
  if (input.value.indexOf("other note") === -1 || input.value.indexOf("undo text") === -1) {
    return T.fail("suppression must be scoped to the exact removed text, value=" + JSON.stringify(input.value));
  }
  window.__advance(10000);
  cnt = input.value.split("undo text").length - 1;
  if (cnt !== 1) return T.fail("undo text still must appear only once after cleanup timers, count=" + cnt);
  return T.ok();
`)
}

func TestSteeringRemovePlainRemoveAndFailedAckNoUndo(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, U = G.ui;
  var input = window.document.getElementById("gchat-input");
  input.value = "";

  // Plain steering.remove (no return_to_composer / Edit path) -> never creates Undo slot.
  var plainAid = G._controller.sendAction("steering.remove", { index: 0 }, null);
  T.ack(plainAid, { ok: true, result: { removed: true } });
  if (U._getSteerUndo() !== null) return T.fail("plain steering.remove must not create Undo slot");
  window.__advance(2000);
  if (window.document.getElementById("gchat-undo-toast") !== null) return T.fail("plain steering.remove must not show Undo toast");

  // Failed Edit ack -> no Undo slot.
  var failAid = U.sendSteerEditToComposer({ index: 0, text: "keep me out" });
  T.ack(failAid, { ok: false, code: "index_out_of_range", message: "gone" });
  if (U._getSteerUndo() !== null) return T.fail("failed steering.remove ack must not create Undo slot");
  window.__advance(2000);
  if (window.document.getElementById("gchat-undo-toast") !== null) return T.fail("failed ack must not show Undo toast");
  if (input.value.indexOf("keep me out") !== -1) return T.fail("failed ack must not prefill composer");
  return T.ok();
`)
}

func TestChatCompletionUTF16AndStaleDrops(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, U = G.ui;
  var input = window.document.getElementById("gchat-input");

  // Install manually-resolved HTTP thenables for deterministic out-of-order responses.
  window.__pend = [];
  window.__httpHandler = function (url, opts) {
    var okCb = null, errCb = null;
    var thenable = {
      then: function (a, b) { okCb = a; errCb = b; return thenable; }
    };
    window.__pend.push({
      url: String(url), opts: opts, body: JSON.parse(opts.body),
      deliver: function (data, okFlag, status) {
        if (!okCb) throw new Error("response handler not attached");
        okCb({ ok: okFlag !== false, status: status || 200, data: data, retryAfterMS: 0 });
      }
    });
    return thenable;
  };
  try {
    // 1. UTF-16 span geometry around astral emoji (2 UTF-16 code units).
    var p1 = U.completionSpanAtCursor("x😀 @ab", "x😀 @ab".length);
    if (p1.trigger !== "at" || p1.replace_from !== "x😀 ".length || p1.replace_to !== "x😀 @ab".length) {
      return T.fail("emoji prefix at span wrong: " + JSON.stringify(p1));
    }
    var p1b = U.completionSpanAtCursor("x😀@ab", 6);
    if (p1b.trigger !== "none") return T.fail("@ embedded in non-delimited token (emoji directly before @) must be trigger none");
    var p2 = U.completionSpanAtCursor("😀/he", 4);
    if (p2.trigger !== "none") {
      return T.fail("slash after emoji must NOT trigger slash command (slash must be char 0): " + JSON.stringify(p2));
    }
    var p3 = U.completionSpanAtCursor("/😀he", 5);
    if (p3.trigger !== "slash" || p3.replace_from !== 0 || p3.replace_to !== 5) {
      return T.fail("slash at start with emoji inside must span UTF-16 0..5: " + JSON.stringify(p3));
    }

    // 2. End-to-end UTF-16 accept splice around emoji.
    input.value = "x😀 @ab";
    input.focus();
    var caretPos = input.value.length;
    input.setSelectionRange(caretPos, caretPos);
    U.sendCompletionRequest(false);
    if (window.__pend.length !== 1) return T.fail("expected 1 completion HTTP request");
    var req0 = window.__pend[0];
    if (req0.body.cursor_utf16 !== caretPos || req0.body.text !== "x😀 @ab") return T.fail("completion request cursor_utf16/text mismatch");
    req0.deliver({
      client_seq: req0.body.client_seq, generation: req0.body.generation, trigger: "at",
      replace_from: "x😀 ".length, replace_to: caretPos,
      items: [ { label: "src/main.go", value: "src/main.go" }, { label: "src/lib.go", value: "src/lib.go" } ]
    });
    if (G.getState().completionOpen !== true) return T.fail("valid completion response must open popup");
    var popup = window.document.getElementById("gchat-complete-popup");
    if (!popup || popup.textContent.indexOf("src/main.go") === -1) return T.fail("popup DOM must list returned item label");

    U.acceptCompletionItem({ label: "src/main.go", value: "src/main.go" });
    if (input.value !== "x😀 src/main.go") return T.fail("UTF-16 splice result wrong: " + JSON.stringify(input.value));
    if (input.value.indexOf("\uD83D\uDE00") !== 1) return T.fail("emoji surrogate pair must remain intact at UTF-16 index 1");
    if (input.selectionStart !== input.value.length || input.selectionEnd !== input.value.length) {
      return T.fail("caret must sit after inserted completion text");
    }
    if (G.getState().completionOpen !== false || input.getAttribute("aria-expanded") !== "false") {
      return T.fail("popup must close after accepting item");
    }

    // 3. Out-of-order responses: older seq dropped, newest seq accepted.
    input.value = "/he";
    input.focus();
    input.setSelectionRange(input.value.length, input.value.length);
    U.sendCompletionRequest(false); // req A
    input.value = "/hel";
    input.setSelectionRange(input.value.length, input.value.length);
    U.sendCompletionRequest(false); // req B (newest)
    if (window.__pend.length !== 3) return T.fail("expected 3 total requests by now");

    var reqA = window.__pend[1], reqB = window.__pend[2];
    if (reqA.body.client_seq >= reqB.body.client_seq) return T.fail("client_seq must increase monotonically");

    // Deliver stale A after B was sent: must drop.
    reqA.deliver({
      client_seq: reqA.body.client_seq, generation: reqA.body.generation, trigger: "slash",
      replace_from: 0, replace_to: 3, items: [ { label: "STALE_CMD", value: "/stale" } ]
    });
    if (G.getState().completionOpen !== false) return T.fail("older client_seq response must be dropped");

    // Deliver matching B: must accept.
    reqB.deliver({
      client_seq: reqB.body.client_seq, generation: reqB.body.generation, trigger: "slash",
      replace_from: 0, replace_to: 4, items: [ { label: "/help", value: "/help" } ]
    });
    if (G.getState().completionOpen !== true) return T.fail("matching latest seq response must open popup");
    var itemsNow = G.getState().completionItems;
    if (itemsNow.length !== 1 || itemsNow[0].value !== "/help") return T.fail("popup items must come from matching response");
    U.closeCompletion();
    if (G.getState().completionOpen !== false) return T.fail("closeCompletion must close popup");

    // Wrong client_seq (mismatch) dropped.
    U.sendCompletionRequest(false); // req C index 3
    var reqC = window.__pend[3];
    reqC.deliver({
      client_seq: reqC.body.client_seq + 999, generation: reqC.body.generation, trigger: "slash",
      replace_from: 0, replace_to: input.selectionStart, items: [ { label: "WRONGSEQ", value: "/wrong" } ]
    });
    if (G.getState().completionOpen !== false) return T.fail("mismatched client_seq must be dropped");

    // 4. Stale generation dropped (completion.invalidate bumps generation).
    U.sendCompletionRequest(false); // req D index 4
    var reqD = window.__pend[4];
    T.batch("completion.invalidate", { reason: "cwd_changed" });
    reqD.deliver({
      client_seq: reqD.body.client_seq, generation: reqD.body.generation, trigger: "slash",
      replace_from: 0, replace_to: input.selectionStart, items: [ { label: "OLDGEN", value: "/oldgen" } ]
    });
    if (G.getState().completionOpen !== false) return T.fail("stale generation response must be dropped");

    // 5. Caret moved away from data.replace_to drops response.
    input.value = "/cmd";
    input.focus();
    input.setSelectionRange(4, 4);
    U.sendCompletionRequest(false); // req E index 5
    var reqE = window.__pend[5];
    input.setSelectionRange(1, 1); // move caret away
    reqE.deliver({
      client_seq: reqE.body.client_seq, generation: reqE.body.generation, trigger: "slash",
      replace_from: 0, replace_to: 4, items: [ { label: "/cmdone", value: "/cmdone" } ]
    });
    if (G.getState().completionOpen !== false) return T.fail("response must be dropped when caret moved away from replace_to");

    // Non-collapsed selection drops response too.
    input.setSelectionRange(0, 3);
    U.sendCompletionRequest(false); // req F index 6
    var reqF = window.__pend[6];
    reqF.deliver({
      client_seq: reqF.body.client_seq, generation: reqF.body.generation, trigger: "slash",
      replace_from: 0, replace_to: 0, items: [ { label: "/seldrop", value: "/seldrop" } ]
    });
    if (G.getState().completionOpen !== false) return T.fail("non-collapsed selection must cause response drop");

    // 6. Blurred input drops response.
    input.value = "/bl";
    input.focus();
    input.setSelectionRange(3, 3);
    U.sendCompletionRequest(false); // req G index 7
    var reqG = window.__pend[7];
    input.blur();
    reqG.deliver({
      client_seq: reqG.body.client_seq, generation: reqG.body.generation, trigger: "slash",
      replace_from: 0, replace_to: 3, items: [ { label: "/blurdrop", value: "/blurdrop" } ]
    });
    if (G.getState().completionOpen !== false) return T.fail("blurred composer must drop completion response");

    // 7. Token hygiene on all /chat/complete calls.
    var calls = window.__httpCalls;
    for (var ci = 0; ci < calls.length; ci++) {
      var c = calls[ci];
      if (String(c.url).indexOf("/chat/complete") === -1) continue;
      if (String(c.method).toUpperCase() !== "POST") return T.fail("completion request must be POST");
      var hk = Object.keys(c.headers || {});
      for (var hi = 0; hi < hk.length; hi++) {
        if (hk[hi].toLowerCase() === "x-goa-client-token") return T.fail("X-Goa-Client-Token forbidden on /chat/complete");
      }
    }
    return T.ok();
  } finally {
    window.__httpHandler = null;
  }
`)
}

// chatBootCustom runs boot({autoConnect:false}) and delivers a driver/viewer hello_ack + snapshot.
func chatBootCustom(h *chatClientHarness, role string, helloRO bool, bootExtra map[string]any, snapExtra map[string]any) {
	h.t.Helper()
	chatEnsureTestJS(h)
	bootOpts := map[string]any{"autoConnect": false}
	for k, v := range bootExtra {
		bootOpts[k] = v
	}
	h.run("window.GoaChat.boot(" + chatMarshalJSON(h.t, bootOpts) + ");")
	sid := h.str("window.GoaChat.getState().sessionId")
	ha := chatHelloAckEnv(sid, "ep_ro", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", role, helloRO, false, 0)
	chatRecv(h, ha)
	extra := map[string]any{
		"status":               map[string]any{},
		"theme":                map[string]any{"mode": "dark", "vars": map[string]any{}},
		"available_models":     []any{},
		"thinking_levels":      []any{},
		"steer_targets":        []any{},
		"pending_interactions": []any{},
	}
	for k, v := range snapExtra {
		extra[k] = v
	}
	chatRecv(h, chatSnapshotEnv(sid, "ep_ro", 0, []any{}, extra))
}

func chatAssertReadOnlyLockdown(t *testing.T, h *chatClientHarness, wantReason string) {
	t.Helper()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, M = G.modal, T = window.__t;
  U.render(T.ctx());
  var st = G.getState();
  if (!U.effectiveReadOnly(st)) return T.fail("session must be effectively read-only");
  var reason = U.readOnlyReason(st);
  if (reason !== `+chatMarshalJSON(t, wantReason)+`) {
    return T.fail("readOnlyReason mismatch: got " + JSON.stringify(reason) + " want " + JSON.stringify(`+chatMarshalJSON(t, wantReason)+`));
  }

  var doc = window.document;
  var input = doc.getElementById("gchat-input");
  if (!input || input.readOnly !== true || !input.hasAttribute("readonly")) {
    return T.fail("composer textarea must be readOnly property and attribute");
  }
  if (input.getAttribute("placeholder") !== "Read-only session") return T.fail("readOnly placeholder must be Read-only session");
  var ids = ["gchat-send", "gchat-attach-btn", "gchat-at-btn", "gchat-busy-mode", "gchat-model-select", "gchat-thinking-select", "gchat-mode-select", "gchat-autonomy-select"];
  for (var i = 0; i < ids.length; i++) {
    var el = doc.getElementById(ids[i]);
    if (!el) return T.fail("missing expected control #" + ids[i]);
    if (el.disabled !== true) return T.fail("mutating control #" + ids[i] + " must be disabled in read-only mode");
  }

  // Submit attempts are refused without mutating outbox or clearing input.
  input.value = "should not send";
  var outboxSizeBefore = G.getState().outbox.size;
  var sub = U.submitComposer();
  if (sub !== null && sub !== undefined) return T.fail("submitComposer must return null in read-only");
  if (G._controller.sendAction("prompt.submit", { text: "direct bypass attempt" }, null) !== null) {
    return T.fail("sendAction prompt.submit must return null in read-only");
  }
  if (G._controller.sendAction("steering.remove", { index: 0 }, null) !== null) {
    return T.fail("sendAction steering.remove must return null in read-only");
  }
  if (G.getState().outbox.size !== outboxSizeBefore) return T.fail("mutating actions in read-only must not enqueue to outbox");
  if (input.value !== "should not send") return T.fail("read-only submit refusal must not clear composer text");

  // Broker prompt in read-only: controls locked, close X enabled, banner shown, respond refused.
  T.batch("interaction.requested", {
    interaction: { request_id: "p_ro_" + String(st.lastSeq), version: 1, kind: "prompt", scope: "session", title: "RO Prompt", allow_cancel: true }
  });
  var rec = M.topOpenRecord();
  if (!rec || !rec.isBroker) return T.fail("broker prompt must still open in view mode in read-only");
  if (rec.dlg.textContent.indexOf("Cannot answer in read-only mode") === -1) {
    return T.fail("read-only broker dialog must display Cannot answer in read-only mode banner");
  }
  if (rec.fieldEl.disabled !== true || rec.submitBtn.disabled !== true) {
    return T.fail("read-only broker dialog inputs and submit must be disabled");
  }
  if (!rec.closeXBtn || rec.closeXBtn.disabled !== false) {
    return T.fail("read-only broker Close X button must stay enabled for local dismissal");
  }
  var irBefore = T.actionsOf("interaction.respond").length;
  var rAid = M.respondToInteraction(T.ctx(), rec.requestId, { action: "submit_text", text: "nope" });
  if (rAid !== null && rAid !== undefined) return T.fail("respondToInteraction in read-only must refuse");
  if (T.actionsOf("interaction.respond").length !== irBefore) return T.fail("read-only respond must not send interaction.respond");

  // Close via X (local close into dock), then reopen via dock View button to inspect again.
  rec.closeXBtn.click();
  if (M.openDialogCount() !== 0) return T.fail("closing read-only broker dialog via X must close dialog locally");
  if (T.actionsOf("interaction.respond").length !== irBefore) return T.fail("read-only local dismiss must not send cancel to server");

  var dock = doc.getElementById("gchat-interactions-dock");
  var viewBtn = null;
  var cards = dock.querySelectorAll(".gchat-dock-card");
  for (var ci = 0; ci < cards.length; ci++) {
    if (cards[ci].getAttribute("data-request-id") === rec.requestId) {
      var bs = cards[ci].querySelectorAll("button");
      for (var bi = 0; bi < bs.length; bi++) if (bs[bi].textContent === "View") viewBtn = bs[bi];
    }
  }
  if (!viewBtn) return T.fail("read-only dismissed prompt must remain in dock with View button");
  viewBtn.click();
  var rec2 = M.topOpenRecord();
  if (!rec2 || rec2.requestId !== rec.requestId) return T.fail("clicking View in dock must reopen prompt dialog in read-only");
  if (rec2.fieldEl.disabled !== true) return T.fail("reopened read-only prompt must still have disabled input");

  // Cleanup open modal via local X close so local modals can be tested.
  rec2.closeXBtn.click();
  if (M.openDialogCount() !== 0) return T.fail("modal must close cleanly");

  // Shortcuts local modal via '?' outside editable works in read-only and never enters dismissedModals.
  var dmBefore = G.getState().dismissedModals.length;
  T.key(doc.body, "?");
  var scRec = M.topOpenRecord();
  if (!scRec || !scRec.isLocal) return T.fail("? must open local shortcuts modal in read-only");
  T.key(doc, "Escape");
  if (M.openDialogCount() !== 0) return T.fail("Escape must close local shortcuts modal in read-only");
  if (G.getState().dismissedModals.length !== dmBefore || G.getState().dismissedModals.length !== 0) {
    return T.fail("local shortcuts modal must never be recorded in dismissedModals");
  }

  // Read-only load-older-history still allowed (enabled button, HTTP fetch without client token).
  G.getState().oldestCursor = "cur_ro_1";
  U.render(T.ctx());
  var olderBtn = doc.getElementById("gchat-load-older");
  if (olderBtn && (olderBtn.hidden === true || olderBtn.disabled === true)) {
    return T.fail("Load older button must remain enabled in read-only when oldestCursor exists");
  }
  window.__httpCalls.length = 0;
  window.__queueHTTP({ ok: true, status: 200, data: { items: [], oldest_cursor: "", has_more: false, epoch: G.getState().epoch } });
  U.loadOlderHistory();
  if (window.__httpCalls.length !== 1) return T.fail("read-only loadOlderHistory must issue /chat/history request");
  var hc = window.__httpCalls[0];
  if (String(hc.url).indexOf("/chat/history") === -1) return T.fail("history URL wrong: " + hc.url);
  var hkeys = Object.keys(hc.headers || {});
  for (var hk = 0; hk < hkeys.length; hk++) {
    if (hkeys[hk].toLowerCase() === "x-goa-client-token") return T.fail("history request must not send client token header");
  }
  return T.ok();
`)
}

func TestReadOnlyDisablesAllMutatingUI(t *testing.T) {
	t.Run("ServerReadOnly", func(t *testing.T) {
		t.Parallel()
		h := newChatHarness(t)
		chatBootCustom(h, "driver", true, map[string]any{"serverReadOnly": true}, map[string]any{
			"status": map[string]any{"read_only": true, "read_only_reason": "maintenance window"},
		})
		chatAssertReadOnlyLockdown(t, h, "Server is read-only: maintenance window")

		// Server read-only flag stays authoritative even if status.read_only flips false.
		chatSendCtrlOp(h, "status.changed", map[string]any{"read_only": false, "read_only_reason": ""})
		chatAssertReadOnlyLockdown(t, h, "Server is read-only")
	})

	t.Run("ViewerRole", func(t *testing.T) {
		t.Parallel()
		h := newChatHarness(t)
		chatBootCustom(h, "viewer", true, nil, nil)
		chatAssertReadOnlyLockdown(t, h, "Viewer mode — a driver tab is controlling this session")
	})

	t.Run("ConnectionLatchFromChatCtrl", func(t *testing.T) {
		t.Parallel()
		h := newChatHarness(t)
		h.bootDriver()
		if !h.boolVal("!window.GoaChat.ui.effectiveReadOnly() && !window.GoaChat.getState().connReadOnly") {
			t.Fatal("bootDriver should start read-write driver with connReadOnly=false")
		}

		// chat.events status.changed read_only:true affects status only, NOT connReadOnly latch.
		chatEnsureTestJS(h)
		h.run(`window.__t.batch("status.changed", { read_only: true });`)
		if !h.boolVal(`window.GoaChat.getState().connReadOnly === false && window.GoaChat.ui.effectiveReadOnly()`) {
			t.Fatal("chat.events status.changed read_only:true must set status.read_only without latching connReadOnly")
		}
		h.run(`window.__t.batch("status.changed", { read_only: false });`)
		if !h.boolVal(`window.GoaChat.ui.effectiveReadOnly() === false`) {
			t.Fatal("chat.events status.changed read_only:false must clear non-latched status.read_only")
		}

		// chat.ctrl status.changed latches connReadOnly monotonically.
		chatSendCtrlOp(h, "status.changed", map[string]any{"read_only": true})
		if !h.boolVal(`window.GoaChat.getState().connReadOnly === true`) {
			t.Fatal("chat.ctrl status.changed read_only:true must latch connReadOnly=true")
		}
		chatSendCtrlOp(h, "status.changed", map[string]any{"read_only": false})
		if !h.boolVal(`window.GoaChat.getState().connReadOnly === true && window.GoaChat.getState().status.read_only === false`) {
			t.Fatal("connReadOnly must remain true after chat.ctrl read_only:false")
		}
		chatAssertReadOnlyLockdown(t, h, "This connection is read-only")
	})
}

func TestFilePreviewAndHistoryClientMerge(t *testing.T) {
	t.Parallel()

	t.Run("FilePreview", func(t *testing.T) {
		t.Parallel()
		h := newChatHarness(t)
		h.bootDriver()
		chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t;
  var doc = window.document;
  var body = doc.getElementById("gchat-drawer-body");
  var srcText = "line 1\n<script>window.__pwned=1</script>\nconst x = 1;";

  window.__httpCalls.length = 0;
  window.__queueHTTP({ ok: true, status: 200, data: {
    path: "internal/a.go", content: srcText, start_line: 3, end_line: 5, total_lines: 42, truncated: false
  } });
  U.openFilePreview("internal/a.go", 3);
  var drawer = doc.getElementById("gchat-drawer");
  if (!drawer || drawer.hidden !== false) return T.fail("file preview drawer must be open and visible");
  if (drawer.getAttribute("aria-label") !== "File preview") return T.fail("drawer aria-label must be File preview");
  if (doc.getElementById("gchat-drawer-title").textContent !== "File preview · internal/a.go") {
    return T.fail("drawer title wrong: " + doc.getElementById("gchat-drawer-title").textContent);
  }
  var range = drawer.querySelector(".gchat-drawer-range");
  if (!range || range.textContent !== "internal/a.go:3-5 / 42 lines") {
    return T.fail("drawer range label wrong: " + (range && range.textContent));
  }
  var code = drawer.querySelector("pre code");
  if (!code || code.textContent !== srcText) return T.fail("preview code textContent must equal exact file content verbatim");
  if (drawer.querySelectorAll("script").length !== 0) return T.fail("file content must never be parsed as script elements");
  if (window.__pwned !== undefined) return T.fail("file content script marker must never execute");

  if (window.__httpCalls.length !== 1) return T.fail("expected 1 file-preview HTTP call");
  var fc = window.__httpCalls[0];
  if (String(fc.method).toUpperCase() !== "GET") return T.fail("file-preview must use GET");
  if (String(fc.url).indexOf("/chat/file-preview?path=internal%2Fa.go&line=3") === -1) {
    return T.fail("file-preview URL encoding wrong: " + fc.url);
  }
  var keys = Object.keys(fc.headers || {});
  for (var k = 0; k < keys.length; k++) if (keys[k].toLowerCase() === "x-goa-client-token") return T.fail("file-preview must not send client token");

  // Error mapping never leaks target path or raw server message into drawer.
  var cases = [
    { status: 403, data: { error: { code: "path_outside_workspace", message: "denied /private/secret/path" } }, want: "File preview unavailable outside workspace", forbid: "/private/secret/path" },
    { status: 415, data: { error: { code: "binary_file", message: "binary bytes \\x00 at /tmp/secret.bin" } }, want: "Binary or non-UTF-8 file cannot be previewed", forbid: "secret.bin" },
    { status: 404, data: { error: { code: "not_found", message: "no such file /tmp/missing_secret" } }, want: "File not found", forbid: "missing_secret" }
  ];
  for (var ci = 0; ci < cases.length; ci++) {
    window.__queueHTTP({ ok: false, status: cases[ci].status, data: cases[ci].data });
    U.openFilePreview("../outside.go", 1);
    var txt = body.textContent;
    if (txt.indexOf(cases[ci].want) === -1) return T.fail("expected static error message '" + cases[ci].want + "', got: " + txt);
    if (txt.indexOf(cases[ci].forbid) !== -1) return T.fail("security error message must not leak server path: " + txt);
  }

  // Drawer closed before response arrives -> late response ignored.
  window.__httpCalls.length = 0;
  var pending = [];
  window.__httpHandler = function (u, o) {
    var cb = null;
    var t = { then: function (a) { cb = a; } };
    pending.push(function (data) { cb({ ok: true, status: 200, data: data }); });
    return t;
  };
  try {
    U.openFilePreview("late.go", 1);
    if (body.textContent.indexOf("Loading") === -1) return T.fail("preview must show loading state while in flight");
    U.closeDrawer();
    if (drawer.hidden !== true) return T.fail("closeDrawer must hide drawer");
    pending[0]({ path: "late.go", content: "SHOULD_NOT_APPEAR_LATE", start_line: 1, end_line: 1, total_lines: 1 });
    if (body.textContent.indexOf("SHOULD_NOT_APPEAR_LATE") !== -1) return T.fail("closed drawer must ignore late preview response");

    // Session change before response arrives -> dropped.
    drawer.hidden = false;
    U.openFilePreview("session.go", 1);
    var st = G.getState();
    st.sessionId = "sess_OTHER_SESSION";
    pending[1]({ path: "session.go", content: "SHOULD_NOT_APPEAR_SESSION", start_line: 1, end_line: 1, total_lines: 1 });
    if (body.textContent.indexOf("SHOULD_NOT_APPEAR_SESSION") !== -1) return T.fail("session change must drop stale file preview response");
    return T.ok();
  } finally {
    window.__httpHandler = null;
  }
`)
	})

	t.Run("HistoryPrependMergeAndKeyedStream", func(t *testing.T) {
		t.Parallel()
		h := newChatHarness(t)
		h.bootDriver()

		// Load snapshot with items 20,21,22 and oldest_cursor cur20.
		sid := h.str("window.GoaChat.getState().sessionId")
		snap := chatSnapshotEnv("sess_live_1", "epoch_1", 0, []any{
			map[string]any{"id": "20", "kind": "user", "markdown": "m20"},
			map[string]any{"id": "21", "kind": "user", "markdown": "m21"},
			map[string]any{"id": "22", "kind": "assistant", "markdown": "m22"},
		}, map[string]any{"oldest_cursor": "cur20", "theme": map[string]any{"mode": "dark", "vars": map[string]any{}}})
		_ = sid
		chatRecv(h, snap)

		chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t;
  var doc = window.document;
  var ol = doc.getElementById("gchat-stream");
  var scroller = doc.getElementById("gchat-scroll");
  U.render(T.ctx());

  var lis = ol.children;
  if (lis.length !== 3) return T.fail("expected 3 stream <li> items, got " + lis.length);
  var li20Before = null, li22Before = null;
  for (var i = 0; i < lis.length; i++) {
    lis[i].__setHeight(200);
    if (lis[i].getAttribute("data-item-id") === "20") li20Before = lis[i];
    if (lis[i].getAttribute("data-item-id") === "22") li22Before = lis[i];
  }
  if (!li20Before || !li22Before) return T.fail("stream <li> elements must carry data-item-id attributes");

  // Keyed DOM node reuse on unrelated message update.
  T.batch("message.upsert", { item: { id: "21", kind: "user", markdown: "m21 updated body" } });
  lis = ol.children;
  var found20 = null, found22 = null;
  for (var j = 0; j < lis.length; j++) {
    if (lis[j].getAttribute("data-item-id") === "20") found20 = lis[j];
    if (lis[j].getAttribute("data-item-id") === "22") found22 = lis[j];
    if (!lis[j]._fixedH) lis[j].__setHeight(200);
  }
  if (found20 !== li20Before || found22 !== li22Before) {
    return T.fail("keyed stream reconcile must reuse existing <li> DOM nodes by data-item-id");
  }
  if (lis.length !== 3) return T.fail("stream count must remain 3 after update");

  // History prepend via real HTTP /chat/history flow.
  scroller.clientHeight = 300;
  scroller._minH = 0;
  // Re-apply fixed height to current li nodes after any render.
  for (var k = 0; k < ol.children.length; k++) ol.children[k].__setHeight(200);
  U.setStickToBottom(false);
  scroller.scrollTop = 50;

  var st = G.getState();
  var lastSeqBefore = st.lastSeq;
  st.gapBuf.set(777, { seq: 777, epoch: st.epoch, ops: [] });
  var gapSizeBefore = st.gapBuf.size;
  var snapLoadedBefore = st.snapshotLoaded;
  if (lastSeqBefore !== 1) return T.fail("expected lastSeq 1 after seq 1 message.upsert batch, got " + lastSeqBefore);

  var li20AfterSync = found20;
  var relBefore = li20AfterSync.offsetTop - scroller.scrollTop;
  var prevHeight = scroller.scrollHeight;
  var prevTop = scroller.scrollTop;

  window.__httpCalls.length = 0;
  window.__queueHTTP({ ok: true, status: 200, data: {
    items: [
      { id: "10", kind: "user", markdown: "older 10" },
      { id: "20", kind: "user", markdown: "OVERLAP_DUPLICATE_20" },
      { id: "15", kind: "user", markdown: "older 15" }
    ],
    oldest_cursor: "cur10",
    has_more: true,
    epoch: st.epoch
  } });
  U.loadOlderHistory();

  var stAfter = G.getState();
  if (stAfter.lastSeq !== lastSeqBefore) return T.fail("history prepend must not change lastSeq");
  if (stAfter.gapBuf.size !== gapSizeBefore || !stAfter.gapBuf.has(777)) return T.fail("history prepend must not modify gapBuf");
  if (stAfter.snapshotLoaded !== snapLoadedBefore || !stAfter.snapshotLoaded) return T.fail("history prepend must not change snapshotLoaded");
  if (stAfter.oldestCursor !== "cur10") return T.fail("oldestCursor must update to cur10, got " + stAfter.oldestCursor);
  stAfter.gapBuf.delete(777); // cleanup test sentinel

  var order = [];
  for (var m = 0; m < ol.children.length; m++) order.push(ol.children[m].getAttribute("data-item-id"));
  if (order.join(",") !== "10,15,20,21,22") {
    return T.fail("history merge must prepend deduped older items preserving order, got: " + order.join(","));
  }
  // Overlap item 20 must keep its existing item content, not incoming duplicate.
  var it20 = stAfter.itemsByID.get("20");
  if (!it20 || it20.markdown !== "m20") return T.fail("existing item 20 content must be preserved over incoming overlap: " + JSON.stringify(it20));

  if (window.__httpCalls.length !== 1) return T.fail("expected exactly 1 /chat/history HTTP request");
  var hc = window.__httpCalls[0];
  if (String(hc.url).indexOf("/chat/history") === -1) return T.fail("history request URL wrong: " + hc.url);
  var bodyObj = typeof hc.body === "string" ? JSON.parse(hc.body) : hc.body;
  if (!bodyObj || bodyObj.before_cursor !== "cur20" || bodyObj.limit !== 100) {
    return T.fail("history request body wrong: " + JSON.stringify(bodyObj));
  }
  var hkeys = Object.keys(hc.headers || {});
  for (var hk = 0; hk < hkeys.length; hk++) if (hkeys[hk].toLowerCase() === "x-goa-client-token") return T.fail("history request must not send X-Goa-Client-Token");

  var newHeight = scroller.scrollHeight;
  if (!(newHeight > prevHeight)) return T.fail("scrollHeight must grow after prepending older items: prev=" + prevHeight + " new=" + newHeight);
  var expectedTop = prevTop + (newHeight - prevHeight);
  if (Math.abs(scroller.scrollTop - expectedTop) > 1) {
    return T.fail("scroll compensation wrong: scrollTop=" + scroller.scrollTop + " expected prevTop+(newH-prevH)=" + expectedTop);
  }
  var relAfter = order.length ? ol.children[2].offsetTop - scroller.scrollTop : -1;
  if (Math.abs(relAfter - relBefore) > 1) {
    return T.fail("viewport anchor item 20 shifted visually: beforeRel=" + relBefore + " afterRel=" + relAfter);
  }

  // Stale epoch history page ignored (no merge, no corruption).
  window.__queueHTTP({ ok: true, status: 200, data: {
    items: [ { id: "1", kind: "user", markdown: "wrong epoch" } ], oldest_cursor: "bad", has_more: true, epoch: "WRONG_EPOCH"
  } });
  U.loadOlderHistory();
  if (G.getState().itemsByID.has("1")) return T.fail("history page with mismatched epoch must be ignored");
  if (G.getState().oldestCursor !== "cur10") return T.fail("oldestCursor must stay cur10 after rejected stale-epoch page");
  return T.ok();
`)
	})
}

func TestFullToolOutputChunkConcatAndCache(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	snap := chatSnapshotEnv("sess_live_1", "epoch_1", 0, []any{
		map[string]any{
			"id": "tool_item_1", "kind": "tool",
			"tool": map[string]any{"tool_call_id": "call_1", "name": "bash", "status": "ok", "output": "PARTIAL_INLINE"},
		},
	}, map[string]any{"theme": map[string]any{"mode": "dark", "vars": map[string]any{}}})
	chatRecv(h, snap)

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t;
  var doc = window.document;

  window.__httpCalls.length = 0;
  window.__queueHTTP({ ok: true, status: 200, data: { item_id: "tool_item_1", text: "alpha-", next_offset: 6, eof: false, epoch: G.getState().epoch } });
  window.__queueHTTP({ ok: true, status: 200, data: { item_id: "tool_item_1", text: "beta-", next_offset: 11, eof: false, epoch: G.getState().epoch } });
  window.__queueHTTP({ ok: true, status: 200, data: { item_id: "tool_item_1", text: "gamma", next_offset: 16, eof: true, epoch: G.getState().epoch } });

  var doneCalled = 0, doneOK = false, doneText = "";
  U.loadFullToolOutput("tool_item_1", function (ok, txt) { doneCalled++; doneOK = ok; doneText = txt; });

  if (doneCalled !== 1 || !doneOK || doneText !== "alpha-beta-gamma") {
    return T.fail("loadFullToolOutput onDone wrong: called=" + doneCalled + " ok=" + doneOK + " text=" + JSON.stringify(doneText));
  }
  if (window.__httpCalls.length !== 3) return T.fail("expected 3 sequential paged HTTP requests, got " + window.__httpCalls.length);
  for (var i = 0; i < window.__httpCalls.length; i++) {
    var c = window.__httpCalls[i];
    if (String(c.url).indexOf("/chat/items/tool_item_1/output") === -1) return T.fail("unexpected output URL: " + c.url);
    var keys = Object.keys(c.headers || {});
    for (var k = 0; k < keys.length; k++) if (keys[k].toLowerCase() === "x-goa-client-token") return T.fail("output fetch must not send token header");
  }

  // Cached full text appears in rendered tool output <pre><code>.
  var outCode = doc.querySelector(".gchat-tool-output code") || doc.querySelector(".gchat-tool-output");
  if (!outCode || outCode.textContent !== "alpha-beta-gamma") {
    return T.fail("rendered tool output must display concatenated full text, got: " + (outCode && outCode.textContent));
  }

  // Later message.upsert with short inline output must NOT overwrite cached full text.
  T.batch("message.upsert", { item: {
    id: "tool_item_1", kind: "tool",
    tool: { tool_call_id: "call_1", name: "bash", status: "ok", output: "STILL_PARTIAL_INLINE" }
  } });
  outCode = doc.querySelector(".gchat-tool-output code") || doc.querySelector(".gchat-tool-output");
  if (!outCode || outCode.textContent !== "alpha-beta-gamma") {
    return T.fail("cached full tool text must win over later inline upsert, got: " + (outCode && outCode.textContent));
  }

  // 404 marks item expired with friendly message.
  window.__queueHTTP({ ok: false, status: 404, data: { error: { code: "not_found", message: "gone" } } });
  var expiredDone = false, expiredOK = true;
  U.loadFullToolOutput("tool_item_404", function (ok) { expiredDone = true; expiredOK = ok; });
  if (!expiredDone || expiredOK !== false) return T.fail("404 full output must invoke onDone(false)");
  return T.ok();
`)
}

func TestKeyboardRouterPriorityAndShortcuts(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, M = G.modal, U = G.ui, T = window.__t;
  var doc = window.document;
  var input = doc.getElementById("gchat-input");

  // 1. '?' outside editable opens shortcuts; inside editable textarea does not.
  input.blur();
  doc.body.focus ? doc.body.focus() : null;
  T.key(doc.body, "?");
  var rec = M.topOpenRecord();
  if (!rec || !rec.isLocal) return T.fail("? outside editable must open local shortcuts modal");
  // Global shortcuts suppressed while modal open.
  T.key(doc, "k", { altKey: true });
  if (M.topOpenRecord() !== rec) return T.fail("Alt+K while modal open must not open another modal");
  T.key(doc, "Escape");
  if (M.openDialogCount() !== 0) return T.fail("Escape must close shortcuts modal");

  input.focus();
  T.key(input, "?");
  if (M.topOpenRecord() !== null) return T.fail("? inside textarea must NOT open shortcuts modal");

  // 2. Alt+K outside editable opens command palette (local).
  input.blur();
  T.key(doc.body, "k", { altKey: true, code: "KeyK" });
  var pal = M.topOpenRecord();
  if (!pal || !pal.isLocal) return T.fail("Alt+K outside editable must open command palette");
  T.key(doc, "Escape");

  // 3. File preview drawer Escape priority over turn.cancel when busy and focused.
  T.batch("turn.started", { turn_id: "t_kb" });
  input.value = "draft text";
  U.openFilePreview("a.go", 1);
  var drawer = doc.getElementById("gchat-drawer");
  if (drawer.hidden !== false) return T.fail("drawer must be open before Escape test");
  input.focus();
  var tcBefore = T.actionsOf("turn.cancel").length;
  var esc = T.key(input, "Escape");
  if (esc.defaultPrevented !== true) return T.fail("Escape closing drawer must preventDefault");
  if (drawer.hidden !== true) return T.fail("Escape must close file preview drawer");
  if (T.actionsOf("turn.cancel").length !== tcBefore) return T.fail("Escape closing drawer must NEVER send turn.cancel");

  // 4. Next Escape with input focused & busy sends turn.cancel exactly once (dedup stoppingLocal on second Esc).
  var esc2 = T.key(input, "Escape");
  if (esc2.defaultPrevented !== true) return T.fail("busy composer Escape must preventDefault");
  var cancels = T.actionsOf("turn.cancel");
  if (cancels.length !== tcBefore + 1) return T.fail("focused busy composer Escape must send 1 turn.cancel");
  if (cancels[cancels.length - 1].bodyData.body.reason !== "user_stop") return T.fail("turn.cancel reason must be user_stop");

  // 5. Escape when input NOT focused must NOT cancel turn.
  input.blur();
  T.key(doc.body, "Escape");
  if (T.actionsOf("turn.cancel").length !== tcBefore + 1) {
    return T.fail("Escape outside composer must not send turn.cancel");
  }

  // 6. IME composition key events ignored.
  var imeEsc = T.key(doc.body, "Escape", { isComposing: true, keyCode: 229 });
  if (imeEsc.defaultPrevented === true) return T.fail("IME composing key events must be ignored by router");

  // 7. Browser-owned chords untouched.
  var cr = T.key(doc.body, "r", { ctrlKey: true, code: "KeyR" });
  if (cr.defaultPrevented === true) return T.fail("Ctrl+R must never be preventDefault by client");

  T.batch("turn.finished", { turn_id: "t_kb", status: "ok" });
  return T.ok();
`)
}
