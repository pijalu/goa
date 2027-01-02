package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestTransportSSEAndWSParity(t *testing.T) {
	p := newParitySession(t)
	p.assertLiveEventParity()

	// Close WS and reconnect with a delta since=4 resume (receives seq=5 and 6).
	_ = p.ws.Close()
	waitUntilCond(t, 2*time.Second, func() bool { return p.s.Clients() == 1 })
	ws2 := p.assertDeltaCatchUp()
	assertDuplicateClientIDReplaced(t, p.ts, p.sseAck.ClientID)
	p.assertResyncSnapshot(ws2)
}

// paritySession carries the one WS driver plus one SSE viewer pair shared by
// the transport-parity phases below.
type paritySession struct {
	t      *testing.T
	env    *chatTestEnv
	s      *Server
	ts     *httptest.Server
	ws     *websocket.Conn
	wsAck  HelloAckData
	st     *sseTestStream
	sseAck HelloAckData
	epoch  string
}

// newParitySession seeds two events (snapshot cut = seq 2), then connects one
// WS driver and one SSE viewer and checks both bootstrap identically.
func newParitySession(t *testing.T) *paritySession {
	t.Helper()
	env := newChatTestEnv(t, nil)
	s := env.s
	ts := startChatHTTPServer(t, s)
	// Seed 2 events before connect so initial snapshot cut is seq=2.
	env.proj.Emit([]Op{noticeOp(t, "pre-1")})
	env.proj.Emit([]Op{noticeOp(t, "pre-2")})
	p := &paritySession{t: t, env: env, s: s, ts: ts, epoch: s.proj.CurrentEpoch()}

	p.ws, p.wsAck = handshakeWS(t, ts, "s=sess-1", HelloData{ClientID: testClientID(101)})
	assertHexLen(t, "ws client_token", p.wsAck.ClientToken, 32)
	if p.wsAck.ClientID != testClientID(101) || p.wsAck.Role != "driver" || p.wsAck.ReadOnly {
		t.Fatalf("ws hello_ack unexpected: %+v", p.wsAck)
	}
	assertWSSnapshotAtSeq2(t, p.ws)

	p.st = openSSEStream(t, ts, "s=sess-1&ci="+testClientID(102), nil)
	_, p.sseAck = p.st.nextHelloAck(t)
	assertHexLen(t, "sse client_token", p.sseAck.ClientToken, 32)
	if p.sseAck.ClientToken == p.wsAck.ClientToken {
		t.Fatal("WS and SSE connections share client_token (must be fresh per connection)")
	}
	if p.sseAck.ClientID != testClientID(102) {
		t.Fatalf("SSE client_id = %q", p.sseAck.ClientID)
	}
	assertSSESnapshotAtSeq2(t, p.st.next(t))
	if s.Clients() != 2 {
		t.Fatalf("Clients() = %d, want 2", s.Clients())
	}
	return p
}

// assertWSSnapshotAtSeq2 requires the first WS envelope after hello_ack to be
// the seq=2 snapshot.
func assertWSSnapshotAtSeq2(t *testing.T, ws *websocket.Conn) {
	t.Helper()
	wsSnapEnv := mustReadWS(t, ws)
	if wsSnapEnv.T != TypeChatSnapshot || wsSnapEnv.Seq == nil || *wsSnapEnv.Seq != 2 {
		t.Fatalf("ws second envelope = %+v, want snapshot at seq=2", wsSnapEnv)
	}
}

// assertSSESnapshotAtSeq2 requires the SSE snapshot event to carry id 2 and seq 2.
func assertSSESnapshotAtSeq2(t *testing.T, ev sseEvent) {
	t.Helper()
	if ev.env.T != TypeChatSnapshot || !ev.hasID || ev.id != "2" {
		t.Fatalf("SSE snapshot event = id:%q hasID:%v t:%s", ev.id, ev.hasID, ev.env.T)
	}
	if ev.env.Seq == nil || *ev.env.Seq != 2 {
		t.Fatalf("SSE snapshot seq = %v, want 2", ev.env.Seq)
	}
}

// assertLiveEventParity emits live batches and requires identical sequenced
// chat.events on both transports for each batch.
func (p *paritySession) assertLiveEventParity() {
	t := p.t
	t.Helper()
	// Emit live batches: WS and SSE must receive identical sequenced chat.events.
	batches := [][]Op{
		{noticeOp(t, "live-3")},
		{noticeOp(t, "live-4a"), noticeOp(t, "live-4b")},
		{{Op: OpComposerPrefill, TargetClientID: p.wsAck.ClientID, Data: mustJSONRaw(t, map[string]any{"text": "hi", "mode": "append"})}},
		{noticeOp(t, "live-6")},
	}
	for _, b := range batches {
		p.env.proj.Emit(b)
	}

	expectedSeq := uint64(3)
	for range batches {
		wEnv := mustReadWS(t, p.ws)
		sEv := p.st.next(t)
		assertParityEvent(t, wEnv, sEv, p.epoch, expectedSeq)
		expectedSeq++
	}
}

// assertDeltaCatchUp reconnects with since=4 and epoch resume, then requires a
// fresh client_token and the two catch-up envelopes.
func (p *paritySession) assertDeltaCatchUp() *websocket.Conn {
	t := p.t
	t.Helper()
	ws2, wsAck2 := handshakeWS(t, p.ts, "s=sess-1", HelloData{ClientID: testClientID(101), Since: 4, Epoch: p.epoch})
	if !wsAck2.Resumed {
		t.Fatalf("expected Resumed=true for matching-epoch since=4 hello_ack: %+v", wsAck2)
	}
	if wsAck2.ClientToken == p.wsAck.ClientToken || wsAck2.ClientToken == p.sseAck.ClientToken {
		t.Fatal("reconnect did not issue fresh client_token")
	}
	for _, wantSeq := range []uint64{5, 6} {
		wEnv := mustReadWS(t, ws2)
		if wEnv.T != TypeChatEvents || wEnv.Seq == nil || *wEnv.Seq != wantSeq {
			t.Fatalf("delta catch-up envelope = %+v, want chat.events seq=%d", wEnv, wantSeq)
		}
	}
	return ws2
}

// assertDuplicateClientIDReplaced requires a duplicate live clientID to be
// replaced by a fresh valid one.
func assertDuplicateClientIDReplaced(t *testing.T, ts *httptest.Server, dupID string) {
	t.Helper()
	// Duplicate live clientID on a new WS gets a fresh distinct clientID while SSE keeps its own.
	_, dupAck := handshakeWS(t, ts, "s=sess-1", HelloData{ClientID: dupID})
	if dupAck.ClientID == dupID || !validClientID(dupAck.ClientID) {
		t.Fatalf("duplicate live clientID not deduped: %+v", dupAck)
	}
}

// assertResyncSnapshot requires a forced WS resync to answer with snapshot, to
// count as accepted, and (per protocol) to never carry a hello_ack.
func (p *paritySession) assertResyncSnapshot(ws2 *websocket.Conn) {
	t := p.t
	t.Helper()
	// Drain the live event emitted above so the next frame is resync output.
	p.env.proj.Emit([]Op{noticeOp(t, "post-dup")}) // seq=7
	drainEnv := mustReadWS(t, ws2)
	if drainEnv.T != TypeChatEvents {
		t.Fatalf("expected live chat.events on ws2, got %s", drainEnv.T)
	}
	beforeAccepted := metricCounterVal(p.s.metrics.String(), `goa_webui_chat_resync_requests_total{result="accepted"}`)
	sendWSEnvelope(t, ws2, Envelope{V: ProtocolVersion, T: TypeChatResync, Data: mustJSONRaw(t, ResyncData{
		Since: 0, Epoch: p.env.proj.CurrentEpoch(), ForceSnapshot: true,
	})})
	reSnap := mustReadWS(t, ws2)
	if reSnap.T != TypeChatSnapshot {
		t.Fatalf("resync response envelope = %s, want chat.snapshot", reSnap.T)
	}
	if metricCounterVal(p.s.metrics.String(), `goa_webui_chat_resync_requests_total{result="accepted"}`) != beforeAccepted+1 {
		t.Fatal("resync accepted metric not incremented by 1")
	}
}

