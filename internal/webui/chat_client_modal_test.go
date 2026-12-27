// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

// chatEnsureTestJS installs tiny idempotent window.__t helpers used by the modal
// and UI test suites to drive real controller envelopes and inspect state.
func chatEnsureTestJS(h *chatClientHarness) {
	h.t.Helper()
	h.run(`
if (!window.__t) {
  window.__t = {
    ctx: function () { return window.GoaChat._controller.ctx || window.GoaChat._controller; },
    batch: function (opName, data, extraOp) {
      var st = window.GoaChat.getState();
      var op = { op: opName, data: data || {} };
      if (extraOp) {
        for (var k in extraOp) if (Object.prototype.hasOwnProperty.call(extraOp, k)) op[k] = extraOp[k];
      }
      window.GoaChat.receiveEnvelope({
        v: 1, t: "chat.events", epoch: st.epoch, seq: st.lastSeq + 1, ops: [op]
      });
    },
    ack: function (id, data) {
      window.GoaChat.receiveEnvelope({ v: 1, t: "chat.ack", id: id, data: data });
    },
    outboxList: function () {
      var out = [];
      window.GoaChat.getState().outbox.forEach(function (v) { out.push(v); });
      return out;
    },
    actionsOf: function (kind) {
      return window.__t.outboxList().filter(function (e) { return e.kind === kind; });
    },
    outboxHasID: function (id) {
      return window.GoaChat.getState().outbox.has(id);
    },
    ok: function () { return { ok: true }; },
    fail: function (m) { return { ok: false, msg: String(m) }; },
    key: function (target, key, opts) {
      var o = { key: key, bubbles: true, cancelable: true };
      if (opts) { for (var k in opts) if (Object.prototype.hasOwnProperty.call(opts, k)) o[k] = opts[k]; }
      var ev = new window.KeyboardEvent("keydown", o);
      (target || window.document).dispatchEvent(ev);
      return ev;
    }
  };
}
`)
}

func chatExpectModalJS(t *testing.T, h *chatClientHarness, body string) {
	t.Helper()
	chatEnsureTestJS(h)
	var out struct {
		OK  bool   `json:"ok"`
		Msg string `json:"msg"`
	}
	expr := `(function () {
  try {
    var r = (function () {` + body + `
    })();
    if (!r || typeof r !== "object") return { ok: false, msg: "test block returned non-object" };
    return r;
  } catch (e) {
    return { ok: false, msg: "exception: " + (e && e.stack ? e.stack : String(e)) };
  }
})()`
	h.jsonInto(expr, &out)
	if !out.OK {
		t.Fatalf("modal assertion failed: %s", out.Msg)
	}
}

