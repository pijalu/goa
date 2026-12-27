// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"fmt"
	"strconv"
	"testing"
	"time"
)

type chatTimeWant struct {
	Datetime string
	Display  string
	Title    string
}

func chatTimeExpected(ms int64) chatTimeWant {
	local := time.UnixMilli(ms).In(time.Local)
	return chatTimeWant{
		Datetime: time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z"),
		Display:  fmt.Sprintf("%02d:%02d", local.Hour(), local.Minute()),
		Title: fmt.Sprintf("%04d-%02d-%02d %02d:%02d:%02d",
			local.Year(), int(local.Month()), local.Day(), local.Hour(), local.Minute(), local.Second()),
	}
}

func TestChatTimestampFormatTable(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)

	type gotTime struct {
		Valid    bool   `json:"valid"`
		Datetime string `json:"datetime"`
		Display  string `json:"display"`
		Title    string `json:"title"`
	}

	valid := []int64{1000, 60000, 1712345678901, 1735689600123, 1735689660999}
	for _, ms := range valid {
		expr := "window.GoaChat.ui.formatMessageTime(" + strconv.FormatInt(ms, 10) + ")"
		var got gotTime
		h.jsonInto(expr, &got)
		want := chatTimeExpected(ms)
		if !got.Valid {
			t.Errorf("formatMessageTime(%d) invalid, want valid", ms)
			continue
		}
		if got.Datetime != want.Datetime || got.Display != want.Display || got.Title != want.Title {
			t.Errorf("formatMessageTime(%d) = %+v, want %+v", ms, got, want)
		}
		first := h.str("JSON.stringify(" + expr + ")")
		second := h.str("JSON.stringify(" + expr + ")")
		if first != second {
			t.Errorf("formatMessageTime(%d) not stable across calls: %s vs %s", ms, first, second)
		}
	}

	invalid := []string{
		"0", "-1", "NaN", "Infinity", "-Infinity", "null", "undefined",
		`"1735689600123"`, `"not-a-time"`, "true", "{}", "1e20",
	}
	for _, expr := range invalid {
		var got gotTime
		h.jsonInto("window.GoaChat.ui.formatMessageTime("+expr+")", &got)
		if got.Valid || got.Datetime != "" || got.Display != "" || got.Title != "" {
			t.Errorf("formatMessageTime(%s) = %+v, want invalid/empty", expr, got)
		}
	}
}

