//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later

package chatplane

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestReconnectDeltaAndSnapshotHealing(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, serverSpec{label: "reconn", extraArgs: []string{"--server-ui", "chat"}})
	sid := serverSessionID(srv)
	proxy, err := startTCPProxy(srv.baseURL)
	if err != nil {
		t.Fatalf("startTCPProxy: %v", err)
	}
	t.Cleanup(proxy.close)

	p := newBrowserPage(t, sessionURL(proxy.baseURL(), sid, ""))
	waitChatLive(t, p, 25*time.Second)

	snapBase := p.evalStringOrEmpty(`String(window.__w5.snapCount)`)
	helloBase := p.evalStringOrEmpty(`String(window.__w5.helloAckCount)`)

	prev := runOfflineDeltaCatchUp(t, p, proxy, srv, sid, snapBase, helloBase)
	tokBeforeResync := runForcedSnapshotResync(t, p, sid, prev)
	runCrossEpochRotationHeal(t, p, proxy, srv, sid, tokBeforeResync, prev)
}

// reconnectState carries the epoch and offline markers asserted across the three
// reconnect phases.
type reconnectState struct {
	epoch string
	m1    string
	m2    string
}

func runOfflineDeltaCatchUp(t *testing.T, p *page, proxy *tcpProxy, srv *chatServer, sid, snapBase, helloBase string) reconnectState {
	t.Helper()
	// 1) Offline epoch-preserving delta catch-up: browser stays disconnected via
	// blocked TCP proxy while server commits two extra turns from a direct WS.
	proxy.setBlocked(true)
	t.Cleanup(func() { proxy.setBlocked(false) })
	if err := p.waitFor("browser reconnecting while proxy blocked", 15*time.Second,
		`window.GoaChat && GoaChat.getState().connStatus !== 'live'`); err != nil {
		t.Fatalf("%v\ndiag=%s", err, p.diag())
	}

	cw, _, err := dialChatWS(srv.baseURL, sid, wsDialOpts{timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("direct chat WS dial: %v", err)
	}
	defer cw.close()

	st := reconnectState{
		m1: "W5-OFFLINE-DELTA-ONE-" + randHex16(),
		m2: "W5-OFFLINE-DELTA-TWO-" + randHex16(),
	}
	submitDirectTurn(t, cw, srv, sid, st.m1, "LAZY-REPLY-OK")
	submitDirectTurn(t, cw, srv, sid, st.m2, "LAZY-REPLY-OK")

	cutSeq := requireServerSnapshotWithOfflineMarkers(t, srv, sid, st.m1, st.m2)
	assertBrowserBehindCutSeq(t, p, cutSeq)
	st.epoch = p.evalStringOrEmpty(`GoaChat.getState().epoch`)

	// Unblock proxy: browser reconnects and heals purely by delta (no snapshot).
	proxy.setBlocked(false)
	if err := p.waitFor("browser delta catch-up to server cutSeq", 30*time.Second,
		fmt.Sprintf(`GoaChat.getState().connStatus === 'live' && GoaChat.getState().lastSeq >= %d`, cutSeq)); err != nil {
		t.Fatalf("delta catch-up did not complete: %v\ndiag=%s", err, p.diag())
	}
	assertDeltaReconnectCounters(t, p, snapBase, helloBase)
	assertStreamHealed(t, p, sid, st.epoch, st.m1, st.m2, 2)
	return st
}

func requireServerSnapshotWithOfflineMarkers(t *testing.T, srv *chatServer, sid, m1, m2 string) uint64 {
	t.Helper()
	snapServer, _, cutSeq, err := fetchSnapshotViaWS(srv.baseURL, sid, "")
	if err != nil {
		t.Fatalf("fetchSnapshotViaWS: %v", err)
	}
	if !snapHasText(snapServer, m1) || !snapHasText(snapServer, m2) {
		t.Fatalf("server snapshot missing offline markers m1/m2 (items=%d)", len(snapServer.Items))
	}
	return cutSeq
}

func assertBrowserBehindCutSeq(t *testing.T, p *page, cutSeq uint64) {
	t.Helper()
	var seqBefore uint64
	if err := p.evalInto(`GoaChat.getState().lastSeq`, &seqBefore); err != nil {
		t.Fatal(err)
	}
	if seqBefore >= cutSeq {
		t.Fatalf("browser seqBefore=%d should be behind server cutSeq=%d while offline", seqBefore, cutSeq)
	}
}

func assertDeltaReconnectCounters(t *testing.T, p *page, snapBase, helloBase string) {
	t.Helper()
	if got := p.evalStringOrEmpty(`String(window.__w5.snapCount)`); got != snapBase {
		t.Fatalf("delta reconnect fetched snapshot: snapCount %s -> %s (want unchanged %s)", snapBase, got, snapBase)
	}
	if got := p.evalStringOrEmpty(`String(window.__w5.helloAckCount)`); got == helloBase {
		t.Fatalf("helloAckCount did not advance on reconnect (still %s)", got)
	}
}

func runForcedSnapshotResync(t *testing.T, p *page, sid string, st reconnectState) string {
	t.Helper()
	// 2) Explicit force-snapshot resync on same WS heals cleanly without token rotation.
	tokBeforeResync := p.evalStringOrEmpty(`GoaChat.getState().clientToken`)
	snapBeforeResync := p.evalStringOrEmpty(`String(window.__w5.snapCount)`)
	if _, err := p.eval(`GoaChat._controller.sendResync({forceSnapshot: true})`); err != nil {
		t.Fatal(err)
	}
	if err := p.waitFor("forced snapshot resync applied", 20*time.Second,
		fmt.Sprintf(`window.__w5.snapCount > %s && GoaChat.getState().snapshotLoaded === true && GoaChat.getState().connStatus === 'live'`, snapBeforeResync)); err != nil {
		t.Fatalf("forced resync snapshot never arrived: %v\ndiag=%s", err, p.diag())
	}
	if got := p.evalStringOrEmpty(`GoaChat.getState().clientToken`); got != tokBeforeResync {
		t.Fatalf("client_token rotated on same-WS chat.resync (%s -> %s)", tokBeforeResync, got)
	}
	assertStreamHealed(t, p, sid, st.epoch, st.m1, st.m2, 2)
	return tokBeforeResync
}

func runCrossEpochRotationHeal(t *testing.T, p *page, proxy *tcpProxy, srv *chatServer, sid, tokBeforeResync string, prev reconnectState) {
	t.Helper()
	// 3) Cross-epoch rotation while offline: reconnect on retired ?s= must catch up
	// via hello_ack(resumed:false) + fresh snapshot on the new epoch/session.
	proxy.setBlocked(true)
	if err := p.waitFor("browser reconnecting before rotation", 15*time.Second,
		`GoaChat.getState().connStatus !== 'live'`); err != nil {
		t.Fatalf("browser did not disconnect for rotation test: %v", err)
	}
	newSID, newEpoch := rotateSessionOverDirectWS(t, srv, sid, prev.epoch)

	proxy.setBlocked(false)
	if err := p.waitFor("cross-epoch snapshot heal to new session", 30*time.Second, fmt.Sprintf(`(function(){
 var st = GoaChat.getState();
 return st.connStatus === 'live' && st.snapshotLoaded && st.sessionId === %s && st.epoch === %s;
})()`, jsonString(newSID), jsonString(newEpoch))); err != nil {
		t.Fatalf("cross-epoch reconnect did not converge to new session %s: %v\ndiag=%s", newSID, err, p.diag())
	}
	if got := p.evalStringOrEmpty(`GoaChat.getState().clientToken`); got == tokBeforeResync || len(got) != 64 {
		t.Fatalf("expected fresh 64-hex client_token on new WS transport after cross-epoch reconnect (same=%v len=%d)", got == tokBeforeResync, len(got))
	}
	if strings.Contains(p.evalStringOrEmpty(`JSON.stringify(GoaChat.getState().items)`), prev.m1) {
		t.Fatal("old session items survived cross-epoch snapshot heal")
	}
}

func rotateSessionOverDirectWS(t *testing.T, srv *chatServer, sid, epochBefore string) (string, string) {
	t.Helper()
	cwRot, _, err := dialChatWS(srv.baseURL, sid, wsDialOpts{timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("rotation helper WS dial: %v", err)
	}
	defer cwRot.close()
	ack, err := cwRot.sendAndWaitAck("session.new", map[string]any{
		"confirm":             true,
		"expected_session_id": sid,
	}, 20*time.Second)
	if err != nil || !ack.OK {
		t.Fatalf("session.new failed: ack=%+v err=%v", ack, err)
	}
	var resBody struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal(ack.Result, &resBody)
	newSID := resBody.SessionID
	if newSID == "" || newSID == sid {
		t.Fatalf("session.new returned unexpected new session_id %q (old %q)", newSID, sid)
	}
	newSnap, _, _, err := fetchSnapshotViaWS(srv.baseURL, newSID, "")
	if err != nil {
		t.Fatalf("fetch new session snapshot: %v", err)
	}
	if newSnap.Epoch == "" || newSnap.Epoch == epochBefore {
		t.Fatalf("epoch did not rotate on session.new: before=%q after=%q", epochBefore, newSnap.Epoch)
	}
	return newSID, newSnap.Epoch
}

func TestSlowConsumerIsolation(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, serverSpec{label: "slowiso", extraArgs: []string{"--server-ui", "chat"}})
	sid := serverSessionID(srv)
	proxy, err := startTCPProxy(srv.baseURL)
	if err != nil {
		t.Fatalf("startTCPProxy: %v", err)
	}
	t.Cleanup(proxy.close)
	// Pin proxy->upstream socket receive buffer small before connect so the
	// ~1 MiB forced snapshot cannot be absorbed by OS auto-tuned socket buffers.
	proxy.setUpstreamRecvBufBytes(8192)

	p := openLiveChatPage(t, srv, sid, "")
	cwFast, _, err := dialChatWS(srv.baseURL, sid, wsDialOpts{timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("fast WS dial: %v", err)
	}
	defer cwFast.close()

	submitBigPrompts(t, cwFast, srv, sid)
	slowBefore, discSlowBefore := slowDropBaseline(srv)

	slowConn, epochSlow := dialSlowClient(t, proxy, sid)
	defer slowConn.Close()

	// Pause upstream->client proxy pump so server writeLoop blocks inside socket
	// write on a fresh ~1 MiB forced-snapshot resync (fills kernel send buffers).
	proxy.setPaused(true)
	t.Cleanup(func() { proxy.setPaused(false) })
	triggerSlowConsumerDrop(t, slowConn, epochSlow)
	assertSlowClientCounted(t, srv, slowBefore, discSlowBefore)
	proxy.setPaused(false)
	assertFastClientsStillLive(t, cwFast, p, srv, sid)
}

// submitBigPrompts commits ~960 KiB of user items so the initial snapshot far
// exceeds socket buffers.
func submitBigPrompts(t *testing.T, cwFast *chatWS, srv *chatServer, sid string) {
	t.Helper()
	bigChunk := strings.Repeat("Q", 240*1024)
	for i := 0; i < 4; i++ {
		ack, err := cwFast.sendAndWaitAck("prompt.submit", map[string]any{
			"text":                fmt.Sprintf("W5-BIGQ%d ", i+1) + bigChunk,
			"expected_session_id": sid,
		}, 20*time.Second)
		if err != nil || !ack.OK {
			t.Fatalf("big prompt %d failed: ack=%+v err=%v", i, ack, err)
		}
		waitSnapshotIdle(t, srv, sid, "BIGQ-OK", 20*time.Second)
	}
	totalItemBytes := committedItemBytes(t, srv, sid)
	if totalItemBytes < 700*1024 {
		t.Fatalf("committed item bytes = %d, want >= 700 KiB for socket backpressure", totalItemBytes)
	}
}

func committedItemBytes(t *testing.T, srv *chatServer, sid string) int {
	t.Helper()
	snapBig, _, _, err := fetchSnapshotViaWS(srv.baseURL, sid, "")
	if err != nil {
		t.Fatalf("snapshot after big prompts: %v", err)
	}
	total := 0
	for _, it := range snapBig.Items {
		total += len(it.Text) + len(it.Markdown)
	}
	return total
}

func slowDropBaseline(srv *chatServer) (slow, disc float64) {
	m0 := srv.metricsText()
	slow, _ = metricValue(m0, "goa_webui_chat_slow_clients_dropped_total")
	disc, _ = metricValue(m0, "goa_webui_chat_disconnects_total", `reason="slow_client"`)
	return slow, disc
}

// dialSlowClient connects a slow WS through the proxy (upstream->client
// pausable) and returns it after the initial catch-up snapshot arrived.
func dialSlowClient(t *testing.T, proxy *tcpProxy, sid string) (*websocket.Conn, string) {
	t.Helper()
	u := strings.TrimPrefix(proxy.baseURL(), "http://")
	slowConn, resp, err := (&websocket.Dialer{
		Proxy:            nil,
		HandshakeTimeout: 5 * time.Second,
		NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			var nd net.Dialer
			c, err := nd.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if tc, ok := c.(*net.TCPConn); ok {
				_ = tc.SetReadBuffer(8192)
			}
			return c, nil
		},
	}).Dial("ws://"+u+"/ws?plane=chat&s="+sid, http.Header{"Origin": []string{proxy.baseURL()}})
	if err != nil {
		t.Fatalf("slow WS dial: %v (status=%v)", err, statusOfHTTP(resp))
	}
	return slowConn, readSlowClientSnapshotEpoch(t, slowConn)
}

func readSlowClientSnapshotEpoch(t *testing.T, conn *websocket.Conn) string {
	t.Helper()
	helloRaw, _ := json.Marshal(map[string]any{
		"v": 1, "t": "chat.hello",
		"data": map[string]any{"client_id": "ci_" + randHex32()},
	})
	if err := conn.WriteMessage(websocket.TextMessage, helloRaw); err != nil {
		t.Fatalf("write slow chat.hello: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(8 * time.Second))
	for {
		_, raw, rerr := conn.ReadMessage()
		if rerr != nil {
			t.Fatalf("slow WS initial catch-up read: %v", rerr)
		}
		var m struct {
			T     string `json:"t"`
			Epoch string `json:"epoch"`
		}
		_ = json.Unmarshal(raw, &m)
		if m.T == "chat.snapshot" {
			_ = conn.SetReadDeadline(time.Time{})
			return m.Epoch
		}
	}
}

func triggerSlowConsumerDrop(t *testing.T, conn *websocket.Conn, epochSlow string) {
	t.Helper()
	resyncRaw, _ := json.Marshal(map[string]any{
		"v": 1, "t": "chat.resync",
		"data": map[string]any{"since": 0, "epoch": epochSlow, "force_snapshot": true},
	})
	if err := conn.WriteMessage(websocket.TextMessage, resyncRaw); err != nil {
		t.Fatalf("slow chat.resync write: %v", err)
	}
	time.Sleep(250 * time.Millisecond) // writer now blocked on snapshot socket write (10s deadline)

	for i := 0; i < 120; i++ {
		frame := map[string]any{
			"v": 1, "t": "chat.action", "id": "act_" + randHex16(),
			"data": map[string]any{"kind": "ping", "body": map[string]any{}},
		}
		if err := conn.WriteJSON(frame); err != nil {
			break // server closed the slow client (expected once ctrlQ overflows).
		}
	}
}

func assertSlowClientCounted(t *testing.T, srv *chatServer, slowBefore, discSlowBefore float64) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	var slowAfter, discSlowAfter float64
	for time.Now().Before(deadline) {
		mt := srv.metricsText()
		slowAfter, _ = metricValue(mt, "goa_webui_chat_slow_clients_dropped_total")
		discSlowAfter, _ = metricValue(mt, "goa_webui_chat_disconnects_total", `reason="slow_client"`)
		if slowAfter >= slowBefore+1 && discSlowAfter >= discSlowBefore+1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if slowAfter < slowBefore+1 || discSlowAfter < discSlowBefore+1 {
		t.Fatalf("slow consumer not counted as slow_client drop: slow %v->%v, disconnects{slow_client} %v->%v",
			slowBefore, slowAfter, discSlowBefore, discSlowAfter)
	}
}

func assertFastClientsStillLive(t *testing.T, cwFast *chatWS, p *page, srv *chatServer, sid string) {
	t.Helper()
	// Fast WS and fast browser are unaffected and keep receiving live turns.
	if cwFast.isClosed() {
		t.Fatal("fast Go WS client was disconnected when slow consumer dropped")
	}
	if !p.evalBool(`GoaChat.getState().connStatus === 'live'`) {
		t.Fatalf("fast browser lost live status: diag=%s", p.diag())
	}
	fastTokAfter := p.evalStringOrEmpty(`GoaChat.getState().clientToken`)

	ack, err := cwFast.sendAndWaitAck("prompt.submit", map[string]any{
		"text": "POST-SLOW-LIVE-MARK fast-after-slow", "expected_session_id": sid,
	}, 15*time.Second)
	if err != nil || !ack.OK {
		t.Fatalf("fast WS prompt after slow drop failed: ack=%+v err=%v", ack, err)
	}
	waitSnapshotIdle(t, srv, sid, "POST-SLOW-LIVE-OK", 20*time.Second)
	waitAssistantText(t, p, "POST-SLOW-LIVE-OK", 20*time.Second)

	// Browser token was not rotated/disconnected by slow consumer.
	if got := p.evalStringOrEmpty(`GoaChat.getState().clientToken`); got != fastTokAfter {
		t.Fatal("browser client_token rotated unexpectedly during slow-client isolation")
	}
	snapEnd, _, cutEnd, err := fetchSnapshotViaWS(srv.baseURL, sid, "")
	if err != nil {
		t.Fatalf("final snapshot fetch: %v", err)
	}
	_ = snapEnd
	if err := p.waitFor("browser lastSeq matches server cutSeq", 10*time.Second,
		fmt.Sprintf(`GoaChat.getState().lastSeq >= %d && GoaChat.getState().connStatus === 'live'`, cutEnd)); err != nil {
		t.Fatalf("browser out of sync after slow isolation: %v", err)
	}
}

func TestSSETransportAndResyncTokens(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, serverSpec{label: "sse", extraArgs: []string{"--server-ui", "chat"}})
	sid := serverSessionID(srv)

	p := openLiveChatPage(t, srv, sid, "transport=sse")
	assertSSETransportObservations(t, p)
	// Prompt over SSE transport: action goes via HTTP POST with X-Goa-Client-Token,
	// reply streams back over SSE.
	sendPromptAndWaitText(t, p, "W5-IMG sse-roundtrip-marker", "IMG-REPLY-OK", 25*time.Second)
	assertSSEHTTPActionFetch(t, p)
	sseTok := assertSSETokenLength(t, p)

	cwWS, _, err := dialChatWS(srv.baseURL, sid, wsDialOpts{timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("WS comparison dial: %v", err)
	}
	defer cwWS.close()
	wsTok := assertDistinctWSToken(t, cwWS.hello.ClientToken, sseTok)

	originHdr := http.Header{"Origin": []string{srv.baseURL}}
	resyncBody := map[string]any{"since": 0, "epoch": "", "force_snapshot": true}
	assertSSETokenResyncAccepted(t, srv, sid, sseTok, resyncBody, originHdr)
	assertWSTokenResyncRejected(t, srv, sid, wsTok, resyncBody, originHdr)
	assertPromptWithoutTokenUnauthorized(t, srv, sid, originHdr)
	assertStaleSessionConflict(t, srv, sid, sseTok, originHdr)
	assertPingWithoutTokenOK(t, srv, sid, originHdr)
}

func assertSSETransportObservations(t *testing.T, p *page) {
	t.Helper()
	if got := p.evalStringOrEmpty(`String((window.__w5.wsURLs || []).length)`); got != "0" {
		t.Fatalf("SSE transport opened WebSocket connections (wsURLs=%s)", got)
	}
	if !p.evalBool(`(function(){
 var f = window.__w5.fetches || [];
 for (var i = 0; i < f.length; i++) {
   if (f[i].method === 'GET' && f[i].url.indexOf('/events') >= 0 && f[i].url.indexOf('plane=chat') >= 0) return true;
 }
 return false;
})()`) {
		t.Fatal("SSE GET /events?plane=chat fetch not observed")
	}
}

func assertSSEHTTPActionFetch(t *testing.T, p *page) {
	t.Helper()
	if !p.evalBool(`(function(){
 var f = window.__w5.fetches || [];
 for (var i = 0; i < f.length; i++) {
   if (f[i].method === 'POST' && f[i].url.indexOf('/chat/actions') >= 0 && f[i].hasToken) return true;
 }
 return false;
})()`) {
		t.Fatal("SSE non-ping HTTP /chat/actions request with X-Goa-Client-Token not observed")
	}
}

func assertSSETokenLength(t *testing.T, p *page) string {
	t.Helper()
	sseTok := p.evalStringOrEmpty(`GoaChat.getState().clientToken`)
	if len(sseTok) != 64 {
		t.Fatalf("SSE page clientToken len = %d, want 64 hex", len(sseTok))
	}
	return sseTok
}

func assertDistinctWSToken(t *testing.T, wsTok, sseTok string) string {
	t.Helper()
	if wsTok == "" || wsTok == sseTok {
		t.Fatal("WS token missing or identical to SSE token")
	}
	return wsTok
}

func assertSSETokenResyncAccepted(t *testing.T, srv *chatServer, sid, sseTok string, body map[string]any, origin http.Header) {
	t.Helper()
	// 1) SSE token authorizes HTTP chat.resync (202 accepted) and pushes snapshot to SSE.
	resBeforeSnap, _ := metricValue(srv.metricsText(), "goa_webui_chat_snapshots_total", `reason="resync"`)
	res, err := postChatAction(srv.baseURL, sid, "chat.resync", body, httpActionOpts{token: sseTok, headers: origin})
	if err != nil {
		t.Fatalf("HTTP chat.resync (SSE token): %v", err)
	}
	if res.Status != http.StatusAccepted || !res.ack().OK || res.ack().Result == nil {
		t.Fatalf("SSE token chat.resync: status=%d body=%s, want 202 chat.ack ok:true", res.Status, string(res.Body))
	}
	waitMetricAtLeast(t, srv, "goa_webui_chat_snapshots_total", `reason="resync"`, resBeforeSnap+1, 5*time.Second)
}

func assertWSTokenResyncRejected(t *testing.T, srv *chatServer, sid, wsTok string, body map[string]any, origin http.Header) {
	t.Helper()
	// 2) WS token over HTTP chat.resync rejected with invalid_action (400 ack body).
	res, err := postChatAction(srv.baseURL, sid, "chat.resync", body, httpActionOpts{token: wsTok, headers: origin})
	if err != nil {
		t.Fatalf("HTTP chat.resync (WS token): %v", err)
	}
	if res.Status != http.StatusBadRequest || !res.isAck() || res.ack().OK || res.ack().Code != "invalid_action" {
		t.Fatalf("WS token HTTP chat.resync: status=%d body=%s, want 400 chat.ack invalid_action", res.Status, string(res.Body))
	}
}

func assertPromptWithoutTokenUnauthorized(t *testing.T, srv *chatServer, sid string, origin http.Header) {
	t.Helper()
	// 3) Non-ping HTTP prompt without token -> 401 client_token_required chat.ack body.
	res, err := postChatAction(srv.baseURL, sid, "prompt.submit", map[string]any{
		"text": "no-token-should-not-send", "expected_session_id": sid,
	}, httpActionOpts{headers: origin})
	if err != nil {
		t.Fatalf("HTTP prompt without token: %v", err)
	}
	if res.Status != http.StatusUnauthorized || !res.isAck() || res.ack().Code != "client_token_required" {
		t.Fatalf("no-token prompt.submit: status=%d body=%s, want 401 chat.ack client_token_required", res.Status, string(res.Body))
	}
}

func assertStaleSessionConflict(t *testing.T, srv *chatServer, sid, sseTok string, origin http.Header) {
	t.Helper()
	// 4) Stale ?s= on mutating HTTP POST -> 409 stale_session chat.ack body.
	res, err := postChatAction(srv.baseURL, "stale-session-id", "prompt.submit", map[string]any{
		"text": "stale-s-should-not-send", "expected_session_id": sid,
	}, httpActionOpts{token: sseTok, headers: origin})
	if err != nil {
		t.Fatalf("HTTP prompt stale ?s=: %v", err)
	}
	if res.Status != http.StatusConflict || !res.isAck() || res.ack().Code != "stale_session" {
		t.Fatalf("stale ?s= prompt.submit: status=%d body=%s, want 409 chat.ack stale_session", res.Status, string(res.Body))
	}
	if strings.Contains(string(res.Body), "client_token") || !strings.Contains(string(res.Body), `"current_session_id"`) {
		t.Fatalf("stale_session ack missing current_session_id result: %s", string(res.Body))
	}
}

func assertPingWithoutTokenOK(t *testing.T, srv *chatServer, sid string, origin http.Header) {
	t.Helper()
	// 5) ping without token succeeds (HTTP 200 chat.ack ok:true).
	res, err := postChatAction(srv.baseURL, sid, "ping", map[string]any{}, httpActionOpts{headers: origin})
	if err != nil || res.Status != http.StatusOK || !res.ack().OK {
		t.Fatalf("tokenless ping: status=%d body=%s err=%v", res.Status, string(res.Body), err)
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func statusOfHTTP(r *http.Response) int {
	if r == nil {
		return 0
	}
	return r.StatusCode
}

func submitDirectTurn(t *testing.T, cw *chatWS, srv *chatServer, sid, marker, replyNeedle string) {
	t.Helper()
	ack, err := cw.sendAndWaitAck("prompt.submit", map[string]any{
		"text":                "W5-LAZY " + marker,
		"expected_session_id": sid,
	}, 15*time.Second)
	if err != nil || !ack.OK {
		t.Fatalf("direct prompt %s failed: ack=%+v err=%v", marker, ack, err)
	}
	waitSnapshotIdle(t, srv, sid, marker, 20*time.Second)
	waitSnapshotIdle(t, srv, sid, replyNeedle, 20*time.Second)
}

func waitSnapshotIdle(t *testing.T, srv *chatServer, sid, needle string, timeout time.Duration) *wsSnapshot {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last *wsSnapshot
	var lastErr error
	for time.Now().Before(deadline) {
		snap, _, _, err := fetchSnapshotViaWS(srv.baseURL, sid, "")
		if err == nil {
			last = snap
			if !snap.Status.Busy && snapHasText(snap, needle) {
				return snap
			}
		} else {
			lastErr = err
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("server did not reach idle with %q within %s (lastErr=%v)", needle, timeout, lastErr)
	return last
}

func snapHasText(snap *wsSnapshot, needle string) bool {
	if snap == nil {
		return false
	}
	for _, it := range snap.Items {
		if strings.Contains(it.Text, needle) || strings.Contains(it.Markdown, needle) {
			return true
		}
	}
	return false
}

func assertStreamHealed(t *testing.T, p *page, wantSID, wantEpoch string, m1, m2 string, minLazyReplies int) {
	t.Helper()
	if err := p.waitFor("healed stream contains offline markers", 15*time.Second, fmt.Sprintf(`(function(){
  var st = GoaChat.getState();
  if (!st || !Array.isArray(st.items) || st.sessionId !== %s || st.epoch !== %s) return false;
  var json = JSON.stringify(st.items);
  var lazy = 0, seen = {};
  for (var i = 0; i < st.items.length; i++) {
    var it = st.items[i];
    var k = String(it.id);
    if (Object.prototype.hasOwnProperty.call(seen, k)) return false;
    seen[k] = true;
    if (it.kind === 'assistant' && (it.markdown || '').indexOf('LAZY-REPLY-OK') >= 0) lazy++;
  }
  return json.indexOf(%s) >= 0 && json.indexOf(%s) >= 0 && lazy >= %d && !st.status.busy;
})()`, jsonString(wantSID), jsonString(wantEpoch), jsonString(m1), jsonString(m2), minLazyReplies)); err != nil {
		t.Fatalf("stream not healed cleanly: %v\ndiag=%s", err, p.diag())
	}
}

func waitMetricAtLeast(t *testing.T, srv *chatServer, name string, labelSubstr string, minVal float64, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		v, ok := metricValue(srv.metricsText(), name, labelSubstr)
		if ok && v >= minVal {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("metric %s{%s} did not reach %v within %s", name, labelSubstr, minVal, timeout)
}
