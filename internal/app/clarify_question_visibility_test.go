// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/tui"
)

// TestClarify_OptionsKeepQuestionVisible reproduces the option-selector
// occlusion: the bottom-aligned overlay used to cover the card body, leaving
// the title and answers visible while hiding the actual question.
func TestClarify_OptionsKeepQuestionVisible(t *testing.T) {
	app, term, engine, _ := newClarifyTestApp(t)
	question := "Which connector naming and label inheritance rule should the flow editor enforce?"
	card := tui.NewClarifyCard("Clarifications needed", "", question, []string{
		"Auto-assign a stable id when an anonymous connector is added to a flow; always inherit the connector label.",
		"Require the user to name the connector before adding it; always inherit the connector label.",
		"Auto-assign stable ids; retain an optional step-specific label override.",
		"Require named connectors; retain an optional step-specific label override.",
	})
	card.SetProgress(2, 6)

	done := make(chan struct{})
	go func() {
		_, _ = app.clarify(card)
		close(done)
	}()
	t.Cleanup(func() {
		term.sendKey("\x1b")
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("clarify did not cancel during cleanup")
		}
	})

	waitForVisibleText(t, engine, "Type your own answer")
	engine.RenderNow()
	frame := engine.AgentFrame()
	film := tui.NewFilmstrip()
	film.Capture("question with active options", frame, "")
	t.Logf("clarify filmstrip:\n%s", film.Render())
	visible := strings.Join(frame.Visible, "\n")
	compact := strings.Join(strings.Fields(visible), " ")
	if !strings.Contains(compact, question) {
		t.Fatalf("active option selector hides the question %q\nvisible:\n%s\nfilmstrip:\n%s",
			question, visible, film.Render())
	}
}