func TestProgrammaticCloseGuardBothWeakSetAndFallback(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		forceFallback bool
		wantMode      string
	}{
		{"WeakSet", false, "weakset"},
		{"FallbackArray", true, "array"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newChatHarness(t)
			h.bootDriver()
			chatExpectModalJS(t, h, `
  var M = window.GoaChat.modal;
  var T = window.__t;
  var guard = M.setProgrammaticGuardForTest(`+chatBoolLiteral(tc.forceFallback)+`);
  if (guard.mode !== "`+tc.wantMode+`") return T.fail("guard mode = " + guard.mode);
  if (M.programmaticClose !== guard) return T.fail("M.programmaticClose must point at active guard");

  // Standalone guard semantics and bounded array cap.
  var g = M.createProgrammaticCloseGuard(`+chatBoolLiteral(tc.forceFallback)+`);
  var objs = [];
  for (var i = 0; i < 80; i++) { objs.push({ n: i }); g.add(objs[i]); }
  if (g.has(objs[79]) !== true) return T.fail("guard must contain last added element");
  if (g.mode === "array") {
    if (g.size() > 64) return T.fail("fallback array unbounded: size=" + g.size());
    if (g.size() !== 64) return T.fail("fallback array should hold cap 64, got " + g.size());
    if (g.has(objs[0]) !== false) return T.fail("fallback array should evict oldest entry beyond cap");
  }
  g.add(objs[79]);
  if (g.mode === "array" && g.size() !== 64) return T.fail("re-adding existing element must not grow array size");
  g.delete(objs[79]);
  if (g.has(objs[79]) !== false) return T.fail("delete must remove element synchronously");

  // Programmatic close of a view-only ui.modal dialog (sync close path).
  T.batch("ui.modal", { modal: { modal_id: "0123456789abcdef", title: "GuardViewOne", content: "body one", format: "plain" } });
  var rec = M.topOpenRecord();
  if (!rec || !rec.isViewModal) return T.fail("expected open view-only modal");
  var dlg = rec.dlg;
  if (!window.document.getElementById("gchat-modal-root").contains(dlg)) return T.fail("dialog must be in #gchat-modal-root");
  if (dlg.open !== true) return T.fail("dialog must be open");

  var dismissBefore = window.GoaChat.getState().dismissedModals.slice();
  var interactionsBefore = T.actionsOf("interaction.respond").length;
  M.closeDialogProgrammatic(dlg);
  if (dlg.open !== false) return T.fail("dlg.open must be false after closeDialogProgrammatic");
  if (M.isProgrammaticClose(dlg) !== false) return T.fail("guard must be cleared synchronously on sync close");
  if (M._openRecords.indexOf(rec) !== -1) return T.fail("closed record must be removed from _openRecords synchronously");
  if (dlg.parentNode !== null) return T.fail("closed dialog must be detached from DOM");
  if (M.openDialogCount() !== 0) return T.fail("openDialogCount must be 0 after close");
  if (JSON.stringify(window.GoaChat.getState().dismissedModals) !== JSON.stringify(dismissBefore)) {
    return T.fail("programmatic close must not add to dismissedModals");
  }
  if (T.actionsOf("interaction.respond").length !== interactionsBefore) {
    return T.fail("programmatic close must not send interaction.respond");
  }

  // Deferred close path: guard stays set across timers/microtasks until close event.
  window.__deferDialogClose = true;
  try {
    T.batch("ui.modal", { modal: { modal_id: "0123456789abcdee", title: "GuardViewTwo", content: "body two", format: "plain" } });
    var rec2 = M.topOpenRecord();
    if (!rec2) return T.fail("expected second view modal open");
    var dlg2 = rec2.dlg;
    M.closeDialogProgrammatic(dlg2);
    if (dlg2.open !== false) return T.fail("deferred close must still set dlg.open=false synchronously");
    if (M.isProgrammaticClose(dlg2) !== true) return T.fail("guard must remain set while close event is deferred");
    window.__advance(10000);
    if (M.isProgrammaticClose(dlg2) !== true) return T.fail("guard must NOT be cleared by timer after deferred close");
    if (M._openRecords.indexOf(rec2) < 0) return T.fail("record should still await close event before cleanup");

    window.__closeGuardObserved = [];
    dlg2.addEventListener("close", function () {
      window.__closeGuardObserved.push(M.isProgrammaticClose(dlg2));
    });
    var dispatchRet = dlg2.dispatchEvent(new StubEvent("close", { bubbles: false }));
    if (dispatchRet !== true && dispatchRet !== false) { /* boolean */ }
    if (window.__closeGuardObserved.length !== 1) return T.fail("external close listener must run once");
    if (window.__closeGuardObserved[0] !== false) {
      return T.fail("guard must be deleted synchronously inside modal close listener before later close listeners");
    }
    if (M.isProgrammaticClose(dlg2) !== false) return T.fail("guard must be false after close event");
    if (rec2.lastCloseWasProgrammatic !== true) return T.fail("rec.lastCloseWasProgrammatic must be true");
    if (M._openRecords.indexOf(rec2) !== -1) return T.fail("record removed after close event");
  } finally {
    window.__deferDialogClose = false;
  }

  // User-initiated cancel (Esc / cancel event) is NOT guard-blocked on broker prompt.
  T.batch("interaction.requested", {
    interaction: { request_id: "p_can_1", version: 1, kind: "prompt", scope: "session", title: "Cancelable prompt", allow_cancel: true, sensitive: false }
  });
  var bRec = M.topOpenRecord();
  if (!bRec || bRec.requestId !== "p_can_1") return T.fail("expected broker prompt dialog open, got " + (bRec && bRec.requestId));
  var bDlg = bRec.dlg;
  var irBefore = T.actionsOf("interaction.respond").length;
  var notPrevented = window.__fireCancel(bDlg);
  if (notPrevented !== false) return T.fail("__fireCancel should have defaultPrevented=true (returned false)");
  var cancels = T.actionsOf("interaction.respond");
  if (cancels.length !== irBefore + 1) return T.fail("cancel event must send exactly 1 interaction.respond");
  var body = cancels[cancels.length - 1].bodyData.body;
  if (body.action !== "cancel" || body.request_id !== "p_can_1") {
    return T.fail("cancel action body wrong: " + JSON.stringify(body));
  }
  if (!bRec.pendingAction) return T.fail("broker rec must be pending-locked after cancel request");
  // Double cancel while first is pending must not send another.
  var notPrevented2 = window.__fireCancel(bDlg);
  if (notPrevented2 !== false) return T.fail("second __fireCancel must also preventDefault");
  if (T.actionsOf("interaction.respond").length !== irBefore + 1) {
    return T.fail("second cancel while pending must be suppressed (cancelRequested guard)");
  }
  return T.ok();
`)
		})
	}

	t.Run("AllowCancelFalseBlocksEscape", func(t *testing.T) {
		h := newChatHarness(t)
		h.bootDriver()
		chatExpectModalJS(t, h, `
  var M = window.GoaChat.modal;
  var T = window.__t;
  T.batch("interaction.requested", {
    interaction: { request_id: "p_nocan", version: 1, kind: "prompt", scope: "session", title: "Required prompt", allow_cancel: false }
  });
  var rec = M.topOpenRecord();
  if (!rec || rec.requestId !== "p_nocan") return T.fail("required prompt must open");
  if (rec.closeXBtn && rec.closeXBtn.disabled !== true) return T.fail("close X must be disabled when allow_cancel=false");
  var irBefore = T.actionsOf("interaction.respond").length;
  var esc = T.key(rec.dlg, "Escape");
  if (esc.defaultPrevented !== true) return T.fail("Escape on dialog must be defaultPrevented");
  var notPrevented = window.__fireCancel(rec.dlg);
  if (notPrevented !== false) return T.fail("native cancel event must be preventDefault even for allow_cancel=false");
  if (T.actionsOf("interaction.respond").length !== irBefore) {
    return T.fail("allow_cancel=false must NOT send interaction.respond on Escape/cancel");
  }
  if (!rec.dlg.open || rec.closedHandled) return T.fail("allow_cancel=false dialog must stay open");
  if (!rec.errorEl || rec.errorEl.textContent.indexOf("This decision is required to continue.") === -1) {
    return T.fail("expected inline required-decision error, got: " + (rec.errorEl && rec.errorEl.textContent));
  }
  return T.ok();
`)
	})
}

