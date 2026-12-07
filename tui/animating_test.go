// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import "testing"

// animatingChild is a component whose frame content depends on time alone.
type animatingChild struct {
	animating   bool
	invalidated int
	renders     int
}

func (c *animatingChild) Render(int) []string { c.renders++; return nil }
func (c *animatingChild) HandleInput(string)  {}
func (c *animatingChild) Invalidate()         { c.invalidated++ }
func (c *animatingChild) Animating() bool     { return c.animating }

// staticChild is a chrome component with no time-dependent content.
type staticChild struct{}

func (staticChild) Render(int) []string { return nil }
func (staticChild) HandleInput(string)  {}
func (staticChild) Invalidate()         {}

// TestNeedsLiveTicks_AnimatingChild covers the capability the background panel
// relies on to scroll its rows: without it a chrome component that never marks
// the scene dirty would freeze, because the frame loop only repaints on dirty.
func TestNeedsLiveTicks_AnimatingChild(t *testing.T) {
	term := &fakeTerminal{w: 80, h: 24}
	engine := NewTUI(term)
	child := &animatingChild{animating: true}
	engine.AddChild(staticChild{})
	engine.AddChild(child)

	if !engine.needsLiveTicks() {
		t.Fatal("animating child must keep the live ticker running")
	}
	engine.invalidateLiveComponents()
	if child.invalidated == 0 {
		t.Fatal("animating child was not invalidated before the live frame")
	}

	child.animating = false
	if engine.needsLiveTicks() {
		t.Fatal("ticker must stop once nothing needs periodic frames")
	}
}

// TestLiveRenderTicker_SyncToggles pins the start/stop contract the render loop
// depends on when the last animated row leaves the panel.
func TestLiveRenderTicker_SyncToggles(t *testing.T) {
	live := newLiveRenderTicker()
	if live.tick != nil {
		t.Fatal("ticker must start stopped")
	}
	live.sync(true)
	if live.tick == nil {
		t.Fatal("sync(true) must start the ticker")
	}
	live.sync(false)
	if live.tick != nil {
		t.Fatal("sync(false) must stop the ticker")
	}
	live.sync(false) // idempotent
	live.stop()
}
