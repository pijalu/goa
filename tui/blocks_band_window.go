// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
)

// BlocksBandExtra reports how many screen rows above the visible chrome band a
// blocks-only terminal paints as part of its bottom band window: the input-
// capturing overlay window when one is up, otherwise only non-capturing overlays
// seated on the band (the slash autocomplete popup) — never the transcript above
// them. It is the single source of band geometry shared by the compositor's
// band-window paint and VirtualTerminal's frame.Chrome and band patch window, so
// a row painted at screen row r always lands inside the band window the browser
// displays (and ChromeHeight + BlocksBandExtra equals the window row count).
func (s *Scene) BlocksBandExtra() int {
	if s == nil {
		return 0
	}
	height := s.TerminalH
	if height < 1 {
		height = 24
	}
	baseLen := max(1, baseCanvasHeight(s.Layers))
	chromeH := max(0, s.ChromeHeight)
	chromeM := newWindowMapping(baseLen, height, chromeH, s.ScrollTop)
	ovM := newWindowMapping(s.screenPaddedHeight(baseLen), height, chromeH, s.ScrollTop)
	return chromeM.windowH - s.bandWindowStart(chromeM.windowH, ovM)
}

// bandWindowStart returns the 0-indexed screen row where the bottom band window
// begins. While an input-capturing overlay owns the screen, bandStart is the
// first placed screen row of any overlay (falling back to windowH when none).
// Otherwise only non-capturing overlays reaching the chrome band (bottom at or
// below windowH) extend the band above the chrome; floating passive overlays
// higher on screen are not part of the band.
func (s *Scene) bandWindowStart(windowH int, ovM windowMapping) int {
	bandStart := windowH
	for _, l := range s.Layers {
		if l.Kind != LayerOverlay {
			continue
		}
		if !s.OverlayCapturesInput && (l.CapturesInput || l.Rect.Y+l.Rect.H < windowH) {
			continue
		}
		pr := overlayCanvasRect(l.Rect, len(l.Content), ovM)
		if pr.H <= 0 {
			continue
		}
		if sy := min(max(0, pr.Y-ovM.top), windowH); sy < bandStart {
			bandStart = sy
		}
	}
	return bandStart
}

// renderBlocksBandWindow paints only the bottom band window (input-capturing
// overlay window when present, otherwise non-capturing overlays seated on the
// band, plus the pinned chrome band) into terminal cells on blocks-only
// terminals, blanking rows above the band window so neither transcript rows nor
// closed overlay rows linger in the cell grid. Transcript rows are never
// materialized: blocks clients render history from Scene blocks. It leaves
// clearRequested and scrollTop untouched and never establishes prevPreviewValid,
// bandPrevValid or prevLines baselines, so a later full-window Render or commit
// starts clean.
func (c *Compositor) renderBlocksBandWindow(scene *Scene) {
	width, height := scene.TerminalW, scene.TerminalH
	if width < 1 {
		width = 80
	}
	if height < 1 {
		height = 24
	}
	scene.TerminalW = width
	scene.TerminalH = height

	c.mu.Lock()
	defer c.mu.Unlock()
	c.prevPreviewValid = false
	c.bandPrevValid = false
	if scene.ClearGen != c.clearGen {
		return
	}
	c.classifyFrame(scene, width, height)
	scene.ScrollTop = c.scrollTop

	baseLen := max(1, baseCanvasHeight(scene.Layers))
	chromeH := max(scene.ChromeHeight, 0)
	chromeM := newWindowMapping(baseLen, height, chromeH, c.scrollTop)
	ovM := newWindowMapping(scene.screenPaddedHeight(baseLen), height, chromeH, c.scrollTop)
	bandStart := scene.bandWindowStart(chromeM.windowH, ovM)

	win := c.bandWindowLines(scene, chromeM, ovM, baseLen, bandStart, width, height)
	cRow, cCol, present := bandWindowCursor(scene, chromeM, ovM, baseLen, width, height)
	diffable := c.bandWinValid && c.bandWinW == width && c.bandWinH == height
	cursorMoved := c.bandWindowCursorMoved(cRow, cCol, present)
	if !bandWindowRowsChanged(c.bandWinRows, win, diffable) && !cursorMoved {
		return
	}

	buf := &c.batchBuf
	buf.Reset()
	buf.WriteString("\x1b[?2026h")
	c.resetScrollRegion(buf)
	c.writeBandWindowRows(buf, win, diffable, width)
	c.appendBandWindowCursor(buf, cRow, cCol, present)
	buf.WriteString("\x1b[?2026l")
	_, _ = c.writeFrame(buf)

	// Record the baseline AFTER writeFrame (writeFrame invalidates bandWinValid
	// for every other paint path).
	c.bandWinRows = storeBandWinRows(c.bandWinRows, win)
	c.bandWinW, c.bandWinH = width, height
	c.bandWinValid = true
	c.bandWinCursorR, c.bandWinCursorC = cRow, cCol
	c.prevLines = nil
}

