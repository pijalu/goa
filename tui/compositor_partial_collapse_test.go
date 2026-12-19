// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"
	"time"
)

// emitShrunkTranscript streams `total` transcript rows one frame at a time so
// the scrollback watermark advances deep into the canvas, then returns a canvas
// that shrank to the first `keep` rows. dipScene gives the transcript `h-chromeH`
// rows of screen (the transcript window).
func emitShrunkTranscript(t *testing.T, comp *Compositor, term *fakeTerminal, w, h, chromeH, total, keep int) []string {
	t.Helper()
	rows := make([]string, total)
	for i := range rows {
		rows[i] = "row-" + itoaStr(i)
	}
	for n := 1; n <= total; n++ {
		comp.Render(dipScene(w, h, chromeH, rows[:n]))
	}
	if wm := comp.ScrollWatermark(); wm < total-h {
		t.Fatalf("precondition: expected a deep watermark, got %d", wm)
	}
	return rows[:keep]
}

// TestCompositor_PartialShrinkKeepsWindowFull is the regression for the
// reported "sometimes a screen will blank (and a resize brings the content
// back)".
//
// The reported frame: a canvas that shrank by LESS than the transcript window
// (a tool widget collapsing, a thinking block finalizing shorter, a message
// edited down) dips the natural bottom anchor below the scrollback watermark.
// windowTop clamps the viewport top UP to the watermark, so the transcript
// phase exposes only the surviving rows ABOVE the watermark and the remaining
// window rows become blank filler — content at the top of the screen, a blank
// block below it, and the pinned chrome at the bottom.
//
// Only the TOTAL collapse (window holds no transcript row at all) was
// recovered (TestCompositor_ShrinkBelowWatermark_Blackout). A partial collapse
// had no recovery: the watermark never moves backward, so the blank block
// stayed until a resize re-anchored the window. Once the collapsed canvas
// settles the window must be re-anchored and the transcript region FULL.
func TestCompositor_PartialShrinkKeepsWindowFull(t *testing.T) {
	const w, h, chromeH = 40, 10, 2 // transcript window = 8 rows
	term := &fakeTerminal{w: w, h: h}
	comp := NewCompositor(term)

	// Shrink by 3 rows: 0 < 3 < 8 (the window height) — the partial regime.
	shrunk := emitShrunkTranscript(t, comp, term, w, h, chromeH, 120, 117)
	comp.Render(dipScene(w, h, chromeH, shrunk))
	comp.Render(dipScene(w, h, chromeH, shrunk)) // settled collapse

	emu := NewTermEmulator(h, w)
	for _, wr := range term.Writes() {
		emu.Process(wr)
	}
	var screen []string
	for r := 0; r < h; r++ {
		screen = append(screen, strings.TrimSpace(emu.Visible(r)))
	}
	dump := "\n--- screen ---\n" + strings.Join(screen, "\n") +
		"\n--- scrollback ---\n" + strings.Join(emu.Scrollback(), "\n")
	joined := strings.Join(screen, "\n")

	// The transcript region must be full: a clamped watermark leaving blank
	// filler rows below the content is the reported blank screen.
	for r := 0; r < h-chromeH; r++ {
		if screen[r] == "" {
			t.Errorf("blank filler at transcript row %d — the watermark clamp shortened the window (the reported blank screen)%s", r, dump)
		}
	}
	// Bottom-anchored: the surviving tail fills the window.
	for i := len(shrunk) - (h - chromeH); i < len(shrunk); i++ {
		if !strings.Contains(joined, shrunk[i]) {
			t.Errorf("surviving tail row %q is not on screen%s", shrunk[i], dump)
		}
	}
	// No row lost and no row duplicated in the terminal scrollback.
	scrollback := emu.Scrollback()
	for _, want := range shrunk {
		inSB := countExactRows(scrollback, want)
		onScreen := countExactRows(screen, want)
		if inSB+onScreen == 0 {
			t.Errorf("transcript row %q LOST after the partial shrink%s", want, dump)
		}
		if inSB > 1 {
			t.Errorf("transcript row %q DUPLICATED in scrollback (%d times)%s", want, inSB, dump)
		}
		if onScreen > 1 {
			t.Errorf("transcript row %q duplicated on screen (%d times)%s", want, onScreen, dump)
		}
	}
}

