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

func startInputEditorEngine(t *testing.T) (*TUI, *Editor, func(string)) {
	t.Helper()
	term := &fakeTerminal{w: 80, h: 24}
	engine := NewTUI(term)
	inp := NewEditor()
	inp.SetTUI(engine)
	engine.AddChild(NewChatViewport())
	engine.AddChild(inp)
	engine.SetFocus(inp)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	onInput := term.onInput
	if onInput == nil {
		t.Fatal("terminal Start did not capture onInput")
	}
	engine.RunLoops()
	return engine, inp, onInput
}

func TestInputPreemptsSaturatedCommandQueue(t *testing.T) {
	engine, inp, onInput := startInputEditorEngine(t)
	defer engine.Stop()

	release := make(chan struct{})
	gateHeld := make(chan struct{})
	engine.Apply(func() {
		close(gateHeld)
		<-release
	})
	<-gateHeld

	var mu sync.Mutex
	bgBeforeInput := 0
	for i := 0; i < 256; i++ {
		engine.cmds <- func() {
			mu.Lock()
			if inp.Text() == "" {
				bgBeforeInput++
			}
			mu.Unlock()
		}
	}

	sent := make(chan struct{})
	go func() {
		onInput("z")
		close(sent)
	}()

	enqueueBlocked := false
	select {
	case <-sent:
	case <-time.After(200 * time.Millisecond):
		enqueueBlocked = true
	}
	close(release) // release commandLoop before any further assertion

	sentAfterRelease := true
	select {
	case <-sent:
	case <-time.After(2 * time.Second):
		sentAfterRelease = false
	}
	engine.ApplySync(func() {})

	var text string
	engine.ApplySync(func() { text = inp.Text() })
	mu.Lock()
	before := bgBeforeInput
	mu.Unlock()

	if enqueueBlocked {
		t.Errorf("onInput blocked >200ms while t.cmds (256 slots) was full — terminal reader must never block on full FIFO")
	}
	if !sentAfterRelease {
		t.Fatal("onInput never completed even after commandLoop was released")
	}
	if text != "z" {
		t.Errorf("editor text = %q, want %q (input callback must route to editor)", text, "z")
	}
	if before != 0 {
		t.Errorf("%d queued background commands executed before keyboard input — input must preempt queued non-input work", before)
	}
}

func TestPriorityInputPreservesKeyOrder(t *testing.T) {
	engine, inp, onInput := startInputEditorEngine(t)
	defer engine.Stop()

	// Occupy the commandLoop briefly so keys queue up before draining.
	release := make(chan struct{})
	engine.Apply(func() { <-release })
	onInput("h")
	onInput("i")
	onInput("!")
	close(release)
	engine.ApplySync(func() {})

	var text string
	engine.ApplySync(func() { text = inp.Text() })
	if text != "hi!" {
		t.Errorf("typed text = %q, want %q", text, "hi!")
	}
}

func chatEntryTexts(chat *ChatViewport) []string {
	var out []string
	chat.Conversation.ForEach(func(e MessageEntry) {
		out = append(out, e.Data.Text)
	})
	return out
}

