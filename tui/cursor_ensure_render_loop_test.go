// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"sync"
	"testing"
)

// cursorTrackingTerminal models a real terminal's DECTCEM state: the
// show/hide transitions the compositor writes (\x1b[?25h / \x1b[?25l) and the
// HideCursor/ShowCursor calls TUI start-up makes both move the same flag, as
// they do on a terminal. A second HideCursor after the compositor has shown
// the cursor is therefore observable immediately — and is exactly what a web
// browser sees: the cell grid reports DECTCEM=false from then on, and the
// compositor (which believes it already emitted the show) never re-emits it.
type cursorTrackingTerminal struct {
	mu       sync.Mutex
	w, h     int
	writes   []string
	visible  bool
	hideCall int
}

func newCursorTrackingTerminal(w, h int) *cursorTrackingTerminal {
	return &cursorTrackingTerminal{w: w, h: h, visible: true}
}

func (c *cursorTrackingTerminal) Start(func(string), func()) {}
func (c *cursorTrackingTerminal) Stop()                      {}
func (c *cursorTrackingTerminal) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := string(p)
	c.writes = append(c.writes, s)
	if n := strings.Count(s, "\x1b[?25h"); n > 0 {
		c.visible = true
	}
	if n := strings.Count(s, "\x1b[?25l"); n > 0 {
		c.visible = false
	}
	return len(p), nil
}
func (c *cursorTrackingTerminal) WriteString(s string) { _, _ = c.Write([]byte(s)) }
func (c *cursorTrackingTerminal) Size() (int, int)     { return c.w, c.h }
func (c *cursorTrackingTerminal) SetRaw() (func(), error) {
	return func() {}, nil
}
func (c *cursorTrackingTerminal) HideCursor() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hideCall++
	c.visible = false
}
func (c *cursorTrackingTerminal) ShowCursor() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.visible = true
}
func (c *cursorTrackingTerminal) ClearScreen()    {}
func (c *cursorTrackingTerminal) SetTitle(string) { c.mu.Lock(); defer c.mu.Unlock() }

func (c *cursorTrackingTerminal) Visible() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.visible
}

func (c *cursorTrackingTerminal) HideCalls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hideCall
}

// TestEnsureRenderLoopKeepsCursorVisible is the regression test for the web
// console/terminal "no active cursor" bug: the TUI lazily starts terminal
// rendering from EnsureRenderLoop (the web server calls it when a browser
// attaches to the cells/blocks plane). Re-running the start-up path must not
// hide a cursor the compositor has already shown — doing so leaves the cell
// grid's DECTCEM state false forever, because the compositor believes the
// show was already emitted and never repeats it.
func TestEnsureRenderLoopKeepsCursorVisible(t *testing.T) {
	term := newCursorTrackingTerminal(80, 24)
	engine := NewTUI(term)

	ed := NewEditor()
	ed.SetTUI(engine)
	ed.SetMaxLines(3)
	ed.SetFocused(true)

	engine.AddChild(ed)
	engine.SetFocus(ed)

	engine.EnsureRenderLoop()
	defer engine.Stop()

	if !term.Visible() {
		t.Fatalf("first frame did not show the cursor; writes=%q", term.writes)
	}
	firstHides := term.HideCalls()

	// A browser attaching to the console plane calls EnsureRenderLoop again.
	engine.EnsureRenderLoop()

	if term.HideCalls() != firstHides {
		t.Errorf("EnsureRenderLoop re-hid the cursor on a started terminal: HideCursor calls %d -> %d",
			firstHides, term.HideCalls())
	}
	if !term.Visible() {
		t.Errorf("cursor became invisible after a second EnsureRenderLoop; writes=%q", term.writes)
	}

	// The next frame must not be needed to restore what was never hidden.
	engine.RenderNow()
	if !term.Visible() {
		t.Errorf("cursor invisible after a subsequent frame; writes=%q", term.writes)
	}
}