// TestCompositor_PartialShrinkTransientNoResetStorm pins the other half: a
// single collapsed frame must be painted as before (clearing the rows it
// deleted) and must NOT wipe the scrollback — otherwise every streaming shrink
// (a tool widget finalizing, a table reflowing shorter) re-emits the entire
// transcript.
func TestCompositor_PartialShrinkTransientNoResetStorm(t *testing.T) {
	const w, h, chromeH = 40, 10, 2
	term := &fakeTerminal{w: w, h: h}
	comp := NewCompositor(term)

	rows := make([]string, 120)
	for i := range rows {
		rows[i] = "row-" + itoaStr(i)
	}
	for n := 1; n <= 120; n++ {
		comp.Render(dipScene(w, h, chromeH, rows[:n]))
	}
	wipes0 := countWipes(term)

	// ONE collapsed frame (a transient shrink), then the canvas regrows.
	comp.Render(dipScene(w, h, chromeH, rows[:117]))
	if got := countWipes(term) - wipes0; got != 0 {
		t.Errorf("transient partial shrink wiped scrollback %d times — the recovery fired on an unsettled collapse", got)
	}
	comp.Render(dipScene(w, h, chromeH, rows[:120]))

	// After the regrow the screen must be full again (regrown rows fill the
	// window), with at most the single deferred resync wipe.
	emu := NewTermEmulator(h, w)
	for _, wr := range term.Writes() {
		emu.Process(wr)
	}
	var screen []string
	for r := 0; r < h; r++ {
		screen = append(screen, strings.TrimSpace(emu.Visible(r)))
	}
	dump := "\n--- screen ---\n" + strings.Join(screen, "\n")
	for r := 0; r < h-chromeH; r++ {
		if screen[r] == "" {
			t.Errorf("blank filler at transcript row %d after the transient shrink regrew%s", r, dump)
		}
	}
	if !strings.Contains(strings.Join(screen, "\n"), "row-119") {
		t.Errorf("regrown tail missing from screen%s", dump)
	}
	if wipes := countWipes(term); wipes > 1 {
		t.Errorf("transient partial shrink caused %d scrollback wipes (reset storm)", wipes)
	}
}

// TestCompositor_PartialShrinkRequestsFollowUpFrame pins that a deferred
// collapse asks for the follow-up frame that settles it. The TUI renders only
// when the transcript mutates, so an app that goes idle right after the shrink
// (the reported state: the goal finished, the blank stayed until a resize)
// would never see the second frame the recovery needs without an explicit
// request.
func TestCompositor_PartialShrinkRequestsFollowUpFrame(t *testing.T) {
	const w, h, chromeH = 40, 10, 2
	term := &fakeTerminal{w: w, h: h}
	comp := NewCompositor(term)
	shrunk := emitShrunkTranscript(t, comp, term, w, h, chromeH, 120, 117)

	comp.Render(dipScene(w, h, chromeH, shrunk)) // first collapsed frame
	if !comp.RecoveryPending() {
		t.Fatalf("deferred partial collapse did not request a follow-up frame")
	}
	comp.Render(dipScene(w, h, chromeH, shrunk)) // follow-up: settled → recovered
	if comp.RecoveryPending() {
		t.Errorf("recovered frame still requests follow-up frames (render loop would spin)")
	}
}

