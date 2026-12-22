// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/tui"
)

// TestCeilingPercentItemsPreserveAscendingOrder is the bugs.md regression:
// the /config percentage pickers (soft/trigger/hard ceilings) sorted
// alphabetically by label, interleaving 5% between 45% and 50% (and 100%
// between 10% and 15%). The ladder is an inherently ordered list, so every
// item must opt out of the label sort via PreserveOrder and the built order
// must read in ascending numeric order.
func TestCeilingPercentItemsPreserveAscendingOrder(t *testing.T) {
	items := ceilingPercentItems(false)
	if len(items) == 0 {
		t.Fatal("ceiling picker must not be empty")
	}
	for i, it := range items {
		if !it.PreserveOrder {
			t.Fatalf("item[%d] (%q) missing PreserveOrder: the alphabetical label sort interleaves 5%% after 45%% and 100%% after 10%%", i, it.Label)
		}
	}
	want := []string{"0% (disabled)"}
	for pct := 5; pct <= 100; pct += 5 {
		want = append(want, fmt.Sprintf("%d%%", pct))
	}
	if len(items) != len(want) {
		t.Fatalf("built %d items, want %d", len(items), len(want))
	}
	for i, w := range want {
		if items[i].Label != w {
			t.Errorf("built item[%d].Label = %q, want %q (ascending ladder)", i, items[i].Label, w)
		}
	}
}

// TestCeilingPercentPickerRendersAscending is the filmstrip check (guideline
// #5): the /config hard-limit picker rendered through the REAL selector with
// 5% active must show the ascending sequence the user actually reads —
// "0% (disabled), 5%, 10%, ..." — not 5% buried between 45% and 50%.
func TestCeilingPercentPickerRendersAscending(t *testing.T) {
	items := ceilingPercentItems(false)
	result := make(chan string, 1)
	s := tui.NewSelector("Hard ceiling (% of max tokens, 0 = disabled):", items, "5", result)

	lines := s.Render(80)
	plain := make([]string, len(lines))
	for i, l := range lines {
		plain[i] = ansi.Strip(l)
	}
	// With 5% active the window is anchored at the top of the list, so the
	// rendered rows are the exact bug scenario.
	want := []string{"0% (disabled)", "5%", "10%", "15%", "20%", "25%", "30%", "35%"}
	rendered := make([]string, 0, len(want))
	for _, l := range plain {
		f := strings.TrimSpace(l)
		if f == "" || strings.HasPrefix(f, "(") || strings.HasPrefix(f, "─") ||
			strings.HasPrefix(f, "Hard ceiling") || strings.Contains(f, "search>") ||
			strings.Contains(f, "nav") {
			continue
		}
		rendered = append(rendered, f)
	}
	if len(rendered) < len(want) {
		t.Fatalf("rendered %d item rows, want >= %d: %q", len(rendered), len(want), rendered)
	}
	for i, w := range want {
		if !strings.Contains(rendered[i], w) {
			t.Errorf("rendered row[%d] = %q, want it to show %q (rows: %q)", i, rendered[i], w, rendered)
		}
	}
}

// TestCeilingPercentItemsValuesUnpadded pins the value side: ordering is a
// display concern only — the persisted config values stay as-is ("5") so
// applySet keys and the ✓ current-value marker are unaffected. Global keeps
// `0% (disabled)` + `5..100`; per-model gets `inherit (clear)` + `5..100` ONLY
// because per-model 0 means inherit, never disabled.
func TestCeilingPercentItemsValuesUnpadded(t *testing.T) {
	items := ceilingPercentItems(false)
	byValue := map[string]string{}
	for _, it := range items {
		byValue[it.Value] = it.Label
	}
	for _, pair := range [][2]string{{"5", "5%"}, {"100", "100%"}, {"0", "0% (disabled)"}} {
		if got := byValue[pair[0]]; got != pair[1] {
			t.Errorf("value %q label = %q, want %q", pair[0], got, pair[1])
		}
	}
	for _, it := range items {
		if it.Value != "0" {
			if _, err := strconv.Atoi(it.Value); err != nil {
				t.Fatalf("non-numeric value %q", it.Value)
			}
		}
	}

	assertPerModelCeilingLadder(t, prependPerModelInheritItem(ceilingPercentItems(true), "60%"))
}

func assertPerModelCeilingLadder(t *testing.T, inh []tui.SelectorItem) {
	t.Helper()
	if len(inh) != 21 {
		t.Fatalf("per-model items = %d, want 21 (inherit + 5..100 in 5%% steps)", len(inh))
	}
	if inh[0].Value != inheritClearValue || inh[0].Label != "inherit (clear)" || !inh[0].PreserveOrder {
		t.Errorf("first per-model item = %+v, want inherit (clear) with Value=inheritClearValue and PreserveOrder", inh[0])
	}
	if inh[0].Description != "inherit: 60%" {
		t.Errorf("per-model inherit description = %q, want 'inherit: 60%%'", inh[0].Description)
	}
	for i, pct := range wantPerModelPercentLadder() {
		it := inh[i+1]
		if it.Value != pct || !it.PreserveOrder {
			t.Errorf("per-model item[%d] = %+v, want Value=%q PreserveOrder=true", i+1, it, pct)
		}
		if _, err := strconv.Atoi(it.Value); err != nil {
			t.Errorf("per-model non-numeric value %q", it.Value)
		}
	}
	if findOption(inh, "0") != nil {
		t.Errorf("per-model ladder must not contain bogus value '0' row: %+v", findOption(inh, "0"))
	}
}

func wantPerModelPercentLadder() []string {
	out := make([]string, 0, 20)
	for pct := 5; pct <= 100; pct += 5 {
		out = append(out, strconv.Itoa(pct))
	}
	return out
}