func TestChatTimestampHeaders(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	msUser := int64(1735689600123)
	msAsst := int64(1735689660456)
	chatRecv(h, map[string]any{
		"v": 1, "t": "chat.events", "epoch": "epoch_1", "seq": 1,
		"ops": []any{
			map[string]any{"op": "message.upsert", "data": map[string]any{"item": map[string]any{
				"id": "10", "kind": "user", "markdown": "hi", "turn_id": "t1", "created_at_ms": msUser,
			}}},
			map[string]any{"op": "message.upsert", "data": map[string]any{"item": map[string]any{
				"id": "20", "kind": "assistant", "markdown": "answer", "turn_id": "t1", "created_at_ms": msAsst,
			}}},
			map[string]any{"op": "message.upsert", "data": map[string]any{"item": map[string]any{
				"id": "30", "kind": "tool", "turn_id": "t1", "created_at_ms": msAsst,
				"tool": map[string]any{"tool_call_id": "tc1", "name": "bash", "status": "ok", "args": "{}", "output": "out"},
			}}},
			map[string]any{"op": "message.upsert", "data": map[string]any{"item": map[string]any{
				"id": "40", "kind": "thinking", "thinking": "deep thought", "turn_id": "t1", "created_at_ms": msAsst,
			}}},
		},
	})

	var got struct {
		Total int `json:"total"`
		User  struct {
			Count    int    `json:"count"`
			Datetime string `json:"datetime"`
			Display  string `json:"display"`
			Title    string `json:"title"`
			InHead   bool   `json:"inHead"`
		} `json:"user"`
		Assistant struct {
			Count    int    `json:"count"`
			Datetime string `json:"datetime"`
			Display  string `json:"display"`
			Title    string `json:"title"`
			InHead   bool   `json:"inHead"`
		} `json:"assistant"`
		Tool     int `json:"tool"`
		Thinking int `json:"thinking"`
	}
	h.jsonInto(`(function () {
		function itemTimes(id) {
			var nodes = document.querySelectorAll('#gchat-stream li[data-item-id="' + id + '"] time.gchat-msg-time');
			var out = { count: nodes.length };
			if (nodes.length === 1) {
				out.datetime = nodes[0].getAttribute("datetime") || "";
				out.display = nodes[0].textContent;
				out.title = nodes[0].getAttribute("title") || "";
				out.inHead = !!nodes[0].closest(".gchat-msg-head");
			}
			return out;
		}
		return {
			total: document.querySelectorAll("#gchat-stream time.gchat-msg-time").length,
			user: itemTimes("10"),
			assistant: itemTimes("20"),
			tool: document.querySelectorAll('#gchat-stream li[data-item-id="30"] time.gchat-msg-time').length,
			thinking: document.querySelectorAll('#gchat-stream li[data-item-id="40"] time.gchat-msg-time').length
		};
	})()`, &got)

	wantUser := chatTimeExpected(msUser)
	wantAsst := chatTimeExpected(msAsst)
	if got.Total != 2 {
		t.Errorf("total visible times = %d, want 2", got.Total)
	}
	if got.User.Count != 1 || !got.User.InHead {
		t.Errorf("user header time count = %d inHead=%v, want 1/true", got.User.Count, got.User.InHead)
	}
	if got.User.Datetime != wantUser.Datetime || got.User.Display != wantUser.Display || got.User.Title != wantUser.Title {
		t.Errorf("user time = %+v, want %+v", got.User, wantUser)
	}
	if got.Assistant.Count != 1 || !got.Assistant.InHead {
		t.Errorf("assistant header time count = %d inHead=%v, want 1/true", got.Assistant.Count, got.Assistant.InHead)
	}
	if got.Assistant.Datetime != wantAsst.Datetime || got.Assistant.Display != wantAsst.Display || got.Assistant.Title != wantAsst.Title {
		t.Errorf("assistant time = %+v, want %+v", got.Assistant, wantAsst)
	}
	if got.Tool != 0 || got.Thinking != 0 {
		t.Errorf("tool/thinking rows must not render times: tool=%d thinking=%d", got.Tool, got.Thinking)
	}
}

