// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/tui"
)

type overlayMascotHeader struct {
	lines []string
}

func (h *overlayMascotHeader) Render(int) []string { return h.lines }
func (h *overlayMascotHeader) HandleInput(string)  {}
func (h *overlayMascotHeader) Invalidate()         {}

func newOverlayContextBlocksEngine(t *testing.T, cols, rows int) (*tui.TUI, *VirtualTerminal, *overlayBlocksSink) {
	t.Helper()
	vt := NewVirtualTerminal(cols, rows)
	vt.SetPlane(PlaneBlocks)
	sink := &overlayBlocksSink{}
	vt.SetSink(sink)

	engine := tui.NewTUI(vt)
	header := &overlayMascotHeader{lines: []string{
		"▄▄▄▄ MASCOT_UNIQUE_OVERLAY_TOKEN ▄▄▄▄",
		"HEADER_META_UNIQUE_OVERLAY_TOKEN",
	}}
	cv := tui.NewChatViewport()
	status := tui.NewStatusMsg()
	ed := tui.NewEditor()
	footer := tui.NewFooter()
	status.SetTUI(engine)
	ed.SetTUI(engine)
	engine.AddChild(header)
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
		cv.AddUserMessage("CTX_UNIQUE_USER_1")
		cv.AddAssistantMessage("CTX_UNIQUE_ASSISTANT_1")
		ed.SetText("BAND_EDITOR_ECHO_TOKEN")
	})
	return engine, vt, sink
}

var overlayForbiddenContextNeedles = []string{
	"CTX_UNIQUE_USER_1",
	"CTX_UNIQUE_ASSISTANT_1",
	"MASCOT_UNIQUE_OVERLAY_TOKEN",
	"HEADER_META_UNIQUE_OVERLAY_TOKEN",
	"▄",
}

func textHasAll(text string, needles []string) bool {
	for _, n := range needles {
		if !strings.Contains(text, n) {
			return false
		}
	}
	return true
}

func textHasNone(text string, needles []string) bool {
	for _, n := range needles {
		if strings.Contains(text, n) {
			return false
		}
	}
	return true
}

func rowsWithoutContextOrMascot(rows []string) bool {
	return textHasNone(strings.Join(rows, "\n"), overlayForbiddenContextNeedles)
}

func cleanOverlayBandWindowState(rows []string, ovl bool, chrome int, needles ...string) bool {
	if !ovl || chrome <= 0 || chrome > len(rows) || !rowsWithoutContextOrMascot(rows) {
		return false
	}
	return textHasAll(strings.Join(visibleBandWindow(rows, chrome), "\n"), needles)
}

func assertWindowChromePartition(t *testing.T, vt *VirtualTerminal, win []string, chrome int, overlayNeeds []string) {
	t.Helper()
	vt.blocksMu.Lock()
	baseChromeH := vt.observed.Chrome
	bandExtra := vt.observed.BandExtra
	vt.blocksMu.Unlock()
	if chrome != baseChromeH+bandExtra {
		t.Fatalf("frame.Chrome = %d, want baseChrome(%d) + BandExtra(%d) = %d", chrome, baseChromeH, bandExtra, baseChromeH+bandExtra)
	}
	if baseChromeH <= 0 || baseChromeH > chrome {
		t.Fatalf("unexpected baseChrome partition %d inside window chrome %d", baseChromeH, chrome)
	}
	chromePart := strings.Join(win[len(win)-baseChromeH:], "\n")
	overlayPart := strings.Join(win[:len(win)-baseChromeH], "\n")
	if !strings.Contains(chromePart, "BAND_EDITOR_ECHO_TOKEN") {
		t.Fatalf("editor band missing from bottom baseChrome rows of window:\n%s", strings.Join(win, "\n"))
	}
	if !textHasAll(overlayPart, overlayNeeds) {
		t.Fatalf("overlay band rows above base chrome missing %v:\n%s", overlayNeeds, overlayPart)
	}
}

