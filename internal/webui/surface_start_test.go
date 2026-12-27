// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestSurfaceHelpersNotExposedInBrowser proves the browser has no surface
// navigation API left: no URL builder, no anchor builder, no surface labels.
// The surface is a start-time server parameter, not a page choice.
func TestSurfaceHelpersNotExposedInBrowser(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var U = window.GoaChat.ui, T = window.__t;
  if (typeof U.surfaceURL !== "undefined") return T.fail("surfaceURL still exposed");
  if (typeof U.surfaceLink !== "undefined") return T.fail("surfaceLink still exposed");
  if (typeof U.surfaceLabel !== "undefined") return T.fail("surfaceLabel still exposed");
  return T.ok();
`)
}

// TestChatShellHasNoSurfaceNavigationOrNewTabAnchors proves the settled chat
// shell renders no surface switch: no header strip, no composer surface link,
// and no anchor that opens a new tab or advertises a surface query.
func TestChatShellHasNoSurfaceNavigationOrNewTabAnchors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		boot func(h *chatClientHarness)
	}{
		{"driver", func(h *chatClientHarness) { h.bootDriver() }},
		{"viewer", func(h *chatClientHarness) { chatBootCustom(h, "viewer", true, nil, nil) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newChatHarness(t)
			tc.boot(h)
			chatExpectModalJS(t, h, `
  var doc = window.document, T = window.__t;
  if (doc.querySelector("nav.gchat-surface-nav")) return T.fail("surface navigation strip present");
  if (doc.getElementById("gchat-console-link")) return T.fail("composer Console link present");
  if (doc.querySelector("a[target]")) return T.fail("anchor opens a new browser tab");
  var anchors = doc.querySelectorAll("a[href]");
  for (var i = 0; i < anchors.length; i++) {
    var href = anchors[i].getAttribute("href") || "";
    if (href.indexOf("ui=") >= 0) return T.fail("anchor carries a surface query: " + href);
    if (href.indexOf("from=") >= 0) return T.fail("anchor carries a back-to-chat hint: " + href);
  }
  var txt = doc.body ? (doc.body.textContent || "") : "";
  if (txt.indexOf("Back to Chat") >= 0) return T.fail("Back to Chat text present");
  return T.ok();
`)
		})
	}
}

// TestPagerAndPtyModalsCarryNoSurfaceLinks proves the pager and PTY modals no
// longer offer a surface switch (or a new-tab anchor) in their bodies.
func TestPagerAndPtyModalsCarryNoSurfaceLinks(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var M = window.GoaChat.modal, T = window.__t;
  window.__httpHandler = function () {
    return { ok: true, status: 200, data: { lines: ["diff line"], next_offset: 1 } };
  };

  T.batch("interaction.requested", {
    interaction: { request_id: "pg_1", version: 1, kind: "pager", scope: "session",
      title: "Diff", body: "old line", allow_cancel: true }
  });
  var pager = M.topOpenRecord();
  if (!pager || pager.requestId !== "pg_1") return T.fail("pager modal did not open");
  if (pager.bodyEl.querySelector("a")) return T.fail("pager modal still links to another surface");

  T.batch("interaction.resolved", { request_id: "pg_1", reason: "answered", answered_by: "other" });
  T.batch("interaction.requested", {
    interaction: { request_id: "pty_1", version: 1, kind: "pty", scope: "session",
      title: "Terminal", body: "tty output", allow_cancel: true }
  });
  var pty = M.topOpenRecord();
  if (!pty || pty.requestId !== "pty_1") return T.fail("pty modal did not open");
  if (pty.bodyEl.querySelector("a")) return T.fail("pty modal still links to another surface");
  if (window.document.querySelector("a[target]")) return T.fail("modal anchor opens a new tab");
  return T.ok();
`)
}

// surfaceForbiddenTokens returns the in-UI surface-navigation tokens still
// present in one embedded asset. External-link hardening (target="_blank" on
// Markdown links and citations) is not surface navigation and stays allowed.
func surfaceForbiddenTokens(text string) []string {
	var found []string
	for _, bad := range []string{
		"surfaceLink",
		"surfaceURL",
		"surfaceLabel",
		"gchat-surface-nav",
		"gchat-surface-link",
		"gchat-surface-tab",
		"gchat-console-link",
		"chat-return",
		"chatReturn",
		"?ui=",
		"from=chat",
		"ui=chat",
		"ui=blocks",
		"ui=cells",
	} {
		if strings.Contains(text, bad) {
			found = append(found, bad)
		}
	}
	return found
}

