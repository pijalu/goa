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

// wsFrameReader pumps decoded frame documents from a socket on one goroutine
// so tests can use timeouts without poisoning gorilla's sticky read deadline.
type wsFrameReader struct {
	ch chan *Frame
}

func newWSFrameReader(conn *websocket.Conn) *wsFrameReader {
	r := &wsFrameReader{ch: make(chan *Frame, 256)}
	go func() {
		defer close(r.ch)
		codec := NewFrameCodec()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if f, err := codec.DecodeFrame(data); err == nil && f != nil {
				r.ch <- f
			}
		}
	}()
	return r
}

func (r *wsFrameReader) next(timeout time.Duration) *Frame {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case f, ok := <-r.ch:
		if !ok {
			return nil
		}
		return f
	case <-timer.C:
		return nil
	}
}

func (r *wsFrameReader) drain(window time.Duration) []*Frame {
	var out []*Frame
	timer := time.NewTimer(window)
	defer timer.Stop()
	for {
		select {
		case f, ok := <-r.ch:
			if !ok {
				return out
			}
			out = append(out, f)
		case <-timer.C:
			return out
		}
	}
}

// TestAttachConnectSendsSingleFullSnapshot pins the server half of connect
// redraw budget: handleWS delivers ONE authoritative AttachFrame on upgrade,
// an immediate or repeated connect-time hello{since:0} inside helloAttachGrace
// does NOT produce a duplicate full frame, and genuine gap hellos after
// grace/throttle (both since=olderSeq and since=0) still get an authoritative
// snapshot that heals a missed-delta model.
func TestAttachConnectSendsSingleFullSnapshot(t *testing.T) {
	vt := NewVirtualTerminal(40, 10)
	srv := NewServer(vt, 40, 10, ServerOptions{
		SessionID: func() string { return "sess-1" },
		Logger:    discardLogger(),
		Plane:     PlaneCells,
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		_ = srv.Close()
		ts.Close()
	})

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(ts.URL, "sess-1")+"&plane=cells", nil)
	if err != nil {
		t.Fatalf("dial cells ws: %v", err)
	}
	defer conn.Close()
	reader := newWSFrameReader(conn)

	first := reader.next(3 * time.Second)
	if first == nil || !first.Full {
		t.Fatalf("initial attach frame not a full snapshot: %+v", first)
	}

	// Connect-time hello{since:0} burst immediately after AttachFrame.
	for i := 0; i < 5; i++ {
		if err := conn.WriteJSON(map[string]any{"t": MsgHello, "since": 0}); err != nil {
			t.Fatalf("write hello: %v", err)
		}
	}
	extra := reader.drain(helloAttachGrace - 40*time.Millisecond)
	if len(extra) != 0 {
		t.Fatalf("hello{since:0} inside attach grace produced %d extra full frames, want 0", len(extra))
	}

	assertPostGraceHellosHeal(t, conn, reader, vt, first.Seq)
}

func assertPostGraceHellosHeal(t *testing.T, conn *websocket.Conn, reader *wsFrameReader, vt *VirtualTerminal, attachSeq uint64) {
	t.Helper()
	// Produce revisions the client has NOT seen (simulated missed deltas).
	vt.WriteString("\x1b[1;1Hgap-line-one")
	vt.WriteString("\x1b[2;1Hgap-line-two")
	missed := reader.drain(150 * time.Millisecond)
	if len(missed) == 0 {
		t.Fatal("expected live deltas after attach; none arrived on socket")
	}

	// A genuine hello{since:<olderSeq>} naming the last contiguous seq the
	// client holds (attachSeq, below current v.Seq) heals the missed gap.
	if err := conn.WriteJSON(map[string]any{"t": MsgHello, "since": attachSeq}); err != nil {
		t.Fatalf("write gap hello: %v", err)
	}
	heal := reader.drain(200 * time.Millisecond)
	lastFull := lastFullFrame(heal)
	if lastFull == nil {
		t.Fatalf("genuine hello{since:%d} after grace got no full snapshot; frames=%d", attachSeq, len(heal))
	}
	healedText := RunsText(lastFull.Patches[0].Runs) + "|" + RunsText(lastFull.Patches[1].Runs)
	if !strings.Contains(healedText, "gap-line-one") || !strings.Contains(healedText, "gap-line-two") {
		t.Fatalf("healing snapshot missing streamed content: %q", healedText)
	}

	// Even a legacy hello{since:0} AFTER helloAttachGrace and helloReplyInterval
	// still receives a snapshot (throttle must never permanently block it).
	time.Sleep(helloReplyInterval + 30*time.Millisecond)
	if err := conn.WriteJSON(map[string]any{"t": MsgHello, "since": 0}); err != nil {
		t.Fatalf("write post-grace since=0 hello: %v", err)
	}
	if lastFullFrame(reader.drain(200*time.Millisecond)) == nil {
		t.Fatal("hello{since:0} after grace and reply interval produced no full snapshot")
	}
}

func lastFullFrame(frames []*Frame) *Frame {
	var last *Frame
	for _, f := range frames {
		if f.Full {
			last = f
		}
	}
	return last
}

// TestVirtualTerminalUnchangedResizeKeepsTranscriptAndDirtyState verifies a
// no-op same-size Resize never flags replacePending, never erases grid
// scrollback and never fires callback or publish.
func TestVirtualTerminalUnchangedResizeKeepsTranscriptAndDirtyState(t *testing.T) {
	vt := NewVirtualTerminal(30, 4)
	rec := &recordSink{}
	vt.SetSink(rec)
	cbCalls := 0
	vt.Start(nil, func() { cbCalls++ })

	vt.WriteString("top\r\nsecond\r\nthird\r\nfourth\r\nfifth\r\n")
	before, _ := rec.snapshot()
	if len(before) == 0 {
		t.Fatal("expected initial writes to publish frames")
	}
	g := vt.Grid()
	g.Process("\x1b[4;5H") // pending caret move stays untouched by no-op resize

	vt.Resize(30, 4)
	time.Sleep(2 * resizePublishDelay)

	after, _ := rec.snapshot()
	if len(after) != len(before) {
		t.Errorf("unchanged resize published %d extra frames, want 0", len(after)-len(before))
	}
	if cbCalls != 0 {
		t.Errorf("unchanged resize fired onResize callback %d times, want 0", cbCalls)
	}
	batch := g.TakeScrollback()
	if batch.Replace {
		t.Error("unchanged resize set replacePending = true")
	}
	if len(g.Scrollback()) == 0 {
		t.Error("unchanged resize wiped retained scrollback")
	}
}
