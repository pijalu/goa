// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/tui"
)

// overlayBlocksSink models a hub serving ONLY blocks-plane clients (no cells
// client), so VirtualTerminal.ConsumesScrollback reports false and the engine
// takes its band-only fast path.
type overlayBlocksSink struct {
	mu     sync.Mutex
	frames []*Frame
}

func (s *overlayBlocksSink) Publish(p Plane, f *Frame) {
	if p != PlaneBlocks {
		return
	}
	s.mu.Lock()
	s.frames = append(s.frames, f)
	s.mu.Unlock()
}

func (s *overlayBlocksSink) HasClientsFor(p Plane) bool { return p == PlaneBlocks }

func (s *overlayBlocksSink) snapshot() []*Frame {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*Frame(nil), s.frames...)
}

// browserRowsFromFrames replays blocks-plane frames exactly like app.js onFrame:
// resize #rows to frame.Rows, apply msg.ovl, and replace each patched row's text
// with RunsText(patch.runs). The returned rows are what #grid displays (in full
// when overlay-mode is active) and what page_state().grid reads.
func browserRowsFromFrames(frames []*Frame) ([]string, bool, int) {
	var rows []string
	ovl := false
	chrome := 0
	for _, f := range frames {
		if len(rows) != f.Rows {
			resized := make([]string, f.Rows)
			copy(resized, rows)
			rows = resized
		}
		ovl = f.Overlay
		chrome = f.Chrome
		for _, p := range f.Patches {
			if p.Row >= 0 && p.Row < len(rows) {
				rows[p.Row] = RunsText(p.Runs)
			}
		}
	}
	return rows, ovl, chrome
}

