package chat

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type originCase struct {
	name      string
	method    string
	host      string
	tls       bool
	origin    string
	extraOrig []string
	secFetch  string
	headers   map[string]string
	want      bool
}

func originCases() []originCase {
	return []originCase{
		{name: "empty origin allowed", method: "GET", host: "example.com", want: true},
		{name: "sec-fetch cross-site empty origin rejected", method: "GET", host: "example.com", secFetch: "cross-site", want: false},
		{name: "sec-fetch cross-site mixed case valid origin rejected", method: "POST", host: "example.com", origin: "http://example.com", secFetch: "Cross-Site", want: false},
		{name: "sec-fetch same-origin valid origin", method: "POST", host: "example.com", origin: "http://example.com", secFetch: "same-origin", want: true},
		{name: "sec-fetch same-site same origin allowed", method: "POST", host: "example.com", origin: "http://example.com", secFetch: "same-site", want: true},
		{name: "sec-fetch none allowed", method: "GET", host: "example.com", secFetch: "none", want: true},
		{name: "origin null", method: "GET", host: "example.com", origin: "null", want: false},
		{name: "origin NULL case", method: "GET", host: "example.com", origin: "NULL", want: false},
		{name: "origin comma list", method: "GET", host: "example.com", origin: "http://example.com, http://evil.com", want: false},
		{name: "multiple origin headers", method: "GET", host: "example.com", origin: "http://example.com", extraOrig: []string{"http://evil.com"}, want: false},
		{name: "leading whitespace origin", method: "GET", host: "example.com", origin: " http://example.com", want: false},
		{name: "trailing whitespace origin", method: "GET", host: "example.com", origin: "http://example.com ", want: false},
		{name: "ftp scheme", method: "GET", host: "example.com", origin: "ftp://example.com", want: false},
		{name: "userinfo origin", method: "GET", host: "example.com", origin: "http://u:p@example.com", want: false},
		{name: "query origin", method: "GET", host: "example.com", origin: "http://example.com?x=1", want: false},
		{name: "fragment origin", method: "GET", host: "example.com", origin: "http://example.com#f", want: false},
		{name: "path origin", method: "GET", host: "example.com", origin: "http://example.com/chat", want: false},
		{name: "slash path origin allowed", method: "GET", host: "example.com", origin: "http://example.com/", want: true},
		{name: "opaque origin", method: "GET", host: "example.com", origin: "http:example.com", want: false},
		{name: "http origin on tls rejected", method: "GET", host: "example.com", tls: true, origin: "http://example.com", want: false},
		{name: "https origin on plain rejected", method: "GET", host: "example.com", origin: "https://example.com", want: false},
		{name: "tls matching origin", method: "GET", host: "example.com", tls: true, origin: "https://example.com", want: true},
		{name: "different host rejected", method: "GET", host: "example.com", origin: "http://evil.com", want: false},
		{name: "subdomain rejected", method: "GET", host: "example.com", origin: "http://sub.example.com", want: false},
		{name: "host case insensitive", method: "GET", host: "EXAMPLE.com", origin: "http://example.COM", want: true},
		{name: "default http port match", method: "GET", host: "example.com:80", origin: "http://example.com", want: true},
		{name: "explicit http port in origin", method: "GET", host: "example.com", origin: "http://example.com:80", want: true},
		{name: "non-default port mismatch", method: "GET", host: "example.com:8080", origin: "http://example.com", want: false},
		{name: "explicit matching port", method: "GET", host: "example.com:8080", origin: "http://example.com:8080", want: true},
		{name: "default https port match", method: "GET", host: "example.com:443", tls: true, origin: "https://example.com", want: true},
		{name: "ipv6 matching port", method: "GET", host: "[::1]:8080", origin: "http://[::1]:8080", want: true},
		{name: "ipv6 default port", method: "GET", host: "[::1]", origin: "http://[::1]", want: true},
		{name: "ipv6 mismatched port", method: "GET", host: "[::1]:8080", origin: "http://[::1]:9090", want: false},
		{name: "trusted proxy missing xfh", method: "GET", host: "goa-child", origin: "http://example.com", want: false},
		{name: "trusted proxy comma xfh", method: "GET", host: "goa-child", origin: "http://example.com", headers: map[string]string{"X-Forwarded-Host": "example.com, evil.com"}, want: false},
		{name: "trusted proxy https forwarded", method: "GET", host: "goa-child", origin: "https://example.com:8443", headers: map[string]string{"X-Forwarded-Host": "example.com:8443", "X-Forwarded-Proto": "https"}, want: true},
		{name: "trusted proxy scheme mismatch", method: "GET", host: "goa-child", origin: "http://example.com:8443", headers: map[string]string{"X-Forwarded-Host": "example.com:8443", "X-Forwarded-Proto": "https"}, want: false},
		{name: "trusted proxy invalid proto keeps http", method: "GET", host: "goa-child", origin: "http://example.com", headers: map[string]string{"X-Forwarded-Host": "example.com", "X-Forwarded-Proto": "ftp"}, want: true},
		{name: "non-trusted host ignores forwarded", method: "GET", host: "example.com", origin: "http://evil.com", headers: map[string]string{"X-Forwarded-Host": "evil.com"}, want: false},
		{name: "trusted proxy case insensitive host", method: "GET", host: "GOA-CHILD", origin: "http://example.com", headers: map[string]string{"X-Forwarded-Host": "example.com"}, want: true},
	}
}

