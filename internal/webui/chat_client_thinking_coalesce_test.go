// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

func TestTurnThinkingSegmentsRenderSingleThinkBlock(t *testing.T) {
	t.Parallel()
	t.Run("SegmentsJoinedInOrderAndStreamingState", subtestTurnThinkingSegmentsJoinedAndStreaming)
	t.Run("DisclosureOpenStateStableAcrossRebuilds", subtestTurnThinkingDisclosureOpenStateStable)
	t.Run("BlankSegmentsSkippedAndAllBlankOmitted", subtestTurnThinkingBlankSegmentsHandled)
	t.Run("AdjacentStandaloneSegmentsCoalescedOnlyWhenAdjacent", subtestStandaloneThinkingCoalescedWhenAdjacent)
	t.Run("CollapseScopePreviewAndTickerWorkOnMergedCard", subtestMergedThinkingScopePreviewAndTicker)
}

func subtestTurnThinkingSegmentsJoinedAndStreaming(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;
  function upsert(item) { T.batch("message.upsert", { item: item }); }
  function thinkingCards() { return doc.querySelectorAll("#gchat-stream details.gchat-thinking"); }
  function cardOf(id) {
    var li = doc.querySelector('#gchat-stream li[data-item-id="' + id + '"]');
    return li ? li.querySelector("details.gchat-thinking") : null;
  }

  upsert({ id: "u-th", kind: "user", markdown: "think with tools", turn_id: "t-th" });
  upsert({ id: "th-a", kind: "thinking", thinking: "  segment one  ", streaming: true, turn_id: "t-th" });
  upsert({ id: "th-b", kind: "thinking", thinking: "segment two", streaming: false, turn_id: "t-th" });
  upsert({ id: "tl-a", kind: "tool", turn_id: "t-th", tool: { name: "bash", status: "ok", args: "{}", output: "one" } });
  upsert({ id: "th-c", kind: "thinking", thinking: "segment three", streaming: true, turn_id: "t-th" });
  upsert({ id: "tl-b", kind: "tool", turn_id: "t-th", tool: { name: "read", status: "ok", args: "{}", output: "two" } });
  upsert({ id: "a-th", kind: "assistant", markdown: "final answer", streaming: false, turn_id: "t-th" });

  var all = thinkingCards();
  if (all.length !== 1) return T.fail("expected exactly ONE details.gchat-thinking in #gchat-stream, got " + all.length);
  var d = cardOf("th-a");
  if (!d || d !== all[0]) return T.fail("merged thinking card must live under first thinking item's id th-a");
  if (d.getAttribute("data-disclosure-key") !== "th-a:activity") {
    return T.fail("merged disclosure key wrong: " + d.getAttribute("data-disclosure-key"));
  }
  var liA = doc.querySelector('#gchat-stream li[data-item-id="th-a"]');
  if (!liA || !liA.classList.contains("gchat-turn-activity")) return T.fail("merged thinking must be marked activity");
  if (doc.querySelector('li[data-item-id="th-b"]') || doc.querySelector('li[data-item-id="th-c"]')) {
    return T.fail("individual thinking <li> nodes must be coalesced away");
  }
  var pre = d.querySelector("pre");
  if (!pre || pre.textContent !== "segment one\n\nsegment two\n\nsegment three") {
    return T.fail("merged <pre> must join trimmed non-empty segments with blank line, got: " + (pre && pre.textContent));
  }
  if (d.getAttribute("data-streaming") !== "1" || !d.classList.contains("gchat-reasoning-active")) {
    return T.fail("merged thinking must stream while any segment streams");
  }
  if (d.open !== true || d.querySelector(".gchat-thinking-label").textContent !== "Think…") {
    return T.fail("streaming merged thinking must be open with Think… label");
  }
  if (!d.querySelector(".gchat-preview")) return T.fail("merged thinking summary missing .gchat-preview");

  // Canonical state.items is untouched: 3 thinking items, exact original text and order.
  var stItems = G.getState().items;
  if (stItems.length !== 7) return T.fail("canonical state.items length changed: " + stItems.length);
  var thItems = [];
  for (var i = 0; i < stItems.length; i++) if (stItems[i] && stItems[i].kind === "thinking") thItems.push(stItems[i]);
  if (thItems.length !== 3) return T.fail("canonical state.items must keep 3 thinking items, got " + thItems.length);
  if (thItems[0].id !== "th-a" || thItems[1].id !== "th-b" || thItems[2].id !== "th-c") {
    return T.fail("canonical thinking order changed");
  }
  if (thItems[0].thinking !== "  segment one  " || thItems[1].thinking !== "segment two") {
    return T.fail("canonical thinking text was mutated by coalescing");
  }

  // Partial settle: still streaming while th-c streams.
  upsert({ id: "th-a", kind: "thinking", thinking: "  segment one  ", streaming: false, turn_id: "t-th" });
  d = cardOf("th-a");
  if (d.getAttribute("data-streaming") !== "1" || d.querySelector(".gchat-thinking-label").textContent !== "Think…") {
    return T.fail("merged thinking must keep streaming until all segments settle");
  }
  if (thinkingCards().length !== 1) return T.fail("partial settle must not split thinking cards");

  // Middle segment append updates merged text and keeps canonical append length contract.
  T.batch("message.append", { item_id: "th-b", from: "segment two".length, text: " plus", field: "thinking" });
  d = cardOf("th-a");
  if (d.querySelector("pre").textContent !== "segment one\n\nsegment two plus\n\nsegment three") {
    return T.fail("merged text missing appended middle segment: " + d.querySelector("pre").textContent);
  }
  if (thinkingCards().length !== 1) return T.fail("append must keep one thinking card");

  // All settle -> merged card settles and collapses once.
  upsert({ id: "th-c", kind: "thinking", thinking: "segment three", streaming: false, turn_id: "t-th" });
  d = cardOf("th-a");
  if (d.getAttribute("data-streaming") !== "0" || d.classList.contains("gchat-reasoning-active")) {
    return T.fail("merged thinking must settle once all segments settle");
  }
  if (d.open !== false || d.querySelector(".gchat-thinking-label").textContent !== "Think") {
    return T.fail("settled merged thinking must collapse with Think label");
  }
  if (thinkingCards().length !== 1) return T.fail("settled turn must still render one thinking card");
  if (G.getState().items.length !== 7) return T.fail("canonical state.items mutated on settle");
  return T.ok();
`)
}

func subtestTurnThinkingDisclosureOpenStateStable(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;
  function upsert(item) { T.batch("message.upsert", { item: item }); }
  function liOf(id) { return doc.querySelector('#gchat-stream li[data-item-id="' + id + '"]'); }
  function card() {
    var li = liOf("th-first");
    return li ? li.querySelector("details.gchat-thinking") : null;
  }

  upsert({ id: "th-first", kind: "thinking", thinking: "part A", streaming: false, turn_id: "td1" });
  upsert({ id: "th-second", kind: "thinking", thinking: "part B", streaming: false, turn_id: "td1" });
  var d = card();
  if (!d) return T.fail("merged thinking card missing");
  if (d.open !== false) return T.fail("settled merged thinking starts collapsed");

  var liBefore = liOf("th-first");
  var summary = d.querySelector("summary");
  summary.focus();
  summary.click();
  d = card();
  if (!d || d.open !== true) return T.fail("summary click must open merged thinking");

  // Rebuild merged <li> content by changing second segment: node reused, open + focus + key survive pruneDisclosures.
  upsert({ id: "th-second", kind: "thinking", thinking: "part B updated", streaming: false, turn_id: "td1" });
  upsert({ id: "other-turn-th", kind: "thinking", thinking: "other turn thought", streaming: false, turn_id: "td2" });
  U.render(T.ctx());

  if (liOf("th-first") !== liBefore) return T.fail("merged <li> node must be reused by data-item-id");
  d = card();
  if (!d || d.open !== true) return T.fail("open state pruned or lost across rebuild of merged card");
  if (doc.activeElement !== d.querySelector("summary")) return T.fail("summary focus lost across rebuild of merged card");
  if (d.getAttribute("data-disclosure-key") !== "th-first:activity") return T.fail("disclosure key drifted");
  if ((d.querySelector("pre").textContent || "") !== "part A\n\npart B updated") return T.fail("updated merged text wrong");
  if (liOf("th-second")) return T.fail("second thinking segment must not get its own <li>");
  var other = doc.querySelector('#gchat-stream li[data-item-id="other-turn-th"] details.gchat-thinking');
  if (!other) return T.fail("separate turn thinking card missing");
  if (doc.querySelectorAll("#gchat-stream details.gchat-thinking").length !== 2) {
    return T.fail("expected two thinking cards total (one per turn), got " + doc.querySelectorAll("#gchat-stream details.gchat-thinking").length);
  }
  return T.ok();
`)
}

