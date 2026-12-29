// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package supervisor

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pijalu/goa/internal/webui"
)

const (
	testSupToken   = "supervisor-test-token-0123456789"
	testChildToken = "child-test-token-9876543210"
)

// proxyTestChild adapts a local HTTP proxy handler into supervisor Child.
type proxyTestChild struct {
	session  string
	path     string
	proxy    http.Handler
	lastUsed func()
}

func (c *proxyTestChild) Session() string { return c.session }
func (c *proxyTestChild) Serves(id string) bool {
	return id == c.session
}
func (c *proxyTestChild) Clients() int { return 0 }
func (c *proxyTestChild) Path() string { return c.path }
func (c *proxyTestChild) LastUse() time.Time {
	return time.Now()
}
func (c *proxyTestChild) Refresh(ctx context.Context) bool { return true }
func (c *proxyTestChild) Stop() error                      { return nil }
func (c *proxyTestChild) Proxy() http.Handler {
	if c.lastUsed != nil {
		c.lastUsed()
	}
	return c.proxy
}

// startUnixHTTPServer serves h on a Unix socket in a short os.MkdirTemp
// directory (avoids macOS sun_path limits) and cleans up everything on test end.
func startUnixHTTPServer(t *testing.T, h http.Handler) (string, func()) {
	t.Helper()
	dir, err := os.MkdirTemp("", "gsock-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	sock := filepath.Join(dir, "c.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		_ = os.RemoveAll(dir)
		t.Fatalf("listen unix %s: %v", sock, err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	closeOnce := sync.Once{}
	closeFn := func() {
		closeOnce.Do(func() {
			_ = srv.Close()
			_ = ln.Close()
			_ = os.RemoveAll(dir)
		})
	}
	t.Cleanup(closeFn)
	return sock, closeFn
}

// startChildWebUI starts a real webui.Server (full Guard, WS, SSE, auth, assets)
// on a Unix socket and returns its socket path and idempotent close func.
func startChildWebUI(t *testing.T, sessionID, token string) (string, func()) {
	t.Helper()
	srv := webui.NewServer(webui.NewVirtualTerminal(80, 24), 80, 24, webui.ServerOptions{
		Addr:      webui.UnixSocketPrefix + "/placeholder.sock",
		SessionID: func() string { return sessionID },
		Auth:      webui.AuthConfig{Mode: webui.AuthToken, Token: token},
		Plane:     webui.PlaneBlocks,
		Logger:    log.New(io.Discard, "", 0),
	})
	sock, closeHTTPSrv := startUnixHTTPServer(t, srv.Handler())
	closeOnce := sync.Once{}
	fullClose := func() {
		closeOnce.Do(func() {
			_ = srv.Close()
			closeHTTPSrv()
		})
	}
	t.Cleanup(fullClose)
	return sock, fullClose
}

func newTokenSupervisor(t *testing.T) *Supervisor {
	t.Helper()
	sup, err := New(Options{
		Root:        t.TempDir(),
		Addr:        "127.0.0.1:0",
		Auth:        webui.AuthConfig{Mode: webui.AuthToken, Token: testSupToken},
		IdleTimeout: -1,
		Log:         log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatalf("supervisor.New: %v", err)
	}
	t.Cleanup(func() {
		_ = sup.Close()
		_ = os.RemoveAll(sup.sockDir)
	})
	return sup
}

func attachChildToSupervisor(sup *Supervisor, sid, sock, token, projDir string) *proxyTestChild {
	c := &proxyTestChild{
		session: sid,
		path:    projDir,
		proxy:   newChildProxy(sock, token),
	}
	sup.mu.Lock()
	sup.children[keyOf(projDir)] = c
	sup.mu.Unlock()
	return c
}

// (1) CSP count == 1 on proxied HTML and its nonce matches the page's nonce.
func TestProxyChatSingleCSPHeaderAndMatchingNonce(t *testing.T) {
	const sid = "sess-csp"
	sock, closeChild := startChildWebUI(t, sid, testChildToken)
	defer closeChild()

	sup := newTokenSupervisor(t)
	attachChildToSupervisor(sup, sid, sock, testChildToken, "/proj/csp")

	req := httptest.NewRequest(http.MethodGet, "/s/"+sid, nil)
	req.Header.Set("Authorization", "Bearer "+testSupToken)
	rec := httptest.NewRecorder()
	sup.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /s/%s status = %d body=%s, want 200", sid, rec.Code, rec.Body.String())
	}
	cspVals := rec.Header().Values("Content-Security-Policy")
	if len(cspVals) != 1 {
		t.Fatalf("Content-Security-Policy header count = %d (%v), want exactly 1", len(cspVals), cspVals)
	}
	re := regexp.MustCompile(`'nonce-([^']+)'`)
	m := re.FindStringSubmatch(cspVals[0])
	if len(m) < 2 {
		t.Fatalf("CSP has no nonce: %q", cspVals[0])
	}
	nonce := m[1]
	if !strings.Contains(rec.Body.String(), nonce) {
		t.Fatalf("HTML body does not contain CSP nonce %q", nonce)
	}
	if strings.Count(rec.Body.String(), nonce) < 2 {
		t.Fatalf("expected nonce on both inline script/style blocks; occurrences=%d", strings.Count(rec.Body.String(), nonce))
	}
}

// (2) /assets/{name} served on supervisor without session ID.
func TestProxyChatSharedAssetsWithoutSessionID(t *testing.T) {
	sup := newTokenSupervisor(t)
	h := sup.Handler()

	for _, name := range []string{"app.js", "app.css"} {
		req := httptest.NewRequest(http.MethodGet, "/assets/"+name, nil)
		req.Header.Set("Authorization", "Bearer "+testSupToken)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /assets/%s (no session id) = %d, want 200", name, rec.Code)
		}
		want, _, _ := webui.NewHTMLPage().Asset(name)
		if rec.Body.String() != string(want) {
			t.Fatalf("/assets/%s body differs from embedded asset", name)
		}
		if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "immutable") {
			t.Fatalf("/assets/%s Cache-Control = %q, want immutable", name, got)
		}
	}

	// With no-auth supervisor, /assets/app.css works with zero auth and zero session id.
	noAuthSup, err := New(Options{Root: t.TempDir(), IdleTimeout: -1, Log: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = noAuthSup.Close()
		_ = os.RemoveAll(noAuthSup.sockDir)
	})
	rec := httptest.NewRecorder()
	noAuthSup.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/app.css", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("no-auth /assets/app.css = %d, want 200", rec.Code)
	}

	// HTML templates are never exposed as shared assets.
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/assets/index.html", nil)
	req.Header.Set("Authorization", "Bearer "+testSupToken)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("/assets/index.html = %d, want 404", rec.Code)
	}
}

