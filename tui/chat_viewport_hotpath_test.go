// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"testing"
)

func sameLineSlice(a, b []string) bool {
	return len(a) > 0 && &a[0] == &b[0]
}

func TestThinkingBlockRenderMemoizesFrame(t *testing.T) {
	m := newThinkingBlock("Some **bold** thinking content that is reasonably long for wrapping.")
	a := m.Render(60)
	b := m.Render(60)
	if !sameLineSlice(a, b) {
		t.Fatal("thinkingBlock re-rendered unchanged frame instead of reusing memoized slice")
	}

	m.SetTiming("1.25s", 42, 3)
	c := m.Render(60)
	if sameLineSlice(a, c) {
		t.Fatal("thinkingBlock returned stale frame after SetTiming")
	}
	if !strings.Contains(strings.Join(c, "\n"), "1.25s") || !strings.Contains(strings.Join(c, "\n"), "42 tok") {
		t.Fatalf("thinking header missing updated timing/token count: %q", strings.Join(c, "\n"))
	}

	// Field-level mutation without SetText must still invalidate via key comparison.
	m.expanded = false
	d := m.Render(60)
	if strings.Contains(strings.Join(d, "\n"), "bold") {
		t.Fatalf("collapsed thinking block still shows body: %q", strings.Join(d, "\n"))
	}
	m.expanded = true
	m.SetText("different text entirely")
	e := m.Render(60)
	if !strings.Contains(strings.Join(e, "\n"), "different text entirely") {
		t.Fatalf("thinking block stale after SetText: %q", strings.Join(e, "\n"))
	}
}

func TestSystemMessageRenderMemoizesFrame(t *testing.T) {
	m := newSystemMessage("Loaded session: prof_real_session (58800 events)")
	a := m.Render(80)
	b := m.Render(80)
	if !sameLineSlice(a, b) {
		t.Fatal("systemMessage re-rendered unchanged frame instead of reusing memoized slice")
	}
	m.SetText("Updated system text")
	c := m.Render(80)
	if sameLineSlice(a, c) {
		t.Fatal("systemMessage returned stale frame after SetText")
	}
	if !strings.Contains(strings.Join(c, "\n"), "Updated system text") {
		t.Fatalf("systemMessage stale text: %q", strings.Join(c, "\n"))
	}
	if w := m.Render(40); len(w) == 0 {
		t.Fatal("width change returned empty system message")
	}
}

func TestAddFlashMessageAvoidsSpuriousDirtyAndNoOps(t *testing.T) {
	cv := NewChatViewport()
	cv.SetMaxScrollbackLines(0)
	cv.AddSystemMessage("plain non-flash system note")
	cv.sceneLines(80) // settles dirty flags and frame cache

	lastIdx := len(cv.entries) - 1
	cv.AddFlashMessage("⚡ Notice: hello")
	// The preceding non-flash system message was kind-mismatched: it must NOT be dirtied.
	if cv.entries[lastIdx].dirty {
		t.Fatal("mismatched flash kind dirtied the preceding non-flash system entry")
	}

	// Settle again, then send the identical flash text twice.
	cv.sceneLines(80)
	genBefore := cv.Generation()
	countBefore := len(cv.entries)
	cv.AddFlashMessage("⚡ Notice: hello")
	if cv.Generation() != genBefore || len(cv.entries) != countBefore {
		t.Fatalf("identical duplicate flash mutated viewport: gen %d->%d count %d->%d", genBefore, cv.Generation(), countBefore, len(cv.entries))
	}
	if cv.entries[countBefore-1].dirty {
		t.Fatal("identical duplicate flash marked last entry dirty")
	}

	// Same kind with new text updates in place (no stacking).
	cv.AddFlashMessage("⚡ Notice: world")
	if len(cv.entries) != countBefore {
		t.Fatalf("same-kind flash stacked a new entry: count=%d want %d", len(cv.entries), countBefore)
	}
	if got := cv.entries[countBefore-1].Data.Text; got != "⚡ Notice: world" {
		t.Fatalf("same-kind flash did not update text in place: %q", got)
	}
}

func TestFlashKindDetection(t *testing.T) {
	cases := []struct{ in, want string }{
		{"⚡ Warn: disk full", "⚡ Warn"},
		{"⚡ Notice: hello", "⚡ Notice"},
		{"⚡NoColon", ""},
		{"plain: text", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := flashKind(tc.in); got != tc.want {
			t.Errorf("flashKind(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

type fixedLinesView struct {
	lines   []string
	renders int
}

func (v *fixedLinesView) Render(width int) []string {
	v.renders++
	return v.lines
}
func (v *fixedLinesView) HandleInput(string) {}
func (v *fixedLinesView) Invalidate()        {}

func TestChatViewportRebuildFromMiddlePreservesExactOffsets(t *testing.T) {
	cv := NewChatViewport()
	cv.SetMaxScrollbackLines(0)
	views := make([]*fixedLinesView, 120)
	for i := range views {
		views[i] = &fixedLinesView{lines: []string{fmt.Sprintf("row %d-a", i), fmt.Sprintf("row %d-b", i)}}
		cv.Append(MessageEntry{Data: MessageData{Type: ConsoleSystemMessage, Text: fmt.Sprint(i)}, View: views[i]})
	}
	cv.sceneLines(80)

	// Mutate a middle entry to grow its line count and mark several others dirty.
	views[40].lines = []string{"row 40 expanded 1", "row 40 expanded 2", "row 40 expanded 3", "row 40 expanded 4"}
	cv.MarkEntryDirty(cv.entries[40].Data.ID)
	cv.MarkEntryDirty(cv.entries[60].Data.ID)
	cv.MarkEntryDirty(cv.entries[100].Data.ID)
	for i := range views {
		views[i].renders = 0
	}

	got := cv.sceneLines(80)
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "row 40 expanded 4") || !strings.Contains(joined, "row 119-b") {
		t.Fatalf("rebuilt frame missing mutated/tail rows")
	}
	if views[10].renders != 0 {
		t.Fatalf("clean prefix view re-rendered %d times, want 0", views[10].renders)
	}

	// Verify every retained entry's lineOffset matches the exact sum of preceding renderedLines.
	offset := 0
	for i := range cv.entries {
		if cv.entries[i].lineOffset != offset {
			t.Fatalf("entry %d lineOffset=%d, want %d", i, cv.entries[i].lineOffset, offset)
		}
		offset += len(cv.entries[i].renderedLines)
	}
	if len(cv.renderCache.lines) != offset {
		t.Fatalf("renderCache length %d != sum of renderedLines %d", len(cv.renderCache.lines), offset)
	}
}

func TestRebuildFrameAvoidsPerDirtyIndexSliceAllocs(t *testing.T) {
	cv := NewChatViewport()
	cv.SetMaxScrollbackLines(0)
	for i := 0; i < 500; i++ {
		v := &fixedLinesView{lines: []string{"a", "b", "c"}}
		cv.Append(MessageEntry{Data: MessageData{Type: ConsoleSystemMessage}, View: v})
	}
	cv.sceneLines(80)
	allocs := testing.AllocsPerRun(200, func() {
		for i := 100; i < 250; i++ {
			cv.entries[i].dirty = true
		}
		cv.rebuildFrame(80)
	})
	if allocs > 2.0 {
		t.Fatalf("rebuildFrame allocated %.1f times per call, want <= 2", allocs)
	}
}
