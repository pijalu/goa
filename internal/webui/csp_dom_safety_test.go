// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

// Fix 6 — CSP and DOM safety regression gates.
//
// These tests pin the strict nonce policy on the chat page and every legacy
// page touched by the new navigation, and prove that the new controls, links,
// and hostile fixture inputs stay text/DOM values with no inline handlers, no
// inline style attributes, no unsafe URL schemes, and no external side effects.

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

var (
	cspScriptTagRE    = regexp.MustCompile(`(?is)<script\b([^>]*)>`)
	cspStyleTagRE     = regexp.MustCompile(`(?is)<style\b([^>]*)>`)
	cspStyleNonceRE   = regexp.MustCompile(`<style nonce="([^"]+)"`)
	cspAssetSrcRE     = regexp.MustCompile(`src="/assets/[A-Za-z0-9._-]+(\?v=[^"]+)?"`)
	cspStripScriptRE  = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>`)
	cspStripStyleRE   = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style>`)
	cspInlineHandler  = regexp.MustCompile(`(?i)\son[a-z]+\s*=`)
	cspInlineStyle    = regexp.MustCompile(`(?i)\sstyle\s*=`)
	cspTemplateOnAttr = regexp.MustCompile(`(?i)\son[a-z]+\s*=`)
)

// newCSPTestServer builds a Chat-enabled webui server whose surface is fixed at
// start (chat or blocks), so every served page can be requested over HTTP.
func newCSPTestServer(t *testing.T, defaultUI string, plane Plane) *httptest.Server {
	t.Helper()
	sid := "sess-1"
	root := t.TempDir()
	hub := NewHub(8)
	cs := newP3ChatServer(t, hub, nil, root, sid)
	srv := NewServer(NewVirtualTerminal(80, 24), 80, 24, ServerOptions{
		SessionID: func() string { return sid },
		DefaultUI: defaultUI,
		Plane:     plane,
		Chat:      cs,
		ChatHub:   hub,
		Logger:    discardLogger(),
	})
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func cspNonceFromHTML(t *testing.T, html string) string {
	t.Helper()
	m := cspStyleNonceRE.FindStringSubmatch(html)
	if len(m) != 2 || m[1] == "" {
		t.Fatalf("page has no nonced <style> tag to bind the CSP nonce")
	}
	return m[1]
}

func checkCSPTagsForNonce(t *testing.T, html, nonce, path string) {
	t.Helper()
	checkStyleTagsForNonce(t, html, nonce, path)
	checkScriptTagsForNonce(t, html, nonce, path)
}

func checkStyleTagsForNonce(t *testing.T, html, nonce, path string) {
	t.Helper()
	seenStyle := 0
	for _, m := range cspStyleTagRE.FindAllStringSubmatch(html, -1) {
		seenStyle++
		if !strings.Contains(m[1], `nonce="`+nonce+`"`) {
			t.Errorf("%s: style tag missing the page nonce: %s", path, m[1])
		}
	}
	if seenStyle == 0 {
		t.Errorf("%s: page has no style tag at all", path)
	}
}

func checkScriptTagsForNonce(t *testing.T, html, nonce, path string) {
	t.Helper()
	seenScript := 0
	for _, m := range cspScriptTagRE.FindAllStringSubmatch(html, -1) {
		seenScript++
		attrs := m[1]
		if strings.Contains(attrs, "nonce=") {
			if !strings.Contains(attrs, `nonce="`+nonce+`"`) {
				t.Errorf("%s: inline script nonce does not match the CSP header: %s", path, attrs)
			}
			if strings.Contains(attrs, "src=") {
				t.Errorf("%s: script tag mixes nonce with src: %s", path, attrs)
			}
			continue
		}
		if !cspAssetSrcRE.MatchString(attrs) {
			t.Errorf("%s: script without a nonce must be a same-origin /assets/ script: %s", path, attrs)
		}
	}
	if seenScript == 0 {
		t.Errorf("%s: page has no script tag at all", path)
	}
}

// cspHardeningHeaders enumerates the non-CSP security headers every served
// page must carry.
var cspHardeningHeaders = map[string]string{
	"X-Content-Type-Options":       "nosniff",
	"X-Frame-Options":              "DENY",
	"Referrer-Policy":              "no-referrer",
	"Cross-Origin-Opener-Policy":   "same-origin",
	"Cross-Origin-Resource-Policy": "same-origin",
}

func checkCSPHeaderShape(t *testing.T, path string, hdr http.Header, html string) {
	t.Helper()
	nonce := cspNonceFromHTML(t, html)
	csp := hdr.Get("Content-Security-Policy")
	if csp != cspHeader(nonce) {
		t.Fatalf("CSP header shape changed for %s:\n got: %s\nwant: %s", path, csp, cspHeader(nonce))
	}
	if strings.Contains(csp, "'unsafe-") || strings.Contains(csp, "unsafe-inline") {
		t.Errorf("%s: CSP carries an unsafe escape hatch: %s", path, csp)
	}
	for k, want := range cspHardeningHeaders {
		if got := hdr.Get(k); got != want {
			t.Errorf("%s: %s = %q, want %q", path, k, got, want)
		}
	}
	checkCSPTagsForNonce(t, html, nonce, path)
}

// checkNoInlineMarkup strips script/style bodies, then asserts the remaining
// markup has no inline event handlers or inline style attributes, and that no
// javascript: URL appears anywhere in the served document.
func checkNoInlineMarkup(t *testing.T, path, html string) {
	t.Helper()
	markup := cspStripScriptRE.ReplaceAllString(html, "")
	markup = cspStripStyleRE.ReplaceAllString(markup, "")
	if loc := cspInlineHandler.FindString(markup); loc != "" {
		t.Errorf("%s: inline event handler attribute in markup: %q", path, loc)
	}
	if loc := cspInlineStyle.FindString(markup); loc != "" {
		t.Errorf("%s: inline style attribute in markup: %q", path, loc)
	}
	if strings.Contains(html, "javascript:") {
		t.Errorf("%s: served document contains a javascript: URL", path)
	}
}

// checkNoRemovedNavigation asserts the removed surface navigation never comes
// back: no Back to Chat anchor, no data flag, no new-tab target, whatever the
// query asked for (`?ui=`, `?from=`).
func checkNoRemovedNavigation(t *testing.T, path, html string) {
	t.Helper()
	for _, bad := range []string{`id="chat-return"`, "data-chat-return", "Back to Chat", `target="_blank"`} {
		if strings.Contains(html, bad) {
			t.Errorf("%s carries removed navigation %q", path, bad)
		}
	}
}

// TestCSPHeaderExactShapeOnChatAndTouchedLegacyURLs asserts the policy stays
// byte-identical to cspHeader(nonce) on the chat shell and the legacy pages,
// with no inline handlers/styles or escape hatches, for both start-time
// surfaces and for queries that used to switch them. The policy is not
// loosened and no new directive is silently added.
func TestCSPHeaderExactShapeOnChatAndTouchedLegacyURLs(t *testing.T) {
	noRedir := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	paths := []string{
		"/s/sess-1",
		"/s/sess-1?ui=chat",
		"/s/sess-1?ui=blocks",
		"/s/sess-1?ui=cells",
		"/s/sess-1?ui=blocks&from=chat",
		"/s/sess-1?ui=cells&from=chat",
		"/s/?ui=blocks&from=chat",
	}
	for _, surf := range []struct {
		name, defaultUI string
		plane           Plane
	}{
		{"chat", "chat", PlaneChat},
		{"blocks", "blocks", PlaneBlocks},
	} {
		ts := newCSPTestServer(t, surf.defaultUI, surf.plane)
		for _, path := range paths {
			t.Run(surf.name+path, func(t *testing.T) {
				code, hdr, body := p3HTTPGet(t, noRedir, ts.URL+path, nil)
				if code != http.StatusOK {
					t.Fatalf("GET %s = %d, want 200", path, code)
				}
				html := string(body)
				checkCSPHeaderShape(t, path, hdr, html)
				checkNoInlineMarkup(t, path, html)
				checkNoRemovedNavigation(t, path, html)
			})
		}
	}
}

// TestStaticTemplatesHaveNoInlineHandlersOrStyles guards the raw HTML shells.
func TestStaticTemplatesHaveNoInlineHandlersOrStyles(t *testing.T) {
	t.Parallel()
	legacy, err := fs.ReadFile(assets, "assets/index.html")
	if err != nil {
		t.Fatalf("read assets/index.html: %v", err)
	}
	templates := []struct {
		name string
		text string
	}{
		{"assets/chat.html", chatHTMLTemplateText},
		{"assets/index.html", string(legacy)},
	}
	for _, tc := range templates {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			html := tc.text
			if loc := cspTemplateOnAttr.FindString(html); loc != "" {
				t.Errorf("%s has an inline event handler attribute: %q", tc.name, loc)
			}
			if loc := cspInlineStyle.FindString(html); loc != "" {
				t.Errorf("%s has an inline style attribute: %q", tc.name, loc)
			}
			if strings.Contains(html, "javascript:") {
				t.Errorf("%s contains javascript: in static template", tc.name)
			}
		})
	}
}

