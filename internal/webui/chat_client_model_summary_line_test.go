// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strings"
	"testing"
)

// The model summary is one horizontal status-bar element: #gchat-model-summary
// holds a single nowrap row (#gchat-model-line) carrying model provider/name/
// level/quota spans, usage figures (#gchat-usage-line), and the inline context
// meter (#gchat-context-indicator: <progress> + percentage text). No separate
// #gchat-context-chat-slot row may float above #gchat-scroll.

func TestModelSummaryRendersSingleLineWithInlineContextMeter(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  var summary = doc.getElementById("gchat-model-summary");
  var line = doc.getElementById("gchat-model-line");
  if (!summary || !line) return T.fail("model summary or line missing");
  if (summary.childNodes.length !== 1 || summary.children.length !== 1 || summary.children[0] !== line) {
    return T.fail("model summary must have exactly one child (#gchat-model-line), got " + summary.childNodes.length);
  }
  var ids = [
    "gchat-usage-line", "gchat-context-indicator", "gchat-model-line-provider",
    "gchat-model-line-name", "gchat-model-line-level", "gchat-model-line-quota"
  ];
  for (var i = 0; i < ids.length; i++) {
    var node = doc.getElementById(ids[i]);
    if (!node) return T.fail("missing #" + ids[i]);
    if (node.parentNode !== line || !line.contains(node)) {
      return T.fail("#" + ids[i] + " must be a direct child of #gchat-model-line");
    }
    if (node.getAttribute("style") !== null) return T.fail("#" + ids[i] + " must not carry inline style");
  }
  var indicator = doc.getElementById("gchat-context-indicator");
  var prog = doc.getElementById("gchat-context-progress");
  var pct = doc.getElementById("gchat-context-text");
  if (!prog || prog.tagName !== "PROGRESS" || !prog.classList.contains("gchat-context-meter")) {
    return T.fail("#gchat-context-progress must be a <progress class=gchat-context-meter>");
  }
  if (prog.parentNode !== indicator || !pct || pct.parentNode !== indicator) {
    return T.fail("#gchat-context-indicator must contain the progress bar and percentage text");
  }
  if (doc.getElementById("gchat-context-chat-slot")) {
    return T.fail("#gchat-context-chat-slot floating row must not exist");
  }
  var top = doc.getElementById("gchat-topbar");
  if (top && (top.contains(summary) || top.contains(indicator))) {
    return T.fail("model summary and context indicator must live outside #gchat-topbar");
  }
  var bar = doc.getElementById("gchat-status-bar");
  if (!bar || !bar.contains(summary) || !bar.contains(indicator)) {
    return T.fail("model summary and inline context indicator must live in #gchat-status-bar");
  }
  var main = doc.querySelector(".gchat-main");
  if (main) {
    for (var c = 0; c < main.children.length; c++) {
      if (main.children[c].classList.contains("gchat-context-chat-slot")) {
        return T.fail("no .gchat-context-chat-slot row may sit in .gchat-main");
      }
    }
  }

  T.batch("model.changed", { model: { provider: "zai", model: "glm-5.4" } });
  T.batch("status.changed", { total_input_tokens: 1500, context_tokens: 5000, context_max_tokens: 10000 });
  var usage = doc.getElementById("gchat-usage-line");
  if (usage.textContent.indexOf("↑1.5K") === -1 || usage.textContent.indexOf("50%/10K") === -1) {
    return T.fail("usage text must keep TUI figures alongside meter: " + usage.textContent);
  }
  if (pct.textContent !== "50%") return T.fail("meter percent must read 50%, got " + pct.textContent);
  if (Number(prog.getAttribute("value")) !== 5000 || Number(prog.getAttribute("max")) !== 10000) {
    return T.fail("progress max/value must track tokens, got max=" + prog.getAttribute("max") + " value=" + prog.getAttribute("value"));
  }
  if (line.textContent.indexOf("(zai) glm-5.4") === -1 || line.textContent.indexOf("50%") === -1) {
    return T.fail("single line must carry model info and usage: " + JSON.stringify(line.textContent));
  }
  return T.ok();
  `)
}

func TestModelSummaryOmitsOffThinkingAndUnhidesWhenSet(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  T.batch("model.changed", { model: { provider: "zai", model: "glm-5.4" } });
  var level = doc.getElementById("gchat-model-line-level");
  var line = doc.getElementById("gchat-model-line");
  if (!level) return T.fail("level span missing");

  var cases = [
    { level: "", hidden: true, text: "", dataLevel: null },
    { level: "off", hidden: true, text: "", dataLevel: null },
    { level: "high", hidden: false, text: " • high", dataLevel: "high" },
    { level: "off", hidden: true, text: "", dataLevel: null },
    { level: "low", hidden: false, text: " • low", dataLevel: "low" },
    { level: "", hidden: true, text: "", dataLevel: null },
    { level: "xhigh", hidden: false, text: " • xhigh", dataLevel: "xhigh" }
  ];
  for (var i = 0; i < cases.length; i++) {
    var tc = cases[i];
    T.batch("status.changed", { thinking_level: tc.level });
    if (level.hidden !== tc.hidden) {
      return T.fail("case " + i + " level=" + JSON.stringify(tc.level) + ": hidden=" + level.hidden + ", want " + tc.hidden);
    }
    if (level.textContent !== tc.text) {
      return T.fail("case " + i + " level=" + JSON.stringify(tc.level) + ": text=" + JSON.stringify(level.textContent) + ", want " + JSON.stringify(tc.text));
    }
    if (level.getAttribute("data-level") !== tc.dataLevel) {
      return T.fail("case " + i + ": data-level=" + level.getAttribute("data-level") + ", want " + tc.dataLevel);
    }
    if (line.textContent.indexOf("• off") !== -1 || line.textContent.indexOf(" • ") !== -1 && tc.hidden) {
      return T.fail("case " + i + ": hidden level must leave no separator on line: " + JSON.stringify(line.textContent));
    }
  }
  return T.ok();
  `)
}

