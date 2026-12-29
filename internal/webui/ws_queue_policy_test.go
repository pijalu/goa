// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestWSSendReturnsFalseOnFullQueueWithoutEvicting(t *testing.T) {
	c := &wsClient{queue: make(chan *Payload, wsQueue)}
	payloads := make([]*Payload, wsQueue)
	for i := 0; i < wsQueue; i++ {
		f := &Frame{Seq: uint64(i + 1), Cols: 10, Rows: 2, Scrollback: []RowPatch{{Row: i, Runs: []Run{{Text: fmt.Sprint("sb-", i)}}}}}
		p, err := EncodePayload(f)
		if err != nil {
			t.Fatalf("encode payload: %v", err)
		}
		payloads[i] = p
		if !c.Send(p) {
			t.Fatalf("Send #%d on non-full queue returned false", i+1)
		}
	}

	sent := make(chan bool, 1)
	go func() { sent <- c.Send(&Payload{Data: []byte("overflow")}) }()
	select {
	case ok := <-sent:
		if ok {
			t.Fatal("Send on full queue returned true")
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("Send blocked when queue was full instead of returning false immediately")
	}

	assertFIFODrainedIntact(t, c, payloads)
	c.closed.Store(true)
	if c.Send(payloads[0]) {
		t.Fatal("Send on closed client returned true")
	}
}

func assertFIFODrainedIntact(t *testing.T, c *wsClient, payloads []*Payload) {
	t.Helper()
	for i := range payloads {
		select {
		case got := <-c.queue:
			if got != payloads[i] {
				t.Fatalf("queue item %d evicted or reordered", i)
			}
			if len(got.Scrollback) == 0 {
				t.Fatalf("queue item %d stripped of scrollback", i)
			}
		default:
			t.Fatalf("queue shorter than %d — items were dropped", len(payloads))
		}
	}
}

// TestWSCloseDeliversFarewellControlBeforeSocketClose pins that Close never
// closes the socket while a queued control bye is still being written: the
// writer has dequeued it (len(control)==0) but writeControl may not have
// finished. Repeats to stress the dequeue-vs-write scheduling window.
func TestWSCloseDeliversFarewellControlBeforeSocketClose(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	upgrader.EnableCompression = true
	srvConns := make(chan *websocket.Conn, 64)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		srvConns <- conn
	}))
	defer ts.Close()

	for i := 0; i < 25; i++ {
		peer, _, err := websocket.DefaultDialer.Dial(wsURL(ts.URL, ""), nil)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		sc := <-srvConns
		c := NewWSClient(sc, false, Keepalive{})
		// Queue a frame plus a control message, then Close immediately.
		_ = c.Send(&Payload{Data: []byte(`{"t":"frame","seq":1}`)})
		if err := c.SendControl(Control{Kind: CtrlBye, Text: "session ended"}); err != nil {
			t.Fatalf("SendControl: %v", err)
		}
		_ = c.Close()
		sawBye := readPeerForFarewell(peer)
		_ = peer.Close()
		if !sawBye {
			t.Fatalf("iteration %d: farewell bye lost — socket closed before writer finished writing it", i)
		}
	}
}

func readPeerForFarewell(peer *websocket.Conn) bool {
	_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
	codec := NewFrameCodec()
	for {
		_, data, err := peer.ReadMessage()
		if err != nil {
			return false
		}
		if ctrl, err := codec.DecodeControl(data); err == nil && ctrl.Kind == CtrlBye && ctrl.Text == "session ended" {
			return true
		}
	}
}

func TestHubClosesSlowClientWhenFIFOFullWithoutEvicting(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	serverConns := make(chan *websocket.Conn, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		serverConns <- conn
		<-r.Context().Done()
	}))
	defer ts.Close()

	peer, _, err := websocket.DefaultDialer.Dial(wsURL(ts.URL, ""), nil)
	if err != nil {
		t.Fatalf("dial raw ws: %v", err)
	}
	defer peer.Close()
	serverConn := <-serverConns
	defer serverConn.Close()

	c := &wsClient{
		conn:    serverConn,
		codec:   NewFrameCodec(),
		queue:   make(chan *Payload, 2),
		control: make(chan Control, 4),
		done:    make(chan struct{}),
	}
	hub := NewHub(2)
	hub.Attach(c, PlaneCells)

	if !c.Send(&Payload{Data: []byte("one")}) || !c.Send(&Payload{Data: []byte("two")}) {
		t.Fatal("initial Send calls on 2-slot queue failed")
	}
	// Queue now holds 2 undrained payloads (writer intentionally not started).
	hub.Publish(PlaneCells, &Frame{Seq: 99})

	if hub.Clients() != 0 {
		t.Fatalf("hub still holds %d clients, want slow client removed", hub.Clients())
	}
	if !c.closed.Load() {
		t.Fatal("full-queue client was not closed by hub slow-client policy")
	}
	if len(c.queue) != 2 {
		t.Fatalf("queue still holds %d items, want 2 (already queued items must not be silently evicted)", len(c.queue))
	}
}