// TestStaticScriptsDoNotSetInlineStyleOrHandlerAttrs pins that no chat or
// legacy script creates inline style or event-handler attributes through the
// DOM (they would be blocked by the strict policy that allows no 'unsafe-inline').
func TestStaticScriptsDoNotSetInlineStyleOrHandlerAttrs(t *testing.T) {
	t.Parallel()
	files := []struct {
		fsys fs.FS
		name string
	}{
		{chatStaticAssets, "assets/chat-md.js"},
		{chatStaticAssets, "assets/chat-modal.js"},
		{chatStaticAssets, "assets/chat-ui.js"},
		{chatStaticAssets, "assets/chat.js"},
		{assets, "assets/app.js"},
	}
	badTokens := []string{
		`setAttribute("style"`, `setAttribute('style'`,
		`setAttribute("on`, `setAttribute('on`,
		`"srcdoc"`, `'srcdoc'`,
	}
	for _, tc := range files {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			data, err := fs.ReadFile(tc.fsys, tc.name)
			if err != nil {
				t.Fatalf("read %s: %v", tc.name, err)
			}
			text := string(data)
			for _, bad := range badTokens {
				if strings.Contains(text, bad) {
					t.Errorf("%s sets a policy-blocked attribute via %q", tc.name, bad)
				}
			}
		})
	}
}

