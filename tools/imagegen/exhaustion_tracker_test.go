// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"fmt"
	"sync"
	"testing"
)

func TestExhaustionTrackerMarkIsExhaustedClearSession(t *testing.T) {
	tr := NewExhaustionTracker()
	if tr.IsExhausted("s1", "openrouter") {
		t.Fatal("fresh tracker reports provider exhausted")
	}
	tr.Mark("s1", "openrouter", "Key limit exceeded (total limit)")
	tr.Mark("s1", "openai", "billing_hard_limit_reached")
	tr.Mark("s2", "openrouter", "other session")
	if !tr.IsExhausted("s1", "openrouter") || !tr.IsExhausted("s1", "openai") {
		t.Fatal("Mark did not record both providers for s1")
	}
	if tr.IsExhausted("s1", "google") {
		t.Fatal("unmarked provider reported exhausted")
	}
	if !tr.IsExhausted("s2", "openrouter") || tr.IsExhausted("s2", "openai") {
		t.Fatal("s2 marks not isolated from s1")
	}

	tr.ClearSession("s1")
	if tr.IsExhausted("s1", "openrouter") || tr.IsExhausted("s1", "openai") {
		t.Fatal("ClearSession(s1) left marks behind")
	}
	if !tr.IsExhausted("s2", "openrouter") {
		t.Fatal("ClearSession(s1) cleared another session's marks")
	}

	// Empty provider is ignored defensively; detail updates overwrite cleanly.
	tr.Mark("s2", "", "ignored")
	if tr.IsExhausted("s2", "") {
		t.Fatal("empty provider must never be marked")
	}
	tr.Mark("s2", "openrouter", "newer detail")
	if got := tr.bySession["s2"]["openrouter"]; got != "newer detail" {
		t.Fatalf("stored detail = %q, want newer detail", got)
	}
}

func TestExhaustionTrackerZeroValueAndNilSafety(t *testing.T) {
	var zero ExhaustionTracker
	zero.Mark("s", "p", "d")
	if !zero.IsExhausted("s", "p") {
		t.Fatal("zero-value ExhaustionTracker did not work after lazy init")
	}
	zero.ClearSession("s")
	if zero.IsExhausted("s", "p") {
		t.Fatal("zero-value ExhaustionTracker ClearSession failed")
	}

	var nilTracker *ExhaustionTracker
	nilTracker.Mark("s", "p", "d")
	if nilTracker.IsExhausted("s", "p") {
		t.Fatal("nil tracker must report false")
	}
	nilTracker.ClearSession("s")
}

func TestExhaustionTrackerConcurrentMarkIsExhaustedClearSession(t *testing.T) {
	tr := NewExhaustionTracker()
	const goroutines = 12
	const iterations = 200
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			sid := fmt.Sprintf("session-%d", id%3) // shared and distinct session IDs
			provider := fmt.Sprintf("provider-%d", id%4)
			for i := 0; i < iterations; i++ {
				tr.Mark(sid, provider, fmt.Sprintf("detail-%d", i))
				_ = tr.IsExhausted(sid, provider)
				_ = tr.IsExhausted(sid, "other-provider")
				if i%17 == 0 {
					tr.ClearSession(fmt.Sprintf("session-%d", (id+1)%3))
				}
			}
		}(g)
	}
	wg.Wait()

	// Final deterministic check after all goroutines join.
	tr.ClearSession("final")
	if tr.IsExhausted("final", "p") {
		t.Fatal("cleared session still exhausted")
	}
}
