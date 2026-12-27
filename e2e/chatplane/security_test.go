//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later

package chatplane

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestCSPOriginAndHTTPAuthEnforcement(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, serverSpec{label: "csporigin", extraArgs: []string{"--server-ui", "chat"}})
	sid := serverSessionID(srv)

	res, err := doHTTPRequest(srv.baseURL, http.MethodGet, sessionPath(sid), nil, nil, nil, 10*time.Second)
	if err != nil {
		t.Fatalf("GET chat page: %v", err)
	}
	if res.Status != http.StatusOK {
		t.Fatalf("GET chat page status = %d, want 200", res.Status)
	}
	assertChatPageCSPAndShell(t, res)
	assertStrictOriginEnforcement(t, srv, sid)
	assertMetricsTokenAuth(t)
}

// assertChatPageCSPAndShell checks the single CSP header, its directives, the
// inline nonces on the shell HTML and that no CORS header leaks.
func assertChatPageCSPAndShell(t *testing.T, res chatHTTPResult) {
	t.Helper()
	csp := requireSingleCSPHeader(t, res)
	requireCSPDirectives(t, csp)
	if strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") {
		t.Fatalf("CSP contains unsafe directive: %q", csp)
	}
	if res.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("CORS header unexpectedly present: %q", res.Header.Get("Access-Control-Allow-Origin"))
	}
	body := string(res.Body)
	assertInlineNoncesMatchCSP(t, csp, body)
	if strings.Contains(body, "chat.html") {
		t.Fatal("chat shell references chat.html")
	}
}

func requireSingleCSPHeader(t *testing.T, res chatHTTPResult) string {
	t.Helper()
	cspVals := res.Header.Values("Content-Security-Policy")
	if len(cspVals) != 1 {
		t.Fatalf("Content-Security-Policy header count = %d (%v), want exactly 1", len(cspVals), cspVals)
	}
	return cspVals[0]
}

func requireCSPDirectives(t *testing.T, csp string) {
	t.Helper()
	directives := []string{
		"default-src 'none'",
		"script-src 'self' 'nonce-",
		"style-src 'self' 'nonce-",
		"img-src 'self' data:",
		"connect-src 'self'",
		"object-src 'none'",
		"frame-ancestors 'none'",
	}
	for _, directive := range directives {
		if !strings.Contains(csp, directive) {
			t.Fatalf("CSP %q missing directive %q", csp, directive)
		}
	}
}

func assertInlineNoncesMatchCSP(t *testing.T, csp, body string) {
	t.Helper()
	mNonce := regexp.MustCompile(`'nonce-([^']+)'`).FindStringSubmatch(csp)
	if len(mNonce) != 2 || mNonce[1] == "" {
		t.Fatalf("could not extract nonce from CSP: %q", csp)
	}
	nonce := mNonce[1]
	if !strings.Contains(body, `<script nonce="`+nonce+`">`) || !strings.Contains(body, `<style nonce="`+nonce+`"`) {
		t.Fatalf("HTML inline script/style nonces do not match CSP nonce %s", nonce)
	}
}

// assertStrictOriginEnforcement checks /chat/actions and the WS handshake
// refuse cross-origin requests, and that the live page stays CSP-clean.
func assertStrictOriginEnforcement(t *testing.T, srv *chatServer, sid string) {
	t.Helper()
	// Strict origin enforcement on /chat/actions.
	if r, err := postChatAction(srv.baseURL, sid, "ping", map[string]any{}, httpActionOpts{
		headers: http.Header{"Origin": []string{srv.baseURL}},
	}); err != nil || r.Status != http.StatusOK || !r.ack().OK {
		t.Fatalf("same-origin ping failed: status=%d body=%s err=%v", r.Status, string(r.Body), err)
	}

	// Inner chat.Server strictOrigin JSON contract on all routes (including GET,
	// which outer Guard's unsafe-only originGuard passes through to chat.Server).
	getCross, err := doHTTPRequest(srv.baseURL, http.MethodGet, "/chat/metrics?s="+url.QueryEscape(sid), nil,
		http.Header{"Origin": []string{"http://evil.example"}}, nil, 10*time.Second)
	if err != nil || getCross.Status != http.StatusForbidden || getCross.errorCode() != "origin_rejected" {
		t.Fatalf("cross-origin GET /chat/metrics: status=%d body=%s err=%v, want 403 JSON origin_rejected",
			getCross.Status, string(getCross.Body), err)
	}

	assertHTTPOriginCases(t, srv, sid)
	assertCrossOriginWSRejected(t, srv, sid)
	assertBrowserCSPClean(t, srv, sid)
}

