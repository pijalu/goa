// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"sync"
	"time"

	"github.com/pijalu/goa/internal/ansi"
)

// flashLineTTL is how long a transient flash stays in pinned bottom chrome
// before auto-clearing. The same flash is also recorded in chat history (and
// rendered on WebUI chat blocks), so the banner is an unmissable live indicator
// rather than the sole record of the notice.
const flashLineTTL = 5 * time.Second

// FlashLine is a one-row pinned bottom-chrome banner for transient flash
// notices. Unlike ChatViewport flash entries — which sit at the bottom of the
// transcript and are covered by any selector overlay anchored above pinned
// chrome (placeOverlays clamps overlays to transcriptRows, never bottom
// chrome) — FlashLine renders inside the chrome band where overlays can never
// paint. It renders zero rows while idle so normal chrome height is unchanged,
// and never touches StatusMsg or the spinner. Safe to call from any goroutine:
// fields are guarded by mu and timer callbacks only call RequestRender after
// releasing mu.
type FlashLine struct {
	mu        sync.Mutex
	text      string
	expiresAt time.Time
	timer     *time.Timer
	gen       uint64
	tui       *TUI
	now       func() time.Time // test seam (nil = time.Now)
	ttl       time.Duration    // test seam (<= 0 = flashLineTTL)
}

// NewFlashLine creates an idle (zero-row) flash banner.
func NewFlashLine() *FlashLine { return &FlashLine{} }

// SetTUI attaches the engine used to request repaints on Show/Clear/expiry.
func (s *FlashLine) SetTUI(t *TUI) {
	s.mu.Lock()
	s.tui = t
	s.mu.Unlock()
}

func (s *FlashLine) clockNowLocked() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *FlashLine) ttlLocked() time.Duration {
	if s.ttl > 0 {
		return s.ttl
	}
	return flashLineTTL
}

func cleanFlashLineText(text string) string {
	clean := ansi.ExpandTabs(ansi.Strip(text), ansi.TabWidth)
	// Flatten line breaks so one flash is exactly one canvas row (CR/LF would
	// move the hardware cursor and corrupt row painting).
	repl := strings.NewReplacer("\r", " ", "\n", " ")
	return strings.TrimSpace(repl.Replace(clean))
}

// Show displays text for the flash TTL (replacing any previous flash) and
// requests a render. Empty/whitespace-only text clears the banner.
func (s *FlashLine) Show(text string) {
	clean := cleanFlashLineText(text)
	if clean == "" {
		s.Clear()
		return
	}
	s.mu.Lock()
	ttl := s.ttlLocked()
	s.text = clean
	s.expiresAt = s.clockNowLocked().Add(ttl)
	s.gen++
	if s.timer != nil {
		s.timer.Stop()
	}
	gen := s.gen
	s.timer = time.AfterFunc(ttl, func() { s.expire(gen) })
	t := s.tui
	s.mu.Unlock()
	if t != nil {
		t.RequestRender()
	}
}

// Clear removes the banner immediately and requests a render if anything was
// shown.
func (s *FlashLine) Clear() {
	s.mu.Lock()
	had := s.text != ""
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.text = ""
	s.expiresAt = time.Time{}
	s.gen++
	t := s.tui
	s.mu.Unlock()
	if had && t != nil {
		t.RequestRender()
	}
}

// expire runs from the timer goroutine; stale timers superseded by a newer
// Show/Clear are ignored via the generation check.
func (s *FlashLine) expire(gen uint64) {
	s.mu.Lock()
	if gen != s.gen || s.text == "" {
		s.mu.Unlock()
		return
	}
	s.text = ""
	s.expiresAt = time.Time{}
	s.timer = nil
	t := s.tui
	s.mu.Unlock()
	if t != nil {
		t.RequestRender()
	}
}

// Render returns nil (zero chrome rows) while idle or expired, and one
// width-bounded row while a flash is active.
func (s *FlashLine) Render(width int) []string {
	if width <= 0 {
		return nil
	}
	s.mu.Lock()
	if s.text == "" || !s.clockNowLocked().Before(s.expiresAt) {
		s.mu.Unlock()
		return nil
	}
	text := s.text
	s.mu.Unlock()
	line := " " + truncateToWidth(text, width-1, "…")
	return []string{padToWidth(line, width)}
}

// HandleInput is a no-op: the banner is informational only.
func (s *FlashLine) HandleInput(string) {}

// Invalidate is a no-op: the banner caches nothing.
func (s *FlashLine) Invalidate() {}
