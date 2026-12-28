// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

func TestComposerActionControlsUseIconsAndKeepAccessibleState(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
 var T = window.__t, doc = window.document, G = window.GoaChat, U = G.ui;
 U.render(T.ctx());
 var checks = [
   ["gchat-send", "Send message"],
   ["gchat-attach-btn", "Attach image"],
   ["gchat-at-btn", "Insert file reference"]
 ];
 for (var i = 0; i < checks.length; i++) {
   var b = doc.getElementById(checks[i][0]);
   if (!b || b.tagName !== "BUTTON" || b.getAttribute("type") !== "button") return T.fail("missing native action button " + checks[i][0]);
   if (!b.querySelector("svg") || b.querySelector("svg").getAttribute("aria-hidden") !== "true") return T.fail(checks[i][0] + " must carry decorative icon");
   if (b.textContent !== "") return T.fail(checks[i][0] + " must not show text label");
   if (b.getAttribute("aria-label") !== checks[i][1] || b.getAttribute("title") !== checks[i][1]) return T.fail(checks[i][0] + " accessible name and tooltip mismatch");
 }
 var send = doc.getElementById("gchat-send"), stop = doc.getElementById("gchat-stop");
 if (!send.disabled) return T.fail("empty composer send must remain disabled");
 T.batch("status.changed", { busy: true });
 U.render(T.ctx());
 if (send.getAttribute("aria-label") !== "Steer message" || send.getAttribute("title") !== "Steer message") return T.fail("busy send label must become steer accessibly");
 if (!stop || stop.hidden || !stop.querySelector("svg") || stop.textContent !== "") return T.fail("busy stop must remain icon-only and visible");
 if (stop.getAttribute("aria-label") !== "Stop generation" || stop.getAttribute("title") !== "Stop generation") return T.fail("stop accessible name and tooltip mismatch");
 return T.ok();
 `)
}