func TestModalPendingActionLockAndReenable(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var M = window.GoaChat.modal;
  var T = window.__t;
  T.batch("interaction.requested", {
    interaction: { request_id: "p_lock", version: 1, kind: "prompt", scope: "session", title: "Lock test", allow_cancel: true, sensitive: false }
  });
  var rec = M.topOpenRecord();
  if (!rec || rec.requestId !== "p_lock") return T.fail("prompt modal must open");
  rec.fieldEl.value = "typed answer";
  rec.fieldEl.dispatchEvent(new StubEvent("input", { bubbles: true }));
  if (window.sessionStorage.getItem("goa.chat.draft.p_lock") !== "typed answer") {
    return T.fail("non-sensitive prompt input must persist draft on input event");
  }

  // 1. Submit via button click -> pending lock disables controls.
  rec.submitBtn.click();
  if (!rec.pendingAction) return T.fail("submit click must set rec.pendingAction");
  var aids1 = T.actionsOf("interaction.respond");
  if (aids1.length !== 1) return T.fail("expected 1 interaction.respond after submit click, got " + aids1.length);
  var aid1 = aids1[0].id;
  if (M.pendingInteractionByActionId[aid1] !== "p_lock") return T.fail("pendingInteractionByActionId must map actionId -> requestId");
  if (rec.submitBtn.disabled !== true || rec.fieldEl.disabled !== true) {
    return T.fail("pending lock must disable submit button and input field");
  }

  // Double-submit while pending must be refused without sending another action.
  var dupAid = M.respondToInteraction(T.ctx(), "p_lock", { action: "submit_text", text: "again" });
  if (dupAid !== null && dupAid !== undefined && dupAid !== false) return T.fail("respondToInteraction while pending must return null/falsy");
  if (T.actionsOf("interaction.respond").length !== 1) return T.fail("double-submit must not enqueue another interaction.respond");

  // Non-closing validation_error ack: re-enable controls, preserve value, show role=alert error.
  T.ack(aid1, { ok: false, code: "validation_error", message: "Bad value: <b>not html</b>" });
  if (T.outboxHasID(aid1)) return T.fail("acked action must be removed from outbox");
  if (rec.closedHandled || rec.dlg.open !== true) return T.fail("validation_error must NOT close dialog");
  if (M.topOpenRecord() !== rec) return T.fail("same record must remain top open record");
  if (rec.pendingAction !== null) return T.fail("pendingAction must be cleared on failure ack");
  if (Object.prototype.hasOwnProperty.call(M.pendingInteractionByActionId, aid1)) {
    return T.fail("pendingInteractionByActionId entry must be removed on ack");
  }
  if (rec.fieldEl.disabled !== false || rec.submitBtn.disabled !== false) {
    return T.fail("controls must be re-enabled after validation_error, field.disabled=" + rec.fieldEl.disabled + " btn=" + rec.submitBtn.disabled);
  }
  if (rec.fieldEl.value !== "typed answer") return T.fail("typed input value must be preserved across validation_error");
  var alerts = rec.dlg.querySelectorAll('[role="alert"]');
  if (!alerts.length) return T.fail("expected role=alert error element in dialog");
  var alertText = "";
  for (var ai = 0; ai < alerts.length; ai++) alertText += alerts[ai].textContent;
  if (alertText.indexOf("Bad value:") === -1) return T.fail("role=alert must show server validation message, got: " + alertText);
  if (rec.dlg.querySelectorAll("b").length !== 0) return T.fail("server message must never be rendered as HTML tags");

  // Late duplicate ack for same id is ignored (no outbox entry).
  var ackLogLenBefore = window.GoaChat._controller.ackLog.length;
  T.ack(aid1, { ok: true, result: {} });
  if (window.GoaChat._controller.ackLog.length !== ackLogLenBefore) return T.fail("duplicate late ack must be ignored");

  // 2. ok:true with result.open:true -> keeps open and re-enables.
  var aid2 = M.respondToInteraction(T.ctx(), "p_lock", { action: "submit_text", text: "typed answer" });
  if (!aid2 || rec.submitBtn.disabled !== true) return T.fail("second submit must re-lock controls");
  T.ack(aid2, { ok: true, result: { open: true } });
  if (rec.closedHandled || rec.dlg.open !== true) return T.fail("result.open=true must keep modal open");
  if (rec.pendingAction !== null || rec.submitBtn.disabled !== false) return T.fail("result.open=true must unlock controls");

  // 3. ok:true closing transition -> closes modal and does NOT reopen before interaction.resolved.
  var aid3 = M.respondToInteraction(T.ctx(), "p_lock", { action: "submit_text", text: "typed answer" });
  if (!aid3) return T.fail("third submit must send action");
  T.ack(aid3, { ok: true, result: {} });
  if (rec.closedHandled !== true) return T.fail("ok:true ack closing transition must close dialog record");
  if (M.openDialogCount() !== 0) {
    return T.fail("closed broker modal must not reopen from pendingInteractions before interaction.resolved (openDialogCount=" + M.openDialogCount() + ")");
  }
  // Even after unrelated render, it must stay closed.
  window.GoaChat.ui.render(T.ctx());
  if (M.openDialogCount() !== 0) return T.fail("closed-on-ack modal reopened on subsequent render before interaction.resolved");

  // Draft cleared on closing ack.
  if (window.sessionStorage.getItem("goa.chat.draft.p_lock") !== null) {
    return T.fail("non-sensitive draft must be cleared on prompt close/resolve");
  }

  // 4. already_resolved ack -> closes, stays closed, emits Already answered toast, never reopens.
  T.batch("interaction.requested", {
    interaction: { request_id: "p_already", version: 1, kind: "prompt", scope: "session", title: "Already test", allow_cancel: true }
  });
  var rec2 = M.topOpenRecord();
  if (!rec2 || rec2.requestId !== "p_already") return T.fail("expected p_already dialog open");
  var aid4 = M.respondToInteraction(T.ctx(), "p_already", { action: "submit_text", text: "late" });
  T.ack(aid4, { ok: false, code: "already_resolved", message: "already answered elsewhere" });
  if (M.openDialogCount() !== 0) return T.fail("already_resolved must close dialog and not reopen");
  window.GoaChat.ui.render(T.ctx());
  if (M.openDialogCount() !== 0) return T.fail("already_resolved closed dialog reopened on render");
  var toastFound = false;
  var stToasts = window.GoaChat.getState().toasts || [];
  for (var ti = 0; ti < stToasts.length; ti++) {
    if (stToasts[ti].text && stToasts[ti].text.indexOf("Already answered") !== -1) {
      if (stToasts[ti].level !== "info") return T.fail("toast level must be info, got " + stToasts[ti].level);
      if (stToasts[ti].sticky !== false) return T.fail("non-sticky toast must not be marked sticky (args shifted?)");
      toastFound = true;
    }
  }
  var domToast = window.__text("gchat-toasts");
  if (!toastFound || domToast.indexOf("Already answered") === -1) {
    return T.fail("already_resolved must emit Already answered toast in state and DOM (found=" + toastFound + ", dom=" + domToast + ")");
  }

  // 5. Server interaction.resolved cleans up pendingInteractions cleanly.
  T.batch("interaction.resolved", { request_id: "p_lock", reason: "answered", answered_by: window.GoaChat.getState().clientId });
  T.batch("interaction.resolved", { request_id: "p_already", reason: "answered", answered_by: "other" });
  if (window.GoaChat.getState().pendingInteractions.size !== 0) return T.fail("pendingInteractions must be empty after resolved ops");
  if (M.openDialogCount() !== 0) return T.fail("no dialogs should be open after resolves");
  return T.ok();
`)
}

func TestScopeClientModalFiltering(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat;
  var M = G.modal;
  var T = window.__t;
  var ownCID = G.getState().clientId;
  var otherCID = "ci_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb";
  if (ownCID === otherCID) return T.fail("clientIds must differ");

  // 1. scope:client from another tab -> kept in state, NEVER dialog, dock card, or announcer.
  window.__advance(5000);
  T.batch("interaction.requested", {
    interaction: {
      request_id: "other_client_p", version: 1, kind: "prompt", scope: "client", origin_client_id: otherCID,
      title: "OTHER_TAB_ONLY_SECRET_PROMPT_TITLE", allow_cancel: true
    }
  });
  if (!G.getState().pendingInteractions.has("other_client_p")) return T.fail("other-client interaction must still be in state.pendingInteractions");
  if (M.openDialogCount() !== 0) return T.fail("other-client scope:client prompt must not open dialog");
  var dockText = window.__text("gchat-interactions-dock");
  if (dockText.indexOf("OTHER_TAB_ONLY_SECRET_PROMPT_TITLE") !== -1) {
    return T.fail("other-client scope:client prompt must not appear in dock: " + dockText);
  }
  if (window.__text("gchat-announcer").indexOf("OTHER_TAB_ONLY_SECRET_PROMPT_TITLE") !== -1) {
    return T.fail("other-client scope:client prompt must not be announced");
  }

  // 2. Own scope:client prompt opens dialog; other client's prompt is NOT in dock while own is open.
  T.batch("interaction.requested", {
    interaction: {
      request_id: "own_client_p", version: 1, kind: "prompt", scope: "client", origin_client_id: ownCID,
      title: "OwnClientPromptTitle", allow_cancel: true
    }
  });
  var top = M.topOpenRecord();
  if (!top || top.requestId !== "own_client_p") return T.fail("own scope:client prompt must open, got " + (top && top.requestId));
  if (window.__text("gchat-interactions-dock").indexOf("OTHER_TAB_ONLY_SECRET_PROMPT_TITLE") !== -1) {
    return T.fail("other-client prompt must not appear in dock while own modal open");
  }

  // 3. Promote other-client prompt to scope:session via interaction.updated (version bump) -> visible in dock.
  T.batch("interaction.updated", {
    mode: "update",
    interaction: {
      request_id: "other_client_p", version: 2, kind: "prompt", scope: "session", origin_client_id: otherCID,
      title: "PROMOTED_SESSION_PROMPT_TITLE", allow_cancel: true
    }
  });
  dockText = window.__text("gchat-interactions-dock");
  if (dockText.indexOf("PROMOTED_SESSION_PROMPT_TITLE") === -1) {
    return T.fail("promoted scope:session prompt must appear in dock, got: " + dockText);
  }

  // Resolve both prompts to clear modal/dock for selector test.
  T.batch("interaction.resolved", { request_id: "own_client_p", reason: "answered" });
  T.batch("interaction.resolved", { request_id: "other_client_p", reason: "answered" });
  if (M.openDialogCount() !== 0) return T.fail("dialogs must close on interaction.resolved");

  // 4. Selector filter preserved across mode:"update", reset on mode:"set".
  T.batch("interaction.requested", {
    interaction: {
      request_id: "sel_1", version: 1, kind: "selector", scope: "session", title: "Choose letter", allow_cancel: true,
      options: [ { value: "a", label: "OptAlpha" }, { value: "b", label: "OptBeta" }, { value: "g", label: "OptGamma" } ]
    }
  });
  var srec = M.topOpenRecord();
  if (!srec || srec.requestId !== "sel_1") return T.fail("selector modal must open");
  if (!srec.filterInput) return T.fail("selector modal must expose filterInput");
  srec.filterInput.value = "alp";
  srec.filterInput.dispatchEvent(new StubEvent("input", { bubbles: true }));
  if (srec.filter !== "alp") return T.fail("typing into filter input must update rec.filter, got " + srec.filter);
  if (srec.dlg.textContent.indexOf("OptAlpha") === -1 || srec.dlg.textContent.indexOf("OptBeta") !== -1) {
    return T.fail("filter must show matching option and hide non-matching option; text=" + srec.dlg.textContent);
  }

  T.batch("interaction.updated", {
    mode: "update",
    interaction: {
      request_id: "sel_1", version: 2, kind: "selector", scope: "session", title: "Choose letter", allow_cancel: true,
      options: [ { value: "a", label: "OptAlpha" }, { value: "b", label: "OptBeta" }, { value: "g", label: "OptGamma" } ]
    }
  });
  srec = M.topOpenRecord();
  if (srec.filter !== "alp" || srec.filterInput.value !== "alp") {
    return T.fail("mode:update must preserve selector filter text, got filter=" + srec.filter + " value=" + srec.filterInput.value);
  }

  T.batch("interaction.updated", {
    mode: "set",
    interaction: {
      request_id: "sel_1", version: 3, kind: "selector", scope: "session", title: "Choose letter", allow_cancel: true,
      options: [ { value: "a", label: "OptAlpha" }, { value: "b", label: "OptBeta" }, { value: "g", label: "OptGamma" } ]
    }
  });
  srec = M.topOpenRecord();
  if (!srec || srec.requestId !== "sel_1") return T.fail("selector modal must still be open after mode:set");
  if (srec.filter !== "" || srec.filterInput.value !== "") {
    return T.fail("mode:set must reset selector filter to empty, got filter=" + srec.filter + " value=" + srec.filterInput.value);
  }
  return T.ok();
`)
}

