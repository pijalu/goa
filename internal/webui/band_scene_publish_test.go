// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"fmt"
	"testing"

	"github.com/pijalu/goa/tui"
)

func makeBandPublishBlocks(n int, prefix string) []tui.SceneBlock {
	out := make([]tui.SceneBlock, n)
	for i := range out {
		out[i] = sceneBlock(i+1, tui.BlockAssistant, fmt.Sprintf("%s-%d", prefix, i))
	}
	return out
}

func TestVirtualTerminalSyncTrackerSkipsUnchangedSnapshotSlice(t *testing.T) {
	vt := NewVirtualTerminal(80, 24)
	vt.SetPlane(PlaneBlocks)

	blocks := makeBandPublishBlocks(2000, "v1")
	vt.ObserveScene(&tui.Scene{TerminalW: 80, TerminalH: 24, ChromeHeight: 4, Blocks: blocks})

	vt.blocksMu.Lock()
	ops1 := vt.syncTrackerLocked(vt.observed.Blocks)
	ops2 := vt.syncTrackerLocked(vt.observed.Blocks)
	vt.blocksMu.Unlock()
	if len(ops1) == 0 {
		t.Fatal("first syncTrackerLocked produced no ops")
	}
	if len(ops2) != 0 {
		t.Fatalf("repeat syncTrackerLocked on unchanged slice produced %d ops, want 0", len(ops2))
	}

	// Mutating the slice in place WITHOUT a new ObserveScene must be ignored by
	// the snapshot-slice fast path (proving O(1) skip rather than O(N) re-diff).
	blocks[len(blocks)-1].Text = "in-place-mutation-must-not-be-diffed"
	vt.blocksMu.Lock()
	opsSkip := vt.syncTrackerLocked(vt.observed.Blocks)
	vt.blocksMu.Unlock()
	if len(opsSkip) != 0 {
		t.Fatalf("in-place slice mutation between ObserveScene calls produced %d ops, want 0 (fast path not taken)", len(opsSkip))
	}

	// A fresh snapshot slice via ObserveScene must sync the new content.
	fresh := makeBandPublishBlocks(2000, "v2")
	vt.ObserveScene(&tui.Scene{TerminalW: 80, TerminalH: 24, ChromeHeight: 4, Blocks: fresh})
	vt.blocksMu.Lock()
	opsFresh := vt.syncTrackerLocked(vt.observed.Blocks)
	vt.blocksMu.Unlock()
	if len(opsFresh) != blockJournalWindow {
		t.Fatalf("fresh snapshot slice produced %d window ops, want %d", len(opsFresh), blockJournalWindow)
	}
}

func TestVirtualTerminalPublishBandSceneShipsBlockOpsWithoutCellWrite(t *testing.T) {
	vt := NewVirtualTerminal(80, 24)
	vt.SetPlane(PlaneBlocks)
	rec := &frameRecorder{}
	vt.SetSink(rec)

	vt.ObserveScene(&tui.Scene{
		TerminalW: 80, TerminalH: 24, ChromeHeight: 4,
		Blocks: makeBandPublishBlocks(50, "hello"),
	})
	vt.PublishBandScene()
	if len(rec.frames) != 1 {
		t.Fatalf("PublishBandScene published %d frames, want 1", len(rec.frames))
	}
	if len(rec.frames[0].Blocks) == 0 {
		t.Fatal("PublishBandScene frame carried no block ops")
	}
	seq1 := rec.frames[0].Seq

	// With no new blocks and no grid writes, a second PublishBandScene is a no-op.
	vt.PublishBandScene()
	if len(rec.frames) != 1 {
		t.Fatalf("no-op PublishBandScene published %d frames, want still 1", len(rec.frames))
	}

	// New blocks in the observed scene ship even when no cell write happened.
	vt.ObserveScene(&tui.Scene{
		TerminalW: 80, TerminalH: 24, ChromeHeight: 4,
		Blocks: append(makeBandPublishBlocks(50, "hello"), sceneBlock(51, tui.BlockSystem, "Loaded session: test")),
	})
	vt.PublishBandScene()
	if len(rec.frames) != 2 {
		t.Fatalf("block-only PublishBandScene published %d frames, want 2", len(rec.frames))
	}
	last := rec.frames[1]
	if last.Seq <= seq1 {
		t.Fatalf("second frame seq = %d, want > %d", last.Seq, seq1)
	}
	foundMarker := false
	for _, op := range last.Blocks {
		if op.ID == 51 && op.Text == "Loaded session: test" {
			foundMarker = true
		}
	}
	if !foundMarker {
		t.Fatal("block-only PublishBandScene frame missing appended block 51 op")
	}
}
