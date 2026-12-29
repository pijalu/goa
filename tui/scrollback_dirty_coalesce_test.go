// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"testing"
)

func mutatingWindowScene(gen uint64, tag string) *Scene {
	lines := make([]string, 40)
	for i := 0; i < 35; i++ {
		lines[i] = fmt.Sprintf("fixed scroll-off %d", i)
	}
	for i := 35; i < 40; i++ {
		lines[i] = fmt.Sprintf("%s window row %d", tag, i)
	}
	return &Scene{
		TerminalW:   40,
		TerminalH:   8,
		MutationGen: gen,
		Layers: []Layer{{
			Name: "c", Kind: LayerBase,
			Rect:    Rect{X: 0, Y: 0, W: 40, H: len(lines)},
			Content: lines,
		}},
	}
}

func TestCompositor_ScrollbackDirtyCoalescesUntilSettled(t *testing.T) {
	term := &fakeTerminal{w: 40, h: 8}
	comp := NewCompositor(term)

	comp.Render(mutatingWindowScene(1, "init"))
	comp.Render(mutatingWindowScene(2, "init"))
	base := scrollbackWipes(term.Writes())
	if base != 0 {
		t.Fatalf("baseline wipes = %d, want 0 before resync requests", base)
	}

	for gen := uint64(3); gen <= 8; gen++ {
		comp.RequestScrollbackResync()
		comp.Render(mutatingWindowScene(gen, fmt.Sprintf("mut%d", gen)))
	}
	during := scrollbackWipes(term.Writes()) - base
	if during != 0 {
		t.Errorf("scrollbackDirty emitted %d full scrollback wipes (ESC[3J resets) during active mutation — expected deferred coalescing", during)
	}

	comp.Render(mutatingWindowScene(8, "mut8")) // same MutationGen, identical content → settled
	after := scrollbackWipes(term.Writes()) - base
	if after != 1 {
		t.Errorf("after settling, total wipes = %d, want exactly 1 deferred resync", after)
	}
}

func TestChatViewport_SuppressOffscreenResyncDuringBatch(t *testing.T) {
	term := &fakeTerminal{w: 80, h: 10}
	engine := NewTUI(term)
	chat := NewChatViewport()
	engine.AddChild(chat)
	engine.AddChild(NewEditor())
	if err := engine.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer engine.Stop()

	resyncs := 0
	chat.SetScrollbackResyncRequest(func() { resyncs++ })

	for i := 0; i < 6; i++ {
		chat.AddSystemMessage(fmt.Sprintf("baseline-%d", i))
	}
	engine.RenderNow()
	tc := chat.AddToolExecution("bash", `{"command":"go test ./..."}`)
	tc.SetArgsComplete()
	tc.SetStatus(ToolRunning)
	engine.RenderNow()
	for i := 0; i < 12; i++ {
		chat.AddSystemMessage(fmt.Sprintf("below-%d", i))
	}
	engine.RenderNow()
	if !chat.IsScrolledOff(tc) {
		t.Fatal("fixture broken: tool must be off-screen")
	}

	sup, ok := any(chat).(interface{ SetSuppressOffscreenResync(bool) })
	if !ok {
		t.Fatal("ChatViewport does not support SetSuppressOffscreenResync — replay batches would storm offscreen resyncs")
	}
	sup.SetSuppressOffscreenResync(true)
	tc.SetOutput("progress during batch")
	if resyncs != 0 {
		t.Errorf("suppressed batch requested %d offscreen resyncs, want 0", resyncs)
	}

	sup.SetSuppressOffscreenResync(false)
	tc.SetOutput("live progress after batch")
	if resyncs != 1 {
		t.Errorf("after unsuppressing, offscreen live update resyncs = %d, want 1", resyncs)
	}
}