// TestStaticTargetBlankLinksCarryNoopenerNoreferrer asserts every new-tab
// creation site in the embedded scripts is paired with the full rel value.
func TestStaticTargetBlankLinksCarryNoopenerNoreferrer(t *testing.T) {
	t.Parallel()
	files := []struct {
		fsys fs.FS
		name string
	}{
		{chatStaticAssets, "assets/chat-md.js"},
		{chatStaticAssets, "assets/chat-modal.js"},
		{chatStaticAssets, "assets/chat-ui.js"},
		{chatStaticAssets, "assets/chat.js"},
		{assets, "assets/app.js"},
	}
	for _, tc := range files {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			data, err := fs.ReadFile(tc.fsys, tc.name)
			if err != nil {
				t.Fatalf("read %s: %v", tc.name, err)
			}
			checkTargetBlankRel(t, tc.name, string(data))
		})
	}
}

// checkTargetBlankRel verifies every target=_blank site in one asset is paired
// with the full rel hardening (noopener and noreferrer, never one alone).
func checkTargetBlankRel(t *testing.T, name, text string) {
	t.Helper()
	blanks := strings.Count(text, "_blank")
	pairs := strings.Count(text, "noopener noreferrer")
	noop := strings.Count(text, "noopener")
	noref := strings.Count(text, "noreferrer")
	if blanks == 0 {
		if pairs != 0 {
			t.Errorf("%s mentions rel hardening without any target=_blank site", name)
		}
		return
	}
	if pairs < blanks {
		t.Errorf("%s has %d target=_blank sites but only %d 'noopener noreferrer' pairs", name, blanks, pairs)
	}
	if noop != pairs || noref != pairs {
		t.Errorf("%s has unpaired rel hardening: noopener=%d noreferrer=%d pairs=%d", name, noop, noref, pairs)
	}
}

