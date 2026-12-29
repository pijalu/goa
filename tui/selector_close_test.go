// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"sync/atomic"
	"testing"
)

// assertResultUntouched fails if ch either holds a value or is closed.
func assertResultUntouched(t *testing.T, ch <-chan string, label string) {
	t.Helper()
	select {
	case v, ok := <-ch:
		t.Fatalf("%s: result channel touched: value=%q ok=%v, want open with no value", label, v, ok)
	default:
	}
}

func assertChannelClosed(t *testing.T, ch <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-ch:
	default:
		t.Fatalf("%s: channel not closed", label)
	}
}

func TestSelectorCloseSilently_HookMode(t *testing.T) {
	result := make(chan string, 4)
	items := []SelectorItem{{Value: "a", Label: "Alpha"}, {Value: "b", Label: "Beta"}}
	s := NewSelector("Pick", items, "a", result)

	var hookCalls, doneCalls atomic.Int32
	s.SetEmitHook(func(string, bool) { hookCalls.Add(1) })
	s.SetDone(func() { doneCalls.Add(1) })

	s.CloseSilently()

	if got := hookCalls.Load(); got != 0 {
		t.Fatalf("emitHook called %d times on silent close, want 0", got)
	}
	if got := doneCalls.Load(); got != 1 {
		t.Fatalf("done called %d times, want 1", got)
	}
	if !s.IsClosed() {
		t.Fatal("IsClosed() = false after CloseSilently")
	}
	assertChannelClosed(t, s.closeCh, "closeCh")
	assertChannelClosed(t, s.Closed(), "Closed()")
	assertResultUntouched(t, s.result, "after CloseSilently")

	// Subsequent emits, key input, and repeated CloseSilently are all no-ops.
	s.emit("x")
	s.HandleInput(KeyEnter)
	s.HandleInput(KeyEscape)
	s.CloseSilently()

	if got := hookCalls.Load(); got != 0 {
		t.Fatalf("emitHook called %d times after close, want 0", got)
	}
	if got := doneCalls.Load(); got != 1 {
		t.Fatalf("done called %d times after repeated close, want 1", got)
	}
	assertResultUntouched(t, s.result, "after post-close emits")
}

func TestSelectorCloseSilently_Hookless(t *testing.T) {
	result := make(chan string, 2)
	s := NewSelector("Pick", []SelectorItem{{Value: "a", Label: "Alpha"}}, "a", result)
	var doneCalls atomic.Int32
	s.SetDone(func() { doneCalls.Add(1) })

	s.CloseSilently()

	assertChannelClosed(t, s.closeCh, "closeCh")
	assertResultUntouched(t, s.result, "hookless silent close")
	if got := doneCalls.Load(); got != 1 {
		t.Fatalf("done called %d times, want 1", got)
	}

	s.emit("a")
	s.emit("")
	s.CloseSilently()
	assertResultUntouched(t, s.result, "post-close emits on hookless selector")
	if got := doneCalls.Load(); got != 1 {
		t.Fatalf("done called %d times after post-close emits, want 1", got)
	}
}

func TestSelectorNormalEscEmitUnchanged(t *testing.T) {
	t.Run("hook mode plain Esc emits empty and closes", assertHookModeEscEmitsEmptyAndCloses)
	t.Run("hookless plain Esc delivers empty string on open result and runs done", assertHooklessEscDeliversEmpty)
	t.Run("sticky Esc still closes", assertStickyEscStillCloses)
}