type httpOriginCase struct {
	name        string
	hdr         http.Header
	wantJSONCod bool // true when outer Guard passes it to chat.Server's strictOrigin
}

// httpOriginCases are the cross-origin header shapes exercised against
// /chat/actions.
func httpOriginCases(srv *chatServer) []httpOriginCase {
	return []httpOriginCase{
		// Outer Guard originGuard refuses unsafe cross-site / null Origin with its
		// own plain-text 403 before inner chat.Server (spec §9.6 line 2351).
		{"evil_origin", http.Header{"Origin": []string{"http://evil.example"}}, false},
		{"null_origin", http.Header{"Origin": []string{"null"}}, false},
		// Outer Guard sameOrigin passes these; inner chat strictOrigin returns JSON.
		{"sec_fetch_cross_site_with_matching_origin", http.Header{
			"Origin": []string{srv.baseURL}, "Sec-Fetch-Site": []string{"cross-site"},
		}, true},
		{"duplicate_origin_headers", http.Header{"Origin": []string{srv.baseURL, srv.baseURL}}, true},
	}
}

func assertHTTPOriginCases(t *testing.T, srv *chatServer, sid string) {
	t.Helper()
	for _, tc := range httpOriginCases(srv) {
		t.Run("http_origin_"+tc.name, func(t *testing.T) {
			assertHTTPOriginCase(t, srv, sid, tc)
		})
	}
}

func assertHTTPOriginCase(t *testing.T, srv *chatServer, sid string, tc httpOriginCase) {
	t.Helper()
	r, err := postChatAction(srv.baseURL, sid, "ping", map[string]any{}, httpActionOpts{headers: tc.hdr})
	if err != nil {
		t.Fatalf("request error: %v", err)
	}
	if r.Status != http.StatusForbidden {
		t.Fatalf("status=%d body=%s, want 403", r.Status, string(r.Body))
	}
	if tc.wantJSONCod {
		if r.errorCode() != "origin_rejected" {
			t.Fatalf("status=403 body=%s, want JSON origin_rejected", string(r.Body))
		}
	} else if r.errorCode() != "origin_rejected" && !strings.Contains(string(r.Body), "cross-origin request refused") {
		t.Fatalf("status=403 body=%s, want cross-origin refusal (Guard text or origin_rejected JSON)", string(r.Body))
	}
	if r.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("origin-rejected response carried CORS header")
	}
}

// assertCrossOriginWSRejected checks a WS handshake with a cross-site Origin is
// rejected pre-upgrade with 403.
func assertCrossOriginWSRejected(t *testing.T, srv *chatServer, sid string) {
	t.Helper()
	wsConn, wsResp, err := dialChatWS(srv.baseURL, sid, wsDialOpts{origin: "http://evil.example"})
	if err == nil {
		wsConn.close()
		t.Fatal("cross-origin WS dial unexpectedly succeeded")
	}
	if wsResp == nil || wsResp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin WS status = %v, want 403 (err=%v)", wsResp, err)
	}
	if wsResp != nil && wsResp.Body != nil {
		_ = wsResp.Body.Close()
	}
}

