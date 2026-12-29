// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import "testing"

func TestWarmTranscriptTailWindowBoundsRenderAndKeepsTailWindowedScene(t *testing.T) {
	term := &fakeTerminal{w: 100, h: 30}
	engine := NewTUI(term)
	cv := NewChatViewport()
	engine.AddChild(cv)
	const entryCount = 200
	views := make([]*countingRenderView, entryCount)
	for i := range views {
		views[i] = &countingRenderView{id: i, nlines: 20}
		cv.Append(MessageEntry{Data: MessageData{Type: ConsoleUserMessage}, View: views[i]})
	}
	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Stop)

	engine.ApplySync(func() { engine.WarmTranscriptTailWindow() })

	height := cv.TotalHeight()
	if height == 0 {
		t.Fatal("WarmTranscriptTailWindow left TotalHeight at 0, want non-empty tail cache")
	}
	if height > 120 {
		t.Fatalf("WarmTranscriptTailWindow cached %d lines, want bounded tail <= 120 lines (not 4000 full lines)", height)
	}
	rendersAfterWarm := totalViewRenders(views)
	if rendersAfterWarm > 64 {
		t.Fatalf("WarmTranscriptTailWindow rendered %d entry views, want <= 64 tail entries", rendersAfterWarm)
	}
	lines := cv.sceneLines(100)
	if len(lines) > 30 {
		t.Fatalf("post-tail-warm sceneLines returned %d lines, want tail window <= 30 lines", len(lines))
	}
	if extra := totalViewRenders(views) - rendersAfterWarm; extra != 0 {
		t.Fatalf("sceneLines after tail warm cold-rendered %d more views, want 0", extra)
	}
}