func assertParityEvent(t *testing.T, wEnv Envelope, sEv sseEvent, epoch string, wantSeq uint64) {
	t.Helper()
	if wEnv.T != TypeChatEvents || wEnv.Seq == nil || *wEnv.Seq != wantSeq {
		t.Fatalf("ws envelope mismatch: t=%s seq=%v want %d", wEnv.T, wEnv.Seq, wantSeq)
	}
	if wEnv.Epoch != epoch {
		t.Fatalf("ws envelope epoch = %q, want %q", wEnv.Epoch, epoch)
	}
	if sEv.env.T != TypeChatEvents || sEv.env.Seq == nil || *sEv.env.Seq != wantSeq {
		t.Fatalf("sse envelope mismatch: t=%s seq=%v want %d", sEv.env.T, sEv.env.Seq, wantSeq)
	}
	if !sEv.hasID || sEv.id != strconv.FormatUint(wantSeq, 10) {
		t.Fatalf("sse event id = %q hasID=%v, want %d", sEv.id, sEv.hasID, wantSeq)
	}
	wOps, _ := json.Marshal(wEnv.Ops)
	sOps, _ := json.Marshal(sEv.env.Ops)
	if string(wOps) != string(sOps) {
		t.Fatalf("WS and SSE ops differ: %s vs %s", wOps, sOps)
	}
}

// chanRecordingWriter records writeItem and writeText calls into buffered
// channels so tests synchronize via channels rather than sleeps.
type chanRecordingWriter struct {
	items  chan queueItem
	texts  chan []byte
	closed chan struct{}
}

func newChanRecordingWriter() *chanRecordingWriter {
	return &chanRecordingWriter{
		items:  make(chan queueItem, 1024),
		texts:  make(chan []byte, 64),
		closed: make(chan struct{}),
	}
}

func (w *chanRecordingWriter) writeText(raw []byte) error {
	w.texts <- append([]byte(nil), raw...)
	return nil
}

func (w *chanRecordingWriter) writeItem(it queueItem) error {
	w.items <- it
	return nil
}
func (w *chanRecordingWriter) writeControl(kind int, data []byte) error { return nil }
func (w *chanRecordingWriter) writeKeepalive() error                    { return nil }
func (w *chanRecordingWriter) flush() error                             { return nil }

func TestOverflowSnapshotLeavesContiguousRetainedTail(t *testing.T) {
	env := newChatTestEnv(t, func(o *Options) {
		o.MaxQueueItems = 2
		o.MaxQueueBytes = 1 << 20
	})
	s := env.s
	c, rec := newOverflowProbeConn(t, s)

	// Emit 3 single-op batches with writeLoop NOT started yet:
	// 1 and 2 fit (maxI=2); 3 overflows and collapses q to a single zero-cost marker.
	for i := 0; i < 3; i++ {
		env.proj.Emit([]Op{noticeOp(t, fmt.Sprintf("pre-%d", i+1))})
	}
	assertOverflowCollapsedToMarker(t, s, c)

	// Post-marker arrivals queue behind the marker (up to 2*maxI budget).
	for i := 0; i < 4; i++ {
		env.proj.Emit([]Op{noticeOp(t, fmt.Sprintf("post-%d", i+4))})
	}
	assertQueuedAfterMarker(t, c, 5) // marker + 4 retained arrivals

	// Start single writer and concurrently emit more sequenced ops.
	c.writerOnce.Do(func() { go c.writeLoop() })
	doneEmit := emitBurstAsync(t, env, 8, 120)
	snapEnv := assertFirstWrittenIsOverflowSnapshot(t, rec)
	lastSeq := assertContiguousTailAfterSnapshot(t, rec, snapEnv)
	<-doneEmit

	assertWriterHighWaterFilter(t, lastSeq)
	assertWriteLoopExitsOnDetach(t, s, c)
}

// newOverflowProbeConn registers a live SSE conn with a tiny queue budget and
// a channel-recording writer, without starting its write loop.
func newOverflowProbeConn(t *testing.T, s *Server) (*chatConn, *chanRecordingWriter) {
	t.Helper()
	c := s.newChatConn("sse")
	c.mode = "driver"
	c.clientID = testClientID(900)
	c.maxQItems = 2
	c.maxQBytes = 1 << 20
	rec := newChanRecordingWriter()
	c.tw = rec

	s.proj.mu.Lock()
	s.conns[c] = struct{}{}
	s.tokens[c.token] = c
	s.liveConns.Add(1)
	s.proj.mu.Unlock()
	return c, rec
}

// assertOverflowCollapsedToMarker requires the overflow to collapse the queue
// to one zero-cost snapshot marker while keeping the conn live.
func assertOverflowCollapsedToMarker(t *testing.T, s *Server, c *chatConn) {
	t.Helper()
	c.qmu.Lock()
	qLen, qItems, qBytes, hasMarker := len(c.q), c.queuedItems, c.queuedBytes, c.hasSnapMarker
	isMarker := qLen > 0 && c.q[0].snapMarker
	c.qmu.Unlock()
	if qLen != 1 || !isMarker || qItems != 0 || qBytes != 0 || !hasMarker {
		t.Fatalf("after first overflow c.q = len=%d items=%d bytes=%d marker=%v/%v", qLen, qItems, qBytes, hasMarker, isMarker)
	}
	if !s.isLiveConn(c) {
		t.Fatal("first queue overflow detached client instead of keeping it for snapshot")
	}
}

// assertQueuedAfterMarker requires want items queued (marker plus retained arrivals).
func assertQueuedAfterMarker(t *testing.T, c *chatConn, want int) {
	t.Helper()
	c.qmu.Lock()
	postLen := len(c.q)
	c.qmu.Unlock()
	if postLen != want {
		t.Fatalf("expected marker + %d post-marker items, got len=%d", want-1, postLen)
	}
}

// emitBurstAsync emits notice ops from..to on a goroutine and returns a channel
// closed once the burst finished.
func emitBurstAsync(t *testing.T, env *chatTestEnv, from, to int) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := from; i <= to; i++ {
			env.proj.Emit([]Op{noticeOp(t, fmt.Sprintf("burst-%d", i))})
		}
	}()
	return done
}

// assertFirstWrittenIsOverflowSnapshot requires the head of the queue to be
// written as an overflow snapshot carrying a seq, and returns its envelope.
func assertFirstWrittenIsOverflowSnapshot(t *testing.T, rec *chanRecordingWriter) Envelope {
	t.Helper()
	var first queueItem
	select {
	case first = <-rec.items:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first overflow snapshot write")
	}
	if !first.isSnapshot {
		t.Fatalf("first written item is not snapshot: %+v", first)
	}
	var snapEnv Envelope
	if err := json.Unmarshal(first.raw, &snapEnv); err != nil || snapEnv.T != TypeChatSnapshot || snapEnv.Seq == nil {
		t.Fatalf("overflow snapshot envelope invalid: %s (%v)", first.raw, err)
	}
	return snapEnv
}

// assertContiguousTailAfterSnapshot requires the written stream after the
// snapshot to be gap-free events, and returns the final written seq.
func assertContiguousTailAfterSnapshot(t *testing.T, rec *chanRecordingWriter, snapEnv Envelope) uint64 {
	t.Helper()
	lastSeq := *snapEnv.Seq
	sawEvents := 0
	deadline := time.Now().Add(2 * time.Second)
	for sawEvents < 60 {
		select {
		case it := <-rec.items:
			next, counted := checkWrittenItem(t, it, lastSeq, *snapEnv.Seq)
			lastSeq = next
			if counted {
				sawEvents++
			}
		case <-time.After(time.Until(deadline)):
			t.Fatalf("timed out after receiving %d contiguous events after snapshot cut=%d", sawEvents, *snapEnv.Seq)
		}
	}
	return lastSeq
}

// checkWrittenItem validates one written queue item against the running seq and
// returns the updated seq plus whether it counted as a contiguous event.
func checkWrittenItem(t *testing.T, it queueItem, lastSeq, cut uint64) (uint64, bool) {
	t.Helper()
	if it.snapMarker {
		t.Fatal("snapMarker must never be written to transport")
	}
	var env Envelope
	if err := json.Unmarshal(it.raw, &env); err != nil {
		t.Fatal(err)
	}
	if env.T == TypeChatSnapshot {
		return checkOverlappingSnapshot(t, env, lastSeq), false
	}
	if env.T != TypeChatEvents || env.Seq == nil {
		t.Fatalf("unexpected envelope on q after snapshot: t=%s seq=%v", env.T, env.Seq)
	}
	if *env.Seq != lastSeq+1 {
		t.Fatalf("seq gap/overlap after snapshot: got seq=%d, expected %d (snapshot cut was %d)", *env.Seq, lastSeq+1, cut)
	}
	return *env.Seq, true
}

