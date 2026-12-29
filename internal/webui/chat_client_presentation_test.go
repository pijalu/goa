// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"fmt"
	"testing"
)

func presentationLegacySnapshot(t *testing.T, h *chatClientHarness, n int) {
	t.Helper()
	items := make([]any, 0, n)
	for i := 0; i < n; i++ {
		items = append(items, map[string]any{
			"id":       fmt.Sprintf("h%d", i),
			"kind":     "user",
			"markdown": fmt.Sprintf("older line %d", i),
		})
	}
	chatRecv(h, chatSnapshotEnv("sess_live_1", "epoch_1", 0, items, map[string]any{
		"theme": map[string]any{"mode": "dark", "vars": map[string]any{}},
	}))
}

func chatStreamOrderJS() string {
	return `
  function order() {
    var ol = doc.getElementById("gchat-stream");
    var out = [];
    for (var i = 0; i < ol.children.length; i++) out.push(ol.children[i].getAttribute("data-item-id"));
    return out.join(",");
  }
  function nodeOf(id) {
    var list = doc.querySelectorAll('#gchat-stream li[data-item-id="' + id + '"]');
    return list.length === 1 ? list[0] : null;
  }
  function hasCls(id, cls) {
    var n = nodeOf(id);
    return !!(n && n.classList.contains(cls));
  }
  function upsert(item) { T.batch("message.upsert", { item: item }); }
`
}

