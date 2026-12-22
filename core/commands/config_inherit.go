// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import "github.com/pijalu/goa/tui"

// inheritClearValue is the non-empty selector value for the clear-to-inherit
// action: the selector channel uses an empty string for Escape/cancel, so an
// "(inherit)" row must never carry Value "" or production Enter delivery treats
// it as cancel (deliverSelectorEmits). Value handlers translate inheritClearValue
// back to the empty configuration string that clears an override.
const inheritClearValue = "__inherit__"

// perModelInheritValue aliases inheritClearValue for existing per-model callers.
const perModelInheritValue = inheritClearValue

// inheritHintText formats an inherited setting hint value-first:
//   - note == "": "<value> (inherit)", compact "<value>"
//   - note != "": "<value> (inherit, <note>)", compact "<value>"
//
// The value leads so narrow selector budgets never spend space on the word
// "inherit" at the expense of truncating the value (CompactDescription fallback).
func inheritHintText(value, note string) (desc, compact string) {
	if note == "" {
		return value + " (inherit)", value
	}
	return value + " (inherit, " + note + ")", value
}

// valueHintRow renders a row's Description and CompactDescription: explicit
// overrides show their own label with no compact fallback (""), while unset
// fields show the inherited value via inheritHintText.
func valueHintRow(overridden bool, overrideText, inheritedValue, note string) (desc, compact string) {
	if overridden {
		return overrideText, ""
	}
	return inheritHintText(inheritedValue, note)
}

// prependPerModelInheritItem prepends the "inherit (clear)" action row carrying
// the concrete inherited value ("inherit: <value>") to base options.
// Every row gets PreserveOrder: true so the selector's label sort cannot bury
// "inherit (clear)" between other labels, and SearchLabel pins matching to the
// action label itself so searching a value like "off" or "25" never selects the
// inherit row by accident. The input slice is never mutated or aliased.
func prependPerModelInheritItem(items []tui.SelectorItem, inheritValue string) []tui.SelectorItem {
	desc := "inherit: " + inheritValue
	out := make([]tui.SelectorItem, 0, len(items)+1)
	out = append(out, tui.SelectorItem{
		Value:              inheritClearValue,
		Label:              "inherit (clear)",
		Description:        desc,
		CompactDescription: desc,
		PreserveOrder:      true,
		SearchLabel:        "inherit (clear)",
	})
	for _, it := range items {
		it.PreserveOrder = true
		out = append(out, it)
	}
	return out
}