// TestTUI_CollapsedWindowRecoversWithoutResize is the end-to-end form of the
// report: a session has scrolled deep, then the canvas shrinks (here the last 3
// single-row entries are retracted — a retraction/shrink smaller than the
// 10-row window). The app goes idle immediately after: nothing mutates, so the
// render loop (which renders on mutation) produces no further frame. Without
// the follow-up request the collapsed window stays blank below the content
// until the user resizes; with it the blank clears on its own.
func TestTUI_CollapsedWindowRecoversWithoutResize(t *testing.T) {
	const w, h = 40, 10
	term := &fakeTerminal{w: w, h: h}
	eng := NewTUI(term)
	cv := NewChatViewport()
	eng.AddChild(cv)
	if err := eng.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	eng.RunLoops()
	defer eng.Stop()

	// Phase 1: 40 single-row entries, scrolled deep (watermark well above 0).
	eng.ApplySync(func() {
		for i := 0; i < 40; i++ {
			cv.AddInfoMessage("row-" + itoaStr(i))
		}
	})
	if screen := waitScreen(t, term, w, h, func(s []string) bool {
		return strings.Contains(strings.Join(s, "\n"), "row-39")
	}); screen[h-1] == "" {
		t.Fatalf("precondition: window not full before the shrink\n%s", strings.Join(screen, "\n"))
	}

	// Phase 2: the last 3 entries are retracted and the app goes idle. The
	// retraction's own render request produces ONE frame — the collapsed one —
	// and then nothing mutates again, so no further frame exists on its own.
	eng.ApplySync(func() {
		for i := 0; i < 3; i++ {
			cv.RemoveLast([]ConsoleItemType{ConsoleInfoMessage})
		}
	})

	// No resize and no extra render request: poll the terminal for the
	// recovered full window (the deferred collapse must ask for its own
	// follow-up frame). First wait for the collapsed frame itself to land —
	// otherwise the poll reads the pre-shrink screen still on the terminal.
	shrunkScreen := waitScreen(t, term, w, h, func(s []string) bool {
		return !strings.Contains(strings.Join(s, "\n"), "row-39")
	})
	if !eng.compositor.RecoveryPending() {
		t.Fatalf("precondition: no deferred collapse was armed\n%s", strings.Join(shrunkScreen, "\n"))
	}
	deadline := time.Now().Add(2 * time.Second)
	var screen []string
	for {
		screen = readScreen(term, w, h)
		if screen[h-1] != "" || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	dump := "\n--- screen ---\n" + strings.Join(screen, "\n")
	if screen[h-1] == "" {
		t.Fatalf("blank filler at the bottom of the transcript window after the shrink (no resize happened)%s", dump)
	}
	if !strings.Contains(strings.Join(screen, "\n"), "row-36") {
		t.Errorf("surviving tail row-36 is not visible after the collapse%s", dump)
	}
}

// dipSceneTicking is dipScene with a distinct chrome band per tick: the pinned
// status/footer rows animate (spinner, elapsed time) while the transcript does
// not move.
func dipSceneTicking(w, h, chromeH int, tr []string, tick int) *Scene {
	s := dipScene(w, h, chromeH, tr)
	for i := 0; i < chromeH; i++ {
		s.Layers[0].Content[len(tr)+i] = "CHROME-" + itoaStr(tick) + "-" + itoaStr(i)
	}
	return s
}

// TestCompositor_PartialShrinkRecoversWithTickingChrome pins that an animating
// chrome band (the status line's spinner and elapsed time) cannot keep the
// collapsed window from ever settling: on a real terminal the footer ticks
// while the transcript sits still, so a whole-canvas settle comparison would
// stay unsettled forever and the blank rows below the content would survive
// until a resize.
func TestCompositor_PartialShrinkRecoversWithTickingChrome(t *testing.T) {
	const w, h, chromeH = 40, 10, 2
	term := &fakeTerminal{w: w, h: h}
	comp := NewCompositor(term)

	rows := make([]string, 120)
	for i := range rows {
		rows[i] = "row-" + itoaStr(i)
	}
	for n := 1; n <= 120; n++ {
		comp.Render(dipScene(w, h, chromeH, rows[:n]))
	}

	shrunk := rows[:117]
	for tick := 0; tick < 3; tick++ {
		comp.Render(dipSceneTicking(w, h, chromeH, shrunk, tick))
	}
	if comp.RecoveryPending() {
		t.Errorf("ticking chrome kept the collapse from settling — recovery still pending")
	}
	screen := readScreen(term, w, h)
	dump := "\n--- screen ---\n" + strings.Join(screen, "\n")
	for r := 0; r < h-chromeH; r++ {
		if screen[r] == "" {
			t.Errorf("blank filler at transcript row %d with ticking chrome%s", r, dump)
		}
	}
	if !strings.Contains(strings.Join(screen, "\n"), "row-116") {
		t.Errorf("surviving tail row-116 is not visible%s", dump)
	}
}

// readScreen replays every terminal write and returns the visible rows.
func readScreen(term *fakeTerminal, w, h int) []string {
	emu := NewTermEmulator(h, w)
	for _, wr := range term.Writes() {
		emu.Process(wr)
	}
	screen := make([]string, h)
	for r := 0; r < h; r++ {
		screen[r] = strings.TrimSpace(emu.Visible(r))
	}
	return screen
}

// waitScreen polls the emulated screen until cond holds or the deadline passes.
func waitScreen(t *testing.T, term *fakeTerminal, w, h int, cond func([]string) bool) []string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		screen := readScreen(term, w, h)
		if cond(screen) || time.Now().After(deadline) {
			return screen
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// countWipes counts scrollback wipes (\x1b[3J) in everything the terminal got.
func countWipes(term *fakeTerminal) int {
	n := 0
	for _, wr := range term.Writes() {
		n += strings.Count(wr, "\x1b[3J")
	}
	return n
}
