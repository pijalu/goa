// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"testing"
)

type bandMascotHeader struct {
	lines []string
}

func (h *bandMascotHeader) Render(int) []string { return h.lines }
func (h *bandMascotHeader) HandleInput(string)  {}
func (h *bandMascotHeader) Invalidate()         {}

func emuScreenText(emu *TermEmulator, h int) string {
	lines := make([]string, h)
	for r := 0; r < h; r++ {
		lines[r] = strings.TrimRight(emu.Visible(r), " ")
	}
	return strings.Join(lines, "\n")
}

func capturingBandOverlayContent() []string {
	return []string{
		"OVERLAY_BAND_PICKER_TITLE",
		"────────────────────────",
		"search> " + CURSOR_MARKER,
		"────────────────────────",
		"› OVERLAY_BAND_ITEM_ALPHA",
		"  OVERLAY_BAND_ITEM_BETA",
		"────────────────────────",
		"  ↑↓ nav  /  esc",
	}
}

func overlayBandCompositorScene(comp *Compositor) *Scene {
	transcript := make([]string, 57)
	for i := range transcript {
		transcript[i] = fmt.Sprintf("CTX_BAND_TRANSCRIPT_UNIQUE_%02d", i)
	}
	return &Scene{
		TerminalW:            100,
		TerminalH:            30,
		ChromeHeight:         4,
		OverlayCapturesInput: true,
		ClearGen:             comp.ClearGen(),
		Layers: []Layer{
			{Kind: LayerBase, Rect: Rect{X: 0, Y: 0, W: 100, H: 3}, Content: []string{
				"▄▄▄ MASCOT_BAND_OVERLAY_UNIQUE ▄▄▄", "HEADER_BAND_INFO_UNIQUE", "",
			}},
			{Kind: LayerBase, Rect: Rect{X: 0, Y: 3, W: 100, H: 57}, Content: transcript},
			{Kind: LayerBase, Rect: Rect{X: 0, Y: 60, W: 100, H: 4}, Content: []string{
				"BAND_STATUS_OVERLAY_LINE", "BAND_EDITOR_OVERLAY_INPUT", "BAND_RULE_OVERLAY_LINE", "BAND_FOOTER_OVERLAY_LINE",
			}},
		},
	}
}

func addBandOverlayLayer(scene *Scene, content []string) {
	lines := append([]string(nil), content...)
	scene.Layers = append(scene.Layers, Layer{
		Kind: LayerOverlay, Name: "picker", Z: 10, CapturesInput: true,
		Rect:    Rect{X: 0, Y: 20, W: 100, H: len(lines)},
		Content: lines,
	})
}

func assertBandWindowGeometry(t *testing.T, overlay *Scene, expTop, windowH int) {
	t.Helper()
	extra := overlay.BlocksBandExtra()
	if wantExtra := windowH - expTop; extra != wantExtra {
		t.Fatalf("BlocksBandExtra() = %d, want %d (windowH %d - bandStart %d)", extra, wantExtra, windowH, expTop)
	}
	if gotChrome := overlay.ChromeHeight + extra; gotChrome != 30-expTop {
		t.Fatalf("ChromeHeight + BlocksBandExtra() = %d, want bottom window height %d", gotChrome, 30-expTop)
	}
}

func assertOverlayWindowScreenCells(t *testing.T, emu *TermEmulator, lines []string, expTop, windowH int) {
	t.Helper()
	for r := 0; r < expTop; r++ {
		if s := strings.TrimSpace(emu.Visible(r)); s != "" {
			t.Errorf("screen row %d above overlay window not blank: %q", r, s)
		}
	}
	screenText := emuScreenText(emu, 30)
	for _, needle := range []string{"MASCOT_BAND_OVERLAY_UNIQUE", "HEADER_BAND_INFO_UNIQUE", "CTX_BAND_TRANSCRIPT_UNIQUE"} {
		if strings.Contains(screenText, needle) {
			t.Errorf("band-window overlay paint left %q on terminal cells:\n%s", needle, screenText)
		}
	}
	for i, line := range lines {
		clean := strings.TrimRight(strings.ReplaceAll(line, CURSOR_MARKER, ""), " ")
		if got := strings.TrimRight(emu.Visible(expTop+i), " "); got != clean {
			t.Errorf("overlay content line %d at screen row %d = %q, want %q", i, expTop+i, got, clean)
		}
	}
	if got := strings.TrimSpace(emu.Visible(windowH + 1)); got != "BAND_EDITOR_OVERLAY_INPUT" {
		t.Errorf("editor chrome line at screen row %d = %q, want BAND_EDITOR_OVERLAY_INPUT\n%s", windowH+1, got, screenText)
	}
}

