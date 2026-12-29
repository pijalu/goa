// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strconv"
	"strings"

	"github.com/pijalu/goa/internal/ansi"
)

// ExportBlocks implements BlockExporter. It walks the conversation (the
// Model) and describes each entry as a SceneBlock: the entry's own
// width-independent data plus the few view-derived facts a non-terminal
// renderer needs (tool identity/status/duration, collapse state).
//
// It runs on the commandLoop during buildScene — the same single-owner
// discipline as every other component read — so it needs no lock, and its
// cost on an unchanged generation is O(1): the previously exported slice is
// returned untouched. A fresh slice is built only after a model/view mutation,
// width change, warm pass or live tool-widget tick, and never mutated after
// publication (callers must treat the returned slice and its maps as read-only).
func (cv *ChatViewport) ExportBlocks() []SceneBlock {
	if cv.exportedBlocksFresh() {
		return cv.blocksSnap
	}
	out := make([]SceneBlock, 0, cv.Len())
	cv.ForEach(func(e MessageEntry) {
		out = append(out, sceneBlockForEntry(e, cv.lastRenderWidth))
	})
	if cv.blocksExportCacheable() {
		cv.blocksSnap = out
		cv.blocksSnapGen = cv.generation
		cv.blocksSnapWidth = cv.lastRenderWidth
		cv.blocksSnapValid = true
	} else {
		cv.blocksSnapValid = false
	}
	return out
}

// ExportBlocksAt exports SceneBlocks using the given logical render width
// for raw (Type < 0) fallback rendering instead of lastRenderWidth, which may
// never have been set on a headless engine. width <= 0 defaults to 80. Does
// not touch the width-keyed ExportBlocks cache.
func (cv *ChatViewport) ExportBlocksAt(width int) []SceneBlock {
	if width <= 0 {
		width = 80
	}
	out := make([]SceneBlock, 0, cv.Len())
	cv.ForEach(func(e MessageEntry) {
		out = append(out, sceneBlockForEntry(e, width))
	})
	return out
}

// exportedBlocksFresh reports whether cv.blocksSnap reflects current entry
// model/view state. Live running tool widgets (animation duration ticks) and
// in-progress warm passes update fields without bumping generation, so they
// bypass the cache and invalidate it until a cacheable export runs again.
func (cv *ChatViewport) exportedBlocksFresh() bool {
	return cv.blocksExportCacheable() && cv.blocksSnapValid &&
		cv.blocksSnapGen == cv.generation && cv.blocksSnapWidth == cv.lastRenderWidth
}

func (cv *ChatViewport) blocksExportCacheable() bool {
	return !cv.toolWidgetsDirty.Load() && cv.runningToolCount.Load() == 0
}

// sceneBlockForEntry converts one conversation entry into its block. The
// view contributes kind-specific metadata; the model contributes identity
// and text. Raw components render on demand when their per-entry line cache
// has not been warmed yet, so block text never depends on warm progress.
func sceneBlockForEntry(e MessageEntry, width int) SceneBlock {
	b := SceneBlock{
		ID:   e.Data.ID,
		Kind: blockKindFor(e.Data.Type),
		Text: e.Data.Text,
	}
	if e.Data.Type < 0 {
		// Raw components (clarify cards, goal markers) carry no Model
		// text: describe them by their rendered lines, stripped of SGR.
		lines := e.renderedLines
		if len(lines) == 0 && e.View != nil {
			w := width
			if w <= 0 {
				w = 80
			}
			lines = e.View.Render(w)
		}
		b.Text = strings.TrimRight(ansi.Strip(strings.Join(lines, "\n")), " \n")
	}
	applyViewMeta(&b, e.View)
	mergeModelMeta(&b, e.Data.Meta)
	markCompanion(&b, e.Data.Type)
	return b
}

// applyViewMeta adds the view-derived facts of the entry's widget, when its
// type is one the block plane describes.
func applyViewMeta(b *SceneBlock, v Component) {
	switch view := v.(type) {
	case *ToolExecutionComponent:
		b.Meta = map[string]string{
			"tool":     view.toolName,
			"args":     view.toolArgs,
			"status":   view.status.String(),
			"duration": view.duration,
			"expanded": boolMeta(view.effectiveExpanded()),
			// preview is the collapsed card's line count (tui.tools.preview_lines).
			// The page cannot guess it, and a card that previewed a different
			// number of lines than the terminal would read differently in each
			// (bugs.md B23).
			"preview": strconv.Itoa(view.effectivePreviewLines()),
		}
		b.Text = view.output
	case *thinkingBlock:
		setMeta(b, "expanded", boolMeta(view.expanded))
		if view.agentLabel != "" {
			setMeta(b, "agent", view.agentLabel)
		}
	}
}

// mergeModelMeta copies the entry's own metadata for keys the view did not
// already set.
func mergeModelMeta(b *SceneBlock, meta map[string]string) {
	for k, v := range meta {
		if _, held := b.Meta[k]; !held {
			setMeta(b, k, v)
		}
	}
}

// markCompanion tags companion output so a client can draw the purple gutter.
func markCompanion(b *SceneBlock, t ConsoleItemType) {
	if t == ConsoleCompanionMessage || t == ConsoleCompanionThinkingBlock {
		setMeta(b, "companion", "1")
	}
}

// setMeta lazily allocates the meta map, then sets one key.
func setMeta(b *SceneBlock, key, value string) {
	if b.Meta == nil {
		b.Meta = map[string]string{}
	}
	b.Meta[key] = value
}

// boolMeta renders a bool as the wire-friendly "1"/"0".
func boolMeta(v bool) string {
	if v {
		return "1"
	}
	return "0"
}