// assertHookModeEscEmitsEmptyAndCloses requires Esc to emit ("", closes=true)
// through the hook, close the selector, run done once and leave result untouched.
func assertHookModeEscEmitsEmptyAndCloses(t *testing.T) {
	t.Helper()
	result := make(chan string, 2)
	s := NewSelector("Pick", []SelectorItem{{Value: "a", Label: "Alpha"}}, "a", result)
	var gotVal string
	var gotCloses bool
	var hookCalls, doneCalls int
	s.SetEmitHook(func(v string, closes bool) {
		hookCalls++
		gotVal, gotCloses = v, closes
	})
	s.SetDone(func() { doneCalls++ })

	s.HandleInput(KeyEscape)

	if hookCalls != 1 || gotVal != "" || !gotCloses {
		t.Fatalf("Esc hook = calls %d val %q closes %v, want 1, \"\", true", hookCalls, gotVal, gotCloses)
	}
	if !s.IsClosed() || doneCalls != 1 {
		t.Fatalf("closed=%v doneCalls=%d, want true, 1", s.IsClosed(), doneCalls)
	}
	assertChannelClosed(t, s.closeCh, "closeCh")
	assertResultUntouched(t, s.result, "hook-mode result")
}

// assertHooklessEscDeliversEmpty requires Esc without a hook to publish one
// buffered empty value, leave the result channel open and run done once.
func assertHooklessEscDeliversEmpty(t *testing.T) {
	t.Helper()
	result := make(chan string, 2)
	s := NewSelector("Pick", []SelectorItem{{Value: "a", Label: "Alpha"}}, "a", result)
	var doneCalls int
	s.SetDone(func() { doneCalls++ })

	s.HandleInput(KeyEscape)
	assertResultValue(t, result, "", "Esc")
	// result channel stays open (never closed by Selector).
	select {
	case _, ok := <-result:
		t.Fatalf("result closed or extra value (ok=%v), want open and drained", ok)
	default:
	}
	if doneCalls != 1 || !s.IsClosed() {
		t.Fatalf("doneCalls=%d closed=%v, want 1, true", doneCalls, s.IsClosed())
	}
}

// assertStickyEscStillCloses requires Esc to close even a sticky selector.
func assertStickyEscStillCloses(t *testing.T) {
	t.Helper()
	result := make(chan string, 2)
	s := NewSelector("Pick", []SelectorItem{{Value: "a", Label: "Alpha", CloseOnSelect: false}}, "a", result)
	s.SetSticky(true)
	var gotCloses []bool
	var gotVals []string
	s.SetEmitHook(func(v string, closes bool) {
		gotVals = append(gotVals, v)
		gotCloses = append(gotCloses, closes)
	})
	s.HandleInput(KeyEscape)
	if len(gotVals) != 1 || gotVals[0] != "" || !gotCloses[0] || !s.IsClosed() {
		t.Fatalf("sticky Esc: vals=%v closes=%v closed=%v", gotVals, gotCloses, s.IsClosed())
	}
}

func TestSelectorStickyNonClosingEmitUnchanged(t *testing.T) {
	items := []SelectorItem{
		{Value: "toggle-1", Label: "Toggle One", CloseOnSelect: false},
		{Value: "nav", Label: "Navigation", CloseOnSelect: true},
	}
	t.Run("hook mode toggle stays open then CloseOnSelect row closes", func(t *testing.T) {
		assertStickyToggleThenCloseOnSelect(t, items)
	})
	t.Run("hookless sticky toggle delivers on result without closing", func(t *testing.T) {
		assertHooklessStickyToggle(t, items)
	})
}

// assertStickyToggleThenCloseOnSelect drives one sticky selector in hook mode:
// the CloseOnSelect=false row stays open, then the nav row closes it.
func assertStickyToggleThenCloseOnSelect(t *testing.T, items []SelectorItem) {
	t.Helper()
	result := make(chan string, 4)
	s := NewSelector("Sticky", items, "toggle-1", result)
	s.SetSticky(true)
	var vals []string
	var closes []bool
	var doneCalls int
	s.SetEmitHook(func(v string, c bool) { vals = append(vals, v); closes = append(closes, c) })
	s.SetDone(func() { doneCalls++ })

	s.HandleInput(KeyEnter)
	assertEmitSequence(t, "first sticky emit", vals, closes, []string{"toggle-1"}, []bool{false})
	if s.IsClosed() || doneCalls != 0 {
		t.Fatalf("sticky toggle closed=%v doneCalls=%d, want false, 0", s.IsClosed(), doneCalls)
	}
	assertResultUntouched(t, s.result, "hook mode result")

	// Toggle in place via UpdateItems, still open; then CloseOnSelect row closes.
	s.UpdateItems(items)
	s.HandleInput(KeyDown)
	if got := s.SelectedValue(); got != "nav" {
		t.Fatalf("after KeyDown SelectedValue = %q, want nav", got)
	}
	s.HandleInput(KeyEnter)
	assertEmitSequence(t, "after nav emit", vals, closes, []string{"toggle-1", "nav"}, []bool{false, true})
	if !s.IsClosed() || doneCalls != 1 {
		t.Fatalf("after nav emit closed=%v doneCalls=%d, want true, 1", s.IsClosed(), doneCalls)
	}
}