func TestChatStrictOriginMatrix(t *testing.T) {
	env := newChatTestEnv(t, func(o *Options) { o.TrustedProxyHost = "goa-child" })
	s := env.s

	for _, tc := range originCases() {
		t.Run(tc.name, func(t *testing.T) {
			assertStrictOriginCase(t, s, tc)
		})
	}

	t.Run("rateKey rules", func(t *testing.T) { assertRateKeyRules(t, s) })
	t.Run("inner RequireAuth on ServeHTTP and handshakes", func(t *testing.T) { assertInnerRequireAuth(t) })
}

func assertStrictOriginCase(t *testing.T, s *Server, tc originCase) {
	t.Helper()
	req := httptest.NewRequest(tc.method, "http://"+tc.host+"/chat/actions", nil)
	req.Host = tc.host
	if tc.tls {
		req.TLS = &tls.ConnectionState{}
	}
	if tc.origin != "" {
		req.Header.Set("Origin", tc.origin)
	}
	for _, o := range tc.extraOrig {
		req.Header.Add("Origin", o)
	}
	if tc.secFetch != "" {
		req.Header.Set("Sec-Fetch-Site", tc.secFetch)
	}
	for k, v := range tc.headers {
		req.Header.Set(k, v)
	}
	if got := s.strictOrigin(req); got != tc.want {
		t.Fatalf("strictOrigin = %v, want %v", got, tc.want)
	}
}

func assertRateKeyRules(t *testing.T, s *Server) {
	t.Helper()
	req := httptest.NewRequest("GET", "http://example.com/chat/metrics", nil)
	req.RemoteAddr = "192.0.2.10:5555"
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got := s.rateKey(req); got != "ip:192.0.2.10" {
		t.Fatalf("untrusted rateKey = %q, want ip:192.0.2.10", got)
	}
	preq := httptest.NewRequest("GET", "http://goa-child/chat/metrics", nil)
	preq.Host = "goa-child"
	preq.RemoteAddr = "127.0.0.1:4000"
	preq.Header.Set("X-Forwarded-For", "10.0.0.1, 203.0.113.7")
	if got := s.rateKey(preq); got != "ip:203.0.113.7" {
		t.Fatalf("trusted proxy last XFF = %q, want ip:203.0.113.7", got)
	}
	preq.Header.Set("X-Forwarded-For", "10.0.0.1, not-an-ip")
	if got := s.rateKey(preq); got != "ip:127.0.0.1" {
		t.Fatalf("invalid last XFF fallback = %q", got)
	}
	preq.RemoteAddr = "unix"
	preq.Header.Del("X-Forwarded-For")
	if got := s.rateKey(preq); got != "addr:unix" {
		t.Fatalf("non host:port RemoteAddr = %q", got)
	}
	preq.RemoteAddr = ""
	if got := s.rateKey(preq); got != "local" {
		t.Fatalf("empty RemoteAddr = %q", got)
	}
}

