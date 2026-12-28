// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package attach

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/webui"
)

// Issue 4: the exit hang. finish (the detach path) used to take the writer's
// mutex — which a socket write stalled on a half-dead peer holds for up to
// its full five-second deadline — so Ctrl+] could freeze the exit for
// seconds. The socket close now swaps the pointer atomically and Close runs
// alongside the write. This test pins the guarantee: even with the writer's
// mutex held forever, finish returns and the socket dies promptly.
func TestFinishDoesNotWaitForTheWriterMutex(t *testing.T) {
	ts, _, _ := newAttachServer(t)
	term := &fakeTerminal{}
	c, err := newClient(Options{Server: ts.URL, Session: "sess-1"}, term)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	conn, err := c.dial(context.Background(), c.base)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	c.conn.Store(conn)

	// The stalled write: the writer goroutine holds wmu indefinitely.
	c.wmu.Lock()
	defer c.wmu.Unlock()

	finished := make(chan struct{})
	go func() {
		c.finish(nil)
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("finish waited on the writer's mutex — the issue-4 exit hang is back")
	}
	// The socket must be closed too: the blocked read loop exits only when
	// the socket does.
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("finish did not close the socket; the read loop would stay stuck")
	}
}

// Issue 7, client half: the dial announces the local geometry in the URL, so
// the server composes the attach frame at the terminal's true size. With a
// server at 80x24 and a local terminal of 40x8, the session grid must end up
// 40x8 — before the first frame is even painted.
func TestDialAnnouncesTheLocalGeometry(t *testing.T) {
	vt := webui.NewVirtualTerminal(80, 24)
	srv := webui.NewServer(vt, 80, 24, webui.ServerOptions{
		SessionID: func() string { return "sess-1" },
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = srv.Close()
	})

	term := &fakeTerminal{} // Size() = 40x8
	c, err := newClient(Options{Server: ts.URL, Session: "sess-1"}, term)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	conn, err := c.dial(context.Background(), c.base)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	// The handshake applied the URL geometry to the session grid before the
	// upgrade's attach frame was composed.
	waitFor(t, "session grid resized from the handshake", func() bool {
		cols, rows := vt.Size()
		return cols == 40 && rows == 8
	})
}

// Issue 6, client level: two simultaneous attach.Run clients share one
// session — both render the echo, a keystroke from the first shows on the
// second's screen, and detaching the first leaves the second attached.
func TestTwoAttachRunsShareTheSession(t *testing.T) {
	ts, _, vt := newAttachServer(t)
	t1, t2 := &fakeTerminal{}, &fakeTerminal{}
	ctx := context.Background()
	done1 := make(chan error, 1)
	done2 := make(chan error, 1)
	go func() { done1 <- Run(ctx, Options{Server: ts.URL, Session: "sess-1", Plane: "cells", ReconnectDelay: time.Millisecond}, t1) }()
	go func() { done2 <- Run(ctx, Options{Server: ts.URL, Session: "sess-1", Plane: "cells", ReconnectDelay: time.Millisecond}, t2) }()

	waitFor(t, "both clients painted the attach frame", func() bool {
		return len(t1.drawn()) > 0 && len(t2.drawn()) > 0
	})
	t1.typeKeys("ping")
	waitFor(t, "echo visible on both clients", func() bool {
		return strings.Contains(t1.drawn(), "echo:ping") && strings.Contains(t2.drawn(), "echo:ping")
	})

	// Detach the first: it ends cleanly and promptly; the second stays live.
	t1.typeKeys(DetachKey)
	select {
	case err := <-done1:
		if err != nil {
			t.Fatalf("first client detach returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first client did not detach promptly")
	}
	t2.typeKeys("pong")
	waitFor(t, "second client still attached and echoing", func() bool {
		return strings.Contains(t2.drawn(), "echo:pong")
	})
	t2.typeKeys(DetachKey)
	select {
	case err := <-done2:
		if err != nil {
			t.Fatalf("second client detach returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second client did not detach promptly")
	}
	if vt.Grid().Text() == "" {
		t.Error("session must survive both detaches")
	}
}
