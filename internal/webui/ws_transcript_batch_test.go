// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"encoding/json"
	"testing"
	"time"
)

// A burst of scrolling frames overruns the per-client frame queue, and the
// newest-wins policy is free to drop whole payloads there — a dropped payload
// takes its transcript batch with it, and those rows exist nowhere else (the
// grid marks them shipped the moment they are encoded). Whatever the frame
// queue does, every scrollback batch must reach the client.
func TestWSBurstNeverDropsTranscriptBatches(t *testing.T) {
	conn, vt, _ := dialTestServer(t)
	t.Cleanup(func() { conn.Close() })
	readFrame(t, conn) // drain the attach snapshot

	const scrolls = 40
	for i := 0; i < scrolls; i++ {
		vt.WriteString("\x1b[10;1H\x1b[2Kburst\x1b[0m\n") // LF at the bottom row scrolls
	}

	// Collect scrollback messages until the stream goes quiet.
	codec := NewFrameCodec()
	got := map[uint64]int{}
	deadline := time.Now().Add(5 * time.Second)
	quiet := 0
	for time.Now().Before(deadline) && quiet < 3 {
		_ = conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		_, data, err := conn.ReadMessage()
		if err != nil {
			quiet++
			continue
		}
		quiet = 0
		var probe struct {
			T string `json:"t"`
		}
		if json.Unmarshal(data, &probe) != nil || probe.T != MsgScrollback {
			continue
		}
		seq, batch, err := codec.DecodeScrollback(data)
		if err != nil {
			t.Fatalf("decode scrollback: %v", err)
		}
		got[seq] += len(batch.Rows)
	}

	if len(got) != scrolls {
		t.Fatalf("received %d distinct scrollback batches, want %d (dropped: %+v)", len(got), scrolls, got)
	}
	for seq, rows := range got {
		if rows != 1 {
			t.Errorf("scrollback batch seq=%d carried %d rows, want 1", seq, rows)
		}
	}
}
