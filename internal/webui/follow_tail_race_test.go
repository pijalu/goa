// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"testing"

	"github.com/dop251/goja"
)

func fireScrollEvent(t *testing.T, h *clientHarness, el *goja.Object) {
	t.Helper()
	fn, ok := goja.AssertFunction(el.Get("fire"))
	if !ok {
		t.Fatal("stub element has no fire method")
	}
	if _, err := fn(el, h.vm.ToValue("scroll")); err != nil {
		t.Fatalf("fire scroll: %v", err)
	}
}

// TestClientJS_FollowTailSurvivesLateScrollEventAfterGrowth reproduces the HTML
// update-the-rendering order in a real browser: queued scroll events run in the
// frame's scroll steps BEFORE requestAnimationFrame callbacks. When a rAF or
// resize scrolls to the bottom, output arriving before the next frame grows
// scrollHeight while scrollTop still holds the offset we set; the late scroll
// event must not read that growth as "the user scrolled away" and detach
// follow-tail before the queued rAF can pull the view down.
func TestClientJS_FollowTailSurvivesLateScrollEventAfterGrowth(t *testing.T) {
	h := newClientHarness(t)
	scroll := h.el(t, "screen")

	// Frame 1: transcript grows; rAF scrolls to the bottom. The browser queues
	// a scroll event for frame 2 (the stub leaves dispatch to us).
	h.deliver(t, scrollbackBatch(t, 0, 40, "line"))
	h.setScrollHeight(t, scroll, 1000)
	h.fireFrame(t)
	if got := h.scrollTop(scroll); got != h.bottomOf(scroll) {
		t.Fatalf("setup: scrollTop = %v, want bottom %v", got, h.bottomOf(scroll))
	}

	// Between frame 1 and frame 2's scroll steps: more rows arrive, growing
	// scrollHeight and queuing a follow-tail rAF, but scrollTop has not moved yet.
	h.deliver(t, scrollbackBatch(t, 40, 80, "more"))
	h.setScrollHeight(t, scroll, 3000)
	// Frame 2 scroll steps: deliver the queued scroll event FIRST...
	fireScrollEvent(t, h, scroll)
	// ...then rAF callbacks.
	h.fireFrame(t)

	if got := h.scrollTop(scroll); got != h.bottomOf(scroll) {
		t.Errorf("late scroll event after output growth detached follow-tail: scrollTop = %v, want bottom %v",
			got, h.bottomOf(scroll))
	}
	// And it must stay attached on subsequent output.
	h.deliver(t, scrollbackBatch(t, 120, 20, "even more"))
	h.setScrollHeight(t, scroll, 3600)
	h.fireFrame(t)
	if got := h.scrollTop(scroll); got != h.bottomOf(scroll) {
		t.Errorf("follow-tail did not stay attached after late scroll event: scrollTop = %v, want bottom %v",
			got, h.bottomOf(scroll))
	}
}

// TestClientJS_UserScrollUpWhileTailQueuedStillDetaches guards the other side:
// a genuine user upward scroll arriving before the follow-tail rAF runs must
// still disarm follow-tail immediately (no snap-back to the bottom).
func TestClientJS_UserScrollUpWhileTailQueuedStillDetaches(t *testing.T) {
	h := newClientHarness(t)
	scroll := h.el(t, "screen")

	h.deliver(t, scrollbackBatch(t, 0, 40, "line"))
	h.setScrollHeight(t, scroll, 1000)
	h.fireFrame(t)

	// New output queues a follow-tail rAF, and the user scrolls up BEFORE it runs.
	h.deliver(t, scrollbackBatch(t, 40, 80, "more"))
	h.setScrollHeight(t, scroll, 3000)
	h.userScrollTo(t, scroll, 100)
	h.fireFrame(t)

	if got := h.scrollTop(scroll); got != 100 {
		t.Errorf("user scroll up before rAF was overridden: scrollTop = %v, want 100", got)
	}
	h.deliver(t, scrollbackBatch(t, 120, 10, "later"))
	h.setScrollHeight(t, scroll, 3400)
	h.fireFrame(t)
	if got := h.scrollTop(scroll); got != 100 {
		t.Errorf("streaming yanked a detached view: scrollTop = %v, want 100", got)
	}
}
