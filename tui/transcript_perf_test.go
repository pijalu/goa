// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"testing"
)

// observingTestTerminal wraps a fakeTerminal and implements SceneObserver, like
// webui.VirtualTerminal does in production.
type observingTestTerminal struct {
	*fakeTerminal
	observed int
	last     *Scene
}

func (o *observingTestTerminal) ObserveScene(s *Scene) {
	o.observed++
	o.last = s
}

type fixedLinesComponent struct {
	lines []string
}

func (f *fixedLinesComponent) Render(int) []string { return append([]string(nil), f.lines...) }
func (f *fixedLinesComponent) HandleInput(string)  {}
func (f *fixedLinesComponent) Invalidate()         {}

func TestBuildSnapshotSkipsBlocksUnlessTerminalObservesScene(t *testing.T) {
	t.Run("plain terminal does not build unused blocks", func(t *testing.T) {
		engine, cv := newBlockTestTUI(t, 80, 24)
		cv.AddAssistantMessage("hello world")
		scene := engine.buildSnapshot()
		if scene.Blocks != nil {
			t.Fatalf("scene.Blocks = %d blocks on plain terminal, want nil (no SceneObserver consumer)", len(scene.Blocks))
		}
		// Direct model export remains fully functional for callers that ask for it.
		if got := cv.ExportBlocks(); len(got) != 1 || got[0].Text != "hello world" {
			t.Fatalf("ExportBlocks = %+v, want the assistant message", got)
		}
	})

	t.Run("scene observer terminal receives blocks", func(t *testing.T) {
		term := &observingTestTerminal{fakeTerminal: &fakeTerminal{w: 80, h: 24}}
		engine := NewTUI(term)
		cv := NewChatViewport()
		engine.AddChild(cv)
		if err := engine.Start(); err != nil {
			t.Fatalf("Start: %v", err)
		}
		t.Cleanup(engine.Stop)
		cv.AddAssistantMessage("observed answer")
		scene := engine.buildSnapshot()
		if len(scene.Blocks) != 1 || scene.Blocks[0].Text != "observed answer" {
			t.Fatalf("scene.Blocks = %+v, want one assistant block", scene.Blocks)
		}
		if scene.BlockWidth != 80 {
			t.Errorf("BlockWidth = %d, want 80", scene.BlockWidth)
		}
	})
}

func TestChatViewportSceneLinesReusedAndRenderStaysOwned(t *testing.T) {
	cv := NewChatViewport()
	cv.SetAllocatedHeight(10)
	for i := 0; i < 5; i++ {
		cv.Append(MessageEntry{
			Data: MessageData{Type: ConsoleAssistantMessage, Text: fmt.Sprintf("line-%d", i)},
			View: &fixedLinesComponent{lines: []string{fmt.Sprintf("l%d-a", i), fmt.Sprintf("l%d-b", i)}},
		})
	}

	first := cv.sceneLines(80)
	if len(first) != 10 {
		t.Fatalf("len(sceneLines) = %d, want bottom-anchored height 10", len(first))
	}
	second := cv.sceneLines(80)
	if len(second) == 0 || &first[0] != &second[0] {
		t.Fatalf("unchanged sceneLines allocated a fresh slice, want cached scene slice reuse")
	}

	// Public Render still returns owned copies (never the scene slice).
	r1 := cv.Render(80)
	if &r1[0] == &first[0] {
		t.Fatalf("Render returned internal scene slice")
	}

	// Mutating the last entry produces a fresh scene slice and never touches the
	// previously published scene slice (render goroutine may still be reading it).
	lastView := cv.entries[len(cv.entries)-1].View.(*fixedLinesComponent)
	lastView.lines = []string{"new-a", "new-b", "new-c"}
	cv.UpdateLast(nil, func(e *MessageEntry) {})
	third := cv.sceneLines(80)
	if third[len(third)-1] != "new-c" {
		t.Fatalf("sceneLines missing updated tail content")
	}
	if first[9] != "l4-b" {
		t.Fatalf("previously published sceneLines mutated: %q", first[9])
	}

	// Transcript layers are marked cursorClean and carry no literal markers.
	cv.AddUserMessage("literal " + CURSOR_MARKER + " text")
	clean := cv.sceneLines(80)
	for _, line := range clean {
		if strings.Contains(line, CURSOR_MARKER) {
			t.Fatalf("transcript line still contains CURSOR_MARKER: %q", line)
		}
	}

	// Changing allocated height re-anchors cleanly.
	cv.SetAllocatedHeight(16)
	fourth := cv.sceneLines(80)
	if len(fourth) != 16 {
		t.Fatalf("len(sceneLines) = %d after SetAllocatedHeight(16), want 16", len(fourth))
	}
	if len(first) != 10 {
		t.Fatalf("len(first) changed to %d after re-anchor", len(first))
	}
}

func TestExtractCursorMarkerDoesNotMutateSharedLayerBacking(t *testing.T) {
	shared := []string{"plain", "x" + CURSOR_MARKER + "y", "tail"}
	scene := &Scene{
		TerminalW: 80,
		TerminalH: 24,
		Layers: []Layer{
			{Kind: LayerBase, Rect: Rect{W: 80, H: len(shared)}, Content: shared},
		},
	}
	extractCursorMarker(scene)
	if shared[1] != "x"+CURSOR_MARKER+"y" {
		t.Fatalf("shared backing slice mutated in place: %q", shared[1])
	}
	if scene.Layers[0].Content[1] != "xy" {
		t.Fatalf("scene layer line = %q, want marker stripped to %q", scene.Layers[0].Content[1], "xy")
	}
}

func TestToolOnInvalidateTracksRightEntryAfterRemovals(t *testing.T) {
	cv := NewChatViewport()
	t1 := cv.AddToolExecution("bash", `{"command":"echo a"}`)
	t2 := cv.AddToolExecution("bash", `{"command":"echo b"}`)
	_ = t2
	cv.Render(80)

	// Remove last entry (t2), then append t3 so cached index positions shift.
	cv.RemoveLast([]ConsoleItemType{ConsoleToolCall})
	t3 := cv.AddToolExecution("bash", `{"command":"echo c"}`)
	cv.Render(80)

	// Update t3 (its index changed after removal+append) and t1; both must mark
	// exactly their own entries dirty and keep lineOffsets consistent.
	t3.SetOutput("output three")
	cv.Render(80)
	t1.SetOutput("output one")
	lines := cv.Render(80)
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "output three") || !strings.Contains(joined, "output one") {
		t.Fatalf("rendered lines missing tool outputs: %s", joined[:min(400, len(joined))])
	}
	offset := 0
	for i := range cv.entries {
		if cv.entries[i].lineOffset != offset {
			t.Fatalf("entry %d lineOffset = %d, want %d", i, cv.entries[i].lineOffset, offset)
		}
		offset += len(cv.entries[i].renderedLines)
	}
}