func TestPresentationItemsTable(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var U = window.GoaChat.ui, T = window.__t;

  function mk(id, kind, opts) {
    var o = { id: id, kind: kind };
    if (opts) for (var k in opts) if (Object.prototype.hasOwnProperty.call(opts, k)) o[k] = opts[k];
    return o;
  }
  function ids(arr) {
    var out = [];
    for (var i = 0; i < arr.length; i++) out.push(arr[i].item.id);
    return out.join(",");
  }
  function acts(arr) {
    var out = [];
    for (var i = 0; i < arr.length; i++) out.push(arr[i].activity ? "1" : "0");
    return out.join("");
  }
  function check(name, input, wantIds, wantActs) {
    var before = JSON.stringify(input);
    var out = U.presentationItems(input);
    if (!out || typeof out.length !== "number") return name + ": presentationItems must return an array";
    if (JSON.stringify(input) !== before) return name + ": presentationItems mutated its input";
    if (ids(out) !== wantIds) return name + ": order " + ids(out) + " want " + wantIds;
    if (acts(out) !== wantActs) return name + ": activity " + acts(out) + " want " + wantActs;
    var wantCount = wantIds ? wantIds.split(",").length : 0;
    if (out.length !== wantCount) return name + ": record count " + out.length + " != expected " + wantCount;
    var seen = {};
    for (var i = 0; i < out.length; i++) {
      var id = out[i].item.id;
      if (seen[id]) return name + ": duplicate source id " + id;
      seen[id] = 1;
    }
    return "";
  }

  var cases = [];
  cases.push(["user-thinking-tool-assistant",
    [mk("u1", "user", { turn_id: "t1" }),
     mk("th1", "thinking", { turn_id: "t1", thinking: "plan" }),
     mk("tl1", "tool", { turn_id: "t1" }),
     mk("a1", "assistant", { turn_id: "t1", markdown: "answer" })],
    "u1,a1,th1,tl1", "0011"]);
  cases.push(["multi-tool-rounds-final-answer",
    [mk("u2", "user", { turn_id: "t2" }),
     mk("th1", "thinking", { turn_id: "t2", thinking: "one" }),
     mk("tl1", "tool", { turn_id: "t2" }),
     mk("th2", "thinking", { turn_id: "t2", thinking: "two" }),
     mk("tl2", "tool", { turn_id: "t2" }),
     mk("a2", "assistant", { turn_id: "t2", markdown: "final answer" })],
    "u2,a2,th1,tl1,tl2", "00111"]);
  cases.push(["assistant-before-tools",
    [mk("u3", "user", { turn_id: "t3" }),
     mk("a3", "assistant", { turn_id: "t3", markdown: "early" }),
     mk("tl3", "tool", { turn_id: "t3" }),
     mk("th3", "thinking", { turn_id: "t3", thinking: "after" })],
    "u3,a3,th3,tl3", "0011"]);
  cases.push(["two-turns",
    [mk("u4", "user", { turn_id: "t4" }),
     mk("th4", "thinking", { turn_id: "t4", thinking: "p4" }),
     mk("a4", "assistant", { turn_id: "t4", markdown: "a4" }),
     mk("u5", "user", { turn_id: "t5" }),
     mk("th5", "thinking", { turn_id: "t5", thinking: "p5" }),
     mk("a5", "assistant", { turn_id: "t5", markdown: "a5" })],
    "u4,a4,th4,u5,a5,th5", "001001"]);
  cases.push(["empty-turn-ids",
    [mk("u8", "user", { turn_id: "" }),
     mk("th8", "thinking", { turn_id: "", thinking: "p" }),
     mk("a8", "assistant", { turn_id: "", markdown: "a" })],
    "u8,th8,a8", "000"]);
  cases.push(["no-assistant",
    [mk("u9", "user", { turn_id: "t9" }),
     mk("th9", "thinking", { turn_id: "t9", thinking: "p" }),
     mk("tl9", "tool", { turn_id: "t9" })],
    "u9,th9,tl9", "011"]);
  cases.push(["whitespace-only-settled",
    [mk("u10", "user", { turn_id: "t10" }),
     mk("th10", "thinking", { turn_id: "t10", thinking: "p" }),
     mk("a10", "assistant", { turn_id: "t10", markdown: "   \n\t " }),
     mk("tl10", "tool", { turn_id: "t10" })],
    "u10,th10,a10,tl10", "0111"]);
  cases.push(["whitespace-only-streaming",
    [mk("u11", "user", { turn_id: "t11" }),
     mk("th11", "thinking", { turn_id: "t11", thinking: "p" }),
     mk("a11", "assistant", { turn_id: "t11", markdown: " \n ", streaming: true }),
     mk("tl11", "tool", { turn_id: "t11" })],
    "u11,a11,th11,tl11", "0011"]);
  cases.push(["adjacent-different-turns",
    [mk("a12", "assistant", { turn_id: "t12", markdown: "one" }),
     mk("a13", "assistant", { turn_id: "t13", markdown: "two" })],
    "a12,a13", "00"]);
  cases.push(["latest-content-assistant-primary",
    [mk("a14", "assistant", { turn_id: "t14", markdown: "old" }),
     mk("tl14", "tool", { turn_id: "t14" }),
     mk("a15", "assistant", { turn_id: "t14", markdown: "new" })],
    "a15,a14,tl14", "011"]);
  cases.push(["streaming-fallback-picks-streaming-assistant",
    [mk("a16", "assistant", { turn_id: "t16", markdown: "" }),
     mk("th16", "thinking", { turn_id: "t16", thinking: "p" }),
     mk("a17", "assistant", { turn_id: "t16", markdown: "", streaming: true })],
    "a17,th16,a16", "011"]);
  cases.push(["system-kind-breaks-group",
    [mk("u18", "user", { turn_id: "t18" }),
     mk("th18", "thinking", { turn_id: "t18", thinking: "p" }),
     mk("s18", "system", { turn_id: "t18", markdown: "note" }),
     mk("a18", "assistant", { turn_id: "t18", markdown: "ans" })],
    "u18,th18,s18,a18", "0100"]);

  for (var c = 0; c < cases.length; c++) {
    var err = check(cases[c][0], cases[c][1], cases[c][2], cases[c][3]);
    if (err) return T.fail(err);
  }
  var mergedView = U.presentationItems(cases[1][1]);
  var mergedTh = mergedView[2] && mergedView[2].item;
  if (!mergedTh || mergedTh.kind !== "thinking" || mergedTh.id !== "th1" || mergedTh.thinking !== "one\n\ntwo") {
    return T.fail("turn-group thinking items must merge into first thinking record with joined text: " + JSON.stringify(mergedTh));
  }
  if (mergedTh.turn_id !== "t2" || mergedView[2].activity !== true) {
    return T.fail("merged thinking must keep turn_id and activity flag");
  }
  if (U.presentationItems(null).length !== 0) return T.fail("null input must return empty array");
  if (U.presentationItems([]).length !== 0) return T.fail("empty input must return empty array");
  return T.ok();
`)
}

func TestPresentationKeepsNonPrimaryAssistantCanonicalOrder(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
    var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;
`+chatStreamOrderJS()+`
    function ids(arr) {
      var out = [];
      for (var i = 0; i < arr.length; i++) out.push(arr[i].item.id);
      return out.join(",");
    }
    function acts(arr) {
      var out = [];
      for (var i = 0; i < arr.length; i++) out.push(arr[i].activity ? "1" : "0");
      return out.join("");
    }

    var input = [
      { id: "u", kind: "user", markdown: "question", turn_id: "tn" },
      { id: "a-early", kind: "assistant", markdown: "08:24 early bubble", turn_id: "tn", created_at_ms: 1000 },
      { id: "tl", kind: "tool", turn_id: "tn", tool: { name: "bash", status: "ok", args: "{}", output: "out" } },
      { id: "th", kind: "thinking", thinking: "next thought", turn_id: "tn" },
      { id: "a-late", kind: "assistant", markdown: "final answer", turn_id: "tn" }
    ];
    var before = JSON.stringify(input);
    var view = U.presentationItems(input);
    if (ids(view) !== "u,a-late,th,a-early,tl") {
      return T.fail("primary first, merged thinking then canonical non-thinking activity order expected, got " + ids(view));
    }
    if (acts(view) !== "00111") return T.fail("activity flags wrong: " + acts(view));
    if (JSON.stringify(input) !== before) return T.fail("presentationItems mutated canonical input");

    // While no assistant content exists yet, non-primary items still stay in canonical order.
    var noPrimary = U.presentationItems([
      input[0], input[3], input[2]
    ]);
    if (ids(noPrimary) !== "u,th,tl") return T.fail("no-primary canonical order expected u,th,tl, got " + ids(noPrimary));
    if (acts(noPrimary) !== "011") return T.fail("no-primary activity flags expected 011, got " + acts(noPrimary));

    // Same property end-to-end through message.upsert + keyed DOM reconcile.
    for (var i = 0; i < input.length; i++) upsert(input[i]);
    if (order() !== "u,a-late,th,a-early,tl") return T.fail("DOM order must keep earlier assistant above newer tools: " + order());
    var reversedInput = [input[0], input[2], input[1], input[3], input[4]];
    var reversedView = U.presentationItems(reversedInput);
    if (ids(reversedView) !== "u,a-late,th,tl,a-early") {
      return T.fail("non-primary assistant after tool must stay after tool (not hoisted): " + ids(reversedView));
    }
    var stIds = [];
    for (var j = 0; j < G.getState().items.length; j++) stIds.push(G.getState().items[j].id);
    if (stIds.join(",") !== "u,a-early,tl,th,a-late") return T.fail("canonical state.items order changed: " + stIds.join(","));
    return T.ok();
  `)
}

