// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import "testing"

// navChild is a component that opts into TaskListNav. It records the calls the
// key layer makes and can refuse them (nothing to navigate), which is what the
// fall-through contract depends on.
type navChild struct {
	hidden  bool // simulates an empty task list
	next    int
	prev    int
	toggles int
	bare    []string // keys that reached Render-through HandleInput instead
}

func (c *navChild) Render(int) []string { return nil }
func (c *navChild) Invalidate()         {}
func (c *navChild) HandleInput(key string) {
	c.bare = append(c.bare, key)
}

func (c *navChild) SelectNext() bool {
	if c.hidden {
		return false
	}
	c.next++
	return true
}

func (c *navChild) SelectPrevious() bool {
	if c.hidden {
		return false
	}
	c.prev++
	return true
}

func (c *navChild) ToggleCollapsed() bool {
	if c.hidden {
		return false
	}
	c.toggles++
	return true
}

// TestTaskListNavKeysReachTheOwningChild pins the routing contract the
// background panel depends on: Shift+arrows drive the list without focus, and
// the panel never has to be the focused component.
func TestTaskListNavKeysReachTheOwningChild(t *testing.T) {
	engine := NewTUI(&fakeTerminal{w: 80, h: 24})
	nav := &navChild{}
	editor := NewEditor()
	engine.AddChild(nav)
	engine.AddChild(editor)
	engine.SetFocus(editor)

	for _, key := range []string{KeyShiftDown, KeyShiftDown, KeyShiftUp} {
		engine.handleKey(key)
	}
	if nav.next != 2 {
		t.Errorf("shift+down count = %d, want 2", nav.next)
	}
	if nav.prev != 1 {
		t.Errorf("shift+up count = %d, want 1", nav.prev)
	}
	if nav.toggles != 0 {
		t.Errorf("navigation unexpectedly toggled collapse %d times", nav.toggles)
	}
	if len(editor.Text()) != 0 {
		t.Errorf("navigation keys must not reach the editor, got %q", editor.Text())
	}
}

// TestShiftLeftTogglesAllCollapseExpand drives the real macOS-safe CSI sequence.
// One shared key flips tool output, the goal bubble, and the background panel
// together instead of letting the first global handler starve the others.
func TestShiftLeftTogglesAllCollapseExpand(t *testing.T) {
	engine := NewTUI(&fakeTerminal{w: 80, h: 24})
	chat := NewChatViewport()
	nav := &navChild{}
	editor := NewEditor()
	goalToggles := 0
	engine.AddChild(chat)
	engine.AddChild(nav)
	engine.AddChild(editor)
	engine.SetFocus(editor)
	engine.OnToggleGoalBubble = func() { goalToggles++ }

	engine.handleKey("\x1b[1;2D")
	if !chat.EffectiveToolsExpanded() || nav.toggles != 1 || goalToggles != 1 {
		t.Fatalf("raw Shift+Left: tools=%t task toggles=%d goal toggles=%d, want true/1/1",
			chat.EffectiveToolsExpanded(), nav.toggles, goalToggles)
	}
	if editor.Text() != "" {
		t.Fatalf("Shift+Left reached the editor as text: %q", editor.Text())
	}

	engine.handleKey(KeyShiftLeft)
	if chat.EffectiveToolsExpanded() || nav.toggles != 2 || goalToggles != 2 {
		t.Fatalf("decoded Shift+Left: tools=%t task toggles=%d goal toggles=%d, want false/2/2",
			chat.EffectiveToolsExpanded(), nav.toggles, goalToggles)
	}

	for _, legacy := range []string{"ctrl+o", "ctrl+g", "alt+c"} {
		engine.handleKey(legacy)
	}
	if chat.EffectiveToolsExpanded() || nav.toggles != 2 || goalToggles != 2 {
		t.Fatalf("legacy collapse keys still active: tools=%t task toggles=%d goal toggles=%d",
			chat.EffectiveToolsExpanded(), nav.toggles, goalToggles)
	}
}

// TestTaskListNavKeysFallThroughWhenNothingClaimsThem: with no list (or an empty
// one) the same keys keep their old meaning instead of being swallowed.
func TestTaskListNavKeysFallThroughWhenNothingClaimsThem(t *testing.T) {
	engine := NewTUI(&fakeTerminal{w: 80, h: 24})
	nav := &navChild{hidden: true}
	editor := NewEditor()
	engine.AddChild(nav)
	engine.AddChild(editor)
	engine.SetFocus(editor)

	for _, key := range []string{KeyShiftDown, KeyShiftUp, KeyShiftLeft} {
		engine.handleKey(key)
	}
	if nav.next+nav.prev+nav.toggles != 0 {
		t.Fatal("a hidden list must not claim keys")
	}
	// Plain navigation keys still reach the editor when nothing navigates.
	engine.handleKey(KeyShiftDown)
	if len(editor.Text()) != 0 {
		t.Fatalf("editor must not receive shift+down as text: %q", editor.Text())
	}
}

// TestTaskListNavIgnoresUnboundKeys: unrelated keys are never routed.
func TestTaskListNavIgnoresUnboundKeys(t *testing.T) {
	engine := NewTUI(&fakeTerminal{w: 80, h: 24})
	nav := &navChild{}
	engine.AddChild(nav)
	for _, key := range []string{KeyUp, KeyDown, "alt+b", "alt+c", "ç", "©", "x"} {
		if engine.handleTaskListNav(key) {
			t.Fatalf("key %q must not be claimed by the task list", key)
		}
	}
	if nav.next+nav.prev+nav.toggles != 0 {
		t.Fatal("unrelated keys must not move the selection")
	}
}