// checkOverlappingSnapshot allows a later snapshot only at or past the current cut.
func checkOverlappingSnapshot(t *testing.T, env Envelope, lastSeq uint64) uint64 {
	t.Helper()
	if env.Seq == nil {
		t.Fatal("snapshot missing env.Seq")
	}
	if *env.Seq < lastSeq {
		t.Fatalf("stale snapshot seq=%d < lastSeq=%d written", *env.Seq, lastSeq)
	}
	return *env.Seq
}

// assertWriterHighWaterFilter proves the writer-local highWater filter drops a
// duplicate seq and passes the next contiguous one.
func assertWriterHighWaterFilter(t *testing.T, lastSeq uint64) {
	t.Helper()
	probe := &chatConn{highWater: lastSeq, hasWrittenSeq: true}
	if probe.shouldWriteItem(queueItem{seq: lastSeq, isSnapshot: false}) {
		t.Fatal("duplicate sequenced event at highWater must be filtered by writer")
	}
	if !probe.shouldWriteItem(queueItem{seq: lastSeq + 1, isSnapshot: false}) {
		t.Fatal("next contiguous seq > highWater must pass writer filter")
	}
}

// assertWriteLoopExitsOnDetach requires the conn write loop to exit on detach.
func assertWriteLoopExitsOnDetach(t *testing.T, s *Server, c *chatConn) {
	t.Helper()
	s.detachConn(c, "session ended")
	select {
	case <-c.writerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("writeLoop did not exit on detach")
	}
}

func TestWSOversizedFrameCloses1009(t *testing.T) {
	env := newChatTestEnv(t, nil)
	s := env.s
	ts := startChatHTTPServer(t, s)

	conn, _ := handshakeWS(t, ts, "s=sess-1", HelloData{ClientID: testClientID(5)})
	_ = mustReadWS(t, conn) // snapshot

	big := make([]byte, MaxFrameBytes+(64<<10))
	for i := range big {
		big[i] = 'a'
	}
	beforeDisc := metricCounterVal(s.metrics.String(), `goa_webui_chat_disconnects_total{reason="payload_too_large"}`)
	_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_ = conn.WriteMessage(websocket.TextMessage, big) // may error if peer already closed; closure still required

	envs, code := readWSUntilClose(t, conn, 3*time.Second)
	if code != websocket.CloseMessageTooBig {
		t.Fatalf("oversized WS frame close code = %d, want 1009 (envelopes seen: %d)", code, len(envs))
	}
	for _, e := range envs {
		if e.T == TypeChatError {
			ed := decodeData[ErrorData](t, e.Data)
			if ed.Code != "payload_too_large" || !ed.Fatal {
				t.Fatalf("pre-close chat.error = %+v, want payload_too_large fatal", ed)
			}
		}
	}
	waitUntilCond(t, 2*time.Second, func() bool {
		return metricCounterVal(s.metrics.String(), `goa_webui_chat_disconnects_total{reason="payload_too_large"}`) == beforeDisc+1
	})
	if s.Clients() != 0 {
		t.Fatalf("Clients() after 1009 close = %d, want 0", s.Clients())
	}
}

func TestChatHandshakeCloseCodesAndRefusals(t *testing.T) {
	t.Run("origin, unknown session, refused hub and pre-upgrade auth", runHandshakeRefusals)
	t.Run("pre-hello close codes matrix", runPreHelloCloseMatrix)
}

// runHandshakeRefusals drives every pre-upgrade refusal path: cross-site
// origin, unknown session, refused hub attach and the SSE equivalents.
func runHandshakeRefusals(t *testing.T) {
	t.Helper()
	env := newChatTestEnv(t, nil)
	ts := startChatHTTPServer(t, env.s)

	// Cross-site Origin -> 403 JSON origin_rejected before upgrade.
	dialWSRefusal(t, ts, "s=sess-1", http.Header{"Origin": []string{"http://evil.example"}}, 403)
	// Unknown ?s= -> 404 JSON not_found.
	dialWSRefusal(t, ts, "s=unknown-session", nil, 404)

	// Hub AttachChat refused -> 503 viewer_limit_reached + Retry-After: 5 + detach once + refused metric.
	env.hub.mu.Lock()
	env.hub.refused = true
	env.hub.mu.Unlock()
	body, retryAfter := dialWSRefusal(t, ts, "s=sess-1", nil, 503)
	assertHubRefusalBody(t, body, retryAfter)
	assertRefusedHubDetachCount(t, env, 1)
	assertRefusedConnectionsMetric(t, env)
	assertSSERefused(t, env, ts, 2)
}