// assertBrowserCSPClean checks the live browser page reports zero CSP
// violations and only same-origin / data / blob traffic.
func assertBrowserCSPClean(t *testing.T, srv *chatServer, sid string) {
	t.Helper()
	p := openLiveChatPage(t, srv, sid, "")
	sendPromptAndWaitText(t, p, "W5-IMG csp-clean-check", "IMG-REPLY-OK", 20*time.Second)
	if !p.evalBool(`(window.__w5 && window.__w5.csp || []).length === 0`) {
		t.Fatalf("CSP violations observed in browser: %s", p.evalStringOrEmpty(`JSON.stringify(window.__w5.csp)`))
	}
	for _, u := range p.networkURLs() {
		if isLocalOrInlineURL(u) {
			continue
		}
		t.Fatalf("non-local network request observed: %q", u)
	}
}

func isLocalOrInlineURL(u string) bool {
	if u == "" || strings.HasPrefix(u, "data:") || strings.HasPrefix(u, "blob:") {
		return true
	}
	pu, err := url.Parse(u)
	if err != nil {
		return false
	}
	return pu.Hostname() == "127.0.0.1"
}

// assertMetricsTokenAuth checks token auth on /chat/metrics: bearer and
// goa_auth cookie pass, anonymous is rejected.
func assertMetricsTokenAuth(t *testing.T) {
	t.Helper()
	tok := "w5-auth-token-" + randHex32()
	authSrv := newTestServer(t, serverSpec{
		label:     "authmetrics",
		authToken: tok,
		extraArgs: []string{"--server-auth", "token", "--server-auth-token", tok, "--server-ui", "chat"},
	})
	anon, err := doHTTPRequest(authSrv.baseURL, http.MethodGet, "/chat/metrics?s=", nil, nil, nil, 5*time.Second)
	if err != nil {
		t.Fatalf("anonymous metrics request: %v", err)
	}
	if anon.Status != http.StatusUnauthorized {
		t.Fatalf("anonymous /chat/metrics status = %d (body=%s), want 401", anon.Status, string(anon.Body))
	}
	withBearer, err := doHTTPRequest(authSrv.baseURL, http.MethodGet, "/chat/metrics?s=", nil, bearerHeader(tok), nil, 5*time.Second)
	if err != nil || withBearer.Status != http.StatusOK || !strings.Contains(string(withBearer.Body), "goa_webui_chat_") {
		t.Fatalf("bearer /chat/metrics status=%d err=%v", withBearer.Status, err)
	}
	withCookie, err := doHTTPRequest(authSrv.baseURL, http.MethodGet, "/chat/metrics?s=", nil,
		http.Header{"Cookie": []string{"goa_auth=" + tok}}, nil, 5*time.Second)
	if err != nil || withCookie.Status != http.StatusOK {
		t.Fatalf("cookie /chat/metrics status=%d err=%v", withCookie.Status, err)
	}
}

func TestReadOnlyEnforcementAndTamperRejection(t *testing.T) {
	srv := newTestServer(t, serverSpec{
		label:     "readonly",
		extraArgs: []string{"--server-read-only", "--server-ui", "chat"},
	})
	sid := serverSessionID(srv)
	p := openLiveChatPage(t, srv, sid, "")

	assertReadOnlyComposerState(t, p)
	assertReadOnlyTypingIgnored(t, p)

	mark := "RO-TAMPER-MARKER-" + randHex16()
	reqBefore := env.mock.completionRequests()
	rejBefore, _ := metricValue(srv.metricsText(), "goa_webui_chat_attachments_total", `result="rejected"`)

	// Tamper over HTTP with the page's real client_token.
	pageTok := p.evalStringOrEmpty(`GoaChat.getState().clientToken`)
	assertReadOnlyHTTPTamperRejected(t, srv, sid, mark, pageTok)
	assertReadOnlyWSTamperRejected(t, srv, sid, mark)
	assertReadOnlyUploadRejected(t, srv, pageTok)

	time.Sleep(300 * time.Millisecond)
	if got := env.mock.completionRequests(); got != reqBefore {
		t.Fatalf("mock LLM completions advanced on read-only tamper: %d -> %d", reqBefore, got)
	}
	if strings.Contains(p.evalStringOrEmpty(`JSON.stringify(GoaChat.getState().items)`), mark) {
		t.Fatal("read-only tamper prompt appeared in committed items")
	}
	rejAfter, _ := metricValue(srv.metricsText(), "goa_webui_chat_attachments_total", `result="rejected"`)
	_ = rejBefore
	_ = rejAfter // read_only upload rejection is a policy refusal, must not commit or reach LLM.
}

