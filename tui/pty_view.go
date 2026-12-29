// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/ansi"
)

// PTYView displays a PTY session's output in a scrollable overlay.
//
// Concurrency: the commandLoop is the sole owner of PTYView viewport state.
// pv.output is additionally guarded by pv.mu so read-only SnapshotText readers
// on native chat surfaces never race loop-side Refresh/Render updates.
type PTYView struct {
	Container

	mu         sync.Mutex
	sessionID  string
	mgr        *internal.PTYManager
	tui        *TUI
	output     []string
	width      int
	height     int
	autoScroll bool
	lastPoll   time.Time
	pollTicker *time.Ticker
	stopPoll   chan struct{}
}

// NewPTYView creates a PTY viewer for the given session.
func NewPTYView(mgr *internal.PTYManager, sessionID string) *PTYView {
	pv := &PTYView{
		sessionID:  sessionID,
		mgr:        mgr,
		autoScroll: true,
		lastPoll:   time.Now(),
		stopPoll:   make(chan struct{}),
	}
	pv.startPolling()
	return pv
}

// SetTUI stores the TUI reference used to schedule polls on the loop.
func (pv *PTYView) SetTUI(t *TUI) { pv.tui = t }

// startPolling begins polling the PTY for new output.
func (pv *PTYView) startPolling() {
	pv.pollTicker = time.NewTicker(200 * time.Millisecond)
	go func() {
		for {
			select {
			case <-pv.pollTicker.C:
				if pv.tui != nil {
					pv.tui.Apply(pv.Refresh)
				}
			case <-pv.stopPoll:
				pv.pollTicker.Stop()
				return
			}
		}
	}()
}

// Stop stops polling.
func (pv *PTYView) Stop() {
	select {
	case <-pv.stopPoll:
	default:
		close(pv.stopPoll)
	}
}

// Refresh pulls latest output from the PTY manager. Runs on the commandLoop
// (sole owner), so it takes no lock.
func (pv *PTYView) Refresh() {
	if pv.mgr == nil {
		return
	}
	output, err := pv.mgr.Read(pv.sessionID, 0)
	if err != nil {
		return
	}
	lines := strings.Split(output, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	pv.mu.Lock()
	pv.output = lines
	pv.mu.Unlock()
}

// SnapshotText returns a plain-text (ANSI-stripped) tail of the PTY output for
// read-only native surfaces. It reads fresh output from the PTY manager's
// mutex-guarded ring buffer when available so it never depends on renderLoop
// ticks, and never mutates pv.output. Capped to maxLines (default 200) and
// 64 KiB of UTF-8 text.
func (pv *PTYView) SnapshotText(maxLines int) string {
	if pv == nil {
		return ""
	}
	if maxLines <= 0 {
		maxLines = 200
	}
	if pv.mgr != nil {
		if output, err := pv.mgr.Read(pv.sessionID, 0); err == nil {
			return formatPTYPlainText(output, maxLines)
		}
	}
	pv.mu.Lock()
	cached := strings.Join(pv.output, "\n")
	pv.mu.Unlock()
	return formatPTYPlainText(cached, maxLines)
}

func formatPTYPlainText(raw string, maxLines int) string {
	if maxLines <= 0 {
		maxLines = 200
	}
	clean := ansi.Strip(raw)
	lines := strings.Split(clean, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	out := strings.Join(lines, "\n")
	const maxBytes = 64 << 10
	if len(out) > maxBytes {
		out = out[len(out)-maxBytes:]
		for len(out) > 0 && !utf8.RuneStart(out[0]) {
			out = out[1:]
		}
	}
	return out
}

// Render displays the PTY output as a scrollable overlay.
func (pv *PTYView) Render(width int) []string {
	if width <= 0 {
		return nil
	}
	pv.width = width
	height := pv.height
	pv.mu.Lock()
	output := append([]string(nil), pv.output...)
	pv.mu.Unlock()

	sessionID := pv.sessionID
	dim := ansi.Fg(TheTheme.ColorHex("system_msg"))
	title := fmt.Sprintf(" PTY Session: %s ", sessionID)
	border := ansi.Fg(TheTheme.ColorHex("border_focused"))
	sep := strings.Repeat(ansi.BoxHorizontal, width-len(title)-2)

	var lines []string
	// Top border with title
	lines = append(lines, padToWidth(border+ansi.BoxTopLeft+ansi.BoxHorizontal+title+sep+ansi.BoxHorizontal+ansi.BoxTopRight+ansi.Reset, width))

	// PTY output
	if len(output) > 0 {
		// Show last N lines that fit in height
		start := 0
		if len(output) > height-4 {
			start = len(output) - (height - 4)
		}
		for _, line := range output[start:] {
			clean := strings.TrimRight(line, "\r\n")
			lines = append(lines, padToWidth(dim+ansi.BoxVertical+" "+clean+ansi.Reset, width))
		}
	} else {
		lines = append(lines, padToWidth(dim+ansi.BoxVertical+" (waiting for output)"+ansi.Reset, width))
	}

	// Bottom border with controls
	status := "ctrl+c to close"
	lines = append(lines, padToWidth(border+ansi.BoxJunctionRight+" "+status+ansi.Reset, width))
	lines = append(lines, padToWidth(border+ansi.BoxBottomLeft+strings.Repeat(ansi.BoxHorizontal, width-2)+ansi.BoxBottomRight+ansi.Reset, width))

	return lines
}

// HandleInput processes keys for the PTY view.
func (pv *PTYView) HandleInput(data string) {
	if matchesKey(data, "ctrl+c") || matchesKey(data, KeyEscape) {
		pv.Stop()
	}
}

// Invalidate clears cached rendering state.
func (pv *PTYView) Invalidate() {
	pv.Container.Invalidate()
}

// SetPTYViewPort sets the viewport dimensions for the PTY viewer.
func (pv *PTYView) SetPTYViewPort(width, height int) {
	pv.width = width
	pv.height = height
}