func assertAttachMatchesWindow(t *testing.T, vt *VirtualTerminal, winText string, chrome int) {
	t.Helper()
	attach := vt.AttachFrame(PlaneBlocks)
	if !attach.Overlay || attach.Chrome != chrome {
		t.Fatalf("AttachFrame chrome/overlay = (%d, %v), want (%d, true)", attach.Chrome, attach.Overlay, chrome)
	}
	aRows, _, aChrome := browserRowsFromFrames([]*Frame{attach})
	if aChrome != chrome || strings.Join(visibleBandWindow(aRows, aChrome), "\n") != winText {
		t.Fatalf("AttachFrame bottom window differs from live patched #rows bottom window (aChrome=%d chrome=%d)", aChrome, chrome)
	}
}

func assertCleanOverlayBottomWindow(t *testing.T, vt *VirtualTerminal, rows []string, chrome int, title string, items ...string) {
	t.Helper()
	if chrome <= 0 || chrome > len(rows) {
		t.Fatalf("invalid band chrome window height %d (totalRows=%d)", chrome, len(rows))
	}
	if !rowsWithoutContextOrMascot(rows) {
		t.Fatalf("#rows contains conversation context or mascot/header cells:\n%s", strings.Join(rows, "\n"))
	}
	win := visibleBandWindow(rows, chrome)
	winText := strings.Join(win, "\n")
	needs := append([]string{title, "search>"}, items...)
	if !textHasAll(winText, needs) {
		t.Fatalf("bottom window missing one of %v:\n%s", needs, winText)
	}
	assertWindowChromePartition(t, vt, win, chrome, needs)
	assertAttachMatchesWindow(t, vt, winText, chrome)
}

func waitForContextBlocksSynced(t *testing.T, vt *VirtualTerminal) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		journal := vt.AttachFrame(PlaneBlocks).Blocks
		found := false
		for _, op := range journal {
			if strings.Contains(op.Text, "CTX_UNIQUE_USER_1") {
				found = true
			}
		}
		if found {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for context blocks to sync to tracker")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func newOverlayClientHarness(t *testing.T) *clientHarness {
	t.Helper()
	h := newClientHarnessIn(t, "blocks")
	if _, err := h.vm.RunString(`
(function(){
  document.createTextNode = function(t){ return { nodeType: 3, textContent: String(t), children: [] }; };
  var s = window.__el('screen'), cls = {};
  s.classList = {
    toggle: function(n, on){ if (on) cls[n] = true; else delete cls[n]; },
    contains: function(n){ return !!cls[n]; },
    add: function(n){ cls[n] = true; },
    remove: function(n){ delete cls[n]; }
  };
  window.__cssVars = {};
  document.documentElement.style.setProperty = function(k, v){ window.__cssVars[k] = String(v); };
})()`); err != nil {
		t.Fatalf("install classList/cssVars stub: %v", err)
	}
	return h
}

func runOverlayAppJSChecks(t *testing.T, vt *VirtualTerminal, chrome int) {
	t.Helper()
	h := newOverlayClientHarness(t)
	codec := NewFrameCodec()
	b, err := codec.EncodeFrame(vt.AttachFrame(PlaneBlocks))
	if err != nil {
		t.Fatalf("encode attach frame: %v", err)
	}
	h.deliver(t, string(b))

	blocksText := h.text(t, h.el(t, "blocks"))
	for _, want := range []string{"MASCOT_UNIQUE_OVERLAY_TOKEN", "CTX_UNIQUE_USER_1", "CTX_UNIQUE_ASSISTANT_1"} {
		if strings.Count(blocksText, want) != 1 {
			t.Fatalf("#blocks should render %q exactly once, got count=%d:\n%s", want, strings.Count(blocksText, want), blocksText)
		}
	}
	res, err := h.vm.RunString(`window.__el('screen').classList.contains('overlay-mode')`)
	if err != nil || !res.ToBoolean() {
		t.Fatalf("app.js did not enter overlay-mode: err=%v", err)
	}
	cssChrome, err := h.vm.RunString(`window.__cssVars['--chrome']`)
	if err != nil || cssChrome.String() != strconv.Itoa(chrome) {
		t.Fatalf("app.js --chrome = %v (err=%v), want %d", cssChrome, err, chrome)
	}
}

