// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strings"
	"testing"
)

// The sidebar is a flex column: header, sessions details, then the controls
// panel and status section. When the sidebar runs out of vertical space the
// sessions details flex-shrinks below its content height; its children must be
// clipped to the shrunk box (and scroll inside it), or session rows overflow
// visibly under the model/thinking/autonomy controls and steal their clicks.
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
	if !strings.Contains(details, "min-height: 0") {
		t.Errorf("sessions details must be allowed to shrink (min-height: 0), got: %s", details)
	}

	content := chatCSSMediaBlock(css, "\n.gchat-sidebar-sessions-content {")
	if content == "" {
		t.Fatal("chat.css missing the .gchat-sidebar-sessions-content rule")
	}
	for _, decl := range []string{"flex: 0 1 auto", "min-height: 0", "overflow-y: auto"} {
		if !strings.Contains(content, decl) {
			t.Errorf("sessions content must scroll within the shrunk box (%q), got: %s", decl, content)
		}
	}
}

// The sessions scroll region must actually scroll within the details box in a
// live DOM: no session row may extend below the details element while the
// controls panel below it stays clickable.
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
  var sb = doc.getElementById("gchat-sidebar").getBoundingClientRect();
  var det = sessions.getBoundingClientRect();
  var ctrl = doc.getElementById("gchat-sidebar-controls").getBoundingClientRect();
  if (det.bottom > sb.bottom + 1) return T.fail("sessions details must stay inside the sidebar");
  if (ctrl.top + 1 < det.bottom) return T.fail("controls panel must start after the sessions box");
  var content = sessions.querySelector(".gchat-sidebar-sessions-content");
  if (content.scrollHeight > content.clientHeight && content.getBoundingClientRect().bottom > det.bottom + 1) {
    return T.fail("session rows overflow the details box");
  }
  var rows = list.children;
  var last = rows[rows.length - 1].getBoundingClientRect();
  if (last.top < det.bottom && last.bottom > det.bottom + 1) return T.fail("a session row crosses the details boundary");
  return T.ok();
  `)
}
