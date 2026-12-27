//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later

package chatplane

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

// ---------------------------------------------------------------------------
// Wire envelope mirrors (stdlib + gorilla only; tests do not import webui/chat).
// ---------------------------------------------------------------------------

type wsEnvelope struct {
	V     int             `json:"v"`
	T     string          `json:"t"`
	ID    string          `json:"id,omitempty"`
	Epoch string          `json:"epoch,omitempty"`
	Seq   *uint64         `json:"seq,omitempty"`
	Ops   []wsOp          `json:"ops,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

type wsOp struct {
	Op   string          `json:"op"`
	Data json.RawMessage `json:"data"`
}

type wsHelloAck struct {
	ProtocolVersion int    `json:"protocol_version"`
	SessionID       string `json:"session_id"`
	Epoch           string `json:"epoch"`
	ServerSeq       uint64 `json:"server_seq"`
	ClientID        string `json:"client_id"`
	ClientToken     string `json:"client_token"`
	Role            string `json:"role"`
	ReadOnly        bool   `json:"read_only"`
	Resumed         bool   `json:"resumed"`
}

type wsAck struct {
	OK      bool            `json:"ok"`
	Code    string          `json:"code,omitempty"`
	Message string          `json:"message,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
}

type wsSnapshot struct {
	SessionID string `json:"session_id"`
	Epoch     string `json:"epoch"`
	Seq       uint64 `json:"seq"`
	Items     []struct {
		ID          any    `json:"id"`
		Kind        string `json:"kind"`
		Text        string `json:"text,omitempty"`
		Markdown    string `json:"markdown,omitempty"`
		Attachments []struct {
			AttachmentID string `json:"attachment_id"`
			URL          string `json:"url"`
		} `json:"attachments,omitempty"`
		Tool *struct {
			Name             string `json:"name"`
			Output           string `json:"output"`
			OutputTruncated  bool   `json:"output_truncated"`
			OutputTotalBytes int    `json:"output_total_bytes"`
		} `json:"tool,omitempty"`
	} `json:"items"`
	Status struct {
		Busy bool `json:"busy"`
	} `json:"status"`
	PendingInteractions []map[string]any `json:"pending_interactions"`
}

// chatWS is a minimal headless chat WebSocket client with one reader goroutine.
type chatWS struct {
	conn      *websocket.Conn
	hello     wsHelloAck
	mu        sync.Mutex
	frames    []wsEnvelope
	closed    chan struct{}
	closeOnce sync.Once
	lastSeq   atomic.Uint64
}

type wsDialOpts struct {
	origin     string
	headers    http.Header
	clientID   string
	since      uint64
	epoch      string
	forceSnap  bool
	tcpReadBuf int
	timeout    time.Duration
}

func dialChatWS(rawBaseURL, sid string, opts wsDialOpts) (*chatWS, *http.Response, error) {
	wsURL, err := wsDialURL(rawBaseURL, sid)
	if err != nil {
		return nil, nil, err
	}
	conn, resp, err := wsDialer(opts).Dial(wsURL, wsDialHeaders(opts))
	if err != nil {
		return nil, resp, err
	}

	cw := &chatWS{conn: conn, closed: make(chan struct{})}
	if err := sendChatHello(cw, opts); err != nil {
		conn.Close()
		return nil, resp, err
	}

	// Read frames until first hello_ack (or timeout/close). Catch-up snapshot/events
	// follow hello_ack in server order; we keep reading in a goroutine after ack.
	deadline := time.Now().Add(wsDialTimeout(opts))
	if err := awaitHelloAck(cw, conn, deadline); err != nil {
		conn.Close()
		return nil, resp, err
	}
	_ = conn.SetReadDeadline(time.Time{})
	go cw.readLoop()
	return cw, resp, nil
}

