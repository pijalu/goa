package chat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// ---------------------------------------------------------------------------
// Test doubles implementing Server ports (distinct names from testutil_test.go)
// ---------------------------------------------------------------------------

type stubHubBridge struct {
	mu      sync.Mutex
	mode    string
	refused bool
	attachN int
	detachN atomic.Int32
	ports   []HubClientPort
}

func (h *stubHubBridge) AttachChat(c HubClientPort) (func(), string, bool) {
	h.mu.Lock()
	h.attachN++
	h.ports = append(h.ports, c)
	mode, refused := h.mode, h.refused
	if mode == "" {
		mode = "driver"
	}
	h.mu.Unlock()

	var once sync.Once
	detach := func() {
		once.Do(func() {
			h.detachN.Add(1)
			if refused {
				c.HandleHubClose()
			}
		})
	}
	return detach, mode, refused
}

func (h *stubHubBridge) counts() (int, int32) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.attachN, h.detachN.Load()
}

type stubChatBroker struct {
	mu          sync.Mutex
	cancelCalls [][2]string
	closeCalls  []string
	pending     []InteractionView
}

func (b *stubChatBroker) Open(ctx context.Context, view InteractionView, target Target) (Handle, error) {
	return nil, NewActionError("invalid_action", "not openable in stub")
}
func (b *stubChatBroker) Update(requestID string, fn func(*InteractionView)) error { return nil }
func (b *stubChatBroker) Respond(resp Response) (ResponseStatus, error)            { return "", nil }
func (b *stubChatBroker) ResolveSilently(requestID, reason string) bool            { return false }
func (b *stubChatBroker) CancelScope(scopeID, reason string) {
	b.mu.Lock()
	b.cancelCalls = append(b.cancelCalls, [2]string{scopeID, reason})
	b.mu.Unlock()
}
func (b *stubChatBroker) Pending() []InteractionView {
	b.mu.Lock()
	defer b.mu.Unlock()
	return nonNilSlice(b.pending)
}
func (b *stubChatBroker) Close(reason string) {
	b.mu.Lock()
	b.closeCalls = append(b.closeCalls, reason)
	b.mu.Unlock()
}

func (b *stubChatBroker) cancelReasons() [][2]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([][2]string(nil), b.cancelCalls...)
}

// diskImageStore is a test ImageStore that sniffs BEFORE creating any file,
// uses mode 0700 for its dir and 0600 for stored files, and caps at MaxUploadBytes.
type diskImageStore struct {
	dir    string
	failEr error
}

func newDiskImageStore(t *testing.T) *diskImageStore {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "images")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return &diskImageStore{dir: dir}
}

func (m *diskImageStore) Dir() string { return m.dir }

func (m *diskImageStore) Store(r io.Reader) (string, int64, error) {
	if m.failEr != nil {
		return "", 0, m.failEr
	}
	raw, err := io.ReadAll(io.LimitReader(r, MaxUploadBytes+1))
	if err != nil {
		return "", 0, err
	}
	if int64(len(raw)) > MaxUploadBytes {
		return "", 0, ErrImageTooLarge
	}
	ext := sniffImageExtLocal(raw)
	if ext == "" {
		return "", 0, ErrNotImage
	}
	f, err := os.CreateTemp(m.dir, "goa-image-*")
	if err != nil {
		return "", 0, err
	}
	path := f.Name()
	if err := os.Chmod(path, 0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", 0, err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", 0, err
	}
	if err := f.Close(); err != nil {
		return "", 0, err
	}
	if ext != filepath.Ext(path) {
		finalPath := path + ext
		if err := os.Rename(path, finalPath); err != nil {
			return "", 0, err
		}
		path = finalPath
	}
	return path, int64(len(raw)), nil
}

