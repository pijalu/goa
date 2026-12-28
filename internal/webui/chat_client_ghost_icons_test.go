// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

// TestGhostIconButtonsCarryHoverTitles pins the open-webui-style icon-first
// button contract for the controls converted from text buttons: native
// button, inline svg icon child, aria-label + title hover text, and no bare
// text label left behind.
func TestGhostIconButtonsCarryHoverTitles(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;
  T.batch("steering.changed", { items: [{ id: "s1", text: "focus on tests", role: "main" }], followups: [] });
  T.batch("status.changed", { context_tokens: 2500, context_max_tokens: 10000 });

  function checkIcon(id, label, root) {
    var b = (root || doc).getElementById(id);
    if (!b) return "missing #" + id;
    if (b.tagName !== "BUTTON") return "#" + id + " must be a native button";
    var al = b.getAttribute("aria-label") || "";
    if (al.indexOf(label) !== 0) return "#" + id + " aria-label must start with " + JSON.stringify(label) + ", got " + JSON.stringify(al);
    var title = String(b.getAttribute("title") || "");
    if (title.indexOf(label) !== 0) return "#" + id + " title (hover text) must start with " + JSON.stringify(label) + ", got " + JSON.stringify(title);
    var svg = b.querySelector("svg.gchat-icon");
    if (!svg) return "#" + id + " must carry an inline svg icon";
    if (!/^[0-9]*$/.test(String(b.textContent || ""))) return "#" + id + " must not keep a bare text label, got " + b.textContent;
    return null;
  }

  var errs = [];
  // Sidebar header: New session (plus) + Show branches (branch icon).
  errs.push(checkIcon("gchat-new-session-btn", "New session"));
  errs.push(checkIcon("gchat-branches-btn", "Show branches"));
  // Disclosure toggle: icon + stateful aria-label.
  var disc = doc.getElementById("gchat-disclosure-toggle");
  if (!disc) errs.push("missing #gchat-disclosure-toggle");
  else if (!disc.querySelector("svg.gchat-icon")) errs.push("#gchat-disclosure-toggle must carry an icon");

  // Steering queue row: send / edit / remove are icon-only with hover text.
  var slot = doc.getElementById("gchat-steer-slot");
  var scope = slot && slot.parentNode ? slot.parentNode : doc;
  var sendNow = scope.querySelector('button[aria-label="Send steering now"]');
  if (!sendNow || !sendNow.querySelector("svg.gchat-icon")) errs.push("Send steering now must be an icon button");
  var editB = scope.querySelector('button[aria-label="Edit steering item"]');
  if (!editB || !editB.querySelector("svg.gchat-icon")) errs.push("Edit steering item must be an icon button");
  var rmB = scope.querySelector('button[aria-label="Remove item"]');
  if (!rmB || !rmB.querySelector("svg.gchat-icon")) errs.push("Remove item must be an icon button");

  for (var i = 0; i < errs.length; i++) if (errs[i]) return T.fail(errs[i]);
  return T.ok();
  `)
}

// TestModalCloseIconUsesSharedFactory pins that dialog close controls are
// icon-first through the shared chat-ui icon factory.
func TestModalCloseIconUsesSharedFactory(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document, M = window.GoaChat.modal;
  if (!window.GoaChat.ui || !window.GoaChat.ui.svgIcon) return T.fail("chat-ui must expose the shared svgIcon factory");
  M.openDiagnostics(T.ctx());
  var dlg = doc.querySelector("dialog.gchat-modal");
  if (!dlg || !dlg.open) return T.fail("diagnostics dialog did not open");
  var close = dlg.querySelector('button[aria-label="Close dialog"]');
  if (!close) return T.fail("dialog close control missing");
  if (!close.querySelector("svg.gchat-icon")) return T.fail("dialog close control must be icon-first");
  if (String(close.getAttribute("title") || "") !== "Close dialog") return T.fail("close control must carry hover text");
  M.closeDialogProgrammatic(dlg);
  return T.ok();
  `)
}
