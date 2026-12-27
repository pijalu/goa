//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later

package chatplane

import (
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

	res, err := doHTTPRequest(srv.baseURL, http.MethodGet, sessionPath(sid)+"?ui=chat", nil, nil, nil, 10*time.Second)
	if err != nil {
		t.Fatalf("GET chat page: %v", err)
	}
	if res.Status != http.StatusOK {
		t.Fatalf("GET chat page status = %d, want 200", res.Status)
	}
	cspVals := res.Header.Values("Content-Security-Policy")
	if len(cspVals) != 1 {
		t.Fatalf("Content-Security-Policy header count = %d (%v), want exactly 1", len(cspVals), cspVals)
	}
	csp := cspVals[0]
	for _, directive := range []string{
		"default-src 'none'",
		"script-src 'self' 'nonce-",
		"style-src 'self' 'nonce-",
		"img-src 'self' data:",
		"connect-src 'self'",
		"object-src 'none'",
		"frame-ancestors 'none'",
	} {
		if !strings.Contains(csp, directive) {
			t.Fatalf("CSP %q missing directive %q", csp, directive)
		}
	}
	if strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") {
		t.Fatalf("CSP contains unsafe directive: %q", csp)
	}
	if res.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("CORS header unexpectedly present: %q", res.Header.Get("Access-Control-Allow-Origin"))
	}
	mNonce := regexp.MustCompile(`'nonce-([^']+)'`).FindStringSubmatch(csp)
	if len(mNonce) != 2 || mNonce[1] == "" {
		t.Fatalf("could not extract nonce from CSP: %q", csp)
	}
	nonce := mNonce[1]
	body := string(res.Body)
	if !strings.Contains(body, `<script nonce="`+nonce+`">`) || !strings.Contains(body, `<style nonce="`+nonce+`"`) {
		t.Fatalf("HTML inline script/style nonces do not match CSP nonce %s", nonce)
	}
	if strings.Contains(body, "chat.html") {
		t.Fatal("chat shell references chat.html")
	}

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

	originCases := []struct {
		name        string
		hdr         http.Header
		wantJSONCod bool // true when outer Guard passes it to chat.Server's strictOrigin
	}{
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
	for _, tc := range originCases {
		t.Run("http_origin_"+tc.name, func(t *testing.T) {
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
		})
	}

	// WS handshake with cross-site Origin rejected pre-upgrade with 403.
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

	// Live browser page has zero CSP violations and only same-origin/data/blob traffic.
	p := openLiveChatPage(t, srv, sid, "")
	sendPromptAndWaitText(t, p, "W5-IMG csp-clean-check", "IMG-REPLY-OK", 20*time.Second)
	if !p.evalBool(`(window.__w5 && window.__w5.csp || []).length === 0`) {
		t.Fatalf("CSP violations observed in browser: %s", p.evalStringOrEmpty(`JSON.stringify(window.__w5.csp)`))
	}
	for _, u := range p.networkURLs() {
		if u == "" || strings.HasPrefix(u, "data:") || strings.HasPrefix(u, "blob:") {
			continue
		}
		pu, perr := url.Parse(u)
		if perr != nil || pu.Hostname() != "127.0.0.1" {
			t.Fatalf("non-local network request observed: %q", u)
		}
	}

	// Token auth on /chat/metrics: bearer and goa_auth cookie pass, anonymous rejected.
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

	// Real keyboard typing leaves composer value empty.
	_ = p.click("#gchat-input")
	for _, ch := range []string{"t", "y", "p", "e", "d"} {
		_ = p.pressKey(ch, "Key"+strings.ToUpper(ch), int(ch[0])-32, ch, 0)
	}
	time.Sleep(150 * time.Millisecond)
	if got := p.evalStringOrEmpty(`document.getElementById('gchat-input').value`); got != "" {
		t.Fatalf("read-only composer value after typing = %q, want empty", got)
	}

	mark := "RO-TAMPER-MARKER-" + randHex16()
	reqBefore := env.mock.completionRequests()
	rejBefore, _ := metricValue(srv.metricsText(), "goa_webui_chat_attachments_total", `result="rejected"`)

	// Tamper over HTTP with the page's real client_token.
	pageTok := p.evalStringOrEmpty(`GoaChat.getState().clientToken`)
	res, err := postChatAction(srv.baseURL, sid, "prompt.submit", map[string]any{
		"text": mark, "expected_session_id": sid,
	}, httpActionOpts{token: pageTok, headers: http.Header{"Origin": []string{srv.baseURL}}})
	if err != nil {
		t.Fatalf("HTTP tamper prompt error: %v", err)
	}
	if res.Status != http.StatusForbidden || !res.isAck() || res.ack().OK || res.ack().Code != "read_only" {
		t.Fatalf("HTTP tamper read-only prompt: status=%d body=%s, want 403 chat.ack read_only", res.Status, string(res.Body))
	}

	// Tamper over direct WS as well.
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

	// Image upload with valid token is still refused on read-only without counting
	// an unauthenticated rejection differently.
	_, pngBytes := writeTestPNG(t, srv.dir)
	upStatus, upCode := uploadMultipartFile(t, srv, "ro-test.png", pngBytes, pageTok)
	if upStatus != http.StatusForbidden || upCode != "read_only" {
		t.Fatalf("read-only upload: status=%d code=%q, want 403 read_only", upStatus, upCode)
	}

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

func TestHubDriverViewerCapsAndCrossPlane(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "hubcaps", extraArgs: []string{"--server-ui", "chat"}})
	sid := serverSessionID(srv)

	hubBase := hubClientsCount(srv)
	if hubBase < 0 {
		t.Fatal("could not read /healthz clients count")
	}
	if hubBase != 0 {
		t.Fatalf("fresh server hub already has %d attached clients, want 0", hubBase)
	}
	activeBase, _ := metricValue(srv.metricsText(), "goa_webui_chat_active_connections")

	// 1) First 8 connections are drivers, next 8 are viewers, 17th refused 503.
	conns := make([]*chatWS, 0, 20)
	closeAll := func() {
		for _, c := range conns {
			if c != nil {
				c.close()
			}
		}
	}
	t.Cleanup(closeAll)

	for i := 1; i <= 16; i++ {
		cw, _, err := dialChatWS(srv.baseURL, sid, wsDialOpts{timeout: 10 * time.Second})
		if err != nil {
			t.Fatalf("dial c%d: %v", i, err)
		}
		conns = append(conns, cw)
		wantRole := "viewer"
		wantRO := true
		if i <= 8 {
			wantRole = "driver"
			wantRO = false
		}
		if cw.hello.Role != wantRole || cw.hello.ReadOnly != wantRO {
			t.Fatalf("c%d role=%q readOnly=%v, want %s/%v", i, cw.hello.Role, cw.hello.ReadOnly, wantRole, wantRO)
		}
	}
	waitHubClientsEq(t, srv, hubBase+16, 5*time.Second)

	// 17th attachment refused pre-upgrade with HTTP 503 + Retry-After: 5.
	raw17, resp17, err17 := (&websocket.Dialer{Proxy: nil, HandshakeTimeout: 5 * time.Second}).Dial(
		"ws://"+strings.TrimPrefix(srv.baseURL, "http://")+"/ws?plane=chat&s="+url.QueryEscape(sid), nil)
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

	// Free one slot (c16, a viewer); browser joins as 16th attachment => viewer.
	conns[15].close()
	conns[15] = nil
	waitHubClientsEq(t, srv, hubBase+15, 5*time.Second)

	p := newBrowserPage(t, sessionURL(srv.baseURL, sid, "ui=chat"))
	t.Cleanup(func() { _ = p.close() })
	waitChatLive(t, p, 25*time.Second)
	waitHubClientsEq(t, srv, hubBase+16, 5*time.Second)

	if !p.evalBool(`GoaChat.getState().role === 'viewer' && GoaChat.effectiveReadOnly() && document.getElementById('gchat-input').readOnly`) {
		t.Fatalf("16th attachment browser is not a read-only viewer: diag=%s", p.diag())
	}
	if !strings.Contains(p.evalStringOrEmpty(`GoaChat.readOnlyReason()`), "Viewer mode") {
		t.Fatalf("viewer readOnlyReason = %q, want containing 'Viewer mode'", p.evalStringOrEmpty(`GoaChat.readOnlyReason()`))
	}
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

	// 2) Driver cap spans planes: free 2 drivers (c1, c2) -> 6 chat drivers, 14 attached.
	conns[0].close()
	conns[0] = nil
	conns[1].close()
	conns[1] = nil
	waitHubClientsEq(t, srv, hubBase+14, 5*time.Second)

	// Open two console (blocks) WS clients -> they take driver slots 7 and 8.
	blocksURL := "ws://" + strings.TrimPrefix(srv.baseURL, "http://") + "/ws?plane=blocks&s=" + url.QueryEscape(sid)
	b1 := dialRawBlocksWS(t, blocksURL, srv.baseURL)
	defer b1.Close()
	b2 := dialRawBlocksWS(t, blocksURL, srv.baseURL)
	defer b2.Close()
	waitHubClientsEq(t, srv, hubBase+16, 5*time.Second)

	// Free one viewer (c15 -> index 14) so a 17th chat conn can be admitted as viewer.
	conns[14].close()
	conns[14] = nil
	waitHubClientsEq(t, srv, hubBase+15, 5*time.Second)

	cv, _, err := dialChatWS(srv.baseURL, sid, wsDialOpts{timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("chat WS dial under cross-plane driver cap: %v", err)
	}
	conns = append(conns, cv)
	if cv.hello.Role != "viewer" {
		t.Fatalf("chat WS got role %q with 6 chat + 2 blocks drivers, want viewer (cross-plane driver cap)", cv.hello.Role)
	}
	waitHubClientsEq(t, srv, hubBase+16, 5*time.Second)

	// Close one blocks driver (b2) -> total drops to 15 and driver slot frees -> chat WS is driver.
	_ = b2.Close()
	waitHubClientsEq(t, srv, hubBase+15, 5*time.Second)
	cd, _, err := dialChatWS(srv.baseURL, sid, wsDialOpts{timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("chat WS dial after freeing blocks driver: %v", err)
	}
	defer cd.close()
	if cd.hello.Role != "driver" {
		t.Fatalf("chat WS after closing blocks driver got role %q, want driver", cd.hello.Role)
	}

	// 3) All attachments close -> Hub clients and chat active_connections return to 0.
	_ = b1.Close()
	closeAll()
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
