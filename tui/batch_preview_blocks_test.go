// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBatchPreviewObserverDoesNotColdRenderUnwarmedTranscript(t *testing.T) {
	term := &observingTestTerminal{fakeTerminal: &fakeTerminal{w: 100, h: 30}}
	engine := NewTUI(term)
	cv := NewChatViewport()
	engine.AddChild(cv)
	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Stop)

	var views []*countingRenderView
	for i := 0; i < 100; i++ {
		v := &countingRenderView{id: i, nlines: 40}
		views = append(views, v)
		cv.Append(MessageEntry{Data: MessageData{Type: ConsoleUserMessage}, View: v})
	}

	engine.SetBatchPreviewMode(true)
	_ = engine.buildSnapshot()
	if got := totalViewRenders(views); got > 10 {
		t.Fatalf("SceneObserver batch preview cold-rendered %d unwarmed entries, want <= 10 (budgeted warm owns full render)", got)
	}

	// After budgeted warm completes, snapshot must expose the full warm tail and
	// fresh blocks (including any raw-component text warmed without generation bump).
	warmAllTranscript(t, engine)
	cv.Append(MessageEntry{Data: MessageData{Type: ConsoleAssistantMessage, Text: "POST_WARM_ANSWER"}, View: &fixedLinesComponent{lines: []string{"POST_WARM_ANSWER"}}})
	assertSceneHasLineAndBlock(t, engine.buildSnapshot(), "POST_WARM_ANSWER")
}

func warmAllTranscript(t *testing.T, engine *TUI) {
	t.Helper()
	pos := 0
	for {
		next, done := engine.WarmTranscriptRange(pos, 2*time.Millisecond)
		pos = next
		if done {
			return
		}
	}
}

func assertSceneHasLineAndBlock(t *testing.T, scene *Scene, want string) {
	t.Helper()
	if !sceneBaseHasLine(scene, want) {
		t.Fatalf("SceneObserver post-warm snapshot layers missing %q", want)
	}
	foundBlock := false
	for _, b := range scene.Blocks {
		if b.Text == want {
			foundBlock = true
		}
	}
	if !foundBlock {
		t.Fatalf("SceneObserver post-warm snapshot blocks missing %q", want)
	}
}

func sceneBaseHasLine(scene *Scene, want string) bool {
	for _, l := range scene.Layers {
		if l.Kind != LayerBase {
			continue
		}
		for _, line := range l.Content {
			if line == want {
				return true
			}
		}
	}
	return false
}

type previewBlockDeferringTerm struct {
	*observingTestTerminal
	deferBlocks   bool
	previewObs    int
	lastPreviewW  int
	previewChrome int
}

func (d *previewBlockDeferringTerm) ConsumesScrollback() bool { return false }
func (d *previewBlockDeferringTerm) DeferPreviewBlocks() bool { return d.deferBlocks }
func (d *previewBlockDeferringTerm) ObservePreviewScene(s *Scene) {
	d.previewObs++
	d.lastPreviewW = s.BlockWidth
	d.previewChrome = s.ChromeHeight
}

type previewCellRecordingTerm struct {
	*fakeTerminal
	mu          sync.Mutex
	previewObs  int
	deferBlocks bool
}

func (p *previewCellRecordingTerm) ConsumesScrollback() bool { return false }
func (p *previewCellRecordingTerm) DeferPreviewBlocks() bool { return p.deferBlocks }
func (p *previewCellRecordingTerm) ObserveScene(*Scene) {
	p.mu.Lock()
	p.previewObs++
	p.mu.Unlock()
}
func (p *previewCellRecordingTerm) ObservePreviewScene(*Scene) {
	p.mu.Lock()
	p.previewObs++
	p.mu.Unlock()
}

func (p *previewCellRecordingTerm) previewCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.previewObs
}

