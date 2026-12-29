// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// Issue 7: an attach client announces its geometry in the handshake URL, and
// the server applies it BEFORE composing the attach frame. The first frame a
// client receives therefore already describes the client's true screen —
// never the server's stale default, which painted a wrong-size picture (and
// parked the caret where the engine's grid no longer had a row).
func TestWSAppliesHandshakeGeometryBeforeTheAttachFrame(t *testing.T) {
	vt := NewVirtualTerminal(80, 24)
	srv := NewServer(vt, 80, 24, ServerOptions{
		SessionID: func() string { return "sess-1" },
		Logger:    discardLogger(),
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = srv.Close()
	})

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(ts.URL, "sess-1")+"&cols=90&rows=25", nil)
	if err != nil {
		t.Fatalf("dial with geometry: %v", err)
	}
	defer conn.Close()

	frame := readFrame(t, conn)
	if frame.Cols != 90 || frame.Rows != 25 {
		t.Fatalf("attach frame geometry = %dx%d, want 90x25 (the handshake size)", frame.Cols, frame.Rows)
	}
	if cols, rows := vt.Size(); cols != 90 || rows != 25 {
		t.Fatalf("session grid = %dx%d, want the handshake size applied", cols, rows)
	}
}

// A garbage or out-of-range geometry is ignored, not trusted: the session
// keeps its size rather than resizing to nonsense.
func TestWSIgnoresImplausibleHandshakeGeometry(t *testing.T) {
	vt := NewVirtualTerminal(80, 24)
	srv := NewServer(vt, 80, 24, ServerOptions{
		SessionID: func() string { return "sess-1" },
		Logger:    discardLogger(),
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = srv.Close()
	})

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(ts.URL, "sess-1")+"&cols=99999&rows=0", nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	frame := readFrame(t, conn)
	if frame.Cols != 80 || frame.Rows != 24 {
		t.Fatalf("attach frame geometry = %dx%d, want the session's 80x24", frame.Cols, frame.Rows)
	}
	if cols, rows := vt.Size(); cols != 80 || rows != 24 {
		t.Fatalf("session grid = %dx%d, want 80x24 unchanged", cols, rows)
	}
}

// Issue 6: the hub admits several attach clients per session — two cells
// sockets attached to one session both receive the broadcast frames, and a
// keystroke from either reaches the engine.
func TestTwoAttachClientsShareOneSession(t *testing.T) {
	vt := NewVirtualTerminal(40, 10)
	inputs := make(chan string, 8)
	vt.Start(func(s string) { inputs <- s }, func() {})
	srv := NewServer(vt, 40, 10, ServerOptions{
		SessionID: func() string { return "sess-1" },
		Logger:    discardLogger(),
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = srv.Close()
	})

	a, b := dialAttach(t, ts.URL), dialAttach(t, ts.URL)
	defer a.Close()
	defer b.Close()

	// The engine paints what it is fed, so both screens must show it.
	vt.WriteString("BROADCAST-MARKER\r\n")
	if !seesMarker(t, a, "BROADCAST-MARKER") || !seesMarker(t, b, "BROADCAST-MARKER") {
		t.Fatal("both attached clients must receive the broadcast frame")
	}

	// Either driver may type; the engine answers on the shared screen.
	sendInput(t, a, "hi")
	select {
	case got := <-inputs:
		if got != "hi" {
			t.Fatalf("engine received %q, want \"hi\"", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("second client's session never received the first client's keystrokes")
	}
	if srv.hub.Drivers() < 2 {
		t.Fatalf("two simultaneous attach clients = %d drivers, want both admitted", srv.hub.Drivers())
	}
}

// dialAttach opens one cells-plane attach socket against ts.
func dialAttach(t *testing.T, baseURL string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(wsURL(baseURL, "sess-1")+"&plane=cells", nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return conn
}

// seesMarker reads frames until one carries substr (or the deadline passes).
func seesMarker(t *testing.T, conn *websocket.Conn, substr string) bool {
	t.Helper()
	codec := NewFrameCodec()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return false
		}
		if f, err := codec.DecodeFrame(data); err == nil && f != nil {
			if strings.Contains(patchText(f), substr) {
				return true
			}
		}
	}
}

// sendInput writes one raw input document to the socket.
func sendInput(t *testing.T, conn *websocket.Conn, data string) {
	t.Helper()
	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"t":"input","data":"`+data+`"}`)); err != nil {
		t.Fatalf("send input: %v", err)
	}
}
