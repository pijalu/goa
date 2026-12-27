// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// TestSurfaceURLTable pins the pure browser URL builder: fixed plane allowlist,
// percent-encoded session id, query-only URL for the empty session, and the
// narrow from=chat hint. Nothing here may accept an arbitrary URL or scheme.
func TestSurfaceURLTable(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	cases := []struct {
		name     string
		sid      string
		plane    string
		fromChat bool
		want     string
	}{
		{"chat current", "sess_live_1", "chat", false, "/s/sess_live_1?ui=chat"},
		{"console current session", "sess_live_1", "blocks", false, "/s/sess_live_1?ui=blocks"},
		{"terminal from chat", "sess_live_1", "cells", true, "/s/sess_live_1?ui=cells&from=chat"},
		{"chat from chat flag", "sess_live_1", "chat", true, "/s/sess_live_1?ui=chat&from=chat"},
		{"empty session console", "", "blocks", true, "?ui=blocks&from=chat"},
		{"empty session chat", "", "chat", false, "?ui=chat"},
		{"reserved chars encoded", "a b/c?d#e&f", "blocks", true, "/s/a%20b%2Fc%3Fd%23e%26f?ui=blocks&from=chat"},
		{"unicode encoded", "sess-é中", "cells", false, "/s/sess-%C3%A9%E4%B8%AD?ui=cells"},
		{"invalid plane", "sess_live_1", "nope", true, ""},
		{"empty plane", "sess_live_1", "", false, ""},
		{"prototype key rejected", "sess_live_1", "toString", false, ""},
		{"uppercase plane rejected", "sess_live_1", "CHAT", false, ""},
		{"scheme injection rejected", "sess_live_1", "javascript:alert(1)", false, ""},
		{"external url rejected", "sess_live_1", "https://evil.example/", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			expr := "window.GoaChat.ui.surfaceURL(" + strconv.Quote(tc.sid) + "," +
				strconv.Quote(tc.plane) + "," + chatBoolLiteral(tc.fromChat) + ")"
			if got := h.str(expr); got != tc.want {
				t.Fatalf("surfaceURL(%q,%q,%v) = %q, want %q", tc.sid, tc.plane, tc.fromChat, got, tc.want)
			}
		})
	}
}