// bandWindowLines assembles the full screen-row content for one band-window
// frame: blank rows above bandStart, Z-ordered overlay lines in
// [bandStart, windowH) over blank filler (never transcript rows), and chrome
// base rows pinned to [windowH, height).
func (c *Compositor) bandWindowLines(scene *Scene, chromeM, ovM windowMapping, baseLen, bandStart, width, height int) []string {
	win := make([]string, height)
	windowH := chromeM.windowH
	placeBandOverlays(win, scene.Layers, bandStart, windowH, width, ovM, scene.OverlayCapturesInput)

	canvas := canvasScratch(c.batchCanvas, baseLen)
	c.batchCanvas = canvas
	fillChromeBand(canvas, scene, chromeM, width)
	for sr := windowH; sr < height; sr++ {
		win[sr] = bandCanvasRow(canvas, chromeM, sr)
	}
	return win
}

// placeBandOverlays composites overlays onto win's band window [bandStart,
// windowH) using the exact same overlayCanvasRect placement and whole-row
// replacement as placeLayer/placeOverlays, in stable Z order. When
// includeCapturing is false (no input-capturing overlay owns the screen),
// input-capturing layers are skipped.
func placeBandOverlays(win []string, layers []Layer, bandStart, windowH, width int, ovM windowMapping, includeCapturing bool) {
	for _, l := range overlaysOf(layers) {
		if l.CapturesInput && !includeCapturing {
			continue
		}
		pr := overlayCanvasRect(l.Rect, len(l.Content), ovM)
		if pr.H <= 0 {
			continue
		}
		placed := l
		placed.Rect = Rect{X: pr.X, Y: pr.Y - ovM.top, W: pr.W, H: pr.H}
		placed.Content = l.Content[:pr.H]
		placeLayer(win, placed, width, bandStart, windowH)
	}
	applyLineResets(win, bandStart, windowH)
}

// bandWindowCursor maps Scene.Cursor to its 1-indexed screen row and column on
// the screen bandWindowLines produces. Base editor cursors are unpadded canvas
// rows inside the chrome band (pinned via chromeM, independent of overlay-only
// screen padding); other cursor rows follow the overlay linear mapping.
func bandWindowCursor(scene *Scene, chromeM, ovM windowMapping, baseLen, width, height int) (int, int, bool) {
	if scene.Cursor == nil {
		return 0, 0, false
	}
	col := max(0, scene.Cursor.Col)
	if width > 0 && col >= width {
		col = width - 1
	}
	row := scene.Cursor.Row
	screenRow := row - ovM.top + 1
	if row >= chromeM.chromeStart && row < baseLen {
		screenRow = chromeM.windowH + (row - chromeM.chromeStart) + 1
	}
	return clampRow(screenRow, height), col, true
}

func (c *Compositor) bandWindowCursorMoved(row, col int, present bool) bool {
	if !present {
		return c.cursorVisible
	}
	return !c.cursorVisible || row != c.bandWinCursorR || col != c.bandWinCursorC
}

func (c *Compositor) appendBandWindowCursor(buf *strings.Builder, row, col int, present bool) {
	if !present {
		if c.cursorVisible {
			buf.WriteString("\x1b[?25l")
			c.cursorVisible = false
		}
		return
	}
	buf.WriteString(fmt.Sprintf("\x1b[%d;%dH", row, col+1))
	if !c.cursorVisible {
		buf.WriteString("\x1b[?25h")
		c.cursorVisible = true
	}
}

func bandWindowRowsChanged(prev, cur []string, diffable bool) bool {
	if !diffable || len(prev) != len(cur) {
		return true
	}
	for sr := range cur {
		if prev[sr] != cur[sr] {
			return true
		}
	}
	return false
}

func (c *Compositor) writeBandWindowRows(buf *strings.Builder, win []string, diffable bool, width int) {
	prev := c.bandWinRows
	for sr, line := range win {
		if diffable && prev[sr] == line {
			continue
		}
		buf.WriteString(fmt.Sprintf("\x1b[%d;1H\x1b[2K", sr+1))
		writeRowText(buf, line, width)
	}
}

func storeBandWinRows(dst, win []string) []string {
	if cap(dst) < len(win) {
		dst = make([]string, len(win))
	} else {
		dst = dst[:len(win)]
	}
	copy(dst, win)
	return dst
}