func containsEntryText(texts []string, needle string) bool {
	for _, s := range texts {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

func TestClearTranscriptResetsWatermarkBeforeNextRender(t *testing.T) {
	term := &fakeTerminal{w: 80, h: 24}
	engine := NewTUI(term)
	chat := NewChatViewport()
	chat.SetMaxScrollbackLines(150)
	inp := NewEditor()
	inp.SetTUI(engine)
	engine.AddChild(chat)
	engine.AddChild(inp)
	engine.SetFocus(inp)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	engine.RunLoops()
	defer engine.Stop()

	engine.ApplySync(func() {
		for i := 0; i < 150; i++ {
			chat.AddUserMessage(fmt.Sprintf("S1_PROMPT_%03d previous session content lines that fill scrollback nicely", i))
		}
	})
	engine.RenderNow()
	engine.RenderNow()

	var wmBefore int
	engine.ApplySync(func() { wmBefore = int(chat.scrollWatermark.Load()) })
	if wmBefore < 200 {
		t.Fatalf("precondition: session 1 watermark = %d, want >= 200", wmBefore)
	}

	// Session switch clear, exactly as app.clearChat does on commandLoop.
	const earlyMarker = "SESSION2_EARLY_USER_MARKER_0"
	engine.ApplySync(func() {
		chat.Clear()
		engine.ClearTranscript()
		if got := chat.scrollWatermark.Load(); got != 0 {
			t.Errorf("scrollWatermark right after ClearTranscript = %d, want 0", got)
		}
		if chat.transcriptOrigin != 0 {
			t.Errorf("transcriptOrigin right after ClearTranscript = %d, want 0", chat.transcriptOrigin)
		}
		chat.AddUserMessage(earlyMarker + " fresh session first prompt with enough words to wrap across lines in the narrow viewport")
		for i := 1; i < 80; i++ {
			chat.AddUserMessage(fmt.Sprintf("S2_PROMPT_%03d fresh session body with enough text to wrap across multiple rendered lines for prompt %d", i, i))
		}
	})

	engine.RenderNow() // first post-clear scene build runs trimScrollbackToCap

	var texts []string
	engine.ApplySync(func() { texts = chatEntryTexts(chat) })
	if !containsEntryText(texts, earlyMarker) {
		t.Errorf("first prompt of post-clear session was evicted before first render under stale watermark %d (entries left=%d)", wmBefore, len(texts))
	}
}

func countDrainClearWipes(writes []string) int {
	n := 0
	for _, w := range writes {
		n += strings.Count(w, "\x1b[3J")
	}
	return n
}

func screenContainsRow(emu *TermEmulator, height int, needle string) bool {
	for r := 0; r < height; r++ {
		if strings.Contains(emu.Visible(r), needle) {
			return true
		}
	}
	return false
}

func makeDrainSliceScene(transcript, chrome []string, clearGen uint64, cursorCol int) *Scene {
	canvasLen := len(transcript) + len(chrome)
	return &Scene{
		TerminalW:    100,
		TerminalH:    30,
		ChromeHeight: len(chrome),
		ClearGen:     clearGen,
		Layers: []Layer{
			{Name: "chat", Kind: LayerBase, Rect: Rect{X: 0, Y: 0, W: 100, H: len(transcript)}, Content: transcript},
			{Name: "chrome", Kind: LayerBase, Rect: Rect{X: 0, Y: len(transcript), W: 100, H: len(chrome)}, Content: chrome},
		},
		Cursor: &CursorPos{Row: canvasLen - 1, Col: cursorCol},
	}
}

func assertExactScrollbackRows(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("scrollback row count = %d, want %d (first extra/missing near boundary)", len(got), len(want))
	}
	for i := range want {
		if strings.TrimRight(got[i], " ") != strings.TrimRight(want[i], " ") {
			t.Fatalf("scrollback row %d = %q, want %q", i, strings.TrimRight(got[i], " "), strings.TrimRight(want[i], " "))
		}
	}
}

func runDrainSlicesUntilDone(comp *Compositor, term *fakeTerminal, emu *TermEmulator, transcript, baseChrome []string, maxBytes, maxRows int) (fed int, maxWrite int, slices int) {
	for ; slices < 2000; slices++ {
		chrome := append([]string(nil), baseChrome...)
		typed := fmt.Sprintf("inp-%d", slices)
		chrome[len(baseChrome)-1] = "INPUT > " + typed
		scene := makeDrainSliceScene(transcript, chrome, comp.ClearGen(), 9+len(typed))
		more, wrote := comp.renderBatchDrainFrame(scene, maxBytes, maxRows)
		if !wrote {
			break
		}
		writes := term.Writes()
		for _, w := range writes[fed:] {
			emu.Process(w)
			if len(w) > maxWrite {
				maxWrite = len(w)
			}
		}
		fed = len(writes)
		if screenHasInput(emu, 30, "INPUT > "+typed) {
			slices++
		}
		if !more {
			return fed, maxWrite, slices
		}
	}
	return fed, maxWrite, slices
}

func screenHasInput(emu *TermEmulator, height int, row string) bool {
	return screenContainsRow(emu, height, row)
}

func TestRenderBatchDrainFramePushesExactScrollbackSlices(t *testing.T) {
	const width, height, chromeH = 100, 30, 6
	var transcript []string
	for i := 0; i < 1200; i++ {
		transcript = append(transcript, fmt.Sprintf("ROW-%04d exact ordered backlog line content for scrollback check", i))
	}
	baseChrome := []string{"STATUS idle", "footer-a", "footer-b", "footer-c", "footer-d", "INPUT > "}
	term := &fakeTerminal{w: width, h: height}
	comp := NewCompositor(term)
	comp.Clear()
	emu := NewTermEmulator(height, width)

	fed, maxWrite, slices := runDrainSlicesUntilDone(comp, term, emu, transcript, baseChrome, 1200, 10)
	if slices <= 1 || slices >= 2000 {
		t.Fatalf("unexpected slice count %d", slices)
	}
	if maxWrite > 8192 {
		t.Errorf("max single drain write = %d bytes, want <= 8192 (bounded slices)", maxWrite)
	}
	if w := countDrainClearWipes(term.Writes()); w != 1 {
		t.Errorf("wipes during drain = %d, want exactly 1 (the Clear wipe)", w)
	}

	pm := newWindowMapping(len(transcript)+chromeH, height, chromeH, 0)
	wantSB := transcript[:pm.top]
	assertExactScrollbackRows(t, emu.Scrollback(), wantSB)

	comp.Render(makeDrainSliceScene(transcript, baseChrome, comp.ClearGen(), 9))
	feedNewTermWrites(term, emu, &fed)
	if w := countDrainClearWipes(term.Writes()); w != 1 {
		t.Errorf("post-drain normal Render added wipes (total=%d), want 1", w)
	}
	assertExactScrollbackRows(t, emu.Scrollback(), wantSB)
}

func feedNewTermWrites(term *fakeTerminal, emu *TermEmulator, fed *int) {
	writes := term.Writes()
	for _, w := range writes[*fed:] {
		emu.Process(w)
	}
	*fed = len(writes)
}

type slowDrainTerm struct {
	*fakeTerminal
}

func (s *slowDrainTerm) Write(p []byte) (int, error) {
	time.Sleep(2 * time.Millisecond)
	return s.fakeTerminal.Write(p)
}

func sendDrainProbe(onInput func(string), s string) {
	for _, r := range s {
		onInput(string(r))
	}
}

func orderedMarkersPresent(lines []string, count int) (bool, int) {
	joined := strings.Join(lines, "\n")
	pos := 0
	for i := 0; i < count; i++ {
		m := fmt.Sprintf("DRAIN_MARK_%03d", i)
		idx := strings.Index(joined[pos:], m)
		if idx < 0 {
			return false, i
		}
		pos += idx + len(m)
	}
	return true, count
}

func measureDrainEcho(onInput func(string), term *fakeTerminal, emu *TermEmulator) float64 {
	tw := time.Now()
	sendDrainProbe(onInput, "kq")
	fed := 0
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		feedNewTermWrites(term, emu, &fed)
		if screenContainsRow(emu, 30, "kq") {
			return float64(time.Since(tw).Microseconds()) / 1000.0
		}
		time.Sleep(2 * time.Millisecond)
	}
	return -1
}

