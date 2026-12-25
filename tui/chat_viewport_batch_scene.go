// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

// buildSnapshotScene builds a Scene for buildSnapshot. During batch preview
// (before warm completes), the chat viewport exposes a tail window of the warm
// frame cache while warm is in progress instead of cold-rebuilding every
// unwarmed entry on the command loop. Drain snapshots also use a tail window
// when the terminal consumes no cell scrollback (blocks-only WebUI), because
// pushing slices is skipped there and a single window commit must not
// cold-render the entire unwarmed transcript on the command loop. Terminals
// that do push scrollback drain slices keep full incremental sceneLines so
// every pushed slice comes from a complete, current frame cache.
func (t *TUI) buildSnapshotScene(w, h int) *Scene {
	if !t.tailWindowedBatchSnapshot() {
		return t.buildScene(w, h)
	}
	cv := t.findChatViewport()
	if cv == nil || cv.AgentFilter() != "" {
		return t.buildScene(w, h)
	}
	cv.batchSceneMode = true
	cv.batchSceneTermH = h
	cv.bandOnlySceneMode = t.previewBlocksDeferred()
	defer func() {
		cv.batchSceneMode = false
		cv.bandOnlySceneMode = false
	}()
	return t.buildScene(w, h)
}

func (t *TUI) tailWindowedBatchSnapshot() bool {
	mode := t.batchFrameMode.Load()
	if mode == batchModePreview {
		return true
	}
	return mode == batchModeDrain && !t.scrollbackDrainNeeded()
}

// batchWarmPrefixTailLines returns an owned copy of the bottom window of the
// current warm prefix (renderCache.lines). Preview/window-commit frames only
// paint canvas rows near the bottom window (windowH <= terminal height), so
// keeping the last max(1, termH) rows covers every transcript row they read
// while TotalHeight() (len(renderCache.lines)) keeps buildBaseLayers placing
// the tail at its exact canvas position.
func (cv *ChatViewport) batchWarmPrefixTailLines() []string {
	winH := cv.batchSceneTermH
	if winH < 1 {
		winH = 24
	}
	if cv.bandOnlySceneMode {
		return cv.bandOnlyPreviewLines(winH)
	}
	cv.sceneSnap = nil
	lines := cv.renderCache.lines
	if len(lines) == 0 {
		return cv.coldTailPreviewLines(winH)
	}
	wIdx := max(0, len(lines)-winH)
	tail := lines[wIdx:]
	out := make([]string, len(tail))
	copy(out, tail)
	return out
}

// bandOnlyPreviewLines returns window-height lines for band-only preview
// snapshots without cold-rendering any tail entries. The band-only preview
// compositor paints only [chromeStart, canvasLen), so transcript layer content
// is never read — only its canvas height matters for placing chrome layers.
// renderCache.lines (TotalHeight) is left untouched so warm starts from entry 0.
func (cv *ChatViewport) bandOnlyPreviewLines(winH int) []string {
	cv.sceneSnap = nil
	out := make([]string, winH)
	lines := cv.renderCache.lines
	if len(lines) > 0 {
		copy(out, lines[max(0, len(lines)-winH):])
	}
	return out
}

// coldTailPreviewLines renders only the last few entries when no warm prefix
// exists yet, leaving renderCache.lines (and TotalHeight) untouched so a warm
// pass still builds the full frame cache from entry 0 and TotalHeight stays 0
// until warm actually populates it. At most 8 entries render per snapshot.
func (cv *ChatViewport) coldTailPreviewLines(winH int) []string {
	n := len(cv.entries)
	if n == 0 {
		return nil
	}
	count := min(8, max(4, winH/4))
	first := max(0, n-count)
	width := cv.lastRenderWidth
	if width <= 0 {
		width = 80
	}
	var lines []string
	for i := first; i < n; i++ {
		e := &cv.entries[i]
		rendered := e.renderedLines
		if len(rendered) == 0 || e.dirty || e.renderedWidth != width {
			if e.View == nil {
				continue
			}
			rendered = sanitizeCursorMarkerLines(e.View.Render(width))
			e.renderedLines = rendered
			e.renderedWidth = width
			e.dirty = false
		}
		lines = append(lines, rendered...)
	}
	if len(lines) > winH {
		lines = lines[len(lines)-winH:]
	}
	out := make([]string, len(lines))
	copy(out, lines)
	return out
}
