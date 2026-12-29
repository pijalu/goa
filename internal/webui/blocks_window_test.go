// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strconv"
	"testing"

	"github.com/pijalu/goa/tui"
)

func makeWindowTestBlocks(n int) []tui.SceneBlock {
	blocks := make([]tui.SceneBlock, n)
	for i := range blocks {
		blocks[i] = tui.SceneBlock{
			ID:   i + 1,
			Kind: tui.BlockAssistant,
			Text: "message-" + strconv.Itoa(i+1),
		}
	}
	return blocks
}

func assertWindowRange(t *testing.T, ops []BlockOp, firstID, lastID int) {
	t.Helper()
	wantLen := lastID - firstID + 1
	if len(ops) != wantLen {
		t.Fatalf("ops len=%d, want %d", len(ops), wantLen)
	}
	if ops[0].ID != firstID {
		t.Fatalf("first op id=%d, want %d", ops[0].ID, firstID)
	}
	if ops[len(ops)-1].ID != lastID {
		t.Fatalf("last op id=%d, want %d", ops[len(ops)-1].ID, lastID)
	}
}

func TestBlockTrackerBoundsInitialAndRebuildOps(t *testing.T) {
	const total = blockJournalWindow + 1500
	blocks := makeWindowTestBlocks(total)
	tr := NewBlockTracker()

	ops := tr.Sync(blocks)
	assertWindowRange(t, ops, total-blockJournalWindow+1, total)

	// Unchanged subsequent snapshot emits nothing, proving t.prev baseline is
	// current for BOTH windowed and non-windowed blocks.
	if same := tr.Sync(blocks); len(same) != 0 {
		t.Fatalf("unchanged Sync after windowed emit produced %d ops, want 0", len(same))
	}

	// Explicit reset path emits reset + at most blockJournalWindow sets (and
	// fits in the op log so catch-up stays contiguous).
	tr.ResetForgets()
	rep := tr.Sync(blocks)
	if rep[0].Op != "reset" {
		t.Fatalf("rebuild first op = %q, want reset", rep[0].Op)
	}
	assertWindowRange(t, rep[1:], total-blockJournalWindow+1, total)
	if len(rep) > blocksLogMaxEntryOps {
		t.Fatalf("windowed rebuild %d ops exceeds op-log entry cap %d", len(rep), blocksLogMaxEntryOps)
	}
}

func TestBlockTrackerWindowJournalAndTailDelta(t *testing.T) {
	const total = blockJournalWindow + 1500
	blocks := makeWindowTestBlocks(total)
	tr := NewBlockTracker()
	tr.Sync(blocks)

	// Journal is self-contained reset + tail window (client's 800-block DOM
	// after trimBlocks matches last 800 blocks of snapshot).
	j := tr.Journal()
	if len(j) == 0 || j[0].Op != "reset" {
		t.Fatalf("Journal must start with reset, got %+v", j)
	}
	assertWindowRange(t, j[1:], total-blockJournalWindow+1, total)
	model := map[int]string{}
	applyBlockOpsToModel(model, j)
	if len(model) != blockJournalWindow {
		t.Fatalf("Journal rebuilt model of %d blocks, want %d", len(model), blockJournalWindow)
	}

	// Editing a block inside the tail window still diffs normally (no reset).
	blocks[total-1].Text = "updated tail"
	delta := tr.Sync(blocks)
	if len(delta) != 1 {
		t.Fatalf("tail edit delta len = %d, want 1 (%+v)", len(delta), delta)
	}
	if delta[0].ID != total || delta[0].Text != "updated tail" {
		t.Fatalf("tail edit delta = %+v, want set for ID %d", delta[0], total)
	}
}

func TestBlockTrackerWindowKeepsSmallConversationsExact(t *testing.T) {
	tr := NewBlockTracker()
	small := makeWindowTestBlocks(50)
	ops := tr.Sync(small)
	if len(ops) != 50 || ops[0].ID != 1 || ops[49].ID != 50 {
		t.Fatalf("small conversation first Sync changed: len=%d", len(ops))
	}
	j := tr.Journal()
	if len(j) != 51 || j[0].Op != "reset" || j[1].ID != 1 || j[50].ID != 50 {
		t.Fatalf("small Journal must contain all 50 blocks: len=%d", len(j))
	}
}
