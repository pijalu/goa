// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"testing"

	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/internal/review"
	"github.com/pijalu/goa/tui"
)

// openReviewPager drives the production chat-event path that shows the
// review pager overlay.
func openReviewPager(sc *uiScenario, pager *tui.ReviewPager) {
	sc.engine.ApplySync(func() {
		sc.app.handleChatOverlayEvent(event.ChatEvent{ShowReviewPager: &event.ShowReviewPager{Pager: pager}})
	})
	sc.engine.RenderNow()
}

// Regression: a multiline review comment grows the editor's reserved height;
// when the comment request ends (cancel via Esc), clearMainInputRequestOnLoop
// restored the pre-prompt draft with SetText alone — which deliberately keeps
// the reserved height — so the editor box stayed as tall as the multiline
// comment had been. The stale chrome band kept the review overlay clamped
// above rows the input no longer occupied: the review pane never covered the
// place hidden by the multiline input again.
func TestReviewCommentMultiline_CancelRestoresEditorHeight(t *testing.T) {
	sc := newUIScenario(t, 100, 24)
	// Production input wiring (mirrors attachInputHandlers + buildTUI):
	// submit → handlePendingMainInput, Esc → handleEscape, Ctrl+C cancel, and
	// subs.inputEditor (tui.go) so main-input prompts own the editor.
	sc.app.attachInputHandlers(sc.editor, sc.engine)
	sc.editor.SetOnSubmit(sc.app.makeSubmitHandler(sc.engine, sc.chat))
	sc.engine.OnCancelInputRequest = func() bool { return sc.app.cancelPendingMainInput() }
	sc.app.subs.inputEditor = sc.editor

	diff := `diff --git a/main.go b/main.go
--- a/main.go
+++ b/main.go
@@ -1,2 +1,2 @@
 package main
-func old() {}
+func new() {}
`
	sess := &review.Session{ID: "abc12345", BaseRef: "HEAD^1"}
	pager := tui.NewReviewPager(sess, diff)

	openReviewPager(sc, pager)

	// Open a comment request ('c') and grow the editor with a multiline
	// comment.
	sc.engine.SendKey("c")
	if sc.app.pendingInput == nil {
		t.Fatal("expected a pending main-input request after pressing 'c'")
	}
	for i, line := range []string{"alpha", "beta", "gamma", "delta", "epsilon"} {
		if i > 0 {
			sc.engine.SendKey("alt+enter")
		}
		sc.engine.SendKey(line)
	}
	frame := sc.engine.AgentFrame()
	if node := frame.FindNode("Editor"); node == nil || node.Rect.H <= 3 {
		t.Fatalf("multiline comment should grow the editor (got H=%d)", nodeH(sc.engine))
	}

	// Cancel (Esc): the prompt teardown must reset the reserved height so the
	// rows hidden by the multiline input are covered again.
	sc.engine.SendKey(tui.KeyEscape)
	if sc.app.pendingInput != nil {
		t.Fatal("expected the pending input request to be cancelled")
	}
	if h := nodeH(sc.engine); h != 3 {
		t.Errorf("after cancel editor box = %d rows, want 3 (the multiline reservation must not outlive the prompt)", h)
	}
}

// TestReviewCommentMultiline_SubmitRestoresEditorHeight is the submit twin:
// Enter delivers the comment and restores the (empty) pre-prompt draft; the
// editor must collapse back to its single-line height.
func TestReviewCommentMultiline_SubmitRestoresEditorHeight(t *testing.T) {
	sc := newUIScenario(t, 100, 24)
	sc.app.attachInputHandlers(sc.editor, sc.engine)
	sc.editor.SetOnSubmit(sc.app.makeSubmitHandler(sc.engine, sc.chat))
	sc.engine.OnCancelInputRequest = func() bool { return sc.app.cancelPendingMainInput() }
	sc.app.subs.inputEditor = sc.editor

	diff := `diff --git a/main.go b/main.go
--- a/main.go
+++ b/main.go
@@ -1,2 +1,2 @@
 package main
-func old() {}
+func new() {}
`
	sess := &review.Session{ID: "abc12345", BaseRef: "HEAD^1"}
	pager := tui.NewReviewPager(sess, diff)

	openReviewPager(sc, pager)

	sc.engine.SendKey("c")
	sc.engine.SendKey("alpha")
	sc.engine.SendKey("alt+enter")
	sc.engine.SendKey("beta")
	sc.engine.SendKey(tui.KeyEnter)

	if len(sess.Comments) != 1 || sess.Comments[0].Content != "alpha\nbeta" {
		t.Fatalf("comment not saved: %+v", sess.Comments)
	}
	if sc.app.pendingInput != nil {
		t.Fatal("expected the pending input request to be consumed")
	}
	if h := nodeH(sc.engine); h != 3 {
		t.Errorf("after submit editor box = %d rows, want 3 (the multiline reservation must not outlive the prompt)", h)
	}
}

func nodeH(engine *tui.TUI) int {
	frame := engine.AgentFrame()
	node := frame.FindNode("Editor")
	if node == nil {
		return -1
	}
	return node.Rect.H
}