// TestSurfaceLinkBuilder proves the anchor builder hardens non-current surfaces
// (target/rel + accessible new-tab wording), marks the current one with
// aria-current and refuses unknown planes.
func TestSurfaceLinkBuilder(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var U = window.GoaChat.ui, T = window.__t;

  var cur = U.surfaceLink({ plane: "chat", current: true, className: "gchat-surface-link gchat-surface-tab" });
  if (!cur) return T.fail("current chat link must build");
  if (cur.tagName !== "A") return T.fail("current link must be an anchor, got " + cur.tagName);
  if (cur.getAttribute("href") !== "/s/sess_live_1?ui=chat") return T.fail("current href = " + cur.getAttribute("href"));
  if (cur.getAttribute("aria-current") !== "page") return T.fail("current must carry aria-current=page");
  if (cur.hasAttribute("target")) return T.fail("current surface must not open a new tab");
  if (cur.hasAttribute("rel")) return T.fail("current surface must not carry rel");

  var con = U.surfaceLink({ plane: "blocks", fromChat: true, text: "Console", className: "gchat-surface-link gchat-surface-tab" });
  if (!con) return T.fail("console link must build");
  if (con.getAttribute("href") !== "/s/sess_live_1?ui=blocks&from=chat") return T.fail("console href = " + con.getAttribute("href"));
  if (con.getAttribute("target") !== "_blank") return T.fail("console must open a new tab");
  if (con.getAttribute("rel") !== "noopener noreferrer") return T.fail("console rel = " + con.getAttribute("rel"));
  var conAria = con.getAttribute("aria-label") || "";
  if (conAria.indexOf("opens in a new tab") < 0) return T.fail("console aria-label must announce new tab, got " + conAria);
  if (conAria.indexOf("Console") < 0) return T.fail("console aria-label must contain visible text, got " + conAria);
  if ((con.getAttribute("title") || "").indexOf("opens in a new tab") < 0) return T.fail("console title must announce new tab");
  if (con.getAttribute("aria-current") !== null) return T.fail("non-current surface must not be aria-current");

  // Explicit session id overrides live state; invalid planes return null.
  var override = U.surfaceLink({ plane: "cells", sessionID: "other id", fromChat: true });
  if (!override) return T.fail("override link must build");
  if (override.getAttribute("href") !== "/s/other%20id?ui=cells&from=chat") return T.fail("override href = " + override.getAttribute("href"));

  if (U.surfaceLink({ plane: "nope" }) !== null) return T.fail("unknown plane must return null");
  if (U.surfaceLink({ plane: "javascript:alert(1)" }) !== null) return T.fail("scheme plane must return null");
  if (U.surfaceLink({ plane: "" }) !== null) return T.fail("empty plane must return null");

  if (U.surfaceLabel("chat") !== "Chat" || U.surfaceLabel("blocks") !== "Console" || U.surfaceLabel("cells") !== "Terminal") {
    return T.fail("surface labels wrong");
  }
  if (U.surfaceLabel("nope") !== "") return T.fail("unknown label must be empty");
  return T.ok();
`)
}

// chatSurfaceHrefsJS returns JS helpers that read the three header tabs and the
// shared expected URLs, so the test bodies can compare without restating them.
const chatSurfaceHrefsJS = `
  var doc = window.document, T = window.__t, U = window.GoaChat.ui;
  var nav = doc.querySelector("nav.gchat-surface-nav");
  if (!nav) return T.fail("topbar must contain nav.gchat-surface-nav");
  if (nav.getAttribute("aria-label") !== "Surfaces") return T.fail("nav must be labelled Surfaces");
  var tabs = nav.querySelectorAll("a");
  if (tabs.length !== 3) return T.fail("expected 3 surface tabs, got " + tabs.length);
`

// TestHeaderSurfaceTabs proves the Chat/Console/Terminal strip: labels, or
// der, encoded same-session hrefs, current-page state, hardened target/rel and
// accessible new-tab wording, plus agreement with the composer Console link.
func TestHeaderSurfaceTabs(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, chatSurfaceHrefsJS+`
  var wants = [
    { text: "Chat", href: "/s/sess_live_1?ui=chat" },
    { text: "Console", href: "/s/sess_live_1?ui=blocks&from=chat" },
    { text: "Terminal", href: "/s/sess_live_1?ui=cells&from=chat" }
  ];
  for (var i = 0; i < wants.length; i++) {
    var a = tabs[i];
    if (a.tagName !== "A") return T.fail("tab " + i + " must be an anchor, got " + a.tagName);
    if (a.textContent !== wants[i].text) return T.fail("tab " + i + " text = " + a.textContent + ", want " + wants[i].text);
    if (a.getAttribute("href") !== wants[i].href) return T.fail("tab " + i + " href = " + a.getAttribute("href") + ", want " + wants[i].href);
  }
  if (tabs[0].getAttribute("aria-current") !== "page") return T.fail("Chat tab must be aria-current=page");
  if (tabs[0].hasAttribute("target")) return T.fail("Chat tab must not open a new tab");
  for (var j = 1; j < tabs.length; j++) {
    if (tabs[j].getAttribute("target") !== "_blank") return T.fail("tab " + j + " must target _blank");
    if (tabs[j].getAttribute("rel") !== "noopener noreferrer") return T.fail("tab " + j + " rel = " + tabs[j].getAttribute("rel"));
    var aria = tabs[j].getAttribute("aria-label") || "";
    if (aria.indexOf("opens in a new tab") < 0) return T.fail("tab " + j + " aria-label must announce new tab, got " + aria);
    if (aria.indexOf(tabs[j].textContent) < 0) return T.fail("tab " + j + " aria-label must contain visible text, got " + aria);
    if ((tabs[j].getAttribute("title") || "").indexOf("opens in a new tab") < 0) return T.fail("tab " + j + " title must announce new tab");
    if (tabs[j].getAttribute("aria-current") !== null) return T.fail("tab " + j + " must not be aria-current");
  }

  // The composer Console link must reuse the same URL and hardening.
  var cl = doc.getElementById("gchat-console-link");
  if (!cl) return T.fail("composer Console link missing");
  if (cl.getAttribute("href") !== tabs[1].getAttribute("href")) {
    return T.fail("composer Console href " + cl.getAttribute("href") + " != header " + tabs[1].getAttribute("href"));
  }
  if (cl.getAttribute("target") !== "_blank" || cl.getAttribute("rel") !== "noopener noreferrer") {
    return T.fail("composer Console link must be hardened");
  }
  if ((cl.getAttribute("aria-label") || "").indexOf("opens in a new tab") < 0) {
    return T.fail("composer Console link must announce new tab");
  }

  // Activating a surface link navigates only: no session rotation, no action.
  var sidBefore = window.GoaChat.getState().sessionId;
  var kindsBefore = T.outboxList().map(function (e) { return e.kind; }).join(",");
  tabs[1].click();
  tabs[2].click();
  if (window.GoaChat.getState().sessionId !== sidBefore) return T.fail("surface navigation must not rotate the session");
  var kindsAfter = T.outboxList().map(function (e) { return e.kind; }).join(",");
  if (kindsAfter !== kindsBefore) return T.fail("surface navigation must not emit actions: " + kindsAfter);
  if (T.actionsOf("prompt.submit").length || T.actionsOf("turn.cancel").length || T.actionsOf("interaction.respond").length) {
    return T.fail("surface navigation must never submit, cancel or respond");
  }
  return T.ok();
`)
}

// TestHeaderSurfaceTabsTrackSessionRotation proves the tab hrefs follow a live
// session rotation (encoded anew) instead of freezing the boot session.
func TestHeaderSurfaceTabsTrackSessionRotation(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, chatSurfaceHrefsJS+`
  window.GoaChat.receiveEnvelope({
    v: 1, t: "session.rotated",
    data: { new_session_id: "new/sess 2", new_epoch: "epoch_2" }
  });
  var sid = window.GoaChat.getState().sessionId;
  if (sid !== "new/sess 2") return T.fail("session did not rotate: " + sid);
  var want = [
    "/s/new%2Fsess%202?ui=chat",
    "/s/new%2Fsess%202?ui=blocks&from=chat",
    "/s/new%2Fsess%202?ui=cells&from=chat"
  ];
  for (var i = 0; i < want.length; i++) {
    if (tabs[i].getAttribute("href") !== want[i]) {
      return T.fail("tab " + i + " href after rotation = " + tabs[i].getAttribute("href") + ", want " + want[i]);
    }
  }
  var cl = doc.getElementById("gchat-console-link");
  if (!cl || cl.getAttribute("href") !== want[1]) {
    return T.fail("composer Console href after rotation = " + (cl && cl.getAttribute("href")));
  }
  return T.ok();
`)
}

// TestHeaderSurfaceTabsReadOnlyViewer proves the surface strip stays usable
// (and the read-only banner Console link stays hardened) for a read-only
// viewer, with no actions emitted by navigation.
func TestHeaderSurfaceTabsReadOnlyViewer(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	chatBootCustom(h, "viewer", true, nil, nil)
	chatExpectModalJS(t, h, chatSurfaceHrefsJS+`
  var st = window.GoaChat.getState();
  if (st.role === "driver") return T.fail("precondition: viewer role expected");
  for (var i = 0; i < tabs.length; i++) {
    if (tabs[i].disabled === true) return T.fail("surface tab " + i + " must not be disabled in read-only");
    if (tabs[i].getAttribute("aria-disabled") === "true") return T.fail("surface tab " + i + " must not be aria-disabled");
    if (!tabs[i].getAttribute("href")) return T.fail("surface tab " + i + " must keep an href");
  }
  if (tabs[1].getAttribute("target") !== "_blank" || tabs[1].getAttribute("rel") !== "noopener noreferrer") {
    return T.fail("viewer surface links must stay hardened");
  }
  var cl = doc.getElementById("gchat-console-link");
  if (!cl) return T.fail("read-only banner Console link missing");
  if (cl.getAttribute("href") !== tabs[1].getAttribute("href")) return T.fail("banner Console href mismatch");
  if (cl.getAttribute("target") !== "_blank" || cl.getAttribute("rel") !== "noopener noreferrer") {
    return T.fail("banner Console link must be hardened");
  }
  var kindsBefore = T.outboxList().map(function (e) { return e.kind; }).join(",");
  tabs[1].click();
  if (T.outboxList().map(function (e) { return e.kind; }).join(",") !== kindsBefore) {
    return T.fail("viewer navigation emitted actions");
  }
  return T.ok();
`)
}

// TestPagerAndPTYModalSurfaceLinksMatchHeader proves the pager and PTY modals
// build their links through the same helper, so all entry points agree.
func TestPagerAndPTYModalSurfaceLinksMatchHeader(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, chatSurfaceHrefsJS+`
  var M = window.GoaChat.modal;
  var headerConsole = tabs[1].getAttribute("href");
  var headerTerminal = tabs[2].getAttribute("href");

  // Let the pager page request resolve cleanly.
  window.__httpHandler = function () {
    return { ok: true, status: 200, data: { lines: ["diff line"], next_offset: 1 } };
  };

  T.batch("interaction.requested", {
    interaction: { request_id: "pg_1", version: 1, kind: "pager", scope: "session",
      title: "Diff", body: "old line", allow_cancel: true }
  });
  var pager = M.topOpenRecord();
  if (!pager || pager.requestId !== "pg_1") return T.fail("pager modal did not open");
  var plink = pager.bodyEl.querySelector("a.gchat-btn");
  if (!plink) return T.fail("pager modal missing surface link");
  if (plink.getAttribute("href") !== headerConsole) {
    return T.fail("pager href " + plink.getAttribute("href") + " != header Console " + headerConsole);
  }
  if (plink.getAttribute("target") !== "_blank" || plink.getAttribute("rel") !== "noopener noreferrer") {
    return T.fail("pager link must be hardened");
  }
  if ((plink.getAttribute("aria-label") || "").indexOf("opens in a new tab") < 0) {
    return T.fail("pager link must announce new tab");
  }

  // Resolve the pager so the single broker slot frees, then open the PTY modal.
  T.batch("interaction.resolved", { request_id: "pg_1", reason: "answered", answered_by: "other" });
  T.batch("interaction.requested", {
    interaction: { request_id: "pty_1", version: 1, kind: "pty", scope: "session",
      title: "Terminal", body: "tty output", allow_cancel: true }
  });
  var pty = M.topOpenRecord();
  if (!pty || pty.requestId !== "pty_1") return T.fail("pty modal did not open");
  var tlink = pty.bodyEl.querySelector("a.gchat-btn");
  if (!tlink) return T.fail("pty modal missing surface link");
  if (tlink.getAttribute("href") !== headerTerminal) {
    return T.fail("pty href " + tlink.getAttribute("href") + " != header Terminal " + headerTerminal);
  }
  if (tlink.getAttribute("target") !== "_blank" || tlink.getAttribute("rel") !== "noopener noreferrer") {
    return T.fail("pty link must be hardened");
  }
  if ((tlink.getAttribute("aria-label") || "").indexOf("opens in a new tab") < 0) {
    return T.fail("pty link must announce new tab");
  }
  if ((tlink.textContent || "").indexOf("terminal") < 0) {
    return T.fail("pty link visible text must name the terminal, got " + tlink.textContent);
  }
  return T.ok();
`)
}

// TestChatModalReusesSurfaceHelper is a static guard: no hand-built /s/?ui=
// URL logic may reappear in chat-modal.js beside the shared helper.
func TestChatModalReusesSurfaceHelper(t *testing.T) {
	t.Parallel()
	src, err := chatStaticAssets.ReadFile("assets/chat-modal.js")
	if err != nil {
		t.Fatalf("read embedded chat-modal.js: %v", err)
	}
	text := string(src)
	for _, bad := range []string{`"/s/" + encodeURIComponent`, "?ui=blocks", "?ui=cells", "?ui=chat"} {
		if strings.Contains(text, bad) {
			t.Errorf("chat-modal.js duplicates surface URL building (%q); use G.ui.surfaceLink", bad)
		}
	}
	if !strings.Contains(text, "surfaceLinkFor") || !strings.Contains(text, "G.ui.surfaceLink") {
		t.Error("chat-modal.js must reuse the shared G.ui.surfaceLink helper")
	}
}

// TestSurfaceNavStaticAssets guards the static CSS/HTML the navigation relies
// on: tab styles, the conditional legacy return link, and no inline handlers.
func TestSurfaceNavStaticAssets(t *testing.T) {
	t.Parallel()
	assertSurfaceNavChatCSS(t)
	assertSurfaceNavLegacyCSS(t)
	assertSurfaceNavIndexHTML(t)
}

// assertSurfaceNavChatCSS checks the embedded chat stylesheet carries the
// surface navigation rules and no external asset references.
func assertSurfaceNavChatCSS(t *testing.T) {
	t.Helper()
	chatCSS, err := chatStaticAssets.ReadFile("assets/chat.css")
	if err != nil {
		t.Fatalf("read embedded chat.css: %v", err)
	}
	css := string(chatCSS)
	for _, want := range []string{
		".gchat-surface-nav {",
		".gchat-surface-link {",
		`.gchat-surface-tab[aria-current="page"] {`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("chat.css missing %q", want)
		}
	}
	if strings.Contains(css, "url(") || strings.Contains(css, "@import") {
		t.Error("chat.css must not contain url() or @import")
	}
}

// assertSurfaceNavLegacyCSS checks the legacy stylesheet still styles the
// conditional return link.
func assertSurfaceNavLegacyCSS(t *testing.T) {
	t.Helper()
	appCSS, err := assets.ReadFile("assets/app.css")
	if err != nil {
		t.Fatalf("read embedded app.css: %v", err)
	}
	legacyCSS := string(appCSS)
	for _, want := range []string{".chat-return {", `body[data-chat-return="1"] .screen`} {
		if !strings.Contains(legacyCSS, want) {
			t.Errorf("app.css missing %q", want)
		}
	}
}

// assertSurfaceNavIndexHTML checks the index template keeps the conditional
// return link and no inline handlers.
func assertSurfaceNavIndexHTML(t *testing.T) {
	t.Helper()
	indexHTML, err := assets.ReadFile("assets/index.html")
	if err != nil {
		t.Fatalf("read embedded index.html: %v", err)
	}
	html := string(indexHTML)
	for _, want := range []string{
		`{{if .ShowChatReturn}} data-chat-return="1"{{end}}`,
		`<a id="chat-return" class="chat-return" href="{{.ChatReturnHref}}">← Back to Chat</a>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html missing %q", want)
		}
	}
	if strings.Contains(html, "onclick") {
		t.Error("index.html must not attach inline handlers")
	}
}

