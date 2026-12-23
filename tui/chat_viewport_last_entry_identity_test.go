// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/ansi"
)

func renderChatPlain(cv *ChatViewport, width int) string {
	return ansi.Strip(strings.Join(cv.Render(width), "\n"))
}

func testLastEntryOnEmptyViewport(t *testing.T) {
	cv := NewChatViewport()
	if cv.LastEntry() != nil {
		t.Fatal("LastEntry on empty viewport must return nil")
	}
	if cv.IsLastEntry(&MessageEntry{}) || cv.IsLastEntry(nil) {
		t.Fatal("IsLastEntry must be false on empty viewport and for nil entry")
	}
	if cv.IsLastView(nil) {
		t.Fatal("IsLastView(nil) must be false")
	}
}

func testLastEntryAndViewIdentity(t *testing.T) {
	cv := NewChatViewport()
	tb := cv.AddAgentThinkingBlock("coder", "first block body", true)
	msgView := cv.AddAgentContent("reviewer", "second block body")

	last := cv.LastEntry()
	if last == nil || last != &cv.entries[cv.Len()-1] {
		t.Fatalf("LastEntry must return pointer to final entry slot, got %p", last)
	}
	if cv.IsLastEntry(&cv.entries[0]) {
		t.Fatal("first entry is not last when two entries exist")
	}
	if !cv.IsLastEntry(last) {
		t.Fatal("LastEntry pointer must satisfy IsLastEntry")
	}
	if cv.IsLastView(nil) {
		t.Fatal("IsLastView(nil) must be false on non-empty viewport")
	}
	if cv.IsLastView(tb) {
		t.Fatal("first block's view must not be last view after second block appended")
	}
	if !cv.IsLastView(msgView) {
		t.Fatal("second block's view must satisfy IsLastView")
	}

	// Appending a tool widget below makes the previous tail non-last in O(1).
	tc := cv.AddAgentToolExecution("reviewer", "bash", `{"command":"ls"}`)
	if cv.IsLastView(msgView) || cv.IsLastView(tb) {
		t.Fatal("tool append below must displace previous IsLastView")
	}
	if !cv.IsLastView(tc) {
		t.Fatal("appended tool widget view must be IsLastView")
	}
}

func testIsLastEntrySurvivesSliceReallocation(t *testing.T) {
	cv := NewChatViewport()
	cv.AddAgentThinkingBlock("coder", "anchor", true)
	stalePtr := cv.LastEntry() // pointer into old backing array

	// Force many appends so the []MessageEntry backing array reallocates.
	for i := 0; i < 64; i++ {
		cv.AddSystemMessage("filler row")
	}
	if cv.IsLastEntry(stalePtr) {
		t.Fatal("stale pre-reallocation entry pointer must never match last entry")
	}
	gen := cv.Generation()
	if cv.UpdateLastAgentThinking(stalePtr, "coder", "must not apply") {
		t.Fatal("update with stale entry pointer must return false")
	}
	if cv.Generation() != gen {
		t.Fatal("failed stale update must not bump generation")
	}
}

func testUpdateLastAgentThinkingIdentity(t *testing.T) {
	cv := NewChatViewport()
	if cv.UpdateLastAgentThinking(nil, "coder", "x") {
		t.Fatal("nil entry update must return false")
	}
	tb := cv.AddAgentThinkingBlock("coder", "original thinking body", true)
	earlier := &cv.entries[0]

	// Buried by a non-agent row: must refuse even with matching label.
	cv.AddToolResult("tool output below")
	buriedSnap := cv.Snapshot()
	gen := cv.Generation()
	if cv.UpdateLastAgentThinking(earlier, "coder", "must not overwrite buried") {
		t.Fatal("buried entry update must return false")
	}
	if cv.Generation() != gen || cv.Snapshot()[0].Text != buriedSnap[0].Text || tb.text != "original thinking body" {
		t.Fatal("failed buried update must not mutate Model, View, or generation")
	}

	// Remove tool row by replacing scenario: fresh last-entry block, update by
	// identity even when the label argument differs from Meta["agent"].
	cv2 := NewChatViewport()
	tb2 := cv2.AddAgentThinkingBlock("coder", "before update", true)
	cv2.AddSystemMessage("second row")
	_ = cv2.Render(120) // pre-warm render cache at width 120
	// Remove the second row so thinking block is last, then re-render.
	cv2.RemoveLast(nil)
	_ = cv2.Render(120)
	e := cv2.LastEntry()
	gen2 := cv2.Generation()
	if !cv2.UpdateLastAgentThinking(e, "unrelated-label-argument", "after update") {
		t.Fatal("last entry thinking update must succeed")
	}
	if cv2.Generation() != gen2+1 || !e.dirty {
		t.Fatalf("expected generation+1 (%d -> %d) and dirty entry, got gen=%d dirty=%v", gen2, gen2+1, cv2.Generation(), e.dirty)
	}
	if cv2.Snapshot()[0].Text != "after update" || tb2.text != "after update" {
		t.Fatalf("Model and View not both updated: data=%q view=%q", cv2.Snapshot()[0].Text, tb2.text)
	}
	if !strings.Contains(renderChatPlain(cv2, 120), "after update") {
		t.Fatal("Render output missing updated thinking text")
	}
}

