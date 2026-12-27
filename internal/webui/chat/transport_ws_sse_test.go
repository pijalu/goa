package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestTransportSSEAndWSParity(t *testing.T) {
	env := newChatTestEnv(t, nil)
	s := env.s
	ts := startChatHTTPServer(t, s)

	// Seed 2 events before connect so initial snapshot cut is seq=2.
	env.proj.Emit([]Op{noticeOp(t, "pre-1")})
	env.proj.Emit([]Op{noticeOp(t, "pre-2")})
	epoch := s.proj.CurrentEpoch()

	ws, wsAck := handshakeWS(t, ts, "s=sess-1", HelloData{ClientID: testClientID(101)})
	assertHexLen(t, "ws client_token", wsAck.ClientToken, 32)
	if wsAck.ClientID != testClientID(101) || wsAck.Role != "driver" || wsAck.ReadOnly {
		t.Fatalf("ws hello_ack unexpected: %+v", wsAck)
	}
	wsSnapEnv := mustReadWS(t, ws)
	if wsSnapEnv.T != TypeChatSnapshot || wsSnapEnv.Seq == nil || *wsSnapEnv.Seq != 2 {
		t.Fatalf("ws second envelope = %+v, want snapshot at seq=2", wsSnapEnv)
	}

	st := openSSEStream(t, ts, "s=sess-1&ci="+testClientID(102), nil)
	_, sseAck := st.nextHelloAck(t)
	assertHexLen(t, "sse client_token", sseAck.ClientToken, 32)
	if sseAck.ClientToken == wsAck.ClientToken {
		t.Fatal("WS and SSE connections share client_token (must be fresh per connection)")
	}
	if sseAck.ClientID != testClientID(102) {
		t.Fatalf("SSE client_id = %q", sseAck.ClientID)
	}
	sseSnapEv := st.next(t)
	if sseSnapEv.env.T != TypeChatSnapshot || !sseSnapEv.hasID || sseSnapEv.id != "2" {
		t.Fatalf("SSE snapshot event = id:%q hasID:%v t:%s", sseSnapEv.id, sseSnapEv.hasID, sseSnapEv.env.T)
	}
	if sseSnapEv.env.Seq == nil || *sseSnapEv.env.Seq != 2 {
		t.Fatalf("SSE snapshot seq = %v, want 2", sseSnapEv.env.Seq)
	}
	if s.Clients() != 2 {
		t.Fatalf("Clients() = %d, want 2", s.Clients())
	}

	// Emit live batches: WS and SSE must receive identical sequenced chat.events.
	batches := [][]Op{
		{noticeOp(t, "live-3")},
		{noticeOp(t, "live-4a"), noticeOp(t, "live-4b")},
		{{Op: OpComposerPrefill, TargetClientID: wsAck.ClientID, Data: mustJSONRaw(t, map[string]any{"text": "hi", "mode": "append"})}},
		{noticeOp(t, "live-6")},
	}
	for _, b := range batches {
		env.proj.Emit(b)
	}

	expectedSeq := uint64(3)
	for range batches {
		wEnv := mustReadWS(t, ws)
		sEv := st.next(t)
		assertParityEvent(t, wEnv, sEv, epoch, expectedSeq)
		expectedSeq++
	}

	// Close WS and reconnect with delta resume since=4 (receives seq=5 and seq=6).
	_ = ws.Close()
	waitUntilCond(t, 2*time.Second, func() bool { return s.Clients() == 1 })

	ws2, wsAck2 := handshakeWS(t, ts, "s=sess-1", HelloData{ClientID: testClientID(101), Since: 4, Epoch: epoch})
	if !wsAck2.Resumed {
		t.Fatalf("expected Resumed=true for matching-epoch since=4 hello_ack: %+v", wsAck2)
	}
	if wsAck2.ClientToken == wsAck.ClientToken || wsAck2.ClientToken == sseAck.ClientToken {
		t.Fatal("reconnect did not issue fresh client_token")
	}
	for _, wantSeq := range []uint64{5, 6} {
		wEnv := mustReadWS(t, ws2)
		if wEnv.T != TypeChatEvents || wEnv.Seq == nil || *wEnv.Seq != wantSeq {
			t.Fatalf("delta catch-up envelope = %+v, want chat.events seq=%d", wEnv, wantSeq)
		}
	}

	// Duplicate live clientID on a new WS gets a fresh distinct clientID while SSE keeps its own.
	_, dupAck := handshakeWS(t, ts, "s=sess-1", HelloData{ClientID: testClientID(102)})
	if dupAck.ClientID == testClientID(102) || !validClientID(dupAck.ClientID) {
		t.Fatalf("duplicate live clientID not deduped: %+v", dupAck)
	}

	// WS chat.resync (no ack, catch-up pushed on q; delta resync has no hello_ack).
	beforeAccepted := metricCounterVal(s.metrics.String(), `goa_webui_chat_resync_requests_total{result="accepted"}`)
	env.proj.Emit([]Op{noticeOp(t, "post-dup")}) // seq=7
	// Drain ws2 live event seq=7 emitted above so next is resync output.
	drainEnv := mustReadWS(t, ws2)
	if drainEnv.T != TypeChatEvents {
		t.Fatalf("expected live chat.events on ws2, got %s", drainEnv.T)
	}
	sendWSEnvelope(t, ws2, Envelope{V: ProtocolVersion, T: TypeChatResync, Data: mustJSONRaw(t, ResyncData{
		Since: 0, Epoch: env.proj.CurrentEpoch(), ForceSnapshot: true,
	})})
	reSnap := mustReadWS(t, ws2)
	if reSnap.T != TypeChatSnapshot {
		t.Fatalf("resync response envelope = %s, want chat.snapshot", reSnap.T)
	}
	if metricCounterVal(s.metrics.String(), `goa_webui_chat_resync_requests_total{result="accepted"}`) != beforeAccepted+1 {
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
	once   sync.Once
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

	// Emit 3 single-op batches with writeLoop NOT started yet:
	// 1 and 2 fit (maxI=2); 3 overflows and collapses q to a single zero-cost marker.
	for i := 0; i < 3; i++ {
		env.proj.Emit([]Op{noticeOp(t, fmt.Sprintf("pre-%d", i+1))})
	}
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

	// Post-marker arrivals queue behind the marker (up to 2*maxI budget).
	for i := 0; i < 4; i++ {
		env.proj.Emit([]Op{noticeOp(t, fmt.Sprintf("post-%d", i+4))})
	}
	c.qmu.Lock()
	postLen := len(c.q)
	c.qmu.Unlock()
	if postLen != 5 { // marker + 4 retained arrivals
		t.Fatalf("expected marker + 4 post-marker items, got len=%d", postLen)
	}

	// Start single writer and concurrently emit more sequenced ops.
	c.writerOnce.Do(func() { go c.writeLoop() })
	doneEmit := make(chan struct{})
	go func() {
		defer close(doneEmit)
		for i := 8; i <= 120; i++ {
			env.proj.Emit([]Op{noticeOp(t, fmt.Sprintf("burst-%d", i))})
		}
	}()

	// First writeItem must be the overflow snapshot (head of c.q was marker).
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
	lastSeq := *snapEnv.Seq
	sawEvents := 0
	deadline := time.Now().Add(2 * time.Second)
	for sawEvents < 60 {
		select {
		case it := <-rec.items:
			if it.snapMarker {
				t.Fatal("snapMarker must never be written to transport")
			}
			var env Envelope
			if err := json.Unmarshal(it.raw, &env); err != nil {
				t.Fatal(err)
			}
			if env.T == TypeChatSnapshot {
				if env.Seq == nil {
					t.Fatal("snapshot missing env.Seq")
				}
				// Overlapping snapshot allowed only at >= current cut.
				if *env.Seq < lastSeq {
					t.Fatalf("stale snapshot seq=%d < lastSeq=%d written", *env.Seq, lastSeq)
				}
				lastSeq = *env.Seq
				continue
			}
			if env.T != TypeChatEvents || env.Seq == nil {
				t.Fatalf("unexpected envelope on q after snapshot: t=%s seq=%v", env.T, env.Seq)
			}
			if *env.Seq != lastSeq+1 {
				t.Fatalf("seq gap/overlap after snapshot: got seq=%d, expected %d (snapshot cut was %d)", *env.Seq, lastSeq+1, *snapEnv.Seq)
			}
			lastSeq = *env.Seq
			sawEvents++
		case <-time.After(time.Until(deadline)):
			t.Fatalf("timed out after receiving %d contiguous events after snapshot cut=%d", sawEvents, *snapEnv.Seq)
		}
	}
	<-doneEmit

	// Writer-local highWater filter proof on a standalone writer-local probe.
	probe := &chatConn{highWater: lastSeq, hasWrittenSeq: true}
	if probe.shouldWriteItem(queueItem{seq: lastSeq, isSnapshot: false}) {
		t.Fatal("duplicate sequenced event at highWater must be filtered by writer")
	}
	if !probe.shouldWriteItem(queueItem{seq: lastSeq + 1, isSnapshot: false}) {
		t.Fatal("next contiguous seq > highWater must pass writer filter")
	}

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
	t.Run("origin, unknown session, refused hub and pre-upgrade auth", func(t *testing.T) {
		env := newChatTestEnv(t, nil)
		ts := startChatHTTPServer(t, env.s)

		// Cross-site Origin -> 403 JSON origin_rejected before upgrade.
		_, resp, err := dialChatWS(t, ts, "s=sess-1", http.Header{"Origin": []string{"http://evil.example"}})
		if err == nil || resp == nil || resp.StatusCode != 403 {
			t.Fatalf("expected 403 handshake failure, err=%v resp=%+v", err, resp)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()

		// Unknown ?s= -> 404 JSON not_found.
		_, resp, err = dialChatWS(t, ts, "s=unknown-session", nil)
		if err == nil || resp == nil || resp.StatusCode != 404 {
			t.Fatalf("expected 404 for unknown s, err=%v", err)
		}
		_ = resp.Body.Close()

		// Hub AttachChat refused -> 503 viewer_limit_reached + Retry-After: 5 + detach once + refused metric.
		env.hub.mu.Lock()
		env.hub.refused = true
		env.hub.mu.Unlock()
		_, resp, err = dialChatWS(t, ts, "s=sess-1", nil)
		if err == nil || resp == nil || resp.StatusCode != 503 {
			t.Fatalf("expected 503 viewer_limit_reached, err=%v", err)
		}
		if ra := resp.Header.Get("Retry-After"); ra != "5" {
			t.Fatalf("Retry-After = %q, want 5", ra)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if !strings.Contains(string(b), `"code":"viewer_limit_reached"`) {
			t.Fatalf("refusal body = %s", b)
		}
		if _, dN := env.hub.counts(); dN != 1 {
			t.Fatalf("refused Hub detach count = %d, want 1", dN)
		}
		if v := metricCounterVal(env.s.metrics.String(), `goa_webui_chat_connections_total{outcome="refused"}`); v != 1 {
			t.Fatalf("connections_total{refused} = %d, want 1", v)
		}

		// SSE refused also 503 + Retry-After 5 and releases slot.
		sseResp, err := http.Get(ts.URL + "/events?plane=chat&s=sess-1")
		if err != nil {
			t.Fatal(err)
		}
		_ = sseResp.Body.Close()
		if sseResp.StatusCode != 503 || sseResp.Header.Get("Retry-After") != "5" {
			t.Fatalf("SSE refused status=%d Retry-After=%q", sseResp.StatusCode, sseResp.Header.Get("Retry-After"))
		}
		if _, dN := env.hub.counts(); dN != 2 {
			t.Fatalf("Hub detach count after SSE refusal = %d, want 2", dN)
		}
	})

	t.Run("pre-hello close codes matrix", func(t *testing.T) {
		env := newChatTestEnv(t, nil)
		ts := startChatHTTPServer(t, env.s)

		cases := []struct {
			name      string
			frameType int
			payload   string
			wantCode  int
			wantErrC  string
		}{
			{"non-hello JSON", websocket.TextMessage, `{"v":1,"t":"chat.ping"}`, 1002, "expected_hello"},
			{"malformed JSON", websocket.TextMessage, `{"t":`, 1002, "expected_hello"},
			{"non-object JSON", websocket.TextMessage, `[1,2]`, 1002, "expected_hello"},
			{"binary first frame", websocket.BinaryMessage, `{"t":"chat.hello"}`, 1002, "expected_hello"},
			{"unsupported v", websocket.TextMessage, `{"v":2,"t":"chat.hello","data":{}}`, 1008, "unsupported_version"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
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
			})
		}

		// Hello timeout 60ms -> chat.error expected_hello + close 1008 (never 1002).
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
	})
}

func TestWSPostHelloCloseCodesAndActions(t *testing.T) {
	t.Run("binary, unsupported v, 10 bad frames, peer close 1000", func(t *testing.T) {
		env := newChatTestEnv(t, nil)
		s := env.s
		ts := startChatHTTPServer(t, s)

		// Binary post-hello -> 1003 binary_not_supported.
		ws1, _ := handshakeWS(t, ts, "s=sess-1", HelloData{})
		_ = mustReadWS(t, ws1) // snapshot
		_ = ws1.WriteMessage(websocket.BinaryMessage, []byte(`{}`))
		envs, code := readWSUntilClose(t, ws1, 2*time.Second)
		if code != 1003 || len(envs) == 0 || decodeData[ErrorData](t, envs[len(envs)-1].Data).Code != "binary_not_supported" {
			t.Fatalf("binary post-hello result: code=%d envs=%+v", code, envs)
		}

		// v!=1 post-hello -> 1008 unsupported_version.
		ws2, _ := handshakeWS(t, ts, "s=sess-1", HelloData{})
		_ = mustReadWS(t, ws2)
		sendWSEnvelope(t, ws2, Envelope{V: 2, T: TypeChatResync, Data: json.RawMessage(`{}`)})
		_, code = readWSUntilClose(t, ws2, 2*time.Second)
		if code != 1008 {
			t.Fatalf("post-hello v!=1 close = %d, want 1008", code)
		}

		// 10 malformed frames within 10s -> non-fatal bad_message x9 then fatal protocol_violation close 1008.
		ws3, _ := handshakeWS(t, ts, "s=sess-1", HelloData{})
		_ = mustReadWS(t, ws3)
		beforeBad := metricCounterVal(s.metrics.String(), `goa_webui_chat_bad_frames_total`)
		for i := 0; i < 10; i++ {
			if err := ws3.WriteMessage(websocket.TextMessage, []byte(`{"v":1,"t":"not.a.real.type"}`)); err != nil {
				break
			}
		}
		envs, code = readWSUntilClose(t, ws3, 2*time.Second)
		if code != 1008 {
			t.Fatalf("10 bad frames close code = %d, want 1008", code)
		}
		sawFatalProto := false
		nonFatalCount := 0
		for _, e := range envs {
			if e.T == TypeChatError {
				ed := decodeData[ErrorData](t, e.Data)
				if ed.Code == "protocol_violation" && ed.Fatal {
					sawFatalProto = true
				} else if ed.Code == "bad_message" && !ed.Fatal {
					nonFatalCount++
				}
			}
		}
		if !sawFatalProto || nonFatalCount != 9 {
			t.Fatalf("expected 9 non-fatal bad_message + fatal protocol_violation, got nonFatal=%d fatal=%v (total envs=%d)", nonFatalCount, sawFatalProto, len(envs))
		}
		if got := metricCounterVal(s.metrics.String(), `goa_webui_chat_bad_frames_total`); got != beforeBad+10 {
			t.Fatalf("bad_frames_total delta = %d, want 10", got-beforeBad)
		}

		// Peer close 1000 -> server replies close 1000 and reason transport_closed.
		ws4, _ := handshakeWS(t, ts, "s=sess-1", HelloData{})
		_ = mustReadWS(t, ws4)
		beforeTrans := metricCounterVal(s.metrics.String(), `goa_webui_chat_disconnects_total{reason="transport_closed"}`)
		_ = ws4.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1000, "bye"), time.Now().Add(time.Second))
		_, code = readWSUntilClose(t, ws4, 2*time.Second)
		if code != 1000 {
			t.Fatalf("peer close 1000 reply code = %d, want 1000", code)
		}
		waitUntilCond(t, 2*time.Second, func() bool {
			return metricCounterVal(s.metrics.String(), `goa_webui_chat_disconnects_total{reason="transport_closed"}`) == beforeTrans+1
		})
		if s.Clients() != 0 {
			t.Fatalf("Clients() after peer close = %d, want 0", s.Clients())
		}
	})

	t.Run("WS ping, action ack on ctrlQ, bad id non-fatal, resync throttle silent", func(t *testing.T) {
		env := newChatTestEnv(t, nil)
		s := env.s
		ts := startChatHTTPServer(t, s)
		st := openSSEStream(t, ts, "s=sess-1&ci="+testClientID(44), nil)
		_, _ = st.nextHelloAck(t)
		_ = st.next(t) // SSE snapshot

		ws, _ := handshakeWS(t, ts, "s=sess-1", HelloData{})
		_ = mustReadWS(t, ws) // ws snapshot

		// Invalid action id -> non-fatal chat.error invalid_action_id (conn stays open).
		sendWSEnvelope(t, ws, Envelope{V: 1, T: TypeChatAction, ID: "bad id", Data: json.RawMessage(`{"kind":"ping","body":{}}`)})
		badEnv := mustReadWS(t, ws)
		if badEnv.T != TypeChatError || decodeData[ErrorData](t, badEnv.Data).Code != "invalid_action_id" {
			t.Fatalf("bad action id response = %+v", badEnv)
		}

		// WS ping -> chat.ack on ctrlQ with ID, never seq.
		sendWSEnvelope(t, ws, Envelope{V: 1, T: TypeChatAction, ID: "ws-ping-1", Data: json.RawMessage(`{"kind":"ping","body":{}}`)})
		pongAck := mustReadWS(t, ws)
		if pongAck.T != TypeChatAck || pongAck.ID != "ws-ping-1" || pongAck.Seq != nil {
			t.Fatalf("WS ping ack envelope = %+v", pongAck)
		}
		if !decodeData[AckData](t, pongAck.Data).OK {
			t.Fatalf("WS ping ack failed: %s", pongAck.Data)
		}

		// Mutating turn.cancel over WS -> ack only on WS ctrlQ, never pushed onto SSE stream.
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

		// WS global inbound bucket 120 burst 60: send 121 ping frames (clock frozen so no refill).
		// All 121 are non-throttled for the first 120; the 121st is dropped with <=1 chat.error.
		// Use fresh FakeClock-frozen state check via metrics delta on a fresh conn.
		wsG, _ := handshakeWS(t, ts, "s=sess-1", HelloData{})
		_ = mustReadWS(t, wsG)
		for i := 0; i < 125; i++ {
			raw := fmt.Sprintf(`{"v":1,"t":"chat.action","id":"gp%d","data":{"kind":"ping","body":{}}}`, i)
			_ = wsG.WriteMessage(websocket.TextMessage, []byte(raw))
		}
		// Drain frames with short deadline until socket closes or deadline; expect at most 120 acks and <=1 rate_limited chat.error.
		acks := 0
		rateErrs := 0
		_ = wsG.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		for {
			_, raw, err := wsG.ReadMessage()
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
		_ = wsG.SetReadDeadline(time.Time{})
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

	})
}

func TestChatActivationRetryableAndSingleFlight(t *testing.T) {
	t.Run("failed OnFirstClient returns 503 Retry-After 1 and later handshake retries", func(t *testing.T) {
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
	})

	t.Run("concurrent callers share one single flight", func(t *testing.T) {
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
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("OnFirstClient never started")
		}
		close(gate)
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent ensureProjectorReady hung")
		}
		close(errs)
		for e := range errs {
			if e != nil {
				t.Fatalf("ensureProjectorReady err = %v", e)
			}
		}
		if calls.Load() != 1 {
			t.Fatalf("OnFirstClient ran %d times concurrently, want 1", calls.Load())
		}
	})

	t.Run("abandoned leader timeout does not poison activation", func(t *testing.T) {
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
		err := env.s.ensureProjectorReady(ctx)
		if err == nil {
			t.Fatal("expected timeout error from ensureProjectorReady with 30ms ctx")
		}
		select {
		case <-firstBlocked:
		case <-time.After(time.Second):
			t.Fatal("OnFirstClient never entered blocking body")
		}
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
	})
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
	select {
	case <-bw.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("slow writer never entered blocking writeItem")
	}

	// Enqueue enough events to collapse slowC to marker and then exceed 2*maxI post-marker budget.
	start := time.Now()
	for i := 2; i <= 60; i++ {
		env.proj.Emit([]Op{noticeOp(t, fmt.Sprintf("ev-%d", i))})
	}
	elapsed := time.Since(start)
	if elapsed > 500*time.Millisecond {
		t.Fatalf("60 Projector.Emit calls stalled for %s behind slow consumer", elapsed)
	}

	// Fast consumer still receives contiguous seq=1..60 without loss.
	gotSeqs := 0
	lastFast := uint64(0)
	for gotSeqs < 60 {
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

	// Slow consumer was detached via slow_client and metrics incremented once.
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
	s.detachConn(fastC, "session ended")
	<-fastC.writerDone
}

