// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"encoding/json"
	"strings"
	"testing"
)

func chatMarshalJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	return string(b)
}

func chatSendWS(h *chatClientHarness, env any) {
	h.t.Helper()
	h.run("__messageWS(" + chatMarshalJSON(h.t, env) + ");")
}

func chatRecv(h *chatClientHarness, env any) {
	h.t.Helper()
	h.run("window.GoaChat.receiveEnvelope(" + chatMarshalJSON(h.t, env) + ");")
}

func chatHelloAckEnv(sid, epoch, token, role string, readOnly, resumed bool, serverSeq int) map[string]any {
	return map[string]any{
		"v": 1, "t": "chat.hello_ack", "epoch": epoch,
		"data": map[string]any{
			"protocol_version": 1, "session_id": sid, "epoch": epoch, "server_seq": serverSeq,
			"client_id": chatTestCID, "client_token": token, "role": role,
			"read_only": readOnly, "resumed": resumed,
		},
	}
}

func chatSnapshotEnv(sid, epoch string, seq int, items []any, extra map[string]any) map[string]any {
	d := map[string]any{
		"session_id": sid, "epoch": epoch, "seq": seq,
		"items": items, "status": map[string]any{}, "model": map[string]any{}, "theme": map[string]any{},
		"available_models": []any{}, "thinking_levels": []any{}, "mode": "normal", "autonomy": "manual",
		"steering": []any{}, "followups": []any{}, "steer_targets": []any{map[string]any{"name": "main", "role": "main", "status": "main"}},
		"pending_interactions": []any{}, "sessions": []any{}, "branches": []any{}, "plugin_hotkeys": []any{}, "recent_modals": []any{},
	}
	for k, v := range extra {
		d[k] = v
	}
	return map[string]any{"v": 1, "t": "chat.snapshot", "epoch": epoch, "seq": seq, "data": d}
}

func newChatWSConnected(t *testing.T, token string) *chatClientHarness {
	t.Helper()
	h := newChatHarness(t)
	h.run("window.GoaChat.boot({ transport: 'ws' });")
	h.run("window.__openWS();")
	cid := h.str("window.GoaChat.getState().clientId")
	if cid == "" {
		t.Fatal("boot must mint clientId before hello")
	}
	ha := chatHelloAckEnv("sess_live_1", "ep1", token, "driver", false, false, 0)
	ha["data"].(map[string]any)["client_id"] = cid
	chatSendWS(h, ha)
	chatSendWS(h, chatSnapshotEnv("sess_live_1", "ep1", 0, []any{}, nil))
	if !h.boolVal("window.GoaChat.getState().snapshotLoaded && !window.GoaChat.effectiveReadOnly()") {
		t.Fatal("driver session should be ready and not read-only after hello_ack + snapshot")
	}
	return h
}

func wsSentActionsExpr() string {
	return `(function(){ var out = []; var all = window.__allWSSent; for (var i=0;i<all.length;i++) if (all[i].parsed && all[i].parsed.t === "chat.action") out.push(all[i]); return out; })()`
}

func TestOutboxTimeoutSingleRetransmit(t *testing.T) {
	t.Parallel()
	tok := strings.Repeat("ab", 32)
	h := newChatWSConnected(t, tok)

	// Submit through the real composer UI.
	h.run(`
		var input = document.getElementById("gchat-input");
		input.value = "hello outbox timeout";
		input.setSelectionRange(input.value.length, input.value.length);
		input.dispatchEvent(new Event("input", { bubbles: true }));
		window.__aid = window.GoaChat.ui.submitComposer();
	`)
	aid := h.str("window.__aid")
	if !strings.HasPrefix(aid, "act_") {
		t.Fatalf("submitComposer must enqueue action and return action id, got %q", aid)
	}
	if h.intVal("window.GoaChat.getState().outbox.size") != 1 || h.intVal("window.GoaChat.getState().optimisticItems.length") != 1 {
		t.Fatal("expected 1 outbox entry and 1 optimistic bubble after submit")
	}
	if h.str("document.getElementById('gchat-input').value") != "" {
		t.Fatal("textarea must clear after successful local enqueue")
	}
	if h.intVal("("+wsSentActionsExpr()+").length") != 1 {
		t.Fatal("expected 1 initial WS chat.action frame")
	}

	// Just before 20s: no retransmit.
	h.advance(19999)
	if h.intVal("("+wsSentActionsExpr()+").length") != 1 {
		t.Fatal("must not retransmit before 20s timeout")
	}
	checkOutboxFirstTimeoutRetransmit(t, h, aid)
	checkOutboxSecondTimeoutAndLateAcks(t, h, aid)
}

func checkOutboxFirstTimeoutRetransmit(t *testing.T, h *chatClientHarness, aid string) {
	t.Helper()
	// Cross 20s boundary: exactly one retransmission, byte-identical envelope.
	h.advance(1)
	framesLen := h.intVal("(" + wsSentActionsExpr() + ").length")
	if framesLen != 2 {
		t.Fatalf("expected exactly 1 retransmission at 20s (2 total action frames), got %d", framesLen)
	}
	sameRaw := h.boolVal(`(function(){ var a = ` + wsSentActionsExpr() + `; return a[0].raw === a[1].raw && a[1].parsed.id === "` + aid + `"; })()`)
	if !sameRaw {
		t.Fatal("retransmission must send byte-identical envelopeRaw with identical id")
	}
	entry := h.stateMap()["outbox"].(map[string]any)[aid].(map[string]any)
	if entry["retransmitted"] != true || entry["retries"].(float64) != 1 {
		t.Fatalf("outbox entry after first timeout must have retransmitted=true retries=1, got %+v", entry)
	}
}