func (m *diskImageStore) listFiles(t *testing.T) []os.DirEntry {
	t.Helper()
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// ---------------------------------------------------------------------------
// Environment factory
// ---------------------------------------------------------------------------

type chatTestEnv struct {
	s        *Server
	proj     *Projector
	clock    *fakeClock
	actions  *fakeActions
	hub      *stubHubBridge
	broker   *stubChatBroker
	imgStore *diskImageStore
	root     string
	sid      atomic.Pointer[string]
}

func newChatTestEnv(t *testing.T, mutate func(*Options)) *chatTestEnv {
	t.Helper()
	clock := newFakeClock()
	proj := NewProjector(clock)
	hub := &stubHubBridge{mode: "driver"}
	broker := &stubChatBroker{}
	actions := &fakeActions{}
	imgStore := newDiskImageStore(t)
	root := t.TempDir()

	env := &chatTestEnv{
		proj: proj, clock: clock, actions: actions,
		hub: hub, broker: broker, imgStore: imgStore, root: root,
	}
	sid := "sess-1"
	env.sid.Store(&sid)

	opts := Options{
		Hub:          hub,
		Actions:      actions,
		Projector:    proj,
		Broker:       broker,
		Clock:        clock,
		Logger:       log.New(io.Discard, "", 0),
		SessionID:    func() string { return *env.sid.Load() },
		ProjectRoot:  root,
		ImageStore:   imgStore,
		Runner:       inlineRunner{},
		HelloTimeout: 2 * time.Second,
		WriteTimeout: 2 * time.Second,
	}
	if mutate != nil {
		mutate(&opts)
	}
	s, err := NewServer(opts)
	if err != nil {
		t.Fatalf("chat.NewServer: %v", err)
	}
	env.s = s
	t.Cleanup(func() { s.Close("session ended") })
	return env
}

func (env *chatTestEnv) setSessionID(id string) {
	env.sid.Store(&id)
}

func (env *chatTestEnv) do(method, target string, body []byte, hdr map[string]string) *httptest.ResponseRecorder {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, rdr)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	env.s.ServeHTTP(rec, req)
	return rec
}

func (env *chatTestEnv) postActionJSON(target string, v any, token string, extraHdr map[string]string) *httptest.ResponseRecorder {
	raw, err := json.Marshal(v)
	if err != nil {
		envMustPanic(err)
	}
	hdr := map[string]string{"Content-Type": "application/json"}
	if token != "" {
		hdr["X-Goa-Client-Token"] = token
	}
	for k, val := range extraHdr {
		hdr[k] = val
	}
	return env.do(http.MethodPost, target, raw, hdr)
}

func envMustPanic(err error) { panic(err) }

func startChatHTTPServer(t *testing.T, s *Server) *httptest.Server {
	t.Helper()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/ws":
			s.ServeWS(w, r)
		case r.URL.Path == "/events":
			s.ServeSSE(w, r)
		case strings.HasPrefix(r.URL.Path, "/chat"):
			s.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	ts := httptest.NewServer(h)
	t.Cleanup(func() { ts.Close(); s.Close("session ended") })
	return ts
}

// ---------------------------------------------------------------------------
// WebSocket test helpers
// ---------------------------------------------------------------------------

func wsBaseURL(ts *httptest.Server) string {
	return "ws" + strings.TrimPrefix(ts.URL, "http")
}

func dialChatWS(t *testing.T, ts *httptest.Server, rawQuery string, hdr http.Header) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	u := wsBaseURL(ts) + "/ws"
	if rawQuery != "" {
		u += "?" + rawQuery
	}
	d := websocket.Dialer{HandshakeTimeout: 2 * time.Second}
	conn, resp, err := d.Dial(u, hdr)
	if conn != nil {
		t.Cleanup(func() { _ = conn.Close() })
	}
	return conn, resp, err
}

func sendWSEnvelope(t *testing.T, conn *websocket.Conn, env Envelope) {
	t.Helper()
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, raw); err != nil {
		t.Fatalf("ws write: %v", err)
	}
}