// (3, 5, 6) Browser-like Origin POST non-403, login GET/POST flow, evil Origin 403.
func TestProxyChatOriginLoginAndCrossOriginGuards(t *testing.T) {
	const sid = "sess-origin"
	sock, closeChild := startChildWebUI(t, sid, testChildToken)
	defer closeChild()

	sup := newTokenSupervisor(t)
	attachChildToSupervisor(sup, sid, sock, testChildToken, "/proj/origin")
	ts := httptest.NewServer(sup.Handler())
	t.Cleanup(ts.Close)

	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	assertLoginFormServed(t, ts)
	authCookie := loginPostAndCookie(t, ts, sid, noRedirect)
	assertSameOriginPostAllowed(t, ts, sid, authCookie)
	assertCrossOriginPostRefused(t, ts, sid, authCookie)
}

func assertLoginFormServed(t *testing.T, ts *httptest.Server) {
	t.Helper()
	// (5a) GET /login unauthenticated returns 200 login form.
	resp, err := ts.Client().Get(ts.URL + "/login")
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(bodyBytes), `name="token"`) {
		t.Fatalf("GET /login = %d, want 200 login form (body=%s)", resp.StatusCode, string(bodyBytes))
	}
}

func loginPostAndCookie(t *testing.T, ts *httptest.Server, sid string, noRedirect *http.Client) *http.Cookie {
	t.Helper()
	// (5b) POST /login with supervisor token returns 303 and sets goa_auth cookie.
	form := url.Values{"token": {testSupToken}, "next": {"/s/" + sid}}
	loginReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/login", strings.NewReader(form.Encode()))
	loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginReq.Header.Set("Origin", ts.URL) // browser form Origin matches supervisor
	loginResp, err := noRedirect.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, loginResp.Body)
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /login = %d, want 303 See Other", loginResp.StatusCode)
	}
	if loc := loginResp.Header.Get("Location"); loc != "/s/"+sid {
		t.Fatalf("POST /login Location = %q, want /s/%s", loc, sid)
	}
	var authCookie *http.Cookie
	for _, c := range loginResp.Cookies() {
		if c.Name == webui.AuthCookieName {
			authCookie = c
		}
	}
	if authCookie == nil || authCookie.Value != testSupToken || !authCookie.HttpOnly {
		t.Fatalf("goa_auth cookie = %+v, want value %q HttpOnly", authCookie, testSupToken)
	}
	return authCookie
}