func checkOutboxSecondTimeoutAndLateAcks(t *testing.T, h *chatClientHarness, aid string) {
	t.Helper()
	// Second 20s timeout: fail once locally with ack_timeout, never retransmit again.
	h.advance(20000)
	assertChatExprs(t, h, map[string]any{
		"window.GoaChat.getState().outbox.size": 0,
		`(function(){ var l = window.GoaChat._controller.ackLog; var n = 0; for (var i=0;i<l.length;i++) if (l[i].code === "ack_timeout") n++; return n; })()`: 1,
		"document.querySelectorAll('.gchat-opt-failed').length": 1,
		"document.getElementById('gchat-input').value":          "",
	})
	errText := h.str(`(function(){ var p = document.querySelector(".gchat-opt-failed .gchat-opt-error"); return p ? p.textContent : ""; })()`)
	if !strings.HasPrefix(errText, "Not delivered: ") {
		t.Fatalf("failed bubble error text must start with 'Not delivered: ', got %q", errText)
	}

	// Never more than one automatic retransmit even after more time passes.
	h.advance(120000)
	if h.intVal("("+wsSentActionsExpr()+").length") != 2 {
		t.Fatalf("must never auto-retransmit more than once; got %d action frames", h.intVal("("+wsSentActionsExpr()+").length"))
	}

	// Late ack arriving after timeout is ignored harmlessly (neither crashes nor clears failure twice).
	chatSendWS(h, map[string]any{"v": 1, "t": "chat.ack", "id": aid, "data": map[string]any{"ok": true, "result": map[string]any{"delivered_as": "new_turn"}}})
	chatSendWS(h, map[string]any{"v": 1, "t": "chat.ack", "id": aid, "data": map[string]any{"ok": false, "code": "ack_timeout", "message": "late"}})
	assertChatExprs(t, h, map[string]any{
		`(function(){ var l = window.GoaChat._controller.ackLog; var n = 0; for (var i=0;i<l.length;i++) if (l[i].code === "ack_timeout") n++; return n; })()`: 1,
		"window.GoaChat.getState().optimisticItems[0].failed": true,
	})
}

func TestOutboxAckCancelsTimerAndManualRetryCrid(t *testing.T) {
	t.Parallel()
	tok := strings.Repeat("cd", 32)
	h := newChatWSConnected(t, tok)

	// Ack before timeout cancels outbox timer.
	aid1 := h.str(`window.GoaChat._controller.sendAction("prompt.submit", { text: "first", mode: "auto" }, null)`)
	h.advance(5000)
	chatSendWS(h, map[string]any{"v": 1, "t": "chat.ack", "id": aid1, "data": map[string]any{"ok": true, "result": map[string]any{"delivered_as": "new_turn"}}})
	h.advance(60000)
	if h.intVal("("+wsSentActionsExpr()+").length") != 1 {
		t.Fatalf("acked action must never retransmit (got %d action frames)", h.intVal("("+wsSentActionsExpr()+").length"))
	}
	if h.intVal("window.GoaChat.getState().outbox.size") != 0 {
		t.Fatal("acked action must be removed from outbox")
	}

	// Retry on failure uses a NEW action id with the ORIGINAL client_request_id.
	h2 := newChatWSConnected(t, strings.Repeat("ef", 32))
	h2.run(`
		var input = document.getElementById("gchat-input");
		input.value = "retry me";
		input.setSelectionRange(input.value.length, input.value.length);
		window.__firstAid = window.GoaChat.ui.submitComposer();
	`)
	firstAid := h2.str("window.__firstAid")
	cridBefore := h2.str("window.GoaChat.getState().optimisticItems[0].client_request_id")
	chatSendWS(h2, map[string]any{"v": 1, "t": "chat.ack", "id": firstAid, "data": map[string]any{"ok": false, "code": "turn_busy", "message": "busy with images"}})

	// Resend via the rendered Retry button on the failed optimistic bubble.
	clicked := h2.boolVal(`(function(){
		var lis = document.querySelectorAll(".gchat-opt-failed button");
		for (var i=0;i<lis.length;i++) if (lis[i].textContent.trim() === "Retry") { lis[i].click(); return true; }
		return false;
	})()`)
	if !clicked {
		t.Fatal("failed optimistic bubble must expose a Retry button")
	}
	if h2.intVal("("+wsSentActionsExpr()+").length") != 2 {
		t.Fatal("Retry click must send exactly one new chat.action frame")
	}
	h2.run(`window.__optState = { len: window.GoaChat.getState().optimisticItems.length, crid: window.GoaChat.getState().optimisticItems[0].client_request_id, failed: window.GoaChat.getState().optimisticItems[0].failed };`)
	if h2.intVal("window.__optState.len") != 1 {
		t.Fatal("Retry must reuse optimistic bubble slot, not append a duplicate bubble")
	}
	if h2.str("window.__optState.crid") != cridBefore {
		t.Fatalf("manual Retry must reuse original client_request_id (%q vs %q)", h2.str("window.__optState.crid"), cridBefore)
	}
	newAID := h2.str("window.__allWSSent[window.__allWSSent.length - 1].parsed.id")
	if newAID == firstAid {
		t.Fatal("manual Retry must generate a NEW Envelope.ID (not reuse failed id)")
	}
}

