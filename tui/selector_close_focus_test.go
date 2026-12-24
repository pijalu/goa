// SPDX-License-Identifier: GPL-3.0-or-later

package tui

import (
	"slices"
	"sync"
	"testing"
	"time"
)

func TestBareSelectorWithoutDoneEmitsMultipleHotkeysUntilClosed(t *testing.T) {
	result := make(chan string, 4)
	s := NewSelector("Roles:", []SelectorItem{
		{Value: "orch", Label: "orch", Editable: true},
	}, "orch", result)
	// Bare widget (no SetDone, not on overlayStack): + and - emit commands on result.
	s.HandleInput("+")
	if got := readEmit(t, result); got != "__add__" {
		t.Fatalf("first hotkey emit = %q, want __add__", got)
	}
	s.HandleInput("-")
	if got := readEmit(t, result); got != "__delete__orch" {
		t.Fatalf("second hotkey emit after non-closing widget = %q, want __delete__orch", got)
	}
	// Explicit overlay close latches closed and stops further input/emit.
	s.markClosed()
	s.HandleInput("e")
	assertNoEmit(t, result)
}

func TestSelectorEmitAfterCloseIsNoOp(t *testing.T) {
	result := make(chan string, 4)
	s := NewSelector("Pick:", []SelectorItem{
		{Value: "alpha", Label: "alpha"},
		{Value: "beta", Label: "beta"},
	}, "", result)
	doneCalls := 0
	s.SetDone(func() { doneCalls++ })

	s.HandleInput(KeyEnter) // closes non-sticky selector with "alpha"
	s.HandleInput("x")      // must never pollute a closing selector's search
	s.HandleInput(KeyEnter) // must never emit a second time
	s.HandleInput(KeyEscape)

	if doneCalls != 1 {
		t.Errorf("done() called %d times after close, want 1", doneCalls)
	}
	if s.searchText != "" {
		t.Errorf("closing selector searchText mutated to %q after close, want unchanged %q", s.searchText, "")
	}
	got := []string{}
	for {
		select {
		case v := <-result:
			got = append(got, v)
		default:
			goto drained
		}
	}
drained:
	if len(got) != 1 || got[0] != "alpha" {
		t.Errorf("result emits after close = %v, want exactly [alpha]", got)
	}
}

func TestCloseOnSelectInStickySelectorClosesOnce(t *testing.T) {
	result := make(chan string, 4)
	s := NewSelector("Sticky:", []SelectorItem{
		{Value: "sub", Label: "Open sub", CloseOnSelect: true},
		{Value: "tog", Label: "Toggle", CloseOnSelect: false},
	}, "", result)
	s.SetSticky(true)
	doneCalls := 0
	s.SetDone(func() { doneCalls++ })

	s.HandleInput(KeyEnter) // highlighted first row is "Open sub" (CloseOnSelect)
	if got := readEmit(t, result); got != "sub" {
		t.Fatalf("first emit = %q, want sub", got)
	}
	if doneCalls != 1 {
		t.Fatalf("done() calls after CloseOnSelect emit = %d, want 1", doneCalls)
	}

	// Post-close input must neither re-emit nor mutate search nor re-run done.
	s.HandleInput("z")
	s.HandleInput(KeyEnter)
	s.HandleInput(KeyEscape)

	if doneCalls != 1 {
		t.Errorf("done() called again after CloseOnSelect close: got %d calls, want 1", doneCalls)
	}
	if s.searchText != "" {
		t.Errorf("closing sticky selector searchText = %q, want empty", s.searchText)
	}
	assertNoEmit(t, result)
}

func countFocusedComponents(comps ...interface{ Focused() bool }) int {
	n := 0
	for _, c := range comps {
		if c.Focused() {
			n++
		}
	}
	return n
}

