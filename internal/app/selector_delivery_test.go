// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/tui"
)

func lenOverlayStack(e *tui.TUI) int {
	n := 0
	e.ApplySync(func() {
		n = reflect.ValueOf(e).Elem().FieldByName("overlayStack").Len()
	})
	return n
}

func countSelectorDeliveryGoroutines() int {
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	return strings.Count(string(buf[:n]), "deliverSelectorEmits.func")
}

func waitSelectorDeliveryCount(t *testing.T, want int) {
	t.Helper()
	guard := time.After(2 * time.Second)
	for {
		if got := countSelectorDeliveryGoroutines(); got == want {
			return
		}
		select {
		case <-guard:
			t.Fatalf("selector delivery goroutines = %d, want %d (goroutine leaked after selector closed)",
				countSelectorDeliveryGoroutines(), want)
			return
		default:
			runtime.Gosched()
		}
	}
}

func TestStickyCloseOnSelectRowStopsSelectorDeliveryWithoutLeak(t *testing.T) {
	sc := newUIScenario(t, 100, 30)
	sc.engine.OnStopRequest = func() {}
	sc.engine.RunLoops()
	ctx := coreContextForCommand(sc.app.subs, sc.app)

	baseGoroutines := countSelectorDeliveryGoroutines()
	calls := atomic.Int32{}
	gotCh := make(chan string, 8)

	ctx.SelectOptionSticky("Sticky nav:", []tui.SelectorItem{
		{Value: "open_sub", Label: "A open submenu", CloseOnSelect: true},
		{Value: "toggle", Label: "B toggle row", CloseOnSelect: false},
	}, "", func(selected string, ok bool) {
		calls.Add(1)
		select {
		case gotCh <- fmt.Sprintf("%s|%v", selected, ok):
		default:
		}
	})

	// First row is CloseOnSelect ("A open submenu" sorts first); Enter on it.
	sc.engine.ApplySync(func() {
		if sel := sc.engine.ActiveSelector(); sel == nil || sel.SelectedValue() != "open_sub" {
			t.Fatalf("setup: highlighted = %v, want open_sub", sel)
		}
		sc.engine.SendKey(tui.KeyEnter)
	})

	select {
	case got := <-gotCh:
		if got != "open_sub|true" {
			t.Fatalf("first delivery = %q, want open_sub|true", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CloseOnSelect emit never delivered to callback")
	}

	// Delivery goroutine must terminate now that the CloseOnSelect row closed
	// the overlay — and must NOT emit an extra ("", false) cancel callback that
	// would immediately back() the submenu the callback just opened.
	waitSelectorDeliveryCount(t, baseGoroutines)
	if got := calls.Load(); got != 1 {
		t.Fatalf("onSelected called %d times after CloseOnSelect close, want exactly 1 (no trailing cancel)", got)
	}
	sc.engine.ApplySync(func() {
		if lenOverlayStack(sc.engine) != 0 {
			t.Errorf("sticky selector overlay still visible after CloseOnSelect row: %d", lenOverlayStack(sc.engine))
		}
	})
}

func TestStickyToggleRowKeepsDeliveryAliveThenEscapeCloses(t *testing.T) {
	sc := newUIScenario(t, 100, 30)
	sc.engine.OnStopRequest = func() {}
	sc.engine.RunLoops()
	ctx := coreContextForCommand(sc.app.subs, sc.app)

	baseGoroutines := countSelectorDeliveryGoroutines()
	gotCh := make(chan string, 8)
	ctx.SelectOptionSticky("Sticky toggles:", []tui.SelectorItem{
		{Value: "toggle", Label: "A toggle row"},
	}, "", func(selected string, ok bool) {
		select {
		case gotCh <- fmt.Sprintf("%s|%v", selected, ok):
		default:
		}
	})

	sc.engine.ApplySync(func() { sc.engine.SendKey(tui.KeyEnter) })
	select {
	case got := <-gotCh:
		if got != "toggle|true" {
			t.Fatalf("toggle emit = %q, want toggle|true", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("toggle emit not delivered")
	}
	// Picker stays open on toggle row and goroutine still listens.
	if lenOverlayStack(sc.engine) != 1 {
		t.Fatalf("toggle row closed sticky picker; overlays = %d", lenOverlayStack(sc.engine))
	}

	sc.engine.ApplySync(func() { sc.engine.SendKey(tui.KeyEscape) })
	select {
	case got := <-gotCh:
		if got != "|false" {
			t.Fatalf("escape emit = %q, want |false", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("escape close emit not delivered")
	}
	waitSelectorDeliveryCount(t, baseGoroutines)
}

func TestDeliverSelectorEmitsExitsOnClosedChannelWithoutExtraCallback(t *testing.T) {
	// App without tuiEngine so app.apply runs onSelected inline on the delivery
	// goroutine — stack inspection then synchronizes exactly with its exit.
	a := &App{subs: &subsystems{}}
	ch := make(chan string, 2)
	ch <- "picked"
	close(ch)

	calls := atomic.Int32{}
	secondCallArgs := make(chan string, 4)
	onSelected := func(s string, ok bool) {
		if calls.Add(1) > 1 {
			secondCallArgs <- fmt.Sprintf("%q/%v", s, ok)
		}
	}
	before := countSelectorDeliveryGoroutines()
	deliverSelectorEmits(a, ch, onSelected, true)
	waitSelectorDeliveryCount(t, before)
	runtime.Gosched()
	var extra []string
	for {
		select {
		case s := <-secondCallArgs:
			extra = append(extra, s)
		default:
			if got := calls.Load(); got != 1 || len(extra) > 0 {
				t.Fatalf("onSelected calls on closed channel = %d, want 1 (extra callbacks: %v)", got, extra)
			}
			return
		}
	}
}

func TestUpdateSelectorItemsTargetsOriginatingStickySelector(t *testing.T) {
	sc := newUIScenario(t, 100, 30)
	sc.engine.OnStopRequest = func() {}
	sc.engine.RunLoops()
	ctx := coreContextForCommand(sc.app.subs, sc.app)

	updatedA := []tui.SelectorItem{{Value: "toggle", Label: "A toggled ON"}}
	ctx.SelectOptionSticky("Sticky A:", []tui.SelectorItem{
		{Value: "toggle", Label: "A toggle OFF"},
	}, "", func(selected string, ok bool) {
		if ok && selected == "toggle" {
			ctx.UpdateSelectorItems(updatedA)
		}
	})
	selA := sc.engine.ActiveSelector()
	if selA == nil {
		t.Fatal("sticky A selector not active")
	}

	// Open another selector B on top so global ActiveSelector() is B.
	bOrig := []tui.SelectorItem{{Value: "b1", Label: "B item one"}}
	sc.engine.ShowSelector("Plain B:", bOrig, "")
	selB := sc.engine.ActiveSelector()
	if selB == nil || selB == selA {
		t.Fatal("plain B selector did not become active selector")
	}

	// Late emit from originating sticky A arrives while B is on top.
	sc.engine.ApplySync(func() { selA.HandleInput(tui.KeyEnter) })
	guard := time.After(2 * time.Second)
	for {
		aOK := false
		bOK := false
		sc.engine.ApplySync(func() {
			aItems := selA.Items()
			bItems := selB.Items()
			aOK = len(aItems) == 1 && aItems[0].Label == "A toggled ON"
			bOK = len(bItems) == 1 && bItems[0].Label == "B item one"
		})
		if aOK && bOK {
			return
		}
		select {
		case <-guard:
			t.Fatalf("UpdateSelectorItems hit wrong selector instance: A updated=%v (want true), B untouched=%v (want true)", aOK, bOK)
			return
		default:
			runtime.Gosched()
		}
	}
}