func TestApplySteerRestoreDedupAcrossAckAndOp(t *testing.T) {
	t.Parallel()

	t.Run("ack arrives before op 21", func(t *testing.T) {
		h := newChatHarness(t)
		h.bootDriver()
		h.run(`document.getElementById("gchat-input").value = "existing draft";`)
		aid := h.str(`window.GoaChat._controller.sendAction("turn.cancel", { reason: "user_stop" }, null)`)
		if aid == "" {
			t.Fatal("turn.cancel action must enqueue")
		}
		chatRecv(h, map[string]any{
			"v": 1, "t": "chat.ack", "id": aid,
			"data": map[string]any{"ok": true, "result": map[string]any{"restored_steering": "stashed steer", "restore_token": aid}},
		})
		valAfterAck := h.str(`document.getElementById("gchat-input").value`)
		if valAfterAck != "stashed steer\nexisting draft" {
			t.Fatalf("ack restore must merge-prepend into composer, got %q", valAfterAck)
		}

		// Now op #21 arrives with the SAME restore_token targeted to this client.
		h.run(`
			var st = window.GoaChat.getState();
			window.GoaChat.receiveEnvelope({
				v: 1, t: "chat.events", epoch: st.epoch, seq: st.lastSeq + 1,
				ops: [{ op: "composer.restore_steering", target_client_id: st.clientId, data: { text: "stashed steer", restore_token: "` + aid + `" } }]
			});
		`)
		valAfterOp := h.str(`document.getElementById("gchat-input").value`)
		if valAfterOp != valAfterAck {
			t.Fatalf("op #21 after ack with same token must not merge a second time:\nafter ack: %q\nafter op:  %q", valAfterAck, valAfterOp)
		}
	})

	t.Run("op 21 arrives before ack", func(t *testing.T) {
		h := newChatHarness(t)
		h.bootDriver()
		h.run(`document.getElementById("gchat-input").value = "draft text";`)
		aid := h.str(`window.GoaChat._controller.sendAction("turn.cancel", { reason: "user_stop" }, null)`)
		h.run(`
			var st = window.GoaChat.getState();
			window.GoaChat.receiveEnvelope({
				v: 1, t: "chat.events", epoch: st.epoch, seq: st.lastSeq + 1,
				ops: [{ op: "composer.restore_steering", target_client_id: st.clientId, data: { text: "stashed steer", restore_token: "` + aid + `" } }]
			});
		`)
		valAfterOp := h.str(`document.getElementById("gchat-input").value`)
		if valAfterOp != "stashed steer\ndraft text" {
			t.Fatalf("op #21 must merge-prepend once, got %q", valAfterOp)
		}
		chatRecv(h, map[string]any{
			"v": 1, "t": "chat.ack", "id": aid,
			"data": map[string]any{"ok": true, "result": map[string]any{"restored_steering": "stashed steer", "restore_token": aid}},
		})
		valAfterAck := h.str(`document.getElementById("gchat-input").value`)
		if valAfterAck != valAfterOp {
			t.Fatalf("ack after op #21 with same token must not double-merge:\nbefore: %q\nafter:  %q", valAfterOp, valAfterAck)
		}
	})

	t.Run("ack fallback token is entry.id when result omits restore_token", func(t *testing.T) {
		h := newChatHarness(t)
		h.bootDriver()
		aid := h.str(`window.GoaChat._controller.sendAction("turn.cancel", { reason: "user_stop" }, null)`)
		h.run(`
			var st = window.GoaChat.getState();
			window.GoaChat.receiveEnvelope({
				v: 1, t: "chat.events", epoch: st.epoch, seq: st.lastSeq + 1,
				ops: [{ op: "composer.restore_steering", target_client_id: st.clientId, data: { text: "abc", restore_token: "` + aid + `" } }]
			});
		`)
		chatRecv(h, map[string]any{
			"v": 1, "t": "chat.ack", "id": aid,
			"data": map[string]any{"ok": true, "result": map[string]any{"restored_steering": "abc"}},
		})
		if got := h.str(`document.getElementById("gchat-input").value`); got != "abc" {
			t.Fatalf("expected dedup via entry.id fallback token (got %q)", got)
		}
	})
}

func TestOptimisticPrunedOnMessageUpsert(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	h.run(`
		var input = document.getElementById("gchat-input");
		input.value = "optimistic prompt";
		input.setSelectionRange(input.value.length, input.value.length);
		window.GoaChat.ui.submitComposer();
	`)
	if h.intVal("window.GoaChat.getState().optimisticItems.length") != 1 {
		t.Fatal("expected one optimistic bubble after submit")
	}
	crid := h.str("window.GoaChat.getState().optimisticItems[0].client_request_id")
	if !strings.HasPrefix(crid, "crq_") {
		t.Fatalf("client_request_id must have crq_ prefix, got %q", crid)
	}
	// client_request_id is a sibling of body inside ActionBody, never inside body.
	h.run(`window.__lastAct = JSON.parse(window.GoaChat.getState().outbox.forEach ? (function(){ var e; window.GoaChat.getState().outbox.forEach(function(x){e=x;}); return e.envelopeRaw; })() : "{}");`)
	if h.str("window.__lastAct.data.body.client_request_id || ''") != "" {
		t.Fatal("client_request_id must never appear inside ActionBody.body")
	}
	if h.str("window.__lastAct.data.client_request_id") != crid {
		t.Fatal("client_request_id must be ActionBody.client_request_id sibling of body")
	}

	// Non-matching message.upsert does not prune optimistic item.
	chatRecv(h, map[string]any{
		"v": 1, "t": "chat.events", "epoch": "epoch_1", "seq": 1,
		"ops": []any{map[string]any{"op": "message.upsert", "data": map[string]any{
			"item": map[string]any{"id": "500", "kind": "user", "markdown": "other tab prompt", "client_request_id": "crq_other", "created_at_ms": 1},
		}}},
	})
	if h.intVal("window.GoaChat.getState().optimisticItems.length") != 1 {
		t.Fatal("non-matching client_request_id upsert must not prune local optimistic bubble")
	}

	// Matching message.upsert prunes optimistic bubble and renders authoritative item once.
	chatRecv(h, map[string]any{
		"v": 1, "t": "chat.events", "epoch": "epoch_1", "seq": 2,
		"ops": []any{map[string]any{"op": "message.upsert", "data": map[string]any{
			"item": map[string]any{"id": "501", "kind": "user", "markdown": "optimistic prompt", "client_request_id": crid, "created_at_ms": 2},
		}}},
	})
	if h.intVal("window.GoaChat.getState().optimisticItems.length") != 0 {
		t.Fatal("matching message.upsert must prune optimistic bubble")
	}
	if h.intVal(`(function(){ var ol = document.getElementById("gchat-stream"); var n = 0; for (var i=0;i<ol.children.length;i++) if ((ol.children[i].textContent||"").indexOf("optimistic prompt") >= 0) n++; return n; })()`) != 1 {
		t.Fatal("stream must render the prompt exactly once (authoritative item only)")
	}

	// delivered_as steer ack removes optimistic immediately (steering strip takes over).
	h2 := newChatHarness(t)
	h2.bootDriver()
	aid := h2.str(`window.GoaChat._controller.sendAction("prompt.submit", { text: "steer now", mode: "steer" }, { optimistic: { text: "steer now", client_request_id: "crq_steer1", status: "sending" } })`)
	if h2.intVal("window.GoaChat.getState().optimisticItems.length") != 1 {
		t.Fatal("sendAction must push opts.optimistic into state.optimisticItems")
	}
	chatRecv(h2, map[string]any{"v": 1, "t": "chat.ack", "id": aid, "data": map[string]any{"ok": true, "result": map[string]any{"delivered_as": "steer"}}})
	if h2.intVal("window.GoaChat.getState().optimisticItems.length") != 0 {
		t.Fatal("delivered_as != new_turn ack must remove optimistic item immediately")
	}
}