func baselineBandChrome(t *testing.T, sink *overlayBlocksSink) int {
	t.Helper()
	_, ovl, chrome := pollOverlayBrowserState(sink, 2*time.Second, func(rows []string, ovl bool, chrome int) bool {
		return bandEditorVisible(rows, ovl, chrome) && chrome > 0
	})
	if ovl || chrome <= 0 {
		t.Fatalf("setup: baseline band not ready: ovl=%v chrome=%d", ovl, chrome)
	}
	return chrome
}

func showSessionPicker(engine *tui.TUI) {
	engine.ApplySync(func() {
		engine.ShowSelector("Select session: UNIQUE_SESSION_TITLE_MARK", []tui.SelectorItem{
			{Value: "a", Label: "OVERLAY_ITEM_ALPHA"},
			{Value: "b", Label: "OVERLAY_ITEM_BETA"},
			{Value: "c", Label: "OVERLAY_ITEM_GAMMA"},
		}, "")
	})
}

func assertEscapeRestoredBaseBand(t *testing.T, vt *VirtualTerminal, baseChrome int) {
	t.Helper()
	vt.Input("\x1b")
	rows, ovl, chrome := pollOverlayBrowserState(sinkOf(vt), 3*time.Second, func(rows []string, ovl bool, chrome int) bool {
		return bandRestoredAfterEscape(rows, ovl, chrome, baseChrome)
	})
	if !bandRestoredAfterEscape(rows, ovl, chrome, baseChrome) {
		t.Fatalf("Escape did not restore clean base band (ovl=%v chrome=%d base=%d):\n%s",
			ovl, chrome, baseChrome, strings.Join(visibleBandWindow(rows, chrome), "\n"))
	}
}

func sinkOf(vt *VirtualTerminal) *overlayBlocksSink {
	vt.mu.RLock()
	defer vt.mu.RUnlock()
	return vt.sink.(*overlayBlocksSink)
}

func bandRestoredAfterEscape(rows []string, ovl bool, chrome, baseChrome int) bool {
	if ovl || chrome != baseChrome || !rowsWithoutContextOrMascot(rows) {
		return false
	}
	return containsEditorLine(rows, chrome, "BAND_EDITOR_ECHO_TOKEN") &&
		textHasNone(bandWindowText(rows, chrome), []string{"search>", "OVERLAY_ITEM_ALPHA", "UNIQUE_SESSION_TITLE_MARK"})
}

func checkSelectorOverlayWindowLifecycle(t *testing.T, batch bool) {
	t.Helper()
	engine, vt, sink := newOverlayContextBlocksEngine(t, 100, 30)
	waitForContextBlocksSynced(t, vt)
	if batch {
		engine.ApplySync(func() { engine.SetBatchPreviewMode(true) })
	}
	baseChrome := baselineBandChrome(t, sink)

	showSessionPicker(engine)
	wantNeeds := []string{"Select session: UNIQUE_SESSION_TITLE_MARK", "search>", "OVERLAY_ITEM_ALPHA", "OVERLAY_ITEM_BETA", "BAND_EDITOR_ECHO_TOKEN"}
	rows, ovl, chrome := pollOverlayBrowserState(sink, 3*time.Second, func(rows []string, ovl bool, chrome int) bool {
		return cleanOverlayBandWindowState(rows, ovl, chrome, wantNeeds...)
	})
	if !cleanOverlayBandWindowState(rows, ovl, chrome, wantNeeds...) {
		t.Fatalf("overlay compact window not clean/visible (batch=%v ovl=%v chrome=%d totalRows=%d):\n%s",
			batch, ovl, chrome, len(rows), strings.Join(rows, "\n"))
	}
	assertCleanOverlayBottomWindow(t, vt, rows, chrome,
		"Select session: UNIQUE_SESSION_TITLE_MARK", "OVERLAY_ITEM_ALPHA", "OVERLAY_ITEM_BETA", "OVERLAY_ITEM_GAMMA")
	runOverlayAppJSChecks(t, vt, chrome)

	assertEscapeRestoredBaseBand(t, vt, baseChrome)

	engine.ApplySync(func() {
		engine.ShowSelector("SECOND_SESSION_PICKER_TITLE", []tui.SelectorItem{
			{Value: "z", Label: "SECOND_PICKER_ITEM_ZETA"},
		}, "")
	})
	secondNeeds := []string{"SECOND_SESSION_PICKER_TITLE", "search>", "SECOND_PICKER_ITEM_ZETA", "BAND_EDITOR_ECHO_TOKEN"}
	rows, ovl, chrome = pollOverlayBrowserState(sink, 3*time.Second, func(rows []string, ovl bool, chrome int) bool {
		return cleanOverlayBandWindowState(rows, ovl, chrome, secondNeeds...) &&
			!strings.Contains(bandWindowText(rows, chrome), "OVERLAY_ITEM_ALPHA")
	})
	if !cleanOverlayBandWindowState(rows, ovl, chrome, secondNeeds...) ||
		strings.Contains(bandWindowText(rows, chrome), "OVERLAY_ITEM_ALPHA") {
		t.Fatalf("reopened selector not clean (ovl=%v chrome=%d):\n%s", ovl, chrome, bandWindowText(rows, chrome))
	}
	assertCleanOverlayBottomWindow(t, vt, rows, chrome, "SECOND_SESSION_PICKER_TITLE", "SECOND_PICKER_ITEM_ZETA")
}

