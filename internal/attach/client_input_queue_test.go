// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package attach

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/pijalu/goa/internal/webui"
)

// inputRecordingWS is a minimal live WebSocket server that records every
// MsgInput payload (as its own per-message data string, in arrival order) and
// counts how many sockets clients opened (to prove no reconnect happened).
type inputRecordingWS struct {
	mu     sync.Mutex
	inputs []string
	conns  atomic.Int32
}

func newInputRecordingServer(t *testing.T) (*inputRecordingWS, *httptest.Server) {
	t.Helper()
	rec := &inputRecordingWS{}
	ts := httptest.NewServer(http.HandlerFunc(rec.serveHTTP))
	t.Cleanup(ts.Close)
	return rec, ts
}

func (rec *inputRecordingWS) serveHTTP(w http.ResponseWriter, req *http.Request) {
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	conn, err := up.Upgrade(w, req, nil)
	if err != nil {
		return
	}
	rec.conns.Add(1)
	defer conn.Close()
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var m struct {
			T    string `json:"t"`
			Data string `json:"data"`
		}
		if json.Unmarshal(data, &m) != nil || m.T != webui.MsgInput {
			continue
		}
		rec.mu.Lock()
		rec.inputs = append(rec.inputs, m.Data)
		rec.mu.Unlock()
	}
}

func (rec *inputRecordingWS) received() []string {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return append([]string(nil), rec.inputs...)
}

func (rec *inputRecordingWS) waitForInputs(t *testing.T, n int) []string {
	t.Helper()
	waitFor(t, "recorded input messages", func() bool {
		return len(rec.received()) >= n
	})
	return rec.received()
}

func (c *Client) pendingCountForTest() int {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	return len(c.pendingInput)
}

func assertInputsEqual(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("server received %d input messages, want %d (got first %d: %q)",
			len(got), len(want), min(len(got), 5), got[:min(len(got), 5)])
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("input[%d] = %q, want %q (out-of-order, dropped, or coalesced input)", i, got[i], want[i])
		}
	}
}

// A burst larger than the outbound `sends` queue (and sent while socket writes
// are momentarily blocked) must never strand keystrokes in pendingInput while
// the socket stays connected: the writer drains them itself, in order, with no
// reconnect. Sending each input event as its own message also preserves key and
// escape-sequence boundaries on the server.
func TestAttachSendInputFlushesWithoutReconnect(t *testing.T) {
	rec, srv := newInputRecordingServer(t)

	c, err := newClient(Options{Server: srv.URL, Session: "sess-1", Plane: "cells"}, &fakeTerminal{})
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	defer c.finish(nil)

	conn, err := c.dial(context.Background(), c.base)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	c.conn.Store(conn)

	// Block the socket writer on its write mutex so a 500-event burst cannot
	// slip through the 64-slot `sends` channel one by one: overflow into
	// pendingInput is forced deterministically.
	c.wmu.Lock()
	events := make([]string, 500)
	for i := range events {
		events[i] = string(rune('a' + i%26))
	}
	for _, ev := range events {
		c.sendInput(ev)
	}
	c.wmu.Unlock()

	assertInputsEqual(t, rec.waitForInputs(t, len(events)), events)
	waitFor(t, "pendingInput drained after burst", func() bool { return c.pendingCountForTest() == 0 })
	if n := rec.conns.Load(); n != 1 {
		t.Fatalf("server saw %d connections, want 1 (input must flush without reconnect)", n)
	}
}

// Keystrokes typed while disconnected are replayed on reconnect as separate,
// ordered MsgInput events — never concatenated into one blob that turns
// "\x7f" or "\x1b[A" into pasted text on the server.
func TestAttachPendingInputFlushesAsOrderedEventsOnReconnect(t *testing.T) {
	rec, srv := newInputRecordingServer(t)

	c, err := newClient(Options{Server: srv.URL, Session: "sess-1", Plane: "cells"}, &fakeTerminal{})
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	defer c.finish(nil)

	offline := []string{"a", "\x7f", "\x1b[A", "paste\nbody", "\r"}
	for _, s := range offline {
		c.sendInput(s)
	}
	if n := rec.conns.Load(); n != 0 {
		t.Fatalf("offline sendInput connected to server (%d conns)", n)
	}

	conn, err := c.dial(context.Background(), c.base)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	c.conn.Store(conn)
	c.replayPending()

	assertInputsEqual(t, rec.waitForInputs(t, len(offline)), offline)
}

// finish (detach or session end) drops buffered input so a closed client never
// retains or later writes pending keystrokes.
func TestAttachFinishClearsPendingInput(t *testing.T) {
	c := &Client{
		sends: make(chan []byte, 4),
		done:  make(chan struct{}),
	}
	c.sendInput("typed before detach")
	if c.pendingCountForTest() == 0 {
		t.Fatal("expected buffered offline input before finish")
	}
	c.finish(nil)
	if c.pendingCountForTest() != 0 {
		t.Fatalf("finish left pendingInput entries after detach")
	}
	c.sendInput("typed after detach")
	if c.pendingCountForTest() != 0 {
		t.Fatal("sendInput after finish must not buffer new input")
	}
}
