// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
)

func extractCursorMarker(scene *Scene) {
	// Every layer's marker must be removed before composition, even when an
	// overlay owns the cursor (or hides it): otherwise the base editor's marker
	// survives into canvas rows underneath an overlay and leaks to terminals.
	defer stripAllCursorMarkers(scene.Layers)
	canvasHeight := max(1, baseCanvasHeight(scene.Layers))
	canvasHeight = scene.screenPaddedHeight(canvasHeight)
	if row, col, found := findOverlayCursor(scene.Layers, scene.mapping(canvasHeight)); found {
		scene.Cursor = &CursorPos{Row: row, Col: col}
		return
	}
	if scene.OverlayCapturesInput {
		// Capturing overlay is open and has no cursor of its own: hide the
		// cursor so it does not leak through from the underlying editor.
		return
	}
	if row, col, found := findCursorInLayers(scene.Layers, LayerBase, 0); found {
		scene.Cursor = &CursorPos{Row: row, Col: col}
	}
}

// findOverlayCursor locates a cursor after applying the same clipping and
// screen-to-canvas placement that placeOverlays uses. In particular, pinned
// bottom chrome can move a selector upward from its requested Rect.Y.
func findOverlayCursor(layers []Layer, m windowMapping) (int, int, bool) {
	for li := len(layers) - 1; li >= 0; li-- {
		l := &layers[li]
		if l.Kind != LayerOverlay {
			continue
		}
		rect := overlayCanvasRect(l.Rect, len(l.Content), m)
		placed := *l
		placed.Content = l.Content[:rect.H]
		if row, col, found := findCursorInLayer(&placed, rect.Y); found {
			return row, col, true
		}
	}
	return 0, 0, false
}

// findCursorInLayers scans layers of the given kind from top to bottom and
// returns the cursor position if a CURSOR_MARKER is found.
func findCursorInLayers(layers []Layer, kind LayerKind, yOffset int) (int, int, bool) {
	for li := len(layers) - 1; li >= 0; li-- {
		l := &layers[li]
		if l.Kind != kind {
			continue
		}
		rowOffset := yOffset + l.Rect.Y
		if row, col, found := findCursorInLayer(l, rowOffset); found {
			return row, col, true
		}
	}
	return 0, 0, false
}

// stripAllCursorMarkers strips CURSOR_MARKER from every layer's lines using
// copy-on-write: layers are read-only unless a marker is actually present, so a
// cached viewport frame snapshot can safely be shared across Scene values
// without in-place slice writes racing another goroutine's reader.
func stripAllCursorMarkers(layers []Layer) {
	for li := range layers {
		if layers[li].cursorClean {
			continue
		}
		content := layers[li].Content
		var next []string
		for ri, line := range content {
			if strings.Contains(line, CURSOR_MARKER) {
				if next == nil {
					next = append([]string(nil), content...)
				}
				next[ri] = strings.ReplaceAll(line, CURSOR_MARKER, "")
			}
		}
		if next != nil {
			layers[li].Content = next
		}
	}
}

func findCursorInLayer(l *Layer, rowOffset int) (int, int, bool) {
	for ri := len(l.Content) - 1; ri >= 0; ri-- {
		line := l.Content[ri]
		idx := strings.Index(line, CURSOR_MARKER)
		if idx < 0 {
			continue
		}
		before := line[:idx]
		col := visibleWidth(before)
		next := append([]string(nil), l.Content...)
		next[ri] = before + line[idx+len(CURSOR_MARKER):]
		l.Content = next
		return rowOffset + ri, col, true
	}
	return 0, 0, false
}

// componentLayerName returns a short semantic name for a component, used to
// label layers in the AgentView so AI tooling can identify screen regions.
func componentLayerName(c Component) string {
	name := fmt.Sprintf("%T", c)
	name = strings.TrimPrefix(name, "*")
	name = strings.TrimPrefix(name, "tui.")
	return name
}

// clampOverlayHeight clamps an overlay's requested height to the terminal.
func clampOverlayHeight(requested, termH int) int {
	if requested > termH {
		return termH
	}
	if requested < 1 {
		return 1
	}
	return requested
}

// overlayStartRow computes the viewport-relative top row for an overlay.
func overlayStartRow(opts OverlayOptions, height, termH int) int {
	var startRow int
	if opts.Center {
		startRow = (termH - height) / 2
	} else {
		startRow = termH - height - opts.BottomOffset
	}
	if startRow < 0 {
		return 0
	}
	return startRow
}
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// max returns the larger of two integers.
func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
