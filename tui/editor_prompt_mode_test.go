// SPDX-License-Identifier: GPL-3.0-or-later

package tui

import "testing"

func TestEditorPromptModeSubmitsEmptyOnceAndResets(t *testing.T) {
	ed := NewEditor()
	ed.SetFocused(true)
	var got []string
	ed.SetOnSubmit(func(text string) { got = append(got, text) })

	ed.SetPromptInputMode(true)
	ed.HandleInput(KeyEnter)
	if len(got) != 1 || got[0] != "" {
		t.Fatalf("prompt-mode empty Enter submissions = %q, want exactly one empty string", got)
	}
	for _, h := range ed.GetHistory() {
		if h == "" {
			t.Fatalf("empty prompt submission recorded in editor history: %q", ed.GetHistory())
		}
	}

	// Prompt mode consumed on submit: a second empty Enter on the normal chat
	// input must not submit another empty string.
	ed.HandleInput(KeyEnter)
	if len(got) != 1 {
		t.Fatalf("second normal empty Enter submitted again: got %q, want one submission total", got)
	}

	// Explicit disable without submit also suppresses empty submits.
	ed.SetPromptInputMode(true)
	ed.SetPromptInputMode(false)
	ed.HandleInput(KeyEnter)
	if len(got) != 1 {
		t.Fatalf("disabled prompt mode still submitted on empty Enter: got %q", got)
	}

	// Non-empty prompt submit passes the value once and resets prompt mode.
	ed.SetPromptInputMode(true)
	ed.SetText("qwen-local")
	ed.HandleInput(KeyEnter)
	if len(got) != 2 || got[1] != "qwen-local" {
		t.Fatalf("non-empty prompt submit = %q, want [\"\" \"qwen-local\"]", got)
	}
	ed.HandleInput(KeyEnter)
	if len(got) != 2 {
		t.Fatalf("prompt mode not reset after non-empty submit: got %q", got)
	}
}
