// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"reflect"
	"strings"
	"testing"
)

func TestSteeringChromeMessagesCopy(t *testing.T) {
	t.Run("empty returns no messages", testSteeringChromeEmptyMessages)
	t.Run("ordered and immutable copy", testSteeringChromeOrderedCopy)
}

func testSteeringChromeEmptyMessages(t *testing.T) {
	sc := NewSteeringChrome()
	if len(sc.Messages()) != 0 {
		t.Fatalf("empty Messages() = %v, want empty", sc.Messages())
	}
}

func testSteeringChromeOrderedCopy(t *testing.T) {
	sc := NewSteeringChrome()
	sc.Add("first")
	sc.Add("second")
	sc.Add("third")

	got := sc.Messages()
	if !reflect.DeepEqual(got, []string{"first", "second", "third"}) {
		t.Fatalf("Messages() = %v, want ordered [first second third]", got)
	}
	got[0] = "MUTATED"
	if again := sc.Messages(); !reflect.DeepEqual(again, []string{"first", "second", "third"}) {
		t.Fatalf("mutating returned slice mutated chrome: %v", again)
	}
}

func TestSteeringChromeRemoveOldest(t *testing.T) {
	sc := NewSteeringChrome()
	if sc.RemoveOldest() {
		t.Error("RemoveOldest on empty chrome must return false")
	}

	sc.Add("one")
	sc.Add("two")
	sc.Add("three")
	if !sc.RemoveOldest() {
		t.Fatal("RemoveOldest on 3 items returned false")
	}
	if got := sc.Messages(); !reflect.DeepEqual(got, []string{"two", "three"}) {
		t.Fatalf("after RemoveOldest Messages() = %v, want [two three]", got)
	}
	if rendered := strings.Join(sc.Render(90), "\n"); !strings.Contains(rendered, "(2 messages)") {
		t.Errorf("rendered footer missing (2 messages) after pop: %q", rendered)
	}

	for i := 0; i < 2; i++ {
		if !sc.RemoveOldest() {
			t.Fatalf("remaining RemoveOldest pop %d on non-empty chrome returned false", i)
		}
	}
	assertSteeringChromeFreed(t, sc)
	if sc.RemoveOldest() {
		t.Error("RemoveOldest after emptying must return false")
	}
}

func assertSteeringChromeFreed(t *testing.T, sc *SteeringChrome) {
	t.Helper()
	if sc.HasPending() || len(sc.Render(80)) != 0 {
		t.Fatalf("chrome band not freed: HasPending=%v Render=%v", sc.HasPending(), sc.Render(80))
	}
}

func TestSteeringChromeRemoveMatching(t *testing.T) {
	sc := NewSteeringChrome()
	if sc.RemoveMatching("absent") {
		t.Error("RemoveMatching on empty must return false")
	}

	sc.Add("a")
	sc.Add("b")
	sc.Add("a")
	sc.Add("c")

	if sc.RemoveMatching("missing") {
		t.Error("RemoveMatching missing text must return false")
	}
	if got := sc.Messages(); !reflect.DeepEqual(got, []string{"a", "b", "a", "c"}) {
		t.Fatalf("non-matching RemoveMatching changed queue: %v", got)
	}

	if !sc.RemoveMatching("a") {
		t.Fatal("RemoveMatching existing text returned false")
	}
	if got := sc.Messages(); !reflect.DeepEqual(got, []string{"b", "a", "c"}) {
		t.Fatalf("RemoveMatching must remove first FIFO match only, got %v", got)
	}

	// Compose with RemoveOldest for the spec's "text match first, else oldest"
	// fallback contract (kept as separate single-responsibility primitives).
	if !sc.RemoveMatching("missing") {
		sc.RemoveOldest()
	}
	if got := sc.Messages(); !reflect.DeepEqual(got, []string{"a", "c"}) {
		t.Fatalf("match-first fallback RemoveOldest left %v, want [a c]", got)
	}

	one := NewSteeringChrome()
	one.Add("only")
	if !one.RemoveMatching("only") {
		t.Fatal("RemoveMatching last item returned false")
	}
	assertSteeringChromeFreed(t, one)
}