func TestOptimisticTimestampStableAcrossRetryAndUpsert(t *testing.T) {
	t.Parallel()

	t.Run("OptimisticRenderAndAuthoritativeUpsert", func(t *testing.T) {
		t.Parallel()
		h := newChatHarness(t)
		h.bootDriver()

		h.run(`
			window.__advance(5000);
			var input = document.getElementById("gchat-input");
			input.value = "optimistic prompt";
			input.setSelectionRange(input.value.length, input.value.length);
			window.GoaChat.ui.submitComposer();
		`)
		optMS := h.intVal("window.GoaChat.getState().optimisticItems[0].created_at_ms")
		if optMS != 15000 {
			t.Fatalf("optimistic created_at_ms = %d, want 15000", optMS)
		}
		crid := h.str("window.GoaChat.getState().optimisticItems[0].client_request_id")

		var optTime struct {
			Count    int    `json:"count"`
			Datetime string `json:"datetime"`
			Display  string `json:"display"`
			Title    string `json:"title"`
		}
		h.jsonInto(`(function () {
			var nodes = document.querySelectorAll("#gchat-stream li.gchat-opt time.gchat-msg-time");
			var out = { count: nodes.length };
			if (nodes.length === 1) {
				out.datetime = nodes[0].getAttribute("datetime") || "";
				out.display = nodes[0].textContent;
				out.title = nodes[0].getAttribute("title") || "";
			}
			return out;
		})()`, &optTime)
		wantOpt := chatTimeExpected(optMS)
		if optTime.Count != 1 || optTime.Datetime != wantOpt.Datetime || optTime.Display != wantOpt.Display || optTime.Title != wantOpt.Title {
			t.Fatalf("optimistic time = %+v, want %+v", optTime, wantOpt)
		}

		// Non-matching upsert leaves the optimistic bubble and its timestamp alone.
		chatRecv(h, map[string]any{
			"v": 1, "t": "chat.events", "epoch": "epoch_1", "seq": 1,
			"ops": []any{map[string]any{"op": "message.upsert", "data": map[string]any{"item": map[string]any{
				"id": "500", "kind": "user", "markdown": "other tab prompt", "client_request_id": "crq_other", "created_at_ms": 1,
			}}}},
		})
		if got := h.intVal("window.GoaChat.getState().optimisticItems.length"); got != 1 {
			t.Fatalf("non-matching upsert pruned optimistic: length=%d", got)
		}
		if got := h.intVal(`document.querySelectorAll("#gchat-stream li.gchat-opt time.gchat-msg-time").length`); got != 1 {
			t.Fatalf("optimistic time count after non-matching upsert = %d, want 1", got)
		}

		// Matching authoritative upsert replaces the optimistic bubble exactly once.
		authMS := int64(20000)
		chatRecv(h, map[string]any{
			"v": 1, "t": "chat.events", "epoch": "epoch_1", "seq": 2,
			"ops": []any{map[string]any{"op": "message.upsert", "data": map[string]any{"item": map[string]any{
				"id": "501", "kind": "user", "markdown": "optimistic prompt",
				"client_request_id": crid, "created_at_ms": authMS,
			}}}},
		})
		if got := h.intVal("window.GoaChat.getState().optimisticItems.length"); got != 0 {
			t.Fatalf("matching upsert left optimistic items: length=%d", got)
		}
		var gotDOM struct {
			Bubbles  int    `json:"bubbles"`
			Times    int    `json:"times"`
			Datetime string `json:"datetime"`
		}
		h.jsonInto(`(function () {
			var lis = document.querySelectorAll("#gchat-stream li");
			var bubbles = 0, times = 0, datetime = "";
			for (var i = 0; i < lis.length; i++) {
				if ((lis[i].textContent || "").indexOf("optimistic prompt") < 0) continue;
				bubbles++;
				var ts = lis[i].querySelectorAll("time.gchat-msg-time");
				times += ts.length;
				if (ts.length === 1) datetime = ts[0].getAttribute("datetime") || "";
			}
			return { bubbles: bubbles, times: times, datetime: datetime };
		})()`, &gotDOM)
		if gotDOM.Bubbles != 1 || gotDOM.Times != 1 {
			t.Fatalf("authoritative replacement bubbles=%d times=%d, want 1/1", gotDOM.Bubbles, gotDOM.Times)
		}
		wantAuth := chatTimeExpected(authMS)
		if gotDOM.Datetime != wantAuth.Datetime {
			t.Fatalf("authoritative datetime = %q, want %q", gotDOM.Datetime, wantAuth.Datetime)
		}
	})

	t.Run("RetryPreservesCreatedAtMS", func(t *testing.T) {
		t.Parallel()
		h := newChatHarness(t)
		h.bootDriver()

		h.run(`
			window.__advance(2000);
			var input = document.getElementById("gchat-input");
			input.value = "retry prompt";
			input.setSelectionRange(input.value.length, input.value.length);
			window.__aid = window.GoaChat.ui.submitComposer();
		`)
		aid := h.str("window.__aid")
		origMS := h.intVal("window.GoaChat.getState().optimisticItems[0].created_at_ms")
		if origMS != 12000 {
			t.Fatalf("optimistic created_at_ms = %d, want 12000", origMS)
		}
		chatRecv(h, map[string]any{
			"v": 1, "t": "chat.ack", "id": aid,
			"data": map[string]any{"ok": false, "code": "turn_busy", "message": "turn busy"},
		})
		if got := h.str("window.GoaChat.getState().optimisticItems[0].status"); got != "failed" {
			t.Fatalf("optimistic status = %q, want failed", got)
		}
		if got := h.intVal(`document.querySelectorAll("#gchat-stream li.gchat-opt-failed time.gchat-msg-time").length`); got != 1 {
			t.Fatalf("failed optimistic time count = %d, want 1", got)
		}

		// Advance the clock before retry: the original creation time must be reused.
		chatExpectModalJS(t, h, `
  var doc = window.document, T = window.__t;
  window.__advance(5000);
  var li = doc.querySelector("#gchat-stream li.gchat-opt-failed");
  if (!li) return T.fail("failed optimistic bubble missing");
  var buttons = li.querySelectorAll("button");
  var retry = null;
  for (var i = 0; i < buttons.length; i++) if (buttons[i].textContent === "Retry") retry = buttons[i];
  if (!retry) return T.fail("Retry button missing");
  retry.click();
  var st = window.GoaChat.getState();
  if (st.optimisticItems.length !== 1) return T.fail("retry must keep exactly one optimistic item, got " + st.optimisticItems.length);
  if (st.optimisticItems[0].created_at_ms !== `+strconv.FormatInt(origMS, 10)+`) {
    return T.fail("retry changed created_at_ms: " + st.optimisticItems[0].created_at_ms);
  }
  if (st.optimisticItems[0].status !== "sending") return T.fail("retry optimistic status must be sending");
  var lis = doc.querySelectorAll("#gchat-stream li");
  var bubbles = 0;
  for (var j = 0; j < lis.length; j++) {
    if ((lis[j].textContent || "").indexOf("retry prompt") >= 0) bubbles++;
  }
  if (bubbles !== 1) return T.fail("retry must render exactly one bubble, got " + bubbles);
  var times = doc.querySelectorAll("#gchat-stream li.gchat-opt time.gchat-msg-time");
  if (times.length !== 1) return T.fail("retry must render exactly one time, got " + times.length);
  if (times[0].getAttribute("datetime") !== "`+chatTimeExpected(origMS).Datetime+`") {
    return T.fail("retry changed datetime to " + times[0].getAttribute("datetime"));
  }
  var submits = T.actionsOf("prompt.submit");
  if (submits.length !== 1) return T.fail("retry must enqueue one new prompt.submit, got " + submits.length);
  return T.ok();
`)
	})
}

