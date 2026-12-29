// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package attach

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pijalu/goa/internal/webui"
)

// DetachKey is the Ctrl+] byte sequence reserved alongside local Ctrl+C for
// detaching `goa attach` from the remote session: the session keeps running
// on the server, the terminal is restored, and attach exits with code 0.
// Both chords are kept by the client and never forwarded to the session.
const DetachKey = "\x1d"

// Options configures an attach session.
type Options struct {
	// Server is the `goa server` base URL ("http://127.0.0.1:8080"; a bare
	// host:port is accepted and defaulted to http).
	Server string
	// Session is the session id to attach to. Empty means "ask the server":
	// a supervisor (or single-session server) resolves it via /connect (when
	// Path is set) or /healthz.
	Session string
	// Path is a project directory to open on a multi-project server. Empty
	// attaches to an existing session as-is.
	Path string
	// Plane names the rendering plane to request ("cells" for a native
	// terminal). The server's default answers a client that names none.
	Plane string
	// Token is the bearer token for --server-auth=token.
	Token string
	// User and Password are the --server-auth=basic credentials.
	User, Password string
	// ReconnectDelay is the first sleep between reconnect attempts; zero
	// uses the production default (it doubles up to a 5s cap). Exposed for
	// tests.
	ReconnectDelay time.Duration
}

// Terminal is the local half of an attach session: everything a real TTY
// needs to offer. *tui.ProcessTerminal in attach mode implements it — raw
// mode, key debouncing and bracketed-paste assembly producing standard VT
// bytes, which are the bytes a local session would read.
type Terminal interface {
	Start(onInput func(string), onResize func())
	Stop()
	Size() (cols, rows int)
	WriteString(s string)
}

// SessionEnded reports an intentional end: the server told the client the
// session is over. Distinct from a transport error so Run stops retrying.
type SessionEnded struct{ Reason string }

func (e *SessionEnded) Error() string { return "session ended: " + e.Reason }

func asSessionEnded(err error) *SessionEnded {
	if e, ok := err.(*SessionEnded); ok {
		return e
	}
	return nil
}

// pendingInputLimit bounds keystrokes buffered while the socket is down, the
// same bound the server's virtual terminal keeps for a not-yet-wired engine:
// a bounded hold loses the overflow instead of growing without end.
const pendingInputLimit = 4096

// Client drives one attach session: it owns the socket, the screen and the
// local terminal wiring. The terminal is started once for the client's
// lifetime (a re-Start per reconnect would stack raw-mode stdin readers);
// reconnects re-attach the socket and repaint the screen only.
type Client struct {
	opts   Options
	term   Terminal
	screen *Screen

	// conn is the live socket; nil while disconnected. Swapped atomically so
	// finish can close it without waiting on the writer's mutex: a write
	// stalled on a half-dead socket holds wmu for up to its whole write
	// deadline, and a detach that waited on it froze the exit for seconds
	// (issue 4). wmu remains only to serialize WriteMessage calls, which
	// gorilla requires to be single-flight; Close is safe concurrently.
	wmu  sync.Mutex
	conn atomic.Pointer[websocket.Conn]

	// sends carries non-input outbound documents (resize, hello) to the writer
	// goroutine; bounded like every other queue on this path.
	sends chan []byte
	// inputWake signals writeLoop that pendingInput has queued input (or that
	// a fresh socket arrived). Capacity 1: tokens are hints only; pendingInput
	// under pmu is the source of truth.
	inputWake chan struct{}
	// pendingInput holds queued input events — each element is one MsgInput
	// payload so key/escape/paste boundaries stay intact on the server. Held
	// bounded by pendingInputLimit total bytes while disconnected; while a
	// socket is live writeLoop drains it continuously. Guarded by pmu.
	pmu          sync.Mutex
	pendingInput []string
	pendingBytes int

	// done is closed when the session is over (bye, detach, or cancelled
	// context): the writer goroutine exits, and the read loop's transport
	// errors stop being errors.
	done chan struct{}
	// detached marks an intentional user exit so Run can distinguish it from
	// a socket failure worth retrying. Atomic: finish runs on the input
	// goroutine while Run's retry loop reads it.
	detached atomic.Bool

	// base is the server's http(s) base URL, resolved once.
	base string
	// session is the id the socket attaches to; a rotation control updates
	// it so a reconnect lands on the session's new id.
	session string
	// lastSeq is the revision the screen holds — the reconnect hello's hint.
	lastSeq uint64
	// screenStarted is set once attachAndServe has run screen.Start() so
	// Run's exit defer only tears down a screen that was actually painted
	// (never painting resets on a handshake that failed before first paint).
	screenStarted atomic.Bool
	// readOnly is set when the server granted a viewer attachment.
	readOnly bool
}