// TestHostileToolMetadataStaysLiteralText seeds the Tools catalogue with
// hostile markup and asserts every field renders as literal text with no
// injected element, no event/style attribute, and no network side effect.
func TestHostileToolMetadataStaysLiteralText(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;
  window.__xss = 0;
  var hostileName = '<img src=x onerror=window.__xss=1>';
  var hostileLabel = '<svg onload=window.__xss=1>';
  var hostileDesc = '<script>window.__xss=1</script>';
  var hostileGate = '<img src=x onerror=window.__xss=1>';
  var callsBefore = window.__httpCalls.length;

  T.batch("tools.changed", { tools: [
    { name: hostileName, label: hostileLabel, description: hostileDesc,
      enabled: true, available: true, restart_required: false },
    { name: "gated", label: "Gated", description: "needs a provider",
      enabled: false, available: false, gate_reason: hostileGate, restart_required: false }
  ] });
  if (T.actionsOf("tool.set").length !== 0) return T.fail("hostile catalogue must not send actions");

  doc.getElementById("gchat-tools-btn").click();
  var list = doc.getElementById("gchat-tools-list");
  if (!list) return T.fail("Tools palette did not open");
  var rows = list.querySelectorAll("li.gchat-tool-row");
  if (rows.length !== 2) return T.fail("expected 2 tool rows, got " + rows.length);

  var first = null, gated = null;
  for (var i = 0; i < rows.length; i++) {
    if (rows[i].getAttribute("data-tool-name") === hostileName) first = rows[i];
    if (rows[i].getAttribute("data-tool-name") === "gated") gated = rows[i];
  }
  if (!first) return T.fail("hostile tool name must survive as a literal data attribute");
  if (!gated) return T.fail("gated tool row missing");

  var nameEl = first.querySelector("code.gchat-tool-name");
  if (!nameEl || nameEl.textContent !== hostileName) {
    return T.fail("hostile tool name not literal text: " + (nameEl && nameEl.textContent));
  }
  var descEl = first.querySelector("p.gchat-tool-desc");
  if (!descEl || descEl.textContent !== hostileDesc) {
    return T.fail("hostile description not literal text: " + (descEl && descEl.textContent));
  }
  var labelEl = first.querySelector("span.gchat-tool-label");
  if (!labelEl || labelEl.textContent !== hostileLabel) {
    return T.fail("hostile label not literal text: " + (labelEl && labelEl.textContent));
  }
  var sw = first.querySelector("button.gchat-switch");
  if (!sw) return T.fail("switch missing");
  if ((sw.getAttribute("aria-label") || "").indexOf(hostileLabel) !== 0) {
    return T.fail("switch aria-label must start with the literal hostile label, got " + sw.getAttribute("aria-label"));
  }
  var gateEl = gated.querySelector("span.gchat-tool-gate");
  if (!gateEl || gateEl.textContent !== hostileGate) {
    return T.fail("hostile gate reason not literal text: " + (gateEl && gateEl.textContent));
  }

  // Nothing was parsed into elements or policy-blocked attributes. The title
  // bar and the modal's own close control legitimately carry icon <svg> nodes
  // (class gchat-icon), so the injection check allows exactly that one and
  // forbids every other element kind in the modal root.
  var root = doc.getElementById("gchat-modal-root");
  var injected = root.querySelectorAll("script,img,iframe,object,embed");
  if (injected.length !== 0) {
    return T.fail("hostile tool metadata created an element");
  }
  var svgs = root.querySelectorAll("svg");
  if (svgs.length > 1) return T.fail("hostile tool metadata created an element");
  for (var s = 0; s < svgs.length; s++) {
    if (!svgs[s].classList.contains("gchat-icon")) return T.fail("non-icon svg in modal root");
  }
  if (window.__xss !== 0) return T.fail("hostile tool metadata executed script");
  var all = root.querySelectorAll("*");
  for (var j = 0; j < all.length; j++) {
    var attrs = all[j]._attrOrder || [];
    for (var a = 0; a < attrs.length; a++) {
      var an = String(attrs[a]).toLowerCase();
      if (an.indexOf("on") === 0 || an === "style") {
        return T.fail("modal element has policy-blocked attribute " + an);
      }
    }
  }
  if (window.__httpCalls.length !== callsBefore) {
    return T.fail("hostile tool metadata triggered network calls");
  }
  return T.ok();
`)
}

// TestHostileStreamPayloadsStayLiteralText drives hostile item IDs, turn IDs,
// invalid timestamps, reasoning, and Markdown through the keyed stream and
// asserts literal text, no injected elements, no unsafe URLs, and no
// executes/network side effects.
func TestHostileStreamPayloadsStayLiteralText(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	hostileID := `id"><img src=x onerror=window.__xss=1>`
	hostileTurn := `turn'><svg onload=window.__xss=1>`
	hostileID2 := `id2"><script>window.__xss=1</script>`
	hostileMD := `Hi <img src=x onerror=window.__xss=1> [bad](javascript:window.__xss=1)`
	hostileThinking := `plan <img src=x onerror=window.__xss=1> [ok](https://ok.example/x)`
	hostileAnswer := `answer <script>window.__xss=1</script>`

	chatRecv(h, map[string]any{
		"v": 1, "t": "chat.events", "epoch": "epoch_1", "seq": 1,
		"ops": []any{
			map[string]any{"op": "message.upsert", "data": map[string]any{"item": map[string]any{
				"id": hostileID, "kind": "user", "markdown": hostileMD,
				"turn_id": hostileTurn, "created_at_ms": "<script>window.__xss=1</script>",
			}}},
			map[string]any{"op": "message.upsert", "data": map[string]any{"item": map[string]any{
				"id": hostileID2, "kind": "assistant", "markdown": hostileAnswer,
				"thinking": hostileThinking, "streaming": true,
				"turn_id": hostileTurn, "created_at_ms": -1,
			}}},
		},
	})

	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  window.__xss = 0;
  // Scoped to the stream: the title bar carries its own decorative icon <svg>
  // nodes, which are not created from stream payloads.
  var streamEl = doc.getElementById("gchat-stream");
  if (streamEl.querySelectorAll("script,img,svg,iframe,object,embed").length !== 0) {
    return T.fail("hostile stream payloads created an element");
  }
  if (window.__xss !== 0) return T.fail("hostile stream payload executed script");

  var hostileID = '`+hostileID+`';
  var hostileID2 = '`+hostileID2+`';
  var lis = doc.querySelectorAll("#gchat-stream li");
  var userLi = null, asstLi = null;
  for (var i = 0; i < lis.length; i++) {
    var k = lis[i].getAttribute("data-item-id");
    if (k === hostileID) userLi = lis[i];
    if (k === hostileID2) asstLi = lis[i];
  }
  if (!userLi) return T.fail("hostile item id must remain a literal data-item-id");
  if (!asstLi) return T.fail("hostile assistant id must remain a literal data-item-id");

  if ((userLi.textContent || "").indexOf("Hi <img src=x onerror=window.__xss=1>") < 0) {
    return T.fail("hostile markdown text not literal: " + userLi.textContent);
  }
  if ((userLi.textContent || "").indexOf("[bad](javascript:window.__xss=1)") < 0) {
    return T.fail("unsafe markdown link must be rendered as literal text: " + userLi.textContent);
  }
  if ((asstLi.textContent || "").indexOf("answer <script>window.__xss=1</script>") < 0) {
    return T.fail("hostile assistant markdown not literal: " + asstLi.textContent);
  }
  // Invalid numeric timestamps render no <time> element.
  if (userLi.querySelectorAll("time").length !== 0 || asstLi.querySelectorAll("time").length !== 0) {
    return T.fail("invalid timestamps must not render a <time> element");
  }
  // Reasoning stays literal text; a safe markdown link inside is hardened.
  var details = asstLi.querySelector("details.gchat-thinking");
  if (!details) return T.fail("assistant reasoning disclosure missing");
  if ((details.textContent || "").indexOf("plan <img src=x onerror=window.__xss=1>") < 0) {
    return T.fail("hostile reasoning not literal text: " + details.textContent);
  }
  var anchors = details.querySelectorAll("a");
  if (anchors.length !== 1) return T.fail("expected one safe reasoning anchor, got " + anchors.length);
  if (anchors[0].getAttribute("href") !== "https://ok.example/x") {
    return T.fail("reasoning safe link href wrong: " + anchors[0].getAttribute("href"));
  }
  if (anchors[0].getAttribute("target") !== "_blank" || anchors[0].getAttribute("rel") !== "noopener noreferrer") {
    return T.fail("reasoning safe link must be hardened");
  }

  // Global invariants across every rendered element.
  var all = doc.querySelectorAll("*");
  for (var j = 0; j < all.length; j++) {
    var el = all[j];
    var attrs = el._attrOrder || [];
    for (var a = 0; a < attrs.length; a++) {
      var an = String(attrs[a]).toLowerCase();
      var av = String(el.getAttribute(attrs[a]));
      if (an.indexOf("on") === 0 || an === "style") {
        return T.fail("element has policy-blocked attribute " + an);
      }
      if (an === "href" || an === "src") {
        var low = av.replace(/[\x00-\x20]/g, "").toLowerCase();
        if (low.indexOf("javascript:") === 0 || low.indexOf("vbscript:") === 0 || low.indexOf("data:text/html") === 0) {
          return T.fail("element has unsafe URL attribute " + an + "=" + av);
        }
      }
    }
    if (el.getAttribute("target") !== null) {
      if (el.getAttribute("target") !== "_blank" || el.getAttribute("rel") !== "noopener noreferrer") {
        return T.fail("target=_blank element without full rel hardening");
      }
    }
  }
  return T.ok();
`)
}