func testUpdateLastAgentContentIdentity(t *testing.T) {
	cv := NewChatViewport()
	cv.AddAgentContent("coder", "draft answer body")
	earlier := &cv.entries[0]

	// Another agent's thinking block appended below: must refuse by identity.
	cv.AddAgentThinkingBlock("reviewer", "other agent thinking below", true)
	gen := cv.Generation()
	if cv.UpdateLastAgentContent(earlier, "coder", "must not touch buried content") {
		t.Fatal("buried content update must return false when another block is below")
	}
	if cv.UpdateLastAgentContent(nil, "coder", "nil") {
		t.Fatal("nil content entry update must return false")
	}
	if cv.Generation() != gen || cv.Snapshot()[0].Text != "draft answer body" {
		t.Fatal("refused content update mutated state")
	}

	// While still last, update succeeds and updates both Model and View.
	cv2 := NewChatViewport()
	_ = cv2.AddAgentContent("coder", "draft answer body")
	_ = cv2.Render(120)
	e := cv2.LastEntry()
	gen2 := cv2.Generation()
	if !cv2.UpdateLastAgentContent(e, "coder", "final answer body") {
		t.Fatal("last content update must succeed")
	}
	if cv2.Generation() != gen2+1 || !e.dirty {
		t.Fatalf("expected generation bump and dirty entry on content update")
	}
	if cv2.Snapshot()[0].Text != "final answer body" || !strings.Contains(renderChatPlain(cv2, 120), "final answer body") {
		t.Fatalf("content Model/View not updated together: data=%q", cv2.Snapshot()[0].Text)
	}
}

func testExistingLabelUpdateMethodsCompatible(t *testing.T) {
	cv := NewChatViewport()
	cv.AddAgentThinkingBlock("coder", "first", true)
	cv.AddAgentContent("coder", "answer")
	cv.AddSystemMessage("system line below")

	if !cv.UpdateAgentThinking("coder", "label updated thinking") {
		t.Fatal("legacy UpdateAgentThinking must still update label-matched entry")
	}
	if !cv.UpdateAgentContent("coder", "label updated content") {
		t.Fatal("legacy UpdateAgentContent must still update label-matched entry")
	}
	if !cv.UpdateAgentThinking("coder", "label updated thinking") {
		t.Fatal("UpdateAgentThinking must find label below system line")
	}
	snap := cv.Snapshot()
	if snap[0].Text != "label updated thinking" || snap[1].Text != "label updated content" {
		t.Fatalf("legacy label updates landed in wrong entries: %+v", snap)
	}
}

// TestChatViewport_LastEntryIdentity covers O(1) identity/position primitives
// and last-entry-only agent updates used by tail-only segment streaming.
func TestChatViewport_LastEntryIdentity(t *testing.T) {
	subs := []struct {
		name string
		fn   func(*testing.T)
	}{
		{name: "EmptyViewport", fn: testLastEntryOnEmptyViewport},
		{name: "LastEntryAndViewIdentity", fn: testLastEntryAndViewIdentity},
		{name: "SurvivesSliceReallocation", fn: testIsLastEntrySurvivesSliceReallocation},
		{name: "UpdateLastAgentThinkingIdentity", fn: testUpdateLastAgentThinkingIdentity},
		{name: "UpdateLastAgentContentIdentity", fn: testUpdateLastAgentContentIdentity},
		{name: "LegacyLabelMethodsCompatible", fn: testExistingLabelUpdateMethodsCompatible},
	}
	for _, s := range subs {
		t.Run(s.name, s.fn)
	}
}