func TestComposerPromptBannerAndEscPriority(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat;
  var M = G.modal;
  var T = window.__t;
  var input = window.document.getElementById("gchat-input");
  var region = window.document.getElementById("gchat-composer-region");
  input.value = "pre existing draft";

  // Start a busy turn so turn.cancel would be legal on Escape if composer_prompt priority were wrong.
  T.batch("turn.started", { turn_id: "turn_cp" });
  if (G.getState().status.busy !== true) return T.fail("status.busy must be true after turn.started");

  T.batch("interaction.requested", {
    interaction: {
      request_id: "cp_1", version: 1, kind: "composer_prompt", scope: "session",
      title: "Pick next composer step", allow_cancel: true, sensitive: false
    }
  });
  var banner = window.document.getElementById("gchat-composer-banner");
  if (!banner) return T.fail("#gchat-composer-banner must be rendered for composer_prompt");
  if (banner.parentNode !== region) return T.fail("composer banner must live inside #gchat-composer-region");
  var kids = region.childNodes;
  var bannerIdx = -1, inputIdx = -1;
  for (var i = 0; i < kids.length; i++) {
    if (kids[i] === banner) bannerIdx = i;
    if (kids[i] === input || (kids[i].contains && kids[i].contains(input))) inputIdx = i;
  }
  if (bannerIdx < 0 || inputIdx < 0 || bannerIdx >= inputIdx) {
    return T.fail("composer banner must render BEFORE textarea in #gchat-composer-region (banner=" + bannerIdx + " input=" + inputIdx + ")");
  }
  if (banner.textContent.indexOf("Pick next composer step") === -1) return T.fail("banner must show prompt title");
  if (M.openDialogCount() !== 0) return T.fail("composer_prompt must NOT open a <dialog> modal");
  if (input.value !== "pre existing draft") return T.fail("composer_prompt banner must not clobber existing composer text");
  if (M.activeComposerPromptRequestID !== "cp_1") return T.fail("activeComposerPromptRequestID must be cp_1");

  // Step 1 (completion popup open) beats Step 1.5 (composer_prompt Escape).
  G.getState().completionOpen = true;
  G.getState().completionItems = [ { label: "/help", value: "/help" }, { label: "/compact", value: "/compact" } ];
  G.getState().completionIndex = 0;
  var beforePopEsc = T.actionsOf("interaction.respond").length;
  var popEsc = T.key(input, "Escape");
  if (popEsc.defaultPrevented !== true) return T.fail("Escape with completion popup open must preventDefault");
  if (G.getState().completionOpen !== false) return T.fail("first Escape must close completion popup only");
  if (T.actionsOf("interaction.respond").length !== beforePopEsc) {
    return T.fail("first Escape (closing popup) must NOT cancel composer_prompt");
  }
  if (M.activeComposerPromptRequestID !== "cp_1") return T.fail("composer_prompt must still be active after popup-close Escape");

  // Next Escape (popup now closed) hits Step 1.5: cancels composer_prompt, NEVER turn.cancel.
  var turnCancelBefore = T.actionsOf("turn.cancel").length;
  var cpEsc = T.key(input, "Escape");
  if (cpEsc.defaultPrevented !== true) return T.fail("composer_prompt Escape must preventDefault");
  if (T.actionsOf("turn.cancel").length !== turnCancelBefore) {
    return T.fail("composer_prompt Escape must NEVER send turn.cancel even when status.busy");
  }
  var irList = T.actionsOf("interaction.respond");
  var cancelsForCP = irList.filter(function (e) { return e.bodyData.body.request_id === "cp_1" && e.bodyData.body.action === "cancel"; });
  if (cancelsForCP.length !== 1) {
    return T.fail("expected exactly 1 interaction.respond cancel for cp_1, got " + cancelsForCP.length);
  }

  // Even if an unrelated render happens before server interaction.resolved, cancelled banner must not resurrect.
  window.GoaChat.ui.render(T.ctx());
  if (window.document.getElementById("gchat-composer-banner") !== null || M.activeComposerPromptRequestID !== null) {
    return T.fail("cancelled composer_prompt banner must not resurrect on render before interaction.resolved");
  }

  // Server interaction.resolved clears pending interaction and keeps banner gone.
  T.batch("interaction.resolved", { request_id: "cp_1", reason: "cancelled", restore_draft: true });
  if (window.document.getElementById("gchat-composer-banner") !== null) return T.fail("banner must be removed after interaction.resolved");
  if (M.activeComposerPromptRequestID !== null) return T.fail("activeComposerPromptRequestID must be null after resolve");
  if (G.getState().pendingInteractions.has("cp_1")) return T.fail("pendingInteractions must drop resolved cp_1");

  // Clean up busy state.
  T.batch("turn.finished", { turn_id: "turn_cp", status: "ok" });
  return T.ok();
`)
}

func TestSensitiveDraftNeverPersisted(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat;
  var S = G.storage;
  var M = G.modal;
  var T = window.__t;

  // Direct storage API refusal.
  if (S.saveDraft("req_sens", "s3cr3t_direct", true) !== false) return T.fail("saveDraft(sensitive=true) must return false");
  if (S.loadDraft("req_sens", true) !== null) return T.fail("loadDraft(sensitive=true) must return null even if storage has a value");
  if (window.sessionStorage.getItem("goa.chat.draft.req_sens") !== null) return T.fail("sensitive draft must not touch sessionStorage");
  // Even if a stale key were planted under draft prefix, loadDraft(sensitive=true) never returns it.
  window.sessionStorage.setItem("goa.chat.draft.req_sens", "planted_secret");
  if (S.loadDraft("req_sens", true) !== null) return T.fail("loadDraft(sensitive=true) must return null even when raw key exists");
  window.sessionStorage.removeItem("goa.chat.draft.req_sens");
  if (window.localStorage.getItem("goa.chat.draft.req_sens") !== null) return T.fail("sensitive draft must never touch localStorage");

  // Real sensitive prompt modal: type into password field -> nothing persisted.
  T.batch("interaction.requested", {
    interaction: { request_id: "req_p_sens", version: 1, kind: "prompt", scope: "session", title: "Secret prompt", sensitive: true, allow_cancel: true }
  });
  var srec = M.topOpenRecord();
  if (!srec || srec.requestId !== "req_p_sens") return T.fail("sensitive prompt modal must open");
  var field = srec.fieldEl;
  if (field.tagName !== "INPUT" || field.getAttribute("type") !== "password") {
    return T.fail("sensitive prompt field must be <input type=password>, got " + field.tagName + "/" + field.getAttribute("type"));
  }
  if (field.getAttribute("data-sensitive") !== "true") return T.fail("sensitive field must carry data-sensitive=true");
  field.value = "my top secret token 9988";
  field.dispatchEvent(new StubEvent("input", { bubbles: true }));
  if (window.sessionStorage.getItem("goa.chat.draft.req_p_sens") !== null) {
    return T.fail("typing in sensitive prompt must NOT write sessionStorage draft");
  }
  if (S.loadDraft("req_p_sens", false) !== null) return T.fail("memory draft mirror must also lack sensitive draft");

  // Resolve sensitive prompt -> field cleared in memory before removal from DOM.
  T.batch("interaction.resolved", { request_id: "req_p_sens", reason: "answered" });
  if (field.value !== "") return T.fail("sensitive field .value must be wiped on dialog close, got: " + field.value);
  if (M.openDialogCount() !== 0) return T.fail("sensitive prompt must close on interaction.resolved");

  // Non-sensitive prompt DOES persist draft while open, then clears on interaction.resolved.
  T.batch("interaction.requested", {
    interaction: { request_id: "req_p_norm", version: 1, kind: "prompt", scope: "session", title: "Normal prompt", sensitive: false, allow_cancel: true }
  });
  var nrec = M.topOpenRecord();
  if (!nrec || nrec.requestId !== "req_p_norm") return T.fail("normal prompt must open");
  nrec.fieldEl.value = "public answer text";
  nrec.fieldEl.dispatchEvent(new StubEvent("input", { bubbles: true }));
  if (window.sessionStorage.getItem("goa.chat.draft.req_p_norm") !== "public answer text") {
    return T.fail("non-sensitive prompt must save draft to sessionStorage, got: " + window.sessionStorage.getItem("goa.chat.draft.req_p_norm"));
  }
  if (S.loadDraft("req_p_norm", false) !== "public answer text") return T.fail("loadDraft must return saved non-sensitive draft");
  T.batch("interaction.resolved", { request_id: "req_p_norm", reason: "answered" });
  if (window.sessionStorage.getItem("goa.chat.draft.req_p_norm") !== null) {
    return T.fail("interaction.resolved must clear non-sensitive draft from sessionStorage");
  }
  if (S.loadDraft("req_p_norm", false) !== null) return T.fail("loadDraft must return null after clearDraft");

  // Length cap: 16384 OK, 16385 refused without truncation.
  var okLen = new Array(16385).join("x"); // 16384 chars
  var tooLong = new Array(16386).join("x"); // 16385 chars
  if (S.saveDraft("req_len_ok", okLen, false) !== true) return T.fail("16384-char draft must be accepted");
  if (S.loadDraft("req_len_ok", false).length !== 16384) return T.fail("16384-char draft must round-trip untruncated");
  if (S.saveDraft("req_len_big", tooLong, false) !== false) return T.fail("16385-char draft must be refused (return false)");
  if (window.sessionStorage.getItem("goa.chat.draft.req_len_big") !== null) return T.fail("oversized draft must not be written");

  // FIFO cap: <=16 draft keys in sessionStorage; non-draft keys preserved by clearAllDrafts.
  for (var i = 0; i < 24; i++) S.saveDraft("fifo_" + i, "v" + i, false);
  var all = window.__dumpStorage().sessionStorage;
  var draftCount = 0;
  var keys = Object.keys(all);
  for (var k = 0; k < keys.length; k++) if (keys[k].indexOf("goa.chat.draft.") === 0) draftCount++;
  if (draftCount > 16) return T.fail("sessionStorage draft key count exceeds 16: " + draftCount);
  S.clearAllDrafts();
  var afterClear = window.__dumpStorage().sessionStorage;
  var afterKeys = Object.keys(afterClear);
  for (var k2 = 0; k2 < afterKeys.length; k2++) {
    if (afterKeys[k2].indexOf("goa.chat.draft.") === 0) return T.fail("clearAllDrafts left draft key " + afterKeys[k2]);
  }
  // Client ID in sessionStorage must survive clearAllDrafts.
  if (afterClear["goa.chat.clientId"] !== G.getState().clientId) {
    return T.fail("clearAllDrafts must preserve goa.chat.clientId in sessionStorage");
  }

  // Storage key whitelist: non-whitelisted keys refused.
  if (S.setLocal("goa.chat.evilToken", "abc") !== false) return T.fail("non-whitelisted local key must be refused");
  if (S.getLocal("goa.chat.evilToken") !== null) return T.fail("non-whitelisted local key must read null");
  if (S.setSession("goa.chat.client_token", "tok") !== false) return T.fail("non-whitelisted session key must be refused");

  if (JSON.stringify(__dumpStorage()).indexOf("my top secret token 9988") !== -1) {
    return T.fail("sensitive secret leaked into web storage dump");
  }
  return T.ok();
`)
}