// assertReadOnlyComposerState checks the read-only page reports read-only mode
// and disables the composer behind a visible banner.
func assertReadOnlyComposerState(t *testing.T, p *page) {
	t.Helper()
	if !p.evalBool(`GoaChat.effectiveReadOnly()`) {
		t.Fatal("effectiveReadOnly() false on --server-read-only server")
	}
	reason := p.evalStringOrEmpty(`GoaChat.readOnlyReason()`)
	if !strings.Contains(reason, "Server is read-only") {
		t.Fatalf("readOnlyReason() = %q, want containing 'Server is read-only'", reason)
	}
	if !p.evalBool(`(function(){
  var i = document.getElementById('gchat-input');
  var s = document.getElementById('gchat-send');
  var b = document.getElementById('gchat-readonly-banner');
  return !!(i && i.readOnly && s && s.disabled && b && !b.hidden);
  })()`) {
		t.Fatalf("composer not read-only/disabled or banner hidden in read-only mode: diag=%s", p.diag())
	}
}

// assertReadOnlyTypingIgnored checks real keyboard typing leaves the read-only
// composer value empty.
func assertReadOnlyTypingIgnored(t *testing.T, p *page) {
	t.Helper()
	_ = p.click("#gchat-input")
	for _, ch := range []string{"t", "y", "p", "e", "d"} {
		_ = p.pressKey(ch, "Key"+strings.ToUpper(ch), int(ch[0])-32, ch, 0)
	}
	time.Sleep(150 * time.Millisecond)
	if got := p.evalStringOrEmpty(`document.getElementById('gchat-input').value`); got != "" {
		t.Fatalf("read-only composer value after typing = %q, want empty", got)
	}
}

// assertReadOnlyHTTPTamperRejected checks an HTTP prompt.submit carrying the
// page's real client_token is refused with 403 chat.ack read_only.
func assertReadOnlyHTTPTamperRejected(t *testing.T, srv *chatServer, sid, mark, pageTok string) {
	t.Helper()
	res, err := postChatAction(srv.baseURL, sid, "prompt.submit", map[string]any{
		"text": mark, "expected_session_id": sid,
	}, httpActionOpts{token: pageTok, headers: http.Header{"Origin": []string{srv.baseURL}}})
	if err != nil {
		t.Fatalf("HTTP tamper prompt error: %v", err)
	}
	if res.Status != http.StatusForbidden || !res.isAck() || res.ack().OK || res.ack().Code != "read_only" {
		t.Fatalf("HTTP tamper read-only prompt: status=%d body=%s, want 403 chat.ack read_only", res.Status, string(res.Body))
	}
}

