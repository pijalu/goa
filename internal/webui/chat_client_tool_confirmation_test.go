// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

func TestToolApprovalDialogTitleBarShowsVariantColor(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document, M = window.GoaChat.modal;
  T.batch("interaction.requested", { interaction: {
    request_id: "tool-approval-color", version: 1, kind: "confirm", variant: "tool_approval",
    scope: "session", title: "Run tool?", allow_cancel: true,
    options: [{ value: "allow", label: "Allow" }, { value: "deny", label: "Deny" }]
  } });
  var dlg = doc.querySelector("dialog.gchat-modal");
  if (!dlg || !dlg.open) return T.fail("tool approval dialog must open");
  var head = dlg.querySelector(".gchat-modal-head");
  if (!head || head.className.indexOf("gchat-modal-head-tool_approval") === -1) return T.fail("tool approval title bar must carry semantic color class");
  var buttons = dlg.querySelectorAll(".gchat-modal-foot button");
  if (buttons.length !== 3 || buttons[0].textContent !== "Allow" || buttons[1].textContent !== "Deny") return T.fail("tool confirmation must keep action-specific buttons");
  return T.ok();
  `)
}
