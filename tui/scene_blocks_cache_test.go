// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import "testing"

func findSceneBlockByKind(blocks []SceneBlock, kind SceneBlockKind) (SceneBlock, bool) {
	for _, b := range blocks {
		if b.Kind == kind {
			return b, true
		}
	}
	return SceneBlock{}, false
}

func TestChatViewportExportBlocksCacheHitAndInvalidation(t *testing.T) {
	cv := NewChatViewport()
	cv.AddUserMessage("hello world")
	tc := cv.AddToolExecution("bash", `{"command":"ls"}`)
	tc.SetDuration("0.25s")
	_ = cv.sceneLines(80) // warm width + renderedLines like buildScene does

	b1 := cv.ExportBlocks()
	b2 := cv.ExportBlocks()
	if len(b1) == 0 || len(b1) != len(b2) {
		t.Fatalf("unexpected exported block counts %d vs %d", len(b1), len(b2))
	}
	if &b1[0] != &b2[0] {
		t.Fatalf("unchanged generation re-allocated ExportBlocks slice (%p != %p), want cached slice reuse", b1, b2)
	}

	toolBlock, ok := findSceneBlockByKind(b1, BlockTool)
	if !ok {
		t.Fatal("missing tool block in export")
	}
	if toolBlock.Meta["duration"] != "0.25s" {
		t.Fatalf("initial tool duration = %q, want 0.25s", toolBlock.Meta["duration"])
	}

	// Mutating a tool widget bumps cv.generation via markToolEntryDirty and must
	// invalidate the cache while leaving the previously exported slice untouched.
	tc.SetDuration("1.75s")
	_ = cv.sceneLines(80)
	b3 := cv.ExportBlocks()
	toolAfter, ok := findSceneBlockByKind(b3, BlockTool)
	if !ok {
		t.Fatal("missing tool block after duration update")
	}
	if toolAfter.Meta["duration"] != "1.75s" {
		t.Fatalf("updated tool duration in export = %q, want 1.75s", toolAfter.Meta["duration"])
	}
	if &b3[0] == &b1[0] {
		t.Fatal("cache did not invalidate after tool duration update")
	}
	if toolBlock.Meta["duration"] != "0.25s" {
		t.Fatalf("previously published snapshot was mutated in place: duration=%q", toolBlock.Meta["duration"])
	}
}

func TestChatViewportExportBlocksLiveToolDurationBypass(t *testing.T) {
	cv := NewChatViewport()
	tc := cv.AddToolExecution("bash", `{"command":"sleep 5"}`)
	tc.SetStatus(ToolRunning)
	_ = cv.sceneLines(80)
	_ = cv.ExportBlocks()

	// Live animation ticks refresh tc.duration without bumping generation.
	tc.duration = "9.42s"
	got := cv.ExportBlocks()
	toolBlock, ok := findSceneBlockByKind(got, BlockTool)
	if !ok || toolBlock.Meta["duration"] != "9.42s" {
		t.Fatalf("running tool export served stale duration: %+v (found=%v)", toolBlock, ok)
	}
}

func TestExportSceneBlocksReusesAssembledSlice(t *testing.T) {
	cv := NewChatViewport()
	cv.AddUserMessage("one")
	cv.AddAssistantMessage("two")
	engine := &TUI{children: []Component{cv}}
	rendered := make([][]string, len(engine.children))

	b1, w := engine.exportSceneBlocks(rendered, 80)
	b2, _ := engine.exportSceneBlocks(rendered, 80)
	if w != 80 || len(b1) == 0 || len(b1) != len(b2) {
		t.Fatalf("unexpected export result len=%d,%d w=%d", len(b1), len(b2), w)
	}
	if &b1[0] != &b2[0] {
		t.Fatal("exportSceneBlocks re-assembled slice for unchanged exporter output")
	}

	cv.AddInfoMessage("three")
	_ = cv.sceneLines(80)
	b3, _ := engine.exportSceneBlocks(rendered, 80)
	if len(b3) != len(b1)+1 {
		t.Fatalf("expected +1 block after append, got %d -> %d", len(b1), len(b3))
	}
	if &b3[0] == &b1[0] {
		t.Fatal("exportSceneBlocks reused assembled slice after block count grew")
	}
}

func TestExportBlocksBatchWarmDoesNotPoisonCache(t *testing.T) {
	cv := NewChatViewport()
	cv.Append(MessageEntry{
		Data: MessageData{ID: 77, Type: ConsoleItemType(-1)},
		View: &fixedLinesComponent{lines: []string{"RAW PANEL"}},
	})
	cv.batchSceneMode = true
	cv.batchWarmDone = false
	pre := cv.ExportBlocks()
	if len(pre) != 1 || pre[0].Text != "RAW PANEL" {
		t.Fatalf("expected raw block text rendered from view before warm, got %+v", pre)
	}

	// Warm renders e.renderedLines without bumping cv.generation, then sets
	// batchWarmDone = true; the next export stays accurate and consistent.
	cv.entries[0].renderedLines = []string{"RAW PANEL"}
	cv.entries[0].renderedWidth = cv.lastRenderWidth
	cv.batchWarmDone = true
	cv.batchSceneMode = false

	post := cv.ExportBlocks()
	if len(post) != 1 || post[0].Text != "RAW PANEL" {
		t.Fatalf("ExportBlocks returned stale pre-warm text after warm completed without generation change: %+v", post)
	}
}
