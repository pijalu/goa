// SPDX-License-Identifier: GPL-3.0-or-later

package tui

import "testing"

func testEditorSetTitleChangeMarksDirty(t *testing.T) {
	ui := NewTUI(&fakeTerminal{w: 80, h: 24})
	ed := NewEditor()
	ed.SetTUI(ui)

	ui.renderDirty.Store(false)
	ed.SetTitle("steer all")
	if !ui.renderDirty.Load() {
		t.Error("SetTitle with a changed title must request a render")
	}
	if got := ed.Title(); got != "steer all" {
		t.Errorf("Title() = %q, want %q", got, "steer all")
	}
}

func testEditorSetTitleUnchangedSkipsDirty(t *testing.T) {
	ui := NewTUI(&fakeTerminal{w: 80, h: 24})
	ed := NewEditor()
	ed.SetTUI(ui)

	ed.SetTitle("steer all")
	ui.renderDirty.Store(false)

	ed.SetTitle("steer all")
	if ui.renderDirty.Load() {
		t.Error("SetTitle with identical title must not request a render")
	}
	ed.SetTitle("  steer all:  ")
	if ui.renderDirty.Load() {
		t.Error("SetTitle normalizing to the current title must not request a render")
	}
	if got := ed.Title(); got != "steer all" {
		t.Errorf("Title() after equal-normalized SetTitle = %q, want %q", got, "steer all")
	}
}

func testEditorSetTitleClearAndNilTUI(t *testing.T) {
	ui := NewTUI(&fakeTerminal{w: 80, h: 24})
	ed := NewEditor()
	ed.SetTUI(ui)
	ed.SetTitle("steer all")
	ui.renderDirty.Store(false)

	ed.SetTitle("")
	if !ui.renderDirty.Load() {
		t.Error("clearing a non-empty title must request a render")
	}
	if got := ed.Title(); got != "" {
		t.Errorf("Title() after clear = %q, want empty", got)
	}

	// No TUI attached: SetTitle still updates state without panicking.
	plain := NewEditor()
	plain.SetTitle("plain title")
	plain.SetTitle("plain title")
	if got := plain.Title(); got != "plain title" {
		t.Errorf("nil-TUI editor Title() = %q, want %q", got, "plain title")
	}
}

func TestEditor_SetTitle_EqualityShortCircuit(t *testing.T) {
	t.Run("changed title requests render", testEditorSetTitleChangeMarksDirty)
	t.Run("unchanged normalized title skips render", testEditorSetTitleUnchangedSkipsDirty)
	t.Run("clear requests render and nil TUI safe", testEditorSetTitleClearAndNilTUI)
}
