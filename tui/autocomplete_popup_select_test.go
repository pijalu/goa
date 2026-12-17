// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/ansi"
)

// popupMenuMarkers are the section headers and hint rows the completion popup
// renders (editor_render.go categoryHeader / "(N more)"). None of them may
// survive on screen — or in terminal scrollback — once a menu entry has been
// selected.
var popupMenuMarkers = []string{"Most Used", "Commands", "Modifiers", "more)"}

// popupScene is a TUI with the editor's completion popup wired over a
// transcript that overflows the viewport, mirroring the geometry of the
// reported corruption (the menu floats over real transcript rows).
type popupScene struct {
	term   *fakeTerminal
	engine *TUI
	chat   *ChatViewport
	ed     *Editor
	w, h   int
	cmds   []string
}

const (
	popupTestW = 120
	popupTestH = 24
)

// newPopupScene builds the scene and fills the transcript with full-width
// marker rows so the viewport is scrolled (scrollback watermark > 0).
func newPopupScene(t *testing.T, rows int) *popupScene {
	t.Helper()
	s := &popupScene{term: &fakeTerminal{w: popupTestW, h: popupTestH}, w: popupTestW, h: popupTestH}
	s.engine = NewTUI(s.term)
	s.chat = NewChatViewport()
	s.engine.AddChild(s.chat)
	s.ed = NewEditor()
	s.ed.SetTUI(s.engine)
	s.ed.SetFocused(true)
	// Enough commands that the popup renders every section header plus a
	// "(N more)" hint, like the real command list.
	s.cmds = []string{"/skill", "/skill:run", "/skill:run:dream", "/skill:run:telegram", "/skill:show", "/skill:show:dream", "/skills", "/skill:list", "/skill:info", "/skill:open"}
	s.ed.SetCompleter(s.commandCompleter())
	s.engine.AddChild(s.ed)
	s.engine.SetFocus(s.ed)
	footer := NewFooter()
	footer.SetData(FooterData{Workdir: "/test", Mode: "yolo", Profile: "coder", Model: "m"})
	s.engine.AddChild(footer)
	if err := s.engine.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(s.engine.Stop)
	for i := 0; i < rows; i++ {
		s.chat.AddSystemMessage(fmt.Sprintf("TBLROW%02d %s", i, strings.Repeat("x", s.w-16)))
		s.engine.RenderNow()
	}
	return s
}

// popupDesc is the description every popup entry carries. It never appears in
// transcript content, so it identifies popup text unambiguously (an echoed
// "> /skill:run" command line legitimately contains the command name).
const popupDesc = "desc"

// commandCompleter builds the production-shaped completer: a Most Used tier
// (frequency-qualified), base commands and their Modifiers, so the popup
// renders every section header plus the "(N more)" hint like the real menu.
func (s *popupScene) commandCompleter() *CommandCompleter {
	descs := map[string]string{}
	for _, c := range s.cmds {
		descs[c] = popupDesc
	}
	cc := NewCommandCompleter(s.cmds, descs)
	cc.SetMinThreshold(1)
	cc.SetFreqOrder(map[string]int{"/skill:run": 50, "/skill:show": 40, "/skill:run:dream": 30})
	cc.SetArgCompleter(func(cmd, prefix string) []Completion {
		var out []Completion
		for _, p := range []string{"run", "show", "list", "info", "open"} {
			if strings.HasPrefix(p+":", prefix) {
				out = append(out, Completion{Value: p, Description: popupDesc})
			}
			for _, n := range []string{"dream", "telegram", "verbose"} {
				if strings.HasPrefix(p+":"+n+":", prefix) {
					out = append(out, Completion{Value: n, Description: popupDesc})
				}
			}
		}
		return out
	})
	return cc
}

// openPopup types a slash prefix, renders, and fails unless the menu markers
// are actually on screen (so the close assertions cannot pass vacuously).
func (s *popupScene) openPopup(t *testing.T) {
	t.Helper()
	s.ed.HandleInput("/")
	s.ed.HandleInput("s")
	s.ed.HandleInput("k")
	s.engine.RenderNow()
	if got := popupMarkersOnScreen(s.replay(), s.h); len(got) == 0 {
		t.Fatal("popup open: no menu marker visible on screen (test is vacuous)")
	}
}

// replay drains the terminal byte stream through the emulator.
func (s *popupScene) replay() *screenEmulator {
	emu := newScreenEmulator(s.h, s.w)
	for _, frame := range s.term.Writes() {
		emu.Process(frame)
	}
	return emu
}

