// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"testing"
)

func TestOptimisticPromptWithoutServerCorrelationIsPruned(t *testing.T) {
	t.Parallel()
	t.Run("TextMatchWithoutServerCorrelation", subtestOptimisticTextMatchWithoutCorrelation)
	t.Run("ClockSkewAndUserKindGuards", subtestOptimisticPruneClockSkewAndKindGuards)
	t.Run("IdenticalPromptsConsumeCanonicalOneToOne", subtestOptimisticIdenticalPromptsOneToOne)
	t.Run("RequestIDPriorityAcrossSnapshotAndReset", subtestOptimisticRequestIDPrioritySnapshotAndReset)
}

func subtestOptimisticTextMatchWithoutCorrelation(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;
  window.__advance(1000);
  var sendClock = G._clock.now();
  var input = doc.getElementById("gchat-input");
  input.value = "steered prompt without meta";
  input.setSelectionRange(input.value.length, input.value.length);
  var aid = G.ui.submitComposer();
  if (!aid) return T.fail("submitComposer did not enqueue");
  var opts = G.getState().optimisticItems;
  if (opts.length !== 1) return T.fail("expected 1 optimistic item, got " + opts.length);
  if (opts[0].created_at_ms !== sendClock) {
    return T.fail("optimistic created_at_ms " + opts[0].created_at_ms + " != send clock " + sendClock);
  }
  if (!doc.querySelector("#gchat-stream li.gchat-opt")) return T.fail("optimistic bubble not rendered");

  // Ack with delivered_as new_turn keeps optimistic until canonical user arrives.
  T.ack(aid, { ok: true, result: { accepted: true, delivered_as: "new_turn" } });
  if (G.getState().optimisticItems.length !== 1) return T.fail("new_turn ack must keep optimistic until canonical arrives");

  window.__advance(1200);
  var canonicalMS = G._clock.now();
  // Canonical user item has NO client_request_id (steer / promoted queue path) and padded text.
  T.batch("message.upsert", { item: {
    id: "cu1", kind: "user", markdown: "  steered prompt without meta  ", created_at_ms: canonicalMS
  } });
  T.batch("message.upsert", { item: {
    id: "ca1", kind: "assistant", markdown: "assistant reply", created_at_ms: canonicalMS + 50
  } });

  if (G.getState().optimisticItems.length !== 0) return T.fail("optimistic item was not pruned by canonical user text match");
  if (doc.querySelectorAll("#gchat-stream li.gchat-opt").length !== 0) return T.fail("optimistic <li> still in DOM");
  var ol = doc.getElementById("gchat-stream");
  var ids = [];
  for (var i = 0; i < ol.children.length; i++) ids.push(ol.children[i].getAttribute("data-item-id"));
  if (ids.join(",") !== "cu1,ca1") return T.fail("canonical user must precede assistant, got order " + ids.join(","));
  var count = 0;
  for (i = 0; i < ol.children.length; i++) {
    if ((ol.children[i].textContent || "").indexOf("steered prompt without meta") !== -1) count++;
  }
  if (count !== 1) return T.fail("prompt must render exactly once, got " + count);
  return T.ok();
`)
}

func subtestOptimisticPruneClockSkewAndKindGuards(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t;
  function submit(text) {
    var input = document.getElementById("gchat-input");
    input.value = text;
    input.setSelectionRange(input.value.length, input.value.length);
    return G.ui.submitComposer();
  }
  window.__advance(100000);
  var t0 = G._clock.now();
  submit("same words");
  if (G.getState().optimisticItems.length !== 1) return T.fail("setup: expected one optimistic");

  // Older than 15s clock-skew window: must NOT prune.
  T.batch("message.upsert", { item: { id: "old1", kind: "user", markdown: "same words", created_at_ms: t0 - 60000 } });
  if (G.getState().optimisticItems.length !== 1) return T.fail("stale canonical user (60s older) must not prune fresh optimistic");

  // Assistant item with identical text must NEVER prune a user optimistic prompt.
  T.batch("message.upsert", { item: { id: "as1", kind: "assistant", markdown: "same words", created_at_ms: t0 + 1000 } });
  if (G.getState().optimisticItems.length !== 1) return T.fail("assistant item must never prune user optimistic prompt");

  // Within 15s clock skew tolerance (10s older) and trimmed match: must prune.
  T.batch("message.upsert", { item: { id: "skew1", kind: "user", markdown: " same words\n", created_at_ms: t0 - 10000 } });
  if (G.getState().optimisticItems.length !== 0) return T.fail("canonical user within 15s skew window must prune optimistic");

  // Missing canonical timestamp is accepted on exact trimmed text match.
  submit("no ts canonical");
  T.batch("message.upsert", { item: { id: "nots1", kind: "user", markdown: "no ts canonical" } });
  if (G.getState().optimisticItems.length !== 0) return T.fail("canonical user without created_at_ms must prune matching optimistic");

  // Empty optimistic text must never text-match.
  submit("   ");
  if (G.getState().optimisticItems.length !== 0) {
    // Whitespace-only composer may be rejected; if accepted it must not text-prune on empty canonical.
    T.batch("message.upsert", { item: { id: "empty1", kind: "user", markdown: "" } });
    if (G.getState().optimisticItems.length === 0) return T.fail("empty text must never cross-cancel");
  }
  return T.ok();
`)
}

