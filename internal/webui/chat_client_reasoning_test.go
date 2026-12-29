// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"testing"
)

func TestReasoningDisclosureActiveSettled(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;

  function itemNode(id) {
    var list = doc.querySelectorAll('#gchat-stream li[data-item-id="' + id + '"]');
    return list.length === 1 ? list[0] : null;
  }
  function thinkingNodes(id) {
    var li = itemNode(id);
    return li ? li.querySelectorAll("details.gchat-thinking") : [];
  }
  function upsert(item) { T.batch("message.upsert", { item: item }); }

  upsert({
    id: "r1", kind: "assistant", markdown: "", thinking: "Weighing options",
    streaming: true, turn_id: "t1"
  });
  var ds = thinkingNodes("r1");
  if (ds.length !== 1) return T.fail("active reasoning must render exactly one disclosure, got " + ds.length);
  var d = ds[0];
  if (d.open !== true) return T.fail("active reasoning disclosure must start open");
  if (d.getAttribute("data-disclosure-key") !== "r1:reasoning") {
    return T.fail("reasoning disclosure key wrong: " + d.getAttribute("data-disclosure-key"));
  }
  var s = d.querySelector("summary");
  var sl = s && s.querySelector(".gchat-thinking-label");
  if (!s || !sl || sl.textContent !== "Think…") return T.fail("active summary must be Think…, got: " + (sl && sl.textContent));
  if ((d.textContent || "").indexOf("Weighing options") === -1) return T.fail("active reasoning body missing source text");
  if (sl.textContent !== "Think…") return T.fail("active reasoning must not show invented elapsed time");

  // Streaming reasoning append keeps the same single card, open and live.
  T.batch("message.append", { item_id: "r1", from: 16, text: " further", field: "thinking" });
  ds = thinkingNodes("r1");
  if (ds.length !== 1) return T.fail("reasoning append must not create a second card, got " + ds.length);
  if (ds[0].open !== true) return T.fail("streaming append must keep active reasoning open");
  if ((ds[0].textContent || "").indexOf("Weighing options further") === -1) return T.fail("reasoning append text missing");
  if (ds[0].querySelector("summary").querySelector(".gchat-thinking-label").textContent !== "Think…") return T.fail("streaming append changed summary");

  // Settle the turn: one card remains, collapses, summary becomes Think.
  T.batch("turn.finished", { turn_id: "t1", status: "ok" });
  ds = thinkingNodes("r1");
  if (ds.length !== 1) return T.fail("settling must not duplicate reasoning cards, got " + ds.length);
  d = ds[0];
  if (d.open !== false) return T.fail("settled reasoning must collapse by default");
  s = d.querySelector("summary");
  sl = s && s.querySelector(".gchat-thinking-label");
  if (!s || !sl || sl.textContent !== "Think") return T.fail("settled summary must be Think, got: " + (sl && sl.textContent));
  if (!s.querySelector(".gchat-preview")) return T.fail("settled summary must carry .gchat-preview span");
  if ((d.textContent || "").indexOf("Weighing options further") === -1) return T.fail("settled reasoning lost body text");

  // User expands after completion; a re-render preserves open state and focus.
  d.open = true;
  s.focus();
  upsert({
    id: "r1", kind: "assistant", markdown: "answer", thinking: "Weighing options further",
    streaming: false, turn_id: "t1"
  });
  ds = thinkingNodes("r1");
  if (ds.length !== 1) return T.fail("update must keep one reasoning card, got " + ds.length);
  d = ds[0];
  if (d.open !== true) return T.fail("user-expanded settled reasoning must stay open across re-render");
  if ((d.textContent || "").indexOf("Weighing options further") === -1) return T.fail("re-render lost reasoning text");
  if ((itemNode("r1").textContent || "").indexOf("answer") === -1) return T.fail("assistant answer missing after update");
  s = d.querySelector("summary");
  if (doc.activeElement !== s) return T.fail("re-render must preserve focus on reasoning summary");

  // A second card must not inherit the first card's open state.
  upsert({ id: "r2", kind: "assistant", markdown: "other", thinking: "Second thought", turn_id: "t2" });
  var d2 = thinkingNodes("r2")[0];
  if (!d2) return T.fail("second reasoning card missing");
  if (d2.open !== false) return T.fail("new settled card must default collapsed, not inherit neighboring open state");
  if (thinkingNodes("r1")[0].open !== true) return T.fail("first card open state changed when second card appeared");
  return T.ok();
`)
}

func TestReasoningShowThinkingVisibility(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;

  function itemNode(id) {
    var list = doc.querySelectorAll('#gchat-stream li[data-item-id="' + id + '"]');
    return list.length === 1 ? list[0] : null;
  }
  function detailsOf(id) {
    var li = itemNode(id);
    return li ? li.querySelectorAll("details.gchat-thinking") : [];
  }
  function upsert(item) { T.batch("message.upsert", { item: item }); }

  upsert({
    id: "v1", kind: "assistant", markdown: "", thinking: "secret plan",
    streaming: true, turn_id: "tv1"
  });
  var d = detailsOf("v1")[0];
  if (!d) return T.fail("expected reasoning disclosure");
  if (U.getShowThinking() !== true) return T.fail("Show reasoning default must be on");
  var summary = d.querySelector("summary");
  summary.focus();
  if (doc.activeElement !== summary) return T.fail("focus setup failed");

  // Toggle off during streaming: hidden, text preserved, focus leaves, open preserved.
  if (U.setShowThinking(false) !== false) return T.fail("setShowThinking(false) must return false");
  if (U.getShowThinking() !== false) return T.fail("Show reasoning preference must read false");
  if (window.localStorage.getItem("goa.chat.showThinking") !== "0") {
    return T.fail("showThinking pref must persist as '0', got " + window.localStorage.getItem("goa.chat.showThinking"));
  }
  d = detailsOf("v1")[0];
  if (!d.hidden || d.getAttribute("hidden") === null) return T.fail("hidden reasoning must carry hidden attribute");
  if (d.open !== true) return T.fail("hiding must preserve prior disclosure open state");
  if (d.contains(doc.activeElement)) return T.fail("focus must not remain inside a hidden reasoning region");
  if (G.getState().itemsByID.get("v1").thinking !== "secret plan") {
    return T.fail("hiding must not delete reasoning source text from state");
  }
  if ((d.textContent || "").indexOf("secret plan") === -1) return T.fail("hiding must not clear stored reasoning DOM text");
  if (T.actionsOf("thinking.set").length !== 0) return T.fail("Show reasoning toggle must never send thinking.set");

  // Toggle back on: visible, prior open state and summary restored.
  if (U.setShowThinking(true) !== true) return T.fail("setShowThinking(true) must return true");
  if (window.localStorage.getItem("goa.chat.showThinking") !== "1") return T.fail("showThinking pref must persist as '1'");
  d = detailsOf("v1")[0];
  if (d.hidden || d.hasAttribute("hidden")) return T.fail("shown reasoning must not carry hidden attribute");
  if (d.open !== true) return T.fail("re-showing reasoning must restore prior open state");
  if (d.querySelector("summary").querySelector(".gchat-thinking-label").textContent !== "Think…") return T.fail("active summary changed after toggling visibility");

  // Settle; settle collapses. User opens; off/on must restore that per-card disclosure.
  T.batch("turn.finished", { turn_id: "tv1", status: "ok" });
  d = detailsOf("v1")[0];
  if (d.open !== false) return T.fail("settling while visible must collapse reasoning");
  d.open = true;
  U.setShowThinking(false);
  d = detailsOf("v1")[0];
  if (!d.hidden || d.open !== true) return T.fail("hiding settled open reasoning must keep it open");
  U.setShowThinking(true);
  d = detailsOf("v1")[0];
  if (d.hidden || d.open !== true) return T.fail("re-showing must restore settled card open state");

  // Two cards keep independent disclosures across visibility toggles.
  upsert({ id: "v2", kind: "assistant", markdown: "", thinking: "second plan", turn_id: "tv2" });
  var d2 = detailsOf("v2")[0];
  if (!d2 || d2.open !== false) return T.fail("second card must default collapsed");
  U.setShowThinking(false);
  d = detailsOf("v1")[0];
  d2 = detailsOf("v2")[0];
  if (!d.hidden || !d2.hidden) return T.fail("both reasoning regions must hide");
  if (d.open !== true || d2.open !== false) return T.fail("independent open states lost while hidden");
  U.setShowThinking(true);
  d = detailsOf("v1")[0];
  d2 = detailsOf("v2")[0];
  if (d.open !== true || d2.open !== false) return T.fail("independent open states lost after re-show");

  if (T.actionsOf("thinking.set").length !== 0) return T.fail("visibility toggles must never mutate model thinking level");
  return T.ok();
`)
}