func TestSessionRotatedControllerFlow(t *testing.T) {
	t.Parallel()
	tok := strings.Repeat("77", 32)
	h := newChatWSConnected(t, tok)
	aid, beforeSentCount := setupPreRotationInFlight(t, h)

	chatSendWS(h, map[string]any{
		"v": 1, "t": "session.rotated", "epoch": "ep_new",
		"data": map[string]any{
			"old_session_id": "sess_live_1", "new_session_id": "sess_NEW_2", "new_epoch": "ep_new", "reason": "new",
		},
	})

	checkRotationStateAndDialogReset(t, h, tok)
	if h.intVal("("+wsSentActionsExpr()+").length") < beforeSentCount {
		t.Fatal("sanity")
	}
	if h.intVal(`(function(){ var all = window.__allWSSent; var n = 0; for (var i=0;i<all.length;i++) { var p = all[i].parsed; if (p && p.t==="chat.action" && p.id === "`+aid+`") n++; } return n; })()`) != 1 {
		t.Fatal("unacked outbox prompt must NOT be replayed into the new session on rotation")
	}
	checkRotationLocationAndStorage(t, h)
	checkRotationDraftAndOrphanUI(t, h)
}

func setupPreRotationInFlight(t *testing.T, h *chatClientHarness) (string, int64) {
	t.Helper()
	// Set live composer draft + persisted non-sensitive draft key for old session.
	h.run(`
		document.getElementById("gchat-input").value = "keep my composer draft";
		GoaChat.storage.saveDraft("req_old_draft", "persisted draft body", false);
		window.GoaChat.receiveEnvelope({ v: 1, t: "chat.snapshot", epoch: "ep1", seq: 1, data: {
			session_id: "sess_live_1", epoch: "ep1", seq: 1, items: [{ id: "10", kind: "assistant", markdown: "old answer" }],
			status: {}, model: {}, theme: {}, pending_interactions: [
				{ request_id: "dlg_old", version: 1, kind: "confirm", scope: "session", title: "Old prompt" }
			]
		} });
	`)
	if h.intVal("document.querySelectorAll('dialog[open]').length") < 1 {
		t.Fatal("expected pending interaction dialog open before rotation")
	}
	aid := h.str(`window.GoaChat._controller.sendAction("prompt.submit", { text: "in flight before rotate", mode: "auto" }, { optimistic: { text: "in flight before rotate", status: "sending" } })`)
	beforeSentCount := h.intVal("(" + wsSentActionsExpr() + ").length")
	return aid, beforeSentCount
}

func checkRotationStateAndDialogReset(t *testing.T, h *chatClientHarness, tok string) {
	t.Helper()
	st := h.stateMap()
	if st["epoch"] != "ep_new" || st["sessionId"] != "sess_NEW_2" || st["lastSeq"].(float64) != 0 || st["snapshotLoaded"] != false {
		t.Fatalf("rotation state not reset: epoch=%v session=%v lastSeq=%v", st["epoch"], st["sessionId"], st["lastSeq"])
	}
	if st["clientToken"] != tok {
		t.Fatal("session.rotated on same connection must keep clientToken unchanged")
	}
	if h.intVal("window.GoaChat.getState().outbox.size") != 0 {
		t.Fatal("outbox must be cleared on rotation without replaying old prompts")
	}
	if h.intVal("window.GoaChat.getState().pendingInteractions.size") != 0 {
		t.Fatal("pendingInteractions must be cleared on rotation")
	}
	if h.intVal(`(function(){ var m = window.GoaChat.modal; var n = 0; (m._openRecords||[]).forEach(function(r){ if (r.isBroker && !r.closedHandled && r.dlg && r.dlg.open) n++; }); return n; })()`) != 0 {
		t.Fatal("open broker dialogs must be programmatically closed on rotation")
	}
	// Programmatic close must NOT have sent interaction.respond cancel.
	if h.intVal(`(function(){ var all = window.__allWSSent; var n = 0; for (var i=0;i<all.length;i++) { var p = all[i].parsed; if (p && p.t==="chat.action" && p.data && p.data.kind === "interaction.respond") n++; } return n; })()`) != 0 {
		t.Fatal("programmatic close on rotation must never send interaction.respond cancel")
	}
}

