// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/review"
)

// Regression: a multiline comment typed for a review pager grows the editor's
// reserved height (stableMaxLines hysteresis). When the comment request ends —
// submit or cancel — the host restores the pre-prompt draft with Editor.SetText,
// which did NOT reset that reservation: the editor box stayed as tall as the
// multiline text had been, the bottom-chrome band kept the grown height, and the
// review overlay stayed clamped above it — the rows the multiline input had
// hidden were never covered by the review pane again.

// testFillPane is a minimal HeightAllocated transcript stand-in: it renders
// recognizable lines so tests can tell transcript rows from chrome rows.
type testFillPane struct{ allocated int }

func (f *testFillPane) Render(width int) []string {
	out := make([]string, f.allocated)
	for i := range out {
		out[i] = fmt.Sprintf("chat line %d", i)
	}
	return out
}
func (f *testFillPane) HandleInput(string) {}
func (f *testFillPane) Invalidate()        {}
func (f *testFillPane) SetAllocatedHeight(h int) {
	f.allocated = h
	if f.allocated < 1 {
		f.allocated = 0
	}
}

// testStatusStub renders the 2 status-bar rows so the chrome band matches the
// production geometry (editor + status bar = the 5 rows reviewOverlayGeometryFor
// reserves).
type testStatusStub struct{}

func (testStatusStub) Render(width int) []string {
	return []string{"status row 1", "status row 2"}
}
func (testStatusStub) HandleInput(string) {}
func (testStatusStub) Invalidate()        {}

// setupReviewPagerOverlay builds the production-shaped tree (transcript fill,
// editor, status bar), shows the review pager overlay with the app geometry,
// and wires OnCommentRequest like makeCommentRequestHandler +
// requestMainInputOnLoop. It returns the editor and the submit sink.
func setupReviewPagerOverlay(t *testing.T, engine *TUI, pager *ReviewPager) (*Editor, *[]string) {
	t.Helper()

	ed := NewEditor()
	ed.SetTUI(engine)
	ed.SetFocused(true)
	engine.AddChild(&testFillPane{})
	engine.AddChild(ed)
	engine.AddChild(testStatusStub{})
	engine.SetFocus(ed)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	var handle *OverlayHandle
	submitted := &[]string{}
	pager.OnCommentRequest = func(title, current string, onSubmit func(string)) {
		handle.SetCaptureInput(false)
		engine.ApplySync(func() { // flush the async capture change
		})
		ed.SetText(current)
		ed.SetTitle(title)
		ed.SetPromptInputMode(true)
		// Mirrors the host submit path: clearMainInputRequestOnLoop restores
		// draft/title/focus, then the comment request delivers the text and
		// re-captures the overlay input.
		ed.SetOnSubmit(func(text string) {
			engine.ApplySync(func() {
				ed.SetPromptInputMode(false)
				// Mirrors clearMainInputRequestOnLoop: Clear resets the
				// reserved height before the draft restore.
				ed.Clear()
				ed.SetText("") // prevDraft
				ed.SetTitle("")
				engine.SetFocus(ed)
				*submitted = append(*submitted, text)
				onSubmit(text)
				engine.RequestRender()
				handle.SetCaptureInput(true)
				engine.RequestRender()
			})
		})
		engine.SetFocus(ed)
		engine.RequestRender()
	}

	// Mirrors reviewOverlayGeometryFor: overlay covers everything above the
	// reserved bottom rows (editor 3 + status bar 2 in production).
	const geoHeight = 24 - 5
	handle = engine.ShowOverlay(pager, OverlayOptions{
		Height:       geoHeight,
		BottomOffset: 5,
		CaptureInput: true,
	})
	return ed, submitted
}

// editorTopBorderRow returns the index of the screen row holding the editor's
// top border (a ruled ─── line, titled or plain), or -1 when absent.
func editorTopBorderRow(visible []string) int {
	for i, line := range visible {
		if s := strings.TrimLeft(ansi.Strip(line), " "); strings.HasPrefix(s, "───") {
			return i
		}
	}
	return -1
}

func typeMultilineComment(engine *TUI, lines []string) {
	for i, line := range lines {
		if i > 0 {
			engine.SendKey("alt+enter")
		}
		engine.SendKey(line)
	}
}

const pagerRegressionDiff = `diff --git a/main.go b/main.go
--- a/main.go
+++ b/main.go
@@ -1,2 +1,2 @@
 package main
-func old() {}
+func new() {}
`