func assertInnerRequireAuth(t *testing.T) {
	t.Helper()
	authEnv := newChatTestEnv(t, func(o *Options) { o.RequireAuth = true })
	rec := authEnv.do("GET", "/chat/metrics", nil, nil)
	assertRESTError(t, rec, 401, "auth_required")
	rec = authEnv.do("GET", "/chat/metrics", nil, map[string]string{"Authorization": "Bearer tok"})
	if rec.Code != 200 {
		t.Fatalf("Bearer inner auth status = %d", rec.Code)
	}
	rec = authEnv.do("GET", "/chat/metrics", nil, map[string]string{"Cookie": "goa_auth=session"})
	if rec.Code != 200 {
		t.Fatalf("cookie inner auth status = %d", rec.Code)
	}
	// StrictOrigin runs BEFORE RequireAuth.
	rec = authEnv.do("GET", "/chat/metrics", nil, map[string]string{"Origin": "http://evil.com"})
	assertRESTError(t, rec, 403, "origin_rejected")
}

type routeCase struct{ method, path string }

func malformedRouteCases() []routeCase {
	return []routeCase{
		{"GET", "/chat/actions"},
		{"DELETE", "/chat/actions"},
		{"PUT", "/chat/actions"},
		{"PUT", "/chat/complete"},
		{"GET", "/chat/complete"},
		{"POST", "/chat/metrics"},
		{"GET", "/chat/attachments"},
		{"POST", "/chat/attachments/"},
		{"GET", "/chat/attachments/"},
		{"GET", "/chat/attachments//"},
		{"GET", "/chat/items//output"},
		{"GET", "/chat/items/x/output/"},
		{"POST", "/chat/actions/"},
		{"POST", "/chat//actions"},
		{"POST", "/chat/./actions"},
		{"POST", "/chat/../actions"},
		{"GET", "/chat/items/../metrics"},
		{"POST", "/chat/%2e%2e/actions"},
		{"POST", "/chat/%2E%2E/actions"},
		{"GET", "/chat/%2e%2e/file-preview"},
		{"GET", "/chat"},
		{"GET", "/chat/"},
		{"GET", "/chat//"},
		{"GET", "/chat/nope"},
		{"GET", "/chat/actions?x=1"},
	}
}

func TestChatServeMuxFreeRouting(t *testing.T) {
	env := newChatTestEnv(t, nil)
	s := env.s
	if len(s.table) != 10 {
		t.Fatalf("len(s.table) = %d, want 10", len(s.table))
	}

	malformed := malformedRouteCases()
	assertMalformedRoutesREST(t, env, malformed)
	assertMalformedRoutesOverWire(t, s, malformed)
	assertValidRoutesMatch(t, s)
	t.Run("source has no ServeMux and imports only stdlib + gorilla", func(t *testing.T) {
		assertNoServeMuxSources(t)
	})
}

func assertMalformedRoutesREST(t *testing.T, env *chatTestEnv, malformed []routeCase) {
	t.Helper()
	for _, tc := range malformed {
		rec := env.do(tc.method, tc.path, nil, nil)
		assertRESTError(t, rec, http.StatusNotFound, "not_found")
		if strings.Contains(rec.Body.String(), "<html") || strings.Contains(rec.Body.String(), "Method Not Allowed") {
			t.Fatalf("%s %s leaked HTML: %s", tc.method, tc.path, rec.Body.String())
		}
	}
}

func assertMalformedRoutesOverWire(t *testing.T, s *Server, malformed []routeCase) {
	t.Helper()
	// Over real HTTP server (no outer ServeMux): never 301/302/307/308.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.ServeHTTP(w, r) }))
	t.Cleanup(ts.Close)
	client := &http.Client{
		Timeout: 2e9,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	for _, tc := range malformed {
		req, err := http.NewRequest(tc.method, ts.URL+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != 404 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
			t.Fatalf("wire %s %s -> %d ct=%s body=%s", tc.method, tc.path, resp.StatusCode, resp.Header.Get("Content-Type"), b)
		}
	}
}

func assertValidRoutesMatch(t *testing.T, s *Server) {
	t.Helper()
	// All 10 routes match on exact (method, path) with non-empty wildcard segments.
	valid := []routeCase{
		{"POST", "/chat/actions"},
		{"POST", "/chat/attachments"},
		{"GET", "/chat/attachments/0123456789abcdef0123456789abcdef"},
		{"POST", "/chat/complete"},
		{"POST", "/chat/history"},
		{"GET", "/chat/items/it-1/output"},
		{"GET", "/chat/file-preview"},
		{"POST", "/chat/session-preview"},
		{"GET", "/chat/pager/req-1"},
		{"GET", "/chat/metrics"},
	}
	for _, tc := range valid {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if _, ok := s.matchChatRoute(req); !ok {
			t.Errorf("expected route match for %s %s", tc.method, tc.path)
		}
	}
}

func assertNoServeMuxSources(t *testing.T) {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		assertSourceHasNoServeMuxOrForeignImports(t, fset, name)
	}
}