func TestPresentationStreamOrderAndNodeReuse(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;
`+chatStreamOrderJS()+`
  // Turn: user, thinking, tool, then streaming assistant with no content yet.
  upsert({ id: "u1", kind: "user", markdown: "prompt", turn_id: "t1" });
  upsert({ id: "th1", kind: "thinking", thinking: "plan", streaming: true, turn_id: "t1" });
  upsert({ id: "tl1", kind: "tool", tool: { name: "bash", status: "running", args: "{}", output: "" }, turn_id: "t1" });
  upsert({ id: "a1", kind: "assistant", markdown: "", streaming: true, turn_id: "t1" });

  if (order() !== "u1,a1,th1,tl1") return T.fail("response-first order wrong: " + order());
  if (hasCls("a1", "gchat-turn-activity")) return T.fail("primary assistant must not be activity");
  if (!hasCls("th1", "gchat-turn-activity") || !hasCls("tl1", "gchat-turn-activity")) {
    return T.fail("thinking/tool must be marked activity");
  }
  if (hasCls("u1", "gchat-turn-activity")) return T.fail("user boundary must not be activity");

  // Canonical state order must be unchanged by presentation grouping.
  function stateOrder() {
    var items = G.getState().items, out = [];
    for (var i = 0; i < items.length; i++) out.push(items[i].id);
    return out.join(",");
  }
  if (stateOrder() !== "u1,th1,tl1,a1") return T.fail("canonical state order mutated: " + stateOrder());
  var stateBefore = JSON.stringify(G.getState().items);
  U.render(T.ctx());
  if (JSON.stringify(G.getState().items) !== stateBefore) {
    return T.fail("presentation selection mutated canonical state.items");
  }
  if (order() !== "u1,a1,th1,tl1") return T.fail("re-render changed presentation order: " + order());

  var refs = { u1: nodeOf("u1"), a1: nodeOf("a1"), th1: nodeOf("th1"), tl1: nodeOf("tl1") };
  var pos = 0;
  for (var d = 0; d < 5; d++) {
    T.batch("message.append", { item_id: "a1", from: pos, text: "tok" + d, field: "markdown" });
    pos += 4;
    if (order() !== "u1,a1,th1,tl1") return T.fail("delta " + d + " changed order: " + order());
    if (nodeOf("u1") !== refs.u1 || nodeOf("a1") !== refs.a1 ||
        nodeOf("th1") !== refs.th1 || nodeOf("tl1") !== refs.tl1) {
      return T.fail("delta " + d + " replaced a keyed stream node");
    }
    if (hasCls("a1", "gchat-turn-activity")) return T.fail("delta " + d + " marked primary activity");
  }
  if ((nodeOf("a1").textContent || "").indexOf("tok4") === -1) return T.fail("assistant delta text missing");
  if (stateOrder() !== "u1,th1,tl1,a1") return T.fail("canonical state order mutated after deltas: " + stateOrder());
  return T.ok();
`)
}

func TestPresentationLatePrimaryMovesOnceAndReusesNodes(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;
`+chatStreamOrderJS()+`
  upsert({ id: "u2", kind: "user", markdown: "q", turn_id: "t2" });
  upsert({ id: "th2", kind: "thinking", thinking: "plan", turn_id: "t2" });
  upsert({ id: "a2a", kind: "assistant", markdown: "first draft", streaming: true, turn_id: "t2" });
  upsert({ id: "tl2", kind: "tool", tool: { name: "bash", status: "ok", args: "{}", output: "out" }, turn_id: "t2" });

  if (order() !== "u2,a2a,th2,tl2") return T.fail("initial primary order wrong: " + order());
  var refs = { u2: nodeOf("u2"), th2: nodeOf("th2"), a2a: nodeOf("a2a"), tl2: nodeOf("tl2") };

  // A later empty streaming assistant does not displace the content primary yet.
  upsert({ id: "a2b", kind: "assistant", markdown: "", streaming: true, turn_id: "t2" });
  if (order() !== "u2,a2a,th2,tl2,a2b") return T.fail("empty streaming assistant order wrong: " + order());
  if (!hasCls("a2b", "gchat-turn-activity")) return T.fail("empty secondary assistant must be activity");
  refs.a2b = nodeOf("a2b");

  // Once the late response receives content it becomes the single lead.
  T.batch("message.append", { item_id: "a2b", from: 0, text: "late answer", field: "markdown" });
  if (order() !== "u2,a2b,th2,a2a,tl2") return T.fail("late primary order wrong: " + order());
  if (hasCls("a2b", "gchat-turn-activity")) return T.fail("late primary must not be activity");
  if (!hasCls("a2a", "gchat-turn-activity")) return T.fail("earlier assistant must become activity");
  if (nodeOf("u2") !== refs.u2 || nodeOf("th2") !== refs.th2 || nodeOf("a2a") !== refs.a2a ||
      nodeOf("tl2") !== refs.tl2 || nodeOf("a2b") !== refs.a2b) {
    return T.fail("late primary move replaced keyed nodes");
  }

  // Further streaming deltas keep the lead stable and reuse nodes.
  for (var d = 0; d < 3; d++) {
    T.batch("message.append", { item_id: "a2b", from: 11 + d, text: "!" , field: "markdown" });
    if (order() !== "u2,a2b,th2,a2a,tl2") return T.fail("post-late delta " + d + " moved lead: " + order());
    if (nodeOf("a2b") !== refs.a2b || nodeOf("a2a") !== refs.a2a) return T.fail("post-late delta replaced nodes");
  }
  return T.ok();
`)
}