func TestBlocksBandWindowCapturingOverlayPaintsWindowWithoutContext(t *testing.T) {
	const w, h, windowH = 100, 30, 26
	term := &fakeTerminal{w: w, h: h}
	comp := NewCompositor(term)

	// Paint a full window first so the cell screen holds transcript rows (and a
	// real non-zero scroll watermark) before the overlay band-window replaces them.
	base := overlayBandCompositorScene(comp)
	base.OverlayCapturesInput = false
	comp.Render(base)

	emuBefore := emulatorFromWrites(term.Writes(), h, w)
	if !strings.Contains(emuScreenText(emuBefore, h), "CTX_BAND_TRANSCRIPT_UNIQUE") {
		t.Fatalf("setup: full render did not paint transcript onto live cells:\n%s", emuScreenText(emuBefore, h))
	}
	wmBefore := comp.ScrollWatermark()

	overlay := overlayBandCompositorScene(comp)
	addBandOverlayLayer(overlay, capturingBandOverlayContent())
	extractCursorMarker(overlay)
	comp.renderBlocksBandWindow(overlay)

	if got := comp.ScrollWatermark(); got != wmBefore {
		t.Fatalf("renderBlocksBandWindow advanced c.scrollTop from %d to %d", wmBefore, got)
	}
	if comp.clearRequested {
		t.Fatal("renderBlocksBandWindow left clearRequested set")
	}

	// Independent geometry via overlayCanvasRect (compose / extractCursorMarker).
	m := newWindowMapping(max(1, baseCanvasHeight(overlay.Layers)), h, overlay.ChromeHeight, wmBefore)
	ol := overlay.Layers[3]
	pr := overlayCanvasRect(ol.Rect, len(ol.Content), m)
	expTop := max(0, pr.Y-m.top)
	if expTop+len(ol.Content) > windowH {
		t.Fatalf("test setup error: expected overlay window [%d, %d) outside windowH=%d", expTop, expTop+len(ol.Content), windowH)
	}

	assertBandWindowGeometry(t, overlay, expTop, windowH)
	emu := emulatorFromWrites(term.Writes(), h, w)
	assertOverlayWindowScreenCells(t, emu, ol.Content, expTop, windowH)

	// Cursor from overlay CURSOR_MARKER: 'search> ' is content index 2, col 8.
	wantRow := expTop + 2
	if emu.row != wantRow || emu.col != visibleWidth("search> ") {
		t.Errorf("cursor = (%d, %d), want (%d, %d) on search> row\n%s",
			emu.row, emu.col, wantRow, visibleWidth("search> "), emuScreenText(emu, h))
	}
}

func newCapturingOverlayBandTUI(t *testing.T, w, h int) (*TUI, *bandOnlyNormalTerm) {
	t.Helper()
	term := &bandOnlyNormalTerm{fakeTerminal: &fakeTerminal{w: w, h: h}}
	engine := NewTUI(term)
	header := &bandMascotHeader{lines: []string{"▄▄▄ TUI_MASCOT_HEADER_MARK ▄▄▄", "TUI_HEADER_INFO_MARK"}}
	cv := NewChatViewport()
	status := NewStatusMsg()
	ed := NewEditor()
	footer := NewFooter()
	status.SetTUI(engine)
	ed.SetTUI(engine)
	engine.AddChild(header)
	engine.AddChild(cv)
	engine.AddChild(status)
	engine.AddChild(ed)
	engine.AddChild(footer)
	engine.SetFocus(ed)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	engine.RunLoops()
	t.Cleanup(func() {
		engine.Stop()
		term.Stop()
	})

	engine.ApplySync(func() {
		cv.AddUserMessage("CTX_TUI_BAND_UNIQUE_USER")
		cv.AddAssistantMessage("CTX_TUI_BAND_UNIQUE_ASSISTANT")
		ed.SetText("TUI_BAND_EDITOR_INPUT")
	})
	engine.renderOneFrame()
	return engine, term
}

func tuiBandScreenHasAll(text string, wants []string) bool {
	for _, want := range wants {
		if !strings.Contains(text, want) {
			return false
		}
	}
	return true
}

