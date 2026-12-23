// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"fmt"
	"strings"
	"testing"

	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/tui"
)

// TestOrchestratorBrowserOverlayFilmstrip validates the real orchestrator
// browser overlay composited over a populated chat transcript (which contains
// its own box borders) using the production showOrchestratorBrowserOverlay
// wiring and the protocol-free AgentFrame view.
func TestOrchestratorBrowserOverlayFilmstrip(t *testing.T) {
	for _, width := range []int{80, 153} {
		t.Run(fmt.Sprintf("width=%d", width), func(t *testing.T) {
			sc := newUIScenario(t, width, 34)

			// Seed chat panel lines with rounded box borders (the kind of lines
			// that previously appeared directly above/beside the broken overlay).
			bar := strings.Repeat("─", width-2)
			roundedBox := "╭" + bar + "╮\n" + "│ chat panel content" + strings.Repeat(" ", width-21) + "│\n" + "╰" + bar + "╯"
			sc.engine.ApplySync(func() {
				sc.chat.AddUserMessage("Please refactor the auth package")
				sc.chat.AddSystemMessagePreformatted(roundedBox)
				sc.chat.AddAssistantMessage("Working on the auth refactor across modules.")
			})
			sc.engine.RenderNow()
			sc.film.Capture("chat-before-browser", sc.engine.AgentFrame(), sc.status.Text())

			rootDir := t.TempDir()
			store := orchestrator.NewFileEventStore(rootDir, "run-1")
			if err := store.Append(orchestrator.Event{Type: orchestrator.EventRunStarted, Payload: map[string]any{
				"name": "happy.hare", "objective": "refactor auth", "topology": "fanout",
			}}); err != nil {
				t.Fatalf("append run started: %v", err)
			}

			showOrchestratorBrowserOverlay(sc.engine, rootDir)
			sc.engine.RenderNow()
			frame := sc.engine.AgentFrame()
			sc.film.Capture("browser-overlay-open", frame, sc.status.Text())

			assertOverlayFrameBox(t, frame.Visible, width, true)
			for _, want := range []string{"happy.hare", "fanout", "refactor auth"} {
				if !frameContains(frame, want) {
					t.Errorf("browser overlay over chat missing %q:\n%s", want, frame.Dump())
				}
			}
			top, bot := findOverlayBoxBounds(t, frame.Visible)
			for i := top; i <= bot; i++ {
				if strings.Contains(frame.Visible[i], "chat panel content") {
					t.Errorf("underlying chat leaked into overlay row %d: %q", i, frame.Visible[i])
				}
			}

			// Navigation inside overlay then close via 'q' key routed through TUI.
			sc.engine.SendKey(tui.KeyDown)
			sc.engine.SendKey("q")
			sc.engine.RenderNow()
			sc.film.Capture("browser-after-q", sc.engine.AgentFrame(), sc.status.Text())
			after := sc.engine.AgentFrame()
			for _, line := range after.Visible {
				if strings.Contains(line, "Orchestrator Runs") {
					t.Errorf("browser overlay still visible after pressing q:\n%s", after.Dump())
				}
			}

			// Also verify empty browser over chat renders aligned box and "no runs".
			emptyDir := t.TempDir()
			showOrchestratorBrowserOverlay(sc.engine, emptyDir)
			sc.engine.RenderNow()
			emptyFrame := sc.engine.AgentFrame()
			sc.film.Capture("browser-overlay-empty", emptyFrame, sc.status.Text())
			assertOverlayFrameBox(t, emptyFrame.Visible, width, false)
			if !frameContains(emptyFrame, "no runs") {
				t.Errorf("empty browser overlay over chat missing 'no runs':\n%s", emptyFrame.Dump())
			}
			// Close the second overlay via Escape key.
			sc.engine.SendKey(tui.KeyEscape)
			sc.engine.RenderNow()
		})
	}
}

func findOverlayBoxBounds(t *testing.T, visible []string) (int, int) {
	t.Helper()
	top, bot := -1, -1
	for i, line := range visible {
		s := line
		if top == -1 && strings.HasPrefix(s, "┌") && strings.HasSuffix(s, "┐") {
			top = i
		}
		if top != -1 && strings.HasPrefix(s, "└") && strings.HasSuffix(s, "┘") {
			bot = i
			break
		}
	}
	if top < 0 || bot <= top {
		t.Fatalf("overlay box top/bottom not found in visible frame (top=%d bot=%d):\n%s", top, bot, strings.Join(visible, "\n"))
	}
	return top, bot
}

func assertOverlayFrameBox(t *testing.T, visible []string, width int, hasRuns bool) {
	t.Helper()
	top, bot := findOverlayBoxBounds(t, visible)
	expectedRows := 13
	if width > 40 {
		expectedRows = 17
	}
	if bot-top+1 != expectedRows {
		t.Errorf("overlay box rows = %d, want %d (contiguous, unbroken)", bot-top+1, expectedRows)
	}

	inner := width - 3
	l := inner * 2 / 5
	if inner >= 17 && l < 8 {
		l = 8
	} else if inner >= 9 && l < 4 {
		l = 4
	}
	if l < 1 {
		l = 1
	}
	if l > inner-1 {
		l = inner - 1
	}
	midCol := l + 1

	for i := top; i <= bot; i++ {
		line := visible[i]
		if got := ansi.Width(line); got != width {
			t.Fatalf("overlay screen row %d width = %d, want %d (side leakage or clipping): %q", i, got, width, line)
		}
		if strings.ContainsAny(line, "╭╮╰╯") {
			t.Errorf("overlay row %d contains rounded border glyph: %q", i, line)
		}
	}

	topRunes := []rune(visible[top])
	if topRunes[0] != '┌' || topRunes[midCol] != '┬' || topRunes[width-1] != '┐' {
		t.Errorf("overlay top rule junctions misaligned: %q", visible[top])
	}
	botRunes := []rune(visible[bot])
	if botRunes[0] != '└' || botRunes[midCol] != '┴' || botRunes[width-1] != '┘' {
		t.Errorf("overlay bottom rule junctions misaligned: %q", visible[bot])
	}
	divRunes := []rune(visible[top+2])
	if divRunes[0] != '├' || divRunes[midCol] != '┼' || divRunes[width-1] != '┤' {
		t.Errorf("overlay header divider not aligned: %q", visible[top+2])
	}
	for i := top + 1; i < bot; i++ {
		if i == top+2 {
			continue // header divider verified above
		}
		if i == bot-1 {
			// Full-width footer bar inside box.
			if !strings.HasPrefix(visible[i], "│") || !strings.HasSuffix(visible[i], "│") {
				t.Errorf("overlay footer row not enclosed in │...│: %q", visible[i])
			}
			continue
		}
		parts := strings.Split(visible[i], "│")
		if len(parts) != 4 {
			t.Errorf("overlay pane row %d vertical bars not exactly 3 at aligned columns: %q", i, visible[i])
			continue
		}
		if parts[0] != "" || parts[3] != "" || ansi.Width(parts[1]) != l || ansi.Width(parts[2]) != inner-l {
			t.Errorf("overlay pane row %d cell widths off: %q", i, visible[i])
		}
	}
	if !strings.Contains(visible[bot-1], "loaded") {
		t.Errorf("footer not inside box above bottom border: bottom-1=%q", visible[bot-1])
	}
	if hasRuns {
		joined := strings.Join(visible[top:bot+1], "\n")
		if strings.Contains(joined, "no runs") {
			t.Errorf("populated overlay shows 'no runs':\n%s", joined)
		}
	}
}