// dialWSRefusal requires the WS handshake to fail with wantStatus and returns
// the refusal body plus the Retry-After header.
func dialWSRefusal(t *testing.T, ts *httptest.Server, rawQuery string, hdr http.Header, wantStatus int) (string, string) {
	t.Helper()
	_, resp, err := dialChatWS(t, ts, rawQuery, hdr)
	if err == nil || resp == nil || resp.StatusCode != wantStatus {
		t.Fatalf("expected %d handshake failure, err=%v resp=%+v", wantStatus, err, resp)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return string(body), resp.Header.Get("Retry-After")
}

// assertHubRefusalBody checks the 503 refusal body and its Retry-After hint.
func assertHubRefusalBody(t *testing.T, body, retryAfter string) {
	t.Helper()
	if retryAfter != "5" {
		t.Fatalf("Retry-After = %q, want 5", retryAfter)
	}
	if !strings.Contains(body, `"code":"viewer_limit_reached"`) {
		t.Fatalf("refusal body = %s", body)
	}
}

// assertRefusedHubDetachCount proves each refused attach is released exactly once.
func assertRefusedHubDetachCount(t *testing.T, env *chatTestEnv, want int32) {
	t.Helper()
	if _, dN := env.hub.counts(); dN != want {
		t.Fatalf("refused Hub detach count = %d, want %d", dN, want)
	}
}

// assertRefusedConnectionsMetric proves the refused connection counter fired once.
func assertRefusedConnectionsMetric(t *testing.T, env *chatTestEnv) {
	t.Helper()
	if v := metricCounterVal(env.s.metrics.String(), `goa_webui_chat_connections_total{outcome="refused"}`); v != 1 {
		t.Fatalf("connections_total{refused} = %d, want 1", v)
	}
}

// assertSSERefused requires the SSE handshake to fail 503 with Retry-After 5
// and to release its hub attach too.
func assertSSERefused(t *testing.T, env *chatTestEnv, ts *httptest.Server, wantDetaches int32) {
	t.Helper()
	sseResp, err := http.Get(ts.URL + "/events?plane=chat&s=sess-1")
	if err != nil {
		t.Fatal(err)
	}
	_ = sseResp.Body.Close()
	if sseResp.StatusCode != 503 || sseResp.Header.Get("Retry-After") != "5" {
		t.Fatalf("SSE refused status=%d Retry-After=%q", sseResp.StatusCode, sseResp.Header.Get("Retry-After"))
	}
	assertRefusedHubDetachCount(t, env, wantDetaches)
}

// preHelloCloseCase is one pre-hello frame that must be refused with a code.
type preHelloCloseCase struct {
	name      string
	frameType int
	payload   string
	wantCode  int
	wantErrC  string
}

// preHelloCloseCases covers every frame shape the server must refuse before
// the chat.hello handshake completes.
var preHelloCloseCases = []preHelloCloseCase{
	{"non-hello JSON", websocket.TextMessage, `{"v":1,"t":"chat.ping"}`, 1002, "expected_hello"},
	{"malformed JSON", websocket.TextMessage, `{"t":`, 1002, "expected_hello"},
	{"non-object JSON", websocket.TextMessage, `[1,2]`, 1002, "expected_hello"},
	{"binary first frame", websocket.BinaryMessage, `{"t":"chat.hello"}`, 1002, "expected_hello"},
	{"unsupported v", websocket.TextMessage, `{"v":2,"t":"chat.hello","data":{}}`, 1008, "unsupported_version"},
}

// runPreHelloCloseMatrix drives the per-frame refusal table plus the hello
// timeout case.
func runPreHelloCloseMatrix(t *testing.T) {
	t.Helper()
	env := newChatTestEnv(t, nil)
	ts := startChatHTTPServer(t, env.s)
	for _, tc := range preHelloCloseCases {
		t.Run(tc.name, func(t *testing.T) { runPreHelloCloseCase(t, ts, tc) })
	}
	t.Run("hello timeout", assertHelloTimeoutClose)
}

// runPreHelloCloseCase requires one pre-hello frame to yield a fatal
// chat.error then the expected close code.
func runPreHelloCloseCase(t *testing.T, ts *httptest.Server, tc preHelloCloseCase) {
	t.Helper()
	conn, _, err := dialChatWS(t, ts, "s=sess-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteMessage(tc.frameType, []byte(tc.payload)); err != nil {
		t.Fatal(err)
	}
	envs, code := readWSUntilClose(t, conn, 2*time.Second)
	if code != tc.wantCode {
		t.Fatalf("close code = %d, want %d (envs=%+v)", code, tc.wantCode, envs)
	}
	if len(envs) == 0 || envs[0].T != TypeChatError {
		t.Fatalf("expected chat.error before close, got %+v", envs)
	}
	ed := decodeData[ErrorData](t, envs[0].Data)
	if ed.Code != tc.wantErrC || !ed.Fatal {
		t.Fatalf("chat.error = %+v, want code=%s fatal=true", ed, tc.wantErrC)
	}
}

// assertHelloTimeoutClose requires a silent client to receive expected_hello
// and close 1008 (never 1002) once HelloTimeout elapses.
func assertHelloTimeoutClose(t *testing.T) {
	t.Helper()
	toEnv := newChatTestEnv(t, func(o *Options) { o.HelloTimeout = 60 * time.Millisecond })
	toTS := startChatHTTPServer(t, toEnv.s)
	conn, _, err := dialChatWS(t, toTS, "s=sess-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	envs, code := readWSUntilClose(t, conn, 2*time.Second)
	if code != 1008 {
		t.Fatalf("hello timeout close code = %d, want 1008", code)
	}
	if len(envs) == 0 || envs[0].T != TypeChatError {
		t.Fatalf("hello timeout missing expected_hello chat.error: %+v", envs)
	}
}

func TestWSPostHelloCloseCodesAndActions(t *testing.T) {
	t.Run("binary, unsupported v, 10 bad frames, peer close 1000", runWSPostHelloFailures)
	t.Run("WS ping, action ack on ctrlQ, bad id non-fatal, resync throttle silent", runWSActionAckRouting)
}

// runWSPostHelloFailures drives every post-hello protocol failure path.
func runWSPostHelloFailures(t *testing.T) {
	t.Helper()
	env := newChatTestEnv(t, nil)
	ts := startChatHTTPServer(t, env.s)
	assertBinaryPostHelloClose(t, ts)
	assertUnsupportedVersionPostHelloClose(t, ts)
	assertBadFrameBudgetClose(t, env, ts)
	assertPeerClose1000(t, env, ts)
}

// assertBinaryPostHelloClose requires a post-hello binary frame to close with
// 1003 binary_not_supported.
func assertBinaryPostHelloClose(t *testing.T, ts *httptest.Server) {
	t.Helper()
	ws1, _ := handshakeWS(t, ts, "s=sess-1", HelloData{})
	_ = mustReadWS(t, ws1) // snapshot
	_ = ws1.WriteMessage(websocket.BinaryMessage, []byte(`{}`))
	envs, code := readWSUntilClose(t, ws1, 2*time.Second)
	if code != 1003 || len(envs) == 0 || decodeData[ErrorData](t, envs[len(envs)-1].Data).Code != "binary_not_supported" {
		t.Fatalf("binary post-hello result: code=%d envs=%+v", code, envs)
	}
}

// assertUnsupportedVersionPostHelloClose requires a post-hello v!=1 frame to
// close with 1008.
func assertUnsupportedVersionPostHelloClose(t *testing.T, ts *httptest.Server) {
	t.Helper()
	ws2, _ := handshakeWS(t, ts, "s=sess-1", HelloData{})
	_ = mustReadWS(t, ws2)
	sendWSEnvelope(t, ws2, Envelope{V: 2, T: TypeChatResync, Data: json.RawMessage(`{}`)})
	_, code := readWSUntilClose(t, ws2, 2*time.Second)
	if code != 1008 {
		t.Fatalf("post-hello v!=1 close = %d, want 1008", code)
	}
}

// assertBadFrameBudgetClose requires ten malformed frames within the window to
// yield nine non-fatal bad_message errors then a fatal protocol_violation 1008.
func assertBadFrameBudgetClose(t *testing.T, env *chatTestEnv, ts *httptest.Server) {
	t.Helper()
	s := env.s
	ws3, _ := handshakeWS(t, ts, "s=sess-1", HelloData{})
	_ = mustReadWS(t, ws3)
	beforeBad := metricCounterVal(s.metrics.String(), `goa_webui_chat_bad_frames_total`)
	for i := 0; i < 10; i++ {
		if err := ws3.WriteMessage(websocket.TextMessage, []byte(`{"v":1,"t":"not.a.real.type"}`)); err != nil {
			break
		}
	}
	envs, code := readWSUntilClose(t, ws3, 2*time.Second)
	if code != 1008 {
		t.Fatalf("10 bad frames close code = %d, want 1008", code)
	}
	fatalProto, nonFatal := countBadFrameErrors(t, envs)
	if !fatalProto || nonFatal != 9 {
		t.Fatalf("expected 9 non-fatal bad_message + fatal protocol_violation, got nonFatal=%d fatal=%v (total envs=%d)", nonFatal, fatalProto, len(envs))
	}
	if got := metricCounterVal(s.metrics.String(), `goa_webui_chat_bad_frames_total`); got != beforeBad+10 {
		t.Fatalf("bad_frames_total delta = %d, want 10", got-beforeBad)
	}
}

// countBadFrameErrors tallies the fatal protocol_violation marker and the
// non-fatal bad_message count across a stream of envelopes.
func countBadFrameErrors(t *testing.T, envs []Envelope) (fatalProto bool, nonFatal int) {
	t.Helper()
	for _, e := range envs {
		if e.T != TypeChatError {
			continue
		}
		ed := decodeData[ErrorData](t, e.Data)
		if ed.Code == "protocol_violation" && ed.Fatal {
			fatalProto = true
		} else if ed.Code == "bad_message" && !ed.Fatal {
			nonFatal++
		}
	}
	return fatalProto, nonFatal
}

// assertPeerClose1000 requires a peer-initiated close 1000 to be echoed with
// reason transport_closed and to release the client slot.
func assertPeerClose1000(t *testing.T, env *chatTestEnv, ts *httptest.Server) {
	t.Helper()
	s := env.s
	ws4, _ := handshakeWS(t, ts, "s=sess-1", HelloData{})
	_ = mustReadWS(t, ws4)
	beforeTrans := metricCounterVal(s.metrics.String(), `goa_webui_chat_disconnects_total{reason="transport_closed"}`)
	_ = ws4.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1000, "bye"), time.Now().Add(time.Second))
	_, code := readWSUntilClose(t, ws4, 2*time.Second)
	if code != 1000 {
		t.Fatalf("peer close 1000 reply code = %d, want 1000", code)
	}
	waitUntilCond(t, 2*time.Second, func() bool {
		return metricCounterVal(s.metrics.String(), `goa_webui_chat_disconnects_total{reason="transport_closed"}`) == beforeTrans+1
	})
	if s.Clients() != 0 {
		t.Fatalf("Clients() after peer close = %d, want 0", s.Clients())
	}
}

// runWSActionAckRouting checks that action acks stay on the originating conn
// ctrlQ and that the global inbound bucket bounds a ping burst.
func runWSActionAckRouting(t *testing.T) {
	t.Helper()
	env := newChatTestEnv(t, nil)
	s := env.s
	ts := startChatHTTPServer(t, s)
	st := openSSEStream(t, ts, "s=sess-1&ci="+testClientID(44), nil)
	_, _ = st.nextHelloAck(t)
	_ = st.next(t) // SSE snapshot

	ws, _ := handshakeWS(t, ts, "s=sess-1", HelloData{})
	_ = mustReadWS(t, ws) // ws snapshot

	assertInvalidActionIDNonFatal(t, ws)
	assertWSPingAckOnCtrlQ(t, ws)
	assertWSCancelAckNotOnSSE(t, ws, st)
	assertWSGlobalInboundBucket(t, s, ts)
}

// assertInvalidActionIDNonFatal requires a malformed action id to yield a
// non-fatal invalid_action_id error without closing the conn.
func assertInvalidActionIDNonFatal(t *testing.T, ws *websocket.Conn) {
	t.Helper()
	sendWSEnvelope(t, ws, Envelope{V: 1, T: TypeChatAction, ID: "bad id", Data: json.RawMessage(`{"kind":"ping","body":{}}`)})
	badEnv := mustReadWS(t, ws)
	if badEnv.T != TypeChatError || decodeData[ErrorData](t, badEnv.Data).Code != "invalid_action_id" {
		t.Fatalf("bad action id response = %+v", badEnv)
	}
}