func TestPresentationScrollKeepsOlderReadingPut(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	presentationLegacySnapshot(t, h, 8)

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;
`+chatStreamOrderJS()+`
  U.render(T.ctx());
  var ol = doc.getElementById("gchat-stream");
  var scroller = doc.getElementById("gchat-scroll");
  for (var i = 0; i < ol.children.length; i++) ol.children[i].__setHeight(120);
  scroller.clientHeight = 200;
  U.setStickToBottom(false);
  scroller.scrollTop = 40;
  var topBefore = scroller.scrollTop;
  if (scroller.scrollHeight - scroller.clientHeight - scroller.scrollTop <= 80) {
    return T.fail("setup: expected user reading far from bottom");
  }

  // New turn activity and a late primary move must not pull the reader to bottom.
  upsert({ id: "u3", kind: "user", markdown: "q3", turn_id: "t3" });
  upsert({ id: "th3", kind: "thinking", thinking: "p3", turn_id: "t3" });
  upsert({ id: "tl3", kind: "tool", tool: { name: "bash", status: "ok", args: "{}", output: "" }, turn_id: "t3" });
  if (scroller.scrollTop !== topBefore) return T.fail("activity insert moved reader scrollTop: " + scroller.scrollTop);

  upsert({ id: "a3", kind: "assistant", markdown: "", streaming: true, turn_id: "t3" });
  if (order().indexOf("u3,a3,th3,tl3") === -1) return T.fail("turn not presented response-first: " + order());
  if (scroller.scrollTop !== topBefore) return T.fail("primary move pulled reader to bottom: " + scroller.scrollTop);
  if (U.isStickToBottom() !== false) return T.fail("reader following should remain disabled while scrolled up");

  T.batch("message.append", { item_id: "a3", from: 0, text: "streamed", field: "markdown" });
  if (scroller.scrollTop !== topBefore) return T.fail("streaming delta moved reader scrollTop: " + scroller.scrollTop);
  if (U.isStickToBottom() !== false) return T.fail("streaming delta re-armed follow-tail while scrolled up");
  return T.ok();
`)
}

func TestPresentationScrollStaysAtTailForFollowers(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	presentationLegacySnapshot(t, h, 8)

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;
`+chatStreamOrderJS()+`
  U.render(T.ctx());
  var ol = doc.getElementById("gchat-stream");
  var scroller = doc.getElementById("gchat-scroll");
  for (var i = 0; i < ol.children.length; i++) ol.children[i].__setHeight(120);
  scroller.clientHeight = 200;
  U.setStickToBottom(true);
  U.render(T.ctx());

  function atBottom() {
    var maxTop = Math.max(0, scroller.scrollHeight - scroller.clientHeight);
    return Math.abs(scroller.scrollTop - maxTop) <= 1;
  }
  if (!atBottom()) return T.fail("setup: follower not at bottom: " + scroller.scrollTop);

  upsert({ id: "u4", kind: "user", markdown: "q4", turn_id: "t4" });
  upsert({ id: "th4", kind: "thinking", thinking: "p4", turn_id: "t4" });
  upsert({ id: "tl4", kind: "tool", tool: { name: "bash", status: "ok", args: "{}", output: "" }, turn_id: "t4" });
  if (!atBottom()) return T.fail("activity insert left follower off bottom");

  upsert({ id: "a4", kind: "assistant", markdown: "", streaming: true, turn_id: "t4" });
  if (order().indexOf("u4,a4,th4,tl4") === -1) return T.fail("turn not presented response-first: " + order());
  if (!atBottom()) return T.fail("primary move left follower off bottom: " + scroller.scrollTop);
  if (U.isStickToBottom() !== true) return T.fail("follower must stay armed at bottom");

  T.batch("message.append", { item_id: "a4", from: 0, text: "tok", field: "markdown" });
  if (!atBottom()) return T.fail("streaming delta left follower off bottom: " + scroller.scrollTop);
  return T.ok();
`)
}

