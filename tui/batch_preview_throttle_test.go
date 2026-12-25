// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"
	"time"
)

// serveOnePreviewSnapshot feeds one buildSnapshot reply to renderBatchPreviewFrame
// over snapReq without starting renderLoop (prepare runs on the snapshot goroutine
// before buildSnapshot so all viewport mutation is serialized).
func serveOnePreviewSnapshot(engine *TUI, prepare func()) {
	if engine.snapReq == nil {
		engine.snapReq = make(chan chan<- *Scene)
	}
	go func() {
		reply := <-engine.snapReq
		if prepare != nil {
			prepare()
		}
		reply <- engine.buildSnapshot()
	}()
}

func TestPTYBatchPreviewThrottlesFullPaintAndKeepsBandEcho(t *testing.T) {
	term := &fakeTerminal{w: 100, h: 30}
	engine := NewTUI(term)
	cv := NewChatViewport()
	ed := NewEditor()
	ed.SetTUI(engine)
	engine.AddChild(cv)
	engine.AddChild(ed)
	engine.SetFocus(ed)
	engine.SetBatchPreviewMode(true)

	oldInterval := batchPreviewFullInterval
	batchPreviewFullInterval = time.Hour
	t.Cleanup(func() { batchPreviewFullInterval = oldInterval })

	serveOnePreviewSnapshot(engine, func() {
		cv.Append(MessageEntry{Data: MessageData{Type: ConsoleAssistantMessage}, View: &fixedLinesComponent{lines: []string{"TRANSCRIPT_PREVIEW_ROW_1"}}})
		ed.SetText("base")
	})
	engine.renderBatchPreviewFrame()
	emu := NewTermEmulator(30, 100)
	w0 := term.Writes()
	for _, s := range w0 {
		emu.Process(s)
	}
	if !emuContains(emu, "TRANSCRIPT_PREVIEW_ROW_1") {
		t.Fatal("first PTY preview frame did not paint full preview window")
	}

	// Immediate second preview within interval: band-only paint (echo arrives,
	// new transcript row is not repainted on PTY until next throttled full frame).
	serveOnePreviewSnapshot(engine, func() {
		cv.Append(MessageEntry{Data: MessageData{Type: ConsoleAssistantMessage}, View: &fixedLinesComponent{lines: []string{"TRANSCRIPT_PREVIEW_ROW_2"}}})
		ed.SetText("base_echo")
	})
	frame2Start := len(term.Writes())
	engine.renderBatchPreviewFrame()
	frame2Writes := term.Writes()[frame2Start:]
	var joined2 strings.Builder
	for _, s := range frame2Writes {
		emu.Process(s)
		joined2.WriteString(s)
	}
	if !emuContains(emu, "base_echo") {
		t.Fatal("throttled band-only preview frame dropped live input echo")
	}
	if strings.Contains(joined2.String(), "TRANSCRIPT_PREVIEW_ROW_2") {
		t.Fatal("throttled PTY preview frame still wrote new transcript rows to terminal")
	}

	// After interval expires, full preview resumes and includes ROW_2.
	batchPreviewFullInterval = 0
	serveOnePreviewSnapshot(engine, nil)
	engine.renderBatchPreviewFrame()
	emu2 := emulatorFromWrites(term.Writes(), 30, 100)
	if !emuContains(emu2, "TRANSCRIPT_PREVIEW_ROW_2") {
		t.Fatal("preview after throttle interval did not repaint full transcript window")
	}
}

func TestSceneObserverBatchPreviewNotThrottled(t *testing.T) {
	term := &observingTestTerminal{fakeTerminal: &fakeTerminal{w: 100, h: 30}}
	engine := NewTUI(term)
	cv := NewChatViewport()
	engine.AddChild(cv)
	engine.SetBatchPreviewMode(true)

	oldInterval := batchPreviewFullInterval
	batchPreviewFullInterval = time.Hour
	t.Cleanup(func() { batchPreviewFullInterval = oldInterval })

	serveOnePreviewSnapshot(engine, func() {
		cv.Append(MessageEntry{Data: MessageData{Type: ConsoleAssistantMessage}, View: &fixedLinesComponent{lines: []string{"OBS_PREVIEW_1"}}})
	})
	engine.renderBatchPreviewFrame()
	serveOnePreviewSnapshot(engine, func() {
		cv.Append(MessageEntry{Data: MessageData{Type: ConsoleAssistantMessage}, View: &fixedLinesComponent{lines: []string{"OBS_PREVIEW_2"}}})
	})
	start := len(term.Writes())
	engine.renderBatchPreviewFrame()
	joined := strings.Join(term.Writes()[start:], "")
	if !strings.Contains(joined, "OBS_PREVIEW_2") {
		t.Fatal("SceneObserver preview frame skipped full transcript paint on rapid updates")
	}
}
