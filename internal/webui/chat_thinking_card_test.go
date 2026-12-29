// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strings"
	"testing"
)

func TestToolCardTitleAndMessageCopyControl(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  T.batch("message.upsert", { item: { id: "tool-title", kind: "tool", tool: { name: "bash", status: "ok", output: "done" } } });
  T.batch("message.upsert", { item: { id: "answer-copy", kind: "assistant", model: "Goa", markdown: "answer", streaming: false } });
  var tool = doc.querySelector('#gchat-stream li[data-item-id="tool-title"]');
  if (!tool) return T.fail("tool card missing");
  if (tool.querySelectorAll(".gchat-msg-kind-label").length !== 0) return T.fail("tool card must not repeat bubble title");
  if (!tool.querySelector(".gchat-tool-summary .gchat-tool-name")) return T.fail("tool bubble title missing");
  var copies = doc.querySelectorAll(".gchat-copy-btn");
  var copy = copies.length ? copies[0] : null;
  if (!copy || !copy.querySelector(".gchat-copy-icon")) return T.fail("message copy control must use icon button");
  if (copy.getAttribute("aria-label") !== "Copy message") return T.fail("copy icon must retain accessible name");
  return T.ok();
  `)
}

// TestToolCallTitleDetailsArePlainAndBounded verifies concise text-only title details.
func TestToolCallTitleDetailsArePlainAndBounded(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
var T = window.__t, doc = window.document;
function up(id, name, args) {
  T.batch("message.upsert", { item: { id: id, kind: "tool", tool: { name: name, status: "ok", args: JSON.stringify(args) } } });
  return doc.querySelector('#gchat-stream li[data-item-id="' + id + '"]');
}
var edit = up("detail-edit", "edit", { path: "src/<img>\nfile.go", old_string: "ignored" });
var title = edit && edit.querySelector(".gchat-tool-summary-text");
if (!title || title.textContent.indexOf("src/<img> file.go") < 0) return T.fail("edit path missing or multiline not collapsed; title=" + (title && title.textContent) + "; li=" + (edit && edit.textContent));
if (edit.querySelector("img")) return T.fail("hostile path created HTML");
var search = up("detail-search", "search", { query: "needle\n<svg>", path: "internal" });
title = search && search.querySelector(".gchat-tool-summary-text");
if (!title || title.textContent.indexOf("needle <svg>") < 0 || title.textContent.indexOf("in internal") < 0) return T.fail("search detail missing or unsafe");
var longPath = new Array(90).join("x");
var write = up("detail-write", "write", { path: longPath });
title = write && write.querySelector(".gchat-tool-summary-text");
if (!title || title.textContent.length > 64 || title.textContent.slice(-1) !== "…") return T.fail("long path must truncate with ellipsis: " + (title && title.textContent));
return T.ok();
`)
}