func assertSourceHasNoServeMuxOrForeignImports(t *testing.T, fset *token.FileSet, name string) {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("http.ServeMux")) || bytes.Contains(raw, []byte("http.NewServeMux")) {
		t.Errorf("%s references http.ServeMux", name)
	}
	f, err := parser.ParseFile(fset, name, raw, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	for _, imp := range f.Imports {
		p := strings.Trim(imp.Path.Value, `"`)
		first := strings.Split(p, "/")[0]
		if strings.Contains(first, ".") && p != "github.com/gorilla/websocket" {
			t.Errorf("%s imports disallowed external package %q", name, p)
		}
	}
}

func TestChatRESTActionsMatrix(t *testing.T) {
	env := newChatTestEnv(t, nil)
	ts := startChatHTTPServer(t, env.s)
	_, ack := handshakeWS(t, ts, "s=sess-1", HelloData{ClientID: testClientID(1)})

	t.Run("pre-envelope REST errors", func(t *testing.T) {
		runPreEnvelopeRESTErrors(t, env)
	})
	t.Run("HTTP ping needs no token or live session", func(t *testing.T) {
		runHTTPPingNeedsNoToken(t, env)
	})
	t.Run("mutating token, session, role and idempotency gates", func(t *testing.T) {
		runMutatingActionGates(t, env, ack)
	})
	t.Run("viewer role rejected on mutating HTTP action", func(t *testing.T) {
		runViewerRoleRejectedOnMutatingHTTP(t, env, ts)
	})
	t.Run("chat.resync over HTTP requires SSE token and throttles on bucket", func(t *testing.T) {
		runResyncOverHTTPThrottles(t, env, ts, ack)
	})
}

func runPreEnvelopeRESTErrors(t *testing.T, env *chatTestEnv) {
	t.Helper()
	rec := env.do("POST", "/chat/actions", []byte(`{"v":1,"t":"chat.action","id":"a1","data":{"kind":"ping","body":{}}}`), nil)
	assertRESTError(t, rec, 415, "unsupported_media_type")

	rec = env.postActionJSON("/chat/actions", Envelope{V: 1, T: "chat.hello", ID: "a1", Data: json.RawMessage(`{}`)}, "", nil)
	assertRESTError(t, rec, 400, "bad_message")

	rec = env.postActionJSON("/chat/actions", Envelope{V: 2, T: "chat.action", ID: "a1", Data: json.RawMessage(`{"kind":"ping","body":{}}`)}, "", nil)
	assertRESTError(t, rec, 400, "unsupported_version")

	for _, badID := range []string{"", "bad id!", strings.Repeat("x", 129)} {
		rec = env.postActionJSON("/chat/actions", Envelope{V: 1, T: "chat.action", ID: badID, Data: json.RawMessage(`{"kind":"ping","body":{}}`)}, "", nil)
		assertRESTError(t, rec, 400, "invalid_action_id")
	}

	rec = env.do("POST", "/chat/actions", []byte(`{"v":1,"t":"chat.action","id":"a1","data":{"kind":"ping","body":{}}} {"extra":1}`), map[string]string{"Content-Type": "application/json"})
	assertRESTError(t, rec, 400, "bad_message")

	big := `{"v":1,"t":"chat.action","id":"a1","data":{"kind":"ping","body":{"pad":"` + strings.Repeat("x", MaxChatActionBytes+100) + `"}}}`
	rec = env.do("POST", "/chat/actions", []byte(big), map[string]string{"Content-Type": "application/json"})
	assertRESTError(t, rec, 413, "payload_too_large")
}