func TestStorageThrowsFallback(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var S = window.GoaChat.storage;
  // Seed values with working storage (also populates memory mirrors).
  if (S.setLocal("goa.chat.theme", "light") !== true) return T.fail("initial setLocal should succeed with working storage");
  S.saveDraft("req_mem", "initial draft", false);
  S.persistDismissedModals(["0123456789abcdef"]);

  window.__setStorageThrows(true);
  try {
    // getItem throws inside storage -> falls back to memory mirror.
    if (S.getLocal("goa.chat.theme") !== "light") return T.fail("getLocal must fall back to memory mirror on storage throw, got " + S.getLocal("goa.chat.theme"));
    if (S.loadDraft("req_mem", false) !== "initial draft") return T.fail("loadDraft must fall back to memory mirror when storage throws");

    // Writes while throwing never propagate exception and update memory fallback.
    var threw = false;
    try {
      S.setLocal("goa.chat.theme", "dark");
      S.saveDraft("req_mem", "mem draft while throwing", false);
      S.persistDismissedModals(["aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"]);
    } catch (e) {
      threw = true;
    }
    if (threw) return T.fail("storage wrapper methods must never throw when storage throws");
    if (S.getLocal("goa.chat.theme") !== "dark") return T.fail("memory mirror must reflect latest setLocal during storage outage");
    if (S.loadDraft("req_mem", false) !== "mem draft while throwing") return T.fail("memory draft mirror must return draft saved during storage outage");
    var dism = S.loadDismissedModals();
    if (dism.length !== 2 || dism[0] !== "aaaaaaaaaaaaaaaa") return T.fail("loadDismissedModals must read from memory mirror during storage outage: " + JSON.stringify(dism));

    S.clearAllDrafts();
    if (S.loadDraft("req_mem", false) !== null) return T.fail("clearAllDrafts must clear memory mirror during storage outage");
  } finally {
    window.__setStorageThrows(false);
  }

  // Window property getters themselves throwing (SecurityError on window.localStorage access).
  window.__setStorageGetterThrows(true);
  try {
    var threw2 = false;
    try {
      S.setLocal("goa.chat.compact", "1");
      S.getLocal("goa.chat.compact");
      S.saveDraft("getter_d", "getter draft", false);
      S.loadDraft("getter_d", false);
      S.clearAllDrafts();
      S.persistDismissedModals([]);
      S.loadDismissedModals();
    } catch (e2) { threw2 = true; }
    if (threw2) return T.fail("storage wrappers must survive throwing window.localStorage getters");
  } finally {
    window.__setStorageGetterThrows(false);
  }
  return window.__t.ok();
`)
}

func TestStorageThrowsFromBoot(t *testing.T) {
	t.Parallel()
	cfg := defaultChatHarnessConfig()
	cfg.PreGoaChatExtraJS = "window.__setStorageThrows(true); window.__setStorageGetterThrows(true);"
	h := newChatHarnessWith(t, cfg)
	chatExpectModalJS(t, h, `
  window.GoaChat.boot({ autoConnect: false });
  if (!window.GoaChat._booted || !window.GoaChat.getState()) return { ok: false, msg: "boot must succeed when storage getters and methods throw" };
  var cid = window.GoaChat.getState().clientId;
  if (typeof cid !== "string" || cid.length < 10) return { ok: false, msg: "clientId must be minted into memory fallback when sessionStorage unavailable: " + cid };
  if (window.GoaChat.storage.getSession("goa.chat.clientId") !== cid) {
    return { ok: false, msg: "minted clientId must be readable from memory mirror while storage throws" };
  }
  window.GoaChat.receiveEnvelope({
    v: 1, t: "chat.hello_ack", epoch: "epS",
    data: { protocol_version: 1, session_id: "sess_live_1", epoch: "epS", server_seq: 0, client_id: "ci_cccccccccccccccccccccccccccccccc", client_token: "tok123", role: "driver", read_only: false, resumed: false }
  });
  if (window.GoaChat.getState().role !== "driver") return { ok: false, msg: "hello_ack must still process with storage throwing" };
  return { ok: true };
`)
}

func TestViewModalDismissPersistenceAndLocalModals(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat;
  var M = G.modal;
  var T = window.__t;

  // 1. User-dismiss of view-only ui.modal via Close button -> modal_id recorded in dismissedModals + sessionStorage.
  var mid1 = "1111111111111111";
  T.batch("ui.modal", { modal: { modal_id: mid1, kind: "info", title: "ViewOne", content: "hello" } });
  var rec = M.topOpenRecord();
  if (!rec || !rec.isViewModal || rec.isLocal) return T.fail("ui.modal must open as non-local view-only modal");
  var closeBtns = rec.dlg.querySelectorAll("button");
  var closeBtn = null;
  for (var i = 0; i < closeBtns.length; i++) {
    if (closeBtns[i].textContent === "Close") closeBtn = closeBtns[i];
  }
  if (!closeBtn) return T.fail("view modal must have Close button");
  closeBtn.click();
  if (M.openDialogCount() !== 0) return T.fail("Close button must close view modal");
  if (G.getState().dismissedModals.indexOf(mid1) === -1) {
    return T.fail("user-dismissed view-only modal_id must be added to state.dismissedModals, got " + JSON.stringify(G.getState().dismissedModals));
  }
  var stored = G.storage.loadDismissedModals();
  if (stored.indexOf(mid1) === -1) return T.fail("dismissedModals must be persisted to sessionStorage");

  // Re-sending the SAME modal_id later is suppressed (both seenModalIDs and dismissedModals gate).
  var evSeq = G.getState().lastSeq;
  G.receiveEnvelope({
    v: 1, t: "chat.events", epoch: G.getState().epoch, seq: evSeq + 1,
    ops: [{ op: "ui.modal", data: { modal: { modal_id: mid1, kind: "info", title: "ViewOneAgain", content: "again" } } }]
  });
  if (M.openDialogCount() !== 0) return T.fail("dismissed modal_id must not re-open on repeated ui.modal");

  // 2. Programmatic close of another ui.modal must NOT record its modal_id.
  var mid2 = "2222222222222222";
  T.batch("ui.modal", { modal: { modal_id: mid2, kind: "info", title: "ViewTwo", content: "prog" } });
  var rec2 = M.topOpenRecord();
  if (!rec2 || rec2.modalId !== mid2) return T.fail("second view modal must open");
  M.closeDialogProgrammatic(rec2.dlg);
  if (G.getState().dismissedModals.indexOf(mid2) !== -1) {
    return T.fail("programmatic close must NOT persist modal_id to dismissedModals");
  }

  // 3. Local modals (shortcuts, diagnostics, local confirm, command palette) are NEVER recorded.
  M.openShortcuts(T.ctx());
  var scRec = M.topOpenRecord();
  if (!scRec || !scRec.isLocal) return T.fail("openShortcuts must create local modal record");
  M.requestClose(T.ctx(), scRec, "escape");
  M.openDiagnostics(T.ctx());
  var dRec = M.topOpenRecord();
  if (!dRec || !dRec.isLocal) return T.fail("openDiagnostics must create local modal record");
  M.requestClose(T.ctx(), dRec, "escape");
  M.openCommandPalette(T.ctx());
  var pRec = M.topOpenRecord();
  if (!pRec || !pRec.isLocal) return T.fail("openCommandPalette must create local modal record");
  M.requestClose(T.ctx(), pRec, "escape");
  M.openTools(T.ctx());
  var tRec = M.topOpenRecord();
  if (!tRec || !tRec.isLocal) return T.fail("openTools must create local modal record");
  M.requestClose(T.ctx(), tRec, "escape");
  M.openLocalConfirm(T.ctx(), { title: "Confirm local", message: "Really?", confirmLabel: "Yes", onConfirm: function () {} });
  var lRec = M.topOpenRecord();
  if (!lRec || !lRec.isLocal) return T.fail("openLocalConfirm must create local modal record");
  M.requestClose(T.ctx(), lRec, "escape");
  if (G.getState().dismissedModals.length !== 1 || G.getState().dismissedModals[0] !== mid1) {
    return T.fail("local modals must never alter dismissedModals: " + JSON.stringify(G.getState().dismissedModals));
  }

  // 4. View modal with Markdown format renders sanitized HTML (no img/script, links safe).
  T.batch("ui.modal", { modal: { modal_id: "3333333333333333", kind: "info", title: "MdView", content: "**bold** ![x](javascript:alert(1))", format: "markdown" } });
  var mRec = M.topOpenRecord();
  if (!mRec || mRec.modalId !== "3333333333333333") return T.fail("markdown view modal must open");
  if (mRec.dlg.querySelectorAll("img").length !== 0 || mRec.dlg.querySelectorAll("script").length !== 0) {
    return T.fail("markdown view modal must not contain img or script");
  }
  M.requestClose(T.ctx(), mRec, "escape");
  return T.ok();
`)
}