// requireMenuGone asserts that no popup text survives on screen or in the
// terminal scrollback, and that the transcript rows the menu covered are back.
func (s *popupScene) requireMenuGone(t *testing.T, step, lastRow string) {
	t.Helper()
	text := popupText()
	emu := s.replay()
	if left := popupMarkersOnScreen(emu, s.h); len(left) > 0 {
		t.Fatalf("%s: menu still rendered; markers left on screen: %v\n%s", step, left, popupScreenDump(emu))
	}
	screen := screenText(emu, s.h)
	for _, p := range text {
		if strings.Contains(screen, p) {
			t.Fatalf("%s: popup text %q still visible on screen:\n%s", step, p, popupScreenDump(emu))
		}
	}
	for i, row := range emu.Scrollback() {
		row = ansi.Strip(row)
		for _, p := range text {
			if strings.Contains(row, p) {
				t.Fatalf("%s: stale menu row pushed into terminal scrollback (row %d): %q", step, i, row)
			}
		}
	}
	if lastRow != "" {
		if n := strings.Count(screenText(emu, s.h), lastRow); n != 1 {
			t.Fatalf("%s: %s appears %d times on screen, want exactly 1\n%s", step, lastRow, n, popupScreenDump(emu))
		}
	}
}

// selectCase is one output-height scenario of the selection regression test.
// The zero lastRow means the output is tall enough to scroll that transcript
// marker off the screen legitimately, so its on-screen count is not checked.
type selectCase struct {
	name    string
	output  int
	lastRow string
}

// TestCompletionMenuSelect_LargeOutputClearsMenuEverywhere is the regression
// test for the completion-menu overlay corruption: with the menu floating
// over the chat transcript, selecting an entry executed the command but the
// menu rows ("Most Used", "Modifiers", "(N more)" …) stayed painted — on
// screen and, once the command's output scrolled the transcript, pushed into
// terminal scrollback where no repaint can ever reach them.
//
// Root cause (compositor): the diff baseline prevLines is the COMPOSED canvas,
// so it holds the popup's overlay rows where they floated over the transcript.
// The steady incremental scroll emits newly revealed rows at the region bottom
// BEFORE repainting the window, which physically scrolls the window's top rows
// into scrollback — and when the command output is tall enough for the scroll
// to reach the former overlay rows, scrollRowShifted misclassified them as a
// benign in-place edit (their text exists nowhere in the transcript), so the
// still-painted menu rows were committed to scrollback.
//
// Contract pinned here, in order:
//  1. selecting an entry closes the menu BEFORE the submit callback runs (the
//     command must never observe a live popup);
//  2. the selected command is what got submitted (executed);
//  3. the frame that lands the output leaves no popup text on screen AND none
//     in terminal scrollback, whichever height the output has.
func TestCompletionMenuSelect_LargeOutputClearsMenuEverywhere(t *testing.T) {
	// windowH - popupH is the scroll count at which the scroll-off region
	// first reaches the overlay rows; both sides of that boundary are covered
	// (the small case passed before the fix, the large one did not).
	for _, tc := range []selectCase{
		{name: "small output", output: 2, lastRow: "TBLROW39"},
		{name: "output reaches the menu rows", output: 12, lastRow: "TBLROW39"},
		{name: "output taller than the window", output: 40},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newPopupScene(t, 40).selectScenario(t, tc)
		})
	}
}

// selectScenario opens the menu, picks the second entry with Enter, and asserts
// the three-part contract: the menu closed before the command ran, the selected
// entry is what executed, and the output frame clears the overlay rows on
// screen and in scrollback.
func (s *popupScene) selectScenario(t *testing.T, tc selectCase) {
	t.Helper()
	var (
		submitted       string
		popupLiveAtExec bool
	)
	s.ed.SetOnSubmit(func(text string) {
		submitted = text
		popupLiveAtExec = s.ed.AutoCompActive()
		s.chat.AddSystemMessage("> " + text)
		s.chat.AddSystemMessage(commandOutput(tc.output))
	})
	s.openPopup(t)
	s.ed.HandleInput(KeyDown)
	want := s.ed.compState.Selected().Value
	s.ed.HandleInput(KeyEnter)

	// 1. Closed synchronously, before the command ran.
	if s.ed.AutoCompActive() {
		t.Fatalf("menu still active after Enter selection (phase=%d items=%d)", s.ed.compState.Phase, len(s.ed.compState.Items))
	}
	if popupLiveAtExec {
		t.Fatal("menu was still active while the submit callback (command execution) ran")
	}
	// 2. The selected entry is what executed.
	if submitted != want {
		t.Fatalf("submitted %q, want selected entry %q", submitted, want)
	}
	// 3. The output frame clears the overlay rows everywhere.
	s.engine.RenderNow()
	s.requireMenuGone(t, "after selection", tc.lastRow)
	last := fmt.Sprintf("command output line %02d", tc.output-1)
	if !screenContainsAny(s.term, s.h, s.w, last) {
		t.Fatalf("command output not visible after selection:\n%s", popupScreenDump(s.replay()))
	}
}