func postChatInput(t *testing.T, ts *httptest.Server, sid string, authCookie *http.Cookie, origin string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/input?s="+sid, strings.NewReader(`{"data":"abc"}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(authCookie)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	r, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	return r.StatusCode, string(b)
}

func assertSameOriginPostAllowed(t *testing.T, ts *httptest.Server, sid string, authCookie *http.Cookie) {
	t.Helper()
	// (3) Browser-like POST with Origin matching supervisor host and goa_auth cookie:
	// must reach child and succeed (non-403), proving X-Forwarded-Host + ChildProxyHost sameOrigin.
	code, body := postChatInput(t, ts, sid, authCookie, ts.URL)
	if code != http.StatusOK {
		t.Fatalf("browser-like same-origin POST /input = %d body=%s, want 200", code, body)
	}
}

func assertCrossOriginPostRefused(t *testing.T, ts *httptest.Server, sid string, authCookie *http.Cookie) {
	t.Helper()
	// (6) Evil cross-origin POST is refused with 403 by supervisor originGuard.
	code, _ := postChatInput(t, ts, sid, authCookie, "http://evil.example")
	if code != http.StatusForbidden {
		t.Fatalf("evil cross-origin POST /input = %d, want 403", code)
	}
	code, _ = postChatInput(t, ts, sid, authCookie, "http://evil.example:80")
	if code != http.StatusForbidden {
		t.Fatalf("evil host:port POST /input = %d, want 403", code)
	}

	// Also evil Origin POST directly to /connect is 403 even with auth cookie.
	connReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/connect", strings.NewReader(`{"path":"/tmp"}`))
	connReq.Header.Set("Content-Type", "application/json")
	connReq.Header.Set("Origin", "http://evil.example")
	connReq.AddCookie(authCookie)
	connResp, err := ts.Client().Do(connReq)
	if err != nil {
		t.Fatal(err)
	}
	connResp.Body.Close()
	if connResp.StatusCode != http.StatusForbidden {
		t.Fatalf("evil Origin POST /connect = %d, want 403", connResp.StatusCode)
	}
}

// proxiedChildReq is what the child saw on the proxied request.
type proxiedChildReq struct {
	auth    string
	host    string
	xfh     string
	xfProto string
	upgrade string
	conn    string
}

// (4) Connection: Authorization hop-by-hop client header still results in child
// Bearer token, Upgrade/Connection preserved, X-Forwarded-Host set, fallback CSP.
func TestChildProxyAuthOverwriteAndUpgradePreservation(t *testing.T) {
	seenCh := make(chan proxiedChildReq, 4)
	sock, closeChild := startUnixHTTPServer(t, capturingChildHandler(seenCh))
	defer closeChild()

	proxy := newChildProxy(sock, testChildToken)
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, smugglingProxyRequest())

	assertCapturedChildReq(t, seenCh)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxy response status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Values("Content-Security-Policy"); len(got) != 1 || got[0] != proxyFallbackCSP {
		t.Fatalf("fallback CSP = %v, want single %q", got, proxyFallbackCSP)
	}
}

func capturingChildHandler(seenCh chan<- proxiedChildReq) http.Handler {
	childMux := http.NewServeMux()
	childMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		seenCh <- proxiedChildReq{
			auth:    r.Header.Get("Authorization"),
			host:    r.Host,
			xfh:     r.Header.Get("X-Forwarded-Host"),
			xfProto: r.Header.Get("X-Forwarded-Proto"),
			upgrade: r.Header.Get("Upgrade"),
			conn:    r.Header.Get("Connection"),
		}
		// Deliberately set NO CSP so ModifyResponse's fallback path runs.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	return childMux
}

func smugglingProxyRequest() *http.Request {
	req := httptest.NewRequest(http.MethodGet, "http://sup.example:8080/s/sid/page", nil)
	req.Host = "sup.example:8080"
	// Client tries to smuggle its supervisor Authorization as hop-by-hop.
	req.Header.Set("Connection", "Authorization, keep-alive")
	req.Header.Set("Authorization", "Bearer "+testSupToken)
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("X-Forwarded-Host", "spoofed.example")
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	return req
}