// assertWSPingAckOnCtrlQ requires a ping to be acked on the conn ctrlQ with its
// request id and never a seq.
func assertWSPingAckOnCtrlQ(t *testing.T, ws *websocket.Conn) {
	t.Helper()
	sendWSEnvelope(t, ws, Envelope{V: 1, T: TypeChatAction, ID: "ws-ping-1", Data: json.RawMessage(`{"kind":"ping","body":{}}`)})
	pongAck := mustReadWS(t, ws)
	if pongAck.T != TypeChatAck || pongAck.ID != "ws-ping-1" || pongAck.Seq != nil {
		t.Fatalf("WS ping ack envelope = %+v", pongAck)
	}
	if !decodeData[AckData](t, pongAck.Data).OK {
		t.Fatalf("WS ping ack failed: %s", pongAck.Data)
	}
}

// assertWSCancelAckNotOnSSE requires a mutating turn.cancel over WS to be acked
// only on that WS and never pushed onto the SSE stream.
func assertWSCancelAckNotOnSSE(t *testing.T, ws *websocket.Conn, st *sseTestStream) {
	t.Helper()
	sendWSEnvelope(t, ws, Envelope{V: 1, T: TypeChatAction, ID: "ws-cancel-1", Data: json.RawMessage(`{"kind":"turn.cancel","body":{}}`)})
	cancelAck := mustReadWS(t, ws)
	if cancelAck.T != TypeChatAck || cancelAck.ID != "ws-cancel-1" {
		t.Fatalf("turn.cancel ack = %+v", cancelAck)
	}
	select {
	case ev := <-st.events:
		t.Fatalf("SSE stream unexpectedly received WS action ack/frame: %+v", ev)
	default:
	}
}

// assertWSGlobalInboundBucket requires a 125-frame ping burst on a frozen clock
// to yield at most 120 acks and at most one rate-limit notification.
func assertWSGlobalInboundBucket(t *testing.T, s *Server, ts *httptest.Server) {
	t.Helper()
	wsG, _ := handshakeWS(t, ts, "s=sess-1", HelloData{})
	_ = mustReadWS(t, wsG)
	for i := 0; i < 125; i++ {
		raw := fmt.Sprintf(`{"v":1,"t":"chat.action","id":"gp%d","data":{"kind":"ping","body":{}}}`, i)
		_ = wsG.WriteMessage(websocket.TextMessage, []byte(raw))
	}
	acks, rateErrs := countBurstReplies(t, wsG)
	if acks > 120 {
		t.Fatalf("WS global bucket allowed %d acks > 120 burst", acks)
	}
	if rateErrs > 1 {
		t.Fatalf("WS global bucket emitted %d rate error notifications (>1 per 5s)", rateErrs)
	}
	if acks == 120 && rateErrs == 1 {
		if v := metricCounterVal(s.metrics.String(), `goa_webui_chat_inbound_rate_limited_total{transport="ws"}`); v < 1 {
			t.Fatal("inbound_rate_limited_total{ws} not incremented")
		}
	}
}

// countBurstReplies drains reply frames until the read deadline and tallies
// acks against rate-limit notifications.
func countBurstReplies(t *testing.T, ws *websocket.Conn) (acks, rateErrs int) {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	for {
		_, raw, err := ws.ReadMessage()
		if err != nil {
			break
		}
		var e Envelope
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		if e.T == TypeChatAck {
			acks++
		} else if e.T == TypeChatError {
			rateErrs++
		}
	}
	_ = ws.SetReadDeadline(time.Time{})
	return acks, rateErrs
}

func TestChatActivationRetryableAndSingleFlight(t *testing.T) {
	t.Run("failed OnFirstClient returns 503 Retry-After 1 and later handshake retries", runActivationRetryAfterFailure)
	t.Run("concurrent callers share one single flight", runActivationSingleFlight)
	t.Run("abandoned leader timeout does not poison activation", runActivationAbandonedLeaderTimeout)
}

// runActivationRetryAfterFailure requires a failed OnFirstClient to refuse the
// handshake with 503 plus Retry-After 1 and to succeed on retry.
func runActivationRetryAfterFailure(t *testing.T) {
	t.Helper()
	var calls atomic.Int32
	env := newChatTestEnv(t, func(o *Options) {
		o.OnFirstClient = func() error {
			if calls.Add(1) == 1 {
				return errors.New("seed loop busy")
			}
			return nil
		}
	})
	ts := startChatHTTPServer(t, env.s)

	_, resp, err := dialChatWS(t, ts, "s=sess-1", nil)
	if err == nil || resp == nil || resp.StatusCode != 503 {
		t.Fatalf("expected first WS handshake 503, err=%v", err)
	}
	if resp.Header.Get("Retry-After") != "1" {
		t.Fatalf("activation Retry-After = %q, want 1", resp.Header.Get("Retry-After"))
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if aN, dN := env.hub.counts(); aN != 0 || dN != 0 {
		t.Fatalf("activation failure must not attach Hub (attach=%d detach=%d)", aN, dN)
	}

	// Retry succeeds.
	conn, ack := handshakeWS(t, ts, "s=sess-1", HelloData{})
	if ack.ClientToken == "" {
		t.Fatal("retry handshake missing client_token")
	}
	_ = mustReadWS(t, conn) // snapshot

	// Third handshake reuses s.activated without re-running OnFirstClient.
	sse := openSSEStream(t, ts, "s=sess-1", nil)
	_, _ = sse.nextHelloAck(t)
	if calls.Load() != 2 {
		t.Fatalf("OnFirstClient calls = %d, want 2 (1 failed + 1 success, then cached activated)", calls.Load())
	}
}

// runActivationSingleFlight requires concurrent callers to share one flight.
func runActivationSingleFlight(t *testing.T) {
	t.Helper()
	var calls atomic.Int32
	gate := make(chan struct{})
	started := make(chan struct{})
	env := newChatTestEnv(t, func(o *Options) {
		o.OnFirstClient = func() error {
			if calls.Add(1) == 1 {
				close(started)
			}
			<-gate
			return nil
		}
	})
	const n = 12
	errs := make(chan error, n)
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			errs <- env.s.ensureProjectorReady(context.Background())
		}()
	}
	waitSignal(t, started, time.Second, "OnFirstClient never started")
	close(gate)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	waitSignal(t, done, 2*time.Second, "concurrent ensureProjectorReady hung")
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatalf("ensureProjectorReady err = %v", e)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("OnFirstClient ran %d times concurrently, want 1", calls.Load())
	}
}

// waitSignal fails the test if ch is still open after timeout.
func waitSignal(t *testing.T, ch <-chan struct{}, timeout time.Duration, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(timeout):
		t.Fatal(msg)
	}
}