func sendWSHello(t *testing.T, conn *websocket.Conn, hd HelloData) {
	t.Helper()
	env := Envelope{V: ProtocolVersion, T: TypeChatHello}
	if hd.ClientID != "" || hd.Since != 0 || hd.Epoch != "" || hd.ForceSnapshot {
		env.Data = mustJSONRaw(t, hd)
	} else {
		env.Data = json.RawMessage("{}")
	}
	sendWSEnvelope(t, conn, env)
}

func readWSEnvelope(t *testing.T, conn *websocket.Conn, timeout time.Duration) (Envelope, error) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		return Envelope{}, err
	}
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return Envelope{}, fmt.Errorf("bad ws envelope %s: %w", raw, err)
	}
	return env, nil
}

func mustReadWS(t *testing.T, conn *websocket.Conn) Envelope {
	t.Helper()
	return mustReadWSWithTimeout(t, conn, 2*time.Second)
}

// mustReadWSWithTimeout reads one envelope with an explicit window. The 2s
// default is a latency assertion; slow shared CI runners need a longer window
// for setup reads that carry no latency contract (e.g. the initial snapshot).
func mustReadWSWithTimeout(t *testing.T, conn *websocket.Conn, timeout time.Duration) Envelope {
	t.Helper()
	env, err := readWSEnvelope(t, conn, timeout)
	if err != nil {
		t.Fatalf("read ws envelope: %v", err)
	}
	return env
}

// readWSUntilClose reads frames until a CloseError (or read failure) and
// returns all decoded text envelopes plus the close code.
func readWSUntilClose(t *testing.T, conn *websocket.Conn, timeout time.Duration) ([]Envelope, int) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var out []Envelope
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		mt, raw, err := conn.ReadMessage()
		if err != nil {
			var ce *websocket.CloseError
			if errors.As(err, &ce) {
				return out, ce.Code
			}
			return out, -1
		}
		if mt != websocket.TextMessage {
			continue
		}
		var env Envelope
		if json.Unmarshal(raw, &env) == nil {
			out = append(out, env)
		}
	}
	t.Fatalf("ws socket did not close within %s", timeout)
	return nil, 0
}

func handshakeWS(t *testing.T, ts *httptest.Server, rawQuery string, hd HelloData) (*websocket.Conn, HelloAckData) {
	t.Helper()
	conn, _, err := dialChatWS(t, ts, rawQuery, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	sendWSHello(t, conn, hd)
	env := mustReadWS(t, conn)
	if env.T != TypeChatHelloAck {
		t.Fatalf("first ws envelope t = %q, want chat.hello_ack", env.T)
	}
	ack := decodeData[HelloAckData](t, env.Data)
	return conn, ack
}

func assertHexLen(t *testing.T, label, s string, nBytes int) {
	t.Helper()
	if len(s) != 2*nBytes {
		t.Fatalf("%s length = %d, want %d (%q)", label, len(s), 2*nBytes, s)
	}
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != nBytes || s != strings.ToLower(s) {
		t.Fatalf("%s not lowercase %d-byte hex: %q (%v)", label, nBytes, s, err)
	}
}

// ---------------------------------------------------------------------------
// SSE fetch-stream test reader
// ---------------------------------------------------------------------------

type sseEvent struct {
	id    string
	hasID bool
	env   Envelope
}

type sseTestStream struct {
	cancel context.CancelFunc
	events chan sseEvent
	done   chan struct{}
}

func openSSEStream(t *testing.T, ts *httptest.Server, rawQuery string, hdr http.Header) *sseTestStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	u := ts.URL + "/events"
	if rawQuery != "" {
		u += "?" + rawQuery
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	for k, vals := range hdr {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "text/event-stream")
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		cancel()
		t.Fatalf("sse request: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cancel()
		t.Fatalf("sse status = %d, want 200: %s", resp.StatusCode, b)
	}
	ct := resp.Header.Get("Content-Type")
	if ct != "text/event-stream; charset=utf-8" {
		_ = resp.Body.Close()
		cancel()
		t.Fatalf("sse content-type = %q", ct)
	}
	st := &sseTestStream{
		cancel: cancel,
		events: make(chan sseEvent, 512),
		done:   make(chan struct{}),
	}
	t.Cleanup(func() {
		cancel()
		_ = resp.Body.Close()
		<-st.done
	})
	go st.readLoop(resp.Body)
	return st
}

func (st *sseTestStream) readLoop(body io.Reader) {
	defer close(st.done)
	defer close(st.events)
	br := bufio.NewReaderSize(body, 64*1024)
	parser := &sseLineParser{}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		parser.handleLine(st, strings.TrimRight(line, "\r\n"))
	}
}

