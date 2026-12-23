// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"testing"
	"time"
)

func testActiveRuntimeClearNotifiesOutsideLock(t *testing.T) {
	a := NewActiveRuntime()
	rt := &Runtime{}
	a.Set(rt)
	// Drain the notification emitted by Set.
	select {
	case <-a.Notify():
	case <-time.After(time.Second):
		t.Fatal("Set did not signal Notify")
	}

	got := make(chan *Runtime, 1)
	go func() {
		<-a.Notify()
		// Re-entrant holder access from a notification listener: must not
		// deadlock if Clear notifies while holding a.mu.
		got <- a.Get()
	}()

	a.Clear(rt)

	select {
	case r := <-got:
		if r != nil {
			t.Errorf("listener observed active runtime %v, want nil after Clear", r)
		}
	case <-time.After(time.Second):
		t.Fatal("ActiveRuntime.Clear did not signal Notify outside lock (listener blocked on a.mu or never woke)")
	}
	if got := a.Get(); got != nil {
		t.Errorf("Get() after Clear = %v, want nil", got)
	}
}

func testActiveRuntimeClearStaleAndIdempotent(t *testing.T) {
	a := NewActiveRuntime()
	rt1 := &Runtime{}
	rt2 := &Runtime{}
	a.Set(rt1)
	<-a.Notify()

	a.Clear(rt2) // stale clearer must not wipe rt1
	if got := a.Get(); got != rt1 {
		t.Errorf("stale Clear replaced holder value: got %v, want rt1", got)
	}
	select {
	case <-a.Notify():
		t.Error("stale Clear emitted spurious Notify token")
	default:
	}

	a.Clear(rt1)
	select {
	case <-a.Notify():
	case <-time.After(time.Second):
		t.Fatal("Clear of matching runtime did not signal Notify")
	}
	a.Clear(rt1) // second Clear on already-cleared slot is a safe no-op
	if got := a.Get(); got != nil {
		t.Errorf("Get() = %v, want nil", got)
	}
}

func TestActiveRuntimeClear_NotifyLifecycle(t *testing.T) {
	t.Run("clear_notifies_reentrant_listener_outside_lock", testActiveRuntimeClearNotifiesOutsideLock)
	t.Run("clear_stale_and_idempotent", testActiveRuntimeClearStaleAndIdempotent)
}
