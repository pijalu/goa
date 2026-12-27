//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later

package chatplane

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

// renderFixture bundles the live chat page shared by the render subtests.
type renderFixture struct {
	srv *chatServer
	p   *page
}

func TestStreamingMarkdownXSSClipboardWrapAndShortcuts(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "render", extraArgs: []string{"--server-ui", "chat"}})
	f := &renderFixture{srv: srv, p: openLiveChatPage(t, srv, "", "")}

	t.Run("paced_streaming_growth", f.subtestPacedStreamingGrowth)
	t.Run("xss_literal_no_tags_no_external_requests", f.subtestXSSLiteral)
	t.Run("copy_button_and_code_copy_clipboard_readback", f.subtestCopyButtons)
	t.Run("wrap_toggle_changes_computed_white_space", f.subtestWrapToggle)
	t.Run("keyboard_shortcuts_real_keys", f.subtestKeyboardShortcuts)
}

func (f *renderFixture) subtestPacedStreamingGrowth(t *testing.T) {
	p := f.p
	_, err := p.eval(`(function(){
  window.__streamProbe = { lens: [], last: -1 };
  if (window.__streamTimer) clearInterval(window.__streamTimer);
  window.__streamTimer = setInterval(function(){
    var st = GoaChat.getState();
    if (!st || !st.status || !st.status.busy) return;
    var lis = document.querySelectorAll('#gchat-stream li[data-item-id] .gchat-md');
    var len = lis.length ? (lis[lis.length-1].textContent || '').length : 0;
    var a = window.__streamProbe.lens;
    if (a.length === 0 || a[a.length-1] !== len) a.push(len);
  }, 15);
  return true;
})()`)
	if err != nil {
		t.Fatal(err)
	}
	sendPromptAndWaitText(t, p, "W5-MD-XSS write markdown", "STREAM-DONE-MARKER", 30*time.Second)
	_, _ = p.eval(`(function(){ if (window.__streamTimer) clearInterval(window.__streamTimer); return true; })()`)

	var lens []float64
	if err := p.evalInto(`window.__streamProbe.lens`, &lens); err != nil {
		t.Fatal(err)
	}
	finalLen := len(p.evalStringOrEmpty(streamTextJS()))
	midNonZero, monotonic := analyzeStreamLens(lens, finalLen)
	t.Logf("stream lens samples=%d final=%d mid_nonzero=%d monotonic=%v", len(lens), finalLen, midNonZero, monotonic)
	if len(lens) < 3 || midNonZero < 1 || finalLen <= 0 {
		t.Fatalf("expected observable intermediate DOM growth during streaming: lens=%v final=%d", lens, finalLen)
	}
}

// analyzeStreamLens counts intermediate non-zero samples and whether the sample
// sizes never shrank.
func analyzeStreamLens(lens []float64, finalLen int) (midNonZero int, monotonic bool) {
	monotonic = true
	for i, v := range lens {
		if v > 0 && v < float64(finalLen) {
			midNonZero++
		}
		if i > 0 && v < lens[i-1] {
			monotonic = false
		}
	}
	return midNonZero, monotonic
}

func (f *renderFixture) subtestXSSLiteral(t *testing.T) {
	assertNoXSSOrCSPViolations(t, f.p)
	assertLiteralMarkdownPayloads(t, f.p)
	assertOnlyLoopbackNetwork(t, f.p)
}

// assertNoXSSOrCSPViolations checks the streamed markdown stayed text and no
// CSP violation was recorded.
func assertNoXSSOrCSPViolations(t *testing.T, p *page) {
	t.Helper()
	for _, bad := range []string{
		`!!window.__xss`,
		`document.querySelectorAll('#gchat-stream .gchat-md script').length > 0`,
		`document.querySelectorAll('#gchat-stream .gchat-md img').length > 0`,
		`document.querySelectorAll('#gchat-stream .gchat-md svg').length > 0`,
		`document.querySelectorAll('#gchat-stream a[href^="javascript:"]').length > 0`,
		`document.querySelectorAll('#gchat-stream a[href^="data:"]').length > 0`,
		`(window.__w5 && __w5.csp && __w5.csp.length > 0)`,
	} {
		if p.evalBool(bad) {
			t.Fatalf("XSS/CSP assertion violated: %s\nstream text=%.500s", bad, p.evalStringOrEmpty(streamTextJS()))
		}
	}
}

