// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"testing"

	"github.com/pijalu/goa/tui"
)

func TestSelectorViewWithDisableAddSuppressesBogusAddAndDeleteActions(t *testing.T) {
	view := buildSelectorInteractionView(SelectOptions{
		Title: "Settings:",
		Keymap: tui.SelectorKeymap{
			DisableAdd: true,
		},
		Items: []tui.SelectorItem{
			{Value: "mode", Label: "Mode", NonDeletable: true},
			{Value: "__add__", Label: "Add row"},
		},
	}, false, 1)

	if view.CanAdd {
		t.Fatal("DisableAdd keymap must produce CanAdd=false in InteractionView")
	}
	for _, opt := range view.Options {
		if opt.CanDelete {
			t.Fatalf("NonDeletable row %q got CanDelete=true on wire OptionItem", opt.Value)
		}
	}

	pol := newTUIPolicy(view)
	if pol.CanAdd() {
		t.Fatal("selector policy CanAdd must be false when view.CanAdd is false")
	}
	if _, _, ok := pol.ResolveEmit("add", ""); ok {
		t.Fatal("policy must refuse action=add when view.CanAdd is false")
	}
	if _, _, ok := pol.ResolveEmit("delete", "mode"); ok {
		t.Fatal("policy must refuse delete on NonDeletable row")
	}
	if emit, _, ok := pol.ResolveEmit("select", "__add__"); !ok || emit != "__add__" {
		t.Fatalf("explicit __add__ row must stay selectable via normal row select, got (%q, %v)", emit, ok)
	}
}