// Run attaches and serves until the session ends (server bye), the user
// detaches (Ctrl+C or Ctrl+]), or ctx is cancelled. Screen and terminal are
// restored on every exit path (screen first, then raw-mode/protocol teardown).
func Run(ctx context.Context, opts Options, term Terminal) error {
	c, err := newClient(opts, term)
	if err != nil {
		return err
	}
	defer c.term.Stop()
	// Registered after term.Stop so LIFO runs screen.Stop() BEFORE term.Stop()
	// whenever the screen was started: DECSTBM/SGR/caret/auto-wrap reset while
	// VT output is active, then keyboard protocols and cooked mode restore.
	defer func() {
		if c.screenStarted.Load() {
			c.screen.Stop()
		}
	}()

	// Cancellation must reach the blocking read: closing the socket is what
	// unblocks it.
	go func() {
		<-ctx.Done()
		c.finish(ctx.Err())
	}()

	// The local keyboard is wired once. Pastes are routed to handleLocalPaste
	// when the terminal supports SetPasteHandler (*tui.ProcessTerminal does)
	// so literal 0x03 inside pasted text is not mistaken for Ctrl+C; terminals
	// without it deliver all events through handleLocalInput.
	if pt, ok := term.(interface{ SetPasteHandler(func(string)) }); ok {
		pt.SetPasteHandler(c.handleLocalPaste)
	}
	term.Start(c.handleLocalInput, func() {
		c.sendResize()
	})

	return c.serve(ctx)
}

// newClient resolves the session to attach, builds the screen at the local
// geometry and starts the writer goroutine.
func newClient(opts Options, term Terminal) (*Client, error) {
	c := &Client{
		opts:      opts,
		term:      term,
		sends:     make(chan []byte, 64),
		inputWake: make(chan struct{}, 1),
		done:      make(chan struct{}),
		session:   opts.Session,
	}
	base, err := baseURL(opts.Server)
	if err != nil {
		return nil, err
	}
	c.base = base
	if c.session == "" {
		// No session named: ask the server. A multi-project supervisor
		// resolves Path into (or reuses) a session; a single-session server
		// answers /healthz with the live session id.
		c.session, err = resolveSession(base, opts)
		if err != nil {
			return nil, err
		}
	}
	cols, rows := term.Size()
	c.screen = NewScreen(term, cols, rows)
	go c.writeLoop()
	return c, nil
}