func TestReasoningPreferredHiddenOnBoot(t *testing.T) {
	t.Parallel()
	cfg := defaultChatHarnessConfig()
	cfg.LocalStorage = map[string]string{"goa.chat.showThinking": "0"}
	h := newChatHarnessWith(t, cfg)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, doc = window.document;
  if (U.getShowThinking() !== false) return { ok: false, msg: "stored off preference must read false" };
  window.__t.batch("message.upsert", { item: {
    id: "p1", kind: "assistant", markdown: "", thinking: "stored off thought",
    streaming: true, turn_id: "tp1"
  } });
  var li = doc.querySelector('#gchat-stream li[data-item-id="p1"]');
  var d = li ? li.querySelector("details.gchat-thinking") : null;
  if (!d) return { ok: false, msg: "reasoning card missing with stored off preference" };
  if (!d.hidden) return { ok: false, msg: "stored off preference must render reasoning hidden" };
  if (d.open !== true) return { ok: false, msg: "hidden active reasoning should retain its open state internally" };
  return { ok: true };
`)
}

func TestReasoningAbsentEmptyWhitespaceAndError(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;

  function itemNode(id) {
    var list = doc.querySelectorAll('#gchat-stream li[data-item-id="' + id + '"]');
    return list.length === 1 ? list[0] : null;
  }
  function detailsOf(id) {
    var li = itemNode(id);
    return li ? li.querySelectorAll("details.gchat-thinking") : [];
  }
  function upsert(item) { T.batch("message.upsert", { item: item }); }

  // Assistant reasoning matrix.
  upsert({ id: "n1", kind: "assistant", markdown: "answer" });
  upsert({ id: "n2", kind: "assistant", markdown: "answer", thinking: "" });
  upsert({ id: "n3", kind: "assistant", markdown: "answer", thinking: "  \n\t " });
  upsert({ id: "n4", kind: "assistant", markdown: "answer", thinking: "normal thought" });
  upsert({ id: "n5", kind: "assistant", markdown: "", thinking: "error thought", error_text: "boom" });

  var ids = ["n1", "n2", "n3"];
  for (var i = 0; i < ids.length; i++) {
    if (detailsOf(ids[i]).length !== 0) return T.fail("absent/empty/whitespace reasoning must not create disclosure for " + ids[i]);
  }
  var d4 = detailsOf("n4")[0];
  if (!d4) return T.fail("normal settled reasoning must create a disclosure");
  if (d4.open !== false) return T.fail("settled reasoning should default collapsed");
  if (d4.querySelector("summary").querySelector(".gchat-thinking-label").textContent !== "Think") return T.fail("settled summary must be Think");
  if ((d4.textContent || "").indexOf("normal thought") === -1) return T.fail("normal reasoning body missing");

  var d5s = detailsOf("n5");
  if (d5s.length !== 1) return T.fail("error reasoning must create exactly one disclosure, got " + d5s.length);
  if ((d5s[0].textContent || "").indexOf("error thought") === -1) return T.fail("error reasoning text missing");
  var banners = itemNode("n5").querySelectorAll(".gchat-banner-error");
  if (banners.length !== 1 || banners[0].textContent !== "boom") return T.fail("error reasoning must keep safe error banner");

  // Standalone thinking cards.
  upsert({ id: "s1", kind: "thinking", thinking: "" });
  upsert({ id: "s2", kind: "thinking", thinking: " \n " });
  upsert({ id: "s3", kind: "thinking", thinking: "activity text" });
  upsert({ id: "s4", kind: "thinking", thinking: "live activity", streaming: true });

  if (detailsOf("s1").length !== 0 || detailsOf("s2").length !== 0) {
    return T.fail("empty/whitespace standalone thinking must not create separate disclosures");
  }
  // s1..s4 form one adjacent standalone run; non-blank segments coalesce into one
  // card keyed by the first non-blank id (s3) and streaming iff any segment streams.
  if (doc.querySelectorAll('#gchat-stream li[data-item-id="s4"]').length !== 0) {
    return T.fail("adjacent standalone thinking s4 must coalesce into s3, not a second <li>");
  }
  var d3s = detailsOf("s3");
  if (d3s.length !== 1) return T.fail("adjacent standalone thinking must render one merged disclosure, got " + d3s.length);
  var d4a = d3s[0];
  if (d4a.open !== true) return T.fail("active merged standalone thinking must start open");
  if (d4a.querySelector("summary").querySelector(".gchat-thinking-label").textContent !== "Think…") return T.fail("active merged standalone thinking summary wrong");
  var preMerged = d4a.querySelector("pre");
  if (!preMerged || preMerged.textContent !== "activity text\n\nlive activity") {
    return T.fail("merged standalone body must join non-blank segments in order: " + (preMerged && preMerged.textContent));
  }
  upsert({ id: "s4", kind: "thinking", thinking: "live activity", streaming: false });
  var d3Settled = detailsOf("s3")[0];
  if (!d3Settled || d3Settled.getAttribute("data-streaming") !== "0" ||
      d3Settled.querySelector(".gchat-thinking-label").textContent !== "Think") {
    return T.fail("merged standalone must settle to Think once all segments settle");
  }

  // No reasoning detail may be empty, and hiding removes all from accessible focus order.
  var all = doc.querySelectorAll("#gchat-stream details.gchat-thinking");
  for (var j = 0; j < all.length; j++) {
    if ((all[j].textContent || "").replace(/\s+/g, "").length === 0) return T.fail("rendered empty disclosure");
  }
  U.setShowThinking(false);
  all = doc.querySelectorAll("#gchat-stream details.gchat-thinking");
  for (var k = 0; k < all.length; k++) {
    if (!all[k].hidden) return T.fail("hidden toggle must hide every rendered reasoning region");
    var focusables = all[k].querySelectorAll("summary,a,button,input,select,textarea");
    for (var f = 0; f < focusables.length; f++) {
      var node = focusables[f];
      if (node.closest("[hidden]") === null) return T.fail("focusable descendant escaped hidden reasoning region");
    }
  }
  U.setShowThinking(true);
  return T.ok();
`)
}