func checkRotationLocationAndStorage(t *testing.T, h *chatClientHarness) {
	t.Helper()
	if h.str("window.location.pathname") != "/s/sess_NEW_2" {
		t.Fatalf("history.replaceState pathname must be /s/<new_session_id>, got %q", h.str("window.location.pathname"))
	}
	if !strings.Contains(h.str("window.location.search"), "ui=chat") || strings.Contains(h.str("window.location.search"), "mode=") {
		t.Fatalf("replaced URL query must set ui=chat and drop mode, got %q", h.str("window.location.search"))
	}
	if h.intVal("window.__historyCalls.length") < 1 || h.intVal("window.__assignCalls.length") != 0 || h.intVal("window.__reloadCount") != 0 {
		t.Fatal("session.rotated must use history.replaceState only (never location.assign or reload)")
	}
	if !h.boolVal(`window.sessionStorage.getItem("goa.chat.draft.req_old_draft") === null`) {
		t.Fatal("persisted draft keys must be cleared on session.rotated")
	}
	if h.str(`window.sessionStorage.getItem("goa.chat.clientId")`) == "" {
		t.Fatal("clientId key in sessionStorage must not be cleared by clearAllDrafts")
	}
}

func checkRotationDraftAndOrphanUI(t *testing.T, h *chatClientHarness) {
	t.Helper()
	if h.str(`window.GoaChat.getState().sessionId`) != "sess_NEW_2" ||
		h.str(`document.body.dataset.session`) != "sess_NEW_2" ||
		h.str(`document.body.getAttribute("data-session")`) != "sess_NEW_2" {
		t.Fatal("body data-session must update on session.rotated")
	}
	if h.str(`document.getElementById("gchat-input").value`) != "keep my composer draft" {
		t.Fatal("live <textarea> draft value must be preserved on session.rotated")
	}
	// Unsent prompt text recoverable via orphanedDrafts card without auto-send.
	if !h.boolVal(`Array.isArray(window.GoaChat.getState().orphanedDrafts) && window.GoaChat.getState().orphanedDrafts.length >= 1`) {
		t.Fatal("rotation should record unsent prompt text in state.orphanedDrafts")
	}
	if h.intVal(`(function(){ var b = document.querySelectorAll("#gchat-orphaned-drafts button"); return b.length; })()`) < 1 {
		t.Fatal("orphaned draft recovery UI must render Copy to composer button")
	}
	// Fresh baseline snapshot of new epoch converges lastSeq to max cut.
	chatSendWS(h, chatSnapshotEnv("sess_NEW_2", "ep_new", 0, []any{map[string]any{"id": "1", "kind": "system", "markdown": "fresh"}}, nil))
	if !h.boolVal("window.GoaChat.getState().snapshotLoaded === true && window.GoaChat.getState().lastSeq === 0") {
		t.Fatal("post-rotation snapshot(seq=0) must load baseline")
	}
}

func TestByeFatalAndReconnectPolicies(t *testing.T) {
	t.Parallel()
	t.Run("bye session ended stops auto-reconnect and sets #gchat-alerts but manual Retry works", checkByeSessionEnded)
	t.Run("bye viewer limit reached stops auto-reconnect without #gchat-alerts", checkByeViewerLimit)
	t.Run("chat.error unsupported_version fatal sets alerts and never reconnects", checkUnsupportedVersionFatal)
	t.Run("close 1006 backoff reconnects and announces reconnecting->live", checkClose1006Reconnect)
	t.Run("close 1000 normal closure does not auto-reconnect", checkClose1000Clean)
}

func checkByeSessionEnded(t *testing.T) {
	tok := strings.Repeat("11", 32)
	h := newChatWSConnected(t, tok)
	chatSendWS(h, map[string]any{
		"v": 1, "t": "chat.bye",
		"data": map[string]any{"reason": "session ended"},
	})
	if !strings.Contains(h.str("document.getElementById('gchat-alerts').textContent"), "Session ended") {
		t.Fatal("chat.bye session ended must write persistent message into #gchat-alerts")
	}
	h.advance(120000)
	if h.intVal("window.__sockets.length") != 1 {
		t.Fatal("chat.bye session ended must never auto-reconnect")
	}
	if !h.boolVal(`(function(){ var b = document.getElementById("gchat-reconnect-retry"); if (!b) return false; b.click(); return true; })()`) {
		t.Fatal("manual Retry button must be present in banner")
	}
	if h.intVal("window.__sockets.length") != 2 {
		t.Fatal("manual Retry click must open a new transport attach")
	}
}

func checkByeViewerLimit(t *testing.T) {
	tok := strings.Repeat("11", 32)
	h := newChatWSConnected(t, tok)
	chatSendWS(h, map[string]any{
		"v": 1, "t": "chat.bye",
		"data": map[string]any{"reason": "viewer limit reached"},
	})
	if h.str("document.getElementById('gchat-alerts').textContent") != "" {
		t.Fatal("viewer limit reached must use banner, not #gchat-alerts")
	}
	if !strings.Contains(h.str("document.getElementById('gchat-notices').textContent"), "Viewer limit reached") {
		t.Fatal("viewer limit reached banner missing from #gchat-notices")
	}
	h.advance(120000)
	if h.intVal("window.__sockets.length") != 1 {
		t.Fatal("viewer limit reached must not auto-reconnect")
	}
}

func checkUnsupportedVersionFatal(t *testing.T) {
	tok := strings.Repeat("11", 32)
	h := newChatWSConnected(t, tok)
	chatSendWS(h, map[string]any{
		"v": 1, "t": "chat.error",
		"data": map[string]any{"code": "unsupported_version", "message": "v2", "fatal": true},
	})
	if !strings.Contains(h.str("document.getElementById('gchat-alerts').textContent"), "Unsupported protocol version") {
		t.Fatal("unsupported_version must set #gchat-alerts")
	}
	h.advance(180000)
	if h.intVal("window.__sockets.length") != 1 || h.intVal("window.__reloadCount") != 0 {
		t.Fatal("unsupported_version fatal must never auto-reconnect or reload")
	}
}