// wsDialURL builds the chat WebSocket URL for the given base URL and session.
func wsDialURL(rawBaseURL, sid string) (string, error) {
	u, err := url.Parse(rawBaseURL)
	if err != nil {
		return "", err
	}
	scheme := "ws"
	if u.Scheme == "https" {
		scheme = "wss"
	}
	wsURL := scheme + "://" + u.Host + "/ws?plane=chat"
	if sid != "" {
		wsURL += "&s=" + url.QueryEscape(sid)
	}
	return wsURL, nil
}

// wsDialHeaders copies the extra headers and applies the Origin override.
func wsDialHeaders(opts wsDialOpts) http.Header {
	headers := http.Header{}
	for k, vs := range opts.headers {
		for _, v := range vs {
			headers.Add(k, v)
		}
	}
	if opts.origin != "" {
		headers.Set("Origin", opts.origin)
	}
	return headers
}

// wsDialer builds the WebSocket dialer, honouring the optional TCP read buffer.
func wsDialer(opts wsDialOpts) *websocket.Dialer {
	d := &websocket.Dialer{
		Proxy:            nil,
		HandshakeTimeout: 10 * time.Second,
	}
	if opts.tcpReadBuf > 0 {
		d.NetDialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			var nd net.Dialer
			c, err := nd.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if tc, ok := c.(*net.TCPConn); ok {
				_ = tc.SetReadBuffer(opts.tcpReadBuf)
				_ = tc.SetWriteBuffer(32768)
			}
			return c, nil
		}
	}
	return d
}

// wsDialTimeout applies the default dial timeout when none was requested.
func wsDialTimeout(opts wsDialOpts) time.Duration {
	if opts.timeout <= 0 {
		return 10 * time.Second
	}
	return opts.timeout
}

// sendChatHello writes the chat.hello handshake frame for the dial options.
func sendChatHello(cw *chatWS, opts wsDialOpts) error {
	helloID := "ci_" + randHex32()
	cid := opts.clientID
	if cid == "" {
		cid = helloID
	}
	hd, _ := json.Marshal(map[string]any{
		"client_id":      cid,
		"since":          opts.since,
		"epoch":          opts.epoch,
		"force_snapshot": opts.forceSnap,
	})
	helloEnv := map[string]any{"v": 1, "t": "chat.hello", "data": json.RawMessage(hd)}
	if err := cw.conn.WriteJSON(helloEnv); err != nil {
		return fmt.Errorf("send chat.hello: %w", err)
	}
	return nil
}

// wsChatError formats a server chat.error frame as a handshake error.
func wsChatError(env wsEnvelope) error {
	var ed struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(env.Data, &ed)
	return fmt.Errorf("server chat.error before hello_ack: %s (%s)", ed.Code, ed.Message)
}

// awaitHelloAck reads frames until the first chat.hello_ack, reporting a server
// chat.error as a handshake failure.
func awaitHelloAck(cw *chatWS, conn *websocket.Conn, deadline time.Time) error {
	for {
		_ = conn.SetReadDeadline(time.Now().Add(time.Until(deadline)))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return fmt.Errorf("read chat.hello_ack: %w", err)
		}
		var env wsEnvelope
		if json.Unmarshal(raw, &env) != nil {
			continue
		}
		if env.T == "chat.error" {
			return wsChatError(env)
		}
		if env.T == "chat.hello_ack" {
			if err := json.Unmarshal(env.Data, &cw.hello); err != nil {
				return err
			}
			cw.pushFrame(env)
			return nil
		}
	}
}

func (c *chatWS) pushFrame(env wsEnvelope) {
	if env.Seq != nil {
		for {
			cur := c.lastSeq.Load()
			if *env.Seq <= cur || c.lastSeq.CompareAndSwap(cur, *env.Seq) {
				break
			}
		}
	}
	c.mu.Lock()
	if len(c.frames) < 20000 {
		c.frames = append(c.frames, env)
	}
	c.mu.Unlock()
}

func (c *chatWS) readLoop() {
	defer c.closeOnce.Do(func() { close(c.closed) })
	for {
		_, raw, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		var env wsEnvelope
		if json.Unmarshal(raw, &env) == nil {
			c.pushFrame(env)
		}
	}
}