func TestReasoningDisclosureKeysIndependentAcrossReorderPrependAppend(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	thinkingA := "thought a"
	thinkingB := "thought b"
	chatRecv(h, chatSnapshotEnv("sess_live_1", "epoch_1", 0, []any{
		map[string]any{"id": "a", "kind": "assistant", "markdown": "a0", "thinking": thinkingA, "turn_id": "ta"},
		map[string]any{"id": "b", "kind": "assistant", "markdown": "b0", "thinking": thinkingB, "turn_id": "tb"},
	}, map[string]any{
		"oldest_cursor": "curA",
		"theme":         map[string]any{"mode": "dark", "vars": map[string]any{}},
	}))

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;
  function itemNode(id) {
    var list = doc.querySelectorAll('#gchat-stream li[data-item-id="' + id + '"]');
    return list.length === 1 ? list[0] : null;
  }
  function detailsOf(id) {
    var li = itemNode(id);
    return li ? li.querySelectorAll("details.gchat-thinking") : [];
  }
  function order() {
    var ol = doc.getElementById("gchat-stream");
    var out = [];
    for (var i = 0; i < ol.children.length; i++) out.push(ol.children[i].getAttribute("data-item-id"));
    return out.join(",");
  }

  var da = detailsOf("a")[0], db = detailsOf("b")[0];
  if (!da || !db) return T.fail("initial reasoning cards missing");
  if (da.open !== false || db.open !== false) return T.fail("settled snapshot cards must default collapsed");
  da.open = true;
  if (detailsOf("a")[0].open !== true || detailsOf("b")[0].open !== false) return T.fail("setup open state wrong");

  // Reorder via a fresh snapshot with items reversed; keyed nodes reuse and disclosures stay per-ID.
  G.receiveEnvelope({
    v: 1, t: "chat.snapshot", epoch: "epoch_1", seq: 0,
    data: {
      session_id: "sess_live_1", epoch: "epoch_1", seq: 0,
      items: [
        { id: "b", kind: "assistant", markdown: "b0", thinking: "thought b", turn_id: "tb" },
        { id: "a", kind: "assistant", markdown: "a0", thinking: "thought a", turn_id: "ta" }
      ],
      oldest_cursor: "curA",
      status: {}, model: {}, available_models: [], thinking_levels: [],
      mode: "normal", autonomy: "manual", active_goal: null,
      steering: [], followups: [], steer_targets: [{ name: "main", role: "main", status: "main" }],
      pending_interactions: [], sessions: [], branches: [],
      theme: { mode: "dark", vars: {} }, plugin_hotkeys: [], recent_modals: []
    }
  });
  if (order() !== "b,a") return T.fail("reorder snapshot order wrong: " + order());
  if (detailsOf("a")[0].open !== true) return T.fail("reorder lost open disclosure for item a");
  if (detailsOf("b")[0].open !== false) return T.fail("reorder changed disclosure for item b");

  // Append a new card: it must default collapsed, independent of a's open state.
  T.batch("message.upsert", { item: { id: "d", kind: "assistant", markdown: "d0", thinking: "thought d", turn_id: "td" } });
  var dd = detailsOf("d")[0];
  if (!dd) return T.fail("appended card missing");
  if (dd.open !== false) return T.fail("appended card must not inherit a's open disclosure");
  if (detailsOf("a")[0].open !== true || detailsOf("b")[0].open !== false) return T.fail("append disturbed existing disclosures");

  // Append text to item a (rebuild) keeps its open state; prepend older item c stays collapsed.
  T.batch("message.append", { item_id: "a", from: 9, text: " more", field: "thinking" });
  if (detailsOf("a").length !== 1 || detailsOf("a")[0].open !== true) {
    return T.fail("append rebuild lost a disclosure state/count");
  }
  if ((detailsOf("a")[0].textContent || "").indexOf("thought a more") === -1) return T.fail("append text missing");

  window.__queueHTTP({ ok: true, status: 200, data: {
    items: [{ id: "c", kind: "assistant", markdown: "c0", thinking: "thought c", turn_id: "tc" }],
    oldest_cursor: "curC", has_more: false, epoch: G.getState().epoch
  } });
  U.loadOlderHistory();
  if (order() !== "c,b,a,d") return T.fail("prepend order wrong: " + order());
  var dc = detailsOf("c")[0];
  if (!dc) return T.fail("prepended reasoning card missing");
  if (dc.open !== false) return T.fail("prepended card must default collapsed");
  if (detailsOf("a")[0].open !== true) return T.fail("prepend lost existing a open state");
  if (detailsOf("b")[0].open !== false) return T.fail("prepend lost existing b closed state");
  if (detailsOf("d")[0].open !== false) return T.fail("prepend lost existing d closed state");
  return T.ok();
`)
}

func TestReasoningToggleLeavesToolDisclosuresIndependent(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;
  function itemNode(id) {
    var list = doc.querySelectorAll('#gchat-stream li[data-item-id="' + id + '"]');
    return list.length === 1 ? list[0] : null;
  }
  function upsert(item) { T.batch("message.upsert", { item: item }); }

  upsert({ id: "t1", kind: "tool", tool: { name: "read_file", status: "ok", args: "{}", output: "one" } });
  upsert({ id: "m1", kind: "assistant", markdown: "", thinking: "hidden soon", streaming: true, turn_id: "tm" });

  var td = itemNode("t1").querySelector("details.gchat-tool");
  if (!td) return T.fail("tool disclosure missing");
  if (td.getAttribute("data-disclosure-key") !== "t1:tool") {
    return T.fail("tool disclosure key wrong: " + td.getAttribute("data-disclosure-key"));
  }
  if (td.open !== true) return T.fail("tool disclosure must default open");

  // Collapse the tool card and focus its summary; a rebuild must preserve both.
  td.open = false;
  var tsum = td.querySelector("summary");
  tsum.focus();
  upsert({ id: "t1", kind: "tool", tool: { name: "read_file", status: "ok", args: "{}", output: "two" } });
  td = itemNode("t1").querySelector("details.gchat-tool");
  if (!td || td.open !== false) return T.fail("tool disclosure open state lost on rebuild");
  if ((td.textContent || "").indexOf("two") === -1) return T.fail("tool rebuild output missing");
  tsum = td.querySelector("summary");
  if (doc.activeElement !== tsum) return T.fail("tool summary focus lost on rebuild");

  // Show reasoning off must hide reasoning only and must not remove tool focus.
  U.setShowThinking(false);
  td = itemNode("t1").querySelector("details.gchat-tool");
  if (td.hidden || td.hasAttribute("hidden")) return T.fail("Show reasoning must not hide tool cards");
  if (doc.activeElement !== tsum) return T.fail("Show reasoning off must not disturb tool card focus");
  var rd = itemNode("m1").querySelector("details.gchat-thinking");
  if (!rd || !rd.hidden) return T.fail("Show reasoning off must hide reasoning card");

  U.setShowThinking(true);
  td = itemNode("t1").querySelector("details.gchat-tool");
  rd = itemNode("m1").querySelector("details.gchat-thinking");
  if (td.open !== false) return T.fail("Show reasoning toggle changed tool disclosure state");
  if (rd.hidden || rd.open !== true) return T.fail("Show reasoning on must restore reasoning visibility/state");
  return T.ok();
`)
}

