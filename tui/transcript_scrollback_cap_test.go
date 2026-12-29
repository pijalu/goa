// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"testing"
)

func newScrollbackCapEngine(t *testing.T, maxLines int) (*TUI, *ChatViewport) {
	t.Helper()
	term := &fakeTerminal{w: 100, h: 24}
	engine := NewTUI(term)
	cv := NewChatViewport()
	engine.AddChild(cv)
	ed := NewEditor()
	ed.SetTUI(engine)
	ed.SetFocused(true)
	engine.AddChild(ed)
	engine.SetFocus(ed)
	cv.SetMaxScrollbackLines(maxLines)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(engine.Stop)
	return engine, cv
}

func appendFixedEntry(cv *ChatViewport, id int, n int) {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("entry-%d-line-%d", id, i)
	}
	cv.Append(MessageEntry{
		Data: MessageData{Type: ConsoleInfoMessage, Text: lines[0]},
		View: &fixedLinesComponent{lines: lines},
	})
}

func countScrollbackWipes(engine *TUI) int {
	term := engine.terminal.(*fakeTerminal)
	term.mu.Lock()
	defer term.mu.Unlock()
	n := 0
	for _, w := range term.writes {
		n += strings.Count(w, "\x1b[3J")
	}
	return n
}

func bottomVisibleCanvasWindow(engine *TUI) string {
	buf := engine.compositor.Buffer()
	start := max(0, len(buf)-24)
	return strings.Join(buf[start:], "\n")
}

func assertEntryOffsetsAndCacheMatch(t *testing.T, cv *ChatViewport) {
	t.Helper()
	offset := 0
	for i := range cv.entries {
		e := &cv.entries[i]
		if e.lineOffset != offset {
			t.Fatalf("entry %d lineOffset = %d, want %d", i, e.lineOffset, offset)
		}
		if len(e.renderedLines) > 0 && cv.renderCache.lines[offset] != e.renderedLines[0] {
			t.Fatalf("entry %d renderCache mismatch at offset %d: %q != %q", i, offset, cv.renderCache.lines[offset], e.renderedLines[0])
		}
		offset += len(e.renderedLines)
	}
	if offset != len(cv.renderCache.lines) {
		t.Fatalf("sum of rendered lines = %d, want renderCache length %d", offset, len(cv.renderCache.lines))
	}
}

func assertCapEvictsCommittedRowsWithinHeadroom(t *testing.T, engine *TUI, cv *ChatViewport, maxLines int) {
	t.Helper()
	if wm := engine.compositor.ScrollWatermark(); wm == 0 {
		t.Fatalf("expected non-zero scrollback watermark after long transcript, got 0")
	}
	if cv.Len() == 100 {
		t.Fatalf("expected old committed entries to be evicted under cap %d, still have %d entries (%d lines)", maxLines, cv.Len(), cv.TotalHeight())
	}
	if cv.TotalHeight() > maxLines*2 {
		t.Fatalf("TotalHeight = %d exceeds expected bounded headroom (cap %d)", cv.TotalHeight(), maxLines)
	}
}

func assertLoweringCapPreservesVisibleWindow(t *testing.T, engine *TUI, cv *ChatViewport) {
	t.Helper()
	beforeVisible := bottomVisibleCanvasWindow(engine)
	heightBefore := cv.TotalHeight()

	cv.SetMaxScrollbackLines(200)
	engine.RenderNow()

	if cv.TotalHeight() >= heightBefore {
		t.Fatalf("expected extra eviction after lowering cap: height still %d", cv.TotalHeight())
	}
	if afterVisible := bottomVisibleCanvasWindow(engine); beforeVisible != afterVisible {
		t.Fatalf("evicting committed scrollback rows changed the visible window")
	}
}

func assertPostTrimAppendsConsistentAndNoWipe(t *testing.T, engine *TUI, cv *ChatViewport, wipesBefore int) {
	t.Helper()
	for batch := 0; batch < 5; batch++ {
		appendFixedEntry(cv, 1000+batch, 12)
		engine.RenderNow()
	}
	offset := 0
	for i := range cv.entries {
		if cv.entries[i].lineOffset != offset {
			t.Fatalf("after more appends entry %d lineOffset = %d, want %d", i, cv.entries[i].lineOffset, offset)
		}
		offset += len(cv.entries[i].renderedLines)
	}
	if offset != len(cv.renderCache.lines) {
		t.Fatalf("after more appends sum of lines = %d, want cache length %d", offset, len(cv.renderCache.lines))
	}
	if got := countScrollbackWipes(engine); got != wipesBefore {
		t.Fatalf("scrollback cap trim wiped terminal scrollback (%d -> %d CSI 3J sequences), must keep terminal scrollback intact", wipesBefore, got)
	}
	if wm := engine.compositor.ScrollWatermark(); wm < 0 || int(cv.scrollWatermark.Load()) != wm {
		t.Fatalf("viewport watermark %d out of sync with compositor watermark %d after trim", cv.scrollWatermark.Load(), wm)
	}
}

func TestChatViewportScrollbackCapEvictsCommittedRowsOnlyWithoutScreenChange(t *testing.T) {
	const maxLines = 400
	engine, cv := newScrollbackCapEngine(t, maxLines)

	for batch := 0; batch < 10; batch++ {
		for i := 0; i < 10; i++ {
			appendFixedEntry(cv, batch*10+i+1, 12)
		}
		engine.RenderNow()
	}

	assertCapEvictsCommittedRowsWithinHeadroom(t, engine, cv, maxLines)
	assertEntryOffsetsAndCacheMatch(t, cv)
	wipesBefore := countScrollbackWipes(engine)
	assertLoweringCapPreservesVisibleWindow(t, engine, cv)
	assertPostTrimAppendsConsistentAndNoWipe(t, engine, cv, wipesBefore)
}

func TestChatViewportScrollbackCapZeroMeansUnlimited(t *testing.T) {
	engine, cv := newScrollbackCapEngine(t, 0)
	for i := 1; i <= 150; i++ {
		appendFixedEntry(cv, i, 12)
	}
	engine.RenderNow()
	if cv.Len() != 150 {
		t.Fatalf("maxScrollbackLines=0 evicted entries: got Len()=%d, want 150", cv.Len())
	}
	if cv.TotalHeight() != 150*12 {
		t.Fatalf("TotalHeight = %d, want %d (unlimited)", cv.TotalHeight(), 150*12)
	}
}
