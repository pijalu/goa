// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strings"
	"testing"
)

// The sidebar is a flex column: header, controls panel (model/thinking/
// persona on top), the sessions details filling the middle, then the status
// section. The sessions details must clip its children and scroll inside its
// own box, or session rows overflow under the sections around them and steal
// their clicks.
func TestSidebarSessionsCSSClipsShrunkDetails(t *testing.T) {
	t.Parallel()
	src, err := chatStaticAssets.ReadFile("assets/chat.css")
	if err != nil {
		t.Fatalf("read embedded chat.css: %v", err)
	}
	css := string(src)

	details := chatCSSMediaBlock(css, "\n.gchat-sidebar-sessions {")
	if details == "" {
		t.Fatal("chat.css missing the .gchat-sidebar-sessions rule")
	}
	if !strings.Contains(details, "overflow: hidden") {
		t.Errorf("shrunken sessions details must clip overflowing rows (overflow: hidden), got: %s", details)
	}
	if !strings.Contains(details, "min-height:") {
		t.Errorf("sessions details must keep a usable minimum height, got: %s", details)
	}

	content := chatCSSMediaBlock(css, "\n.gchat-sidebar-sessions-content {")
	if content == "" {
		t.Fatal("chat.css missing the .gchat-sidebar-sessions-content rule")
	}
	for _, decl := range []string{"flex: 1 1 auto", "min-height: 0", "max-height:", "overflow-y: auto"} {
		if !strings.Contains(content, decl) {
			t.Errorf("sessions content must scroll within the details box (%q), got: %s", decl, content)
		}
	}

	// Chrome lays <details> children out through an anonymous
	// ::details-content slot; the slot must be a flex container or the
	// scroll container never shrinks and rows overflow the clipped box.
	slot := chatCSSMediaBlock(css, "\n.gchat-sidebar-sessions::details-content {")
	if slot == "" {
		t.Fatal("chat.css missing the .gchat-sidebar-sessions::details-content rule")
	}
	for _, decl := range []string{"display: flex", "flex-direction: column", "min-height: 0"} {
		if !strings.Contains(slot, decl) {
			t.Errorf("details-content slot must participate in the flex chain (%q), got: %s", decl, slot)
		}
	}
}

// In a live DOM the sessions box must stay inside the sidebar, the status
// section below it, and no session row may render outside the details
// element. (The persona/autonomy controls moved to the chat status bar —
// issue 3 — so there is no controls panel above the sessions box anymore.)
func TestSidebarSessionsRowsStayInsideDetailsBox(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  var sessions = doc.getElementById("gchat-sidebar-sessions");
  if (!sessions) return T.fail("sessions details missing");
  sessions.open = true;
  var names = [];
  for (var i = 0; i < 40; i++) names.push({ name: "session-" + i, date_ms: 1000 + i, event_count: 1, active: i === 0 });
  T.batch("sessions.changed", { sessions: names });
  var list = doc.getElementById("gchat-session-list");
  if (!list || list.children.length < 10) return T.fail("session list must be populated");
  var sidebarEl = doc.getElementById("gchat-sidebar");
  var sb = sidebarEl.getBoundingClientRect();
  var det = sessions.getBoundingClientRect();
  if (doc.querySelector(".gchat-sidebar-controls-section")) return T.fail("sidebar must be sessions-only (no controls section)");
  if (!sidebarEl.contains(sessions)) return T.fail("sessions details must stay inside sidebar");
  if (sidebarEl.querySelector("#gchat-tools-btn, #gchat-diagnostics-btn, #gchat-theme-select, #gchat-show-reasoning")) {
    return T.fail("moved chrome controls must not live in the sidebar");
  }
  if (det.bottom > sb.bottom + 1) return T.fail("sessions details must stay inside the sidebar");
  var content = sessions.querySelector(".gchat-sidebar-sessions-content");
  if (content.getBoundingClientRect().bottom > det.bottom + 1) {
    return T.fail("session list container overflows the details box");
  }
  var rows = list.children;
  var last = rows[rows.length - 1].getBoundingClientRect();
  if (last.top < det.bottom && last.bottom > det.bottom + 1) return T.fail("a session row crosses the details boundary");
  return T.ok();
  `)
}