// sseLineParser accumulates SSE field lines into one sseEvent at a time on
// behalf of an sseTestStream.
type sseLineParser struct {
	cur       sseEvent
	dataLines []string
}

func (p *sseLineParser) flush(st *sseTestStream) {
	if len(p.dataLines) == 0 {
		p.cur = sseEvent{}
		return
	}
	raw := strings.Join(p.dataLines, "\n")
	var env Envelope
	if err := json.Unmarshal([]byte(raw), &env); err == nil {
		p.cur.env = env
		st.events <- p.cur
	}
	p.cur = sseEvent{}
	p.dataLines = nil
}

func (p *sseLineParser) handleLine(st *sseTestStream, line string) {
	switch {
	case line == "":
		p.flush(st)
	case strings.HasPrefix(line, ":"), strings.HasPrefix(line, "retry:"):
		return
	case strings.HasPrefix(line, "id:"):
		p.cur.hasID = true
		p.cur.id = strings.TrimPrefix(strings.TrimPrefix(line, "id:"), " ")
	case strings.HasPrefix(line, "data:"):
		p.dataLines = append(p.dataLines, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
	}
}

func (st *sseTestStream) next(t *testing.T) sseEvent {
	t.Helper()
	return st.nextTimeout(t, 2*time.Second)
}

func (st *sseTestStream) nextTimeout(t *testing.T, d time.Duration) sseEvent {
	t.Helper()
	select {
	case ev, ok := <-st.events:
		if !ok {
			t.Fatal("sse stream closed unexpectedly")
		}
		return ev
	case <-time.After(d):
		t.Fatalf("timed out after %s waiting for SSE event", d)
		return sseEvent{}
	}
}

func (st *sseTestStream) nextHelloAck(t *testing.T) (sseEvent, HelloAckData) {
	t.Helper()
	ev := st.next(t)
	if ev.env.T != TypeChatHelloAck {
		t.Fatalf("first SSE envelope t = %q, want chat.hello_ack (id=%q)", ev.env.T, ev.id)
	}
	if ev.hasID {
		t.Fatalf("chat.hello_ack must not carry SSE id: line, got id=%q", ev.id)
	}
	return ev, decodeData[HelloAckData](t, ev.env.Data)
}

func waitUntilCond(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		if cond() {
			return
		}
		select {
		case <-ticker.C:
		case <-time.After(time.Until(deadline)):
			t.Fatal("condition not met before deadline")
		}
	}
}

func decodeHTTPJSON[T any](t *testing.T, body []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("decode JSON body %s: %v", body, err)
	}
	return v
}

func assertRESTError(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if ns := rec.Header().Get("X-Content-Type-Options"); ns != "nosniff" {
		t.Fatalf("nosniff header = %q", ns)
	}
	body := decodeData[map[string]json.RawMessage](t, rec.Body.Bytes())
	raw, ok := body["error"]
	if !ok {
		t.Fatalf("missing error key in %s", rec.Body.String())
	}
	errBody := decodeData[jsonErrorBody](t, raw)
	if errBody.Code != wantCode {
		t.Fatalf("error.code = %q, want %q (body=%s)", errBody.Code, wantCode, rec.Body.String())
	}
}