func assertTUIBandWindowHasSelectorNoContext(t *testing.T, engine *TUI, term *bandOnlyNormalTerm, h int, title string, items ...string) {
	t.Helper()
	emu := emulatorFromWrites(term.Writes(), h, 100)
	text := emuScreenText(emu, h)
	if !tuiBandScreenHasAll(text, append([]string{title, "search>", "TUI_BAND_EDITOR_INPUT"}, items...)) {
		t.Errorf("band-window overlay cells missing selector/editor lines:\n%s", text)
	}
	for _, forbid := range []string{"TUI_MASCOT_HEADER_MARK", "TUI_HEADER_INFO_MARK", "CTX_TUI_BAND_UNIQUE_USER", "CTX_TUI_BAND_UNIQUE_ASSISTANT"} {
		if strings.Contains(text, forbid) {
			t.Errorf("band-window overlay cells leaked context/mascot %q:\n%s", forbid, text)
		}
	}
	// Hardware cursor (when visible) must sit inside the bottom band window.
	// Scene assembly belongs to the command loop; never build it off-loop.
	var bandStart int
	var hasCursor bool
	engine.ApplySync(func() {
		scene := engine.buildSnapshot()
		hasCursor = scene.OverlayCapturesInput && scene.Cursor != nil
		extra := scene.BlocksBandExtra()
		windowH := h - min(scene.ChromeHeight, h-1)
		bandStart = max(0, windowH-extra)
	})
	if hasCursor && (emu.row < bandStart || emu.row >= h) {
		t.Errorf("cursor row %d outside bottom band window [%d, %d)", emu.row, bandStart, h)
	}
}

func assertClosedTUIOverlayClean(t *testing.T, engine *TUI, term *bandOnlyNormalTerm, h int, wmBefore int) {
	t.Helper()
	engine.ApplySync(func() { engine.HideAllOverlaysSync() })
	engine.renderOneFrame()
	text := emuScreenText(emulatorFromWrites(term.Writes(), h, 100), h)
	if !strings.Contains(text, "TUI_BAND_EDITOR_INPUT") {
		t.Errorf("closing selector lost editor band input:\n%s", text)
	}
	for _, stale := range []string{"TUI_SELECTOR_ITEM_ALPHA", "search>", "TUI_SELECTOR_TITLE_MARK"} {
		if strings.Contains(text, stale) {
			t.Errorf("closing selector left stale overlay text %q on band-window screen:\n%s", stale, text)
		}
	}
	if got := engine.compositor.ScrollWatermark(); got != wmBefore {
		t.Fatalf("post-overlay band frame changed c.scrollTop from %d to %d", wmBefore, got)
	}
}

func checkTUIOverlayBandWindowLifecycle(t *testing.T, batch bool) {
	t.Helper()
	const w, h = 100, 30
	engine, term := newCapturingOverlayBandTUI(t, w, h)
	engine.ApplySync(func() { engine.SetBatchPreviewMode(batch) })
	engine.renderOneFrame()
	wmBefore := engine.compositor.ScrollWatermark()

	engine.ApplySync(func() {
		engine.ShowSelector("TUI_SELECTOR_TITLE_MARK", []SelectorItem{
			{Value: "a", Label: "TUI_SELECTOR_ITEM_ALPHA"},
			{Value: "b", Label: "TUI_SELECTOR_ITEM_BETA"},
			{Value: "c", Label: "TUI_SELECTOR_ITEM_GAMMA"},
		}, "")
	})
	engine.renderOneFrame()
	assertTUIBandWindowHasSelectorNoContext(t, engine, term, h,
		"TUI_SELECTOR_TITLE_MARK", "TUI_SELECTOR_ITEM_ALPHA", "TUI_SELECTOR_ITEM_BETA")
	if got := engine.compositor.ScrollWatermark(); got != wmBefore {
		t.Fatalf("TUI overlay frame advanced c.scrollTop from %d to %d (batch=%v)", wmBefore, got, batch)
	}

	assertClosedTUIOverlayClean(t, engine, term, h, wmBefore)

	engine.ApplySync(func() {
		engine.ShowSelector("TUI_SECOND_SELECTOR_TITLE", []SelectorItem{
			{Value: "x", Label: "TUI_SECOND_ITEM_DELTA"},
		}, "")
	})
	engine.renderOneFrame()
	assertTUIBandWindowHasSelectorNoContext(t, engine, term, h,
		"TUI_SECOND_SELECTOR_TITLE", "TUI_SECOND_ITEM_DELTA")
	text := emuScreenText(emulatorFromWrites(term.Writes(), h, 100), h)
	if strings.Contains(text, "TUI_SELECTOR_ITEM_ALPHA") || strings.Contains(text, "TUI_SELECTOR_TITLE_MARK") {
		t.Errorf("reopened selector still shows previous selector lines:\n%s", text)
	}
}

func TestBlocksOnlyTUIOverlayUsesBandWindowWithoutAdvancingWatermark(t *testing.T) {
	for _, mode := range []struct {
		name  string
		batch bool
	}{
		{"normal", false},
		{"batch_preview", true},
	} {
		t.Run(mode.name, func(t *testing.T) { checkTUIOverlayBandWindowLifecycle(t, mode.batch) })
	}
}