func TestBlocksPlaneSelectorOverlayRendersCompactWindowWithoutContextRepeat(t *testing.T) {
	for _, mode := range []struct {
		name  string
		batch bool
	}{
		{"normal", false},
		{"batch_preview", true},
	} {
		t.Run(mode.name, func(t *testing.T) { checkSelectorOverlayWindowLifecycle(t, mode.batch) })
	}
}

func installClientClassListStub(t *testing.T, h *clientHarness) {
	t.Helper()
	if _, err := h.vm.RunString(`
(function(){
  var s = window.__el('screen'), cls = {};
  s.classList = {
    toggle: function(n, on){ if (on) cls[n] = true; else delete cls[n]; },
    contains: function(n){ return !!cls[n]; },
    add: function(n){ cls[n] = true; },
    remove: function(n){ delete cls[n]; }
  };
})()`); err != nil {
		t.Fatalf("install classList stub: %v", err)
	}
}

func TestBlocksPlaneOverlayCaretStaysInsideBandWindow(t *testing.T) {
	h := newClientHarnessIn(t, "blocks")
	installClientClassListStub(t, h)
	caretEl := h.el(t, "caret")
	codec := NewFrameCodec()
	send := func(seq uint64, ovl bool, chrome, curRow int) {
		f := &Frame{
			Seq: seq, Cols: 100, Rows: 30, Full: true,
			Chrome: chrome, Overlay: ovl,
			Cursor: Cursor{Row: curRow, Col: 8, Visible: true},
		}
		b, err := codec.EncodeFrame(f)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		h.deliver(t, string(b))
	}
	topOf := func() string { return caretEl.Get("style").ToObject(h.vm).Get("top").String() }

	// Overlay band window: chrome=10 of 30 rows -> bottom window covers screen
	// rows [20, 30). Cursor at screen row 24 is window-relative row 4.
	send(1, true, 10, 24)
	if caretEl.Get("hidden").ToBoolean() || topOf() != "64px" {
		t.Fatalf("overlay caret inside window: hidden=%v top=%s, want visible 64px",
			caretEl.Get("hidden").ToBoolean(), topOf())
	}

	// Cursor above the bottom window (row 5 < 20) must not be drawn over #blocks.
	send(2, true, 10, 5)
	if !caretEl.Get("hidden").ToBoolean() {
		t.Fatal("caret visible above overlay band window")
	}

	// Non-overlay band behavior unchanged: chrome=6 -> window [24, 30), row 25 -> rel 1.
	send(3, false, 6, 25)
	if caretEl.Get("hidden").ToBoolean() || topOf() != "16px" {
		t.Fatalf("non-overlay band caret wrong: hidden=%v top=%s",
			caretEl.Get("hidden").ToBoolean(), topOf())
	}
}