func checkClose1006Reconnect(t *testing.T) {
	tok := strings.Repeat("11", 32)
	h := newChatWSConnected(t, tok)
	h.advance(2000)
	h.run("__closeWS(1006, 'network drop');")
	if h.str("document.getElementById('gchat-announcer').textContent") != "Reconnecting…" {
		t.Fatalf("live->reconnecting must announce 'Reconnecting…', got %q", h.str("document.getElementById('gchat-announcer').textContent"))
	}
	// Exponential backoff opens a new socket; advance up to 30s cap and poll.
	openedNew := false
	for i := 0; i < 40; i++ {
		h.advance(500)
		if h.intVal("window.__sockets.length") >= 2 {
			openedNew = true
			break
		}
	}
	if !openedNew {
		t.Fatal("unexpected close (1006) must schedule backoff reconnect socket")
	}
	h.advance(2000)
	h.run("__openWS(window.__sockets.length - 1);")
	ha := chatHelloAckEnv("sess_live_1", "ep1", strings.Repeat("22", 32), "driver", false, true, 0)
	ha["data"].(map[string]any)["client_id"] = chatTestCID
	chatSendWS(h, ha)
	if h.str("document.getElementById('gchat-announcer').textContent") != "Connected" {
		t.Fatalf("reconnecting->live must announce 'Connected', got %q", h.str("document.getElementById('gchat-announcer').textContent"))
	}
}

func checkClose1000Clean(t *testing.T) {
	tok := strings.Repeat("11", 32)
	h := newChatWSConnected(t, tok)
	h.run("__closeWS(1000, 'clean');")
	h.advance(120000)
	if h.intVal("window.__sockets.length") != 1 {
		t.Fatal("close code 1000 without prior session should still respect clean-close policy")
	}
}

func TestClientTokenHeaderAndMemoryHygiene(t *testing.T) {
	t.Parallel()
	secretTok := "deadbeef" + strings.Repeat("0123456789abcdef", 7) // 64 hex chars
	h := newChatHarness(t)

	// SSE transport delivers hello_ack with token and snapshot.
	sseScript := `
		window.__sse = window.__makePushableSSE();
		window.__fetchHandler = function (url, opts) { return window.__sse.response; };
		window.GoaChat.boot({ transport: "sse" });
	`
	h.run(sseScript)
	// Push hello_ack and snapshot onto pushable SSE stream.
	ha := chatHelloAckEnv("sess_live_1", "ep1", secretTok, "driver", false, false, 0)
	ha["data"].(map[string]any)["client_id"] = chatTestCID
	snap := chatSnapshotEnv("sess_live_1", "ep1", 0, []any{
		map[string]any{"id": "77", "kind": "tool", "tool": map[string]any{
			"tool_call_id": "tc_out", "name": "bash", "status": "ok", "output": "short", "output_truncated": true, "output_total_bytes": 200,
		}},
	}, map[string]any{"oldest_cursor": "cur_older"})
	h.run("window.__sse.push(" + chatMarshalJSON(t, sseDataFrame(t, ha)) + ");")
	h.run("window.__sse.push(" + chatMarshalJSON(t, sseDataFrame(t, snap)) + ");")
	if !h.boolVal("window.GoaChat.getState().clientToken === " + chatMarshalJSON(t, secretTok)) {
		t.Fatal("SSE hello_ack must populate in-memory clientToken")
	}

	// Stub HTTP responses by endpoint so all UI calls settle synchronously.
	installTokenTestHTTPHandler(h)

	h.run(`
		// 1. Mutating action over HTTP (SSE mode -> no WS socket) must send token header.
		window.GoaChat.sendAction("turn.cancel", { reason: "test_http" });
		// 2. ping action must omit token header and body.
		window.GoaChat.sendAction("ping", { client_time_ms: 12345 });
		// 3. chat.resync over HTTP includes SSE token header.
		window.GoaChat._controller.sendResync({ forceSnapshot: true });
		// 4. Upload attachment with FormData stub.
		window.GoaChat.ui.addAttachmentFiles([{ name: "a.png", size: 12, type: "image/png" }]);
		// 5. Completion.
		var inp = document.getElementById("gchat-input");
		inp.value = "/he";
		inp.focus();
		inp.setSelectionRange(3, 3);
		window.GoaChat.ui.sendCompletionRequest(true);
		window.GoaChat.ui.closeCompletion();
		// 6. History.
		window.GoaChat.ui.loadOlderHistory();
		// 7. File preview.
		window.GoaChat.ui.openFilePreview("README.md", 1);
		// 8. Session preview.
		window.GoaChat.ui.openSessionPreview("saved_one");
		// 9. Full tool output.
		window.GoaChat.ui.loadFullToolOutput("77");
	`)

	checkTokenHTTPHeaderMatrix(t, h, secretTok)
	checkSSEFetchTokenHygiene(t, h, secretTok)
	checkTokenMemoryStorageHygiene(t, h, secretTok)
}

type chatTokenHTTPRec struct {
	URL     string            `json:"url"`
	Method  string            `json:"method"`
	Headers map[string]string `json:"headers"`
	Body    any               `json:"body"`
}