func TestOverlayPushHideAndSetFocusMaintainSingleFocusedComponent(t *testing.T) {
	term := &fakeTerminal{w: 80, h: 24}
	engine := NewTUI(term)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer engine.Stop()

	ed := NewEditor()
	selA := NewSelector("A:", []SelectorItem{{Value: "a", Label: "a"}}, "", make(chan string, 1))
	selB := NewSelector("B:", []SelectorItem{{Value: "b", Label: "b"}}, "", make(chan string, 1))
	engine.AddChild(ed)
	engine.SetFocus(ed)

	comps := []interface{ Focused() bool }{ed, selA, selB}
	assertSingleFocus := func(want Focusable) {
		t.Helper()
		if got := countFocusedComponents(comps...); got != 1 {
			t.Fatalf("focused component count = %d, want 1 (ed=%v A=%v B=%v)",
				got, ed.Focused(), selA.Focused(), selB.Focused())
		}
		if want != nil {
			f, ok := want.(interface{ Focused() bool })
			if !ok || !f.Focused() {
				t.Fatalf("expected target component to report Focused()==true")
			}
		}
	}

	assertSingleFocus(ed)
	ha := engine.ShowOverlay(selA, OverlayOptions{CaptureInput: true, Height: 5})
	assertSingleFocus(selA)

	hb := engine.ShowOverlay(selB, OverlayOptions{CaptureInput: true, Height: 5})
	assertSingleFocus(selB)

	hb.Hide()
	assertSingleFocus(selA)

	engine.SetFocus(ed)
	assertSingleFocus(ed)

	ha.Hide()
	assertSingleFocus(ed)

	// Out-of-order hide must still clear the removed overlay's focus flag and
	// never disturb the currently focused editor.
	hc := engine.ShowOverlay(selA, OverlayOptions{CaptureInput: true, Height: 5})
	hd := engine.ShowOverlay(selB, OverlayOptions{CaptureInput: true, Height: 5})
	hc.Hide()
	if selA.Focused() {
		t.Errorf("hidden out-of-order overlay A still reports Focused()==true")
	}
	assertSingleFocus(selB)
	hd.Hide()
	assertSingleFocus(ed)
}

func TestApplyFromLoopGoroutineRunsInlineWithoutBlocking(t *testing.T) {
	term := &fakeTerminal{w: 80, h: 24}
	engine := NewTUI(term)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	engine.RunLoops()
	defer engine.Stop()

	var mu sync.Mutex
	var order []string
	appendOrder := func(s string) {
		mu.Lock()
		order = append(order, s)
		mu.Unlock()
	}

	done := make(chan struct{})
	engine.Apply(func() {
		appendOrder("outer-start")
		engine.Apply(func() { appendOrder("inner") })
		appendOrder("outer-end")
		close(done)
	})

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("outer Apply task did not finish within 2s")
	}
	// Drain any queued inner command so old and new code settle before reading.
	engine.ApplySync(func() {})

	mu.Lock()
	got := append([]string(nil), order...)
	mu.Unlock()
	if !slices.Equal(got, []string{"outer-start", "inner", "outer-end"}) {
		t.Errorf("Apply from commandLoop execution order = %v, want [outer-start inner outer-end]", got)
	}

	// Full cmds buffer: loop-issued Apply must never block on a full inbox.
	gate := make(chan struct{})
	var gateOnce sync.Once
	t.Cleanup(func() { gateOnce.Do(func() { close(gate) }) })
	started := make(chan struct{})
	finished := make(chan struct{})
	t.Cleanup(func() { drainEngineCmdsNonBlocking(engine.cmds) })

	engine.Apply(func() {
		close(started)
		<-gate
		engine.Apply(func() {})
		close(finished)
	})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("loop blocker task did not start within 2s")
	}
	// Fill the loop inbox to capacity while the loop is parked inside blocker.
	for i := 0; i < cap(engine.cmds); i++ {
		engine.Apply(func() {})
	}
	gateOnce.Do(func() { close(gate) })

	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("Apply issued from commandLoop blocked on full cmds buffer (self-deadlock)")
	}
	engine.ApplySync(func() {})
}

func drainEngineCmdsNonBlocking(ch chan func()) {
	// Unblock loop on failure paths so test teardown never leaks a stuck loop.
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}
