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
		c := browserOverlayWidthCase{width: width}
		t.Run(fmt.Sprintf("width=%d", width), c.run)
	}
}

// browserOverlayWidthCase drives the overlay filmstrip at one terminal width.
type browserOverlayWidthCase struct {
	width int
}

// populatedOverlayDir seeds one finished run for the populated overlay.
func populatedOverlayDir(t *testing.T) string {
	t.Helper()
	rootDir := t.TempDir()
	store := orchestrator.NewFileEventStore(rootDir, "run-1")
	if err := store.Append(orchestrator.Event{Type: orchestrator.EventRunStarted, Payload: map[string]any{
		"name": "happy.hare", "objective": "refactor auth", "topology": "fanout",
	}}); err != nil {
		t.Fatalf("append run started: %v", err)
	}
	return rootDir
}

// seedChat populates the chat transcript (with its own rounded box borders) and
// captures the pre-overlay frame.
func (c browserOverlayWidthCase) seedChat(t *testing.T) *uiScenario {
	t.Helper()
	sc := newUIScenario(t, c.width, 34)

	// Seed chat panel lines with rounded box borders (the kind of lines
	// that previously appeared directly above/beside the broken overlay).
	bar := strings.Repeat("─", c.width-2)
	roundedBox := "╭" + bar + "╮\n" + "│ chat panel content" + strings.Repeat(" ", c.width-21) + "│\n" + "╰" + bar + "╯"
	sc.engine.ApplySync(func() {
		sc.chat.AddUserMessage("Please refactor the auth package")
		sc.chat.AddSystemMessagePreformatted(roundedBox)
		sc.chat.AddAssistantMessage("Working on the auth refactor across modules.")
	})
	sc.engine.RenderNow()
	sc.film.Capture("chat-before-browser", sc.engine.AgentFrame(), sc.status.Text())
	return sc
}

func (c browserOverlayWidthCase) run(t *testing.T) {
	sc := c.seedChat(t)
	c.assertOverlayOpen(t, sc)
	c.assertOverlayClosedByQ(t, sc)
	c.assertEmptyOverlay(t, sc)
}

func (c browserOverlayWidthCase) assertOverlayOpen(t *testing.T, sc *uiScenario) {
	t.Helper()
	showOrchestratorBrowserOverlay(sc.engine, populatedOverlayDir(t))
	sc.engine.RenderNow()
	frame := sc.engine.AgentFrame()
	sc.film.Capture("browser-overlay-open", frame, sc.status.Text())

	assertOverlayFrameBox(t, frame.Visible, c.width, true)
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
}

// assertOverlayClosedByQ navigates inside the overlay then closes it via 'q'.
func (c browserOverlayWidthCase) assertOverlayClosedByQ(t *testing.T, sc *uiScenario) {
	t.Helper()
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
}

// assertEmptyOverlay verifies an empty browser over chat renders an aligned box
// and "no runs", then closes it via Escape.
func (c browserOverlayWidthCase) assertEmptyOverlay(t *testing.T, sc *uiScenario) {
	t.Helper()
	showOrchestratorBrowserOverlay(sc.engine, t.TempDir())
	sc.engine.RenderNow()
	emptyFrame := sc.engine.AgentFrame()
	sc.film.Capture("browser-overlay-empty", emptyFrame, sc.status.Text())
	assertOverlayFrameBox(t, emptyFrame.Visible, c.width, false)
	if !frameContains(emptyFrame, "no runs") {
		t.Errorf("empty browser overlay over chat missing 'no runs':\n%s", emptyFrame.Dump())
	}
	sc.engine.SendKey(tui.KeyEscape)
	sc.engine.RenderNow()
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
	expectedRows := overlayExpectedRows(width)
	if bot-top+1 != expectedRows {
		t.Errorf("overlay box rows = %d, want %d (contiguous, unbroken)", bot-top+1, expectedRows)
	}

	inner := width - 3
	l := overlayLeftPaneWidth(inner)
	midCol := l + 1

	assertOverlayRowWidths(t, visible, top, bot, width)
	assertOverlayRuleGlyphs(t, visible, top, bot, midCol, width)
	assertOverlayPaneRows(t, visible, top, bot, l, inner)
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

// overlayExpectedRows is the overlay box height for a terminal width.
func overlayExpectedRows(width int) int {
	if width > 40 {
		return 17
	}
	return 13
}

// overlayLeftPaneWidth mirrors the overlay layout's clamped left pane width.
func overlayLeftPaneWidth(inner int) int {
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
	return l
}

// assertOverlayRowWidths checks each overlay row fills the terminal exactly and
// never falls back to rounded border glyphs.
func assertOverlayRowWidths(t *testing.T, visible []string, top, bot, width int) {
	t.Helper()
	for i := top; i <= bot; i++ {
		line := visible[i]
		if got := ansi.Width(line); got != width {
			t.Fatalf("overlay screen row %d width = %d, want %d (side leakage or clipping): %q", i, got, width, line)
		}
		if strings.ContainsAny(line, "╭╮╰╯") {
			t.Errorf("overlay row %d contains rounded border glyph: %q", i, line)
		}
	}
}

// assertOverlayRuleGlyphs checks the top, bottom and header divider junctions
// line up on the computed mid column.
func assertOverlayRuleGlyphs(t *testing.T, visible []string, top, bot, midCol, width int) {
	t.Helper()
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
}

// assertOverlayPaneRows checks the interior rows: the header divider is skipped,
// the footer row is enclosed, and every other row has three aligned vertical bars.
func assertOverlayPaneRows(t *testing.T, visible []string, top, bot, l, inner int) {
	t.Helper()
	for i := top + 1; i < bot; i++ {
		switch {
		case i == top+2:
			continue // header divider verified above
		case i == bot-1:
			assertOverlayFooterRow(t, visible[i])
		default:
			assertOverlayPaneRowWidths(t, i, visible[i], l, inner)
		}
	}
}

// assertOverlayFooterRow checks the full-width footer bar stays inside the box.
func assertOverlayFooterRow(t *testing.T, line string) {
	t.Helper()
	if !strings.HasPrefix(line, "│") || !strings.HasSuffix(line, "│") {
		t.Errorf("overlay footer row not enclosed in │...│: %q", line)
	}
}

// assertOverlayPaneRowWidths checks one pane row splits into the expected cells.
func assertOverlayPaneRowWidths(t *testing.T, i int, line string, l, inner int) {
	t.Helper()
	parts := strings.Split(line, "│")
	if len(parts) != 4 {
		t.Errorf("overlay pane row %d vertical bars not exactly 3 at aligned columns: %q", i, line)
		return
	}
	if parts[0] != "" || parts[3] != "" || ansi.Width(parts[1]) != l || ansi.Width(parts[2]) != inner-l {
		t.Errorf("overlay pane row %d cell widths off: %q", i, line)
	}
}