// TestEditor_ClearThenSetTextRestoresHeight documents the host restore idiom:
// a prompt teardown pairs Clear() (which resets the reserved height) with
// SetText (which re-grows it only when the restored draft itself is multiline).
// SetText alone deliberately keeps the reserved height (history-browsing
// stability, TestEditor_SetTextKeepsStability).
func TestEditor_ClearThenSetTextRestoresHeight(t *testing.T) {
	ed := NewEditor()

	ed.SetText("one\ntwo\nthree\nfour\nfive")
	if lines := ed.Render(80); len(lines) != 7 { // 5 content + 2 borders
		t.Fatalf("multiline render = %d lines, want 7", len(lines))
	}

	// Restore a short draft over the grown prompt: height must follow content.
	ed.Clear()
	ed.SetText("")
	if lines := ed.Render(80); len(lines) != 3 {
		t.Errorf("after Clear+SetText(\"\") render = %d lines, want 3; lines=%q", len(lines), lines)
	}

	// Restore a multiline draft over the grown prompt: height must follow it.
	ed.Clear()
	ed.SetText("one\ntwo\nthree")
	if lines := ed.Render(80); len(lines) != 5 {
		t.Errorf("after Clear+SetText(3 lines) render = %d lines, want 5; lines=%q", len(lines), lines)
	}
}

// TestReviewPagerOverlay_MultilineCommentCancelRestoresPagerRegion drives the
// app-level comment flow at the TUI layer: open the review overlay, route a
// comment request through the main editor, grow it with a multiline comment,
// then cancel (Esc path — the host restores the pre-prompt draft with SetText).
// The rows the multiline editor occupied must return to the review pane / chat,
// not linger as an oversized empty editor box.
func TestReviewPagerOverlay_MultilineCommentCancelRestoresPagerRegion(t *testing.T) {
	term := &fakeTerminal{w: 80, h: 24}
	engine := NewTUI(term)
	defer engine.Stop()

	sess := &review.Session{ID: "abc12345", BaseRef: "HEAD^1"}
	pager := NewReviewPager(sess, pagerRegressionDiff)
	ed, _ := setupReviewPagerOverlay(t, engine, pager)

	engine.SendKey("c")

	// Type a multiline comment: the editor grows and the chrome band pushes
	// the overlay up.
	typeMultilineComment(engine, []string{"alpha", "beta", "gamma", "delta", "epsilon"})
	if row := editorTopBorderRow(engine.AgentFrame().Visible); row != 15 { // 24 - (7 editor rows + 2 status)
		t.Fatalf("during multiline entry editor top border at row %d, want 15 (editor must own 7 rows)", row)
	}

	// Cancel: mirrors cancelPendingMainInput → clearMainInputRequestOnLoop
	// (Clear + SetText of the pre-prompt draft) plus the reviewReleaseInput
	// restore (help title + re-capture input).
	engine.ApplySync(func() {
		ed.SetPromptInputMode(false)
		ed.Clear()
		ed.SetText("") // prevDraft
		ed.SetTitle("")
		engine.SetFocus(ed)
		engine.RequestRender()
	})

	frame := engine.AgentFrame()
	if row := editorTopBorderRow(frame.Visible); row != 19 { // 24 - (3 editor rows + 2 status)
		t.Errorf("after cancel editor top border at row %d, want 19 — the rows the multiline input hid must be covered again, not left as an oversized empty editor box", row)
	}
	if got := strings.Join(frame.Visible[15:19], "|"); strings.Contains(got, "┨") {
		t.Errorf("rows 15..18 still show editor chrome after cancel: %q", got)
	}
}

// TestReviewPagerOverlay_MultilineCommentSubmitRestoresPagerRegion is the
// submit twin of the cancel test.
func TestReviewPagerOverlay_MultilineCommentSubmitRestoresPagerRegion(t *testing.T) {
	term := &fakeTerminal{w: 80, h: 24}
	engine := NewTUI(term)
	defer engine.Stop()

	sess := &review.Session{ID: "abc12345", BaseRef: "HEAD^1"}
	pager := NewReviewPager(sess, pagerRegressionDiff)
	_, submitted := setupReviewPagerOverlay(t, engine, pager)

	engine.SendKey("c")
	typeMultilineComment(engine, []string{"alpha", "beta"})
	engine.SendKey(KeyEnter)

	if got := strings.Join(*submitted, "|"); got != "alpha\nbeta" {
		t.Fatalf("comment submitted = %q, want %q", got, "alpha\nbeta")
	}
	if len(sess.Comments) != 1 || sess.Comments[0].Content != "alpha\nbeta" {
		t.Errorf("comment not saved: %+v", sess.Comments)
	}

	frame := engine.AgentFrame()
	if row := editorTopBorderRow(frame.Visible); row != 19 {
		t.Errorf("after submit editor top border at row %d, want 19 — the rows the multiline input hid must be covered again", row)
	}
}