func TestChatTimestampStreamingStable(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	ms := int64(1735689600123)
	chatRecv(h, map[string]any{
		"v": 1, "t": "chat.events", "epoch": "epoch_1", "seq": 1,
		"ops": []any{map[string]any{"op": "message.upsert", "data": map[string]any{"item": map[string]any{
			"id": "77", "kind": "assistant", "markdown": "", "streaming": true,
			"turn_id": "t1", "created_at_ms": ms,
		}}}},
	})
	timersBefore := h.intVal("window.__pendingTimers().length")
	want := chatTimeExpected(ms)

	readTime := func(t *testing.T) struct {
		Count    int    `json:"count"`
		Datetime string `json:"datetime"`
		Display  string `json:"display"`
		Title    string `json:"title"`
		Body     string `json:"body"`
	} {
		t.Helper()
		var out struct {
			Count    int    `json:"count"`
			Datetime string `json:"datetime"`
			Display  string `json:"display"`
			Title    string `json:"title"`
			Body     string `json:"body"`
		}
		h.jsonInto(`(function () {
			var li = document.querySelectorAll('#gchat-stream li[data-item-id="77"]');
			if (li.length !== 1) return { count: -1, body: "" };
			var times = li[0].querySelectorAll("time.gchat-msg-time");
			var out = { count: times.length, body: li[0].textContent || "" };
			if (times.length === 1) {
				out.datetime = times[0].getAttribute("datetime") || "";
				out.display = times[0].textContent;
				out.title = times[0].getAttribute("title") || "";
			}
			return out;
		})()`, &out)
		return out
	}

	first := readTime(t)
	if first.Count != 1 || first.Datetime != want.Datetime || first.Display != want.Display || first.Title != want.Title {
		t.Fatalf("initial streaming time = %+v, want %+v", first, want)
	}
	if h.intVal(`(function () {
		var p = document.querySelector('#gchat-stream li[data-item-id="77"] .gchat-msg-placeholder');
		return p ? 1 : 0;
	})()`) != 1 {
		t.Fatalf("streaming blank assistant must show a placeholder")
	}

	chatRecv(h, map[string]any{
		"v": 1, "t": "chat.events", "epoch": "epoch_1", "seq": 2,
		"ops": []any{map[string]any{"op": "message.append", "data": map[string]any{
			"item_id": "77", "from": 0, "text": "Hel", "field": "markdown",
		}}},
	})
	second := readTime(t)
	if second.Count != 1 || second.Datetime != want.Datetime || second.Display != want.Display || second.Title != want.Title {
		t.Fatalf("time changed after first append: %+v, want %+v", second, want)
	}

	chatRecv(h, map[string]any{
		"v": 1, "t": "chat.events", "epoch": "epoch_1", "seq": 3,
		"ops": []any{map[string]any{"op": "message.append", "data": map[string]any{
			"item_id": "77", "from": 3, "text": "lo", "field": "markdown",
		}}},
	})
	third := readTime(t)
	if third.Count != 1 || third.Datetime != want.Datetime || third.Display != want.Display || third.Title != want.Title {
		t.Fatalf("time changed after second append: %+v, want %+v", third, want)
	}
	if got := h.str(`document.querySelector('#gchat-stream li[data-item-id="77"] .gchat-body').textContent`); got != "Hello" {
		t.Fatalf("streamed body = %q, want Hello", got)
	}
	if h.intVal(`(function () {
		var li = document.querySelector('#gchat-stream li[data-item-id="77"]');
		return li.querySelectorAll(".gchat-msg-placeholder").length;
	})()`) != 0 {
		t.Fatalf("content must replace the streaming placeholder")
	}
	if got := h.intVal("window.__pendingTimers().length"); got != timersBefore {
		t.Fatalf("timestamp rendering must not create timers: before=%d after=%d", timersBefore, got)
	}
}