// assertEmitSequence requires the emit hook to have recorded exactly wantVals
// and wantCloses, in order.
func assertEmitSequence(t *testing.T, label string, vals []string, closes []bool, wantVals []string, wantCloses []bool) {
	t.Helper()
	if len(vals) != len(wantVals) || len(closes) != len(wantCloses) {
		t.Fatalf("%s: vals=%v closes=%v, want vals %v closes %v", label, vals, closes, wantVals, wantCloses)
	}
	for i := range wantVals {
		if vals[i] != wantVals[i] || closes[i] != wantCloses[i] {
			t.Fatalf("%s: emit %d = (%q, %v), want (%q, %v)", label, i, vals[i], closes[i], wantVals[i], wantCloses[i])
		}
	}
}

// assertHooklessStickyToggle drives a hookless sticky selector: a non-cancel
// emit lands on result without closing, then an empty emit closes it.
func assertHooklessStickyToggle(t *testing.T, items []SelectorItem) {
	t.Helper()
	result := make(chan string, 4)
	s := NewSelector("Sticky", items, "toggle-1", result)
	s.SetSticky(true)
	var doneCalls int
	s.SetDone(func() { doneCalls++ })

	s.emit("toggle-1")
	assertResultValue(t, result, "toggle-1", "sticky non-closing emit")
	if s.IsClosed() || doneCalls != 0 {
		t.Fatalf("closed=%v doneCalls=%d, want false, 0", s.IsClosed(), doneCalls)
	}

	// Empty-string cancel still closes a sticky selector.
	s.emit("")
	assertResultValue(t, result, "", "cancel")
	if !s.IsClosed() || doneCalls != 1 {
		t.Fatalf("after cancel closed=%v doneCalls=%d, want true, 1", s.IsClosed(), doneCalls)
	}
}

// assertResultValue requires exactly want to be buffered on result.
func assertResultValue(t *testing.T, result chan string, want, label string) {
	t.Helper()
	select {
	case v := <-result:
		if v != want {
			t.Fatalf("%s: result value = %q, want %q", label, v, want)
		}
	default:
		t.Fatalf("%s: result empty, want %q", label, want)
	}
}

func TestSelectorPureHelpers(t *testing.T) {
	t.Run("KeymapHasAdd and KeymapIsReorder", assertKeymapPredicates)
	t.Run("CanDeleteItem sentinels and NonDeletable", assertCanDeleteItemSentinels)
	t.Run("ClosesOnSelectorEmit", assertClosesOnSelectorEmitTable)
	t.Run("ResolveSelectorEmit matrix", assertResolveSelectorEmitMatrix)
	t.Run("SortSelectorItems sanitizes and orders", assertSortSelectorItems)
}

// assertKeymapPredicates checks the zero-keymap and ReorderMode predicates.
func assertKeymapPredicates(t *testing.T) {
	t.Helper()
	if !KeymapHasAdd(SelectorKeymap{}) || KeymapIsReorder(SelectorKeymap{}) {
		t.Fatal("zero keymap must have add and not reorder")
	}
	km := SelectorKeymap{ReorderMode: true}
	if KeymapHasAdd(km) || !KeymapIsReorder(km) {
		t.Fatal("ReorderMode must disable add and enable reorder")
	}
}

