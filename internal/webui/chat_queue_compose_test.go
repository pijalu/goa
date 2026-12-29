// SPDX-License-Identifier: GPL-3.0-or-later

package webui

import "testing"

// TestComposerSubmitClearsPendingAttachmentChips reproduces the stale-state
// reference bug where submitComposer captured getState() before sendAction
// replaced global state via setState(cloneState(state)), then wrote the
// filtered chip list onto the orphaned pre-send object.
func TestComposerSubmitClearsPendingAttachmentChips(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, U = G.ui;
  var st = G.getState();
  st.pendingAttachments = [{
    localId: "loc_chip_1",
    status: "ready",
    ref: {
      attachment_id: "0123456789abcdef0123456789abcdef",
      url: "/chat/attachments/0123456789abcdef0123456789abcdef",
      name: "upload-test.png",
      mime: "image/png",
      size_bytes: 95
    }
  }];
  U.renderAttachmentChips();
  var input = window.document.getElementById("gchat-input");
  input.value = "W5-IMG look at uploaded image";
  input.dispatchEvent(new Event("input", { bubbles: true }));

  var aid = U.submitComposer();
  if (!aid || typeof aid !== "string") return T.fail("submitComposer must return action id, got " + aid);
  var live = G.getState();
  if (live.pendingAttachments.length !== 0) {
    return T.fail("live pendingAttachments must be empty after submit, got " + live.pendingAttachments.length);
  }
  var chips = window.document.querySelectorAll("#gchat-attachments .gchat-attachment-chip");
  if (chips.length !== 0) return T.fail("attachment chips DOM must be cleared after submit, got " + chips.length);
  if (input.value !== "") return T.fail("composer input must be cleared after submit");
  return T.ok();
`)
}

// TestQueueStripPreservesButtonNodesAcrossUnchangedRenders ensures streaming
// renders that do not change queue items do not tear down and recreate strip
// buttons mid-click (which swallows browser click events between mousedown and
// mouseup). Changing items or read-only state must still refresh controls.
func TestQueueStripPreservesButtonNodesAcrossUnchangedRenders(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t;
  T.batch("steering.changed", { items: [{ index: 0, text: "STEER-DROP-ME temporary" }], followups: [] });

  var sel = '#gchat-steering-strip button[aria-label="Remove item"]';
  var btnBefore = window.document.querySelector(sel);
  if (!btnBefore) return T.fail("Remove item button must render for queued steering");
  var strip = window.document.getElementById("gchat-steering-strip");
  if (strip.hidden) return T.fail("steering strip must be visible");
  if (!strip.parentNode || strip.parentNode.id !== "gchat-composer-region") return T.fail("steering queue must sit outside composer input box, directly in composer region");

  // Stream deltas arrive repeatedly with identical queue contents.
  for (var i = 0; i < 3; i++) {
    T.batch("steering.changed", { items: [{ index: 0, text: "STEER-DROP-ME temporary" }], followups: [] });
  }
  var btnAfter = window.document.querySelector(sel);
  if (btnAfter !== btnBefore) return T.fail("unchanged queue render must preserve button DOM node (got new node)");

  // Item list change must re-render strip contents.
  T.batch("steering.changed", { items: [], followups: [] });
  if (!window.document.getElementById("gchat-steering-strip").hidden) return T.fail("strip must hide when queue empties");
  return T.ok();
`)
}
