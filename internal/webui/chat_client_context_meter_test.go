// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

// When context_max_tokens is unknown (0), TUI formatContextUsage prints "?"
// rather than inventing a percentage, and the meter must never paint a full
// bar beside 0%. Switching back to a known window restores percentage + tone.
func TestContextMeterDoesNotFakeFullBarWhenWindowMaxUnknown(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  var prog = doc.getElementById("gchat-context-progress");
  var pct = doc.getElementById("gchat-context-text");
  if (!prog || !pct) return T.fail("context meter elements missing");

  T.batch("status.changed", { context_tokens: 5000, context_max_tokens: 10000 });
  if (pct.textContent !== "50%" || Number(prog.getAttribute("value")) !== 5000 || Number(prog.getAttribute("max")) !== 10000) {
    return T.fail("known window must show 50% and value=5000/max=10000, got " + pct.textContent + " value=" + prog.getAttribute("value") + " max=" + prog.getAttribute("max"));
  }

  T.batch("status.changed", { context_tokens: 8000, context_max_tokens: 0 });
  if (Number(prog.value) !== 0 || Number(prog.getAttribute("value")) !== 0) {
    return T.fail("unknown max must show empty bar (value=0), got " + prog.value);
  }
  if (pct.textContent !== "?") {
    return T.fail("unknown max must show '?' like TUI formatContextUsage, got " + pct.textContent);
  }
  if (prog.getAttribute("data-tone") !== "normal") {
    return T.fail("unknown max tone must be normal, got " + prog.getAttribute("data-tone"));
  }
  var title = String(pct.getAttribute("title") || "");
  var label = String(pct.getAttribute("aria-label") || "");
  if (title !== "8000 / auto tokens" || label.indexOf("unknown") === -1 || label.indexOf("8000") === -1 || label.indexOf("0 percent") !== -1) {
    return T.fail("unknown max tooltip/aria-label must describe unknown window and tokens, got title=" + title + " aria=" + label);
  }

  T.batch("status.changed", { context_tokens: 8000, context_max_tokens: 10000 });
  if (pct.textContent !== "80%" || Number(prog.value) !== 8000 || prog.getAttribute("data-tone") !== "warn") {
    return T.fail("recovery to known 80% must show 80% and warn tone, got " + pct.textContent + " tone=" + prog.getAttribute("data-tone"));
  }
  return T.ok();
  `)
}
