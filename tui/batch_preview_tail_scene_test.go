// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

type countingRenderView struct {
	id      int
	renders int
	nlines  int
}

func (v *countingRenderView) Render(width int) []string {
	v.renders++
	out := make([]string, v.nlines)
	for i := range out {
		out[i] = fmt.Sprintf("V%d_LINE_%d", v.id, i)
	}
	return out
}

func (v *countingRenderView) HandleInput(string) {}
func (v *countingRenderView) Invalidate()        {}

func totalViewRenders(views []*countingRenderView) int {
	n := 0
	for _, v := range views {
		n += v.renders
	}
	return n
}

func TestBatchPreviewSnapshotDoesNotColdRebuildUnwarmedTranscript(t *testing.T) {
	term := &fakeTerminal{w: 100, h: 30}
	engine := NewTUI(term)
	cv := NewChatViewport()
	engine.AddChild(cv)
	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Stop)

	var views []*countingRenderView
	for i := 0; i < 100; i++ {
		v := &countingRenderView{id: i, nlines: 40}
		views = append(views, v)
		cv.Append(MessageEntry{Data: MessageData{Type: ConsoleUserMessage}, View: v})
	}

	engine.SetBatchPreviewMode(true)
	_ = engine.buildSnapshot()
	// Preview snapshots before warm completes must not synchronously cold-render
	// all unwarmed entries on the command loop (that blocks input for 100+ ms).
	if got := totalViewRenders(views); got > 10 {
		t.Fatalf("preview snapshot cold-rendered %d unwarmed entries, want <= 10 (warm runs in budgeted slices)", got)
	}

	// After budgeted warm finishes, preview snapshots must render and include
	// newly appended tail entries (e.g. the post-replay flash message).
	pos := 0
	for {
		next, done := engine.WarmTranscriptRange(pos, 2*time.Millisecond)
		pos = next
		if done {
			break
		}
	}
	tailView := &fixedLinesComponent{lines: []string{"FINAL_TRANSCRIPT_MARKER_LINE"}}
	cv.Append(MessageEntry{Data: MessageData{Type: ConsoleUserMessage}, View: tailView})
	scene := engine.buildSnapshot()
	found := false
	for _, l := range scene.Layers {
		if l.Kind != LayerBase {
			continue
		}
		for _, line := range l.Content {
			if strings.Contains(line, "FINAL_TRANSCRIPT_MARKER_LINE") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("preview snapshot after warm did not include newly appended tail entry")
	}
}
