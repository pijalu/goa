// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"fmt"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/tui"
)

// TestShowFlashReachesTerminalWhileSelectorOverlayOpen verifies that a flash
// posted while a tall selector overlay covers the bottom transcript rows is
// painted to the terminal and visible on screen (not merely appended to chat
// entries hidden behind the overlay), while still recorded in chat history
// and without touching the active spinner.
func TestShowFlashReachesTerminalWhileSelectorOverlayOpen(t *testing.T) {
	sc := newUIScenario(t, 100, 30)

	for i := 0; i < 40; i++ {
		sc.chat.AddSystemMessage(fmt.Sprintf("history filler line %02d", i))
	}
	sc.app.subs.statusMsg.Show("Busy spinner still running")

	items := make([]tui.SelectorItem, 14)
	for i := range items {
		items[i] = tui.SelectorItem{
			Value: fmt.Sprintf("opt-%d", i),
			Label: fmt.Sprintf("Option row %d", i),
		}
	}
	sel := tui.NewSelector("Stage 1 — lead:", items, "", make(chan string, 1))
	handle := sc.engine.ShowOverlay(sel, tui.OverlayOptions{CaptureInput: true})
	defer handle.Hide()

	sc.engine.RenderNow()
	baselineOut := ansi.Strip(strings.Join(sc.term.writes, ""))
	if !strings.Contains(baselineOut, "Stage 1 — lead:") {
		t.Fatalf("precondition: selector overlay not painted to terminal:\n%s", baselineOut)
	}

	sc.term.writes = nil
	const flash1 = "Cannot move stage further in that direction"
	sc.app.showFlash(&event.Flash{Text: flash1})
	sc.engine.RenderNow()

	painted := ansi.Strip(strings.Join(sc.term.writes, ""))
	if !strings.Contains(painted, flash1) {
		t.Errorf("flash not painted to terminal bytes while selector open:\n%s", painted)
	}
	visible := strings.Join(sc.engine.AgentFrame().Visible, "\n")
	if !strings.Contains(visible, flash1) {
		t.Errorf("flash not in visible frame with selector open:\n%s", visible)
	}
	if !strings.Contains(visible, "Stage 1 — lead:") {
		t.Errorf("selector overlay disappeared after flash:\n%s", visible)
	}

	// Chat history contract (filmstrip assertions and WebUI chat blocks) stays.
	_, inChat := sc.chat.Conversation.LastWhere(func(e tui.MessageEntry) bool {
		return strings.Contains(e.Data.Text, "⚡ "+flash1)
	})
	if !inChat {
		t.Errorf("flash missing from chat conversation history")
	}
	if got := sc.app.subs.statusMsg.Text(); got != "Busy spinner still running" {
		t.Errorf("statusMsg text clobbered by flash: got %q", got)
	}

	// A second refusal while still on the open selector also reaches screen.
	sc.term.writes = nil
	const flash2 = "Cannot move stage — breaks loop_back_to"
	sc.app.showFlash(&event.Flash{Text: flash2})
	sc.engine.RenderNow()
	painted2 := ansi.Strip(strings.Join(sc.term.writes, ""))
	if !strings.Contains(painted2, flash2) {
		t.Errorf("second flash not painted to terminal bytes:\n%s", painted2)
	}
	visible2 := strings.Join(sc.engine.AgentFrame().Visible, "\n")
	if !strings.Contains(visible2, flash2) {
		t.Errorf("second flash not in visible frame:\n%s", visible2)
	}
}