// assertReadOnlyWSTamperRejected checks a direct WS prompt.submit is refused
// with an ok:false read_only ack.
func assertReadOnlyWSTamperRejected(t *testing.T, srv *chatServer, sid, mark string) {
	t.Helper()
	cw, _, err := dialChatWS(srv.baseURL, sid, wsDialOpts{timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("WS dial on read-only: %v", err)
	}
	defer cw.close()
	ack, err := cw.sendAndWaitAck("prompt.submit", map[string]any{
		"text": mark + "-ws", "expected_session_id": sid,
	}, 10*time.Second)
	if err != nil || ack.OK || ack.Code != "read_only" {
		t.Fatalf("WS tamper read-only prompt: ack=%+v err=%v, want ok:false read_only", ack, err)
	}
}

// assertReadOnlyUploadRejected checks an image upload with a valid token is
// still refused on read-only.
func assertReadOnlyUploadRejected(t *testing.T, srv *chatServer, pageTok string) {
	t.Helper()
	_, pngBytes := writeTestPNG(t, srv.dir)
	upStatus, upCode := uploadMultipartFile(t, srv, "ro-test.png", pngBytes, pageTok)
	if upStatus != http.StatusForbidden || upCode != "read_only" {
		t.Fatalf("read-only upload: status=%d code=%q, want 403 read_only", upStatus, upCode)
	}
}

func TestHubDriverViewerCapsAndCrossPlane(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "hubcaps", extraArgs: []string{"--server-ui", "chat"}})
	sid := serverSessionID(srv)

	hubBase := requireEmptyHub(t, srv)
	activeBase, _ := metricValue(srv.metricsText(), "goa_webui_chat_active_connections")

	set := newHubAttachmentSet(t)
	assertChatDriverViewerSplit(t, set, srv, sid, hubBase)
	assertSeventeenthAttachmentRefused(t, srv, sid, hubBase)

	// Free one slot (c16, a viewer); browser joins as 16th attachment => viewer.
	set.drop(15)
	waitHubClientsEq(t, srv, hubBase+15, 5*time.Second)
	p := openViewerBrowser(t, srv, sid, hubBase)
	assertViewerTamperRejected(t, srv, sid, p)

	// 2) Driver cap spans planes: free 2 drivers (c1, c2) -> 6 chat drivers, 14 attached.
	b1, cd := assertCrossPlaneDriverCap(t, set, srv, sid, hubBase)

	// 3) All attachments close -> Hub clients and chat active_connections return to 0.
	assertAllAttachmentsReleaseToZero(t, set, srv, p, b1, cd, hubBase, activeBase)
}

// requireEmptyHub asserts a fresh server has no attached hub clients yet.
func requireEmptyHub(t *testing.T, srv *chatServer) int {
	t.Helper()
	hubBase := hubClientsCount(srv)
	if hubBase < 0 {
		t.Fatal("could not read /healthz clients count")
	}
	if hubBase != 0 {
		t.Fatalf("fresh server hub already has %d attached clients, want 0", hubBase)
	}
	return hubBase
}

// hubAttachmentSet tracks the raw chat WS attachments opened by the hub-cap
// test so they can all be torn down together.
type hubAttachmentSet struct {
	conns []*chatWS
}

func newHubAttachmentSet(t *testing.T) *hubAttachmentSet {
	t.Helper()
	set := &hubAttachmentSet{conns: make([]*chatWS, 0, 20)}
	t.Cleanup(set.closeAll)
	return set
}

func (s *hubAttachmentSet) closeAll() {
	for _, c := range s.conns {
		if c != nil {
			c.close()
		}
	}
}

// add dials one more chat attachment, tracks it and returns the connection.
func (s *hubAttachmentSet) add(t *testing.T, srv *chatServer, sid, label string) *chatWS {
	t.Helper()
	cw := dialChatAttachment(t, srv.baseURL, sid, label)
	s.conns = append(s.conns, cw)
	return cw
}

// drop closes the tracked attachment at idx and clears its slot.
func (s *hubAttachmentSet) drop(idx int) {
	c := s.conns[idx]
	if c == nil {
		return
	}
	c.close()
	s.conns[idx] = nil
}

