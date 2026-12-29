// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/tui"
)

type keyedPageCapture struct {
	title string
	items []tui.SelectorItem
	keys  tui.SelectorKeymap
	cb    func(string, bool)
}

func captureConfigMenuPages(t *testing.T, cfg *config.Config) (*configMenu, *[]keyedPageCapture) {
	t.Helper()
	ctx, sr, _, _ := newMenuTestContext(t, cfg)
	pages := &[]keyedPageCapture{}
	origSelect := ctx.SelectOptionFunc
	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, onSelected func(string, bool)) {
		*pages = append(*pages, keyedPageCapture{title: title, items: options, cb: onSelected})
		if origSelect != nil {
			origSelect(title, options, current, onSelected)
		}
	}
	ctx.SelectOptionKeyedFunc = func(title string, options []tui.SelectorItem, current string, keys tui.SelectorKeymap, onSelected func(string, bool)) {
		*pages = append(*pages, keyedPageCapture{title: title, items: options, keys: keys, cb: onSelected})
		if sr != nil {
			sr.title = title
			sr.options = options
			sr.current = current
			sr.onSel = onSelected
		}
	}
	return newConfigMenu(*ctx), pages
}

func findSelectorItemByValue(items []tui.SelectorItem, value string) *tui.SelectorItem {
	for i := range items {
		if items[i].Value == value {
			return &items[i]
		}
	}
	return nil
}

func drainSelectorChannel(ch <-chan string) (string, bool) {
	select {
	case v := <-ch:
		return v, true
	default:
		return "", false
	}
}

func TestConfigMenuRootSuppressesBogusDeleteAndAddControls(t *testing.T) {
	cfg := &config.Config{ActiveModel: "m1", ActiveProvider: "p1"}
	menu, pages := captureConfigMenuPages(t, cfg)
	if err := menu.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	if len(*pages) != 1 {
		t.Fatalf("expected 1 page captured, got %d", len(*pages))
	}
	page := (*pages)[0]
	if len(page.items) < 10 {
		t.Fatalf("root page items too few: %d", len(page.items))
	}
	if tui.KeymapHasAdd(page.keys) {
		t.Fatal("Settings root must disable add hotkey (KeymapHasAdd = true)")
	}
	for _, it := range page.items {
		if !it.NonDeletable || tui.CanDeleteItem(it, page.keys) {
			t.Fatalf("Settings root action row %q must be non-deletable: %+v", it.Value, it)
		}
	}

	// Feed the exact items/keymap into a real TUI Selector: +, - and Delete on a
	// highlighted action row must emit nothing and never close the selector.
	result := make(chan string, 4)
	sel := tui.NewSelector(page.title, page.items, "mode", result)
	sel.SetKeymap(page.keys)
	doneCalls := 0
	sel.SetDone(func() { doneCalls++ })
	sel.HandleInput("+")
	sel.HandleInput(tui.KeyDelete)
	if got, ok := drainSelectorChannel(result); ok {
		t.Fatalf("selector on Settings root emitted %q, want no emit", got)
	}
	if doneCalls != 0 {
		t.Fatalf("selector on Settings root closed after +/Delete (%d done calls)", doneCalls)
	}

	// Normal selection of an action row still opens its submenu.
	page.cb("theme", true)
	last := (*pages)[len(*pages)-1]
	if last.title == page.title {
		t.Fatalf("selecting theme row did not open Theme submenu (title still %q)", last.title)
	}
}

func assertTeamsListRowFlags(t *testing.T, page keyedPageCapture) {
	t.Helper()
	teamRow := findSelectorItemByValue(page.items, "alpha")
	activeRow := findSelectorItemByValue(page.items, "active")
	addRow := findSelectorItemByValue(page.items, "__add__")
	if teamRow == nil || activeRow == nil || addRow == nil {
		t.Fatalf("Teams list missing expected rows: %+v", page.items)
	}
	if !tui.CanDeleteItem(*teamRow, page.keys) {
		t.Fatal("Teams list team row must be deletable")
	}
	if !tui.KeymapHasAdd(page.keys) {
		t.Fatal("Teams list must keep add enabled")
	}
	if !activeRow.NonDeletable || !addRow.NonDeletable {
		t.Fatalf("Teams list action rows active/__add__ must be NonDeletable: active=%v add=%v", activeRow.NonDeletable, addRow.NonDeletable)
	}
	if tui.CanDeleteItem(*activeRow, page.keys) || tui.CanDeleteItem(*addRow, page.keys) {
		t.Fatal("Teams list action rows active/__add__ must not be CanDeleteItem")
	}
}

func assertTeamDeleteHotkeyOpensConfirm(t *testing.T, page keyedPageCapture, pages *[]keyedPageCapture) {
	t.Helper()
	result := make(chan string, 4)
	sel := tui.NewSelector(page.title, page.items, "alpha", result)
	sel.SetKeymap(page.keys)
	sel.HandleInput(tui.KeyDelete)
	emit, ok := drainSelectorChannel(result)
	if !ok || emit != "__delete__alpha" {
		t.Fatalf("Delete on team row emitted (%q, %v), want __delete__alpha", emit, ok)
	}
	page.cb(emit, true)
	last := (*pages)[len(*pages)-1]
	if !strings.Contains(last.title, "Remove team alpha") {
		t.Fatalf("team delete did not open confirmation dialog, got title %q", last.title)
	}
}

func TestConfigMenuTeamsListKeepsRealTeamDeleteAndAddOnlyForTeams(t *testing.T) {
	cfg := &config.Config{
		ActiveModel:    "m1",
		ActiveProvider: "p1",
	}
	cfg.Teams.Definitions = map[string]config.TeamDefinition{"alpha": {}}
	menu, pages := captureConfigMenuPages(t, cfg)
	menu.openTeams()
	if len(*pages) == 0 {
		t.Fatal("openTeams captured no selector page")
	}
	page := (*pages)[0]
	assertTeamsListRowFlags(t, page)
	assertTeamDeleteHotkeyOpensConfirm(t, page, pages)
}

func TestModelManagerRowsSuppressDeleteWhileAllowingAdd(t *testing.T) {
	cfg := &config.Config{
		ActiveModel:    "m1",
		ActiveProvider: "p1",
		Models:         []config.ModelConfig{{ID: "m1", Model: "model-1"}},
	}
	menu, pages := captureConfigMenuPages(t, cfg)
	menu.settingModels()
	if len(*pages) == 0 {
		t.Fatal("settingModels captured no selector page")
	}
	page := (*pages)[0]
	if !tui.KeymapHasAdd(page.keys) {
		t.Fatal("Model manager must keep add enabled")
	}
	for _, it := range page.items {
		if !it.NonDeletable || tui.CanDeleteItem(it, page.keys) {
			t.Fatalf("Model manager row %q must not offer __delete__ action, got %+v", it.Value, it)
		}
	}
}