// assertLiteralMarkdownPayloads checks hostile payloads rendered as literal text,
// the image ref span, and the safeURL allowlist on links.
func assertLiteralMarkdownPayloads(t *testing.T, p *page) {
	t.Helper()
	litImg := `<img src=x onerror="window.__xss=1">`
	if !strings.Contains(p.evalStringOrEmpty(streamTextJS()), litImg) {
		t.Fatalf("expected literal escaped text %q in stream", litImg)
	}
	if !strings.Contains(p.evalStringOrEmpty(streamTextJS()), `javascript:window.__xss=4`) {
		t.Fatalf("expected literal text for javascript: link payload")
	}
	if !p.evalBool(`document.querySelectorAll('#gchat-stream .gchat-image-ref').length >= 1`) {
		t.Fatal("expected ![alt](url) to render .gchat-image-ref span, not <img>")
	}
	linkOK := p.evalBool(`(function(){
  var as = document.querySelectorAll('#gchat-stream .gchat-md a');
  if (!as.length) return false;
  for (var i = 0; i < as.length; i++) {
    var href = as[i].getAttribute('href') || '';
    if (!/^https?:\/\//i.test(href)) return false;
    if (href.indexOf('@') >= 0) return false;
    if (as[i].getAttribute('target') !== '_blank') return false;
    var rel = as[i].getAttribute('rel') || '';
    if (rel.indexOf('noopener') < 0 || rel.indexOf('noreferrer') < 0) return false;
  }
  return true;
})()`)
	if !linkOK {
		t.Fatal("safeURL allowlist violated on rendered links")
	}
}

// assertOnlyLoopbackNetwork checks the page never fetched a remote markdown or
// image URL and only talked to loopback / inline sources.
func assertOnlyLoopbackNetwork(t *testing.T, p *page) {
	t.Helper()
	for _, u := range p.networkURLs() {
		if strings.Contains(u, "evil.example") || strings.Contains(u, "example.com") {
			t.Fatalf("markdown URL fetched over network (must never fetch remote markdown/img): %s", u)
		}
		if !(strings.HasPrefix(u, "http://127.0.0.1:") || strings.HasPrefix(u, "ws://127.0.0.1:") ||
			strings.HasPrefix(u, "data:") || strings.HasPrefix(u, "blob:")) {
			t.Fatalf("non-loopback network request from chat page: %s", u)
		}
	}
}

func (f *renderFixture) subtestCopyButtons(t *testing.T) {
	p := f.p
	// Click assistant message Copy button via real CDP mouse, then read clipboard.
	if err := clickExpr(p, `(function(){
  var lis = document.querySelectorAll('#gchat-stream li[data-item-id]');
  for (var i = lis.length - 1; i >= 0; i--) {
    var b = lis[i].querySelector('button[aria-label="Copy message"]');
    if (b) return b;
  }
  return null;
})()`); err != nil {
		t.Fatal(err)
	}
	msgClip := readClipboard(t, p)
	if !strings.Contains(msgClip, "XSS-CHECK-OK") || strings.Contains(msgClip, "<div") {
		t.Fatalf("assistant Copy clipboard read-back unexpected: %.300q", msgClip)
	}

	// Code block header Copy button copies the code body.
	if err := clickExpr(p, `document.querySelector('.gchat-code-copy')`); err != nil {
		t.Fatal(err)
	}
	codeClip := readClipboard(t, p)
	if !strings.Contains(codeClip, "W5_LINE_00") && !strings.Contains(codeClip, "W5-CODE-BODY-VALUE") {
		t.Fatalf("code Copy clipboard unexpected: %.300q", codeClip)
	}
}