func appendAndAwaitPreviewFrame(t *testing.T, engine *TUI, cv *ChatViewport, term *previewCellRecordingTerm, seq int) {
	t.Helper()
	obsBefore := term.previewCount()
	engine.ApplySync(func() {
		cv.Append(MessageEntry{Data: MessageData{Type: ConsoleAssistantMessage, Text: fmt.Sprintf("preview-msg-%d", seq)}})
		engine.RequestRender()
	})
	deadline := time.Now().Add(2 * time.Second)
	for term.previewCount() == obsBefore {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for preview frame %d", seq)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func awaitPreviewBandText(t *testing.T, term *previewCellRecordingTerm, fromIdx int, needle string) *TermEmulator {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		emu := NewTermEmulator(30, 100)
		for _, w := range term.Writes()[fromIdx:] {
			emu.Process(w)
		}
		for r := 25; r < 30; r++ {
			if strings.Contains(emu.Visible(r), needle) {
				return emu
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("band text %q did not reach terminal grid during preview (writes=%d)", needle, len(term.Writes())-fromIdx)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func assertPreviewBandOnlyGrid(t *testing.T, emu *TermEmulator) {
	t.Helper()
	for r := 0; r < 24; r++ {
		if strings.Contains(emu.Visible(r), "preview-msg-") || strings.Contains(emu.Visible(r), "initial prompt") {
			t.Fatalf("row %d received transcript text %q during deferred-blocks preview", r, emu.Visible(r))
		}
	}
}

func setupDeferredPreviewBandEngine(t *testing.T, deferBlocks bool) (*previewCellRecordingTerm, int) {
	t.Helper()
	term := &previewCellRecordingTerm{
		fakeTerminal: &fakeTerminal{w: 100, h: 30},
		deferBlocks:  deferBlocks,
	}
	engine := NewTUI(term)
	cv := NewChatViewport()
	inp := NewEditor()
	inp.SetTUI(engine)
	engine.AddChild(cv)
	engine.AddChild(inp)
	engine.SetFocus(inp)
	cv.AddUserMessage("initial prompt")
	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}
	engine.RunLoops()
	t.Cleanup(engine.Stop)

	engine.ApplySync(func() { engine.SetBatchPreviewMode(true) })
	appendAndAwaitPreviewFrame(t, engine, cv, term, 1)
	appendAndAwaitPreviewFrame(t, engine, cv, term, 2)
	writesBefore := len(term.Writes())

	appendAndAwaitPreviewFrame(t, engine, cv, term, 3)
	appendAndAwaitPreviewFrame(t, engine, cv, term, 4)
	return term, writesBefore
}

func assertPreviewTranscriptWritePolicy(t *testing.T, term *previewCellRecordingTerm, writesBefore int, deferBlocks bool) {
	t.Helper()
	wroteTranscript := len(term.Writes()) > writesBefore
	if deferBlocks && wroteTranscript {
		t.Fatalf("transcript-only preview changes wrote %d terminal frames, want 0 on deferring terminal", len(term.Writes())-writesBefore)
	}
	if !deferBlocks && !wroteTranscript {
		t.Fatal("non-deferring terminal did not paint transcript preview changes")
	}
}

func assertPreviewLiveInputEcho(t *testing.T, term *previewCellRecordingTerm, writesBefore int, deferBlocks bool) {
	t.Helper()
	term.mu.Lock()
	onInput := term.onInput
	term.mu.Unlock()
	for _, ch := range []string{"e", "c", "h", "o", "5"} {
		onInput(ch)
	}
	emu := awaitPreviewBandText(t, term, writesBefore, "echo5")
	if deferBlocks {
		assertPreviewBandOnlyGrid(t, emu)
	}
}

func TestBatchPreviewSkipsCellPaintWhenPreviewBlocksDeferred(t *testing.T) {
	for _, tc := range []struct {
		name        string
		deferBlocks bool
	}{
		{"deferring blocks terminal paints band only and keeps live input echo", true},
		{"non-deferring observer keeps full preview cell paint", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			term, writesBefore := setupDeferredPreviewBandEngine(t, tc.deferBlocks)
			assertPreviewTranscriptWritePolicy(t, term, writesBefore, tc.deferBlocks)
			assertPreviewLiveInputEcho(t, term, writesBefore, tc.deferBlocks)
		})
	}
}

func TestBatchPreviewDefersBlocksForDeferringTerminal(t *testing.T) {
	term := &previewBlockDeferringTerm{
		observingTestTerminal: &observingTestTerminal{fakeTerminal: &fakeTerminal{w: 100, h: 30}},
		deferBlocks:           true,
	}
	engine := NewTUI(term)
	cv := NewChatViewport()
	engine.AddChild(cv)
	cv.AddUserMessage("MODEL_BLOCK_TEXT")
	engine.SetBatchPreviewMode(true)

	scene := engine.buildSnapshot()
	if len(scene.Blocks) != 0 {
		t.Fatalf("preview blocks not deferred: got %d blocks, want 0", len(scene.Blocks))
	}
	engine.deliverBatchPreviewScene(scene)
	if term.previewObs != 1 || term.observed != 0 {
		t.Fatalf("preview delivery: previewObs=%d fullObs=%d, want previewObs=1 fullObs=0", term.previewObs, term.observed)
	}
	if term.lastPreviewW != 100 {
		t.Fatalf("preview scene width = %d, want 100", term.lastPreviewW)
	}
}

func TestBatchPreviewKeepsBlocksForNonDeferringObserver(t *testing.T) {
	term := &observingTestTerminal{fakeTerminal: &fakeTerminal{w: 100, h: 30}}
	engine := NewTUI(term)
	cv := NewChatViewport()
	engine.AddChild(cv)
	cv.AddUserMessage("NON_DEFERRED_BLOCK")
	engine.SetBatchPreviewMode(true)

	scene := engine.buildSnapshot()
	if len(scene.Blocks) == 0 {
		t.Fatal("non-deferring SceneObserver lost preview blocks")
	}
	engine.deliverBatchPreviewScene(scene)
	if term.observed != 1 {
		t.Fatalf("non-deferring preview full observations = %d, want 1", term.observed)
	}
}

func TestDrainSnapshotTailWindowWhenScrollbackUnconsumed(t *testing.T) {
	term := &previewBlockDeferringTerm{
		observingTestTerminal: &observingTestTerminal{fakeTerminal: &fakeTerminal{w: 100, h: 30}},
	}
	engine := NewTUI(term)
	cv := NewChatViewport()
	engine.AddChild(cv)
	for i := 0; i < 80; i++ {
		cv.Append(MessageEntry{
			Data: MessageData{Type: ConsoleAssistantMessage, Text: strings.Repeat(fmt.Sprintf("L%d ", i), 50)},
			View: &fixedLinesComponent{lines: strings.Split(strings.TrimRight(strings.Repeat(fmt.Sprintf("line%d\n", i), 80), "\n"), "\n")},
		})
	}
	cv.Append(MessageEntry{Data: MessageData{Type: ConsoleAssistantMessage}, View: &fixedLinesComponent{lines: []string{"TAIL_MARKER_LINE"}}})
	engine.SetBatchPreviewMode(true)
	engine.StartBatchDrain()
	scene := engine.buildSnapshot()
	if !sceneBaseHasLine(scene, "TAIL_MARKER_LINE") {
		t.Fatal("window commit tail snapshot missing bottom marker line")
	}
	for _, l := range scene.Layers {
		if l.Kind == LayerBase && len(l.Content) > 200 {
			t.Fatalf("unconsumed-scrollback drain snapshot cold-rendered %d base lines, want tail window <= 200", len(l.Content))
		}
	}
}

func TestWarmTranscriptRangeAbortsWhenGenerationChanges(t *testing.T) {
	term := &fakeTerminal{w: 100, h: 30}
	engine := NewTUI(term)
	cv := NewChatViewport()
	engine.AddChild(cv)
	for i := 0; i < 20; i++ {
		cv.AddUserMessage(fmt.Sprintf("WARM_GEN_USER_%d", i))
	}
	pos, done := engine.WarmTranscriptRange(0, time.Nanosecond)
	if done || pos != 1 {
		t.Fatalf("first 1ns warm slice pos=%d done=%v, want pos=1 done=false", pos, done)
	}
	cv.AddUserMessage("AFTER_WARM_STARTED_ENTRY")
	_, done = engine.WarmTranscriptRange(pos, time.Second)
	if !done {
		t.Fatal("stale warm slice did not finish after generation change")
	}
	if cv.renderCache.lines != nil {
		t.Fatalf("stale warm kept partial cache (%d lines) instead of invalidating it", len(cv.renderCache.lines))
	}
	lines := cv.sceneLines(100)
	if !strings.Contains(strings.Join(lines[max(0, len(lines)-8):], "\n"), "AFTER_WARM_STARTED_ENTRY") {
		t.Fatalf("sceneLines after aborted warm missing newest entry near tail (len=%d)", len(lines))
	}
}

func TestNonScrollbackTailWindowKeepsSceneCanvasAtWindowSize(t *testing.T) {
	term := &previewBlockDeferringTerm{
		observingTestTerminal: &observingTestTerminal{fakeTerminal: &fakeTerminal{w: 100, h: 30}},
		deferBlocks:           true,
	}
	engine := NewTUI(term)
	cv := NewChatViewport()
	engine.AddChild(cv)
	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Stop)

	for i := 0; i < 50; i++ {
		cv.Append(MessageEntry{
			Data: MessageData{Type: ConsoleAssistantMessage},
			View: &fixedLinesComponent{lines: strings.Split(strings.Repeat(fmt.Sprintf("row%d\n", i), 40), "\n")[:40]},
		})
	}
	cv.Append(MessageEntry{Data: MessageData{Type: ConsoleAssistantMessage}, View: &fixedLinesComponent{lines: []string{"WINDOW_TAIL_END"}}})

	engine.SetBatchPreviewMode(true)
	if !cv.tailWarmOnly {
		t.Fatal("SetBatchPreviewMode(true) on non-scrollback terminal did not enable tailWarmOnly")
	}
	// Simulate the post-commit frame after StartBatchDrain returns render loop to normal.
	engine.StartBatchDrain()
	engine.batchFrameMode.Store(batchModeNormal)

	scene := engine.buildSnapshot()
	canvasLen := baseCanvasHeight(scene.Layers)
	if canvasLen > 200 {
		t.Fatalf("tail-windowed snapshot produced %d canvas rows (want <= 200 window rows, not growing warm-prefix height)", canvasLen)
	}
	found := false
	for _, l := range scene.Layers {
		for _, line := range l.Content {
			if line == "WINDOW_TAIL_END" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("window-canvas snapshot missing bottom tail marker line")
	}
	if cv.TotalHeight() != 0 {
		t.Fatalf("TotalHeight = %d before warm, want 0 (renderCache.lines untouched)", cv.TotalHeight())
	}
}