func (c *chatWS) close() {
	_ = c.conn.Close()
	c.closeOnce.Do(func() { close(c.closed) })
}

func (c *chatWS) sendAction(kind string, body any, id string) (string, error) {
	if id == "" {
		id = "act_" + randHex16()
	}
	b, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	data, _ := json.Marshal(map[string]any{
		"kind": kind,
		"body": json.RawMessage(b),
	})
	env := map[string]any{"v": 1, "t": "chat.action", "id": id, "data": json.RawMessage(data)}
	if err := c.conn.WriteJSON(env); err != nil {
		return "", err
	}
	return id, nil
}

// sendAndWaitAck sends one action with a fresh id and blocks for its chat.ack.
func (c *chatWS) sendAndWaitAck(kind string, body any, timeout time.Duration) (wsAck, error) {
	id := "act_" + randHex16()
	if _, err := c.sendAction(kind, body, id); err != nil {
		return wsAck{}, err
	}
	return c.waitAck(id, timeout)
}

func (c *chatWS) snapshotFrames(fromIdx int) []wsEnvelope {
	c.mu.Lock()
	defer c.mu.Unlock()
	if fromIdx < 0 || fromIdx > len(c.frames) {
		fromIdx = len(c.frames)
	}
	out := make([]wsEnvelope, len(c.frames)-fromIdx)
	copy(out, c.frames[fromIdx:])
	return out
}

func (c *chatWS) frameCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.frames)
}

func (c *chatWS) waitAck(id string, timeout time.Duration) (wsAck, error) {
	deadline := time.Now().Add(timeout)
	seen := 0
	for {
		frames := c.snapshotFrames(0)
		for ; seen < len(frames); seen++ {
			f := frames[seen]
			if f.T == "chat.ack" && f.ID == id {
				var ack wsAck
				if err := json.Unmarshal(f.Data, &ack); err != nil {
					return wsAck{}, err
				}
				return ack, nil
			}
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return wsAck{}, fmt.Errorf("timeout waiting for chat.ack id=%s (lastSeq=%d, closed=%v)", id, c.lastSeq.Load(), c.isClosed())
		}
		select {
		case <-c.closed:
			return wsAck{}, fmt.Errorf("ws closed waiting for ack %s", id)
		case <-time.After(minDur(40*time.Millisecond, rem)):
		}
	}
}

func (c *chatWS) isClosed() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

func (c *chatWS) waitFor(what string, timeout time.Duration, pred func([]wsEnvelope) bool) error {
	deadline := time.Now().Add(timeout)
	for {
		frames := c.snapshotFrames(0)
		if pred(frames) {
			return nil
		}
		if c.isClosed() {
			return fmt.Errorf("ws closed while waiting for %s", what)
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return fmt.Errorf("timeout waiting for %s (lastSeq=%d)", what, c.lastSeq.Load())
		}
		select {
		case <-c.closed:
			return fmt.Errorf("ws closed while waiting for %s", what)
		case <-time.After(minDur(50*time.Millisecond, rem)):
		}
	}
}

// fetchSnapshotViaWS opens a fresh chat WS, requests a forced snapshot, and returns
// the authoritative server snapshot envelope plus hello_ack, then closes.
func fetchSnapshotViaWS(baseURL, sid, clientToken string) (*wsSnapshot, wsHelloAck, uint64, error) {
	cw, _, err := dialChatWS(baseURL, sid, wsDialOpts{
		clientID:  "",
		forceSnap: true,
		timeout:   10 * time.Second,
	})
	if err != nil {
		return nil, wsHelloAck{}, 0, err
	}
	defer cw.close()
	var snapEnv *wsEnvelope
	err = cw.waitFor("chat.snapshot", 10*time.Second, func(frames []wsEnvelope) bool {
		for i := range frames {
			if frames[i].T == "chat.snapshot" {
				e := frames[i]
				snapEnv = &e
				return true
			}
		}
		return false
	})
	if err != nil {
		return nil, cw.hello, 0, err
	}
	var snap wsSnapshot
	if err := json.Unmarshal(snapEnv.Data, &snap); err != nil {
		return nil, cw.hello, 0, err
	}
	var cutSeq uint64
	if snapEnv.Seq != nil {
		cutSeq = *snapEnv.Seq
	}
	return &snap, cw.hello, cutSeq, nil
}

