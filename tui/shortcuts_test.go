// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"testing"
)

func TestDefaultKeybindings_HasAppShortcuts(t *testing.T) {
	defs := DefaultKeybindings()
	for _, name := range []string{
		KbCycleThinkingLevel,
		KbChangeMode,
		KbOpenModeSelector,
		KbCycleAutonomy,
		KbChangeModel,
		KbToggleThinkingBlocks,
	} {
		if _, ok := defs[name]; !ok {
			t.Errorf("missing keybinding %q", name)
		}
	}
}

func TestDefaultKeybindings_CollapseExpandUsesShiftLeft(t *testing.T) {
	defs := DefaultKeybindings()
	for _, name := range []string{KbToggleExpand, KbBgTaskToggle} {
		keys := defs[name].DefaultKeys
		if len(keys) != 1 || keys[0] != KeyShiftLeft {
			t.Errorf("%s keys = %v, want only %q", name, keys, KeyShiftLeft)
		}
	}
}

func TestTUI_HandleAppShortcuts_CycleThinkingLevel(t *testing.T) {
	tui := NewTUI(NewProcessTerminal())
	called := false
	tui.OnCycleThinkingLevel = func() { called = true }
	if !tui.handleAppShortcuts("alt+t") {
		t.Error("alt+t should be consumed")
	}
	if !called {
		t.Error("OnCycleThinkingLevel was not called for alt+t")
	}
}

// TestTUI_HandleAppShortcuts_AgentTabCycle pins the T5 opencode-convention
// bindings: Tab next, Shift+Tab previous, Alt+]/Alt+[ aliases, Alt+<digit>
// jump. Tab must yield to a focused editor with an active completion popup.
func TestTUI_HandleAppShortcuts_AgentTabCycle(t *testing.T) {
	next, prev := 0, 0
	tui := NewTUI(NewProcessTerminal())
	tui.OnAgentTabNext = func() { next++ }
	tui.OnAgentTabPrev = func() { prev++ }

	if !tui.handleAppShortcuts("tab") {
		t.Error("tab should be consumed")
	}
	if !tui.handleAppShortcuts("shift+tab") {
		t.Error("shift+tab should be consumed")
	}
	if !tui.handleAppShortcuts("alt+]") {
		t.Error("alt+] should be consumed")
	}
	if !tui.handleAppShortcuts("alt+[") {
		t.Error("alt+[ should be consumed")
	}
	if next != 2 || prev != 2 {
		t.Errorf("tab cycles: next=%d (want 2), prev=%d (want 2)", next, prev)
	}

	// Alt+<digit> jumps to the zero-based index.
	var jumped int = -1
	tui.OnAgentTabDigit = func(i int) { jumped = i }
	if !tui.handleAppShortcuts("alt+3") {
		t.Error("alt+3 should be consumed")
	}
	if jumped != 2 {
		t.Errorf("alt+3 jump index = %d, want 2", jumped)
	}

	// No handler bound → not consumed (falls through to the editor).
	tui2 := NewTUI(NewProcessTerminal())
	if tui2.handleAppShortcuts("tab") {
		t.Error("unbound tab must not be consumed")
	}
}

func TestTUI_HandleAppShortcuts_ChangeMode(t *testing.T) {
	tui := NewTUI(NewProcessTerminal())
	called := false
	tui.OnChangeMode = func() { called = true }
	if !tui.handleAppShortcuts("alt+m") {
		t.Error("alt+m should be consumed")
	}
	if !called {
		t.Error("OnChangeMode was not called")
	}
}

func TestTUI_HandleAppShortcuts_ChangeModeUppercase(t *testing.T) {
	tui := NewTUI(NewProcessTerminal())
	called := false
	tui.OnChangeMode = func() { called = true }
	if !tui.handleAppShortcuts("alt+M") {
		t.Error("alt+M should be consumed")
	}
	if !called {
		t.Error("OnChangeMode was not called for alt+M")
	}
}

func TestTUI_HandleAppShortcuts_OpenModeSelector(t *testing.T) {
	tui := NewTUI(NewProcessTerminal())
	called := false
	tui.OnOpenModeSelector = func() { called = true }
	if !tui.handleAppShortcuts("alt+o") {
		t.Error("alt+o should be consumed")
	}
	if !called {
		t.Error("OnOpenModeSelector was not called")
	}
}

func TestTUI_HandleAppShortcuts_CycleAutonomy(t *testing.T) {
	tui := NewTUI(NewProcessTerminal())
	called := false
	tui.OnCycleAutonomy = func() { called = true }
	if !tui.handleAppShortcuts("ctrl+shift+m") {
		t.Error("ctrl+shift+m should be consumed")
	}
	if !called {
		t.Error("OnCycleAutonomy was not called")
	}
}

func TestTUI_HandleAppShortcuts_ChangeModel(t *testing.T) {
	tui := NewTUI(NewProcessTerminal())
	called := false
	tui.OnChangeModel = func() { called = true }
	if !tui.handleAppShortcuts("ctrl+l") {
		t.Error("ctrl+l should be consumed")
	}
	if !called {
		t.Error("OnChangeModel was not called")
	}
}

func TestTUI_HandleAppShortcuts_ToggleThinkingBlocks(t *testing.T) {
	tui := NewTUI(NewProcessTerminal())
	called := false
	tui.OnToggleThinkingBlocks = func() { called = true }
	if !tui.handleAppShortcuts("ctrl+t") {
		t.Error("ctrl+t should be consumed")
	}
	if !called {
		t.Error("OnToggleThinkingBlocks was not called")
	}
}

func TestTUI_HandleAppShortcuts_OpenAgentTabs(t *testing.T) {
	tui := NewTUI(NewProcessTerminal())

	opened := false
	tui.OnOpenAgentTabs = func() { opened = true }
	if !tui.handleAppShortcuts("ctrl+x") {
		t.Error("ctrl+x should be consumed")
	}
	if !opened {
		t.Error("OnOpenAgentTabs was not called for ctrl+x")
	}
}

func TestTUI_HandleAppShortcuts_OptionKeyAliases(t *testing.T) {
	tui := NewTUI(NewProcessTerminal())

	t.Run("Option+m maps to alt+m", func(t *testing.T) {
		called := false
		tui.OnChangeMode = func() { called = true }
		if !tui.handleAppShortcuts("µ") {
			t.Error("µ should be consumed as alt+m alias")
		}
		if !called {
			t.Error("OnChangeMode was not called for µ")
		}
	})
}