// runActivationAbandonedLeaderTimeout requires an abandoned leader to leave the
// activation retryable rather than poisoned.
func runActivationAbandonedLeaderTimeout(t *testing.T) {
	t.Helper()
	var calls atomic.Int32
	firstBlocked := make(chan struct{})
	unblock := make(chan struct{})
	var unblockOnce sync.Once
	releaseAll := func() { unblockOnce.Do(func() { close(unblock) }) }
	t.Cleanup(releaseAll)
	env := newChatTestEnv(t, func(o *Options) {
		o.OnFirstClient = func() error {
			if calls.Add(1) == 1 {
				close(firstBlocked)
				<-unblock
			}
			return nil
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := env.s.ensureProjectorReady(ctx); err == nil {
		t.Fatal("expected timeout error from ensureProjectorReady with 30ms ctx")
	}
	waitSignal(t, firstBlocked, time.Second, "OnFirstClient never entered blocking body")
	releaseAll()

	// Retry succeeds cleanly.
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	if err := env.s.ensureProjectorReady(ctx2); err != nil {
		t.Fatalf("retry after timeout failed: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("OnFirstClient calls = %d, want 2", calls.Load())
	}
}

// blockingWriter blocks in writeItem until c.closed (or release) so slow-client
// queue overflow is driven deterministically by Projector.Emit fanout.
type blockingWriter struct {
	c       *chatConn
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *blockingWriter) writeText(raw []byte) error { return nil }
func (w *blockingWriter) writeItem(it queueItem) error {
	w.once.Do(func() { close(w.entered) })
	select {
	case <-w.release:
		return nil
	case <-w.c.closed:
		return errors.New("blocked writer closed")
	}
}
func (w *blockingWriter) writeControl(kind int, data []byte) error { return nil }
func (w *blockingWriter) writeKeepalive() error                    { return nil }
func (w *blockingWriter) flush() error                             { return nil }

func TestSlowConsumerDoesNotStallProjector(t *testing.T) {
	env := newChatTestEnv(t, nil)
	s := env.s

	slowC := s.newChatConn("ws")
	slowC.mode = "driver"
	slowC.clientID = testClientID(801)
	slowC.maxQItems = 4
	slowC.maxQBytes = 1 << 20
	bw := &blockingWriter{c: slowC, entered: make(chan struct{}), release: make(chan struct{})}
	slowC.tw = bw

	fastC := s.newChatConn("sse")
	fastC.mode = "driver"
	fastC.clientID = testClientID(802)
	fastC.maxQItems = 1000
	fastC.maxQBytes = 1 << 20
	fr := newChanRecordingWriter()
	fastC.tw = fr

	s.proj.mu.Lock()
	s.conns[slowC] = struct{}{}
	s.tokens[slowC.token] = slowC
	s.liveConns.Add(1)
	s.conns[fastC] = struct{}{}
	s.tokens[fastC.token] = fastC
	s.liveConns.Add(1)
	s.proj.mu.Unlock()

	slowC.writerOnce.Do(func() { go slowC.writeLoop() })
	fastC.writerOnce.Do(func() { go fastC.writeLoop() })

	// Emit first item: slow writer pops it and blocks in writeItem; fast writer records seq=1.
	env.proj.Emit([]Op{noticeOp(t, "ev-1")})
	waitEnteredBlockingWrite(t, bw)

	// Enqueue enough events to collapse slowC to marker and then exceed 2*maxI post-marker budget.
	start := time.Now()
	for i := 2; i <= 60; i++ {
		env.proj.Emit([]Op{noticeOp(t, fmt.Sprintf("ev-%d", i))})
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("60 Projector.Emit calls stalled for %s behind slow consumer", elapsed)
	}

	// Fast consumer still receives contiguous seq=1..60 without loss.
	assertFastConsumerContiguous(t, fr, 60)
	assertSlowConsumerDropped(t, s, slowC, bw)
	s.detachConn(fastC, "session ended")
	<-fastC.writerDone
}

// waitEnteredBlockingWrite blocks until the slow writer is inside writeItem.
func waitEnteredBlockingWrite(t *testing.T, bw *blockingWriter) {
	t.Helper()
	select {
	case <-bw.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("slow writer never entered blocking writeItem")
	}
}

// assertFastConsumerContiguous requires want contiguous sequenced events with
// no gaps on the fast consumer channel.
func assertFastConsumerContiguous(t *testing.T, fr *chanRecordingWriter, want int) {
	t.Helper()
	lastFast := uint64(0)
	for gotSeqs := 0; gotSeqs < want; {
		select {
		case it := <-fr.items:
			var e Envelope
			_ = json.Unmarshal(it.raw, &e)
			if e.Seq == nil || *e.Seq != lastFast+1 {
				t.Fatalf("fast consumer seq discontinuity: got %v want %d", e.Seq, lastFast+1)
			}
			lastFast = *e.Seq
			gotSeqs++
		case <-time.After(2 * time.Second):
			t.Fatalf("fast consumer stalled at seq %d", lastFast)
		}
	}
}

// assertSlowConsumerDropped checks the slow client was detached once, both
// drop metrics fired, and its write loop exited.
func assertSlowConsumerDropped(t *testing.T, s *Server, slowC *chatConn, bw *blockingWriter) {
	t.Helper()
	if s.isLiveConn(slowC) {
		t.Fatal("slow consumer was not detached after exceeding marker budget")
	}
	if v := metricCounterVal(s.metrics.String(), `goa_webui_chat_slow_clients_dropped_total`); v != 1 {
		t.Fatalf("slow_clients_dropped_total = %d, want 1", v)
	}
	if v := metricCounterVal(s.metrics.String(), `goa_webui_chat_disconnects_total{reason="slow_client"}`); v != 1 {
		t.Fatalf("disconnects_total{slow_client} = %d, want 1", v)
	}
	select {
	case <-slowC.writerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("slow writeLoop did not exit after detach")
	}
	close(bw.release)
}

func TestChatRotationAndServerClose(t *testing.T) {
	t.Run("rotateOnLoop single snapshot metric, FIFO order, token survival and dedup", runRotationSnapshotAndDedup)
	t.Run("CAS Close sends chat.bye and close 1000, rejects new handshakes with 503 session_ended", runServerCloseByeAndRefusals)
}

// runRotationSnapshotAndDedup drives one generation change across two WS
// drivers and an SSE viewer and checks the single shared rotation snapshot.
func runRotationSnapshotAndDedup(t *testing.T) {
	t.Helper()
	env := newChatTestEnv(t, nil)
	s := env.s
	ts := startChatHTTPServer(t, s)

	ws1, ack1, ws2, st, oldEpoch := connectRotationPeers(t, env, ts)
	s.SetChatTapHooks(func() RotationSeed {
		return RotationSeed{Items: []ChatItem{{ID: "seed-1", Kind: "user", Markdown: "seeded"}}}
	})

	env.setSessionID("sess-2")
	beforeRot := metricCounterVal(s.metrics.String(), `goa_webui_chat_snapshots_total{reason="session_rotated"}`)
	s.NotifySessionGenerationChanged("new")

	if got := metricCounterVal(s.metrics.String(), `goa_webui_chat_snapshots_total{reason="session_rotated"}`); got != beforeRot+1 {
		t.Fatalf("session_rotated snapshot metric delta = %d, want +1 (shared snapshot across 3 conns)", got-beforeRot)
	}
	newEpoch := s.proj.CurrentEpoch()
	if newEpoch == oldEpoch || newEpoch == "" {
		t.Fatalf("rotation did not mint new epoch: old=%q new=%q", oldEpoch, newEpoch)
	}

	assertRotationEnvelopes(t, ws1, ws2, st, newEpoch)
	assertRotationCancelScope(t, env)
	assertPostRotationTokenSurvives(t, env, ws1, ack1.ClientToken, newEpoch)
	assertDuplicateRotationNoOp(t, s)
	assertSameIDRestoreRotates(t, s, ws1)
}

// connectRotationPeers opens two WS drivers and one SSE viewer against a fresh
// server, seeds one ui.modal op so the rotation reset is observable, and
// returns the connections plus the pre-rotation epoch.
func connectRotationPeers(t *testing.T, env *chatTestEnv, ts *httptest.Server) (*websocket.Conn, HelloAckData, *websocket.Conn, *sseTestStream, string) {
	t.Helper()
	s := env.s
	ws1, ack1 := handshakeWS(t, ts, "s=sess-1", HelloData{ClientID: testClientID(1)})
	wsSnap1 := mustReadWS(t, ws1)
	ws2, _ := handshakeWS(t, ts, "s=sess-1", HelloData{ClientID: testClientID(2)})
	_ = mustReadWS(t, ws2)
	st := openSSEStream(t, ts, "s=sess-1&ci="+testClientID(3), nil)
	_, _ = st.nextHelloAck(t)
	_ = st.next(t) // sse snapshot
	// Populate old RecentModals via ui.modal op so rotation reset is observable.
	s.proj.Emit([]Op{{Op: OpUIModal, Data: mustJSONRaw(t, UIModalData{ModalID: "0123456789abcdef", Kind: "output", Title: "old", Content: "old"})}})
	for _, ws := range []*websocket.Conn{ws1, ws2} {
		_ = mustReadWS(t, ws) // ui.modal chat.events
	}
	_ = st.next(t) // sse ui.modal chat.events
	if len(s.proj.Snapshot().RecentModals) != 1 {
		t.Fatal("precondition: ui.modal op should populate RecentModals")
	}
	return ws1, ack1, ws2, st, wsSnap1.Epoch
}

// assertRotationEnvelopes checks every transport received session.rotated
// followed by a fresh seq=0 snapshot with no retained modals.
func assertRotationEnvelopes(t *testing.T, ws1, ws2 *websocket.Conn, st *sseTestStream, newEpoch string) {
	t.Helper()
	for _, ws := range []*websocket.Conn{ws1, ws2} {
		rEnv := mustReadWS(t, ws)
		assertSessionRotatedEnv(t, rEnv, "sess-1", "sess-2", newEpoch, "new")
		snapEnv := mustReadWS(t, ws)
		assertRotationSnapshotEnv(t, snapEnv, "sess-2", newEpoch)
	}
	sseRot := st.next(t)
	if sseRot.hasID || sseRot.env.T != TypeSessionRotated {
		t.Fatalf("SSE session.rotated must have no id: line: %+v", sseRot)
	}
	assertSessionRotatedEnv(t, sseRot.env, "sess-1", "sess-2", newEpoch, "new")
	sseSnap := st.next(t)
	if !sseSnap.hasID || sseSnap.id != "0" {
		t.Fatalf("SSE rotation baseline snapshot must emit id: 0, got hasID=%v id=%q", sseSnap.hasID, sseSnap.id)
	}
	assertRotationSnapshotEnv(t, sseSnap.env, "sess-2", newEpoch)
}

// assertRotationCancelScope verifies the broker CancelScope("*", "session_changed") ran.
func assertRotationCancelScope(t *testing.T, env *chatTestEnv) {
	t.Helper()
	cancels := env.broker.cancelReasons()
	if len(cancels) == 0 || cancels[0][0] != "*" || cancels[0][1] != "session_changed" {
		t.Fatalf("broker CancelScope on rotation = %+v", cancels)
	}
}

// assertPostRotationTokenSurvives proves the pre-rotation client_token still
// resolves to the same live conn and that a live emit lands in the new epoch.
func assertPostRotationTokenSurvives(t *testing.T, env *chatTestEnv, ws1 *websocket.Conn, token, newEpoch string) {
	t.Helper()
	env.proj.Emit([]Op{noticeOp(t, "new-epoch-1")})
	e1 := mustReadWS(t, ws1)
	if e1.T != TypeChatEvents || e1.Seq == nil || *e1.Seq != 1 || e1.Epoch != newEpoch {
		t.Fatalf("first post-rotation event wrong: %+v", e1)
	}
	// Old token still resolves to the same live connection (post-rotation ?s= uses live sess-2).
	rec := env.postActionJSON("/chat/actions?s=sess-2", Envelope{
		V: 1, T: "chat.action", ID: "post-rot-cancel", Data: json.RawMessage(`{"kind":"turn.cancel","body":{}}`),
	}, token, nil)
	assertChatAckOK(t, rec, "post-rot-cancel", false)
}

// assertDuplicateRotationNoOp proves a duplicate detector call in the same
// generation with an unchanged SessionID is a no-op.
func assertDuplicateRotationNoOp(t *testing.T, s *Server) {
	t.Helper()
	beforeDup := metricCounterVal(s.metrics.String(), `goa_webui_chat_snapshots_total{reason="session_rotated"}`)
	s.RotateOnLoop("external")
	if got := metricCounterVal(s.metrics.String(), `goa_webui_chat_snapshots_total{reason="session_rotated"}`); got != beforeDup {
		t.Fatalf("duplicate rotation in same generation incremented metric: %d -> %d", beforeDup, got)
	}
}

// assertSameIDRestoreRotates proves a same-ID restore still rotates the epoch
// when the session generation bumped.
func assertSameIDRestoreRotates(t *testing.T, s *Server, ws1 *websocket.Conn) {
	t.Helper()
	s.BumpSessionGenOnLoop("restore")
	rEnv := mustReadWS(t, ws1)
	assertSessionRotatedEnv(t, rEnv, "sess-2", "sess-2", s.proj.CurrentEpoch(), "restore")
	_ = mustReadWS(t, ws1) // snapshot seq 0
}

// runServerCloseByeAndRefusals drives a concurrent CAS Close and checks every
// transport observes the bye/close contract plus post-close refusals.
func runServerCloseByeAndRefusals(t *testing.T) {
	t.Helper()
	env := newChatTestEnv(t, nil)
	s := env.s
	ts := startChatHTTPServer(t, s)

	ws1, _ := handshakeWS(t, ts, "s=sess-1", HelloData{})
	_ = mustReadWS(t, ws1)
	ws2, _ := handshakeWS(t, ts, "s=sess-1", HelloData{})
	_ = mustReadWS(t, ws2)
	st := openSSEStream(t, ts, "s=sess-1", nil)
	_, _ = st.nextHelloAck(t)
	_ = st.next(t)
	if s.Clients() != 3 {
		t.Fatalf("Clients() = %d, want 3", s.Clients())
	}

	assertConcurrentCloseIdempotent(t, s)
	for _, ws := range []*websocket.Conn{ws1, ws2} {
		assertWSShutdownByeAndClose1000(t, ws)
	}
	assertSSEShutdownBye(t, st)
	assertPostCloseHandshakeRefusals(t, ts)
}

// assertConcurrentCloseIdempotent proves 8 concurrent Close calls shut down
// once and release every client slot.
func assertConcurrentCloseIdempotent(t *testing.T, s *Server) {
	t.Helper()
	// Concurrent Close calls — only one performs shutdown.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Close("session ended")
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("concurrent Close calls hung")
	}
	if s.Clients() != 0 {
		t.Fatalf("Clients() after Close = %d, want 0", s.Clients())
	}
}

// assertWSShutdownByeAndClose1000 drains one WS conn until the server close
// frame and requires chat.bye("session ended") plus close code 1000.
func assertWSShutdownByeAndClose1000(t *testing.T, ws *websocket.Conn) {
	t.Helper()
	// Drain remaining queued frames until CloseError 1000 (chat.bye written via writeText).
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	sawBye := false
	gotCode := 0
	for i := 0; i < 10; i++ {
		mt, raw, err := ws.ReadMessage()
		if err != nil {
			gotCode = wsCloseCode(err)
			break
		}
		if wsShutdownByeSeen(t, mt, raw) {
			sawBye = true
		}
	}
	if !sawBye || gotCode != 1000 {
		t.Fatalf("WS shutdown got sawBye=%v closeCode=%d, want true/1000", sawBye, gotCode)
	}
}

// wsCloseCode extracts the peer close code from a read error, or 0.
func wsCloseCode(err error) int {
	var ce *websocket.CloseError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return 0
}

// wsShutdownByeSeen reports whether one frame is the expected chat.bye.
func wsShutdownByeSeen(t *testing.T, mt int, raw []byte) bool {
	t.Helper()
	if mt != websocket.TextMessage {
		return false
	}
	var e Envelope
	if json.Unmarshal(raw, &e) != nil || e.T != TypeChatBye {
		return false
	}
	return decodeData[ByeData](t, e.Data).Reason == "session ended"
}

// assertSSEShutdownBye requires the SSE stream to end cleanly after a
// chat.bye("session ended") that carries no id.
func assertSSEShutdownBye(t *testing.T, st *sseTestStream) {
	t.Helper()
	sawSSEBye := false
	timeout := time.After(2 * time.Second)
	for {
		select {
		case ev, ok := <-st.events:
			if !ok {
				if !sawSSEBye {
					t.Fatal("SSE stream ended without chat.bye")
				}
				return
			}
			sawSSEBye = sawSSEBye || assertSSEByeFrame(t, ev)
		case <-timeout:
			t.Fatal("SSE stream did not end after Close")
		}
	}
}

// assertSSEByeFrame reports whether the event is the expected chat.bye frame
// and rejects an id-bearing one.
func assertSSEByeFrame(t *testing.T, ev sseEvent) bool {
	t.Helper()
	if ev.env.T != TypeChatBye || decodeData[ByeData](t, ev.env.Data).Reason != "session ended" {
		return false
	}
	if ev.hasID {
		t.Fatal("chat.bye must not carry SSE id")
	}
	return true
}

// assertPostCloseHandshakeRefusals proves both transports refuse new
// connections after Close with HTTP 503 session_ended.
func assertPostCloseHandshakeRefusals(t *testing.T, ts *httptest.Server) {
	t.Helper()
	body, _ := dialWSRefusal(t, ts, "s=sess-1", nil, 503)
	if !strings.Contains(body, `"code":"session_ended"`) {
		t.Fatalf("post-close WS body = %s", body)
	}
	sseResp, err := http.Get(ts.URL + "/events?plane=chat&s=sess-1")
	if err != nil {
		t.Fatal(err)
	}
	sb, _ := io.ReadAll(sseResp.Body)
	_ = sseResp.Body.Close()
	if sseResp.StatusCode != 503 || !strings.Contains(string(sb), `"code":"session_ended"`) {
		t.Fatalf("post-close SSE status=%d body=%s", sseResp.StatusCode, sb)
	}
}

func assertSessionRotatedEnv(t *testing.T, env Envelope, oldSID, newSID, newEpoch, reason string) {
	t.Helper()
	if env.T != TypeSessionRotated || env.Seq != nil || env.ID != "" || env.Epoch != newEpoch {
		t.Fatalf("session.rotated envelope meta wrong: %+v", env)
	}
	d := decodeData[SessionRotatedData](t, env.Data)
	if d.OldSessionID != oldSID || d.NewSessionID != newSID || d.NewEpoch != newEpoch || d.Reason != reason {
		t.Fatalf("SessionRotatedData = %+v, want old=%s new=%s epoch=%s reason=%s", d, oldSID, newSID, newEpoch, reason)
	}
}

func assertRotationSnapshotEnv(t *testing.T, env Envelope, wantSID, wantEpoch string) {
	t.Helper()
	if env.T != TypeChatSnapshot || env.Seq == nil || *env.Seq != 0 || env.Epoch != wantEpoch {
		t.Fatalf("rotation snapshot envelope meta wrong: %+v", env)
	}
	snap := decodeData[Snapshot](t, env.Data)
	if snap.Seq != 0 || snap.Epoch != wantEpoch || snap.SessionID != wantSID || len(snap.RecentModals) != 0 {
		t.Fatalf("rotation snapshot data wrong: seq=%d epoch=%s sid=%s modals=%d", snap.Seq, snap.Epoch, snap.SessionID, len(snap.RecentModals))
	}
}

func TestChatHubControlsAndWSResyncThrottle(t *testing.T) {
	env := newChatTestEnv(t, nil)
	s := env.s
	ts := startChatHTTPServer(t, s)

	ws, ack := handshakeWS(t, ts, "s=sess-1", HelloData{ClientID: testClientID(70)})
	// The snapshot carries no latency contract of its own; shared CI runners
	// under -race have exceeded the default 2s read window on setup.
	_ = mustReadWSWithTimeout(t, ws, 10*time.Second) // initial snapshot
	c := tokenConn(t, s, ack.ClientToken)

	assertHubErrorFrameStripsANSI(t, ws, c)
	assertHubReadOnlyCtrlFrame(t, ws, c)
	assertCtrlEnvelopeRejectsDisallowedOp(t)
	assertWSResyncBurstThrottle(t, s, ws)
	assertHandleHubClose1001(t, s, ws, c)
}

// tokenConn returns the live connection registered for a handshake token.
func tokenConn(t *testing.T, s *Server, token string) *chatConn {
	t.Helper()
	s.proj.mu.Lock()
	c := s.tokens[token]
	s.proj.mu.Unlock()
	if c == nil {
		t.Fatal("handshaked token missing in s.tokens")
	}
	return c
}

// assertHubErrorFrameStripsANSI drives a Hub error control and verifies the
// resulting chat.error frame is non-fatal and ANSI-free.
func assertHubErrorFrameStripsANSI(t *testing.T, ws *websocket.Conn, c *chatConn) {
	t.Helper()
	c.HandleHubControl("error", "sess-1", "bad thing \x1b[31mred\x1b[0m")
	e := mustReadWS(t, ws)
	if e.T != TypeChatError || e.Seq != nil {
		t.Fatalf("Hub error frame = %+v", e)
	}
	ed := decodeData[ErrorData](t, e.Data)
	if ed.Code != "server_error" || ed.Fatal || strings.Contains(ed.Message, "\x1b") {
		t.Fatalf("Hub error chat.error data = %+v", ed)
	}
}

// assertHubReadOnlyCtrlFrame drives a Hub read_only control and verifies the
// read-only flag flips immediately and a status.changed chat.ctrl frame lands.
func assertHubReadOnlyCtrlFrame(t *testing.T, ws *websocket.Conn, c *chatConn) {
	t.Helper()
	c.HandleHubControl("read_only", "sess-1", "hub viewer policy")
	if !c.readOnly.Load() || !c.effectiveReadOnly() {
		t.Fatal("Hub read_only did not set c.readOnly atomically")
	}
	ctrlEnv := mustReadWS(t, ws)
	if ctrlEnv.T != TypeChatCtrl || ctrlEnv.Seq != nil || ctrlEnv.ID != "" || ctrlEnv.Epoch != "" {
		t.Fatalf("chat.ctrl envelope invariants broken: %+v", ctrlEnv)
	}
	assertStatusChangedCtrlOp(t, ctrlEnv, c.clientID)
}

// assertStatusChangedCtrlOp requires the chat.ctrl payload to be an allowlisted
// status.changed op addressed to clientID with readOnly=true.
func assertStatusChangedCtrlOp(t *testing.T, ctrlEnv Envelope, clientID string) {
	t.Helper()
	var op Op
	if err := json.Unmarshal(ctrlEnv.Data, &op); err != nil || op.Op != OpStatusChanged || op.TargetClientID != clientID {
		t.Fatalf("chat.ctrl inner op = %+v (%v)", op, err)
	}
	var patch StatusPatch
	_ = json.Unmarshal(op.Data, &patch)
	if patch.ReadOnly == nil || !*patch.ReadOnly {
		t.Fatalf("chat.ctrl status patch = %+v", patch)
	}
}

// assertCtrlEnvelopeRejectsDisallowedOp proves NewCtrlEnvelope is an allowlist.
func assertCtrlEnvelopeRejectsDisallowedOp(t *testing.T) {
	t.Helper()
	if _, err := NewCtrlEnvelope(OpMessageUpsert, map[string]any{}); err == nil {
		t.Fatal("NewCtrlEnvelope allowed disallowed op message.upsert")
	}
}

// assertWSResyncBurstThrottle proves the per-conn chat.resync bucket allows a
// burst of 5 on the frozen clock and silently drops the 6th (no chat.ack).
func assertWSResyncBurstThrottle(t *testing.T, s *Server, ws *websocket.Conn) {
	t.Helper()
	beforeThrottled := metricCounterVal(s.metrics.String(), `goa_webui_chat_resync_requests_total{result="throttled"}`)
	for i := 0; i < 6; i++ {
		sendWSEnvelope(t, ws, Envelope{V: 1, T: TypeChatResync, Data: mustJSONRaw(t, ResyncData{
			ForceSnapshot: true, Epoch: s.proj.CurrentEpoch(),
		})})
	}
	// Send a ping after resyncs and collect until we've seen its ack AND 5 snapshots.
	sendWSEnvelope(t, ws, Envelope{V: 1, T: TypeChatAction, ID: "ping-after-resync", Data: json.RawMessage(`{"kind":"ping","body":{}}`)})
	snaps, pingAcks, otherAcks := collectResyncBurst(t, ws)
	if snaps != 5 || pingAcks != 1 || otherAcks != 0 {
		t.Fatalf("WS resync burst got snaps=%d pingAcks=%d otherAcks=%d, want 5/1/0", snaps, pingAcks, otherAcks)
	}
	if v := metricCounterVal(s.metrics.String(), `goa_webui_chat_resync_requests_total{result="throttled"}`); v != beforeThrottled+1 {
		t.Fatalf("WS throttled resync metric delta = %d, want 1", v-beforeThrottled)
	}
}

// collectResyncBurst drains frames until 5 snapshots and the ping ack arrive,
// counting stray acks separately. Throttle semantics here are count-based, not
// latency-based, so reads use a generous window; loaded shared runners under
// -race have exceeded the 2s default while serializing 5 forced snapshots.
func collectResyncBurst(t *testing.T, ws *websocket.Conn) (snaps, pingAcks, otherAcks int) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline) && (snaps < 5 || pingAcks < 1); {
		e := mustReadWSWithTimeout(t, ws, 10*time.Second)
		switch e.T {
		case TypeChatSnapshot:
			snaps++
		case TypeChatAck:
			if e.ID == "ping-after-resync" {
				pingAcks++
			} else {
				otherAcks++
			}
		}
	}
	return snaps, pingAcks, otherAcks
}

// assertHandleHubClose1001 verifies HandleHubClose shuts down with close 1001
// (no chat.bye) and releases the client slot.
func assertHandleHubClose1001(t *testing.T, s *Server, ws *websocket.Conn, c *chatConn) {
	t.Helper()
	c.HandleHubClose()
	_, closeCode := readWSUntilClose(t, ws, 2*time.Second)
	if closeCode != 1001 {
		t.Fatalf("HandleHubClose WS close code = %d, want 1001", closeCode)
	}
	waitUntilCond(t, 2*time.Second, func() bool { return s.Clients() == 0 })
}