func assertCapturedChildReq(t *testing.T, seenCh <-chan proxiedChildReq) {
	t.Helper()
	select {
	case got := <-seenCh:
		assertChildReqFields(t, got)
	case <-time.After(3 * time.Second):
		t.Fatal("child never received proxied request")
	}
}

func assertChildReqFields(t *testing.T, got proxiedChildReq) {
	t.Helper()
	if got.auth != "Bearer "+testChildToken {
		t.Fatalf("child Authorization = %q, want Bearer child token (not client token)", got.auth)
	}
	if got.host != webui.ChildProxyHost {
		t.Fatalf("child Host = %q, want %q", got.host, webui.ChildProxyHost)
	}
	if got.xfh != "sup.example:8080" {
		t.Fatalf("child X-Forwarded-Host = %q, want sup.example:8080", got.xfh)
	}
	if got.xfProto != "http" {
		t.Fatalf("child X-Forwarded-Proto = %q, want http", got.xfProto)
	}
	if got.upgrade != "websocket" {
		t.Fatalf("child Upgrade header = %q, want websocket", got.upgrade)
	}
	if !strings.Contains(strings.ToLower(got.conn), "upgrade") {
		t.Fatalf("child Connection header = %q, want to contain upgrade", got.conn)
	}
}

// (7) WS upgrade through supervisor works (and cross-origin WS refused).
func TestProxyChatWebSocketUpgradeThroughSupervisor(t *testing.T) {
	const sid = "sess-ws"
	sock, closeChild := startChildWebUI(t, sid, testChildToken)
	defer closeChild()

	sup := newTokenSupervisor(t)
	attachChildToSupervisor(sup, sid, sock, testChildToken, "/proj/ws")
	ts := httptest.NewServer(sup.Handler())
	t.Cleanup(ts.Close)

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?s=" + sid
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+testSupToken)
	hdr.Set("Origin", ts.URL)

	dialer := &websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, resp, err := dialer.Dial(wsURL, hdr)
	if err != nil {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("WS dial through supervisor failed: err=%v status=%d", err, code)
	}
	defer conn.Close()

	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	mt, msg, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("WS read first frame through supervisor failed: %v", err)
	}
	if len(msg) == 0 {
		t.Fatalf("WS first frame empty (type=%d)", mt)
	}
	conn.Close()

	// Cross-origin WS upgrade is refused (403).
	badHdr := http.Header{}
	badHdr.Set("Authorization", "Bearer "+testSupToken)
	badHdr.Set("Origin", "http://evil.example")
	badConn, badResp, err := dialer.Dial(wsURL, badHdr)
	if badConn != nil {
		badConn.Close()
	}
	if err == nil {
		t.Fatal("cross-origin WS dial succeeded, want rejection")
	}
	if badResp == nil || badResp.StatusCode != http.StatusForbidden {
		code := 0
		if badResp != nil {
			code = badResp.StatusCode
		}
		t.Fatalf("cross-origin WS rejection status = %d, want 403 (err=%v)", code, err)
	}
}

// (8) SSE streaming flush: first chunk reaches client while child handler still
// holds the stream open, and child CSP is preserved (single header).
func TestProxyChatSSEStreamingFlushAndCSP(t *testing.T) {
	childCSP := "default-src 'none'; script-src 'nonce-childnonce123'; frame-ancestors 'none'"
	secondGate := make(chan struct{})
	var gateOnce sync.Once
	openGate := func() { gateOnce.Do(func() { close(secondGate) }) }
	defer openGate() // safety net: never leave handler blocked on failure

	childHandler := sseChildHandler(t, childCSP, secondGate)

	sock, closeChild := startUnixHTTPServer(t, childHandler)
	defer closeChild()

	sup := newTokenSupervisor(t)
	c := attachChildToSupervisor(sup, "sess-sse", sock, testChildToken, "/proj/sse")
	_ = c
	ts := httptest.NewServer(sup.Handler())
	t.Cleanup(ts.Close)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resp := openSSEStream(t, ts, ctx)
	defer resp.Body.Close()
	assertSSEStreamHeaders(t, resp, childCSP)

	br := bufio.NewReader(resp.Body)
	assertFirstSSEChunkFlushed(t, br)

	// Release second chunk and read it cleanly before closing.
	openGate()
	assertSecondSSEChunk(t, resp)
}

