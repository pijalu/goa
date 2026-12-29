// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

func makeSizedDrainScene(transcript, chrome []string, width, height int, clearGen uint64) *Scene {
	canvasLen := len(transcript) + len(chrome)
	return &Scene{
		TerminalW:    width,
		TerminalH:    height,
		ChromeHeight: len(chrome),
		ClearGen:     clearGen,
		Layers: []Layer{
			{Name: "chat", Kind: LayerBase, Rect: Rect{X: 0, Y: 0, W: width, H: len(transcript)}, Content: transcript},
			{Name: "chrome", Kind: LayerBase, Rect: Rect{X: 0, Y: len(transcript), W: width, H: len(chrome)}, Content: chrome},
		},
		Cursor: &CursorPos{Row: canvasLen - 1, Col: 4},
	}
}

func drainStyleRows(n int) []string {
	rows := make([]string, n)
	for i := range rows {
		rows[i] = fmt.Sprintf("\x1b[38;5;%dmROW-%05d ", (i%200)+16, i) + strings.Repeat("styled transcript payload ", 3) + "\x1b[0m"
	}
	return rows
}

func TestDrainSlicesExactEverySliceWithBoundedWrites(t *testing.T) {
	const width, height, chromeH = 100, 30, 6
	nRows := min(1500, MaxScrollbackRows-200)
	plain := make([]string, nRows)
	rawPushBytes := 0
	for i := range plain {
		plain[i] = fmt.Sprintf("ROW-%04d ", i) + strings.Repeat("plain backlog line ", 4)
		rawPushBytes += len(plain[i])
	}
	baseChrome := []string{"STATUS idle", "footer-a", "footer-b", "footer-c", "footer-d", "INPUT > "}
	term := &fakeTerminal{w: width, h: height}
	comp := NewCompositor(term)
	comp.Clear()
	emu := NewTermEmulator(height, width)
	pm := newWindowMapping(len(plain)+chromeH, height, chromeH, 0)
	wantSB := plain[:pm.top]

	fed, slices, maxWrite, totalBytes := 0, 0, 0, 0
	for ; slices < 2000; slices++ {
		chrome := append([]string(nil), baseChrome...)
		typed := fmt.Sprintf("inp-%d", slices)
		chrome[len(chrome)-1] = "INPUT > " + typed
		scene := makeSizedDrainScene(plain, chrome, width, height, comp.ClearGen())
		more, wrote := comp.renderBatchDrainFrame(scene, 6000, 20)
		if !wrote {
			break
		}
		fed, totalBytes, maxWrite = feedEmulatorFromTerm(emu, term, fed, maxWrite)

		// Per-slice invariants: scrollback is an exact prefix of wantSB, and every
		// visible screen row matches the committed window mapping.
		assertScrollbackPrefixRows(t, emu.Scrollback(), wantSB, slices)
		assertWindowRowsMatchEmulator(t, "slice", slices, emu, plain, chrome, chromeH, height, comp.ScrollWatermark())
		if !more {
			slices++
			break
		}
	}

	t.Logf("drain slices=%d totalBytes=%d rawPushBytes=%d ratio=%.2f maxWrite=%d", slices, totalBytes, rawPushBytes, float64(totalBytes)/float64(rawPushBytes), maxWrite)
	assertExactScrollbackRows(t, emu.Scrollback(), wantSB)
	if countDrainClearWipes(term.Writes()) != 1 {
		t.Fatalf("expected exactly 1 3J wipe, got %d", countDrainClearWipes(term.Writes()))
	}
	if maxWrite > 5500 {
		t.Errorf("max drain slice write = %d bytes, want <= 5500", maxWrite)
	}
	if totalBytes > 3*rawPushBytes {
		t.Errorf("total drain bytes = %d (%.2fx raw push %d), want <= 3x", totalBytes, float64(totalBytes)/float64(rawPushBytes), rawPushBytes)
	}
}

func feedEmulatorFromTerm(emu *TermEmulator, term *fakeTerminal, fed, maxWrite int) (newFed, addedBytes, maxSeen int) {
	writes := term.Writes()
	maxSeen = maxWrite
	for _, w := range writes[fed:] {
		emu.Process(w)
		if len(w) > maxSeen {
			maxSeen = len(w)
		}
		addedBytes += len(w)
	}
	return len(writes), addedBytes, maxSeen
}

func assertScrollbackPrefixRows(t *testing.T, gotSB, wantSB []string, slice int) {
	t.Helper()
	if len(gotSB) > len(wantSB) {
		t.Fatalf("slice %d: scrollback has %d rows > want %d", slice, len(gotSB), len(wantSB))
	}
	for i := range gotSB {
		if strings.TrimRight(gotSB[i], " ") != strings.TrimRight(wantSB[i], " ") {
			t.Fatalf("slice %d: scrollback row %d = %q, want %q", slice, i, gotSB[i], wantSB[i])
		}
	}
}

