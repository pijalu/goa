// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strings"
	"testing"
)

func TestCollapsedToolAndThinkingPreviews(t *testing.T) {
	t.Parallel()
	cssBytes, err := chatStaticAssets.ReadFile("assets/chat.css")
	if err != nil {
		t.Fatalf("read chat.css: %v", err)
	}
	css := string(cssBytes)
	if !strings.Contains(css, "details[open]") || !strings.Contains(css, ".gchat-preview") {
		t.Fatal("chat.css must target details[open] .gchat-preview")
	}
	if !strings.Contains(css, "details[open] > summary .gchat-preview {\n  display: none;\n}") &&
		!strings.Contains(css, "details[open] .gchat-preview {\n  display: none;\n}") {
		t.Fatal("chat.css must hide .gchat-preview with display: none when details[open]")
	}

	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;
  if (typeof U.toolPreviewText !== "function" || typeof U.thinkingPreviewText !== "function") {
    return T.fail("toolPreviewText and thinkingPreviewText must be exposed on G.ui");
  }
  function upsert(item) { T.batch("message.upsert", { item: item }); }
  function detOf(id, sel) {
    var li = doc.querySelector('#gchat-stream li[data-item-id="' + id + '"]');
    return li ? li.querySelector(sel) : null;
  }
  function prevOf(id, sel) {
    var d = detOf(id, sel);
    if (!d) return null;
    var s = d.querySelector("summary");
    return s ? s.querySelector(".gchat-preview") : null;
  }

  var longCmd = "go test ./internal/webui -run TestCollapsedToolAndThinkingPreviews -count=1 --verbose --timeout=60s";
  upsert({ id: "p-bash", kind: "tool", tool: { name: "bash", status: "ok", args: JSON.stringify({ command: longCmd }) } });
  upsert({ id: "p-shell", kind: "tool", tool: { name: "shell", status: "ok", args: JSON.stringify({ command: "printf 'hello world'\nls -la" }) } });
  upsert({ id: "p-term", kind: "tool", tool: { name: "terminal_exec", status: "ok", args: JSON.stringify({ command: "echo terminal-ok" }) } });
  U.setDisclosureScopeOpen("tool", false);

  var pBash = prevOf("p-bash", "details.gchat-tool");
  if (!pBash) return T.fail("bash summary missing .gchat-preview span");
  if (detOf("p-bash", "details.gchat-tool").open !== false) return T.fail("bash card expected collapsed");
  if (pBash.textContent.indexOf("go test ./internal/webui") !== 0) {
    return T.fail("bash preview must start with command beginning, got " + JSON.stringify(pBash.textContent));
  }
  if (pBash.textContent.length > 72 || pBash.textContent.slice(-1) !== "…") {
    return T.fail("long bash command preview must truncate to ~72 chars with ellipsis: " + pBash.textContent.length + " " + pBash.textContent);
  }
  if (prevOf("p-shell", "details.gchat-tool").textContent !== "printf 'hello world' ls -la") {
    return T.fail("shell preview must collapse command whitespace: " + prevOf("p-shell", "details.gchat-tool").textContent);
  }
  if (prevOf("p-term", "details.gchat-tool").textContent.indexOf("echo terminal-ok") !== 0) {
    return T.fail("terminal preview must show command beginning");
  }
  if (U.toolPreviewText({ name: "exec", args: '{"command":"make test"}' }).indexOf("make test") !== 0) {
    return T.fail("toolPreviewText must recognize parsed.command for non-bash tool names");
  }

  var adds = [], i;
  for (i = 0; i < 12; i++) adds.push({ kind: "add", text: "line " + i });
  for (i = 0; i < 3; i++) adds.push({ kind: "del", text: "old " + i });
  adds.push({ kind: "ctx", text: "ctx" });
  upsert({ id: "p-edit", kind: "tool", tool: {
    name: "edit", status: "ok", args: JSON.stringify({ path: "internal/webui/assets/chat-ui.js" }), diff: adds
  } });
  upsert({ id: "p-write", kind: "tool", tool: {
    name: "write", status: "ok", args: JSON.stringify({ file_path: "docs/notes/todo.md", content: "abc" }),
    diff: [{ kind: "add", text: "a" }, { kind: "del", text: "b" }]
  } });
  upsert({ id: "p-size-fallback", kind: "tool", tool: {
    name: "write", status: "ok", args: JSON.stringify({ filename: "notes/a.txt", content: "hello world" })
  } });
  upsert({ id: "p-search", kind: "tool", tool: {
    name: "search", status: "ok", args: JSON.stringify({ query: "needle", path: "internal" })
  } });

  var pEdit = prevOf("p-edit", "details.gchat-tool");
  if (!pEdit || pEdit.textContent.indexOf("chat-ui.js") === -1 || pEdit.textContent.indexOf("+12/-3") === -1) {
    return T.fail("edit preview must show file name and +12/-3 from diff, got " + (pEdit && pEdit.textContent));
  }
  var pWrite = prevOf("p-write", "details.gchat-tool");
  if (!pWrite || pWrite.textContent.indexOf("todo.md") === -1 || pWrite.textContent.indexOf("+1/-1") === -1) {
    return T.fail("write preview must support file_path and diff counts, got " + (pWrite && pWrite.textContent));
  }
  var pFallback = prevOf("p-size-fallback", "details.gchat-tool");
  if (!pFallback || pFallback.textContent.indexOf("a.txt") === -1 || pFallback.textContent.indexOf("11 B") === -1) {
    return T.fail("write without diff must show content byte size fallback, got " + (pFallback && pFallback.textContent));
  }
  var pSearch = prevOf("p-search", "details.gchat-tool");
  if (!pSearch || pSearch.textContent.indexOf("needle") === -1) {
    return T.fail("other tool preview must keep toolCallDetail/summary fallback");
  }

  var longThink = "Considering the architecture and edge cases for the disclosure menu and ticker behavior across reconnects and slow streams";
  upsert({ id: "p-th", kind: "thinking", thinking: longThink, streaming: false, turn_id: "p-t1" });
  upsert({ id: "p-m", kind: "assistant", markdown: "reply", thinking: "Assistant reasoning opening words here", streaming: false, turn_id: "p-t2" });
  var thPrev = prevOf("p-th", "details.gchat-thinking");
  if (!thPrev) return T.fail("thinking summary missing .gchat-preview span");
  if (detOf("p-th", "details.gchat-thinking").open !== false) return T.fail("settled thinking should start collapsed");
  if (thPrev.textContent.length > 80 || thPrev.textContent.slice(-1) !== "…" || longThink.indexOf(thPrev.textContent.slice(0, 30)) !== 0) {
    return T.fail("thinking preview must show ~80-char beginning of message with ellipsis: " + thPrev.textContent);
  }
  if (prevOf("p-m", "details.gchat-thinking").textContent.indexOf("Assistant reasoning opening words") !== 0) {
    return T.fail("assistant reasoning preview must show reasoning start");
  }

  // Show reasoning off hides the whole disclosure (including preview) from view.
  U.setShowThinking(false);
  if (!detOf("p-th", "details.gchat-thinking").hidden || prevOf("p-th", "details.gchat-thinking").closest("[hidden]") === null) {
    return T.fail("thinking preview must stay inside hidden details when Show reasoning is off");
  }
  U.setShowThinking(true);
  return T.ok();
  `)
}

func TestCollapsedStreamingPreviewTicksAndStops(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;
  function upsert(item) { T.batch("message.upsert", { item: item }); }
  function detOf(id, sel) {
    var li = doc.querySelector('#gchat-stream li[data-item-id="' + id + '"]');
    return li ? li.querySelector(sel) : null;
  }
  function prevNode(id, sel) {
    var d = detOf(id, sel);
    var s = d && d.querySelector("summary");
    return s ? s.querySelector(".gchat-preview") : null;
  }
  function tickerTimerCount() {
    var p = window.__pendingTimers(), n = 0;
    for (var i = 0; i < p.length; i++) if (p[i].delay === 350) n++;
    return n;
  }

  if (tickerTimerCount() !== 0) return T.fail("no ticker timer should run at idle baseline");

  var longThink = "";
  for (var i = 0; i < 30; i++) longThink += "segment-" + i + "-thinking-content ";
  var longCmd = "";
  for (var j = 0; j < 25; j++) longCmd += "echo step" + j + " && ";
  longCmd += "done";

  upsert({ id: "s-th", kind: "thinking", thinking: longThink, streaming: true, turn_id: "st-1" });
  upsert({ id: "s-tool", kind: "tool", tool: { name: "bash", status: "running", args: JSON.stringify({ command: longCmd }), output: "" } });
  upsert({ id: "s-pend", kind: "tool", tool: { name: "write", status: "pending", args: JSON.stringify({ path: "out.txt", content: longThink }) } });

  var thDet0 = detOf("s-th", "details.gchat-thinking");
  var toolDet0 = detOf("s-tool", "details.gchat-tool");
  if (!thDet0.open || !toolDet0.open) return T.fail("streaming disclosures start open by default");
  if (tickerTimerCount() !== 0) return T.fail("expanded streaming disclosures must not run ticker");

  U.setDisclosureScopeOpen("thinking", false);
  U.setDisclosureScopeOpen("tool", false);
  var thDet = detOf("s-th", "details.gchat-thinking");
  var toolDet = detOf("s-tool", "details.gchat-tool");
  var pendDet = detOf("s-pend", "details.gchat-tool");
  if (thDet.open || toolDet.open || pendDet.open) return T.fail("scope collapse must collapse streaming disclosures");

  var thPrev = prevNode("s-th", "details.gchat-thinking");
  var toolPrev = prevNode("s-tool", "details.gchat-tool");
  var pendPrev = prevNode("s-pend", "details.gchat-tool");
  var th0 = thPrev.textContent, tool0 = toolPrev.textContent, pend0 = pendPrev.textContent;

  window.__advance(350);
  if (thPrev.textContent === th0 || toolPrev.textContent === tool0 || pendPrev.textContent === pend0) {
    return T.fail("preview text must change after one 350ms tick while collapsed and streaming");
  }
  thDet = detOf("s-th", "details.gchat-thinking");
  toolDet = detOf("s-tool", "details.gchat-tool");
  if (thDet.open !== false || toolDet.open !== false) return T.fail("ticker must never change details.open");
  if (tickerTimerCount() !== 1) return T.fail("all collapsed streaming disclosures must share one 350ms timer, got " + tickerTimerCount());

  // Normal renders while ticking never multiply or reset timers.
  G.ui.render(T.ctx());
  G.ui.render(T.ctx());
  if (tickerTimerCount() !== 1) return T.fail("idle renders multiplied ticker timers: " + tickerTimerCount());

  // Live stream update refreshes preview from latest content and keeps ticking.
  var extra = " LIVE-UPDATE-MARKER-XYZ appended stream chunk";
  T.batch("message.append", { item_id: "s-th", from: longThink.length, text: extra, field: "thinking" });
  thPrev = prevNode("s-th", "details.gchat-thinking");
  if ((thPrev.textContent + " " + (detOf("s-th", "details.gchat-thinking").textContent || "")).indexOf("LIVE-UPDATE-MARKER-XYZ") === -1) {
    return T.fail("streaming update must render latest thinking content");
  }
  window.__advance(350);
  if (tickerTimerCount() !== 1) return T.fail("ticker must still run once after stream update");

  // Expanding thinking via summary click stops its ticker while tool ticker continues.
  thDet = detOf("s-th", "details.gchat-thinking");
  thDet.querySelector("summary").click();
  if (thDet.open !== true) return T.fail("summary click must expand thinking disclosure");
  thPrev = prevNode("s-th", "details.gchat-thinking");
  var thStoppedAt = thPrev.textContent;
  var toolBefore = toolPrev.textContent;
  window.__advance(350);
  if (thPrev.textContent !== thStoppedAt) return T.fail("expanded thinking preview kept ticking");
  if (toolPrev.textContent === toolBefore) return T.fail("collapsed streaming tool must continue ticking while thinking expanded");

  // Bare .open=true without event also stops ticker on next timer check.
  U.setDisclosureScopeOpen("thinking", false);
  thDet = detOf("s-th", "details.gchat-thinking");
  thDet.open = true;
  window.__advance(350);
  thPrev = prevNode("s-th", "details.gchat-thinking");
  var afterBareExpand = thPrev.textContent;
  window.__advance(350);
  // Tool is still collapsed-streaming so its ticker runs, but thinking must not change.
  if (thPrev.textContent !== afterBareExpand) return T.fail("bare .open=true must stop thinking preview from ticking");

  // Collapse thinking again, then expand ALL via scope -> all timers stop completely.
  U.setDisclosureScopeOpen("thinking", false);
  window.__advance(350);
  if (tickerTimerCount() !== 1) return T.fail("re-collapsing thinking must restart single shared timer");
  U.setDisclosureScopeOpen("all", true);
  if (tickerTimerCount() !== 0) return T.fail("expanding all must clear ticker timer immediately");
  thPrev = prevNode("s-th", "details.gchat-thinking");
  var frozen = thPrev.textContent;
  window.__advance(2000);
  if (thPrev.textContent !== frozen || tickerTimerCount() !== 0) return T.fail("no ticker callbacks may fire after expand all");

  // Re-collapse then settle both items: previews settle to static base and timers stay cleared.
  U.setDisclosureScopeOpen("all", false);
  window.__advance(350);
  if (tickerTimerCount() !== 1) return T.fail("collapse all while streaming must start ticker");
  upsert({ id: "s-th", kind: "thinking", thinking: longThink + extra, streaming: false, turn_id: "st-1" });
  upsert({ id: "s-tool", kind: "tool", tool: { name: "bash", status: "ok", args: JSON.stringify({ command: longCmd }), output: "done" } });
  upsert({ id: "s-pend", kind: "tool", tool: { name: "write", status: "ok", args: JSON.stringify({ path: "out.txt", content: longThink }) } });
  if (tickerTimerCount() !== 0) return T.fail("settling items must clear ticker timer completely, got " + tickerTimerCount());
  thPrev = prevNode("s-th", "details.gchat-thinking");
  toolPrev = prevNode("s-tool", "details.gchat-tool");
  var thSettled = thPrev.textContent, toolSettled = toolPrev.textContent;
  if (thSettled.indexOf("segment-0-thinking-content") !== 0 || toolSettled.indexOf("echo step0") !== 0) {
    return T.fail("settled collapsed previews must show non-ticking base preview, got " + thSettled + " / " + toolSettled);
  }
  window.__advance(3000);
  if (thPrev.textContent !== thSettled || toolPrev.textContent !== toolSettled || tickerTimerCount() !== 0) {
    return T.fail("preview must not change or fire timers once settled");
  }
  return T.ok();
  `)
}
