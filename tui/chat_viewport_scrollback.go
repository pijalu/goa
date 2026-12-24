// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

// trimScrollbackToCap bounds the viewport's rendered transcript cache to roughly
// maxScrollbackLines rows (with a small batch hysteresis so eviction runs once
// per batch instead of per appended line).
//
// Only WHOLE leading entries that are already fully committed to terminal
// scrollback (above the compositor's watermark) and not live tool widgets are
// evicted: the user can never lose rows that are still on screen, terminal
// scrollback itself is never wiped, and the compositor re-bases its watermark and
// diff baseline by the exact number of removed rows so every remaining row maps
// to the same physical terminal line as before. This bounds in-memory canvas and
// entry retention without touching agent conversation history.
func (cv *ChatViewport) trimScrollbackToCap() {
	if cv.maxScrollbackLines <= 0 || cv.renderCache.lines == nil || cv.agentFilter != "" {
		return
	}
	wm := int(cv.scrollWatermark.Load())
	dropCount, droppedRows := cv.selectScrollbackEviction(wm)
	if dropCount == 0 || droppedRows == 0 {
		return
	}

	cv.entries = dropFront(cv.entries, dropCount)
	cv.renderCache.lines = dropFront(cv.renderCache.lines, droppedRows)
	pos := 0
	for i := range cv.entries {
		cv.entries[i].lineOffset = pos
		pos += len(cv.entries[i].renderedLines)
	}
	cv.sceneSnap = nil
	cv.generation++
	cv.SetScrollWatermark(max(0, wm-droppedRows))
	if cv.onTrimCommittedRows != nil {
		cv.onTrimCommittedRows(droppedRows)
	}
}

// selectScrollbackEviction chooses how many leading whole entries (and rows)
// can be evicted in one batch under the cap and hysteresis margin. It is pure
// with respect to viewport slices (callers drop the reported prefix).
func (cv *ChatViewport) selectScrollbackEviction(wm int) (dropCount, droppedRows int) {
	margin := max(cv.maxScrollbackLines/20, 16)
	totalLines := len(cv.renderCache.lines)
	if totalLines <= cv.maxScrollbackLines+margin {
		return 0, 0
	}
	offset := 0
	for i := range cv.entries {
		if totalLines-droppedRows <= cv.maxScrollbackLines {
			break
		}
		e := &cv.entries[i]
		if !cv.canEvictEntryForScrollback(e, offset, totalLines, wm) {
			break
		}
		cv.offscreenResynced.Delete(e.View)
		offset += len(e.renderedLines)
		droppedRows += len(e.renderedLines)
		dropCount++
	}
	return dropCount, droppedRows
}

func (cv *ChatViewport) canEvictEntryForScrollback(e *MessageEntry, offset, totalLines, wm int) bool {
	end := offset + len(e.renderedLines)
	if end > totalLines || cv.transcriptOrigin+end > wm {
		return false // past cache or not yet committed to terminal scrollback
	}
	if tc, ok := e.View.(*ToolExecutionComponent); ok && isLiveToolWidget(tc) {
		return false // never evict a live tool widget from under its invalidation hook
	}
	return true
}