func waitDrainInactive(engine *TUI) {
	waitDeadline := time.Now().Add(5 * time.Second)
	for engine.batchFrameMode.Load() != batchModeNormal && time.Now().Before(waitDeadline) {
		time.Sleep(5 * time.Millisecond)
	}
	engine.RenderNow()
}

func maxWriteLen(writes []string) int {
	m := 0
	for _, w := range writes {
		if len(w) > m {
			m = len(w)
		}
	}
	return m
}

func visibleAndScrollbackLines(emu *TermEmulator, h int) []string {
	var vis []string
	for r := 0; r < h; r++ {
		vis = append(vis, emu.Visible(r))
	}
	return append(emu.Scrollback(), vis...)
}

func TestStartBatchDrainInterleavesInputEcho(t *testing.T) {
	base := &fakeTerminal{w: 100, h: 30}
	term := &slowDrainTerm{fakeTerminal: base}
	engine := NewTUI(term)
	chat := NewChatViewport()
	chat.SetMaxScrollbackLines(0)
	inp := NewEditor()
	inp.SetTUI(engine)
	engine.AddChild(chat)
	engine.AddChild(inp)
	engine.SetFocus(inp)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	engine.RunLoops()
	defer engine.Stop()

	engine.ApplySync(func() { chat.AddUserMessage("PRE_BATCH_OLD_SENTINEL") })
	engine.RenderNow()
	writesBefore := len(base.Writes())

	engine.ApplySync(func() {
		chat.Clear()
		engine.ClearTranscript()
		for i := 0; i < 250; i++ {
			chat.AddUserMessage(fmt.Sprintf("DRAIN_MARK_%03d batch replay content with realistic body text that wraps across lines in the viewport row %d", i, i))
		}
		engine.StartBatchDrain()
	})

	base.mu.Lock()
	onInput := base.onInput
	base.mu.Unlock()
	if onInput == nil {
		t.Fatal("terminal onInput not captured")
	}

	echoMs := measureDrainEcho(onInput, base, NewTermEmulator(30, 100))
	if echoMs < 0 {
		t.Fatal("typed probe never echoed on screen during/after batch drain")
	}
	if echoMs > 200.0 {
		t.Errorf("keystroke echo during batch drain took %.1fms, want < 200ms", echoMs)
	}

	waitDrainInactive(engine)
	if mw := maxWriteLen(base.Writes()[writesBefore:]); mw > 96*1024 {
		t.Errorf("max write during StartBatchDrain = %d bytes, want <= 98304", mw)
	}

	allEmu := NewTermEmulator(30, 100)
	for _, w := range base.Writes() {
		allEmu.Process(w)
	}
	if ok, at := orderedMarkersPresent(visibleAndScrollbackLines(allEmu, 30), 250); !ok {
		t.Errorf("drained scrollback+screen missing/out-of-order at marker index %d (of 250)", at)
	}
}