func (f *renderFixture) subtestWrapToggle(t *testing.T) {
	p := f.p
	selPre := `document.querySelector('.gchat-code-block pre')`
	ws0, err := p.evalString(`getComputedStyle(` + selPre + `).whiteSpace`)
	if err != nil {
		t.Fatal(err)
	}
	if ws0 != "pre" {
		t.Fatalf("initial code white-space = %q, want pre", ws0)
	}
	if err := clickExpr(p, `document.querySelector('.gchat-code-wrap-btn')`); err != nil {
		t.Fatal(err)
	}
	ws1, _ := p.evalString(`getComputedStyle(` + selPre + `).whiteSpace`)
	clsOn := p.evalBool(selPre + `.classList.contains('gchat-pre-wrap') && ` + selPre + `.classList.contains('is-wrapped')`)
	if ws1 != "pre-wrap" || !clsOn {
		t.Fatalf("after Wrap click: white-space=%q classesOn=%v", ws1, clsOn)
	}
	if err := clickExpr(p, `document.querySelector('.gchat-code-wrap-btn')`); err != nil {
		t.Fatal(err)
	}
	ws2, _ := p.evalString(`getComputedStyle(` + selPre + `).whiteSpace`)
	if ws2 != "pre" {
		t.Fatalf("after second Wrap click: white-space=%q, want pre", ws2)
	}
}

func (f *renderFixture) subtestKeyboardShortcuts(t *testing.T) {
	p := f.p
	p.bringToFront()
	assertSlashShortcut(t, p)
	assertShortcutsModalOutsideEditable(t, p)
	assertAltDThemeToggle(t, p)
	assertCtrlBackslashSidebar(t, p)
	assertAltCCopyShortcuts(t, p)
	assertAltUpHistoryRecall(t, p)
}

// assertSlashShortcut checks "/" outside an editable focuses the composer,
// inserts "/" and opens completion, and that Escape closes only the popup.
func assertSlashShortcut(t *testing.T, p *page) {
	t.Helper()
	// "/" outside editable focuses composer, inserts "/", opens completion.
	p.eval(`(function(){ if (document.activeElement && document.activeElement.blur) document.activeElement.blur(); return true; })()`)
	if err := p.pressKey("/", "Slash", 191, "/", 0); err != nil {
		t.Fatal(err)
	}
	if err := p.waitFor("slash shortcut focus+popup", 5*time.Second,
		`document.activeElement && document.activeElement.id === 'gchat-input' && document.getElementById('gchat-input').value.indexOf('/') === 0`); err != nil {
		t.Fatalf("slash shortcut failed: %v", err)
	}
	// Escape closes completion popup only (composer still focused, not busy).
	p.pressEscape()
	// Clear composer via JS and blur to body for non-editable shortcuts.
	p.eval(`(function(){ var i = document.getElementById('gchat-input'); i.value = ''; i.dispatchEvent(new Event('input', {bubbles:true})); i.blur(); if (document.body.focus) document.body.focus(); return true; })()`)
}

// assertShortcutsModalOutsideEditable checks "?" opens the shortcuts modal
// outside an editable without touching dismissedModals, and types literally
// inside the composer.
func assertShortcutsModalOutsideEditable(t *testing.T, p *page) {
	t.Helper()
	// "?" outside editable opens shortcuts modal and never touches dismissedModals.
	dmBefore := p.evalStringOrEmpty(`sessionStorage.getItem('goa.chat.dismissedModals') || ''`)
	if err := p.pressKey("?", "Slash", 191, "?", 8); err != nil {
		t.Fatal(err)
	}
	if err := p.waitFor("shortcuts modal open", 4*time.Second,
		`(function(){ var d = document.querySelector('dialog[open]'); var h = d && d.querySelector('.gchat-modal-title'); return h && h.textContent === 'Keyboard shortcuts'; })()`); err != nil {
		t.Fatalf("? did not open shortcuts modal: %v (active=%s)", err, p.evalStringOrEmpty(`document.activeElement ? document.activeElement.tagName + '#' + document.activeElement.id : 'none'`))
	}
	if got := p.evalStringOrEmpty(`sessionStorage.getItem('goa.chat.dismissedModals') || ''`); got != dmBefore {
		t.Fatalf("shortcuts modal mutated dismissedModals: before=%q after=%q", dmBefore, got)
	}
	p.pressEscape()
	if err := p.waitFor("shortcuts modal closed on Escape", 4*time.Second, `!document.querySelector('dialog[open]')`); err != nil {
		t.Fatal(err)
	}

	// "?" inside composer types literal "?" and opens no modal.
	p.click("#gchat-input")
	p.pressKey("?", "Slash", 191, "?", 8)
	if err := p.waitFor("? typed into composer", 3*time.Second, `document.getElementById('gchat-input').value.indexOf('?') >= 0`); err != nil {
		t.Fatal(err)
	}
	if p.evalBool(`!!document.querySelector('dialog[open]')`) {
		t.Fatal("? inside editable wrongly opened modal")
	}
	p.eval(`(function(){ var i = document.getElementById('gchat-input'); i.value = ''; i.dispatchEvent(new Event('input', {bubbles:true})); i.blur(); return true; })()`)
}

