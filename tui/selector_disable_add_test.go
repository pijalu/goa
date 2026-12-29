// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"
)

func TestSelectorDisableAddConsumesPlusWithoutEmittingOrFiltering(t *testing.T) {
	result := make(chan string, 4)
	s := NewSelector("Settings:", []SelectorItem{
		{Value: "mode", Label: "Mode", NonDeletable: true},
		{Value: "theme", Label: "Theme", NonDeletable: true},
	}, "mode", result)
	s.SetKeymap(SelectorKeymap{DisableAdd: true})
	doneCalls := 0
	s.SetDone(func() { doneCalls++ })

	s.HandleInput("+")

	select {
	case got := <-result:
		t.Fatalf("DisableAdd '+' emitted %q, want no emit", got)
	default:
	}
	if doneCalls != 0 {
		t.Fatalf("DisableAdd '+' closed selector (done calls = %d)", doneCalls)
	}
	rendered := strings.Join(s.Render(120), "\n")
	if strings.Contains(rendered, "search> +") {
		t.Fatalf("DisableAdd '+' leaked into search filter: %q", rendered)
	}
}

func TestSelectorDisableAddHintOmitsAddAndKeepsDeleteOnlyForDeletableItems(t *testing.T) {
	cases := []struct {
		name         string
		items        []SelectorItem
		wantDelete   bool
		wantNoAddTag bool
	}{
		{
			name: "deletable item keeps - delete hint without + add",
			items: []SelectorItem{
				{Value: "alpha", Label: "alpha"},
				{Value: "mode", Label: "Mode", NonDeletable: true},
			},
			wantDelete: true,
		},
		{
			name: "all non-deletable items hide both add and delete hints",
			items: []SelectorItem{
				{Value: "mode", Label: "Mode", NonDeletable: true},
			},
			wantDelete: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := NewSelector("T", tc.items, "", make(chan string, 1))
			s.SetKeymap(SelectorKeymap{DisableAdd: true})
			lines := s.Render(120)
			hint := lines[len(lines)-1]
			if strings.Contains(hint, "+ add") {
				t.Errorf("DisableAdd hint still contains '+ add': %q", hint)
			}
			if got := strings.Contains(hint, "- delete"); got != tc.wantDelete {
				t.Errorf("DisableAdd hint '- delete' presence = %v, want %v (%q)", got, tc.wantDelete, hint)
			}
		})
	}
}

func TestSelectorDisableAddStillAllowsDeleteOnDeletableRow(t *testing.T) {
	result := make(chan string, 4)
	s := NewSelector("Pick", []SelectorItem{{Value: "alpha", Label: "alpha"}}, "alpha", result)
	s.SetKeymap(SelectorKeymap{DisableAdd: true})
	if got := emitResult(t, s, result, KeyDelete); got != "__delete__alpha" {
		t.Fatalf("DisableAdd must not suppress Delete on deletable rows: got %q", got)
	}
}

func TestSelectorDefaultKeymapKeepsAddHotkeyAndHint(t *testing.T) {
	result := make(chan string, 4)
	s := NewSelector("Pick", []SelectorItem{{Value: "alpha", Label: "alpha"}}, "alpha", result)
	s.HandleInput("+")
	select {
	case got := <-result:
		if got != "__add__" {
			t.Fatalf("default '+' emitted %q, want __add__", got)
		}
	default:
		t.Fatal("default '+' must emit __add__")
	}
	lines := s.Render(120)
	hint := lines[len(lines)-1]
	if !strings.Contains(hint, "+ add / - delete") {
		t.Fatalf("default hint must still show '+ add / - delete', got %q", hint)
	}
}