func countPlainClearWipes(writes []string) int {
	n := 0
	for _, w := range writes {
		n += strings.Count(w, "\x1b[2J")
	}
	return n
}

func TestRenderBatchPreviewKeepsClearPendingWithoutWipes(t *testing.T) {
	term := &fakeTerminal{w: 100, h: 30}
	comp := NewCompositor(term)
	comp.Clear()
	emu := NewTermEmulator(30, 100)
	fed := 0

	var transcript []string
	for i := 0; i < 120; i++ {
		transcript = append(transcript, fmt.Sprintf("ROW_%03d preview canvas row", i))
	}
	for step := 0; step < 6; step++ {
		shown := 20 * (step + 1)
		inputLine := fmt.Sprintf("INPUT > pv%d", step)
		chrome := []string{"STATUS IDLE", inputLine}
		sc := makeDrainSliceScene(transcript[:shown], chrome, comp.ClearGen(), 10)
		comp.renderBatchPreview(sc)
		feedNewTermWrites(term, emu, &fed)
		if !screenHasInput(emu, 30, inputLine) {
			t.Errorf("preview step %d did not paint %q on screen", step, inputLine)
		}
		if len(emu.Scrollback()) != 0 {
			t.Errorf("preview step %d pushed %d rows to scrollback, want 0", step, len(emu.Scrollback()))
		}
	}
	writes := term.Writes()
	if n := countDrainClearWipes(writes); n != 0 {
		t.Errorf("preview emitted %d 3J wipes, want 0", n)
	}
	if n := countPlainClearWipes(writes); n != 0 {
		t.Errorf("preview emitted %d 2J wipes, want 0", n)
	}
	if wm := comp.ScrollWatermark(); wm != 0 {
		t.Errorf("preview changed scrollTop to %d, want 0", wm)
	}
	comp.mu.Lock()
	clearStillPending := comp.clearRequested
	comp.mu.Unlock()
	if !clearStillPending {
		t.Error("preview consumed clearRequested; drain would miss canonical clear")
	}

	_, wrote := comp.renderBatchDrainFrame(makeDrainSliceScene(transcript, []string{"STATUS IDLE", "INPUT > done"}, comp.ClearGen(), 12), 48000, 200)
	if !wrote {
		t.Fatal("first drain slice did not write")
	}
	if n := countDrainClearWipes(term.Writes()); n != 1 {
		t.Errorf("3J wipes after first drain slice = %d, want exactly 1", n)
	}
}

func assertWarmMatchesRebuild(t *testing.T, cv, ref *ChatViewport) {
	t.Helper()
	got := cv.renderCache.lines
	want := ref.renderCache.lines
	if len(got) != len(want) {
		t.Fatalf("warmed renderCache.lines len = %d, fullRebuild len = %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("warmed renderCache.lines[%d] differs from fullRebuild", i)
		}
	}
	for i := range cv.entries {
		if cv.entries[i].lineOffset != ref.entries[i].lineOffset {
			t.Fatalf("entry %d lineOffset = %d, fullRebuild = %d", i, cv.entries[i].lineOffset, ref.entries[i].lineOffset)
		}
	}
}