func runHTTPPingNeedsNoToken(t *testing.T, env *chatTestEnv) {
	t.Helper()
	rec := env.postActionJSON("/chat/actions?s=non-live", Envelope{
		V: 1, T: "chat.action", ID: "ping-1",
		Data: json.RawMessage(`{"kind":"ping","body":{"client_time_ms":12345}}`),
	}, "", nil)
	if rec.Code != 200 {
		t.Fatalf("ping status = %d body=%s", rec.Code, rec.Body.String())
	}
	envPing := decodeHTTPJSON[Envelope](t, rec.Body.Bytes())
	if envPing.T != TypeChatAck || envPing.ID != "ping-1" || envPing.Seq != nil {
		t.Fatalf("ping ack envelope = %+v", envPing)
	}
	ad := decodeData[AckData](t, envPing.Data)
	if !ad.OK {
		t.Fatalf("ping ack not ok: %+v", ad)
	}
	var res map[string]any
	_ = json.Unmarshal(ad.Result, &res)
	if res["pong"] != true || res["session_id"] != "sess-1" {
		t.Fatalf("pong result = %v", res)
	}
	if res["client_time_ms"] != float64(12345) {
		t.Fatalf("client_time_ms not echoed: %v", res)
	}
}

// actionBody builds a prompt.submit action envelope with an explicit client_request_id.
func actionBody(t *testing.T, crid, text string) Envelope {
	t.Helper()
	body := map[string]any{"text": text, "mode": "auto"}
	return Envelope{V: 1, T: "chat.action", ID: "", Data: mustJSONRaw(t, map[string]any{
		"kind": "prompt.submit", "client_request_id": crid, "body": body,
	})}
}

func runMutatingActionGates(t *testing.T, env *chatTestEnv, ack HelloAckData) {
	t.Helper()
	// Missing token -> 401 chat.ack with ID echoed.
	e1 := actionBody(t, testCRID(1), "hello")
	e1.ID = "act_http_1"
	rec := env.postActionJSON("/chat/actions?s=sess-1", e1, "", nil)
	assertChatAckError(t, rec, 401, "client_token_required", e1.ID)

	// Unknown token -> 401 chat.ack.
	rec = env.postActionJSON("/chat/actions?s=sess-1", e1, strings.Repeat("a", 64), nil)
	assertChatAckError(t, rec, 401, "client_token_invalid", e1.ID)

	// Missing ?s= -> 409 stale_session chat.ack with current_session_id.
	rec = env.postActionJSON("/chat/actions", e1, ack.ClientToken, nil)
	assertChatAckError(t, rec, 409, "stale_session", e1.ID)
	assertAckCurrentSession(t, rec, "sess-1")

	// Stale ?s= -> 409.
	rec = env.postActionJSON("/chat/actions?s=old", e1, ack.ClientToken, nil)
	assertChatAckError(t, rec, 409, "stale_session", e1.ID)

	// Valid -> 200 chat.ack ok:true, executes once; repeat dedups via idemp.
	rec = env.postActionJSON("/chat/actions?s=sess-1", e1, ack.ClientToken, nil)
	assertChatAckOK(t, rec, e1.ID, false)
	if env.actions.count("SubmitPrompt") != 1 {
		t.Fatalf("SubmitPrompt count = %d", env.actions.count("SubmitPrompt"))
	}
	rec = env.postActionJSON("/chat/actions?s=sess-1", e1, ack.ClientToken, nil)
	assertChatAckOK(t, rec, e1.ID, true)
	if env.actions.count("SubmitPrompt") != 1 {
		t.Fatalf("idemp replay executed SubmitPrompt twice: %d", env.actions.count("SubmitPrompt"))
	}

	// Same id, different body -> id_conflict 409 uncached.
	eDiff := actionBody(t, testCRID(1), "DIFFERENT")
	eDiff.ID = e1.ID
	rec = env.postActionJSON("/chat/actions?s=sess-1", eDiff, ack.ClientToken, nil)
	assertChatAckError(t, rec, 409, "id_conflict", e1.ID)

	// Forged body client_id / role cannot affect identity.
	forged := json.RawMessage(`{"kind":"turn.cancel","client_id":"ci_forged","role":"admin","body":{}}`)
	eF := Envelope{V: 1, T: "chat.action", ID: "act_forge_1", Data: forged}
	rec = env.postActionJSON("/chat/actions?s=sess-1", eF, ack.ClientToken, nil)
	assertChatAckOK(t, rec, "act_forge_1", false)
	if env.actions.lastCall("CancelTurn") == nil {
		t.Fatal("CancelTurn not called")
	}
}