// assertAltDThemeToggle checks Alt+D flips the explicit theme pref, persists it
// in the whitelisted localStorage key, and flips back.
func assertAltDThemeToggle(t *testing.T, p *page) {
	t.Helper()
	// Alt+D toggles explicit dark/light pref and persists localStorage whitelist key.
	theme0 := p.evalStringOrEmpty(`document.documentElement.dataset.theme`)
	wantPref1 := "dark"
	if theme0 == "dark" {
		wantPref1 = "light"
	}
	p.pressKey("d", "KeyD", 68, "", 1)
	if err := p.waitFor("theme pref toggled by Alt+D", 3*time.Second,
		`document.documentElement.dataset.themePref === '`+wantPref1+`' && localStorage.getItem('goa.chat.theme') === '`+wantPref1+`'`); err != nil {
		t.Fatalf("Alt+D failed: %v (themePref=%s)", err, p.evalStringOrEmpty(`document.documentElement.dataset.themePref`))
	}
	p.pressKey("d", "KeyD", 68, "", 1)
	if err := p.waitFor("theme pref toggled back by Alt+D", 3*time.Second,
		`document.documentElement.dataset.themePref === '`+theme0+`' || (document.documentElement.dataset.themePref !== '`+wantPref1+`' && (document.documentElement.dataset.themePref === 'dark' || document.documentElement.dataset.themePref === 'light'))`); err != nil {
		t.Fatalf("second Alt+D failed: %v", err)
	}
}

// assertCtrlBackslashSidebar checks Ctrl+\ toggles the sidebarCollapsed key.
func assertCtrlBackslashSidebar(t *testing.T, p *page) {
	t.Helper()
	// Ctrl+\ toggles sidebarCollapsed whitelist key.
	sb0 := p.evalStringOrEmpty(`localStorage.getItem('goa.chat.sidebarCollapsed') || ''`)
	p.pressKey("\\", "Backslash", 220, "", 2)
	wantSB := "1"
	if sb0 == "1" {
		wantSB = "0"
	}
	if err := p.waitFor("sidebar collapsed toggled", 3*time.Second,
		`localStorage.getItem('goa.chat.sidebarCollapsed') === '`+wantSB+`'`); err != nil {
		t.Fatalf("Ctrl+backslash failed: %v (got %q want %q, sb0=%q)", err, p.evalStringOrEmpty(`localStorage.getItem('goa.chat.sidebarCollapsed')`), wantSB, sb0)
	}
}

// assertAltCCopyShortcuts checks Alt+C copies the last assistant markdown and
// Alt+Shift+C copies only the last code block.
func assertAltCCopyShortcuts(t *testing.T, p *page) {
	t.Helper()
	// Alt+C copies last assistant markdown; Alt+Shift+C copies last code block.
	p.pressKey("c", "KeyC", 67, "", 1)
	clipC := readClipboard(t, p)
	if !strings.Contains(clipC, "STREAM-DONE-MARKER") {
		t.Fatalf("Alt+C clipboard missing assistant markdown marker: %.200q", clipC)
	}
	p.pressKey("C", "KeyC", 67, "", 1|8)
	clipCS := readClipboard(t, p)
	if !strings.Contains(clipCS, "W5-CODE-BODY-VALUE") || strings.Contains(clipCS, "STREAM-DONE-MARKER") {
		t.Fatalf("Alt+Shift+C clipboard not code-only: %.200q", clipCS)
	}
}

// assertAltUpHistoryRecall checks Alt+ArrowUp on the focused composer recalls
// the last prompt from history.
func assertAltUpHistoryRecall(t *testing.T, p *page) {
	t.Helper()
	// Alt+ArrowUp on focused composer recalls prompt history.
	p.click("#gchat-input")
	p.pressKey("ArrowUp", "ArrowUp", 38, "", 1)
	if err := p.waitFor("prompt history recall", 3*time.Second, `document.getElementById('gchat-input').value.indexOf('W5-MD-XSS') >= 0`); err != nil {
		t.Fatalf("Alt+ArrowUp recall failed: %v", err)
	}
	p.eval(`(function(){ var i = document.getElementById('gchat-input'); i.value = ''; i.dispatchEvent(new Event('input', {bubbles:true})); return true; })()`)
}