func sseChildHandler(t *testing.T, childCSP string, secondGate chan struct{}) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", childCSP)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		fl, ok := w.(http.Flusher)
		if !ok {
			t.Error("child ResponseWriter not a Flusher")
			return
		}
		_, _ = fmt.Fprint(w, "data: first-chunk\n\n")
		fl.Flush()
		select {
		case <-secondGate:
		case <-r.Context().Done():
			return
		}
		_, _ = fmt.Fprint(w, "data: second-chunk\n\n")
		fl.Flush()
	})
}

func openSSEStream(t *testing.T, ts *httptest.Server, ctx context.Context) *http.Response {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/events?s=sess-sse", nil)
	req.Header.Set("Authorization", "Bearer "+testSupToken)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func assertSSEStreamHeaders(t *testing.T, resp *http.Response, childCSP string) {
	t.Helper()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("SSE Content-Type = %q", ct)
	}
	if csp := resp.Header.Values("Content-Security-Policy"); !reflect.DeepEqual(csp, []string{childCSP}) {
		t.Fatalf("SSE CSP = %v, want exactly [%s]", csp, childCSP)
	}
}

func assertFirstSSEChunkFlushed(t *testing.T, br *bufio.Reader) {
	t.Helper()
	firstLineCh := make(chan string, 1)
	readErrCh := make(chan error, 1)
	go func() {
		line, err := br.ReadString('\n')
		if err != nil {
			readErrCh <- err
			return
		}
		firstLineCh <- line
	}()

	select {
	case line := <-firstLineCh:
		if strings.TrimSpace(line) != "data: first-chunk" {
			t.Fatalf("first SSE line = %q, want data: first-chunk", line)
		}
	case err := <-readErrCh:
		t.Fatalf("SSE read failed before second chunk: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("SSE first chunk was not flushed to client while stream is open (proxy buffered it)")
	}
}

func assertSecondSSEChunk(t *testing.T, resp *http.Response) {
	t.Helper()
	restCh := make(chan string, 1)
	go func() {
		var sb strings.Builder
		buf := make([]byte, 256)
		for {
			n, err := resp.Body.Read(buf)
			sb.Write(buf[:n])
			if err != nil {
				break
			}
			if strings.Contains(sb.String(), "second-chunk") {
				break
			}
		}
		restCh <- sb.String()
	}()
	select {
	case rest := <-restCh:
		if !strings.Contains(rest, "second-chunk") {
			t.Fatalf("SSE second chunk missing: %q", rest)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out reading SSE second chunk")
	}
}

// (9) /healthz on supervisor and proxied child both work.
func TestProxyChatHealthz(t *testing.T) {
	const sid = "sess-health"
	sock, closeChild := startChildWebUI(t, sid, testChildToken)
	defer closeChild()

	sup := newTokenSupervisor(t)
	attachChildToSupervisor(sup, sid, sock, testChildToken, "/proj/health")
	h := sup.Handler()

	// Supervisor's own /healthz.
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set("Authorization", "Bearer "+testSupToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("supervisor /healthz = %d, want 200", rec.Code)
	}
	var supHealth map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &supHealth); err != nil {
		t.Fatalf("supervisor /healthz JSON invalid: %v", err)
	}
	if supHealth["ok"] != true {
		t.Fatalf("supervisor /healthz ok = %v, want true", supHealth["ok"])
	}

	if supHealth["session"] != "" {
		t.Fatalf("supervisor /healthz session = %v, want empty supervisor session", supHealth["session"])
	}

	// Session-scoped child route (/s/<id>/text) proxies to the child's own endpoint.
	req = httptest.NewRequest(http.MethodGet, "/s/"+sid+"/text", nil)
	req.Header.Set("Authorization", "Bearer "+testSupToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxied /s/%s/text = %d, want 200", sid, rec.Code)
	}
}

// Ensure processSpawner receives Options.ServerArgs in extra flags.
func TestProcessSpawnerCarriesServerArgs(t *testing.T) {
	sup, err := New(Options{
		Root:        t.TempDir(),
		IdleTimeout: -1,
		ServerArgs:  []string{"--server-ui", "chat", "--server-read-only"},
		Log:         log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = sup.Close()
		_ = os.RemoveAll(sup.sockDir)
	})
	ps, ok := sup.processSpawner().(*processSpawner)
	if !ok {
		t.Fatal("processSpawner() did not return *processSpawner")
	}
	if !reflect.DeepEqual(ps.extra, []string{"--server-ui", "chat", "--server-read-only"}) {
		t.Fatalf("processSpawner.extra = %v, want ServerArgs forwarded", ps.extra)
	}
}