func installTokenTestHTTPHandler(h *chatClientHarness) {
	h.run(`
		window.__httpHandler = function (url, opts) {
			var u = String(url);
			if (u.indexOf("/chat/attachments") >= 0) {
				return { ok: true, status: 200, data: { attachment_id: "0123456789abcdef0123456789abcdef", url: "/chat/attachments/0123456789abcdef0123456789abcdef?s=sess_live_1", name: "a.png", mime: "image/png", size_bytes: 12 } };
			}
			if (u.indexOf("/chat/complete") >= 0) {
				var body = JSON.parse(opts.body);
				return { ok: true, status: 200, data: { items: [{ value: "/help", label: "/help" }], replace_from: 0, replace_to: body.cursor_utf16, trigger: "slash", keep_open: false, generation: body.generation, client_seq: body.client_seq } };
			}
			if (u.indexOf("/chat/history") >= 0) {
				return { ok: true, status: 200, data: { items: [], oldest_cursor: "", has_more: false, epoch: window.GoaChat.getState().epoch } };
			}
			if (u.indexOf("/chat/file-preview") >= 0) {
				return { ok: true, status: 200, data: { path: "README.md", name: "README.md", line: 1, start_line: 1, end_line: 2, total_lines: 2, content: "hello", truncated: false, epoch: window.GoaChat.getState().epoch } };
			}
			if (u.indexOf("/chat/session-preview") >= 0) {
				return { ok: true, status: 200, data: { name: "saved_one", title: "Saved", date_ms: 1, event_count: 1, token_total: 5, items: [], total_returned: 0, truncated: false } };
			}
			if (u.indexOf("/output") >= 0) {
				return { ok: true, status: 200, data: { item_id: "77", epoch: window.GoaChat.getState().epoch, offset: 0, total_bytes: 5, text: "full!", next_offset: 5, eof: true } };
			}
			// /chat/actions -> chat.ack envelope
			var env = JSON.parse(opts.body);
			return { ok: true, status: 200, data: { v: 1, t: "chat.ack", id: env.id, data: { ok: true, result: {} } } };
		};
	`)
}

func httpTokenHeader(c chatTokenHTTPRec) string {
	tokHdr := ""
	for k, v := range c.Headers {
		if strings.EqualFold(k, "X-Goa-Client-Token") {
			tokHdr = v
		}
	}
	return tokHdr
}

func isReadOnlyTokenRoute(u string) bool {
	for _, r := range []string{"/chat/complete", "/chat/history", "/chat/file-preview", "/chat/session-preview", "/output"} {
		if strings.Contains(u, r) {
			return true
		}
	}
	return false
}

func checkTokenActionsCall(t *testing.T, c chatTokenHTTPRec, tokHdr, secretTok string, seen map[string]bool) {
	t.Helper()
	var env struct {
		T    string `json:"t"`
		Data struct {
			Kind string `json:"kind"`
		} `json:"data"`
	}
	bodyStr, _ := c.Body.(string)
	_ = json.Unmarshal([]byte(bodyStr), &env)
	if env.T == "chat.resync" {
		if tokHdr != secretTok {
			t.Errorf("HTTP chat.resync must send X-Goa-Client-Token")
		}
	} else if env.Data.Kind == "ping" {
		if tokHdr != "" {
			t.Errorf("HTTP ping must OMIT X-Goa-Client-Token, got %q", tokHdr)
		}
	} else {
		if tokHdr != secretTok {
			t.Errorf("mutating HTTP action kind %q must send X-Goa-Client-Token", env.Data.Kind)
		}
	}
	if strings.Contains(bodyStr, secretTok) {
		t.Errorf("token must NEVER appear inside HTTP action body: %s", bodyStr)
	}
	if strings.Contains(c.URL, secretTok) {
		t.Errorf("token must NEVER appear in action URL")
	}
	seen["actions_seen"] = true
}

func checkTokenUploadCall(t *testing.T, c chatTokenHTTPRec, tokHdr, secretTok string, seen map[string]bool) {
	t.Helper()
	if tokHdr != secretTok {
		t.Errorf("POST /chat/attachments must send X-Goa-Client-Token header")
	}
	if strings.Contains(c.URL, secretTok) {
		t.Errorf("token in attachment URL forbidden")
	}
	if c.Body != nil {
		// FormData parts only carry file bytes/name, not token.
		b, _ := json.Marshal(c.Body)
		if strings.Contains(string(b), secretTok) {
			t.Errorf("token inside multipart form body forbidden")
		}
	}
	seen["upload_seen"] = true
}

func checkTokenHTTPHeaderMatrix(t *testing.T, h *chatClientHarness, secretTok string) {
	t.Helper()
	var calls []chatTokenHTTPRec
	h.jsonInto("window.__httpCalls", &calls)
	if len(calls) < 8 {
		t.Fatalf("expected >=8 HTTP calls recorded, got %d", len(calls))
	}

	wantTokenByKind := map[string]bool{}
	for _, c := range calls {
		tokHdr := httpTokenHeader(c)
		switch {
		case strings.Contains(c.URL, "/chat/actions"):
			checkTokenActionsCall(t, c, tokHdr, secretTok, wantTokenByKind)
		case strings.Contains(c.URL, "/chat/attachments"):
			checkTokenUploadCall(t, c, tokHdr, secretTok, wantTokenByKind)
		case isReadOnlyTokenRoute(c.URL):
			if tokHdr != "" {
				t.Errorf("read-only route %s must NOT send X-Goa-Client-Token header (got %q)", c.URL, tokHdr)
			}
		}
	}
	if !wantTokenByKind["actions_seen"] || !wantTokenByKind["upload_seen"] {
		t.Fatalf("test did not exercise both actions and upload routes: %+v", wantTokenByKind)
	}
}