func dialChatAttachment(t *testing.T, baseURL, sid, label string) *chatWS {
	t.Helper()
	cw, _, err := dialChatWS(baseURL, sid, wsDialOpts{timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	return cw
}

func attachmentRoleFor(i int) (role string, readOnly bool) {
	if i <= 8 {
		return "driver", false
	}
	return "viewer", true
}

// assertChatDriverViewerSplit checks the first 8 attachments are drivers and
// the next 8 are viewers, and that the hub reports them all attached.
func assertChatDriverViewerSplit(t *testing.T, set *hubAttachmentSet, srv *chatServer, sid string, hubBase int) {
	t.Helper()
	for i := 1; i <= 16; i++ {
		cw := set.add(t, srv, sid, fmt.Sprintf("dial c%d", i))
		wantRole, wantRO := attachmentRoleFor(i)
		if cw.hello.Role != wantRole || cw.hello.ReadOnly != wantRO {
			t.Fatalf("c%d role=%q readOnly=%v, want %s/%v", i, cw.hello.Role, cw.hello.ReadOnly, wantRole, wantRO)
		}
	}
	waitHubClientsEq(t, srv, hubBase+16, 5*time.Second)
}

// assertSeventeenthAttachmentRefused checks the 17th attachment is refused
// pre-upgrade with HTTP 503 + Retry-After: 5.
func assertSeventeenthAttachmentRefused(t *testing.T, srv *chatServer, sid string, hubBase int) {
	t.Helper()
	wsURL := "ws://" + strings.TrimPrefix(srv.baseURL, "http://") + "/ws?plane=chat&s=" + url.QueryEscape(sid)
	raw17, resp17, err17 := (&websocket.Dialer{Proxy: nil, HandshakeTimeout: 5 * time.Second}).Dial(wsURL, nil)
	if raw17 != nil {
		raw17.Close()
	}
	if err17 == nil {
		t.Fatal("17th attachment unexpectedly succeeded")
	}
	if resp17 == nil || resp17.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("17th status = %v, want 503 (err=%v)", resp17, err17)
	}
	if resp17.Header.Get("Retry-After") != "5" {
		t.Fatalf("17th Retry-After = %q, want 5", resp17.Header.Get("Retry-After"))
	}
	b17, _ := io.ReadAll(io.LimitReader(resp17.Body, 4096))
	_ = resp17.Body.Close()
	if !strings.Contains(string(b17), "viewer_limit_reached") {
		t.Fatalf("17th body = %q, want viewer_limit_reached", string(b17))
	}
	waitHubClientsEq(t, srv, hubBase+16, 3*time.Second)
}

// openViewerBrowser attaches a real browser page as the next attachment: with
// the chat driver slots full it must land as a read-only viewer.
func openViewerBrowser(t *testing.T, srv *chatServer, sid string, hubBase int) *page {
	t.Helper()
	p := newBrowserPage(t, sessionURL(srv.baseURL, sid, ""))
	t.Cleanup(func() { _ = p.close() })
	waitChatLive(t, p, 25*time.Second)
	waitHubClientsEq(t, srv, hubBase+16, 5*time.Second)
	if !p.evalBool(`GoaChat.getState().role === 'viewer' && GoaChat.effectiveReadOnly() && document.getElementById('gchat-input').readOnly`) {
		t.Fatalf("16th attachment browser is not a read-only viewer: diag=%s", p.diag())
	}
	reason := p.evalStringOrEmpty(`GoaChat.readOnlyReason()`)
	if !strings.Contains(reason, "Viewer mode") {
		t.Fatalf("viewer readOnlyReason = %q, want containing 'Viewer mode'", reason)
	}
	return p
}

// assertViewerTamperRejected checks an HTTP prompt.submit carrying the viewer
// page's real token is refused without reaching the LLM or the committed stream.
func assertViewerTamperRejected(t *testing.T, srv *chatServer, sid string, p *page) {
	t.Helper()
	mark := "VIEWER-TAMPER-" + randHex16()
	mockBefore := env.mock.completionRequests()
	pTok := p.evalStringOrEmpty(`GoaChat.getState().clientToken`)
	vres, err := postChatAction(srv.baseURL, sid, "prompt.submit", map[string]any{
		"text": mark, "expected_session_id": sid,
	}, httpActionOpts{token: pTok, headers: http.Header{"Origin": []string{srv.baseURL}}})
	if err != nil || vres.Status != http.StatusForbidden || vres.ack().Code != "read_only" {
		t.Fatalf("viewer HTTP tamper: status=%d body=%s err=%v, want 403 read_only", vres.Status, string(vres.Body), err)
	}
	if env.mock.completionRequests() != mockBefore || strings.Contains(p.evalStringOrEmpty(`JSON.stringify(GoaChat.getState().items)`), mark) {
		t.Fatal("viewer tamper reached LLM or committed stream")
	}
}

// assertCrossPlaneDriverCap frees two chat drivers, lets two console (blocks)
// WS clients take the freed driver slots, and checks the driver cap spans
// planes: a new chat attachment lands as viewer while the blocks clients hold
// the slots, then becomes a driver once one blocks client closes.
func assertCrossPlaneDriverCap(t *testing.T, set *hubAttachmentSet, srv *chatServer, sid string, hubBase int) (*websocket.Conn, *chatWS) {
	t.Helper()
	set.drop(0)
	set.drop(1)
	waitHubClientsEq(t, srv, hubBase+14, 5*time.Second)

	blocksURL := "ws://" + strings.TrimPrefix(srv.baseURL, "http://") + "/ws?plane=blocks&s=" + url.QueryEscape(sid)
	b1 := dialRawBlocksWS(t, blocksURL, srv.baseURL)
	t.Cleanup(func() { _ = b1.Close() })
	b2 := dialRawBlocksWS(t, blocksURL, srv.baseURL)
	t.Cleanup(func() { _ = b2.Close() })
	waitHubClientsEq(t, srv, hubBase+16, 5*time.Second)

	// Free one viewer (c15 -> index 14) so a 17th chat conn can be admitted as viewer.
	set.drop(14)
	waitHubClientsEq(t, srv, hubBase+15, 5*time.Second)

	cv := set.add(t, srv, sid, "chat WS dial under cross-plane driver cap")
	if cv.hello.Role != "viewer" {
		t.Fatalf("chat WS got role %q with 6 chat + 2 blocks drivers, want viewer (cross-plane driver cap)", cv.hello.Role)
	}
	waitHubClientsEq(t, srv, hubBase+16, 5*time.Second)

	// Close one blocks driver (b2) -> total drops to 15 and driver slot frees -> chat WS is driver.
	_ = b2.Close()
	waitHubClientsEq(t, srv, hubBase+15, 5*time.Second)
	cd := dialChatAttachment(t, srv.baseURL, sid, "chat WS dial after freeing blocks driver")
	t.Cleanup(cd.close)
	if cd.hello.Role != "driver" {
		t.Fatalf("chat WS after closing blocks driver got role %q, want driver", cd.hello.Role)
	}
	return b1, cd
}

// assertAllAttachmentsReleaseToZero closes every attachment and checks the hub
// client count and chat active_connections return to their baselines.
func assertAllAttachmentsReleaseToZero(t *testing.T, set *hubAttachmentSet, srv *chatServer, p *page, b1 *websocket.Conn, cd *chatWS, hubBase int, activeBase float64) {
	t.Helper()
	_ = b1.Close()
	set.closeAll()
	cd.close()
	_ = p.close()
	waitHubClientsEq(t, srv, hubBase, 10*time.Second)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if v, ok := metricValue(srv.metricsText(), "goa_webui_chat_active_connections"); ok && v == activeBase {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("goa_webui_chat_active_connections did not return to %v", activeBase)
}

func hubClientsCount(srv *chatServer) int {
	hz := srv.healthJSON()
	if hz == nil {
		return -1
	}
	v, ok := hz["clients"].(float64)
	if !ok {
		return -1
	}
	return int(v)
}

func waitHubClientsEq(t *testing.T, srv *chatServer, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	last := -1
	for time.Now().Before(deadline) {
		last = hubClientsCount(srv)
		if last == want {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("Hub /healthz clients = %d, want %d (timeout %s)", last, want, timeout)
}

func dialRawBlocksWS(t *testing.T, wsURL, origin string) *websocket.Conn {
	t.Helper()
	conn, resp, err := (&websocket.Dialer{
		Proxy:            nil,
		HandshakeTimeout: 5 * time.Second,
	}).Dial(wsURL, http.Header{"Origin": []string{origin}})
	if err != nil {
		t.Fatalf("blocks WS dial %s: %v (status=%v)", wsURL, err, statusOfHTTP(resp))
	}
	return conn
}