// TestThinkingCardPrintsOneTitle proves a standalone thinking card carries a
// single title: the disclosure summary. The kind label of the message head is
// suppressed because it would repeat the very same "Thinking" text.
func TestThinkingCardPrintsOneTitle(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;

  function itemNode(id) {
    var list = doc.querySelectorAll('#gchat-stream li[data-item-id="' + id + '"]');
    return list.length === 1 ? list[0] : null;
  }
  function countOf(hay, needle) {
    var n = 0, i = 0;
    while ((i = hay.indexOf(needle, i)) !== -1) { n++; i += needle.length; }
    return n;
  }
  function upsert(item) { T.batch("message.upsert", { item: item }); }

  // Thinking is a single message bubble with one collapsible "Think" title.
  upsert({ id: "x1", kind: "thinking", thinking: "activity text" });
  var li = itemNode("x1");
  if (!li) return T.fail("standalone thinking card missing");
  if (li.querySelectorAll(".gchat-msg-kind-label").length !== 0) {
    return T.fail("standalone thinking card must not print a kind label");
  }
  var summaries = li.querySelectorAll("details.gchat-thinking summary");
  if (summaries.length !== 1) return T.fail("expected one disclosure summary, got " + summaries.length);
  var label0 = summaries[0].querySelector(".gchat-thinking-label");
  if (!label0 || label0.textContent !== "Think") {
    return T.fail("settled thinking summary label must be Think, got " + summaries[0].textContent);
  }
  if (!summaries[0].querySelector(".gchat-preview")) {
    return T.fail("thinking summary must include .gchat-preview");
  }
  var n = countOf(li.textContent || "", "Think");
  if (n !== 1) return T.fail("settled thinking card prints its title " + n + " times: " + (li.textContent || ""));

  // Adjacent standalone thinking items coalesce into one card (keyed by first
  // non-blank id x1): exactly one "Think…" and the streaming pill in the head.
  upsert({ id: "x2", kind: "thinking", thinking: "live activity", streaming: true });
  if (itemNode("x2")) return T.fail("adjacent standalone x2 must coalesce into x1 card, not a second <li>");
  li = itemNode("x1");
  if (!li) return T.fail("coalesced standalone thinking card missing at x1");
  if (li.querySelectorAll("details.gchat-thinking").length !== 1) {
    return T.fail("coalesced standalone card must contain one disclosure");
  }
  if (li.querySelectorAll(".gchat-msg-kind-label").length !== 0) {
    return T.fail("streaming thinking card must not print a kind label");
  }
  if (li.querySelectorAll(".gchat-pill").length !== 1) {
    return T.fail("streaming thinking card must keep the streaming pill");
  }
  if (countOf(li.textContent || "", "Think") !== 1) {
    return T.fail("streaming thinking card prints its title more than once: " + (li.textContent || ""));
  }
  var s2 = li.querySelector("details.gchat-thinking summary");
  var label2 = s2 && s2.querySelector(".gchat-thinking-label");
  if (!label2 || label2.textContent !== "Think…") {
    return T.fail("streaming thinking summary label must be Think…, got " + (label2 && label2.textContent));
  }
  var preMerged = li.querySelector("details.gchat-thinking pre");
  if (!preMerged || preMerged.textContent !== "activity text\n\nlive activity") {
    return T.fail("coalesced standalone card missing joined body text");
  }
  if (!s2.querySelector(".gchat-preview")) return T.fail("streaming merged thinking summary missing .gchat-preview");

  // Assistant-attached reasoning keeps its own model head label; the
  // suppression must not spread to other kinds.
  upsert({ id: "x3", kind: "assistant", model: "goa-test", markdown: "answer", thinking: "attached thought", turn_id: "tx3" });
  li = itemNode("x3");
  var labels = li.querySelectorAll(".gchat-msg-kind-label");
  if (labels.length !== 1 || labels[0].textContent !== "goa-test") {
    return T.fail("assistant card must keep its model kind label");
  }
  upsert({ id: "x4", kind: "user", markdown: "hello" });
  labels = itemNode("x4").querySelectorAll(".gchat-msg-kind-label");
  if (labels.length !== 1 || labels[0].textContent !== "You") {
    return T.fail("user card must keep its You kind label");
  }
  return T.ok();
`)
}

// TestThinkingCardCSSWrapsReasoningContent proves the stylesheet wraps plain
// pre content (reasoning activity) inside its card and keeps Markdown code
// blocks on their explicit wrap toggle.
func TestThinkingCardCSSWrapsReasoningContent(t *testing.T) {
	t.Parallel()
	src, err := chatStaticAssets.ReadFile("assets/chat.css")
	if err != nil {
		t.Fatalf("read embedded chat.css: %v", err)
	}
	css := string(src)

	pre := chatCSSMediaBlock(css, "\n.gchat-pre {")
	if pre == "" {
		t.Fatal("chat.css missing the .gchat-pre rule")
	}
	for _, decl := range []string{
		"white-space: pre-wrap",
		"overflow-wrap: anywhere",
		"word-break: break-word",
		"max-width: 100%",
	} {
		if !strings.Contains(pre, decl) {
			t.Errorf(".gchat-pre must declare %q, got: %s", decl, pre)
		}
	}

	reasoning := chatCSSMediaBlock(css, "\n.gchat-reasoning {")
	if reasoning == "" {
		t.Fatal("chat.css missing the .gchat-reasoning rule")
	}
	if !strings.Contains(reasoning, "min-width: 0") {
		t.Errorf(".gchat-reasoning must allow shrinking (min-width: 0), got: %s", reasoning)
	}
	for _, decl := range []string{"border: 0", "background: transparent", "margin: 0"} {
		if !strings.Contains(reasoning, decl) {
			t.Errorf(".gchat-reasoning must not create a nested bubble (%q), got: %s", decl, reasoning)
		}
	}

	// Markdown code blocks keep their explicit unwrapped default.
	code := chatCSSMediaBlock(css, "\n.gchat-md pre code,")
	if code == "" {
		t.Fatal("chat.css missing the .gchat-md pre code rule")
	}
	if !strings.Contains(code, "white-space: pre;") {
		t.Errorf("Markdown code blocks must stay unwrapped (white-space: pre), got: %s", code)
	}
}
