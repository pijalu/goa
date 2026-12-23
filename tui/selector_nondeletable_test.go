// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"
)

func TestSelector_NonDeletableConsumesMinusAndDeleteWithoutClosing(t *testing.T) {
	items := []SelectorItem{
		{Value: "alpha", Label: "alpha", PreserveOrder: true},
		{Value: ":legacy", Label: "Legacy roles", PreserveOrder: true, NonDeletable: true},
		{Value: ":new", Label: "+ New template", PreserveOrder: true, NonDeletable: true},
		{Value: "__default__", Label: "Default action", PreserveOrder: true, NonDeletable: true},
	}

	for _, target := range []string{":legacy", ":new", "__default__"} {
		for _, key := range []string{"-", KeyDelete} {
			t.Run(target+"/"+key, func(t *testing.T) {
				result := make(chan string, 4)
				doneCalls := 0
				s := NewSelector("Pick", items, target, result)
				s.SetDone(func() { doneCalls++ })

				if got := s.SelectedValue(); got != target {
					t.Fatalf("initial SelectedValue = %q, want %q", got, target)
				}
				expectNoEmit(t, s, result, key)
				if doneCalls != 0 {
					t.Errorf("done() called %d times on NonDeletable row — picker closed", doneCalls)
				}
				if got := s.SelectedValue(); got != target {
					t.Errorf("SelectedValue after key = %q, want %q (selection changed)", got, target)
				}
			})
		}
	}
}

func TestSelector_DeletableRowStillEmitsDeleteAndCloses(t *testing.T) {
	items := []SelectorItem{
		{Value: "alpha", Label: "alpha", PreserveOrder: true},
		{Value: ":new", Label: "+ New", PreserveOrder: true, NonDeletable: true},
	}
	for _, key := range []string{"-", KeyDelete} {
		result := make(chan string, 4)
		doneCalls := 0
		s := NewSelector("Pick", items, "alpha", result)
		s.SetDone(func() { doneCalls++ })

		if got := emitResult(t, s, result, key); got != "__delete__alpha" {
			t.Errorf("key %q emitted %q, want %q", key, got, "__delete__alpha")
		}
		if doneCalls != 1 {
			t.Errorf("key %q done calls = %d, want 1", key, doneCalls)
		}
	}
}

func TestSelector_NonDeletableKeyStillWorksWithNonEmptyFilter(t *testing.T) {
	// With a non-empty filter, '-' is typed into search text by design (existing
	// behavior); KeyDelete must still respect NonDeletable.
	items := []SelectorItem{
		{Value: ":legacy", Label: "Legacy roles", PreserveOrder: true, NonDeletable: true},
	}
	result := make(chan string, 4)
	doneCalls := 0
	s := NewSelector("Pick", items, ":legacy", result)
	s.SetDone(func() { doneCalls++ })

	expectNoEmit(t, s, result, KeyDelete)
	if doneCalls != 0 {
		t.Fatalf("KeyDelete closed selector on filtered NonDeletable row")
	}
}

func TestSelector_HasDeletableItemsIgnoresNonDeletableRowsAndHidesHint(t *testing.T) {
	cases := []struct {
		name  string
		items []SelectorItem
		want  bool
	}{
		{"empty", nil, false},
		{"only non-deletable colon rows", []SelectorItem{
			{Value: ":legacy", NonDeletable: true},
			{Value: ":new", NonDeletable: true},
		}, false},
		{"only action rows", []SelectorItem{
			{Value: "__new__", NonDeletable: true},
			{Value: "__default__", NonDeletable: true},
		}, false},
		{"mixed action and user row", []SelectorItem{
			{Value: ":new", NonDeletable: true},
			{Value: "__new__", NonDeletable: true},
			{Value: "alpha", NonDeletable: false},
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasDeletableItems(tc.items); got != tc.want {
				t.Errorf("hasDeletableItems = %v, want %v", got, tc.want)
			}
			s := NewSelector("T", tc.items, "", make(chan string, 1))
			lines := s.Render(120)
			hint := lines[len(lines)-1]
			if got := strings.Contains(hint, "- delete"); got != tc.want {
				t.Errorf("rendered hint %q contains '- delete' = %v, want %v", hint, got, tc.want)
			}
		})
	}
}