// serve runs the attach-retry loop: one attach at a time, reconnecting on
// transport failures with backoff. Handshake refusals, goodbyes, detaches
// and cancellation all end the loop with their own answer.
func (c *Client) serve(ctx context.Context) error {
	delay := c.opts.ReconnectDelay
	if delay <= 0 {
		delay = 250 * time.Millisecond
	}
	for {
		err := c.attachAndServe(ctx, c.base)
		if end := asSessionEnded(err); end != nil {
			return end
		}
		if err == nil || c.detached.Load() {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if asHandshakeError(err) != nil {
			// The upgrade itself was refused (credentials, capacity,
			// unknown session). Retrying cannot heal a refusal: report it.
			return err
		}
		// The socket died mid-session; the session keeps running server-side
		// — that is the point of attach. Say so (stderr is not the screen:
		// raw mode leaves it alone) and re-attach.
		fmt.Fprintf(os.Stderr, "goa attach: connection lost (%v) — reconnecting…\n", err)
		if err := sleepCtx(ctx, delay); err != nil {
			return err
		}
		delay = backoff(delay)
	}
}

// sleepCtx waits for d, reporting cancellation.
func sleepCtx(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// backoffCap bounds the reconnect delay.
const backoffCap = 5 * time.Second

// backoff doubles the reconnect delay up to the cap.
func backoff(d time.Duration) time.Duration {
	d *= 2
	if d > backoffCap {
		return backoffCap
	}
	return d
}

// finish ends the session: idempotent, safe from any goroutine. reason ==
// nil means an intentional local exit (detach). Closing the live socket is
// what unblocks the read loop — a closed done channel alone would leave it
// in ReadMessage until the server spoke again. The close must not wait on
// the writer's mutex: a stalled socket write holds it for up to the write
// deadline, and detach (Ctrl+] or signal) has to feel instant (issue 4).
// websocket Close is documented safe alongside a concurrent write.
// pendingInput is cleared atomically with closing done under pmu so no
// producer or failed-write requeue can add input back after teardown.
func (c *Client) finish(reason error) {
	if reason == nil {
		c.detached.Store(true)
	}
	c.pmu.Lock()
	select {
	case <-c.done:
	default:
		close(c.done)
	}
	c.pendingInput = nil
	c.pendingBytes = 0
	c.pmu.Unlock()

	if prev := c.conn.Swap(nil); prev != nil {
		_ = prev.Close()
	}
}

// writeLoop owns every socket write for the client's lifetime. Non-input
// documents travel through sends; input events travel through pendingInput
// drained here so bursts beyond sends capacity never strand while connected.
func (c *Client) writeLoop() {
	for {
		c.flushPendingInput()
		select {
		case <-c.done:
			return
		case data := <-c.sends:
			c.writeOutbound(data)
		case <-c.inputWake:
		}
	}
}

// writeOutbound writes one already-marshaled non-input document on the live
// socket (if any) under the single-flight writer mutex.
func (c *Client) writeOutbound(data []byte) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if conn := c.conn.Load(); conn != nil {
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if conn.WriteMessage(websocket.TextMessage, data) != nil {
			_ = conn.Close()
		}
	}
}

// attachAndServe dials, renders until the socket dies, and reports why it
// ended. A SessionEnded return stops Run's retry loop.
func (c *Client) attachAndServe(ctx context.Context, base string) (err error) {
	conn, err := c.dial(ctx, base)
	if err != nil {
		return err
	}
	c.conn.Store(conn)

	defer func() {
		// Clear only our own socket: a reconnect attempt of the next loop
		// iteration may already have stored a newer one.
		c.conn.CompareAndSwap(conn, nil)
		_ = conn.Close()
	}()

	// Repaint from the authoritative snapshot; announce what we hold so a
	// reconnect that lost nothing is answered with silence instead of a
	// second full paint. The server sends its attach frame right after the
	// upgrade regardless — the hello decides whether a resync follows.
	c.screen.Start()
	c.screenStarted.Store(true)
	c.sendResize()
	_ = c.queue(map[string]any{"t": webui.MsgHello, "since": c.lastSeq})
	c.replayPending()

	return c.readLoop(conn)
}

// readLoop decodes server messages until the socket dies or the session
// ends. It is the only goroutine touching the screen. Frames render the
// moment they arrive; a transcript batch arrives as the NEXT message and is
// applied by Screen.Scrollback (scroll the physical screen, repaint the rows
// the scroll moved).
func (c *Client) readLoop(conn *websocket.Conn) error {
	codec := webui.NewFrameCodec()
	for {
		// The conn arrives as a parameter, not through the field: finish
		// nils the field from another goroutine while this read blocks, and
		// closing the socket (not re-reading the field) is what unblocks it.
		_, data, err := conn.ReadMessage()
		if err != nil {
			if c.isDone() {
				return nil // detach or context: not an error
			}
			return err
		}
		if err := c.dispatch(codec, data); err != nil {
			return err
		}
	}
}

// dispatch routes one server message. A bye returns the session's end (the
// caller stops reading); every other message is answered inline.
func (c *Client) dispatch(codec *webui.FrameCodec, data []byte) error {
	var probe struct {
		T string `json:"t"`
	}
	if json.Unmarshal(data, &probe) != nil {
		return nil
	}
	switch probe.T {
	case webui.MsgFrame:
		c.onFrame(codec, data)
	case webui.MsgScrollback:
		c.onScrollback(codec, data)
	case webui.MsgControl, webui.CtrlBye, webui.CtrlReadOnly, webui.CtrlSessionRotated:
		return c.onControl(codec, data)
	}
	return nil
}

// onFrame renders one frame and remembers its revision (the reconnect
// hello's hint).
func (c *Client) onFrame(codec *webui.FrameCodec, data []byte) {
	f, err := codec.DecodeFrame(data)
	if err != nil || f == nil {
		return
	}
	c.lastSeq = f.Seq
	c.render(f)
}

// onScrollback applies the transcript batch that rode the last frame.
func (c *Client) onScrollback(codec *webui.FrameCodec, data []byte) {
	_, batch, err := codec.DecodeScrollback(data)
	if err != nil {
		return
	}
	c.screen.Scrollback(batch)
}

// onControl applies one control message; a bye returns the session's end.
func (c *Client) onControl(codec *webui.FrameCodec, data []byte) error {
	ctrl, err := codec.DecodeControl(data)
	if err != nil {
		return nil
	}
	if end := c.control(ctrl); end != nil {
		c.finish(end)
		return end
	}
	return nil
}

// render hands one frame to the screen. A read-only attachment is not ours
// to draw on: the viewer notice rides the window title instead.
func (c *Client) render(f *webui.Frame) {
	if c.readOnly {
		c.screen.setTitle("goa attach [read-only] — " + f.Title)
		return
	}
	c.screen.Frame(f, nil)
}

// control applies one control message; a bye ends the session.
func (c *Client) control(ctrl webui.Control) error {
	switch ctrl.Kind {
	case webui.CtrlBye:
		return &SessionEnded{Reason: ctrl.Text}
	case webui.CtrlReadOnly:
		c.readOnly = true
		c.screen.setTitle("goa attach [read-only]")
	case webui.CtrlSessionRotated:
		if ctrl.Session != "" {
			c.session = ctrl.Session
		}
	}
	return nil
}

// sendInput queues one decoded input event (key sequence, control byte, or
// assembled paste). Events are never merged: each becomes its own MsgInput
// frame on the wire, so escape sequences and paste payloads reach the server
// intact. While a socket is live writeLoop drains the queue continuously (no
// sends-channel cap overflow black hole); while disconnected the hold is
// bounded to pendingInputLimit bytes so a long offline stretch cannot grow
// memory without end.
func (c *Client) sendInput(in string) {
	if in == "" {
		return
	}
	c.pmu.Lock()
	if c.isDone() {
		c.pmu.Unlock()
		return
	}
	if c.conn.Load() == nil {
		room := pendingInputLimit - c.pendingBytes
		if room <= 0 {
			c.pmu.Unlock()
			return
		}
		if len(in) > room {
			in = in[:room]
		}
	}
	if in != "" {
		c.pendingInput = append(c.pendingInput, in)
		c.pendingBytes += len(in)
	}
	c.pmu.Unlock()
	c.signalInputWake()
}

// signalInputWake hints writeLoop that input is queued (non-blocking, safe on
// a nil channel in tests that build Client literals without a writer).
func (c *Client) signalInputWake() {
	select {
	case c.inputWake <- struct{}{}:
	default:
	}
}

// drainInputWake consumes queued wake tokens before inspecting pendingInput.
func (c *Client) drainInputWake() {
	for {
		select {
		case <-c.inputWake:
		default:
			return
		}
	}
}

// replayPending wakes the writer to flush keystrokes held while disconnected,
// oldest first. Held bytes leave pendingInput for the socket when written; on
// a failed write the unwritten remainder is put back for the next reconnect.
func (c *Client) replayPending() {
	c.signalInputWake()
}

// flushPendingInput drains queued input events to the live socket in FIFO
// order. Called only by writeLoop, keeping input strictly ordered and single-
// flight on the socket via wmu. pmu is never held across network I/O, so
// sendInput and finish never block on a slow socket write.
func (c *Client) flushPendingInput() {
	c.drainInputWake()
	for !c.isDone() {
		conn := c.conn.Load()
		if conn == nil {
			return
		}
		c.pmu.Lock()
		if len(c.pendingInput) == 0 {
			c.pmu.Unlock()
			return
		}
		batch := append([]string(nil), c.pendingInput...)
		c.pendingInput = nil
		c.pendingBytes = 0
		c.pmu.Unlock()

		if sent := c.writeInputBatch(conn, batch); sent < len(batch) {
			c.requeueInputFront(batch[sent:])
			// Drop the broken socket so the unwritten tail waits for the next
			// attach (CompareAndSwap never clobbers a newer socket).
			c.conn.CompareAndSwap(conn, nil)
			_ = conn.Close()
			return
		}
	}
}

// writeInputBatch marshals and writes batch frames oldest-first, returning
// how many frames the socket accepted before any write error.
func (c *Client) writeInputBatch(conn *websocket.Conn, batch []string) int {
	for i, ev := range batch {
		if c.isDone() {
			return i
		}
		data, err := json.Marshal(map[string]any{"t": webui.MsgInput, "data": ev})
		if err != nil {
			continue // strings always marshal cleanly
		}
		c.wmu.Lock()
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		err = conn.WriteMessage(websocket.TextMessage, data)
		c.wmu.Unlock()
		if err != nil {
			return i
		}
	}
	return len(batch)
}

// requeueInputFront returns unsent frames to the front of pendingInput (ahead
// of anything typed while the batch was being written), unless the client has
// already finished and deliberately dropped pending input.
func (c *Client) requeueInputFront(rem []string) {
	if len(rem) == 0 {
		return
	}
	c.pmu.Lock()
	defer c.pmu.Unlock()
	if c.isDone() {
		return
	}
	merged := make([]string, 0, len(rem)+len(c.pendingInput))
	merged = append(merged, rem...)
	merged = append(merged, c.pendingInput...)
	c.pendingInput = merged
	extra := 0
	for _, s := range rem {
		extra += len(s)
	}
	c.pendingBytes += extra
}

// sendResize reports the local geometry to the server.
func (c *Client) sendResize() {
	cols, rows := c.term.Size()
	_ = c.queue(map[string]any{"t": webui.MsgResize, "cols": cols, "rows": rows})
}

// HandshakeError reports that the server refused the upgrade itself — bad
// credentials, viewer limit, unknown session. Unlike a transport drop it is
// final: no reconnect can heal a refusal.
type HandshakeError struct {
	URL    string
	Status int
}

func (e *HandshakeError) Error() string {
	return fmt.Sprintf("connect %s: refused (status %d)", e.URL, e.Status)
}

func asHandshakeError(err error) *HandshakeError {
	if e, ok := err.(*HandshakeError); ok {
		return e
	}
	return nil
}

// dial opens the WebSocket, presenting the credentials and the plane request.
// The local geometry rides the URL: the server composes the attach frame
// AFTER applying it, so the very first paint is already at the terminal's
// true size and the caret lands where the server meant it (issue 7) — a
// frame composed at the server's stale geometry painted a wrong-size screen
// until the post-upgrade resize round-trip corrected it.
func (c *Client) dial(ctx context.Context, base string) (*websocket.Conn, error) {
	wsURL := wsScheme(base) + "/ws?s=" + url.QueryEscape(c.session) + "&plane=" + url.QueryEscape(c.opts.Plane)
	if cols, rows := c.term.Size(); cols > 0 && rows > 0 {
		wsURL += "&cols=" + strconv.Itoa(cols) + "&rows=" + strconv.Itoa(rows)
	}
	hdr := http.Header{}
	c.opts.addAuth(hdr)
	d := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	conn, resp, err := d.DialContext(ctx, wsURL, hdr)
	if err != nil {
		if resp != nil {
			return nil, &HandshakeError{URL: wsURL, Status: resp.StatusCode}
		}
		return nil, fmt.Errorf("connect %s: %w", wsURL, err)
	}
	return conn, nil
}

// queue marshals and hands one outbound document to the writer goroutine. It
// drops rather than blocks: the read loop's error path is what notices a
// dead socket.
func (c *Client) queue(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	select {
	case <-c.done:
		return websocket.ErrCloseSent
	default:
	}
	select {
	case c.sends <- data:
		return nil
	default:
		return fmt.Errorf("send queue full")
	}
}

func (c *Client) isDone() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}