func runViewerRoleRejectedOnMutatingHTTP(t *testing.T, env *chatTestEnv, ts *httptest.Server) {
	t.Helper()
	env.hub.mu.Lock()
	env.hub.mode = "viewer"
	env.hub.mu.Unlock()
	defer func() {
		env.hub.mu.Lock()
		env.hub.mode = "driver"
		env.hub.mu.Unlock()
	}()
	_, vAck := handshakeWS(t, ts, "s=sess-1", HelloData{ClientID: testClientID(2)})
	if vAck.Role != "viewer" || !vAck.ReadOnly {
		t.Fatalf("viewer hello_ack = %+v", vAck)
	}
	e := Envelope{V: 1, T: "chat.action", ID: "act_viewer_1", Data: json.RawMessage(`{"kind":"turn.cancel","body":{}}`)}
	rec := env.postActionJSON("/chat/actions?s=sess-1", e, vAck.ClientToken, nil)
	assertChatAckError(t, rec, 403, "read_only", "act_viewer_1")
}

func runResyncOverHTTPThrottles(t *testing.T, env *chatTestEnv, ts *httptest.Server, ack HelloAckData) {
	t.Helper()
	// WS token rejected with 400 invalid_action chat.ack without Envelope.ID.
	e := Envelope{V: 1, T: "chat.resync", ID: "ignored-id", Data: json.RawMessage(`{"epoch":"x","since":0}`)}
	rec := env.postActionJSON("/chat/actions", e, ack.ClientToken, nil)
	assertChatAckError(t, rec, 400, "invalid_action", "")
	assertAckMessage(t, rec, "resync token does not identify an SSE connection")

	// Missing token -> 401 chat.ack without Envelope.ID.
	rec = env.postActionJSON("/chat/actions", e, "", nil)
	assertChatAckError(t, rec, 401, "client_token_required", "")

	// Pre-bucket v!=1 -> 400 REST, no resync metric.
	badV := Envelope{V: 2, T: "chat.resync", Data: json.RawMessage(`{}`)}
	rec = env.postActionJSON("/chat/actions", badV, ack.ClientToken, nil)
	assertRESTError(t, rec, 400, "unsupported_version")

	st := openSSEStream(t, ts, "s=sess-1&ci="+testClientID(50), nil)
	_, sseAck := st.nextHelloAck(t)
	_ = st.next(t) // initial snapshot

	ep := env.proj.CurrentEpoch()
	re := Envelope{V: 1, T: "chat.resync", Data: mustJSONRaw(t, ResyncData{Since: 0, Epoch: ep})}

	// Burst 5 accepted -> 202 with accepted:true and Envelope.ID omitted.
	for i := 0; i < 5; i++ {
		rec = env.postActionJSON("/chat/actions", re, sseAck.ClientToken, nil)
		assertResyncAccepted(t, rec, i)
	}

	// 6th throttled -> 429 Retry-After: 1 and chat.ack message "resync throttled".
	rec = env.postActionJSON("/chat/actions", re, sseAck.ClientToken, nil)
	assertChatAckError(t, rec, 429, "rate_limited", "")
	if rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("Retry-After = %q, want 1", rec.Header().Get("Retry-After"))
	}
	assertAckMessage(t, rec, "resync throttled")
	mout := env.s.metrics.String()
	if !strings.Contains(mout, `goa_webui_chat_resync_requests_total{result="throttled"} 1`) {
		t.Fatalf("throttled resync metric missing:\n%s", mout)
	}
}