func checkSSEFetchTokenHygiene(t *testing.T, h *chatClientHarness, secretTok string) {
	t.Helper()
	// Verify SSE /events fetch never carried token in URL or headers.
	var fetchCalls []struct {
		URL  string         `json:"url"`
		Opts map[string]any `json:"opts"`
	}
	h.jsonInto("window.__fetchCalls", &fetchCalls)
	sseFetchSeen := false
	for _, fc := range fetchCalls {
		if strings.Contains(fc.URL, "/events") {
			sseFetchSeen = true
			if strings.Contains(fc.URL, secretTok) || strings.Contains(chatMarshalJSON(t, fc.Opts), secretTok) {
				t.Fatal("SSE /events URL or options contain client_token — forbidden")
			}
			if !strings.Contains(fc.URL, "plane=chat") || !strings.Contains(fc.URL, "ci=") {
				t.Fatalf("SSE /events URL missing plane=chat or ci params: %s", fc.URL)
			}
		}
	}
	if !sseFetchSeen {
		t.Fatal("expected SSE /events fetch call")
	}
}

func checkTokenMemoryStorageHygiene(t *testing.T, h *chatClientHarness, secretTok string) {
	t.Helper()
	// Diagnostics modal shows only hasClientToken boolean, never token string.
	h.run(`window.GoaChat.modal.openDiagnostics(window.GoaChat._controller.ctx);`)
	diagText := h.str(`(function(){ var ds = document.querySelectorAll("dialog"); var s = ""; for (var i=0;i<ds.length;i++) s += ds[i].textContent + " "; return s; })()`)
	if strings.Contains(diagText, secretTok) {
		t.Fatal("Diagnostics dialog leaked raw client_token text")
	}
	if !strings.Contains(diagText, "true") && !strings.Contains(strings.ToLower(diagText), "token") {
		t.Fatalf("Diagnostics dialog should display token presence indicator, got %q", diagText)
	}
	h.run("window.GoaChat.modal.closeAllDialogs();")

	// Token never in storage, cookie, location, or any DOM attribute.
	dumpStr := h.str("JSON.stringify(__dumpStorage())")
	if strings.Contains(dumpStr, secretTok) {
		t.Fatal("client_token leaked into localStorage/sessionStorage")
	}
	if strings.Contains(h.str("document.cookie || ''"), secretTok) || strings.Contains(h.str("location.href"), secretTok) {
		t.Fatal("client_token leaked into cookie or location")
	}
	leakInAttrs := h.boolVal(`(function(){
		var all = document.querySelectorAll("*");
		for (var i = 0; i < all.length; i++) {
			var names = all[i].getAttributeNames();
			for (var j = 0; j < names.length; j++) {
				var v = all[i].getAttribute(names[j]) || "";
				if (v.indexOf("` + secretTok + `") >= 0) return true;
			}
		}
		return false;
	})()`)
	if leakInAttrs {
		t.Fatal("client_token leaked into a DOM attribute")
	}
}

func sseDataFrame(t *testing.T, env any) string {
	return "data: " + chatMarshalJSON(t, env) + "\n\n"
}

func TestClientTokenInvalid401SingleReconnectNoLoop(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	// Force HTTP action path without WS open: boot without autoConnect, set driver state via bootDriver.
	h.bootDriver()
	// Give the client a clientToken via hello_ack (bootDriver already sets one).
	socksBefore := h.intVal("window.__sockets.length")

	// First invalid-token ack (HTTP ack) triggers one reconnect.
	aid1 := h.str(`window.GoaChat.sendAction("prompt.submit", { text: "x" }, { clientRequestId: "crq_11111111111111111111111111111111" })`)
	chatRecv(h, map[string]any{
		"v": 1, "t": "chat.ack", "id": aid1,
		"data": map[string]any{"ok": false, "code": "client_token_invalid", "message": "token detached"},
	})
	// Second real outbox action also rejected with client_token_invalid before hello_ack must NOT loop reconnects.
	aid2 := h.str(`window.GoaChat.sendAction("prompt.submit", { text: "y" }, { clientRequestId: "crq_22222222222222222222222222222222" })`)
	chatRecv(h, map[string]any{
		"v": 1, "t": "chat.ack", "id": aid2,
		"data": map[string]any{"ok": false, "code": "client_token_invalid", "message": "token detached"},
	})
	h.advance(1000)
	socksAfter := h.intVal("window.__sockets.length")
	if socksAfter != socksBefore+1 {
		t.Fatalf("client_token_invalid reconnect must happen once and never loop (before=%d after=%d)", socksBefore, socksAfter)
	}
}

func TestHTTPActionEnvelopeAndSSEToHTTPResync(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	h.run(`
		window.__httpHandler = function (url, opts) {
			return { ok: true, status: 200, data: { v: 1, t: "chat.ack", id: "act_fixed_http", data: { ok: true, result: {} } } };
		};
	`)
	// Boot transport is not connected (bootDriver used autoConnect:false) and no ws reference -> HTTP path.
	h.run(`window.__id = window.GoaChat.sendAction("prompt.submit", { text: "via http", mode: "auto" });`)
	id := h.str("window.__id")
	// Force HTTP response envelope ID to match our actual outbox action ID by re-running with handler echoing request id.
	h.run(`
		window.__httpHandler = function (url, opts) {
			var e = JSON.parse(opts.body);
			return { ok: true, status: 200, data: { v: 1, t: "chat.ack", id: e.id, data: { ok: true, result: { delivered_as: "new_turn" } } } };
		};
		window.__id2 = window.GoaChat.sendAction("prompt.submit", { text: "via http 2", mode: "auto" });
	`)
	id2 := h.str("window.__id2")
	if id2 == "" || id2 == id {
		t.Fatalf("expected fresh distinct action id %q vs %q", id2, id)
	}
	if h.intVal(`(function(){ var m = window.GoaChat.getState().outbox; return m.has("`+id2+`") ? 1 : 0; })()`) != 0 {
		t.Fatal("HTTP chat.ack envelope body must be correlated by top-level Envelope.ID and remove entry from outbox")
	}
}
