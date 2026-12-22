// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"
)

func TestSelector_RenderEmptyList(t *testing.T) {
	result := make(chan string, 1)
	s := NewSelector("Test", []SelectorItem{}, "", result)

	lines := s.Render(50)
	if len(lines) == 0 {
		t.Fatal("expected at least some lines for empty list")
	}
}

func TestSelector_SetItems(t *testing.T) {
	result := make(chan string, 1)
	s := NewSelector("Test", []SelectorItem{
		{Value: "b", Label: "banana"},
	}, "", result)

	s.SetItems([]SelectorItem{
		{Value: "a", Label: "apple"},
		{Value: "b", Label: "banana"},
	})

	if len(s.items) != 2 {
		t.Errorf("expected 2 items after SetItems, got %d", len(s.items))
	}
	if s.items[0].Label != "apple" {
		t.Errorf("expected apple sorted first, got %s", s.items[0].Label)
	}
}

func TestSelector_StartWithSelect(t *testing.T) {
	result := make(chan string, 1)
	s := NewSelector("Test", []SelectorItem{
		{Value: "a", Label: "alpha"},
		{Value: "b", Label: "beta"},
	}, "", result)

	// Enter on first item (selected=0)
	s.HandleInput(KeyEnter)
	select {
	case v := <-result:
		if v != "a" {
			t.Errorf("expected 'a', got %q", v)
		}
	default:
		t.Error("expected result on Enter")
	}
}

func TestSelector_RenderSeparators(t *testing.T) {
	result := make(chan string, 1)
	s := NewSelector("Test", []SelectorItem{
		{Value: "a", Label: "alpha"},
	}, "", result)

	lines := s.Render(50)
	// Should have at least 3 separators (title separator, search separator, hint separator)
	sepCount := 0
	for _, line := range lines {
		if strings.Contains(line, "─") {
			sepCount++
		}
	}
	if sepCount < 3 {
		t.Errorf("expected at least 3 separator lines, got %d", sepCount)
	}
}

func TestSelector_RenderDescription(t *testing.T) {
	result := make(chan string, 1)
	s := NewSelector("Test", []SelectorItem{
		{Value: "a", Label: "alpha", Description: "first letter"},
	}, "", result)

	lines := s.Render(50)
	found := false
	for _, line := range lines {
		if strings.Contains(line, "first letter") {
			found = true
			break
		}
	}
	if !found {
		t.Error("description should be rendered in selector output")
	}
}

func TestSelector_NeedsFilter(t *testing.T) {
	result := make(chan string, 1)
	// With <= 5 items, the hint should still show filter text
	s1 := NewSelector("Test", []SelectorItem{
		{Value: "a", Label: "a"},
		{Value: "b", Label: "b"},
	}, "", result)
	lines := s1.Render(50)
	lastLine := lines[len(lines)-1]
	if !strings.Contains(lastLine, "filter") {
		t.Error("hint should contain filter text even for small lists")
	}

	// With > 5 items, the hint should also show filter text
	s2 := NewSelector("Test", []SelectorItem{
		{Value: "a", Label: "a"},
		{Value: "b", Label: "b"},
		{Value: "c", Label: "c"},
		{Value: "d", Label: "d"},
		{Value: "e", Label: "e"},
		{Value: "f", Label: "f"},
	}, "", result)
	lines2 := s2.Render(50)
	lastLine2 := lines2[len(lines2)-1]
	if !strings.Contains(lastLine2, "filter") {
		t.Error("hint should contain filter text even for large lists")
	}
}