// assertCanDeleteItemSentinels checks sentinel values are never deletable while
// literal values stay deletable in ReorderMode, and NonDeletable rows are pinned.
func assertCanDeleteItemSentinels(t *testing.T) {
	t.Helper()
	for _, v := range []string{"__add__", "__custom__", "__add_first__", "__add_last__", "__done__"} {
		if CanDeleteItem(SelectorItem{Value: v}, SelectorKeymap{}) {
			t.Errorf("sentinel %q reported deletable", v)
		}
		if CanDeleteItem(SelectorItem{Value: v}, SelectorKeymap{ReorderMode: true}) {
			t.Errorf("sentinel %q reported deletable in ReorderMode", v)
		}
	}
	for _, v := range []string{"__delete__foo", "model-a", "__other__"} {
		if !CanDeleteItem(SelectorItem{Value: v}, SelectorKeymap{ReorderMode: true}) {
			t.Errorf("literal value %q should be deletable even in ReorderMode", v)
		}
	}
	if CanDeleteItem(SelectorItem{Value: "model-a", NonDeletable: true}, SelectorKeymap{}) {
		t.Fatal("NonDeletable row reported deletable")
	}
}

// assertClosesOnSelectorEmitTable checks the emit/close decision table.
func assertClosesOnSelectorEmitTable(t *testing.T) {
	t.Helper()
	optClose := &SelectorItem{Value: "x", CloseOnSelect: true}
	optStay := &SelectorItem{Value: "x", CloseOnSelect: false}
	cases := []struct {
		name   string
		emit   string
		opt    *SelectorItem
		sticky bool
		want   bool
	}{
		{"cancel closes even sticky stay", "", optStay, true, true},
		{"non-sticky always closes", "x", optStay, false, true},
		{"nil opt closes", "x", nil, true, true},
		{"sticky close-on-select closes", "x", optClose, true, true},
		{"sticky stay row stays open", "x", optStay, true, false},
		{"sticky toolbar emit non-nil stay row stays", "__delete__x", optStay, true, false},
	}
	for _, tc := range cases {
		if got := ClosesOnSelectorEmit(tc.emit, tc.opt, tc.sticky); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// selectorEmitCase is one ResolveSelectorEmit input plus its expected outcome.
type selectorEmitCase struct {
	name       string
	action     string
	value      string
	keys       SelectorKeymap
	sticky     bool
	wantEmit   string
	wantCloses bool
	wantOK     bool
}

// assertResolveSelectorEmitMatrix checks every action/value/keymap combination.
func assertResolveSelectorEmitMatrix(t *testing.T) {
	t.Helper()
	items := []SelectorItem{
		{Value: "stay", Label: "Stay", CloseOnSelect: false},
		{Value: "go", Label: "Go", CloseOnSelect: true},
		{Value: "editme", Label: "Edit", Editable: true, CloseOnSelect: false},
		{Value: "locked", Label: "Locked", Editable: true, Disabled: true},
		{Value: "fixed", Label: "Fixed", NonDeletable: true},
		{Value: "__delete__foo", Label: "Polluted", CloseOnSelect: false},
		{Value: "__done__", Label: "Done", CloseOnSelect: true},
		{Value: "off", Label: "Disabled", Disabled: true},
	}
	for _, tc := range resolveSelectorEmitCases() {
		tcItems := items
		if tc.action == "done" && tc.name == "done absent rejected" {
			tcItems = []SelectorItem{{Value: "stay", Label: "Stay"}}
		}
		emit, closes, ok := ResolveSelectorEmit(tc.action, tc.value, tcItems, tc.keys, tc.sticky)
		if emit != tc.wantEmit || closes != tc.wantCloses || ok != tc.wantOK {
			t.Errorf("%s: got (%q, %v, %v), want (%q, %v, %v)",
				tc.name, emit, closes, ok, tc.wantEmit, tc.wantCloses, tc.wantOK)
		}
	}
}

// resolveSelectorEmitCases is the truthful table for ResolveSelectorEmit.
func resolveSelectorEmitCases() []selectorEmitCase {
	return []selectorEmitCase{
		{"select plain closes", "select", "stay", SelectorKeymap{}, false, "stay", true, true},
		{"select sticky stay stays", "select", "stay", SelectorKeymap{}, true, "stay", false, true},
		{"select disabled rejected", "select", "off", SelectorKeymap{}, false, "", false, false},
		{"select missing rejected", "select", "nope", SelectorKeymap{}, false, "", false, false},
		{"toggle sticky stay", "toggle", "stay", SelectorKeymap{}, true, "stay", false, true},
		{"toggle sticky go closes", "toggle", "go", SelectorKeymap{}, true, "go", true, true},
		{"done empty value", "done", "", SelectorKeymap{}, true, "__done__", true, true},
		{"done explicit value", "done", "__done__", SelectorKeymap{}, false, "__done__", true, true},
		{"done wrong value rejected", "done", "other", SelectorKeymap{}, false, "", false, false},
		{"done absent rejected", "done", "", SelectorKeymap{ReorderMode: true}, false, "", false, false},
		{"add plain", "add", "", SelectorKeymap{}, false, "__add__", true, true},
		{"add sticky stays", "add", "", SelectorKeymap{}, true, "__add__", false, true},
		{"add reorder rejected", "add", "", SelectorKeymap{ReorderMode: true}, false, "", false, false},
		{"delete plain closes", "delete", "stay", SelectorKeymap{}, false, "__delete__stay", true, true},
		{"delete sticky stay stays", "delete", "stay", SelectorKeymap{}, true, "__delete__stay", false, true},
		{"delete sentinel literal deletable", "delete", "__delete__foo", SelectorKeymap{}, true, "__delete____delete__foo", false, true},
		{"delete nondeletable rejected", "delete", "fixed", SelectorKeymap{}, false, "", false, false},
		{"delete __done__ rejected", "delete", "__done__", SelectorKeymap{}, false, "", false, false},
		{"delete disabled rejected", "delete", "off", SelectorKeymap{}, false, "", false, false},
		{"delete client-prefixed value literal", "delete", "__delete__stay", SelectorKeymap{}, false, "", false, false},
		{"edit valid", "edit", "editme", SelectorKeymap{}, false, "__edit__editme", true, true},
		{"edit sticky stay stays", "edit", "editme", SelectorKeymap{}, true, "__edit__editme", false, true},
		{"edit non-editable rejected", "edit", "go", SelectorKeymap{}, false, "", false, false},
		{"edit disabled rejected", "edit", "locked", SelectorKeymap{}, false, "", false, false},
		{"move_up reorder", "move_up", "stay", SelectorKeymap{ReorderMode: true}, false, "__moveup__stay", true, true},
		{"move_down sticky", "move_down", "stay", SelectorKeymap{ReorderMode: true}, true, "__movedown__stay", false, true},
		{"move_up without reorder rejected", "move_up", "stay", SelectorKeymap{}, false, "", false, false},
		{"move_down sentinel rejected", "move_down", "__done__", SelectorKeymap{ReorderMode: true}, false, "", false, false},
		{"move_up disabled rejected", "move_up", "off", SelectorKeymap{ReorderMode: true}, false, "", false, false},
		{"cancel not formatted here", "cancel", "", SelectorKeymap{}, false, "", false, false},
		{"unknown action rejected", "explode", "stay", SelectorKeymap{}, false, "", false, false},
	}
}

// assertSortSelectorItems checks sanitizing, ordering and PreserveOrder.
func assertSortSelectorItems(t *testing.T) {
	t.Helper()
	in := []SelectorItem{
		{Value: "2", Label: "beta"},
		{Value: "1", Label: "Alpha\nline"},
	}
	out := SortSelectorItems(in)
	if out[0].Label != "Alpha line" || out[1].Value != "2" {
		t.Fatalf("sorted = %+v, want Alpha line first then beta", out)
	}
	// Input slice not mutated by sort.
	if in[0].Value != "2" {
		t.Fatal("input order mutated")
	}
	preserved := SortSelectorItems([]SelectorItem{
		{Value: "z", Label: "zeta", PreserveOrder: true},
		{Value: "a", Label: "alpha", PreserveOrder: true},
	})
	if preserved[0].Value != "z" {
		t.Fatal("PreserveOrder ignored")
	}
}

func TestShowSelectorWithHandle(t *testing.T) {
	t.Run("overlaid selector emits through hook and CloseSilently hides overlay", assertOverlaidSelectorHookAndSilentClose)
	t.Run("tiny terminal returns nil false and never calls hook", assertTinyTerminalRefusesSelector)
}

// assertOverlaidSelectorHookAndSilentClose drives a sticky overlay: the hook
// sees the non-closing emit, then a silent close hides the overlay without
// invoking the hook again.
func assertOverlaidSelectorHookAndSilentClose(t *testing.T) {
	t.Helper()
	term := &fakeTerminal{w: 80, h: 24}
	engine := NewTUI(term)
	engine.RunCommandLoop()
	defer engine.Stop()

	var gotVals []string
	var gotCloses []bool
	sel, ok := showStickyOverlay(engine, &gotVals, &gotCloses)
	if !ok || sel == nil {
		t.Fatalf("ShowSelectorWithHandle ok=%v sel=%v", ok, sel)
	}
	if engine.ActiveSelector() != sel {
		t.Fatal("ActiveSelector is not the returned selector")
	}

	engine.ApplySync(func() {
		sel.HandleInput(KeyEnter) // sticky + CloseOnSelect=false -> non-closing
	})
	if len(gotVals) != 1 || gotVals[0] != "one" || gotCloses[0] {
		t.Fatalf("hook calls vals=%v closes=%v", gotVals, gotCloses)
	}
	if sel.IsClosed() {
		t.Fatal("non-closing sticky emit closed selector")
	}

	// Cross-surface win: silent close hides overlay without hook callback.
	engine.ApplySync(func() { sel.CloseSilently() })
	if !sel.IsClosed() {
		t.Fatal("selector not closed after CloseSilently")
	}
	// Wait for async overlay Hide Apply queued by handle.Hide.
	engine.ApplySync(func() {})
	engine.ApplySync(func() {})
	if engine.ActiveSelector() == sel {
		t.Fatal("overlay still active after CloseSilently")
	}
	if len(gotVals) != 1 {
		t.Fatalf("hook invoked %d times, want 1 (silent close must not call hook)", len(gotVals))
	}
}

// showStickyOverlay opens a sticky two-row selector overlay whose hook records
// emits into the given slices.
func showStickyOverlay(engine *TUI, gotVals *[]string, gotCloses *[]bool) (*Selector, bool) {
	var sel *Selector
	var ok bool
	engine.ApplySync(func() {
		sel, ok = engine.ShowSelectorWithHandle(
			"Pick",
			[]SelectorItem{{Value: "one", Label: "One"}, {Value: "two", Label: "Two", CloseOnSelect: true}},
			"one",
			SelectorKeymap{},
			true,
			func(v string, closes bool) {
				*gotVals = append(*gotVals, v)
				*gotCloses = append(*gotCloses, closes)
			},
		)
	})
	return sel, ok
}

// assertTinyTerminalRefusesSelector requires a terminal too short for the
// overlay to return nil/false and never invoke the hook.
func assertTinyTerminalRefusesSelector(t *testing.T) {
	t.Helper()
	term := &fakeTerminal{w: 40, h: 3}
	engine := NewTUI(term)
	var calls atomic.Int32
	sel, ok := engine.ShowSelectorWithHandle(
		"Pick", []SelectorItem{{Value: "a", Label: "A"}}, "", SelectorKeymap{}, false,
		func(string, bool) { calls.Add(1) },
	)
	if ok || sel != nil {
		t.Fatalf("tiny terminal returned sel=%v ok=%v, want nil, false", sel, ok)
	}
	if calls.Load() != 0 {
		t.Fatalf("hook called %d times on tiny terminal", calls.Load())
	}
}
