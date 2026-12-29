// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strings"
	"testing"
)

// TestChatModalDarkModeOptionStyles pins the issue-10 dark-mode CSS contract:
// every modal surface that used to fall through to UA-default chrome (white
// button/input/checkbox/progress on the dark modal) now has a themed rule,
// and the stylesheet declares color-scheme per theme so the UA renders its
// form controls in the right color space at all.
func TestChatModalDarkModeOptionStyles(t *testing.T) {
	t.Parallel()
	src, err := chatStaticAssets.ReadFile("assets/chat.css")
	if err != nil {
		t.Fatalf("read embedded chat.css: %v", err)
	}
	css := string(src)
	for _, needle := range []string{
		"color-scheme: dark;",
		"color-scheme: light;",
		// Selector option rows: the main button shell + checked state.
		".gchat-option-main {",
		".gchat-option-main[data-checked=\"true\"] .gchat-option-label {",
		// Clarify modal: step/question/options + radio option cards.
		".gchat-clarify-step {",
		".gchat-clarify-question {",
		".gchat-clarify-options {",
		".gchat-option-card {",
		".gchat-option-card input[type=\"radio\"] {",
		// Confirm-multi toggles.
		".gchat-toggles {",
		".gchat-toggle-row input[type=\"checkbox\"] {",
		// Multi-step clarify progress bar.
		".gchat-progress {",
		// Prompt form + direct-class field inputs (filter, prompt, palette).
		".gchat-prompt-form {",
		"input.gchat-field,",
		// Selector row action buttons + modal toolbar.
		".gchat-option-actions {",
		".gchat-modal-tools {",
		// Shared helper text.
		".gchat-modal-hint {",
		".gchat-modal-meta {",
		// Shortcuts dialog + palette group header + tool availability badge.
		".gchat-shortcut-list {",
		".gchat-comp-group {",
		".gchat-tool-avail {",
	} {
		if !strings.Contains(css, needle) {
			t.Errorf("chat.css missing dark-mode rule %q", needle)
		}
	}
}

// TestSelectorOptionButtonSingleLabel opens a real selector modal and pins
// the single-label render (issue 10's "big-picklebig-pickle" doubling came
// from btn(label) textContent + an appended label span).
func TestSelectorOptionButtonSingleLabel(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var M = window.GoaChat.modal;
  var T = window.__t;
  T.batch("interaction.requested", {
    interaction: {
      request_id: "sel_dark_1", version: 1, kind: "selector", scope: "session",
      title: "Pick a pickle", allow_cancel: true,
      options: [
        { value: "bp", label: "big-pickle", description: "crunchy" },
        { value: "dp", label: "dill-pickle" }
      ]
    }
  });
  var rec = M.topOpenRecord();
  if (!rec || rec.requestId !== "sel_dark_1") return T.fail("selector modal must open");
  var btns = rec.dlg.querySelectorAll("button.gchat-option-main");
  if (btns.length !== 2) return T.fail("expected 2 option buttons, got " + btns.length);
  var b = btns[0];
  if (b.textContent !== "big-picklecrunchy") {
    return T.fail("button text = " + JSON.stringify(b.textContent) + ", want exactly label+description");
  }
  if (b.textContent.indexOf("big-picklebig-pickle") !== -1) return T.fail("label rendered twice");
  var spans = b.querySelectorAll("span.gchat-option-label");
  if (spans.length !== 1) return T.fail("want exactly 1 .gchat-option-label span, got " + spans.length);
  if (b.childNodes.length !== 2) return T.fail("button children = " + b.childNodes.length + ", want [label span, desc span]");
  if (b.firstChild !== spans[0]) return T.fail("first child must be the label span");
  // Second button has no description: exactly one label span, nothing else.
  var b2 = btns[1];
  if (b2.textContent !== "dill-pickle") {
    return T.fail("second button text = " + JSON.stringify(b2.textContent) + ", want 'dill-pickle'");
  }
  if (b2.childNodes.length !== 1) {
    return T.fail("second button children = " + b2.childNodes.length + ", want just the label span");
  }
  return T.ok();
`)
}