func minDur(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

// ---------------------------------------------------------------------------
// HTTP helpers for chat REST routes.
// ---------------------------------------------------------------------------

type chatHTTPResult struct {
	Status int
	Body   []byte
	Header http.Header
}

func (r chatHTTPResult) isAck() bool {
	var env struct {
		T string `json:"t"`
	}
	_ = json.Unmarshal(r.Body, &env)
	return env.T == "chat.ack"
}

func (r chatHTTPResult) ack() wsAck {
	var env struct {
		ID   string          `json:"id"`
		Data json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &env)
	var a wsAck
	_ = json.Unmarshal(env.Data, &a)
	return a
}

func (r chatHTTPResult) errorCode() string {
	if r.isAck() {
		return r.ack().Code
	}
	var obj struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Code string `json:"code"`
	}
	_ = json.Unmarshal(r.Body, &obj)
	if obj.Error.Code != "" {
		return obj.Error.Code
	}
	return obj.Code
}

type httpActionOpts struct {
	method     string
	token      string
	headers    http.Header
	cookies    []*http.Cookie
	bearerAuth string
	timeout    time.Duration
}

func doHTTPRequest(baseURL, method, path string, body []byte, headers http.Header, cookies []*http.Cookie, timeout time.Duration) (chatHTTPResult, error) {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	u := strings.TrimRight(baseURL, "/") + path
	req, err := http.NewRequest(method, u, bytes.NewReader(body))
	if err != nil {
		return chatHTTPResult{}, err
	}
	for k, vs := range headers {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	tr := &http.Transport{Proxy: nil}
	defer tr.CloseIdleConnections()
	cl := &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := cl.Do(req)
	if err != nil {
		return chatHTTPResult{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return chatHTTPResult{}, err
	}
	return chatHTTPResult{Status: resp.StatusCode, Body: b, Header: resp.Header}, nil
}

func postChatAction(baseURL, sid, kind string, bodyObj any, opts httpActionOpts) (chatHTTPResult, error) {
	actionID := "act_" + randHex16()
	payload := map[string]any{
		"v":    1,
		"t":    "chat.action",
		"id":   actionID,
		"data": map[string]any{"kind": kind, "body": bodyObj},
	}
	if kind == "chat.resync" {
		payload["t"] = "chat.resync"
		delete(payload, "id")
		payload["data"] = bodyObj
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return chatHTTPResult{}, err
	}
	p := "/chat/actions?s=" + url.QueryEscape(sid)
	h := http.Header{"Content-Type": []string{"application/json"}}
	for k, vs := range opts.headers {
		for _, v := range vs {
			h.Add(k, v)
		}
	}
	if opts.token != "" {
		h.Set("X-Goa-Client-Token", opts.token)
	}
	if opts.bearerAuth != "" {
		h.Set("Authorization", "Bearer "+opts.bearerAuth)
	}
	return doHTTPRequest(baseURL, http.MethodPost, p, raw, h, opts.cookies, opts.timeout)
}

// ---------------------------------------------------------------------------
// TCP proxy for reconnect tests (forwards to upstream, drops live conns on demand).
// ---------------------------------------------------------------------------

type tcpProxy struct {
	ln     net.Listener
	upAddr string

	mu        sync.Mutex
	conns     map[net.Conn]struct{}
	closed    bool
	blocked   bool
	pauseCh   chan struct{}
	done      chan struct{}
	upRcvBuf  int
	closeOnce sync.Once
}

func startTCPProxy(upstreamBaseURL string) (*tcpProxy, error) {
	u, err := url.Parse(upstreamBaseURL)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &tcpProxy{ln: ln, upAddr: u.Host, conns: make(map[net.Conn]struct{}), done: make(chan struct{})}
	go p.acceptLoop()
	return p, nil
}

func (p *tcpProxy) baseURL() string { return "http://" + p.ln.Addr().String() }

func (p *tcpProxy) acceptLoop() {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			_ = c.Close()
			return
		}
		if p.blocked {
			p.mu.Unlock()
			_ = c.Close()
			continue
		}
		p.conns[c] = struct{}{}
		p.mu.Unlock()
		up, err := p.dialUpstream()
		if err != nil {
			c.Close()
			continue
		}
		p.mu.Lock()
		if p.closed || p.blocked {
			p.mu.Unlock()
			_ = c.Close()
			_ = up.Close()
			continue
		}
		p.conns[up] = struct{}{}
		p.mu.Unlock()
		go p.pipe(c, up)
		go p.pipeFromUpstream(up, c)
	}
}

