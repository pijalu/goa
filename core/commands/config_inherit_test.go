// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"testing"

	"github.com/pijalu/goa/tui"
)

func assertHintPair(t *testing.T, what, gotDesc, gotCompact, wantDesc, wantCompact string) {
	t.Helper()
	if gotDesc != wantDesc || gotCompact != wantCompact {
		t.Errorf("%s = (%q, %q), want (%q, %q)", what, gotDesc, gotCompact, wantDesc, wantCompact)
	}
}

func TestInheritHintText(t *testing.T) {
	cases := []struct {
		name        string
		value, note string
		wantDesc    string
		wantCompact string
	}{
		{"plain value", "60%", "", "60% (inherit)", "60%"},
		{"with note", "on", "ceiling opt-in", "on (inherit, ceiling opt-in)", "on"},
		{"strategy", "tool_elision", "", "tool_elision (inherit)", "tool_elision"},
		{"off value", "off", "", "off (inherit)", "off"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			desc, compact := inheritHintText(tc.value, tc.note)
			assertHintPair(t, "inheritHintText", desc, compact, tc.wantDesc, tc.wantCompact)
		})
	}
}

func TestValueHintRow(t *testing.T) {
	cases := []struct {
		name                          string
		overridden                    bool
		overrideText, inherited, note string
		wantDesc, wantCompact         string
	}{
		{"override ignores inherited and note", true, "hybrid", "60%", "ceiling opt-in", "hybrid", ""},
		{"inherited without note", false, "", "60%", "", "60% (inherit)", "60%"},
		{"inherited with note", false, "", "on", "ceiling opt-in", "on (inherit, ceiling opt-in)", "on"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			desc, compact := valueHintRow(tc.overridden, tc.overrideText, tc.inherited, tc.note)
			assertHintPair(t, "valueHintRow", desc, compact, tc.wantDesc, tc.wantCompact)
		})
	}
}

func TestPrependPerModelInheritItem(t *testing.T) {
	if inheritClearValue != "__inherit__" || inheritClearValue == "" {
		t.Fatalf("inheritClearValue = %q, want non-empty __inherit__", inheritClearValue)
	}
	if perModelInheritValue != inheritClearValue {
		t.Errorf("perModelInheritValue = %q, want alias of inheritClearValue %q", perModelInheritValue, inheritClearValue)
	}

	base := []tui.SelectorItem{
		{Value: "5", Label: "5%"},
		{Value: "10", Label: "10%"},
	}
	out := prependPerModelInheritItem(base, "60%")
	if len(out) != 3 {
		t.Fatalf("prependPerModelInheritItem len = %d, want 3", len(out))
	}
	assertPrependedInheritHeader(t, out[0])
	assertPrependedBaseItems(t, out[1:])
	assertBaseSliceUnchanged(t, base)
}

func assertPrependedInheritHeader(t *testing.T, first tui.SelectorItem) {
	t.Helper()
	if first.Value != inheritClearValue || first.Label != "inherit (clear)" || !first.PreserveOrder {
		t.Errorf("inherit item identity = %+v, want Value=%q Label='inherit (clear)' PreserveOrder=true", first, inheritClearValue)
	}
	assertHintPair(t, "inherit item hints", first.Description, first.CompactDescription, "inherit: 60%", "inherit: 60%")
}

func assertPrependedBaseItems(t *testing.T, got []tui.SelectorItem) {
	t.Helper()
	for i, wantVal := range []string{"5", "10"} {
		it := got[i]
		if it.Value != wantVal || !it.PreserveOrder {
			t.Errorf("item[%d] = %+v, want Value=%q PreserveOrder=true", i+1, it, wantVal)
		}
	}
}

func assertBaseSliceUnchanged(t *testing.T, base []tui.SelectorItem) {
	t.Helper()
	if len(base) != 2 || base[0].Value != "5" || base[0].PreserveOrder {
		t.Errorf("input slice mutated: %+v", base)
	}
}