func TestChatRotationAndServerClose(t *testing.T) {
	t.Run("rotateOnLoop single snapshot metric, FIFO order, token survival and dedup", func(t *testing.T) {
		env := newChatTestEnv(t, nil)
		s := env.s
		ts := startChatHTTPServer(t, s)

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
		oldEpoch := wsSnap1.Epoch
		if newEpoch == oldEpoch || newEpoch == "" {
			t.Fatalf("rotation did not mint new epoch: old=%q new=%q", oldEpoch, newEpoch)
		}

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

		// Broker CancelScope("*", "session_changed") ran and token survived on same conn.
		cancels := env.broker.cancelReasons()
		if len(cancels) == 0 || cancels[0][0] != "*" || cancels[0][1] != "session_changed" {
			t.Fatalf("broker CancelScope on rotation = %+v", cancels)
		}
		s.proj.Emit([]Op{noticeOp(t, "new-epoch-1")})
		e1 := mustReadWS(t, ws1)
		if e1.T != TypeChatEvents || e1.Seq == nil || *e1.Seq != 1 || e1.Epoch != newEpoch {
			t.Fatalf("first post-rotation event wrong: %+v", e1)
		}

		// Old token still resolves to the same live connection (post-rotation ?s= uses live sess-2).
		rec := env.postActionJSON("/chat/actions?s=sess-2", Envelope{
			V: 1, T: "chat.action", ID: "post-rot-cancel", Data: json.RawMessage(`{"kind":"turn.cancel","body":{}}`),
		}, ack1.ClientToken, nil)
		assertChatAckOK(t, rec, "post-rot-cancel", false)

		// Duplicate detector call in same generation with unchanged SessionID is a no-op.
		beforeDup := metricCounterVal(s.metrics.String(), `goa_webui_chat_snapshots_total{reason="session_rotated"}`)
		s.RotateOnLoop("external")
		if got := metricCounterVal(s.metrics.String(), `goa_webui_chat_snapshots_total{reason="session_rotated"}`); got != beforeDup {
			t.Fatalf("duplicate rotation in same generation incremented metric: %d -> %d", beforeDup, got)
		}

		// Same-ID restore still rotates epoch when generation bumped.
		s.BumpSessionGenOnLoop("restore")
		rEnv := mustReadWS(t, ws1)
		assertSessionRotatedEnv(t, rEnv, "sess-2", "sess-2", s.proj.CurrentEpoch(), "restore")
		_ = mustReadWS(t, ws1) // snapshot seq 0
	})

	t.Run("CAS Close sends chat.bye and close 1000, rejects new handshakes with 503 session_ended", func(t *testing.T) {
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

		for _, ws := range []*websocket.Conn{ws1, ws2} {
			// Drain remaining queued frames until CloseError 1000 (chat.bye written via writeText).
			_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
			sawBye := false
			gotCode := 0
			for i := 0; i < 10; i++ {
				mt, raw, err := ws.ReadMessage()
				if err != nil {
					var ce *websocket.CloseError
					if errors.As(err, &ce) {
						gotCode = ce.Code
					}
					break
				}
				if mt != websocket.TextMessage {
					continue
				}
				var e Envelope
				if json.Unmarshal(raw, &e) == nil && e.T == TypeChatBye {
					sawBye = decodeData[ByeData](t, e.Data).Reason == "session ended"
				}
			}
			if !sawBye || gotCode != 1000 {
				t.Fatalf("WS shutdown got sawBye=%v closeCode=%d, want true/1000", sawBye, gotCode)
			}
		}

		// SSE stream ends cleanly after chat.bye.
		sawSSEBye := false
		timeout := time.After(2 * time.Second)
		for {
			select {
			case ev, ok := <-st.events:
				if !ok {
					if !sawSSEBye {
						t.Fatal("SSE stream ended without chat.bye")
					}
					goto sseDone
				}
				if ev.env.T == TypeChatBye && decodeData[ByeData](t, ev.env.Data).Reason == "session ended" {
					sawSSEBye = true
					if ev.hasID {
						t.Fatal("chat.bye must not carry SSE id")
					}
				}
			case <-timeout:
				t.Fatal("SSE stream did not end after Close")
			}
		}
	sseDone:

		// Post-close handshakes -> HTTP 503 session_ended JSON.
		_, resp, err := dialChatWS(t, ts, "s=sess-1", nil)
		if err == nil || resp == nil || resp.StatusCode != 503 {
			t.Fatalf("post-close WS handshake status = %v (err=%v), want 503", resp, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if !strings.Contains(string(b), `"code":"session_ended"`) {
			t.Fatalf("post-close WS body = %s", b)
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
	})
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
	_ = mustReadWS(t, ws) // initial snapshot
	s.proj.mu.Lock()
	c := s.tokens[ack.ClientToken]
	s.proj.mu.Unlock()
	if c == nil {
		t.Fatal("handshaked token missing in s.tokens")
	}

	// Hub error -> chat.error server_error non-fatal on ctrlQ, ANSI stripped.
	c.HandleHubControl("error", "sess-1", "bad thing \x1b[31mred\x1b[0m")
	e := mustReadWS(t, ws)
	if e.T != TypeChatError || e.Seq != nil {
		t.Fatalf("Hub error frame = %+v", e)
	}
	ed := decodeData[ErrorData](t, e.Data)
	if ed.Code != "server_error" || ed.Fatal || strings.Contains(ed.Message, "\x1b") {
		t.Fatalf("Hub error chat.error data = %+v", ed)
	}

	// Hub read_only -> c.readOnly true immediately + chat.ctrl status.changed with allowlisted op.
	c.HandleHubControl("read_only", "sess-1", "hub viewer policy")
	if !c.readOnly.Load() || !c.effectiveReadOnly() {
		t.Fatal("Hub read_only did not set c.readOnly atomically")
	}
	ctrlEnv := mustReadWS(t, ws)
	if ctrlEnv.T != TypeChatCtrl || ctrlEnv.Seq != nil || ctrlEnv.ID != "" || ctrlEnv.Epoch != "" {
		t.Fatalf("chat.ctrl envelope invariants broken: %+v", ctrlEnv)
	}
	var op Op
	if err := json.Unmarshal(ctrlEnv.Data, &op); err != nil || op.Op != OpStatusChanged || op.TargetClientID != c.clientID {
		t.Fatalf("chat.ctrl inner op = %+v (%v)", op, err)
	}
	var patch StatusPatch
	_ = json.Unmarshal(op.Data, &patch)
	if patch.ReadOnly == nil || !*patch.ReadOnly {
		t.Fatalf("chat.ctrl status patch = %+v", patch)
	}

	// NewCtrlEnvelope rejects non-allowlisted op.
	if _, err := NewCtrlEnvelope(OpMessageUpsert, map[string]any{}); err == nil {
		t.Fatal("NewCtrlEnvelope allowed disallowed op message.upsert")
	}

	// WS chat.resync per-conn bucket burst 5 refill 10/s on frozen fakeClock:
	// 5 accepted -> 5 snapshots; 6th throttled silently with NO WS chat.ack for resync.
	beforeThrottled := metricCounterVal(s.metrics.String(), `goa_webui_chat_resync_requests_total{result="throttled"}`)
	for i := 0; i < 6; i++ {
		sendWSEnvelope(t, ws, Envelope{V: 1, T: TypeChatResync, Data: mustJSONRaw(t, ResyncData{
			ForceSnapshot: true, Epoch: s.proj.CurrentEpoch(),
		})})
	}
	// Send a ping after resyncs and collect until we've seen its ack AND 5 snapshots.
	sendWSEnvelope(t, ws, Envelope{V: 1, T: TypeChatAction, ID: "ping-after-resync", Data: json.RawMessage(`{"kind":"ping","body":{}}`)})
	snaps, pingAcks, otherAcks := 0, 0, 0
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline) && (snaps < 5 || pingAcks < 1); {
		e := mustReadWS(t, ws)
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
	if snaps != 5 || pingAcks != 1 || otherAcks != 0 {
		t.Fatalf("WS resync burst got snaps=%d pingAcks=%d otherAcks=%d, want 5/1/0", snaps, pingAcks, otherAcks)
	}
	if v := metricCounterVal(s.metrics.String(), `goa_webui_chat_resync_requests_total{result="throttled"}`); v != beforeThrottled+1 {
		t.Fatalf("WS throttled resync metric delta = %d, want 1", v-beforeThrottled)
	}

	// HandleHubClose initiates close 1001 shutdown without bye; writeLoop closes transport and detaches.
	c.HandleHubClose()
	_, closeCode := readWSUntilClose(t, ws, 2*time.Second)
	if closeCode != 1001 {
		t.Fatalf("HandleHubClose WS close code = %d, want 1001", closeCode)
	}
	waitUntilCond(t, 2*time.Second, func() bool { return s.Clients() == 0 })
}