// setUpstreamRecvBufBytes pins upstream socket SO_RCVBUF before connect for new
// proxied connections (0 keeps OS default). Small pre-connect SO_RCVBUF disables
// receive window auto-tuning so pausing upstream reads creates real backpressure.
func (p *tcpProxy) setUpstreamRecvBufBytes(n int) {
	p.mu.Lock()
	p.upRcvBuf = n
	p.mu.Unlock()
}

func (p *tcpProxy) dialUpstream() (net.Conn, error) {
	p.mu.Lock()
	upRcv := p.upRcvBuf
	p.mu.Unlock()
	d := net.Dialer{Timeout: 5 * time.Second}
	if upRcv > 0 {
		d.Control = func(network, address string, c syscall.RawConn) error {
			var serr error
			if err := c.Control(func(fd uintptr) {
				serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, upRcv)
			}); err != nil {
				return err
			}
			return serr
		}
	}
	return d.Dial("tcp", p.upAddr)
}

// pipeFromUpstream copies upstream -> client while honoring setPaused(true):
// when paused it stops reading from upstream so server socket writes back up,
// creating deterministic socket backpressure on established connections.
func (p *tcpProxy) pipeFromUpstream(src, dst net.Conn) {
	defer func() {
		src.Close()
		dst.Close()
		p.mu.Lock()
		delete(p.conns, src)
		delete(p.conns, dst)
		p.mu.Unlock()
	}()
	buf := make([]byte, 32*1024)
	for {
		p.mu.Lock()
		pch := p.pauseCh
		p.mu.Unlock()
		if pch != nil {
			select {
			case <-pch:
			case <-p.done:
				return
			}
		}
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// setPaused pauses/resumes upstream->client forwarding without closing sockets.
func (p *tcpProxy) setPaused(paused bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if paused {
		if p.pauseCh == nil {
			p.pauseCh = make(chan struct{})
		}
		return
	}
	if p.pauseCh != nil {
		close(p.pauseCh)
		p.pauseCh = nil
	}
}

func (p *tcpProxy) pipe(src, dst net.Conn) {
	defer func() {
		src.Close()
		dst.Close()
		p.mu.Lock()
		delete(p.conns, src)
		delete(p.conns, dst)
		p.mu.Unlock()
	}()
	_, _ = io.Copy(dst, bufio.NewReaderSize(src, 32*1024))
}

func (p *tcpProxy) closeAllConns() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for c := range p.conns {
		_ = c.Close()
		delete(p.conns, c)
		n++
	}
	return n
}

// setBlocked toggles refusing all new proxied connections (and drops live ones
// when blocking) so a browser stays deterministically offline during tests.
func (p *tcpProxy) setBlocked(b bool) {
	p.mu.Lock()
	p.blocked = b
	p.mu.Unlock()
	if b {
		p.closeAllConns()
	}
}

func (p *tcpProxy) close() {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		close(p.done)
		p.mu.Unlock()
		_ = p.ln.Close()
		p.closeAllConns()
	})
}
