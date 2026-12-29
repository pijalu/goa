// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package attach

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pijalu/goa/internal/webui"
)

// sizedTestTerm is a minimal Terminal whose geometry tests can change.
type sizedTestTerm struct {
	mu       sync.Mutex
	cols     int
	rows     int
	onResize func()
}

func (t *sizedTestTerm) Start(_ func(string), onResize func()) {
	t.mu.Lock()
	t.onResize = onResize
	t.mu.Unlock()
}
func (t *sizedTestTerm) Stop() {}
func (t *sizedTestTerm) Size() (int, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cols, t.rows
}
func (t *sizedTestTerm) WriteString(string) {}
func (t *sizedTestTerm) setSize(cols, rows int) {
	t.mu.Lock()
	t.cols, t.rows = cols, rows
	t.mu.Unlock()
}

type resizeMsg struct {
	T    string `json:"t"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

type dialObservation struct {
	query    url.Values
	messages []resizeMsg
}

// TestAttachClientNoRedundantHelloOrResizeAfterDial verifies the wire client
// relies on URL geometry + server's initial AttachFrame and sends neither a
// connect-time hello nor a duplicate resize right after dial.
func TestAttachClientNoRedundantHelloOrResizeAfterDial(t *testing.T) {
	obsCh := make(chan dialObservation, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		observeConnectWindow(w, r, 250*time.Millisecond, obsCh)
	}))
	defer ts.Close()

	term := newEmuTerminal(40, 8)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{Server: ts.URL, Session: "sess-1", Plane: "cells"}, term)
	}()

	obs := readDialObservation(t, obsCh)
	cancel()
	waitRunExit(t, done)
	assertCleanDialObservation(t, obs)
}

func observeConnectWindow(w http.ResponseWriter, r *http.Request, window time.Duration, obsCh chan<- dialObservation) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	codec := webui.NewFrameCodec()
	fb, _ := codec.EncodeFrame(&webui.Frame{
		Seq: 10, Cols: 40, Rows: 8, Full: true,
		Patches: []webui.RowPatch{{Row: 0, Runs: plainRuns("handshake-snap")}},
	})
	_ = conn.WriteMessage(websocket.TextMessage, fb)

	obs := dialObservation{query: r.URL.Query()}
	_ = conn.SetReadDeadline(time.Now().Add(window))
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			break
		}
		var m resizeMsg
		if json.Unmarshal(data, &m) == nil {
			obs.messages = append(obs.messages, m)
		}
	}
	obsCh <- obs
}

func readDialObservation(t *testing.T, obsCh <-chan dialObservation) dialObservation {
	t.Helper()
	select {
	case obs := <-obsCh:
		return obs
	case <-time.After(3 * time.Second):
		t.Fatal("server never observed post-dial window")
		return dialObservation{}
	}
}

func waitRunExit(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not stop on cancel")
	}
}

func assertCleanDialObservation(t *testing.T, obs dialObservation) {
	t.Helper()
	if got := obs.query.Get("cols"); got != "40" {
		t.Errorf("URL cols = %q, want 40", got)
	}
	if got := obs.query.Get("rows"); got != "8" {
		t.Errorf("URL rows = %q, want 8", got)
	}
	for _, m := range obs.messages {
		if m.T == webui.MsgHello || m.T == webui.MsgResize {
			t.Errorf("redundant post-dial message sent: %+v (want neither hello nor resize)", m)
		}
	}
}

// TestAttachClientResizeDedupesUnchangedGeometry pins slot coalescing and
// last-sent geometry deduplication for SIGWINCH callbacks.
func TestAttachClientResizeDedupesUnchangedGeometry(t *testing.T) {
	term := &sizedTestTerm{cols: 40, rows: 8}
	c := &Client{
		term:  term,
		sends: make(chan []byte, 64),
		done:  make(chan struct{}),
		// resizeWake nil → synchronous queue into sends for unit testing.
	}
	c.noteDialGeometry(40, 8)

	c.sendResize()
	if len(c.sends) != 0 {
		t.Fatalf("unchanged geometry queued %d resize messages, want 0", len(c.sends))
	}

	term.setSize(50, 12)
	c.sendResize()
	if len(c.sends) != 1 {
		t.Fatalf("changed geometry queued %d messages, want 1", len(c.sends))
	}
	var m resizeMsg
	_ = json.Unmarshal(<-c.sends, &m)
	if m.T != webui.MsgResize || m.Cols != 50 || m.Rows != 12 {
		t.Fatalf("resize message = %+v, want resize 50x12", m)
	}

	c.sendResize()
	if len(c.sends) != 0 {
		t.Fatalf("repeated unchanged geometry queued a duplicate resize")
	}

	assertResizeSlotCoalescesLatest(t)
}

func assertResizeSlotCoalescesLatest(t *testing.T) {
	t.Helper()
	term := &sizedTestTerm{cols: 40, rows: 8}
	c2 := &Client{term: term, resizeWake: make(chan struct{}, 1), done: make(chan struct{})}
	c2.noteDialGeometry(40, 8)
	for _, sz := range [][2]int{{41, 9}, {42, 10}, {43, 11}, {44, 12}} {
		term.setSize(sz[0], sz[1])
		c2.sendResize()
	}
	if len(c2.resizeWake) != 1 {
		t.Errorf("coalesced SIGWINCH burst produced %d wake tokens, want 1", len(c2.resizeWake))
	}
	c2.rmu.Lock()
	pending, pc, pr := c2.resizePending, c2.pendCols, c2.pendRows
	c2.rmu.Unlock()
	if !pending || pc != 44 || pr != 12 {
		t.Errorf("pending slot = (%v, %d, %d), want (true, 44, 12)", pending, pc, pr)
	}
}

// wsResizeRecorder records resize messages a server socket receives.
type wsResizeRecorder struct {
	mu     sync.Mutex
	sizes  [][2]int
	notify chan struct{}
}

func newWSResizeRecorder() *wsResizeRecorder {
	return &wsResizeRecorder{notify: make(chan struct{}, 256)}
}

func (r *wsResizeRecorder) add(cols, rows int) {
	r.mu.Lock()
	r.sizes = append(r.sizes, [2]int{cols, rows})
	r.mu.Unlock()
	select {
	case r.notify <- struct{}{}:
	default:
	}
}

func (r *wsResizeRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sizes)
}

func (r *wsResizeRecorder) hasSize(cols, rows int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, sz := range r.sizes {
		if sz[0] == cols && sz[1] == rows {
			return true
		}
	}
	return false
}

func (r *wsResizeRecorder) snapshot() [][2]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][2]int(nil), r.sizes...)
}

func (r *wsResizeRecorder) waitForSize(cols, rows int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) && !r.hasSize(cols, rows) {
		waitOnNotify(r.notify, 20*time.Millisecond)
	}
	return r.hasSize(cols, rows)
}

func (r *wsResizeRecorder) waitQuiet(window time.Duration) {
	deadline := time.Now().Add(window)
	for time.Now().Before(deadline) {
		waitOnNotify(r.notify, 10*time.Millisecond)
	}
}

func waitOnNotify(ch <-chan struct{}, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
	}
}

// TestAttachClientWriterCoalescesSIGWINCHBurst drives writeLoop with real
// socket writes stalled behind wmu to prove rapid SIGWINCH storms collapse and
// unchanged follow-up SIGWINCHes send nothing more.
func TestAttachClientWriterCoalescesSIGWINCHBurst(t *testing.T) {
	rec := newWSResizeRecorder()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveResizeCountingSocket(w, r, rec)
	}))
	defer ts.Close()

	term := &sizedTestTerm{cols: 40, rows: 8}
	c, err := newClient(Options{Server: ts.URL, Session: "sess-1", Plane: "cells"}, term)
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	defer c.finish(nil)
	conn, err := c.dial(context.Background(), c.base)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	c.conn.Store(conn)

	stallWriterDuringResizeBurst(c, term)
	if !rec.waitForSize(45, 13, 3*time.Second) {
		t.Fatalf("final coalesced geometry 45x13 never reached server: sizes=%v", rec.snapshot())
	}
	rec.waitQuiet(150 * time.Millisecond)
	afterBurst := rec.count()
	if afterBurst == 0 || afterBurst > 3 {
		t.Errorf("6-size + repeat SIGWINCH burst produced %d resize messages on wire, want 1..3", afterBurst)
	}

	term.setSize(45, 13)
	c.sendResize()
	time.Sleep(100 * time.Millisecond)
	if got := rec.count(); got != afterBurst {
		t.Errorf("unchanged SIGWINCH after settled resize sent %d extra resize messages", got-afterBurst)
	}
}

func serveResizeCountingSocket(w http.ResponseWriter, r *http.Request, rec *wsResizeRecorder) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	codec := webui.NewFrameCodec()
	fb, _ := codec.EncodeFrame(&webui.Frame{Seq: 1, Cols: 40, Rows: 8, Full: true})
	_ = conn.WriteMessage(websocket.TextMessage, fb)
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var m resizeMsg
		if json.Unmarshal(data, &m) == nil && m.T == webui.MsgResize {
			rec.add(m.Cols, m.Rows)
		}
	}
}

func stallWriterDuringResizeBurst(c *Client, term *sizedTestTerm) {
	c.wmu.Lock()
	for _, sz := range [][2]int{{41, 9}, {42, 10}, {43, 11}, {44, 12}, {45, 13}} {
		term.setSize(sz[0], sz[1])
		c.sendResize()
	}
	for i := 0; i < 5; i++ {
		c.sendResize() // repeated 45x13
	}
	time.Sleep(20 * time.Millisecond)
	c.wmu.Unlock()
}

// gapHealWire wires a real WebSocket to a real webui.Server and dispatches
// server messages through a real attach Client on the test goroutine.
type gapHealWire struct {
	t        *testing.T
	c        *Client
	conn     *websocket.Conn
	codec    *webui.FrameCodec
	incoming chan []byte
	vt       *webui.VirtualTerminal
	term     *emuTerminal
}

func newGapHealWire(t *testing.T, vt *webui.VirtualTerminal, tsURL string) *gapHealWire {
	t.Helper()
	term := newEmuTerminal(40, 8)
	c, err := newClient(Options{Server: tsURL, Session: "sess-1", Plane: "cells"}, term)
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	conn, err := c.dial(context.Background(), c.base)
	if err != nil {
		c.finish(nil)
		t.Fatalf("dial: %v", err)
	}
	c.conn.Store(conn)
	c.screen = NewScreen(term, 40, 8)
	c.screen.Start()
	c.resetStreamState()

	g := &gapHealWire{
		t: t, c: c, conn: conn, codec: webui.NewFrameCodec(),
		incoming: make(chan []byte, 512), vt: vt, term: term,
	}
	go g.readPump(conn)
	return g
}

func (g *gapHealWire) close() {
	g.c.finish(nil)
	_ = g.conn.Close()
}

func (g *gapHealWire) readPump(conn *websocket.Conn) {
	defer close(g.incoming)
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		g.incoming <- data
	}
}

func (g *gapHealWire) visible() string {
	g.term.mu.Lock()
	defer g.term.mu.Unlock()
	return emuVisibleJoined(g.term.emu)
}

func (g *gapHealWire) agreesGrid() bool {
	g.term.mu.Lock()
	defer g.term.mu.Unlock()
	return emuAgreesGrid(g.term.emu, g.vt.Grid())
}

func (g *gapHealWire) lastSeqIsBeyond(seq uint64) bool { return g.c.lastSeq > seq }

func (g *gapHealWire) lastSeqNonZero() bool { return g.c.lastSeq != 0 }

func (g *gapHealWire) hasText(s string) func() bool {
	return func() bool { return strings.Contains(g.visible(), s) }
}

func (g *gapHealWire) stepDispatch(skipOne *bool) bool {
	timer := time.NewTimer(20 * time.Millisecond)
	defer timer.Stop()
	select {
	case data, ok := <-g.incoming:
		if !ok || !dispatchOneIncoming(g.c, g.codec, data, skipOne) {
			return false
		}
		return true
	case <-timer.C:
		return true
	}
}

func (g *gapHealWire) dispatchUntil(cond func() bool, timeout time.Duration, skipOne *bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		if !g.stepDispatch(skipOne) && !cond() {
			return false
		}
	}
	return cond()
}

func dispatchOneIncoming(c *Client, codec *webui.FrameCodec, data []byte, skipOne *bool) bool {
	if skipOne != nil && *skipOne {
		if f, err := codec.DecodeFrame(data); err == nil && f != nil && !f.Full {
			*skipOne = false
			return true // simulated lost delta
		}
	}
	return c.dispatch(codec, data) == nil
}

// TestAttachGapHelloHealsThroughRealServerThrottle drives a real WebSocket to a
// real webui.Server with PlaneCells helloThrottle enabled, drops one delta at
// the client so acceptSeq requests hello{since:lastSeq}, and verifies the
// server's throttled resyncer still answers with an authoritative snapshot
// that heals screen + scrollback to full server parity.
func TestAttachGapHelloHealsThroughRealServerThrottle(t *testing.T) {
	vt := webui.NewVirtualTerminal(40, 8)
	srv := webui.NewServer(vt, 40, 8, webui.ServerOptions{
		Plane:     webui.PlaneCells,
		SessionID: func() string { return "sess-1" },
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		_ = srv.Close()
		ts.Close()
	})

	g := newGapHealWire(t, vt, ts.URL)
	defer g.close()

	g.seedContiguousBaseline(t, vt)
	lastGood := g.c.lastSeq

	skip := true
	vt.WriteString("\x1b[3;1Hmissed-by-client")
	vt.WriteString("\x1b[4;1Htriggers-gap-detection")
	if !g.dispatchUntil(func() bool { return !skip }, 2*time.Second, &skip) {
		t.Fatal("never saw the delta intended to be dropped")
	}

	// Skipped delta opens a hole; the following delta triggers
	// hello{since:lastGood}, answered by server resyncer with a full snapshot
	// whose seq advances lastSeq past lastGood.
	if !g.dispatchUntil(func() bool { return g.lastSeqIsBeyond(lastGood) }, 5*time.Second, nil) {
		t.Fatalf("client did not heal after seq gap (lastSeq=%d, lastGood=%d, screen=%q)", g.c.lastSeq, lastGood, g.visible())
	}
	assertGapHealedConvergence(t, g, vt)
}

func (g *gapHealWire) seedContiguousBaseline(t *testing.T, vt *webui.VirtualTerminal) {
	t.Helper()
	if !g.dispatchUntil(g.lastSeqNonZero, 3*time.Second, nil) {
		t.Fatal("never received initial Full snapshot")
	}
	vt.WriteString("\x1b[1;1Hbase-one")
	if !g.dispatchUntil(g.hasText("base-one"), 2*time.Second, nil) {
		t.Fatal("delta 1 not applied")
	}
	vt.WriteString("\x1b[2;1Hbase-two")
	if !g.dispatchUntil(g.hasText("base-two"), 2*time.Second, nil) {
		t.Fatal("delta 2 not applied")
	}
}

func assertGapHealedConvergence(t *testing.T, g *gapHealWire, vt *webui.VirtualTerminal) {
	t.Helper()
	vt.WriteString("\x1b[5;1Hpost-heal-tail")
	if !g.dispatchUntil(g.agreesGrid, 5*time.Second, nil) {
		t.Fatalf("screen+scrollback did not converge after gap heal:\nvisible=%q\ngrid=%q", g.visible(), vt.Grid().Text())
	}
	vis := g.visible()
	for _, want := range []string{"missed-by-client", "triggers-gap-detection", "post-heal-tail"} {
		if !strings.Contains(vis, want) {
			t.Fatalf("healed screen lost row content %q: %q", want, vis)
		}
	}
}