// TestSurfaceAssetsCarryNoSurfaceNavigation is a static guard over every
// embedded asset (scripts, templates, stylesheets): no surface navigation, no
// back-to-chat link and no surface query URL may come back.
func TestSurfaceAssetsCarryNoSurfaceNavigation(t *testing.T) {
	t.Parallel()
	sources := []struct {
		name string
		get  func() ([]byte, error)
	}{
		{"assets/chat-ui.js", func() ([]byte, error) { return chatStaticAssets.ReadFile("assets/chat-ui.js") }},
		{"assets/chat-modal.js", func() ([]byte, error) { return chatStaticAssets.ReadFile("assets/chat-modal.js") }},
		{"assets/chat.js", func() ([]byte, error) { return chatStaticAssets.ReadFile("assets/chat.js") }},
		{"assets/chat-md.js", func() ([]byte, error) { return chatStaticAssets.ReadFile("assets/chat-md.js") }},
		{"assets/chat.css", func() ([]byte, error) { return chatStaticAssets.ReadFile("assets/chat.css") }},
		{"assets/app.js", func() ([]byte, error) { return assets.ReadFile("assets/app.js") }},
		{"assets/app.css", func() ([]byte, error) { return assets.ReadFile("assets/app.css") }},
		{"assets/index.html", func() ([]byte, error) { return assets.ReadFile("assets/index.html") }},
		{"assets/chat.html", func() ([]byte, error) { return []byte(chatHTMLTemplateText), nil }},
	}
	for _, src := range sources {
		src := src
		t.Run(src.name, func(t *testing.T) {
			t.Parallel()
			data, err := src.get()
			if err != nil {
				t.Fatalf("read %s: %v", src.name, err)
			}
			if bad := surfaceForbiddenTokens(string(data)); len(bad) > 0 {
				t.Errorf("%s still carries removed surface navigation: %v", src.name, bad)
			}
		})
	}
}

// surfaceTestServer boots one session's server with a fixed start-time surface
// and returns a GET helper asserting HTTP 200.
func surfaceTestServer(t *testing.T, sid, defaultUI string, plane Plane) func(path string) string {
	t.Helper()
	root := t.TempDir()
	sharedHub := NewHub(8)
	cs := newP3ChatServer(t, sharedHub, nil, root, sid)
	srv := NewServer(NewVirtualTerminal(80, 24), 80, 24, ServerOptions{
		SessionID: func() string { return sid },
		DefaultUI: defaultUI,
		Plane:     plane,
		Chat:      cs,
		ChatHub:   sharedHub,
		Logger:    discardLogger(),
	})
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	noRedir := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(path string) string {
		t.Helper()
		code, _, body := p3HTTPGet(t, noRedir, ts.URL+path, nil)
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200 (body %q)", path, code, body)
		}
		return string(body)
	}
}

// surfaceQueries are the request queries that used to switch the surface (or
// asked for the removed back-to-chat hint); none may change the served shell.
var surfaceQueries = []string{
	"", "?ui=chat", "?ui=blocks", "?ui=cells", "?ui=bogus", "?ui=blocks&from=chat",
}

// TestSurfaceIsChosenAtServerStart proves a `?ui=` query cannot switch the
// surface: the served page always follows the server's start-time UI.
func TestSurfaceIsChosenAtServerStart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, defaultUI string
		plane           Plane
		wantPlane       string
		chatShell       bool
	}{
		{"chat", "chat", PlaneChat, "chat", true},
		{"blocks", "blocks", PlaneBlocks, "blocks", false},
		{"cells", "cells", PlaneCells, "cells", false},
	} {
		tc := tc
		t.Run(tc.name+" server ignores ui query", func(t *testing.T) {
			t.Parallel()
			get := surfaceTestServer(t, "sess-1", tc.defaultUI, tc.plane)
			for _, q := range surfaceQueries {
				body := get("/s/sess-1" + q)
				if !strings.Contains(body, `data-plane="`+tc.wantPlane+`"`) {
					t.Errorf("/s/sess-1%s did not serve the start-time %s shell", q, tc.wantPlane)
				}
				if hasChat := strings.Contains(body, `id="gchat-app"`); hasChat != tc.chatShell {
					t.Errorf("/s/sess-1%s chat shell=%v, want %v", q, hasChat, tc.chatShell)
				}
				assertNoBackToChat(t, q, body)
			}
		})
	}
}

// assertNoBackToChat pins that the legacy shells never carry the removed
// from=chat navigation: no return anchor, no data flag, no new-tab target.
func assertNoBackToChat(t *testing.T, path, body string) {
	t.Helper()
	for _, bad := range []string{`id="chat-return"`, `data-chat-return`, "Back to Chat", `target="_blank"`} {
		if strings.Contains(body, bad) {
			t.Errorf("%s carries removed navigation %q", path, bad)
		}
	}
}

// TestRootRedirectDropsUISurfaceQuery proves the bare-host 302 lands on the
// session view without carrying a surface sticker along.
func TestRootRedirectDropsUISurfaceQuery(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	sharedHub := NewHub(8)
	cs := newP3ChatServer(t, sharedHub, nil, root, "sess-1")
	srv := NewServer(NewVirtualTerminal(80, 24), 80, 24, ServerOptions{
		SessionID: func() string { return "sess-1" },
		DefaultUI: "blocks",
		Plane:     PlaneBlocks,
		Chat:      cs,
		ChatHub:   sharedHub,
		Logger:    discardLogger(),
	})
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	noRedir := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for _, path := range []string{"/", "/?ui=chat", "/?ui=cells&from=chat"} {
		code, hdr, _ := p3HTTPGet(t, noRedir, ts.URL+path, nil)
		if code != http.StatusFound {
			t.Fatalf("GET %s = %d, want 302", path, code)
		}
		if loc := hdr.Get("Location"); loc != "/s/sess-1" {
			t.Errorf("GET %s Location = %q, want /s/sess-1", path, loc)
		}
	}
}