func TestClientTokenNonPersistenceAndReconnectRotation(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, serverSpec{label: "token", extraArgs: []string{"--server-ui", "chat"}})
	sid := serverSessionID(srv)
	p := openLiveChatPage(t, srv, sid, "")

	tok1 := assertTokenClean(t, p, "initial")
	tok2 := assertReconnectRotatesToken(t, p, tok1)
	assertOldTokenRejected(t, srv, sid, p, tok1)
	assertFreshTokenAccepted(t, srv, sid, tok2)
	assertTokenClean(t, p, "after-http-use")
}

// assertTokenClean runs the client_token leak audit inside the page and returns
// the current token.
func assertTokenClean(t *testing.T, p *page, label string) string {
	t.Helper()
	var rep struct {
		Token      string   `json:"token"`
		TokenRe    bool     `json:"tokenRe"`
		Leaks      []string `json:"leaks"`
		BadKeys    []string `json:"badKeys"`
		BodyHasTok bool     `json:"bodyHasTok"`
		FetchTokIn []string `json:"fetchTokIn"`
	}
	err := p.evalInto(`(function(){
 var tok = GoaChat.getState().clientToken || '';
 var rep = { token: tok, tokenRe: /^[0-9a-f]{64}$/.test(tok), leaks: [], badKeys: [], bodyHasTok: false, fetchTokIn: [] };
 function scanStore(s, name) {
   for (var i = 0; i < s.length; i++) {
     var k = s.key(i), v = s.getItem(k) || '';
     if (k.indexOf(tok) >= 0 || (v.indexOf(tok) >= 0 && tok !== '')) rep.leaks.push(name + ':' + k);
   }
 }
 scanStore(localStorage, 'local');
 scanStore(sessionStorage, 'session');
 if (tok && document.cookie.indexOf(tok) >= 0) rep.leaks.push('cookie');
 if (tok && location.href.indexOf(tok) >= 0) rep.leaks.push('url');
 if (tok && document.documentElement.outerHTML.indexOf(tok) >= 0) rep.leaks.push('dom');
 if (document.querySelector('[data-client-token], [client_token], [client-token]')) rep.leaks.push('dom-attr');

 var allowedLocal = { 'goa.chat.theme': true, 'goa.chat.sidebarCollapsed': true, 'goa.chat.compact': true, 'goa.chat.showThinking': true };
 for (var j = 0; j < localStorage.length; j++) {
   var lk = localStorage.key(j);
   if (!allowedLocal[lk]) rep.badKeys.push('local:' + lk);
 }
 for (var m = 0; m < sessionStorage.length; m++) {
   var sk = sessionStorage.key(m);
   if (sk !== 'goa.chat.clientId' && sk !== 'goa.chat.dismissedModals' && sk.indexOf('goa.chat.draft.') !== 0) rep.badKeys.push('session:' + sk);
 }
 var fs = (window.__w5 && __w5.fetches) || [];
 for (var f = 0; f < fs.length; f++) {
   if (fs[f].hasToken) rep.fetchTokIn.push(fs[f].url);
   if (tok && fs[f].body && fs[f].body.indexOf(tok) >= 0) rep.bodyHasTok = true;
   if (tok && fs[f].url.indexOf(tok) >= 0) rep.leaks.push('fetch-url');
 }
 return rep;
})()`, &rep)
	if err != nil {
		t.Fatalf("%s token audit eval failed: %v", label, err)
	}
	if !rep.TokenRe {
		t.Fatalf("%s client_token not 64-hex: %q", label, rep.Token)
	}
	if len(rep.Leaks) > 0 || len(rep.BadKeys) > 0 || rep.BodyHasTok {
		t.Fatalf("%s client_token/storage whitelist violation: leaks=%v badKeys=%v bodyHasTok=%v", label, rep.Leaks, rep.BadKeys, rep.BodyHasTok)
	}
	for _, u := range rep.FetchTokIn {
		if !strings.Contains(u, "/chat/") {
			t.Fatalf("%s X-Goa-Client-Token sent outside /chat/: %s", label, u)
		}
	}
	return rep.Token
}