func TestWarmTranscriptRangeBuildsExactCacheOnFastPath(t *testing.T) {
	term := &fakeTerminal{w: 100, h: 30}
	engine := NewTUI(term)
	chat := NewChatViewport()
	ref := NewChatViewport()
	engine.AddChild(chat)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	const entries = 200
	for i := 0; i < entries; i++ {
		msg := fmt.Sprintf("WARM_ENTRY_%03d ", i) + strings.Repeat(fmt.Sprintf("body-%d-", i%13), 9)
		chat.AddUserMessage(msg)
		ref.AddUserMessage(msg)
	}
	ref.fullRebuild(100)

	// 1ns budget processes exactly one entry per call → forces partial slices.
	pos, steps, partialChecks := 0, 0, 0
	for {
		next, done := engine.WarmTranscriptRange(pos, time.Nanosecond)
		if !done {
			before := len(chat.renderCache.lines)
			_ = engine.buildSnapshot()
			if len(chat.renderCache.lines) != before {
				t.Fatalf("partial warm buildSnapshot missed fast path: lines %d -> %d", before, len(chat.renderCache.lines))
			}
			partialChecks++
		}
		steps++
		pos = next
		if done || steps > entries+10 {
			break
		}
	}
	if steps <= 1 || partialChecks == 0 {
		t.Fatalf("warm ran in %d slices (partialChecks=%d), want multi-slice partial warm", steps, partialChecks)
	}
	assertWarmMatchesRebuild(t, chat, ref)
}

func measureTokenEcho(onInput func(string), term *fakeTerminal, emu *TermEmulator, fed *int, tok string) float64 {
	tw := time.Now()
	sendDrainProbe(onInput, tok)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		feedNewTermWrites(term, emu, fed)
		if screenContainsRow(emu, 30, tok) {
			return float64(time.Since(tw).Microseconds()) / 1000.0
		}
		time.Sleep(2 * time.Millisecond)
	}
	return -1
}

func TestBatchPreviewModePaintsInputWithZeroWipes(t *testing.T) {
	term := &fakeTerminal{w: 100, h: 30}
	engine := NewTUI(term)
	chat := NewChatViewport()
	chat.SetMaxScrollbackLines(0)
	inp := NewEditor()
	inp.SetTUI(engine)
	engine.AddChild(chat)
	engine.AddChild(inp)
	engine.SetFocus(inp)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	engine.RunLoops()
	defer engine.Stop()

	engine.ApplySync(func() {
		engine.ClearTranscript()
		engine.SetBatchPreviewMode(true)
	})
	time.Sleep(40 * time.Millisecond) // let pending clear-free preview paint

	bgDone := make(chan struct{})
	go func() {
		for i := 0; i < 30; i++ {
			engine.ApplySync(func() {
				chat.AddUserMessage(fmt.Sprintf("PREVIEW_BG_%02d background transcript row during warm/preview", i))
			})
			time.Sleep(3 * time.Millisecond)
		}
		close(bgDone)
	}()

	base := term
	base.mu.Lock()
	onInput := base.onInput
	base.mu.Unlock()
	writesAtStart := len(base.Writes())
	emu := NewTermEmulator(30, 100)
	fed := writesAtStart

	echo1 := measureTokenEcho(onInput, base, emu, &fed, "pvx")
	echo2 := measureTokenEcho(onInput, base, emu, &fed, "pvy")
	<-bgDone

	previewWrites := base.Writes()[writesAtStart:]
	if n := countDrainClearWipes(previewWrites); n != 0 {
		t.Errorf("preview phase emitted %d 3J wipes, want 0", n)
	}
	if n := countPlainClearWipes(previewWrites); n != 0 {
		t.Errorf("preview phase emitted %d 2J wipes, want 0", n)
	}
	for i, ms := range []float64{echo1, echo2} {
		if ms < 0 || ms > 200 {
			t.Errorf("preview echo probe %d = %.1fms, want >=0 and <200ms", i, ms)
		}
	}
}