// TestChatSurfaceHref covers the Go-side mirror of surfaceURL.
func TestChatSurfaceHref(t *testing.T) {
	t.Parallel()
	cases := []struct {
		id, plane, want string
	}{
		{"sess-1", "blocks", "/s/sess-1?ui=blocks"},
		{"sess-1", "cells", "/s/sess-1?ui=cells"},
		{"sess-1", "chat", "/s/sess-1?ui=chat"},
		{"sess-1", "CHAT", "/s/sess-1?ui=chat"},
		{"sess 1/x", "cells", "/s/sess%201%2Fx?ui=cells"},
		{"", "chat", "?ui=chat"},
		{"", "blocks", "?ui=blocks"},
		{"sess-1", "bogus", ""},
		{"sess-1", "", ""},
	}
	for _, tc := range cases {
		if got := ChatSurfaceHref(tc.id, tc.plane); got != tc.want {
			t.Errorf("ChatSurfaceHref(%q,%q) = %q, want %q", tc.id, tc.plane, got, tc.want)
		}
	}
	if got := chatReturnHref("sess-1"); got != "/s/sess-1?ui=chat" {
		t.Errorf("chatReturnHref(sess-1) = %q", got)
	}
}

// TestHasChatReturn pins the narrow from=chat validation: only the exact value
// "chat" turns on Back to Chat; no arbitrary return URL is honoured.
func TestHasChatReturn(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw  string
		want bool
	}{
		{"from=chat", true},
		{"from=chat&ui=blocks", true},
		{"from=blocks", false},
		{"from=cells", false},
		{"from=", false},
		{"from=CHAT", false},
		{"from=chatty", false},
		{"from=javascript:alert(1)", false},
		{"from=https://evil.example/", false},
		{"other=chat", false},
		{"", false},
		{"from=chat&from=other", true},
		{"from=other&from=chat", false},
	}
	for _, tc := range cases {
		values, err := url.ParseQuery(tc.raw)
		if err != nil {
			t.Fatalf("ParseQuery(%q): %v", tc.raw, err)
		}
		if got := hasChatReturn(values); got != tc.want {
			t.Errorf("hasChatReturn(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
	if hasChatReturn(nil) {
		t.Error("nil query must not report from=chat")
	}
}

// TestSurfaceNavigationHTTP drives the real handler: all three planes reach
// the same session, from=chat alone adds Back to Chat, invalid values do not,
// and default legacy pages remain unchanged.
func TestSurfaceNavigationHTTP(t *testing.T) {
	get := newSurfaceNavGetter(t, "sess-1")
	assertSurfaceNavChatShell(t, get)
	assertSurfaceNavPlanePairing(t, get)
	assertSurfaceNavBackToChat(t, get)
	assertSurfaceNavInvalidFrom(t, get)
	assertSurfaceNavLegacyDefault(t, get)
}

// newSurfaceNavGetter boots one session's chat server behind the real handler
// and returns a GET helper that asserts HTTP 200.
func newSurfaceNavGetter(t *testing.T, sid string) func(path string) string {
	t.Helper()
	root := t.TempDir()
	sharedHub := NewHub(8)
	cs := newP3ChatServer(t, sharedHub, nil, root, sid)
	srv := NewServer(NewVirtualTerminal(80, 24), 80, 24, ServerOptions{
		SessionID: func() string { return sid },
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
	return func(path string) string {
		t.Helper()
		code, _, body := p3HTTPGet(t, noRedir, ts.URL+path, nil)
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200 (body %q)", path, code, body)
		}
		return string(body)
	}
}

// assertSurfaceNavChatShell checks the chat plane renders the chat shell and
// never the legacy return link.
func assertSurfaceNavChatShell(t *testing.T, get func(string) string) {
	t.Helper()
	chatShell := get("/s/sess-1?ui=chat")
	for _, want := range []string{`data-plane="chat"`, `data-session="sess-1"`, `id="gchat-app"`} {
		if !strings.Contains(chatShell, want) {
			t.Errorf("?ui=chat shell missing %q", want)
		}
	}
	if strings.Contains(chatShell, `id="chat-return"`) {
		t.Error("chat shell must not render the legacy Back to Chat link")
	}
}

// assertSurfaceNavPlanePairing checks blocks and cells share the session and
// never show Back to Chat without from=chat.
func assertSurfaceNavPlanePairing(t *testing.T, get func(string) string) {
	t.Helper()
	for _, plane := range []string{"blocks", "cells"} {
		body := get("/s/sess-1?ui=" + plane)
		if !strings.Contains(body, `data-plane="`+plane+`"`) || !strings.Contains(body, `data-session="sess-1"`) {
			t.Errorf("?ui=%s page missing plane/session attributes", plane)
		}
		if strings.Contains(body, `id="chat-return"`) {
			t.Errorf("?ui=%s without from=chat must not render Back to Chat", plane)
		}
	}
}

// assertSurfaceNavBackToChat checks from=chat adds the return link pointing at
// the same session's chat page.
func assertSurfaceNavBackToChat(t *testing.T, get func(string) string) {
	t.Helper()
	for _, plane := range []string{"blocks", "cells"} {
		body := get("/s/sess-1?ui=" + plane + "&from=chat")
		for _, want := range []string{
			`data-chat-return="1"`,
			`id="chat-return"`,
			`class="chat-return"`,
			`href="/s/sess-1?ui=chat"`,
			"Back to Chat",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("?ui=%s&from=chat missing %q", plane, want)
			}
		}
	}
}

// assertSurfaceNavInvalidFrom checks invalid or absent from values never show
// the return link.
func assertSurfaceNavInvalidFrom(t *testing.T, get func(string) string) {
	t.Helper()
	for _, q := range []string{
		"/s/sess-1?ui=blocks&from=blocks",
		"/s/sess-1?ui=blocks&from=CHAT",
		"/s/sess-1?ui=blocks&from=chatty",
		"/s/sess-1?ui=blocks&from=",
		"/s/sess-1?ui=blocks&from=javascript:alert(1)",
		"/s/sess-1?ui=blocks&from=https://evil.example/",
		"/s/sess-1?ui=blocks",
		"/s/sess-1", // default legacy page
	} {
		body := get(q)
		if strings.Contains(body, `id="chat-return"`) || strings.Contains(body, "Back to Chat") {
			t.Errorf("%s must not render Back to Chat", q)
		}
		if strings.Contains(body, `data-chat-return="1"`) {
			t.Errorf("%s must not set data-chat-return", q)
		}
	}
}

// assertSurfaceNavLegacyDefault checks the legacy default page keeps its plane
// and session, and the empty-session alias keeps a query-relative return link.
func assertSurfaceNavLegacyDefault(t *testing.T, get func(string) string) {
	t.Helper()
	defaultBody := get("/s/sess-1")
	if !strings.Contains(defaultBody, `data-plane="blocks"`) || !strings.Contains(defaultBody, `data-session="sess-1"`) {
		t.Error("default legacy page plane/session attributes changed")
	}

	// Empty-session alias: known session "", return link is query-relative.
	emptyBody := get("/s/?ui=blocks&from=chat")
	if !strings.Contains(emptyBody, `href="?ui=chat"`) {
		t.Errorf("/s/?ui=blocks&from=chat missing query-relative Back to Chat href")
	}
}
