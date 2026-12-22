// SPDX-License-Identifier: GPL-3.0-or-later

package tui

import "testing"

type escapeTestCompleter struct{}

func (escapeTestCompleter) Complete(prefix string) []Completion {
	if prefix == "/" {
		return []Completion{
			{Value: "/orchestrate", Display: "/orchestrate"},
			{Value: "/other", Display: "/other"},
		}
	}
	return nil
}

// TestEditorEscapeWithCompletionPopupTriggersOnEscape is the regression for
// ESC being swallowed by the autocomplete popup while models are running.
func TestEditorEscapeWithCompletionPopupTriggersOnEscape(t *testing.T) {
	ed := NewEditor()
	ed.SetFocused(true)
	ed.SetCompleter(escapeTestCompleter{})
	escCalls := 0
	submitted := false
	ed.OnEscape = func() { escCalls++ }
	ed.SetOnSubmit(func(string) { submitted = true })

	ed.HandleInput("/")
	if !ed.AutoCompActive() {
		t.Fatal("setup: expected completion popup active after typing /")
	}
	ed.HandleInput(KeyEscape)
	if ed.AutoCompActive() {
		t.Error("completion popup should close on Escape")
	}
	if escCalls != 1 {
		t.Fatalf("OnEscape calls with popup open = %d, want 1 (popup swallowed ESC)", escCalls)
	}
	if submitted {
		t.Error("Escape must not submit editor content")
	}
	if ed.Text() != "/" {
		t.Errorf("Escape must preserve editor draft, got %q", ed.Text())
	}
}

// TestEditorEscapeInSearchModeDoesNotTriggerOnEscape pins search-mode escape:
// it exits history search only and does not interrupt a running model.
func TestEditorEscapeInSearchModeDoesNotTriggerOnEscape(t *testing.T) {
	ed := NewEditor()
	ed.SetFocused(true)
	ed.SetHistory([]string{"alpha", "beta"})
	escCalls := 0
	ed.OnEscape = func() { escCalls++ }

	ed.HandleInput("ctrl+r")
	ed.HandleInput(KeyEscape)
	if ed.Title() != "" {
		t.Errorf("expected history search exited, title = %q", ed.Title())
	}
	if escCalls != 0 {
		t.Errorf("history search Escape should not call OnEscape, got %d calls", escCalls)
	}
}
