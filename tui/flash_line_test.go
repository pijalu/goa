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

// TestFlashLine_IdleExpiryAndRenderRequest covers idle zero-height rendering,
// active one-row rendering, render-dirty marking on Show, replacement
// by a newer flash, and clock-driven expiry.
func TestFlashLine_IdleExpiryAndRenderRequest(t *testing.T) {
	term := &fakeTerminal{w: 80, h: 24}
	engine := NewTUI(term)
	line := NewFlashLine()
	line.SetTUI(engine)

	if rows := line.Render(80); len(rows) != 0 {
		t.Fatalf("idle Render = %v, want zero rows", rows)
	}

	cur := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	line.now = func() time.Time { return cur }

	engine.renderDirty.Store(false)
	line.Show("⚡ first flash")
	if !engine.renderDirty.Load() {
		t.Errorf("Show did not request a render")
	}
	assertFlashSingleRow(t, line.Render(80), "first flash", 80)

	// Re-Show before expiry replaces text and pushes expiry out.
	cur = cur.Add(flashLineTTL - time.Second)
	line.Show("⚡ second flash")
	cur = cur.Add(2 * time.Second) // past first flash's original expiry
	assertFlashSingleRow(t, line.Render(80), "second flash", 80)
	if joined := strings.Join(line.Render(80), ""); strings.Contains(joined, "first flash") {
		t.Fatalf("re-Show Render still contains first flash: %q", joined)
	}

	// Expire past second flash TTL.
	cur = cur.Add(flashLineTTL)
	if rows := line.Render(80); len(rows) != 0 {
		t.Errorf("expired Render = %v, want zero rows", rows)
	}
}

func assertFlashSingleRow(t *testing.T, rows []string, wantText string, wantWidth int) {
	t.Helper()
	if len(rows) != 1 || !strings.Contains(rows[0], wantText) {
		t.Fatalf("active Render = %v, want one row containing %q", rows, wantText)
	}
	if got := visibleWidth(rows[0]); got != wantWidth {
		t.Errorf("row width = %d, want %d", got, wantWidth)
	}
}

// TestFlashLine_TimerExpiryClearsAndRequestsRender covers real timer-driven
// expiry clearing text and requesting a render without manual Show/Render calls.
func TestFlashLine_TimerExpiryClearsAndRequestsRender(t *testing.T) {
	term := &fakeTerminal{w: 80, h: 24}
	engine := NewTUI(term)
	line := NewFlashLine()
	line.SetTUI(engine)
	line.ttl = 15 * time.Millisecond

	engine.renderDirty.Store(false)
	line.Show("⚡ timer expiry")
	engine.renderDirty.Store(false)
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		if len(line.Render(80)) == 0 && engine.renderDirty.Load() {
			break
		}
		time.Sleep(3 * time.Millisecond)
	}
	if rows := line.Render(80); len(rows) != 0 {
		t.Fatalf("timer expiry did not clear line: %v", rows)
	}
	if !engine.renderDirty.Load() {
		t.Errorf("timer expiry did not request render")
	}
}

// TestFlashLine_VisibleOnTerminalWithTallOverlayAndRestoresChrome verifies via
// the real compositor + terminal byte stream + screen emulator that FlashLine
// sits in pinned chrome outside the overlay region: a tall overlay never covers
// it, and after expiry/clear the row is removed cleanly without stale text.
func TestFlashLine_VisibleOnTerminalWithTallOverlayAndRestoresChrome(t *testing.T) {
	const w, h = 100, 24
	term := &fakeTerminal{w: w, h: h}
	engine := NewTUI(term)
	header := NewHeader("goa", "test")
	chat := NewChatViewport()
	status := NewStatusMsg()
	line := NewFlashLine()
	inp := NewEditor()
	footer := NewFooter()

	engine.AddChild(header)
	engine.AddChild(chat)
	engine.AddChild(status)
	engine.AddChild(line)
	engine.AddChild(inp)
	engine.AddChild(footer)
	engine.SetFocus(inp)
	line.SetTUI(engine)
	inp.SetTUI(engine)

	if err := engine.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer engine.Stop()

	for i := 0; i < 40; i++ {
		chat.AddSystemMessage(fmt.Sprintf("filler %d", i))
	}
	footer.SetActiveAgent("local", "wire-main", "")

	items := make([]SelectorItem, 18)
	for i := range items {
		items[i] = SelectorItem{Value: fmt.Sprintf("v%d", i), Label: fmt.Sprintf("Option %d", i)}
	}
	sel := NewSelector("Stage 1 — lead:", items, "", make(chan string, 1))
	handle := engine.ShowOverlay(sel, OverlayOptions{CaptureInput: true})
	defer handle.Hide()
	engine.RenderNow()

	emu := newScreenEmulator(h, w)
	for _, wr := range term.writes {
		emu.Process(wr)
	}
	if !visibleContains(emu, h, "Stage 1 — lead:") {
		t.Fatalf("precondition: selector missing from emulator:\n%s", dumpEmu(emu, h))
	}

	const flash = "Cannot move stage further in that direction"
	line.Show("⚡ " + flash)
	engine.RenderNow()
	emu2 := newScreenEmulator(h, w)
	for _, wr := range term.writes {
		emu2.Process(wr)
	}
	if !visibleContains(emu2, h, flash) {
		t.Errorf("flash not on terminal screen with tall overlay open:\n%s", dumpEmu(emu2, h))
	}
	if !visibleContains(emu2, h, "search>") {
		t.Errorf("selector search row hidden after flash:\n%s", dumpEmu(emu2, h))
	}

	// Clear removes flash cleanly and leaves no stale flash text on grid.
	line.Clear()
	engine.RenderNow()
	emu3 := newScreenEmulator(h, w)
	for _, wr := range term.writes {
		emu3.Process(wr)
	}
	if visibleContains(emu3, h, flash) {
		t.Errorf("cleared flash still visible on emulator:\n%s", dumpEmu(emu3, h))
	}
	if !visibleContains(emu3, h, "wire-main") {
		t.Errorf("footer model label missing after flash clear:\n%s", dumpEmu(emu3, h))
	}
}
