// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"testing"
)

// Budgets reflect the DECSTBM [1, hR] (hR = 2) rolling push: each slice feeds
// K+hR rows through the top region and diffs only rows below hR. Byte overhead
// is therefore ~(K + hR)/K plus framing, NOT windowH/K window repaints.
//   - K = 50 (medium): measured ~1.08x (legacy was 1.65x) -> budget 1.20x.
//   - K = 8 (tiny): measured ~1.35x (legacy was 4.64x) -> budget 1.60x.
//   - K = 1 (single row into a stationary window at naturalTop): each 1-row
//     region scroll shifts the 2 region rows so >= 2 rows must be re-fed/restored;
//     measured ~3.57x (legacy was 29.55x) -> budget 4.2x.
//   - windowH = 1 uses the top-down push + 1-row window repaint (~1.40x) -> 1.6x.
func TestDrainRollingPushExactOnSmallSlicesWithoutWindowRepaintAmplification(t *testing.T) {
	cases := []struct {
		name       string
		height     int
		maxBytes   int
		maxRows    int
		maxByteMul float64
	}{
		{"tiny_slices_below_window_h", 30, 1200, 8, 1.60},
		{"single_row_slices", 30, 400, 1, 4.2},
		{"one_row_window", 7, 1200, 6, 1.6},
		{"medium_slices", 30, 6000, 50, 1.2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runDrainPushBudgetCase(t, tc.height, tc.maxBytes, tc.maxRows, tc.maxByteMul)
		})
	}
}

func runDrainPushBudgetCase(t *testing.T, height, maxBytes, maxRows int, maxByteMul float64) {
	t.Helper()
	const width, chromeH = 100, 6
	nRows := min(1500, MaxScrollbackRows-200)
	plain := make([]string, nRows)
	rawPushBytes := 0
	for i := range plain {
		plain[i] = fmt.Sprintf("ROW-%04d ", i) + strings.Repeat("styled row payload ", 3)
		rawPushBytes += len(plain[i])
	}
	baseChrome := []string{"STATUS idle", "footer-a", "footer-b", "footer-c", "footer-d", "INPUT > "}
	term := &fakeTerminal{w: width, h: height}
	comp := NewCompositor(term)
	comp.Clear()
	emu := NewTermEmulator(height, width)
	pm := newWindowMapping(nRows+chromeH, height, chromeH, 0)
	wantSB := plain[:pm.top]

	fed, totalBytes, slices := 0, 0, 0
	for ; slices < 20000; slices++ {
		chrome := append([]string(nil), baseChrome...)
		chrome[len(chrome)-1] = fmt.Sprintf("INPUT > typed-%d", slices%7)
		scene := makeSizedDrainScene(plain, chrome, width, height, comp.ClearGen())
		more, wrote := comp.renderBatchDrainFrame(scene, maxBytes, maxRows)
		if !wrote {
			break
		}
		writes := term.Writes()
		for _, w := range writes[fed:] {
			emu.Process(w)
			totalBytes += len(w)
		}
		fed = len(writes)
		assertDrainSlicePrefixAndScreen(t, emu, comp, plain, chrome, wantSB, height, chromeH, slices)
		if !more {
			slices++
			break
		}
	}
	assertExactScrollbackRows(t, emu.Scrollback(), wantSB)
	if n := countDrainClearWipes(term.Writes()); n != 1 {
		t.Fatalf("expected 1 wipe, got %d", n)
	}
	ratio := float64(totalBytes) / float64(rawPushBytes)
	t.Logf("slices=%d totalBytes=%d rawPushBytes=%d ratio=%.3f", slices, totalBytes, rawPushBytes, ratio)
	if ratio > maxByteMul {
		t.Fatalf("total drain bytes %.2fx raw push, want <= %.2fx (window repaint amplification)", ratio, maxByteMul)
	}
}

func assertDrainScrollbackPrefix(t *testing.T, gotSB, wantSB []string, slice int) {
	t.Helper()
	if len(gotSB) > len(wantSB) {
		t.Fatalf("slice %d: scrollback %d rows > want %d", slice, len(gotSB), len(wantSB))
	}
	for i := range gotSB {
		if strings.TrimRight(gotSB[i], " ") != strings.TrimRight(wantSB[i], " ") {
			t.Fatalf("slice %d scrollback row %d = %q, want %q", slice, i, gotSB[i], wantSB[i])
		}
	}
}

func assertDrainSlicePrefixAndScreen(t *testing.T, emu *TermEmulator, comp *Compositor, plain, chrome, wantSB []string, height, chromeH, slice int) {
	t.Helper()
	assertDrainScrollbackPrefix(t, emu.Scrollback(), wantSB, slice)
	nRows := len(plain)
	m := newWindowMapping(nRows+chromeH, height, chromeH, comp.ScrollWatermark())
	canvas := make([]string, nRows+chromeH)
	copy(canvas, plain)
	copy(canvas[nRows:], chrome)
	for r := 0; r < height; r++ {
		wantRow := ""
		if ci, ok := m.canvasRow(r); ok && ci >= 0 && ci < len(canvas) {
			wantRow = canvas[ci]
		}
		if got := strings.TrimRight(emu.Visible(r), " "); got != strings.TrimRight(wantRow, " ") {
			t.Fatalf("slice %d screen row %d = %q, want %q", slice, r, got, wantRow)
		}
	}
}

// TestDrainPushOverlayNeverEntersScrollback verifies the overlay fallback keeps
// pushed scrollback rows identical to plain canvas rows while overlay text is
// composited onto the visible window, and normal rendering recovers cleanly.
func TestDrainPushOverlayNeverEntersScrollback(t *testing.T) {
	const width, height, chromeH = 100, 30, 6
	nRows := min(600, MaxScrollbackRows-200)
	plain := make([]string, nRows)
	for i := range plain {
		plain[i] = fmt.Sprintf("PLAIN-ROW-%04d backlog content", i)
	}
	baseChrome := []string{"STATUS idle", "footer-a", "footer-b", "footer-c", "footer-d", "INPUT > "}
	term := &fakeTerminal{w: width, h: height}
	comp := NewCompositor(term)
	comp.Clear()
	emu := NewTermEmulator(height, width)
	pm := newWindowMapping(nRows+chromeH, height, chromeH, 0)
	wantSB := plain[:pm.top]

	fed := 0
	sawOverlay := false
	for slice := 0; slice < 500; slice++ {
		scene := makeSizedDrainScene(plain, baseChrome, width, height, comp.ClearGen())
		overlayOn := slice >= 4 && slice < 12
		if overlayOn {
			scene.Layers = append(scene.Layers, Layer{
				Name: "pop", Kind: LayerOverlay,
				Rect:    Rect{X: 0, Y: 0, W: 60, H: 3},
				Content: []string{"OVERLAY-BANNER-0", "OVERLAY-BANNER-1", "OVERLAY-BANNER-2"},
			})
			sawOverlay = true
		}
		more, wrote := comp.renderBatchDrainFrame(scene, 3000, 20)
		if !wrote {
			break
		}
		writes := term.Writes()
		for _, w := range writes[fed:] {
			emu.Process(w)
		}
		fed = len(writes)
		assertDrainScrollbackPrefix(t, emu.Scrollback(), wantSB, slice)
		if !more {
			break
		}
	}
	if !sawOverlay {
		t.Fatal("overlay frames were not exercised")
	}
	assertExactScrollbackRows(t, emu.Scrollback(), wantSB)
}
