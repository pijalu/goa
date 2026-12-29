// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strings"
	"testing"
)

// TestSpinnerRendersJustAboveComposerInput pins TUI StatusMsg placement and
// text parity: one dedicated stable line inside #gchat-composer-region directly
// above the composer input box, holding the server's exact frame and the
// StatusMsg activity text, with no spinner or Idle/Busy pill left in the sidebar.
func TestSpinnerRendersJustAboveComposerInput(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var doc = window.document, T = window.__t;
  var region = doc.getElementById("gchat-composer-region");
  var line = doc.getElementById("gchat-spinner-line");
  var sb = doc.getElementById("gchat-sidebar");
  var top = doc.getElementById("gchat-topbar");
  var bar = doc.getElementById("gchat-status-bar");
  if (!line) return T.fail("missing #gchat-spinner-line");
  if (line.parentNode !== region) return T.fail("#gchat-spinner-line must be a direct child of #gchat-composer-region");
  if (!bar || region.children[0] !== bar) return T.fail("#gchat-status-bar must remain region.children[0]");
  var composer = doc.getElementById("gchat-composer") || region.querySelector(".gchat-composer");
  if (!composer || line.nextElementSibling !== composer) {
    return T.fail("#gchat-spinner-line must sit immediately before #gchat-composer");
  }
  if (!composer.contains(doc.getElementById("gchat-input"))) return T.fail("#gchat-composer must hold the input textarea");
  if (top && top.contains(line)) return T.fail("#gchat-spinner-line must not be inside #gchat-topbar");
  if (sb && sb.contains(line)) return T.fail("#gchat-spinner-line must not be inside #gchat-sidebar");

  var spinner = doc.getElementById("gchat-status-spinner");
  var text = doc.getElementById("gchat-spinner-text");
  if (!spinner || spinner.parentNode !== line) return T.fail("#gchat-status-spinner must be a direct child of #gchat-spinner-line");
  if (!text || text.parentNode !== line) return T.fail("#gchat-spinner-text must be a direct child of #gchat-spinner-line");
  if (spinner.nextElementSibling !== text) return T.fail("#gchat-spinner-text must immediately follow #gchat-status-spinner");
  if (sb && (sb.contains(spinner) || sb.querySelector("#gchat-status-pill"))) {
    return T.fail("sidebar must not contain the spinner or Idle/Busy pill");
  }
  if (doc.getElementById("gchat-status-pill")) return T.fail("#gchat-status-pill must be retired");

  // Idle at boot: reserved blank line.
  if (spinner.textContent !== "" || text.textContent !== "") {
    return T.fail("idle spinner line must be blank, got frame=" + spinner.textContent + " text=" + text.textContent);
  }

  // Busy turn: exact server frame and StatusMsg label.
  T.batch("spinner.changed", { active: true, interval: 100, frames: ["◜", "◠", "◝"] });
  T.batch("status.changed", { busy: true, command_busy: true, command_busy_label: "Thinking about your request" });
  if (spinner.textContent !== "◜") return T.fail("first active frame wrong: " + spinner.textContent);
  if (text.textContent !== "Thinking about your request") return T.fail("active spinner text wrong: " + text.textContent);
  window.__advance(100);
  if (spinner.textContent !== "◠") return T.fail("ticking frame wrong: " + spinner.textContent);

  // Label update while timer already running must still refresh text.
  T.batch("status.changed", { command_busy_label: "Running tests" });
  if (text.textContent !== "Running tests") return T.fail("updated command_busy_label not shown: " + text.textContent);
  if (line.nextElementSibling !== composer) return T.fail("spinner line must stay immediately above composer while busy");

  // Stopping: StatusMsg label shows Stopping… while stopping is in effect.
  T.batch("status.changed", { stopping: true, command_busy_label: "Running tests" });
  if (text.textContent !== "Stopping…") return T.fail("stopping label expected, got " + text.textContent);
  T.batch("status.changed", { stopping: false, busy: true });
  if (text.textContent !== "Running tests") return T.fail("label must recover when stopping clears, got " + text.textContent);

  // Idle again: frame and text both clear.
  T.batch("spinner.changed", { active: false, interval: 100, frames: ["◜"] });
  T.batch("status.changed", { busy: false, command_busy: false, stopping: false, command_busy_label: "" });
  if (spinner.textContent !== "" || text.textContent !== "") {
    return T.fail("idle after busy must clear frame and text, got frame=" + spinner.textContent + " text=" + text.textContent);
  }

  // Composer prompt banner never displaces the spinner line from right above input.
  T.batch("interaction.requested", {
    interaction: {
      request_id: "cp_spin", version: 1, kind: "composer_prompt", scope: "session",
      title: "Pick next step", allow_cancel: true, sensitive: false
    }
  });
  if (line.nextElementSibling !== composer) return T.fail("composer prompt banner must not separate spinner line from composer");
  return T.ok();
  `)
}

// TestSpinnerLineCSSReservesStableHeight pins the CSS that keeps the input bar
// from jumping between turns and keeps the status text on one muted mono line.
func TestSpinnerLineCSSReservesStableHeight(t *testing.T) {
	t.Parallel()
	src, err := chatStaticAssets.ReadFile("assets/chat.css")
	if err != nil {
		t.Fatalf("read embedded chat.css: %v", err)
	}
	css := string(src)
	rule := chatCSSMediaBlock(css, "\n.gchat-spinner-line {")
	if rule == "" {
		t.Fatal("chat.css missing .gchat-spinner-line rule")
	}
	for _, want := range []string{"height:", "min-height:", "nowrap", "monospace", "--gchat-fg-muted"} {
		if !strings.Contains(rule, want) {
			t.Errorf(".gchat-spinner-line rule missing %q: %s", want, rule)
		}
	}
}