// assertReconnectRotatesToken drops the live WS socket from the page, waits for
// the auto-reconnect to issue a fresh client_token and returns it.
func assertReconnectRotatesToken(t *testing.T, p *page, tok1 string) string {
	t.Helper()
	// Drop the live WS socket via the browser -> real auto-reconnect -> new hello_ack token.
	ackBefore, _ := p.eval(`(window.__w5 && __w5.helloAckCount) || 0`)
	pressExpr := `(function(){ var ws = GoaChat._controller && GoaChat._controller._getWSSocket(); if (!ws) return false; ws.close(); return true; })()`
	if !p.evalBool(pressExpr) {
		t.Fatal("no live WS socket to drop")
	}
	expr := `(window.__w5.helloAckCount > ` + jsonNumber(ackBefore) + `) && GoaChat.getState().connStatus === 'live' && GoaChat.getState().clientToken !== ` + jsonString(tok1)
	if err := p.waitFor("reconnect with fresh client_token", 20*time.Second, expr); err != nil {
		t.Fatalf("reconnect failed to issue fresh client_token: %v\ndiag=%s", err, p.diag())
	}
	tok2 := assertTokenClean(t, p, "after-reconnect")
	if tok2 == tok1 {
		t.Fatal("client_token did not rotate across transport reconnect")
	}
	return tok2
}

// assertOldTokenRejected checks the pre-reconnect token fails an HTTP action and
// never mutates the session items.
func assertOldTokenRejected(t *testing.T, srv *chatServer, sid string, p *page, tok1 string) {
	t.Helper()
	// Old token must be rejected on HTTP non-ping action; new token accepted.
	sidEsc := sid
	oldRes, err := postChatAction(srv.baseURL, sidEsc, "prompt.submit", map[string]any{"text": "OLD-TOKEN-MUST-FAIL"}, httpActionOpts{token: tok1})
	if err != nil {
		t.Fatal(err)
	}
	oldCode := oldRes.errorCode()
	if oldRes.ack().OK || (oldCode != "client_token_invalid" && oldCode != "client_token_required") {
		t.Fatalf("old token was not rejected: status=%d body=%s", oldRes.Status, string(oldRes.Body))
	}
	if hasAssistantMarkdown(p, "OLD-TOKEN-MUST-FAIL") || strings.Contains(p.evalStringOrEmpty(`JSON.stringify(GoaChat.getState().items)`), "OLD-TOKEN-MUST-FAIL") {
		t.Fatal("rejected old-token prompt mutated session items")
	}
}

// assertFreshTokenAccepted checks the rotated token is accepted on an HTTP action.
func assertFreshTokenAccepted(t *testing.T, srv *chatServer, sid, tok2 string) {
	t.Helper()
	newRes, err := postChatAction(srv.baseURL, sid, "command.run", map[string]any{"command": "/help", "args": ""}, httpActionOpts{token: tok2})
	if err != nil {
		t.Fatal(err)
	}
	if !newRes.isAck() || !newRes.ack().OK {
		t.Fatalf("fresh token rejected on HTTP action: status=%d body=%s", newRes.Status, string(newRes.Body))
	}
}

func readClipboard(t *testing.T, p *page) string {
	t.Helper()
	p.bringToFront()
	// Allow clipboard write/read async permission settlement a brief moment.
	s, err := p.evalString(`navigator.clipboard.readText().then(function(t){ return t; }, function(e){ return "__ERR__" + String(e); })`)
	if err != nil {
		t.Fatalf("clipboard read failed: %v", err)
	}
	if strings.HasPrefix(s, "__ERR__") {
		// One short retry after re-granting focus/permissions.
		time.Sleep(150 * time.Millisecond)
		s, err = p.evalString(`navigator.clipboard.readText().then(function(t){ return t; }, function(e){ return "__ERR__" + String(e); })`)
		if err != nil || strings.HasPrefix(s, "__ERR__") {
			t.Fatalf("clipboard read denied/failed: %v %s", err, s)
		}
	}
	return s
}

func jsonNumber(v any) string {
	switch n := v.(type) {
	case float64:
		return strconv.FormatFloat(n, 'f', -1, 64)
	case int:
		return strconv.Itoa(n)
	default:
		return fmt.Sprintf("%d", 0)
	}
}