// commandOutput builds n numbered output lines, the payload a selecting
// command prints.
func commandOutput(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "command output line %02d\n", i)
	}
	return b.String()
}

// TestCompletionMenuOpen_StreamScrollKeepsScrollbackClean guards the sibling
// scenario: the menu is open while tall chunks scroll the transcript
// underneath (a streaming answer). Here the overlay rows still exist in the
// composed canvas (shifted), so the position-shift guard routes the frame
// through the full scrollback reset — the rows that scroll off must be
// transcript rows, never the menu overlay's, whichever path the frame takes.
func TestCompletionMenuOpen_StreamScrollKeepsScrollbackClean(t *testing.T) {
	s := newPopupScene(t, 40)
	s.openPopup(t)
	// Stream tall blocks while the menu stays open, one frame per chunk: each
	// chunk scrolls far enough that the scroll-off region reaches the menu
	// rows floating at the bottom of the window.
	for i := 0; i < 3; i++ {
		s.chat.AddSystemMessage(strings.Repeat("stream chunk line\n", popupTestH))
		s.engine.RenderNow()
	}
	emu := s.replay()
	for i, row := range emu.Scrollback() {
		row = ansi.Strip(row)
		for _, p := range popupText() {
			if strings.Contains(row, p) {
				t.Fatalf("menu row pushed into terminal scrollback while streaming (row %d): %q", i, row)
			}
		}
	}
	// The menu is still open: it must still be on screen, intact.
	if got := popupMarkersOnScreen(emu, s.h); len(got) == 0 {
		t.Fatal("menu vanished while streaming with the popup open")
	}
}

// TestCompletionMenuSelect_EscapeClosesAndClearsOverlay is the control: Esc
// (dismiss without executing) must clear the same rows. It shares the setup
// with the Enter test so any divergence between the two close paths is a
// regression.
func TestCompletionMenuSelect_EscapeClosesAndClearsOverlay(t *testing.T) {
	s := newPopupScene(t, 40)
	s.ed.SetOnSubmit(func(string) { t.Fatal("Escape must not submit") })
	s.openPopup(t)
	s.ed.HandleInput(KeyEscape)
	if s.ed.AutoCompActive() {
		t.Fatal("menu still active after Escape")
	}
	s.engine.RenderNow()
	s.requireMenuGone(t, "after Escape", "TBLROW39")
}

// popupText returns every popup-only substring: the section headers, the
// "(N more)" hint and the entries' description.
func popupText() []string {
	return append([]string{popupDesc}, popupMenuMarkers...)
}

// popupMarkersOnScreen returns the popup text visible on any screen row of the
// emulator.
func popupMarkersOnScreen(emu *screenEmulator, h int) []string {
	var found []string
	for r := 0; r < h; r++ {
		row := ansi.Strip(emu.Visible(r))
		for _, m := range popupText() {
			if strings.Contains(row, m) {
				found = append(found, fmt.Sprintf("%s@row%d", m, r))
			}
		}
	}
	return found
}

// screenText joins the visible screen rows (ANSI stripped) for substring counts.
func screenText(emu *screenEmulator, h int) string {
	var b strings.Builder
	for r := 0; r < h; r++ {
		b.WriteString(ansi.Strip(emu.Visible(r)))
		b.WriteByte('\n')
	}
	return b.String()
}

// popupScreenDump renders the emulator's screen for failure output.
func popupScreenDump(emu *screenEmulator) string {
	var b strings.Builder
	for row := 0; row < emu.h; row++ {
		fmt.Fprintf(&b, "%2d | %s\n", row, strings.TrimRight(ansi.Strip(emu.Visible(row)), " "))
	}
	return b.String()
}