func assertWindowRowsMatchEmulator(t *testing.T, phase string, step int, emu *TermEmulator, plain, chrome []string, chromeH, height int, watermark int) {
	t.Helper()
	m := newWindowMapping(len(plain)+chromeH, height, chromeH, watermark)
	canvas := make([]string, len(plain)+chromeH)
	copy(canvas, plain)
	copy(canvas[len(plain):], chrome)
	for r := 0; r < height; r++ {
		wantRow := ""
		if ci, ok := m.canvasRow(r); ok && ci >= 0 && ci < len(canvas) {
			wantRow = canvas[ci]
		}
		if gotRow := strings.TrimRight(emu.Visible(r), " "); gotRow != strings.TrimRight(wantRow, " ") {
			t.Fatalf("%s %d screen row %d = %q, want %q", phase, step, r, gotRow, strings.TrimRight(wantRow, " "))
		}
	}
}

func TestDrainSliceCanvasWorkScalesWithSliceNotHistory(t *testing.T) {
	const width, height, chromeH = 100, 30, 6
	transcript := drainStyleRows(60000)
	chrome := []string{"STATUS idle", "footer", "INPUT > ", "", "", ""}
	term := &fakeTerminal{w: width, h: height}
	comp := NewCompositor(term)
	comp.Clear()
	scene := makeSizedDrainScene(transcript, chrome, width, height, comp.ClearGen())
	// Warm one slice so buffers exist, then reset watermark back near start for
	// repeated measurements over a 60,000-row canvas.
	comp.renderBatchDrainFrame(scene, 48*1024, 100)
	comp.Clear()

	step := func() {
		sc := makeSizedDrainScene(transcript, chrome, width, height, comp.ClearGen())
		comp.mu.Lock()
		comp.scrollTop = 5000
		comp.clearRequested = true
		comp.mu.Unlock()
		comp.renderBatchDrainFrame(sc, 48*1024, 100)
	}
	step()
	runtime.GC()
	var m1, m2 runtime.MemStats
	runtime.ReadMemStats(&m1)
	const iters = 20
	for i := 0; i < iters; i++ {
		step()
	}
	runtime.ReadMemStats(&m2)
	perCall := float64(m2.TotalAlloc-m1.TotalAlloc) / iters
	t.Logf("renderBatchDrainFrame heap bytes allocated per slice on 60k canvas: %.0f", perCall)
	if perCall > 450_000 {
		t.Fatalf("renderBatchDrainFrame allocated %.0f bytes per slice, want <= 450000 (bounded by slice rows)", perCall)
	}
}

func TestRenderBatchDrainLoopStopsOnClearGenerationMismatch(t *testing.T) {
	term := &fakeTerminal{w: 100, h: 30}
	comp := NewCompositor(term)
	comp.Clear()
	engine := &TUI{
		terminal:   term,
		compositor: comp,
		snapReq:    make(chan chan<- *Scene),
		done:       make(chan struct{}),
	}
	engine.batchFrameMode.Store(batchModeDrain)

	stale := &Scene{TerminalW: 100, TerminalH: 30, ClearGen: comp.ClearGen() + 99}
	defer close(engine.done)
	go func() {
		for {
			select {
			case ch := <-engine.snapReq:
				ch <- stale
			case <-engine.done:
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
		if engine.batchFrameMode.Load() != batchModeNormal {
			t.Fatalf("batchFrameMode = %d after drain exit, want batchModeNormal", engine.batchFrameMode.Load())
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("renderBatchDrainLoop did not exit on ClearGen mismatch (spinning risk)")
	}
}

func TestBatchPreviewDiffsUnchangedScreenRows(t *testing.T) {
	const width, height, chromeH = 100, 40, 6
	transcript := make([]string, 5000)
	for i := range transcript {
		transcript[i] = fmt.Sprintf("PREVIEW ROW %04d %s", i, strings.Repeat("content ", 8))
	}
	baseChrome := []string{"STATUS idle", "line b", "line c", "line d", "line e", "INPUT > "}
	term := &fakeTerminal{w: width, h: height}
	comp := NewCompositor(term)
	comp.Clear()
	emu := NewTermEmulator(height, width)
	fed := 0
	totalBytes := 0

	for step := 0; step < 20; step++ {
		chrome := append([]string(nil), baseChrome...)
		chrome[len(chrome)-1] = fmt.Sprintf("INPUT > key%d", step)
		tr := append([]string(nil), transcript[:5000-len(baseChrome)]...)
		// Grow the tail slightly as replay advances; most window rows unchanged.
		for k := 0; k <= step%4; k++ {
			tr = append(tr, fmt.Sprintf("TAIL %d.%d", step, k))
		}
		sc := makeSizedDrainScene(tr, chrome, width, height, comp.ClearGen())
		comp.renderBatchPreview(sc)
		var stepBytes int
		fed, stepBytes, _ = feedEmulatorFromTerm(emu, term, fed, 0)
		totalBytes += stepBytes
		if len(emu.Scrollback()) != 0 {
			t.Fatalf("preview step %d pushed rows into scrollback: %d", step, len(emu.Scrollback()))
		}
		assertWindowRowsMatchEmulator(t, "preview step", step, emu, tr, chrome, chromeH, height, comp.ScrollWatermark())
	}
	if n := countDrainClearWipes(term.Writes()); n != 0 {
		t.Fatalf("preview emitted %d 3J wipes, want 0", n)
	}
	t.Logf("20 diffable preview frames emitted %d bytes", totalBytes)
	if totalBytes > 32*1024 {
		t.Fatalf("20 preview frames emitted %d bytes, want <= 32768 (only changed rows)", totalBytes)
	}
}