func assertResyncAccepted(t *testing.T, rec *httptest.ResponseRecorder, i int) {
	t.Helper()
	if rec.Code != 202 {
		t.Fatalf("resync #%d status = %d body=%s", i, rec.Code, rec.Body.String())
	}
	envR := decodeHTTPJSON[Envelope](t, rec.Body.Bytes())
	if envR.T != TypeChatAck || envR.ID != "" {
		t.Fatalf("resync ack envelope ID = %q, want omitted", envR.ID)
	}
	ad := decodeData[AckData](t, envR.Data)
	if !ad.OK {
		t.Fatalf("resync ack not ok: %+v", ad)
	}
}

func assertChatAckError(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode, wantID string) {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	env := decodeHTTPJSON[Envelope](t, rec.Body.Bytes())
	if env.T != TypeChatAck || env.Seq != nil || env.ID != wantID {
		t.Fatalf("chat.ack envelope = %+v, want ID=%q", env, wantID)
	}
	ad := decodeData[AckData](t, env.Data)
	if ad.OK || ad.Code != wantCode {
		t.Fatalf("AckData = %+v, want code %q", ad, wantCode)
	}
}

func assertChatAckOK(t *testing.T, rec *httptest.ResponseRecorder, wantID string, wantDedup bool) {
	t.Helper()
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	env := decodeHTTPJSON[Envelope](t, rec.Body.Bytes())
	if env.T != TypeChatAck || env.ID != wantID {
		t.Fatalf("envelope = %+v", env)
	}
	ad := decodeData[AckData](t, env.Data)
	if !ad.OK || ad.Dedup != wantDedup {
		t.Fatalf("AckData = %+v, want OK dedup=%v", ad, wantDedup)
	}
}

func assertAckMessage(t *testing.T, rec *httptest.ResponseRecorder, msg string) {
	t.Helper()
	env := decodeHTTPJSON[Envelope](t, rec.Body.Bytes())
	ad := decodeData[AckData](t, env.Data)
	if ad.Message != msg {
		t.Fatalf("ack message = %q, want %q", ad.Message, msg)
	}
}

func assertAckCurrentSession(t *testing.T, rec *httptest.ResponseRecorder, sid string) {
	t.Helper()
	env := decodeHTTPJSON[Envelope](t, rec.Body.Bytes())
	ad := decodeData[AckData](t, env.Data)
	var res map[string]any
	if err := json.Unmarshal(ad.Result, &res); err != nil {
		t.Fatalf("bad ack result %s: %v", ad.Result, err)
	}
	if res["current_session_id"] != sid {
		t.Fatalf("current_session_id = %v, want %q", res["current_session_id"], sid)
	}
}

func TestChatHTTPBucketsAndTableLimits(t *testing.T) {
	t.Run("global HTTP bucket 240 burst 120 refill increments http metric once per reject", func(t *testing.T) {
		env := newChatTestEnv(t, nil)
		for i := 0; i < 240; i++ {
			req := httptest.NewRequest("GET", "/chat/metrics", nil)
			req.RemoteAddr = "10." + strconv.Itoa(i/256) + "." + strconv.Itoa(i%256) + ":1000"
			rec := httptest.NewRecorder()
			env.s.ServeHTTP(rec, req)
			if rec.Code == http.StatusTooManyRequests {
				t.Fatalf("request %d unexpectedly rate limited globally", i)
			}
		}
		req := httptest.NewRequest("GET", "/chat/metrics", nil)
		req.RemoteAddr = "10.9.9.9:1000"
		rec := httptest.NewRecorder()
		env.s.ServeHTTP(rec, req)
		assertRESTError(t, rec, 429, "rate_limited")
		if rec.Header().Get("Retry-After") == "" {
			t.Fatal("missing Retry-After header on global 429")
		}
		if !strings.Contains(env.s.metrics.String(), `goa_webui_chat_inbound_rate_limited_total{transport="http"} 1`) {
			t.Fatal("inbound_rate_limited_total{http} not incremented once")
		}
		env.clock.Advance(time.Second)
		rec = httptest.NewRecorder()
		req2 := httptest.NewRequest("GET", "/chat/metrics", nil)
		req2.RemoteAddr = "10.9.9.10:1000"
		env.s.ServeHTTP(rec, req2)
		if rec.Code != 200 {
			t.Fatalf("after refill status = %d", rec.Code)
		}
	})
}
