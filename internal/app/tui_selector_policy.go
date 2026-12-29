// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
)

// tuiSelectorPolicy adapts chat's pure SelectorPolicy port to the exact
// exported tui selector predicates, derived solely from InteractionView fields
// (spec §9.4). No *tui.Selector pointers or overlay state are captured.
type tuiSelectorPolicy struct {
	options []chat.OptionItem
	items   []tui.SelectorItem
	km      tui.SelectorKeymap
	sticky  bool
	canAdd  bool
	canMove bool
}

var _ chat.SelectorPolicy = tuiSelectorPolicy{}

// tuiSelectorPolicyFactory is the SelectorPolicyFactory installed on chat's
// InteractionBroker so broker-side validation matches TUI Selector rules.
func tuiSelectorPolicyFactory(entry *chat.InteractionView) chat.SelectorPolicy {
	if entry == nil {
		return tuiSelectorPolicy{}
	}
	return newTUIPolicy(*entry)
}

func newTUIPolicy(view chat.InteractionView) tuiSelectorPolicy {
	km := tui.SelectorKeymap{ReorderMode: view.CanReorder}
	return tuiSelectorPolicy{
		options: append([]chat.OptionItem(nil), view.Options...),
		items:   selectorItemsFromOptions(view.Options),
		km:      km,
		sticky:  view.Sticky,
		canAdd:  view.CanAdd,
		canMove: view.CanReorder,
	}
}

func selectorItemsFromOptions(opts []chat.OptionItem) []tui.SelectorItem {
	out := make([]tui.SelectorItem, 0, len(opts))
	for _, o := range opts {
		out = append(out, tui.SelectorItem{
			Value:         o.Value,
			Label:         o.Label,
			Description:   o.Description,
			PreserveOrder: o.PreserveOrder,
			Editable:      o.Editable,
			CloseOnSelect: o.CloseOnSelect,
			NonDeletable:  !o.CanDelete || o.NonDeletable,
			Disabled:      o.Disabled,
			SearchLabel:   o.SearchLabel,
		})
	}
	return out
}

func (p tuiSelectorPolicy) CanDeleteItem(opt chat.OptionItem) bool { return opt.CanDelete }
func (p tuiSelectorPolicy) CanEditItem(opt chat.OptionItem) bool   { return opt.CanEdit }
func (p tuiSelectorPolicy) CanAdd() bool                           { return p.canAdd }
func (p tuiSelectorPolicy) CanReorder() bool                       { return p.canMove }

func (p tuiSelectorPolicy) ClosesOn(emit string) bool {
	for _, it := range p.items {
		if it.Value == emit {
			opt := it
			return tui.ClosesOnSelectorEmit(emit, &opt, p.sticky)
		}
	}
	return tui.ClosesOnSelectorEmit(emit, nil, p.sticky)
}

func (p tuiSelectorPolicy) ResolveEmit(action, value string) (emit string, closes bool, ok bool) {
	if action == "add" {
		// Broker toolbar Add has no highlight row; entry.CanAdd is authoritative
		// (presenter derives entry.CanAdd via tui.KeymapHasAdd(km)). Do not consult
		// p.km.ReorderMode here so decoupled CanAdd/CanReorder views stay exact.
		if !p.canAdd {
			return "", false, false
		}
		return "__add__", !p.sticky, true
	}
	return tui.ResolveSelectorEmit(action, value, p.items, p.km, p.sticky)
}
