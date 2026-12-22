// SPDX-License-Identifier: GPL-3.0-or-later

package tui

import (
	"strings"
	"testing"
)

func assertNoCursorMarker(t *testing.T, scene *Scene) {
	t.Helper()
	for li, l := range scene.Layers {
		for ri, line := range l.Content {
			if strings.Contains(line, CURSOR_MARKER) {
				t.Errorf("layer %d row %d still contains CURSOR_MARKER: %q", li, ri, line)
			}
		}
	}
}

func TestExtractCursorMarker_StripsAllLayersWhenOverlayHasCursor(t *testing.T) {
	baseContent := []string{"header", "prompt " + CURSOR_MARKER + "  ", "second " + CURSOR_MARKER}
	overlayContent := []string{"title", "search> " + CURSOR_MARKER, "item"}
	scene := &Scene{
		TerminalW: 40, TerminalH: 10, ChromeHeight: 3, OverlayCapturesInput: true,
		Layers: []Layer{
			{Kind: LayerBase, Rect: Rect{X: 0, Y: 0, W: 40, H: 3}, Content: baseContent},
			{Kind: LayerOverlay, CapturesInput: true, Rect: Rect{X: 0, Y: 5, W: 30, H: 3}, Content: overlayContent},
		},
	}

	extractCursorMarker(scene)

	if scene.Cursor == nil || scene.Cursor.Col != 8 {
		t.Fatalf("expected overlay cursor (col 8 for 'search> '), got %+v", scene.Cursor)
	}
	assertNoCursorMarker(t, scene)
}

func TestExtractCursorMarker_StripsBaseMarkerWhenCapturingOverlayHasNoCursor(t *testing.T) {
	scene := &Scene{
		TerminalW: 40, TerminalH: 10, ChromeHeight: 3, OverlayCapturesInput: true,
		Layers: []Layer{
			{Kind: LayerBase, Rect: Rect{X: 0, Y: 0, W: 40, H: 3}, Content: []string{"a", "editor" + CURSOR_MARKER + "xyz", "c"}},
			{Kind: LayerOverlay, CapturesInput: true, Rect: Rect{X: 0, Y: 4, W: 30, H: 2}, Content: []string{"dialog", "option"}},
		},
	}

	extractCursorMarker(scene)

	if scene.Cursor != nil {
		t.Fatalf("cursor must stay hidden under cursorless capturing overlay, got %+v", scene.Cursor)
	}
	assertNoCursorMarker(t, scene)
}