func pollOverlayBrowserState(sink *overlayBlocksSink, timeout time.Duration, pred func([]string, bool, int) bool) ([]string, bool, int) {
	deadline := time.Now().Add(timeout)
	for {
		rows, ovl, chrome := browserRowsFromFrames(sink.snapshot())
		if pred(rows, ovl, chrome) || time.Now().After(deadline) {
			return rows, ovl, chrome
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func newOverlayBlocksEngine(t *testing.T, cols, rows int) (*tui.TUI, *VirtualTerminal, *overlayBlocksSink) {
	t.Helper()
	vt := NewVirtualTerminal(cols, rows)
	vt.SetPlane(PlaneBlocks)
	sink := &overlayBlocksSink{}
	vt.SetSink(sink)

	engine := tui.NewTUI(vt)
	cv := tui.NewChatViewport()
	status := tui.NewStatusMsg()
	ed := tui.NewEditor()
	footer := tui.NewFooter()
	status.SetTUI(engine)
	ed.SetTUI(engine)
	engine.AddChild(cv)
	engine.AddChild(status)
	engine.AddChild(ed)
	engine.AddChild(footer)
	engine.SetFocus(ed)
	if err := engine.Start(); err != nil {
		t.Fatalf("engine start: %v", err)
	}
	engine.RunLoops()
	t.Cleanup(func() {
		engine.Stop()
		vt.Stop()
	})

	engine.ApplySync(func() {
		cv.AddUserMessage("OVERLAY_TRANSCRIPT_BACKDROP_LINE")
		ed.SetText("BAND_EDITOR_ECHO_TOKEN")
	})
	return engine, vt, sink
}

func bandEditorVisible(rows []string, ovl bool, chrome int) bool {
	if ovl || chrome <= 0 || len(rows) < chrome {
		return false
	}
	return strings.Contains(strings.Join(rows[len(rows)-chrome:], "\n"), "BAND_EDITOR_ECHO_TOKEN")
}

func capturingOverlayCellsVisible(rows []string, ovl bool, chrome int) bool {
	if !ovl || chrome <= 0 || len(rows) < chrome+1 {
		return false
	}
	aboveBand := strings.Join(rows[:len(rows)-chrome], "\n")
	band := strings.Join(rows[len(rows)-chrome:], "\n")
	return strings.Contains(aboveBand, "search>") &&
		strings.Contains(aboveBand, "OVERLAY_ITEM_ALPHA") &&
		strings.Contains(band, "BAND_EDITOR_ECHO_TOKEN")
}

func assertOverlayCellsStayVisible(t *testing.T, sink *overlayBlocksSink, pred func([]string, bool, int) bool) {
	t.Helper()
	time.Sleep(150 * time.Millisecond)
	rows, ovl, chrome := browserRowsFromFrames(sink.snapshot())
	if !pred(rows, ovl, chrome) {
		t.Fatalf("overlay cells did not persist across subsequent frames: ovl=%v chrome=%d\nrows:\n%s", ovl, chrome, strings.Join(rows, "\n"))
	}
}

func TestBlocksPlaneSelectorPaintsFullCellsAndRestoresBand(t *testing.T) {
	engine, vt, sink := newOverlayBlocksEngine(t, 100, 30)

	_, _, _ = pollOverlayBrowserState(sink, 2*time.Second, bandEditorVisible)
	if rows, ovl, chrome := browserRowsFromFrames(sink.snapshot()); !bandEditorVisible(rows, ovl, chrome) {
		t.Fatalf("baseline band not painted: ovl=%v chrome=%d\n%s", ovl, chrome, strings.Join(rows, "\n"))
	}

	engine.ShowSelector("OverlayPickerTitle", []tui.SelectorItem{
		{Value: "a", Label: "OVERLAY_ITEM_ALPHA"},
		{Value: "b", Label: "OVERLAY_ITEM_BETA"},
	}, "")

	rows, ovl, chrome := pollOverlayBrowserState(sink, 2*time.Second, capturingOverlayCellsVisible)
	if !capturingOverlayCellsVisible(rows, ovl, chrome) {
		t.Fatalf("selector cells missing above chrome band in blocks-plane client rows: ovl=%v chrome=%d\nrows:\n%s", ovl, chrome, strings.Join(rows, "\n"))
	}
	assertOverlayCellsStayVisible(t, sink, capturingOverlayCellsVisible)

	vt.Input("\x1b")
	rows, ovl, chrome = pollOverlayBrowserState(sink, 2*time.Second, bandEditorVisible)
	if !bandEditorVisible(rows, ovl, chrome) {
		t.Fatalf("closing selector did not restore band-only editor cells: ovl=%v chrome=%d\nrows:\n%s", ovl, chrome, strings.Join(rows, "\n"))
	}
}

func TestBlocksPlanePreviewFramePaintsCapturingOverlayCells(t *testing.T) {
	engine, vt, sink := newOverlayBlocksEngine(t, 100, 30)

	engine.ApplySync(func() { engine.SetBatchPreviewMode(true) })
	engine.ShowSelector("OverlayPickerTitle", []tui.SelectorItem{
		{Value: "a", Label: "OVERLAY_ITEM_ALPHA"},
		{Value: "b", Label: "OVERLAY_ITEM_BETA"},
	}, "")

	rows, ovl, chrome := pollOverlayBrowserState(sink, 2*time.Second, capturingOverlayCellsVisible)
	if !capturingOverlayCellsVisible(rows, ovl, chrome) {
		t.Fatalf("batch-preview selector cells missing above chrome band: ovl=%v chrome=%d\nrows:\n%s", ovl, chrome, strings.Join(rows, "\n"))
	}
	assertOverlayCellsStayVisible(t, sink, capturingOverlayCellsVisible)

	vt.Input("\x1b")
	engine.ApplySync(func() { engine.SetBatchPreviewMode(false) })
	rows, ovl, chrome = pollOverlayBrowserState(sink, 2*time.Second, bandEditorVisible)
	if !bandEditorVisible(rows, ovl, chrome) {
		t.Fatalf("batch preview exit did not restore band-only editor cells: ovl=%v chrome=%d\nrows:\n%s", ovl, chrome, strings.Join(rows, "\n"))
	}
}