func subtestTurnThinkingBlankSegmentsHandled(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  function upsert(item) { T.batch("message.upsert", { item: item }); }

  upsert({ id: "ub", kind: "user", markdown: "q", turn_id: "tb" });
  upsert({ id: "tb0", kind: "thinking", thinking: "   \n ", streaming: false, turn_id: "tb" });
  upsert({ id: "tb1", kind: "thinking", thinking: "  real thought  ", streaming: false, turn_id: "tb" });
  upsert({ id: "tbt", kind: "tool", turn_id: "tb", tool: { name: "ls", status: "ok", args: "{}", output: "ok" } });

  var li1 = doc.querySelector('#gchat-stream li[data-item-id="tb1"]');
  var d1 = li1 && li1.querySelector("details.gchat-thinking");
  if (!d1) return T.fail("merged card must use first NON-EMPTY thinking item's id tb1");
  if (doc.querySelector('li[data-item-id="tb0"]')) return T.fail("blank thinking segment must not render a separate <li>");
  if (d1.querySelector("pre").textContent !== "real thought") {
    return T.fail("merged text must skip blank segments and trim: " + d1.querySelector("pre").textContent);
  }

  // All-blank turn thinking: merged thinking record omitted entirely (no empty card / blank li).
  upsert({ id: "u-allblank", kind: "user", markdown: "next", turn_id: "tb-all" });
  upsert({ id: "blank1", kind: "thinking", thinking: "   ", streaming: false, turn_id: "tb-all" });
  upsert({ id: "blank2", kind: "thinking", thinking: "", streaming: false, turn_id: "tb-all" });
  if (doc.querySelector('li[data-item-id="blank1"]') || doc.querySelector('li[data-item-id="blank2"]')) {
    return T.fail("all-blank thinking items must not emit view <li> records");
  }
  var ol = doc.getElementById("gchat-stream");
  var cards = 0;
  for (var i = 0; i < ol.children.length; i++) {
    var id = ol.children[i].getAttribute("data-item-id");
    if (id !== "tb1") cards += ol.children[i].querySelectorAll("details.gchat-thinking").length;
  }
  if (cards !== 0) return T.fail("no empty thinking disclosures may render outside tb1, got " + cards);
  return T.ok();
`)
}

func subtestStandaloneThinkingCoalescedWhenAdjacent(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  function upsert(item) { T.batch("message.upsert", { item: item }); }
  function liOf(id) { return doc.querySelector('#gchat-stream li[data-item-id="' + id + '"]'); }

  upsert({ id: "sa", kind: "thinking", thinking: "standalone A", streaming: false });
  upsert({ id: "sb", kind: "thinking", thinking: "standalone B", streaming: true, turn_id: "" });
  upsert({ id: "ub-stand", kind: "user", markdown: "boundary" });
  upsert({ id: "sc", kind: "thinking", thinking: "standalone C", turn_id: "" });

  if (!liOf("sa") || !liOf("sa").querySelector("details.gchat-thinking")) return T.fail("merged standalone card missing at sa");
  if (liOf("sb")) return T.fail("adjacent standalone sb must merge into sa");
  if (liOf("sc") === null) return T.fail("standalone sc after user boundary must stay separate");
  var preA = liOf("sa").querySelector("details.gchat-thinking pre");
  if (!preA || preA.textContent !== "standalone A\n\nstandalone B") return T.fail("standalone merged text wrong");
  if (liOf("sa").querySelector("details.gchat-thinking").getAttribute("data-streaming") !== "1") {
    return T.fail("standalone merged streaming must reflect any member streaming");
  }
  var preC = liOf("sc").querySelector("details.gchat-thinking pre");
  if (!preC || preC.textContent !== "standalone C") return T.fail("standalone sc text wrong");

  // Non-thinking items (user or tool with empty turn_id) break adjacency: sd and se do not merge.
  upsert({ id: "mid-user", kind: "user", markdown: "another boundary" });
  upsert({ id: "sd", kind: "thinking", thinking: "standalone D" });
  upsert({ id: "mid-tool", kind: "tool", tool: { name: "ls", status: "ok", args: "{}", output: "x" } });
  upsert({ id: "se", kind: "thinking", thinking: "standalone E" });
  if (!liOf("sd") || !liOf("se")) return T.fail("non-adjacent standalone thinking items must not merge");
  if (doc.querySelectorAll("#gchat-stream details.gchat-thinking").length !== 4) {
    return T.fail("expected 4 thinking disclosures total (sa merged, sc, sd, se), got " + doc.querySelectorAll("#gchat-stream details.gchat-thinking").length);
  }
  return T.ok();
`)
}