func TestPresentationPreservesFocusAndDisclosureAcrossReorder(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;
`+chatStreamOrderJS()+`
  function thinkingNode(id) {
    var li = nodeOf(id);
    return li ? li.querySelector("details.gchat-thinking") : null;
  }
  upsert({ id: "u5", kind: "user", markdown: "q5", turn_id: "t5" });
  upsert({ id: "th5", kind: "thinking", thinking: "plan5", streaming: true, turn_id: "t5" });
  upsert({ id: "a5", kind: "assistant", markdown: "draft", streaming: true, turn_id: "t5" });
  if (order() !== "u5,a5,th5") return T.fail("setup order wrong: " + order());

  var thDet = thinkingNode("th5");
  if (!thDet || thDet.open !== true) return T.fail("active thinking must start open");
  var thSum = thDet.querySelector("summary");
  thSum.focus();
  if (doc.activeElement !== thSum) return T.fail("focus setup failed");

  // Primary assistant streaming delta rebuilds only the lead card.
  T.batch("message.append", { item_id: "a5", from: 5, text: " more", field: "markdown" });
  if (order() !== "u5,a5,th5") return T.fail("delta order wrong: " + order());
  thDet = thinkingNode("th5");
  if (doc.activeElement !== thDet.querySelector("summary")) return T.fail("focus lost on assistant delta");
  if (thDet.open !== true) return T.fail("disclosure lost on assistant delta");

  // Thinking delta rebuilds its own card; keyed disclosure + focus must survive.
  T.batch("message.append", { item_id: "th5", from: 5, text: " more", field: "thinking" });
  thDet = thinkingNode("th5");
  if (thDet.open !== true) return T.fail("thinking rebuild lost disclosure");
  if (doc.activeElement !== thDet.querySelector("summary")) return T.fail("thinking rebuild lost summary focus");
  if ((thDet.textContent || "").indexOf("plan5 more") === -1) return T.fail("thinking delta text missing");

  // A late primary moves to the lead; existing activity nodes keep state and focus.
  upsert({ id: "a6", kind: "assistant", markdown: "", streaming: true, turn_id: "t5" });
  T.batch("message.append", { item_id: "a6", from: 0, text: "final answer", field: "markdown" });
  if (order() !== "u5,a6,th5,a5") return T.fail("late primary order wrong: " + order());
  thDet = thinkingNode("th5");
  if (thDet.open !== true) return T.fail("reorder lost thinking disclosure");
  if (doc.activeElement !== thDet.querySelector("summary")) return T.fail("reorder lost thinking summary focus");

  // Canonical state keeps original insertion order, with every id once.
  var sids = [];
  for (var i = 0; i < G.getState().items.length; i++) sids.push(G.getState().items[i].id);
  if (sids.join(",") !== "u5,th5,a5,a6") return T.fail("canonical order mutated: " + sids.join(","));
  return T.ok();
`)
}

func TestPresentationHistoryPrependCompensation(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatRecv(h, chatSnapshotEnv("sess_live_1", "epoch_1", 0, []any{
		map[string]any{"id": "20", "kind": "user", "markdown": "q20"},
		map[string]any{"id": "21", "kind": "thinking", "thinking": "plan21", "turn_id": "t21"},
		map[string]any{"id": "22", "kind": "assistant", "markdown": "answer22", "turn_id": "t21"},
	}, map[string]any{
		"oldest_cursor": "cur20",
		"theme":         map[string]any{"mode": "dark", "vars": map[string]any{}},
	}))

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;
`+chatStreamOrderJS()+`
  U.render(T.ctx());
  var ol = doc.getElementById("gchat-stream");
  var scroller = doc.getElementById("gchat-scroll");
  if (order() !== "20,22,21") return T.fail("grouped snapshot order wrong: " + order());
  for (var i = 0; i < ol.children.length; i++) ol.children[i].__setHeight(200);
  scroller.clientHeight = 300;
  U.setStickToBottom(false);
  scroller.scrollTop = 50;

  var anchor = nodeOf("20");
  if (!anchor) return T.fail("anchor item 20 missing");
  var relBefore = anchor.offsetTop - scroller.scrollTop;
  var prevHeight = scroller.scrollHeight;
  var prevTop = scroller.scrollTop;

  window.__queueHTTP({ ok: true, status: 200, data: {
    items: [
      { id: "10", kind: "user", markdown: "older 10" },
      { id: "15", kind: "user", markdown: "older 15" }
    ],
    oldest_cursor: "cur10", has_more: false, epoch: G.getState().epoch
  } });
  U.loadOlderHistory();

  if (order() !== "10,15,20,22,21") return T.fail("grouped prepend order wrong: " + order());
  var stateIds = [];
  for (var s = 0; s < G.getState().items.length; s++) stateIds.push(G.getState().items[s].id);
  if (stateIds.join(",") !== "10,15,20,21,22") {
    return T.fail("canonical items order changed by prepend: " + stateIds.join(","));
  }
  var newHeight = scroller.scrollHeight;
  if (!(newHeight > prevHeight)) return T.fail("scrollHeight did not grow after prepend");
  var expectedTop = prevTop + (newHeight - prevHeight);
  if (Math.abs(scroller.scrollTop - expectedTop) > 1) {
    return T.fail("prepend compensation wrong: scrollTop=" + scroller.scrollTop + " expected=" + expectedTop);
  }
  anchor = nodeOf("20");
  var relAfter = anchor.offsetTop - scroller.scrollTop;
  if (Math.abs(relAfter - relBefore) > 1) {
    return T.fail("anchor item 20 shifted visually: before=" + relBefore + " after=" + relAfter);
  }
  return T.ok();
`)
}
