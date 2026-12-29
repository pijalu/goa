// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"testing"
	"time"
)

func TestBlocksTerminalDeferredWarmKeepsTailCacheBounded(t *testing.T) {
	a, engine := setupScrollbackApp(t, false)
	const turns = 400
	events := syntheticBatchEvents(turns)

	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		a.replaySessionTranscript(events, func() {})
	}()
	select {
	case <-doneCh:
	case <-time.After(15 * time.Second):
		t.Fatal("replaySessionTranscript did not finish within 15s")
	}

	entries, height := 0, 0
	engine.ApplySync(func() {
		entries = a.subs.chat.Len()
		height = a.subs.chat.TotalHeight()
	})
	if entries < turns*2 {
		t.Fatalf("restored entries = %d, want >= %d (full transcript in model)", entries, turns*2)
	}
	if height == 0 {
		t.Fatal("post-replay tail warm left TotalHeight at 0")
	}
	// Full line-cache warm would render tens of thousands of transcript lines;
	// a blocks-only terminal only needs a bounded bottom tail window cache.
	if height > 120 {
		t.Fatalf("post-replay TotalHeight = %d lines, want bounded tail <= 120 lines", height)
	}
}
