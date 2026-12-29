// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func assertNoTranscriptRowsOnBandRowsAbove(t *testing.T, emu *TermEmulator, bandStartRow int) {
	t.Helper()
	for r := 0; r < bandStartRow; r++ {
		if strings.Contains(emu.Visible(r), "ROW_") {
			t.Fatalf("transcript row %d was painted during band-only preview: %q", r, emu.Visible(r))
		}
	}
}

func TestRenderBatchBandPreviewPaintsOnlyChromeBand(t *testing.T) {
	const height = 30
	var transcript []string
	for i := 0; i < 120; i++ {
		transcript = append(transcript, fmt.Sprintf("ROW_%03d preview canvas row", i))
	}
	chrome := []string{"STATUS IDLE", "INPUT > "}
	term := &fakeTerminal{w: 100, h: height}
	comp := NewCompositor(term)
	comp.Clear()
	emu := NewTermEmulator(height, 100)
	fed := 0

	comp.renderBatchBandPreview(makeDrainSliceScene(transcript, chrome, comp.ClearGen(), 8))
	feedNewTermWrites(term, emu, &fed)

	bandTop := height - len(chrome)
	assertNoTranscriptRowsOnBandRowsAbove(t, emu, bandTop)
	if !strings.Contains(emu.Visible(bandTop), "STATUS IDLE") || !strings.Contains(emu.Visible(bandTop+1), "INPUT >") {
		t.Fatalf("band rows missing on emulator: %q / %q", emu.Visible(bandTop), emu.Visible(bandTop+1))
	}

	// Transcript-only growth with unchanged band must write zero bytes.
	moreTranscript := append(append([]string(nil), transcript...), "ROW_120 extra", "ROW_121 extra")
	writesBefore := len(term.Writes())
	comp.renderBatchBandPreview(makeDrainSliceScene(moreTranscript, chrome, comp.ClearGen(), 8))
	if got := len(term.Writes()); got != writesBefore {
		t.Fatalf("band-only preview wrote %d frames on transcript-only change, want 0", got-writesBefore)
	}

	// Editor change repaints band row and still leaves transcript rows untouched.
	newChrome := []string{"STATUS IDLE", "INPUT > qabc1"}
	comp.renderBatchBandPreview(makeDrainSliceScene(moreTranscript, newChrome, comp.ClearGen(), 15))
	feedNewTermWrites(term, emu, &fed)
	assertNoTranscriptRowsOnBandRowsAbove(t, emu, bandTop)
	if !strings.Contains(emu.Visible(bandTop+1), "INPUT > qabc1") {
		t.Fatalf("updated editor line not painted: %q", emu.Visible(bandTop+1))
	}
	if len(emu.Scrollback()) != 0 {
		t.Fatalf("band-only preview pushed %d rows into scrollback, want 0", len(emu.Scrollback()))
	}
	if n := countDrainClearWipes(term.Writes()); n != 0 {
		t.Fatalf("band-only preview emitted %d 3J wipes, want 0", n)
	}
	if n := countPlainClearWipes(term.Writes()); n != 0 {
		t.Fatalf("band-only preview emitted %d 2J wipes, want 0", n)
	}
	comp.mu.Lock()
	clearPending, prevValid := comp.clearRequested, comp.prevPreviewValid
	comp.mu.Unlock()
	if !clearPending {
		t.Error("band-only preview consumed clearRequested; commit would miss clear")
	}
	if prevValid {
		t.Error("band-only preview marked full-window prevPreviewValid=true")
	}
}

func TestBandOnlyPreviewSnapshotSkipsTailEntryRender(t *testing.T) {
	term := &previewCellRecordingTerm{
		fakeTerminal: &fakeTerminal{w: 100, h: 30},
		deferBlocks:  true,
	}
	engine := NewTUI(term)
	cv := NewChatViewport()
	engine.AddChild(cv)
	views := make([]*countingRenderView, 20)
	for i := range views {
		views[i] = &countingRenderView{id: i, nlines: 5}
		cv.Append(MessageEntry{Data: MessageData{Type: ConsoleUserMessage}, View: views[i]})
	}
	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}
	engine.RunLoops()
	defer engine.Stop()

	// Band-only preview on a cold warm cache must render zero tail views and
	// leave TotalHeight (warm cache length) at 0 for the later warm pass.
	engine.ApplySync(func() {
		engine.SetBatchPreviewMode(true)
		scene := engine.buildSnapshot()
		if len(scene.Blocks) != 0 {
			t.Errorf("band-only preview snapshot exported %d blocks, want 0", len(scene.Blocks))
		}
		if cv.TotalHeight() != 0 {
			t.Errorf("band-only preview warm height = %d, want 0 (warm cache untouched)", cv.TotalHeight())
		}
	})
	for i, v := range views {
		if v.renders != 0 {
			t.Fatalf("band-only preview snapshot rendered view %d %d times, want 0", i, v.renders)
		}
	}
}

func TestWaitBatchWindowCommitReturnsAfterWindowCommit(t *testing.T) {
	term := &previewCellRecordingTerm{
		fakeTerminal: &fakeTerminal{w: 100, h: 30},
		deferBlocks:  true,
	}
	engine := NewTUI(term)
	cv := NewChatViewport()
	engine.AddChild(cv)
	cv.AddUserMessage("initial prompt")
	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}
	engine.RunLoops()
	defer engine.Stop()

	// Not in batch drain: returns immediately.
	start := time.Now()
	engine.WaitBatchWindowCommit(500 * time.Millisecond)
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("WaitBatchWindowCommit blocked %v outside batch drain", elapsed)
	}

	engine.ApplySync(func() { engine.StartBatchDrain() })
	engine.WaitBatchWindowCommit(2 * time.Second)
	if got := engine.batchFrameMode.Load(); got == batchModeDrain {
		t.Fatalf("batchFrameMode still batchModeDrain after WaitBatchWindowCommit: %v", got)
	}

	// Stopped / non-loop engine: returns immediately without deadlock.
	idleEngine := NewTUI(&fakeTerminal{w: 80, h: 24})
	idleEngine.WaitBatchWindowCommit(10 * time.Millisecond)
}