func TestChatTimestampSnapshotAndHistoryPrepend(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	ms20 := int64(1700000000123)
	ms21 := int64(1700000060456)
	ms10 := int64(1699999900789)
	chatRecv(h, chatSnapshotEnv("sess_live_1", "epoch_1", 0, []any{
		map[string]any{"id": "20", "kind": "user", "markdown": "m20", "created_at_ms": ms20},
		map[string]any{"id": "21", "kind": "assistant", "markdown": "m21", "created_at_ms": ms21},
	}, map[string]any{
		"oldest_cursor": "cur20",
		"theme":         map[string]any{"mode": "dark", "vars": map[string]any{}},
	}))

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t;
  var doc = window.document;
  var ol = doc.getElementById("gchat-stream");
  var scroller = doc.getElementById("gchat-scroll");
  U.render(T.ctx());

  function timeOf(id) {
    var lis = doc.querySelectorAll('#gchat-stream li[data-item-id="' + id + '"]');
    if (lis.length !== 1) return null;
    var ts = lis[0].querySelectorAll("time.gchat-msg-time");
    if (ts.length !== 1) return { count: ts.length };
    return { count: 1, datetime: ts[0].getAttribute("datetime"), display: ts[0].textContent, title: ts[0].getAttribute("title") };
  }
  var t20 = timeOf("20");
  if (!t20 || t20.count !== 1 || t20.datetime !== "`+chatTimeExpected(ms20).Datetime+`" || t20.display !== "`+chatTimeExpected(ms20).Display+`") {
    return T.fail("snapshot item 20 timestamp wrong: " + JSON.stringify(t20));
  }
  var t21 = timeOf("21");
  if (!t21 || t21.count !== 1 || t21.datetime !== "`+chatTimeExpected(ms21).Datetime+`" || t21.display !== "`+chatTimeExpected(ms21).Display+`") {
    return T.fail("snapshot item 21 timestamp wrong: " + JSON.stringify(t21));
  }

  // Advance client clock far ahead; restoring/prepending must use server values.
  window.__advance(999999999);
  var li20Before = doc.querySelectorAll('#gchat-stream li[data-item-id="20"]')[0];
  var time20Before = li20Before.querySelector("time.gchat-msg-time");

  window.__queueHTTP({ ok: true, status: 200, data: {
    items: [
      { id: "10", kind: "user", markdown: "older 10", created_at_ms: `+strconv.FormatInt(ms10, 10)+` },
      { id: "20", kind: "user", markdown: "OVERLAP_DUPLICATE_20", created_at_ms: 123 }
    ],
    oldest_cursor: "cur10",
    has_more: false,
    epoch: G.getState().epoch
  } });
  U.loadOlderHistory();

  var t10 = timeOf("10");
  if (!t10 || t10.count !== 1 || t10.datetime !== "`+chatTimeExpected(ms10).Datetime+`" || t10.display !== "`+chatTimeExpected(ms10).Display+`") {
    return T.fail("history-prepended item timestamp wrong: " + JSON.stringify(t10));
  }
  var li20After = doc.querySelectorAll('#gchat-stream li[data-item-id="20"]')[0];
  if (li20After !== li20Before) return T.fail("history prepend must preserve keyed existing node");
  var time20After = li20After.querySelector("time.gchat-msg-time");
  if (time20After !== time20Before) return T.fail("history prepend must not replace existing timestamp node");
  if (time20After.getAttribute("datetime") !== "`+chatTimeExpected(ms20).Datetime+`") {
    return T.fail("history prepend overwrote existing timestamp: " + time20After.getAttribute("datetime"));
  }
  if (document.querySelectorAll("#gchat-stream time.gchat-msg-time").length !== 3) {
    return T.fail("expected exactly 3 times after prepend, got " + document.querySelectorAll("#gchat-stream time.gchat-msg-time").length);
  }
  return T.ok();
`)
}

func TestChatAssistantEmptyStateMatrix(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;

  function upsert(item) { T.batch("message.upsert", { item: item }); }
  function li(id) {
    var lis = doc.querySelectorAll('#gchat-stream li[data-item-id="' + id + '"]');
    return lis.length === 1 ? lis[0] : null;
  }
  function ph(id) {
    var n = li(id);
    return n ? n.querySelector(".gchat-msg-placeholder") : null;
  }
  function copyButton(id) {
    var n = li(id);
    if (!n) return null;
    var bs = n.querySelectorAll("button");
    for (var i = 0; i < bs.length; i++) if (bs[i].textContent === "Copy") return bs[i];
    return null;
  }

  upsert({ id: "a1", kind: "assistant", markdown: "", streaming: true, turn_id: "ts1" });
  upsert({ id: "a2", kind: "assistant", markdown: "  \n\t ", streaming: true, turn_id: "ts2" });
  upsert({ id: "a3", kind: "assistant", markdown: "", turn_id: "tb1" });
  upsert({ id: "a4", kind: "assistant", markdown: "  \n ", turn_id: "tw1" });
  upsert({ id: "a5", kind: "assistant", markdown: "  real answer  ", turn_id: "tc1" });
  upsert({ id: "a6", kind: "assistant", markdown: "", error_text: "Provider failed: boom", turn_id: "te1" });
  upsert({ id: "a7", kind: "assistant", markdown: "", streaming: true, turn_id: "tcan" });
  T.batch("turn.finished", { turn_id: "tcan", status: "cancelled" });

  var p1 = ph("a1");
  if (!p1 || p1.textContent !== "Waiting for response…") return T.fail("streaming blank placeholder wrong: " + (p1 && p1.textContent));
  if (p1.getAttribute("class").indexOf("gchat-msg-placeholder-waiting") === -1) return T.fail("streaming placeholder class wrong: " + p1.getAttribute("class"));
  if (copyButton("a1")) return T.fail("streaming blank must not show Copy");
  if (li("a1").querySelectorAll(".gchat-md").length !== 0) return T.fail("streaming blank must not render a markdown body");

  var p2 = ph("a2");
  if (!p2 || p2.textContent !== "Waiting for response…") return T.fail("streaming whitespace placeholder wrong: " + (p2 && p2.textContent));
  if (copyButton("a2")) return T.fail("streaming whitespace must not show Copy");

  var p3 = ph("a3");
  if (!p3 || p3.textContent !== "No text response") return T.fail("settled blank placeholder wrong: " + (p3 && p3.textContent));
  if (p3.getAttribute("class").indexOf("gchat-msg-placeholder-empty") === -1) return T.fail("settled placeholder class wrong: " + p3.getAttribute("class"));
  if (copyButton("a3")) return T.fail("settled blank must not show Copy");
  if (li("a3").querySelectorAll(".gchat-md").length !== 0) return T.fail("settled blank must not render a markdown body");

  var p4 = ph("a4");
  if (!p4 || p4.textContent !== "No text response") return T.fail("settled whitespace placeholder wrong: " + (p4 && p4.textContent));
  if (copyButton("a4")) return T.fail("settled whitespace must not show Copy");

  if (ph("a5")) return T.fail("non-empty assistant must not show placeholder");
  var body5 = li("a5").querySelectorAll(".gchat-body");
  if (body5.length !== 1) return T.fail("non-empty assistant must render markdown body");
  var copy5 = copyButton("a5");
  if (!copy5) return T.fail("non-empty assistant must show Copy");
  copy5.click();
  if (window.__clipboard.text !== "  real answer  ") {
    return T.fail("Copy must preserve exact original text, got: " + JSON.stringify(window.__clipboard.text));
  }

  if (ph("a6")) return T.fail("error assistant must not show a no-text placeholder");
  var banners = li("a6").querySelectorAll(".gchat-banner-error");
  if (banners.length !== 1 || banners[0].textContent !== "Provider failed: boom") {
    return T.fail("error assistant must show supplied safe error banner");
  }
  if (copyButton("a6")) return T.fail("blank error assistant must not show Copy");

  var item7 = G.getState().itemsByID.get("a7");
  if (!item7 || item7.streaming !== false) return T.fail("cancelled turn must clear streaming");
  var p7 = ph("a7");
  if (!p7 || p7.textContent !== "Response stopped") return T.fail("cancelled blank placeholder wrong: " + (p7 && p7.textContent));
  if (p7.getAttribute("class").indexOf("gchat-msg-placeholder-stopped") === -1) return T.fail("cancelled placeholder class wrong: " + p7.getAttribute("class"));
  if (copyButton("a7")) return T.fail("cancelled blank must not show Copy");

  // Unknown cancellation state falls back to the neutral no-text state.
  upsert({ id: "a8", kind: "assistant", markdown: "", turn_id: "tunknown" });
  var p8 = ph("a8");
  if (!p8 || p8.textContent !== "No text response") return T.fail("unknown-turn blank placeholder wrong: " + (p8 && p8.textContent));

  // Pure state selector matches the rendered matrix.
  if (U.assistantContentState({ kind: "assistant", markdown: "", streaming: true }, {}) !== "streaming") return T.fail("state selector streaming wrong");
  if (U.assistantContentState({ kind: "assistant", markdown: " \n ", streaming: false }, {}) !== "empty") return T.fail("state selector blank wrong");
  if (U.assistantContentState({ kind: "assistant", markdown: "", error_text: "boom" }, {}) !== "error") return T.fail("state selector error wrong");
  if (U.assistantContentState({ kind: "assistant", markdown: "text" }, {}) !== "content") return T.fail("state selector content wrong");
  return T.ok();
`)
}
