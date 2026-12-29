// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

func TestLocalModalCloseIconAndBackdropDismiss(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document, M = window.GoaChat.modal;
  M.openDiagnostics(T.ctx());
  var dlg = doc.querySelector("dialog.gchat-modal");
  if (!dlg || !dlg.open) return T.fail("diagnostics dialog did not open");
  var close = dlg.querySelector('button[aria-label="Close dialog"]');
  if (!close) return T.fail("dialog title bar close icon missing");
  close.click();
  if (dlg.open) return T.fail("close icon must close local dialog");

  M.openDiagnostics(T.ctx());
  dlg = doc.querySelector("dialog.gchat-modal");
  if (!dlg || !dlg.open) return T.fail("diagnostics dialog did not reopen");
  dlg.dispatchEvent(new window.Event("click", { bubbles: true }));
  if (dlg.open) return T.fail("backdrop click must close local dialog");
  return T.ok();
  `)
}