func subtestOptimisticIdenticalPromptsOneToOne(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;
  function submit(text) {
    var input = doc.getElementById("gchat-input");
    input.value = text;
    input.setSelectionRange(input.value.length, input.value.length);
    return G.ui.submitComposer();
  }
  submit("repeat me");
  window.__advance(200);
  submit("repeat me");
  if (G.getState().optimisticItems.length !== 2) return T.fail("setup: expected two identical optimistic prompts");

  // A snapshot containing only ONE canonical user message must consume only ONE optimistic.
  var base = G._clock.now();
  G.receiveEnvelope({
    v: 1, t: "chat.snapshot", epoch: G.getState().epoch, seq: G.getState().lastSeq,
    data: {
      session_id: G.getState().sessionId, epoch: G.getState().epoch, seq: G.getState().lastSeq,
      items: [{ id: "c-first", kind: "user", markdown: "repeat me", created_at_ms: base }],
      status: {}, model: {}, available_models: [], thinking_levels: [],
      mode: "normal", autonomy: "manual", active_goal: null,
      steering: [], followups: [], steer_targets: [{ name: "main", role: "main", status: "main" }],
      pending_interactions: [], sessions: [], branches: [],
      theme: { mode: "dark", vars: {} }, plugin_hotkeys: [], recent_modals: []
    }
  });
  if (G.getState().optimisticItems.length !== 1) {
    return T.fail("one canonical user must consume at most one identical optimistic, got " + G.getState().optimisticItems.length);
  }
  if (doc.querySelectorAll("#gchat-stream li.gchat-opt").length !== 1) {
    return T.fail("expected one remaining optimistic <li> after partial multiset prune");
  }

  // A single message.upsert consumes the remaining one.
  T.batch("message.upsert", { item: { id: "c-second", kind: "user", markdown: "repeat me", created_at_ms: base + 100 } });
  if (G.getState().optimisticItems.length !== 0 || doc.querySelectorAll("#gchat-stream li.gchat-opt").length !== 0) {
    return T.fail("second canonical user must prune second optimistic prompt");
  }
  var ol = doc.getElementById("gchat-stream");
  var ids = [];
  for (var i = 0; i < ol.children.length; i++) ids.push(ol.children[i].getAttribute("data-item-id"));
  if (ids.join(",") !== "c-first,c-second") return T.fail("two canonical prompts must remain once each, got " + ids.join(","));
  return T.ok();
`)
}

func subtestOptimisticRequestIDPrioritySnapshotAndReset(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t;
  var t0 = G._clock.now() + 50000;
  G._controller.sendAction("prompt.submit", { text: "alpha" }, {
    clientRequestId: "crq_1", optimistic: { text: "alpha", client_request_id: "crq_1", created_at_ms: t0, status: "sending" }
  });
  G._controller.sendAction("prompt.submit", { text: "beta" }, {
    clientRequestId: "crq_2", optimistic: { text: "beta", client_request_id: "crq_2", created_at_ms: t0, status: "sending" }
  });
  if (G.getState().optimisticItems.length !== 2) return T.fail("setup: expected two optimistic items");

  // Canonical h1 carries crq_2 (must match opt beta first, not opt alpha via text!).
  G.receiveEnvelope({
    v: 1, t: "chat.snapshot", epoch: G.getState().epoch, seq: G.getState().lastSeq,
    data: {
      session_id: G.getState().sessionId, epoch: G.getState().epoch, seq: G.getState().lastSeq,
      items: [{ id: "h1", kind: "user", markdown: "alpha", client_request_id: "crq_2", created_at_ms: t0 + 10 }],
      status: {}, model: {}, available_models: [], thinking_levels: [],
      mode: "normal", autonomy: "manual", active_goal: null,
      steering: [], followups: [], steer_targets: [{ name: "main", role: "main", status: "main" }],
      pending_interactions: [], sessions: [], branches: [],
      theme: { mode: "dark", vars: {} }, plugin_hotkeys: [], recent_modals: []
    }
  });
  var rem = G.getState().optimisticItems;
  if (rem.length !== 1 || rem[0].client_request_id !== "crq_1") {
    return T.fail("client_request_id pass must run before text pass so crq_1 remains, got " + JSON.stringify(rem));
  }

  // history.reset (non-clearing reason) must apply multiset text matching too.
  T.batch("history.reset", {
    reason: "compact", oldest_cursor: "cur-h2",
    items: [{ id: "h2", kind: "user", markdown: " alpha ", created_at_ms: t0 + 500 }]
  });
  if (G.getState().optimisticItems.length !== 0) {
    return T.fail("history.reset must prune remaining optimistic via text match, got " + G.getState().optimisticItems.length);
  }
  return T.ok();
`)
}