// TestShowReasoningTopbarControl proves the visible topbar checkbox is the real
// control for the local Show reasoning preference and never mutates model
// thinking level.
func TestShowReasoningTopbarControl(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;

  function itemNode(id) {
    var list = doc.querySelectorAll('#gchat-stream li[data-item-id="' + id + '"]');
    return list.length === 1 ? list[0] : null;
  }
  function reasoningOf(id) {
    var li = itemNode(id);
    return li ? li.querySelector("details.gchat-thinking") : null;
  }
  function upsert(item) { T.batch("message.upsert", { item: item }); }

  var chk = doc.getElementById("gchat-show-reasoning");
  if (!chk) return T.fail("topbar must contain #gchat-show-reasoning");
  if (chk.getAttribute("type") !== "checkbox") return T.fail("Show reasoning control must be a checkbox");
  if (chk.getAttribute("aria-label") !== "Show reasoning") return T.fail("Show reasoning checkbox must be labelled");
  var wrap = chk.parentNode;
  if (!wrap || wrap.tagName !== "LABEL") return T.fail("Show reasoning checkbox must live inside a label");
  if ((wrap.textContent || "").indexOf("Show reasoning") === -1) {
    return T.fail("Show reasoning control must carry visible text, got " + wrap.textContent);
  }
  if (wrap.getAttribute("for") !== "gchat-show-reasoning") return T.fail("label must reference the checkbox id");
  if (chk.checked !== true) return T.fail("Show reasoning must default checked");

  upsert({
    id: "s1", kind: "assistant", markdown: "partial", thinking: "live plan",
    streaming: true, turn_id: "ts1"
  });
  var d = reasoningOf("s1");
  if (!d) return T.fail("expected reasoning disclosure on first render");
  if (d.hidden) return T.fail("reasoning must be visible while Show reasoning is on");

  // User clicks the visible control off: hidden, persisted, no model mutation.
  chk.click();
  if (chk.checked !== false) return T.fail("clicking Show reasoning off must uncheck the control");
  if (window.localStorage.getItem("goa.chat.showThinking") !== "0") {
    return T.fail("Show reasoning off must persist as '0', got " + window.localStorage.getItem("goa.chat.showThinking"));
  }
  d = reasoningOf("s1");
  if (!d) return T.fail("hiding reasoning must not remove the disclosure from the DOM");
  if (!d.hidden) return T.fail("Show reasoning off must hide the reasoning disclosure");
  if (T.actionsOf("thinking.set").length !== 0) return T.fail("Show reasoning toggle must never send thinking.set");

  // A streaming update while hidden must stay hidden.
  upsert({
    id: "s1", kind: "assistant", markdown: "partial more", thinking: "live plan more",
    streaming: true, turn_id: "ts1"
  });
  d = reasoningOf("s1");
  if (!d || !d.hidden) return T.fail("rendering while Show reasoning is off must keep reasoning hidden");
  if (chk.checked !== false) return T.fail("re-render must not flip the Show reasoning control on");

  // Clicking back on restores visibility and the prior open state.
  chk.click();
  if (chk.checked !== true) return T.fail("clicking Show reasoning on must check the control");
  if (window.localStorage.getItem("goa.chat.showThinking") !== "1") {
    return T.fail("Show reasoning on must persist as '1', got " + window.localStorage.getItem("goa.chat.showThinking"));
  }
  d = reasoningOf("s1");
  if (!d || d.hidden) return T.fail("Show reasoning on must reveal the reasoning disclosure");
  if (d.open !== true) return T.fail("re-showing must restore active reasoning open state");
  if (T.actionsOf("thinking.set").length !== 0) return T.fail("visibility toggles must never mutate model thinking level");

  // Programmatic preference changes keep the visible control in sync.
  G.ui.setShowThinking(false);
  if (chk.checked !== false) return T.fail("setShowThinking(false) must uncheck the visible control");
  G.ui.setShowThinking(true);
  if (chk.checked !== true) return T.fail("setShowThinking(true) must check the visible control");
  return T.ok();
`)
}

// TestShowReasoningTopbarControlReadOnly proves the local visibility toggle is
// operable in read-only sessions while model controls stay locked.
func TestShowReasoningTopbarControlReadOnly(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	chatBootCustom(h, "driver", true, map[string]any{"serverReadOnly": true}, map[string]any{
		"status": map[string]any{"read_only": true, "read_only_reason": "maintenance window"},
	})
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;
  if (!U.effectiveReadOnly(G.getState())) return T.fail("precondition: session must be read-only");
  var chk = doc.getElementById("gchat-show-reasoning");
  if (!chk) return T.fail("Show reasoning control must exist in read-only sessions");
  if (chk.disabled === true) return T.fail("Show reasoning is a local preference and must stay enabled in read-only");
  if (chk.getAttribute("aria-disabled") === "true") return T.fail("Show reasoning must not be aria-disabled in read-only");
  var before = chk.checked;
  chk.click();
  if (chk.checked === before) return T.fail("Show reasoning toggle must work in read-only");
  if (window.localStorage.getItem("goa.chat.showThinking") !== (before ? "0" : "1")) {
    return T.fail("Show reasoning toggle in read-only must persist, got " + window.localStorage.getItem("goa.chat.showThinking"));
  }
  return T.ok();
`)
}