func TestContextProgressMeterToneFollowsTUIThresholds(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  var prog = doc.getElementById("gchat-context-progress");
  var pct = doc.getElementById("gchat-context-text");
  if (!prog || !pct) return T.fail("context progress elements missing");
  var cases = [
    { cur: 0, max: 100000, tone: "normal" },
    { cur: 70000, max: 100000, tone: "normal" },
    { cur: 70500, max: 100000, tone: "warn" },
    { cur: 75000, max: 100000, tone: "warn" },
    { cur: 90000, max: 100000, tone: "warn" },
    { cur: 90500, max: 100000, tone: "critical" },
    { cur: 100000, max: 100000, tone: "critical" },
    { cur: 5000, max: 100000, tone: "normal" },
    { cur: 0, max: 0, tone: "normal" }
  ];
  for (var i = 0; i < cases.length; i++) {
    var tc = cases[i];
    T.batch("status.changed", { context_tokens: tc.cur, context_max_tokens: tc.max });
    if (prog.getAttribute("data-tone") !== tc.tone) {
      return T.fail("case " + i + " (" + tc.cur + "/" + tc.max + "): data-tone=" + prog.getAttribute("data-tone") + ", want " + tc.tone);
    }
  }
  return T.ok();
  `)
}

type modelSummaryCSSRule struct {
	selector string
	want     []string
	forbid   []string
}

func assertModelSummaryCSSRule(t *testing.T, css string, rule modelSummaryCSSRule) {
	t.Helper()
	body := chatCSSMediaBlock(css, rule.selector)
	if body == "" {
		t.Fatalf("chat.css missing rule %q", rule.selector)
	}
	for _, want := range rule.want {
		if !strings.Contains(body, want) {
			t.Errorf("rule %q missing %q in %s", rule.selector, want, body)
		}
	}
	for _, bad := range rule.forbid {
		if strings.Contains(body, bad) {
			t.Errorf("rule %q must not contain %q in %s", rule.selector, bad, body)
		}
	}
}

func TestModelSummaryAndInlineProgressCSSRules(t *testing.T) {
	t.Parallel()
	src, err := chatStaticAssets.ReadFile("assets/chat.css")
	if err != nil {
		t.Fatalf("read embedded chat.css: %v", err)
	}
	css := string(src)
	rules := []modelSummaryCSSRule{
		{
			selector: "\n.gchat-model-summary {",
			want: []string{
				"flex-direction: row", "flex-wrap: nowrap", "align-items: center",
				"white-space: nowrap", "background: transparent",
			},
			forbid: []string{"flex-direction: column", "max-width: 420px"},
		},
		{
			selector: "\n.gchat-model-line {",
			want: []string{
				"display: inline-flex", "flex-direction: row", "flex-wrap: nowrap",
				"align-items: center", "white-space: nowrap",
			},
		},
		{
			selector: "\n.gchat-status-bar {",
			want:     []string{"flex-wrap: nowrap"},
		},
		{
			selector: "\nprogress.gchat-context-meter {",
			want:     []string{"width: 64px", "height: 6px", "accent-color: var(--gchat-accent)"},
			forbid:   []string{"display: flex"},
		},
		{
			selector: "\nprogress.gchat-context-meter::-webkit-progress-bar {",
			want:     []string{"var(--gchat-"},
		},
		{
			selector: "\nprogress.gchat-context-meter::-webkit-progress-value {",
			want:     []string{"background-color: var(--gchat-accent)"},
		},
		{
			selector: "\nprogress.gchat-context-meter::-moz-progress-bar {",
			want:     []string{"background-color: var(--gchat-accent)"},
		},
		{
			selector: "\nprogress.gchat-context-meter[data-tone=\"warn\"] {",
			want:     []string{"accent-color: var(--gchat-warning)"},
		},
		{
			selector: "\nprogress.gchat-context-meter[data-tone=\"warn\"]::-webkit-progress-value {",
			want:     []string{"background-color: var(--gchat-warning)"},
		},
		{
			selector: "\nprogress.gchat-context-meter[data-tone=\"warn\"]::-moz-progress-bar {",
			want:     []string{"background-color: var(--gchat-warning)"},
		},
		{
			selector: "\nprogress.gchat-context-meter[data-tone=\"critical\"] {",
			want:     []string{"accent-color: var(--gchat-error)"},
		},
		{
			selector: "\nprogress.gchat-context-meter[data-tone=\"critical\"]::-webkit-progress-value {",
			want:     []string{"background-color: var(--gchat-error)"},
		},
		{
			selector: "\nprogress.gchat-context-meter[data-tone=\"critical\"]::-moz-progress-bar {",
			want:     []string{"background-color: var(--gchat-error)"},
		},
	}
	for _, r := range rules {
		assertModelSummaryCSSRule(t, css, r)
	}
	if strings.Contains(css, ".gchat-context-chat-slot") {
		t.Error("chat.css must not keep the removed .gchat-context-chat-slot rule")
	}
	if strings.Contains(css, ".gchat-context-meter progress") {
		t.Error("chat.css must not style a nonexistent .gchat-context-meter progress descendant")
	}
}
