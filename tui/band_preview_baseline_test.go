// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"testing"
)

func bandBaselineTranscript() []string {
	lines := make([]string, 40)
	for i := range lines {
		lines[i] = fmt.Sprintf("BAND_BASE_TRANS_%02d", i)
	}
	return lines
}

func bandBaselineScene(transcript []string, chrome []string, clearGen uint64, overlay bool) *Scene {
	sc := makeDrainSliceScene(transcript, chrome, clearGen, 1)
	sc.OverlayCapturesInput = overlay
	if overlay {
		sc.Layers = append(sc.Layers, Layer{
			Name: "picker", Kind: LayerOverlay,
			Rect:    Rect{X: 4, Y: 4, W: 60, H: 8},
			Content: []string{"OVERLAY_CHROME_REPAINT_ITEM"},
		})
	}
	return sc
}

func bandBottomText(emu *TermEmulator, chromeRows int) string {
	parts := make([]string, 0, chromeRows)
	for r := 30 - chromeRows; r < 30; r++ {
		parts = append(parts, strings.TrimRight(emu.Visible(r), " "))
	}
	return strings.Join(parts, "\n")
}

func TestBandPreviewBaselineInvalidatedByOtherPaints(t *testing.T) {
	chromeA := []string{
		"BAND_CACHE_STATUS_A",
		"┨ Reopen prompt title ┠",
		"7",
		"────────────────────────────────────",
		"BAND_CACHE_FOOTER_A",
	}
	chromeB := []string{
		"BAND_OTHER_STATUS_B",
		"PLAIN_OTHER_EDITOR_B",
		"",
		"────────────────────────────────────",
		"BAND_OTHER_FOOTER_B",
	}
	transcript := bandBaselineTranscript()

	intervene := map[string]func(comp *Compositor, term *fakeTerminal, sceneB *Scene){
		"full_render_overlay": func(comp *Compositor, _ *fakeTerminal, sceneB *Scene) {
			sceneB.OverlayCapturesInput = true
			comp.Render(sceneB)
		},
		"batch_preview": func(comp *Compositor, _ *fakeTerminal, sceneB *Scene) {
			comp.renderBatchPreview(sceneB)
		},
		"batch_window_commit": func(comp *Compositor, _ *fakeTerminal, sceneB *Scene) {
			comp.renderBatchWindowCommit(sceneB)
		},
		"batch_drain_slice": func(comp *Compositor, _ *fakeTerminal, sceneB *Scene) {
			comp.renderBatchDrainFrame(sceneB, 1<<20, 200)
		},
	}

	for name, paint := range intervene {
		t.Run(name, func(t *testing.T) {
			term := &fakeTerminal{w: 100, h: 30}
			comp := NewCompositor(term)
			comp.Clear()
			emu := NewTermEmulator(30, 100)
			fed := 0

			// First band-only preview paints chromeA and caches it as bandPrevRows.
			comp.renderBatchBandPreview(bandBaselineScene(transcript, chromeA, comp.ClearGen(), false))
			feedNewTermWrites(term, emu, &fed)
			if got := bandBottomText(emu, len(chromeA)); !strings.Contains(got, "┨ Reopen prompt title ┠") || !strings.Contains(got, "\n7\n") {
				t.Fatalf("initial band preview did not paint chromeA: %q", got)
			}

			// An intervening non-band-preview paint overwrites physical band cells
			// with chromeB (e.g. an input-capturing overlay full render).
			paint(comp, term, bandBaselineScene(transcript, chromeB, comp.ClearGen(), false))
			feedNewTermWrites(term, emu, &fed)
			if got := bandBottomText(emu, len(chromeB)); strings.Contains(got, "┨ Reopen prompt title ┠") {
				t.Fatalf("intervening paint did not replace band cells (test setup broken): %q", got)
			}

			// Reopening the same prompt with unchanged band content must repaint
			// chromeA from the physical screen, not trust the stale cache.
			comp.renderBatchBandPreview(bandBaselineScene(transcript, chromeA, comp.ClearGen(), false))
			feedNewTermWrites(term, emu, &fed)
			got := bandBottomText(emu, len(chromeA))
			if !strings.Contains(got, "┨ Reopen prompt title ┠") || !strings.Contains(got, "\n7\n") || !strings.Contains(got, "BAND_CACHE_FOOTER_A") {
				t.Fatalf("band preview after %s skipped repainting cached band; physical band still stale:\n%s", name, got)
			}
		})
	}

	t.Run("clear_pending_forces_band_reemit", func(t *testing.T) {
		term := &fakeTerminal{w: 100, h: 30}
		comp := NewCompositor(term)
		comp.Clear()
		comp.renderBatchBandPreview(bandBaselineScene(transcript, chromeA, comp.ClearGen(), false))

		comp.Clear()
		writesBefore := len(term.Writes())
		comp.renderBatchBandPreview(bandBaselineScene(transcript, chromeA, comp.ClearGen(), false))
		if got := len(term.Writes()); got == writesBefore {
			t.Fatal("band preview after Clear with unchanged cached band emitted no repaint")
		}
	})
}
