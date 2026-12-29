// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"
)

func TestEditorLayoutCachesWrapChunksUntilBufferChanges(t *testing.T) {
	e := NewEditor()
	e.SetText(strings.Repeat("word word word ", 40))
	_ = e.computeLayout(60)

	allocs := testing.AllocsPerRun(50, func() {
		_ = e.computeLayout(60)
	})
	if allocs > 2.0 {
		t.Errorf("Editor.computeLayout allocated %.2f objects per unchanged call, want <= 2", allocs)
	}

	// Cache must invalidate on text and width changes, producing the exact
	// wrapChunks of the current buffer.
	for _, width := range []int{60, 45, 60, 100} {
		e.SetText("short text now")
		got := e.computeLayout(width)
		fullText := e.prompt + string(e.buf)
		want := wrapChunks(fullText, width)
		if len(got.chunks) != len(want) {
			t.Fatalf("computeLayout(%d) chunks len = %d, want %d", width, len(got.chunks), len(want))
		}
		for i := range want {
			if got.chunks[i] != want[i] {
				t.Fatalf("computeLayout(%d) chunk[%d] = %+v, want %+v", width, i, got.chunks[i], want[i])
			}
		}
		wantVis, wantOff := cursorChunk(want, fullText, len(e.prompt)+e.pos)
		if got.cursorVisLine != wantVis || got.cursorOffset != wantOff {
			t.Fatalf("computeLayout(%d) cursor = (%d,%d), want (%d,%d)", width, got.cursorVisLine, got.cursorOffset, wantVis, wantOff)
		}
	}
}

func assertCacheMatchesFullRebuild(t *testing.T, cv *ChatViewport, width int) {
	t.Helper()
	if cv.renderCache.lines == nil {
		t.Fatal("renderCache.lines was nilled instead of patched in place")
	}
	gotLines := append([]string(nil), cv.renderCache.lines...)
	gotOffsets := make([]int, len(cv.entries))
	for i := range cv.entries {
		gotOffsets[i] = cv.entries[i].lineOffset
	}
	cv.fullRebuild(width)
	if strings.Join(gotLines, "\n") != strings.Join(cv.renderCache.lines, "\n") || len(gotLines) != len(cv.renderCache.lines) {
		t.Fatalf("patched renderCache.lines differs from fullRebuild (len %d vs %d)", len(gotLines), len(cv.renderCache.lines))
	}
	for i := range cv.entries {
		if gotOffsets[i] != cv.entries[i].lineOffset {
			t.Fatalf("entry %d lineOffset after patch = %d, fullRebuild = %d", i, gotOffsets[i], cv.entries[i].lineOffset)
		}
	}
}

func TestLiveToolHeightChangePatchesFrameCacheWithoutFullInvalidation(t *testing.T) {
	cv := NewChatViewport()
	cv.AddUserMessage("first user prompt")
	tc := cv.AddToolExecution("bash", `{"command":"echo hi"}`)
	toolIdx := len(cv.entries) - 1
	tc.SetExpanded(true)
	tc.SetStatus(ToolRunning)
	tc.SetOutput("line-a\nline-b\n")
	for i := 0; i < 8; i++ {
		cv.AddUserMessage(strings.Repeat("tail message body ", 6))
	}

	cv.fullRebuild(80)

	// Grow output so the live widget's rendered height increases.
	tc.SetOutput(strings.Repeat("growing line of tool output\n", 20))
	cv.updateEntryInCache(toolIdx, 80)
	assertCacheMatchesFullRebuild(t, cv, 80)

	// Shrink output back to fewer lines than before.
	tc.SetOutput("tiny")
	cv.updateEntryInCache(toolIdx, 80)
	assertCacheMatchesFullRebuild(t, cv, 80)
}
