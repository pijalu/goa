// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strings"
	"testing"
)

func TestSidebarSessionsAreCollapsibleAndIndependentlyScrollable(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  var sessions = doc.getElementById("gchat-sidebar-sessions");
  var content = sessions && sessions.querySelector(".gchat-sidebar-sessions-content");
  var search = doc.getElementById("gchat-session-search");
  var list = doc.getElementById("gchat-session-list");
  if (!sessions || sessions.tagName !== "DETAILS" || !sessions.open) return T.fail("sessions must start in an open collapsible section");
  if (!content || !content.contains(search) || !content.contains(list)) return T.fail("search and session list must be grouped in session section");
  sessions.open = false;
  if (sessions.open) return T.fail("sessions disclosure must be collapsible");
  return T.ok();
  `)
}

func TestSidebarSessionScrollContainerHasIndependentOverflow(t *testing.T) {
	src, err := chatStaticAssets.ReadFile("assets/chat.css")
	if err != nil {
		t.Fatalf("read embedded chat.css: %v", err)
	}
	css := string(src)
	start := strings.Index(css, ".gchat-sidebar-sessions-content {")
	if start < 0 {
		t.Fatal("missing session list scroll container style")
	}
	end := strings.Index(css[start:], "}")
	if end < 0 {
		t.Fatal("unterminated session list style")
	}
	block := css[start : start+end]
	for _, decl := range []string{"overflow-y: auto", "overscroll-behavior: contain", "max-height:"} {
		if !strings.Contains(block, decl) {
			t.Errorf("session list style must include %q; got %s", decl, block)
		}
	}
}
