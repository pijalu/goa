// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// windowDrainTerm is a fake terminal that also answers the optional
// ScrollbackConsumer capability question explicitly.
type windowDrainTerm struct {
	*fakeTerminal
	consumes bool
}

func (t *windowDrainTerm) ConsumesScrollback() bool { return t.consumes }

func runDrainLoopWithSceneSource(engine *TUI, scene *Scene) (int32, error) {
	var snaps atomic.Int32
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case ch := <-engine.snapReq:
				snaps.Add(1)
				ch <- scene
			case <-stop:
				return
			}
		}
	}()

	done := make(chan struct{})
	go func() {
		engine.renderBatchDrainLoop()
		close(done)
	}()
	select {
	case <-done:
		return snaps.Load(), nil
	case <-time.After(3 * time.Second):
		return snaps.Load(), fmt.Errorf("renderBatchDrainLoop timed out")
	}
}

func TestBatchDrainWindowCommitWhenScrollbackUnconsumed(t *testing.T) {
	const width, height, chromeH = 100, 30, 6
	plain := make([]string, 3000)
	for i := range plain {
		plain[i] = fmt.Sprintf("ROW-%05d ", i) + strings.Repeat("window commit row ", 4)
	}
	chrome := []string{"STATUS idle", "chrome-b", "chrome-c", "chrome-d", "chrome-e", "INPUT > "}
	term := &windowDrainTerm{fakeTerminal: &fakeTerminal{w: width, h: height}, consumes: false}
	comp := NewCompositor(term)
	comp.Clear()
	scene := makeSizedDrainScene(plain, chrome, width, height, comp.ClearGen())

	engine := &TUI{
		terminal:   term,
		compositor: comp,
		snapReq:    make(chan chan<- *Scene),
		done:       make(chan struct{}),
	}
	engine.batchFrameMode.Store(batchModeDrain)

	snaps, err := runDrainLoopWithSceneSource(engine, scene)
	if err != nil {
		t.Fatal(err)
	}
	if engine.batchFrameMode.Load() != batchModeNormal {
		t.Fatalf("batchFrameMode = %d after loop, want batchModeNormal", engine.batchFrameMode.Load())
	}
	if snaps != 1 {
		t.Fatalf("blocks-only drain requested %d full scene snapshots, want exactly 1 window commit", snaps)
	}
	wantTarget := newWindowMapping(len(plain)+chromeH, height, chromeH, 0).top
	if got := comp.ScrollWatermark(); got != wantTarget {
		t.Fatalf("watermark after window commit = %d, want natural window top %d", got, wantTarget)
	}

	var totalBytes int
	var joined strings.Builder
	for _, w := range term.Writes() {
		totalBytes += len(w)
		joined.WriteString(w)
	}
	if totalBytes > 60_000 {
		t.Errorf("blocks-only window commit wrote %d terminal bytes, want <= 60000 (one window, no backlog push)", totalBytes)
	}
	if wipes := countDrainClearWipes(term.Writes()); wipes > 1 {
		t.Errorf("blocks-only window commit emitted %d scrollback wipes, want <= 1", wipes)
	}

	emu := NewTermEmulator(height, width)
	emu.Process(joined.String())
	assertWindowRowsMatchEmulator(t, "commit", 0, emu, plain, chrome, chromeH, height, comp.ScrollWatermark())

	// Subsequent normal frames with appended rows must diff cleanly without wipes.
	plain = append(plain, "NEW AFTER COMMIT LINE 1", "NEW AFTER COMMIT LINE 2", "NEW AFTER COMMIT LINE 3")
	comp.Render(makeSizedDrainScene(plain, chrome, width, height, comp.ClearGen()))
	if got := comp.ScrollWatermark(); got < wantTarget {
		t.Fatalf("watermark moved backward on post-commit frame: %d < %d", got, wantTarget)
	}
}

func TestBatchDrainStillPushesWhenScrollbackConsumed(t *testing.T) {
	const width, height, chromeH = 100, 30, 6
	plain := make([]string, 3000)
	for i := range plain {
		plain[i] = fmt.Sprintf("ROW-%05d ", i) + strings.Repeat("cell scrollback row ", 3)
	}
	chrome := []string{"STATUS idle", "chrome-b", "chrome-c", "chrome-d", "chrome-e", "INPUT > "}
	term := &windowDrainTerm{fakeTerminal: &fakeTerminal{w: width, h: height}, consumes: true}
	comp := NewCompositor(term)
	comp.Clear()
	scene := makeSizedDrainScene(plain, chrome, width, height, comp.ClearGen())

	engine := &TUI{
		terminal:   term,
		compositor: comp,
		snapReq:    make(chan chan<- *Scene),
		done:       make(chan struct{}),
	}
	engine.batchFrameMode.Store(batchModeDrain)

	snaps, err := runDrainLoopWithSceneSource(engine, scene)
	if err != nil {
		t.Fatal(err)
	}
	wantTarget := newWindowMapping(len(plain)+chromeH, height, chromeH, 0).top
	if comp.ScrollWatermark() != wantTarget {
		t.Fatalf("watermark after scrollback drain = %d, want %d", comp.ScrollWatermark(), wantTarget)
	}
	if snaps < 2 {
		t.Fatalf("scrollback consumer drain took %d snapshots, want multi-slice drain (>=2)", snaps)
	}
}