func subtestMergedThinkingScopePreviewAndTicker(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;
  function upsert(item) { T.batch("message.upsert", { item: item }); }
  function det() {
    var li = doc.querySelector('#gchat-stream li[data-item-id="tg1"]');
    return li ? li.querySelector("details.gchat-thinking") : null;
  }
  function prevSpan() {
    var d = det();
    return d ? d.querySelector("summary .gchat-preview") : null;
  }
  function setSelect(value) {
    var sel = doc.getElementById("gchat-thinking-state-select");
    sel.value = value;
    sel.dispatchEvent(new window.Event("change", { bubbles: true }));
  }

  var seg1 = "opening merged thought about architecture and invariants with enough length to overflow preview window nicely for ticker checks 0123456789";
  var seg2 = "second live segment running checks across modules with enough distinct words to make a scrolling ticker visibly advance 9876543210";
  upsert({ id: "tg1", kind: "thinking", thinking: seg1, streaming: false, turn_id: "tg" });
  upsert({ id: "tg2", kind: "thinking", thinking: seg2, streaming: true, turn_id: "tg" });

  if (doc.querySelectorAll("#gchat-stream details.gchat-thinking").length !== 1) {
    return T.fail("expected single merged thinking card for ticker test");
  }
  var d0 = det();
  if (d0.open !== true) return T.fail("streaming merged card starts open");
  if (!prevSpan() || prevSpan().textContent.length === 0) return T.fail("preview span missing or empty on merged card");

  // Real scope select collapses the merged card; collapsed streaming preview ticks.
  setSelect("collapsed");
  var d = det();
  if (d.open !== false) return T.fail("thinking scope select must collapse merged card");
  var p = prevSpan();
  var p0 = p.textContent;
  window.__advance(350);
  if (p.textContent === p0) return T.fail("merged card preview did not tick after 350ms while collapsed and streaming");
  if (det().open !== false) return T.fail("ticker must not toggle merged card open");

  // Stream append to second segment updates merged content and keeps ticker live.
  T.batch("message.append", { item_id: "tg2", from: seg2.length, text: " LIVE-MERGED-MARKER-XYZ", field: "thinking" });
  d = det();
  if (d.open !== false) return T.fail("merged card must stay collapsed under collapsed scope default after stream append");
  if ((d.querySelector("pre").textContent || "").indexOf("LIVE-MERGED-MARKER-XYZ") === -1) {
    return T.fail("merged card lost appended live segment text");
  }
  var pAfterAppend = prevSpan().textContent;
  window.__advance(700);
  if (prevSpan().textContent === pAfterAppend) return T.fail("ticker stopped after stream append on merged card");

  // Expand via scope select -> open in place (no <li> replacement).
  var liBefore = doc.querySelector('#gchat-stream li[data-item-id="tg1"]');
  setSelect("expanded");
  if (det().open !== true) return T.fail("thinking scope select expanded must open merged card");
  if (doc.querySelector('#gchat-stream li[data-item-id="tg1"]') !== liBefore) return T.fail("scope select replaced merged <li>");

  // Settle remaining segment while collapsed -> label Think, data-streaming=0, ticker stops.
  setSelect("collapsed");
  upsert({ id: "tg2", kind: "thinking", thinking: seg2 + " LIVE-MERGED-MARKER-XYZ", streaming: false, turn_id: "tg" });
  d = det();
  if (d.getAttribute("data-streaming") !== "0" || d.querySelector(".gchat-thinking-label").textContent !== "Think") {
    return T.fail("merged card must show settled state once last segment settles");
  }
  U.render(T.ctx());
  window.__advance(350);
  var settledPrev = prevSpan().textContent;
  window.__advance(700);
  if (prevSpan().textContent !== settledPrev) return T.fail("ticker must stop once merged thinking settles");
  if (G.getState().items.filter(function (it) { return it && it.kind === "thinking"; }).length !== 2) {
    return T.fail("canonical state must still hold 2 thinking items");
  }
  return T.ok();
`)
}