func TestOptimisticBubbleOrdersByCreatedTimeUntilCanonicalArrival(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;
  function order() {
    var ol = doc.getElementById("gchat-stream");
    var out = [];
    for (var i = 0; i < ol.children.length; i++) out.push(ol.children[i].getAttribute("data-item-id"));
    return out.join(",");
  }
  window.__advance(100000);
  var t0 = G._clock.now() - 60000;

  T.batch("message.upsert", { item: {
    id: "u-old", kind: "user", markdown: "earlier question", created_at_ms: t0
  } });
  T.batch("message.upsert", { item: {
    id: "a-later", kind: "assistant", markdown: "assistant output after gap", created_at_ms: t0 + 60000
  } });
  T.batch("message.upsert", { item: {
    id: "tl-later", kind: "tool", created_at_ms: t0 + 120000,
    tool: { tool_call_id: "tc-later", name: "bash", status: "ok", args: "{}", output: "done" }
  } });

  // Optimistic bubble created at t0 + 15000 (before assistant/tool output that arrived above it).
  var aid = G._controller.sendAction("prompt.submit", { text: "stuck prompt", mode: "auto" }, {
    clientRequestId: "crq_stuck",
    optimistic: { text: "stuck prompt", status: "sending", created_at_ms: t0 + 15000 }
  });
  if (!aid) return T.fail("sendAction failed");
  // Second optimistic created at t0 + 30000 (between first optimistic and a-later), pushed after.
  G._controller.sendAction("prompt.submit", { text: "second pending", mode: "auto" }, {
    clientRequestId: "crq_second",
    optimistic: { text: "second pending", status: "sending", created_at_ms: t0 + 30000 }
  });

  var wantBeforeNewArrivals = "u-old,opt_crq_stuck,opt_crq_second,a-later,tl-later";
  if (order() !== wantBeforeNewArrivals) {
    return T.fail("optimistic bubbles must sit by created_at_ms among canonical items: got " + order() + " want " + wantBeforeNewArrivals);
  }
  var optLi = doc.querySelector('#gchat-stream li[data-item-id="opt_crq_stuck"]');
  var timeEl = optLi && optLi.querySelector("time.gchat-msg-time");
  if (!timeEl || timeEl.getAttribute("datetime") !== new Date(t0 + 15000).toISOString()) {
    return T.fail("optimistic <time> must reflect its created_at_ms");
  }

  // Newer canonical output arriving now must appear BELOW both pending bubbles, reusing their <li> nodes.
  T.batch("message.upsert", { item: {
    id: "a-newer", kind: "assistant", markdown: "newer assistant reply", created_at_ms: t0 + 180000
  } });
  if (order() !== "u-old,opt_crq_stuck,opt_crq_second,a-later,tl-later,a-newer") {
    return T.fail("newer assistant content must land below pending bubbles: " + order());
  }
  if (doc.querySelector('#gchat-stream li[data-item-id="opt_crq_stuck"]') !== optLi) {
    return T.fail("reordering must reuse existing optimistic <li> node");
  }

  // Failure keeps chronological position (and retry/dismiss UI) rather than pinning to bottom.
  T.ack(aid, { ok: false, code: "turn_busy", message: "turn busy" });
  optLi = doc.querySelector('#gchat-stream li[data-item-id="opt_crq_stuck"]');
  if (!optLi || !optLi.classList.contains("gchat-opt-failed")) return T.fail("failed optimistic must render failed state");
  if (order() !== "u-old,opt_crq_stuck,opt_crq_second,a-later,tl-later,a-newer") {
    return T.fail("failed optimistic must remain ordered by created_at_ms: " + order());
  }
  if (!optLi.querySelector(".gchat-opt-error")) return T.fail("failed optimistic error UI missing");

  // Equal timestamps tiebreak after canonical items at that timestamp.
  G._controller.sendAction("prompt.submit", { text: "tie prompt", mode: "auto" }, {
    clientRequestId: "crq_tie",
    optimistic: { text: "tie prompt", status: "sending", created_at_ms: t0 }
  });
  if (order() !== "u-old,opt_crq_tie,opt_crq_stuck,opt_crq_second,a-later,tl-later,a-newer") {
    return T.fail("equal-timestamp optimistic must tiebreak after canonical item: " + order());
  }
  return T.ok();
`)
}
