//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package chatplane

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Console (blocks) / Terminal (cells) plane rendering.
//
// bugs.md items 4, 5 and 7: the console page must render the conversation as
// HTML flow content with only the chrome band in #grid, the terminal page must
// show the live cell grid with a scrollback that actually scrolls, and both
// must show an active caret that sits on the input line and follows what is
// typed.
// ---------------------------------------------------------------------------

// consoleState is the page-side snapshot the assertions below read.
type consoleState struct {
	Plane      string  `json:"plane"`
	Rows       int     `json:"rows"`        // #rows row elements
	RowsText   string  `json:"rowsText"`    // their text, concatenated
	GridH      float64 `json:"gridH"`       // #grid height in px
	Chrome     float64 `json:"chrome"`      // --chrome band rows
	CellH      float64 `json:"cellH"`       // --cell-h px
	CellW      float64 `json:"cellW"`       // --cell-w px
	Pad        float64 `json:"pad"`         // --pad px
	SBChildren int     `json:"sbChildren"`  // #scrollback rows
	SBText     string  `json:"sbText"`      // transcript text (bounded)
	CaretHid   bool    `json:"caretHidden"` // #caret.hidden
	CaretLeft  float64 `json:"caretLeft"`   // #caret.style.left px
	CaretTop   float64 `json:"caretTop"`    // #caret.style.top px
	ScrollH    float64 `json:"scrollH"`     // #screen.scrollHeight
	ClientH    float64 `json:"clientH"`     // #screen.clientHeight
	ScrollTop  float64 `json:"scrollTop"`   // #screen.scrollTop
	BlocksText string  `json:"blocksText"`  // #blocks text, bounded
	BlocksHid  bool    `json:"blocksHidden"`
}

// consoleStateJS reads the console page's geometry and caret state in one go.
const consoleStateJS = `(function(){
  var rowsEl = document.getElementById('rows');
  var grid = document.getElementById('grid');
  var caret = document.getElementById('caret');
  var screen = document.getElementById('screen');
  var sb = document.getElementById('scrollback');
  var blocks = document.getElementById('blocks');
  var root = getComputedStyle(document.documentElement);
  function px(v){ var n = parseFloat(v); return isNaN(n) ? 0 : n; }
  var rowsText = '';
  if (rowsEl) {
    for (var i = 0; i < rowsEl.children.length; i++) rowsText += (rowsEl.children[i].textContent || '') + '\n';
  }
  return JSON.stringify({
    plane: document.body.dataset.plane || '',
    rows: rowsEl ? rowsEl.children.length : -1,
    rowsText: rowsText,
    gridH: grid ? grid.offsetHeight : 0,
    chrome: px(root.getPropertyValue('--chrome')),
    cellH: px(root.getPropertyValue('--cell-h')),
    cellW: px(root.getPropertyValue('--cell-w')),
    pad: px(root.getPropertyValue('--pad')),
    sbChildren: sb ? sb.children.length : -1,
    sbText: sb ? (sb.textContent || '').slice(-4000) : '',
    caretHidden: caret ? caret.hidden : null,
    caretLeft: caret ? px(caret.style.left) : -1,
    caretTop: caret ? px(caret.style.top) : -1,
    scrollH: screen ? screen.scrollHeight : 0,
    clientH: screen ? screen.clientHeight : 0,
    scrollTop: screen ? screen.scrollTop : 0,
    blocksText: blocks ? (blocks.textContent || '').slice(-4000) : '',
    blocksHidden: blocks ? blocks.hidden : null,
  });
})()`

// consoleProbe snapshots the page state.
func consoleProbe(t *testing.T, p *page) consoleState {
	t.Helper()
	raw, err := p.evalString(consoleStateJS)
	if err != nil {
		t.Fatalf("console state probe: %v", err)
	}
	var st consoleState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		t.Fatalf("decode console state: %v (%s)", err, raw)
	}
	return st
}

// consoleKeyFor maps one character to the CDP key event descriptor the page's
// keydown handler understands.
func consoleKeyFor(r rune) (key, code string, vk int) {
	switch {
	case r >= 'a' && r <= 'z':
		up := r - 32
		return string(r), "Key" + string(up), int(up)
	case r >= 'A' && r <= 'Z':
		return string(r), "Key" + string(r), int(r)
	case r >= '0' && r <= '9':
		return string(r), "Digit" + string(r), int(r)
	case r == ' ':
		return " ", "Space", 32
	case r == '/':
		return "/", "Slash", 191
	case r == '-':
		return "-", "Minus", 189
	default:
		return string(r), "", int(r)
	}
}

// consoleType types text into the terminal the way a keyboard does: one real
// key event per character, so the server-side key encoder sees what a browser
// sends.
func consoleType(t *testing.T, p *page, text string) {
	t.Helper()
	for _, r := range text {
		key, code, vk := consoleKeyFor(r)
		if err := p.pressKey(key, code, vk, string(r), 0); err != nil {
			t.Fatalf("pressKey %q: %v", r, err)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// openConsolePage loads a console (blocks or cells) page and waits until the
// server has shipped a live screen.
func openConsolePage(t *testing.T, srv *chatServer, sid, plane string) *page {
	t.Helper()
	if sid == "" {
		t.Fatal("server has no live session id")
	}
	p := newBrowserPage(t, sessionURL(srv.baseURL, sid, ""))
	if err := p.waitFor("console live", 30*time.Second,
		`document.body.dataset.plane === '`+plane+`' &&
		 document.getElementById('status') && document.getElementById('status').dataset.state === 'live' &&
		 document.getElementById('rows') && document.getElementById('rows').children.length > 0`); err != nil {
		t.Fatalf("console %s page not live: %v (%s)", plane, err, p.diag())
	}
	return p
}

// waitFrameSettled waits for the console screen to stop changing.
func waitFrameSettled(t *testing.T, p *page, what string, timeout time.Duration, cond string) {
	t.Helper()
	if err := p.waitFor(what, timeout, cond); err != nil {
		t.Fatalf("%s: %v (state=%+v)", what, err, consoleProbe(t, p))
	}
}

// approximate reports whether a and b are within a pixel of each other.
func approximate(a, b float64) bool { return math.Abs(a-b) <= 1.5 }

// consoleFocus clicks #grid so keystrokes reach the console editor.
func consoleFocus(t *testing.T, p *page) {
	t.Helper()
	if err := p.click("#grid"); err != nil {
		t.Fatalf("focus grid: %v", err)
	}
}

// consoleTypeEchoed types text and waits until the console renders it.
func consoleTypeEchoed(t *testing.T, p *page, text string) {
	t.Helper()
	consoleType(t, p, text)
	waitFrameSettled(t, p, "typed text echoed", 5*time.Second,
		`document.getElementById('grid').textContent.indexOf('`+text+`') >= 0`)
}

// consoleRun types one prompt into the console editor and submits it.
func consoleRun(t *testing.T, p *page, text string) {
	t.Helper()
	consoleTypeEchoed(t, p, text)
	if err := p.pressEnter(); err != nil {
		t.Fatalf("press Enter (%s): %v", text, err)
	}
}

// waitReply waits for the mock assistant reply to land on the console surface
// (whichever pane the plane renders it in).
func waitReply(t *testing.T, p *page) {
	t.Helper()
	waitFrameSettled(t, p, "assistant reply", 30*time.Second,
		`['scrollback', 'rows', 'blocks'].map(function(id){
		   var el = document.getElementById(id); return el ? el.textContent : '';
		 }).join('').indexOf('DEFAULT-MOCK-OK') >= 0`)
	time.Sleep(300 * time.Millisecond)
}

// assertBandOnlyGrid fails unless #grid holds only the chrome band: chrome rows,
// no mascot or transcript cells, and a box exactly band-tall.
func assertBandOnlyGrid(t *testing.T, st consoleState, when string) {
	t.Helper()
	if st.Chrome <= 0 {
		t.Fatalf("%s: band height (--chrome) not published: %+v", when, st)
	}
	if st.Rows != int(st.Chrome) {
		t.Fatalf("%s: #rows holds %d rows, want the chrome band height %.0f: %+v", when, st.Rows, st.Chrome, st)
	}
	if strings.Contains(st.RowsText, "▄▄") {
		t.Fatalf("%s: #grid holds mascot artwork: %.200q", when, st.RowsText)
	}
	// .grid is the footer band: chrome rows plus its vertical padding, never
	// the whole screen.
	if want := st.Chrome*st.CellH + st.Pad; !approximate(st.GridH, want) {
		t.Fatalf("%s: #grid height %.1f is not the chrome band (%.0f rows x %.1f + %.0f pad = %.1f): %+v",
			when, st.GridH, st.Chrome, st.CellH, st.Pad, want, st)
	}
}

// TestConsolePlaneBlocksShowsConversationInBlocksWithBandOnlyGrid is bugs.md
// item 4: on the console page the conversation is #blocks (HTML flow) and
// #grid holds only the chrome band — no transcript or mascot cells.
func TestConsolePlaneBlocksShowsConversationInBlocksWithBandOnlyGrid(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "console-blocks", extraArgs: []string{"--server-ui", "blocks"}})
	p := openConsolePage(t, srv, serverSessionID(srv), "blocks")

	boot := consoleProbe(t, p)
	if boot.BlocksHid {
		t.Fatalf("#blocks is hidden on the console page: %+v", boot)
	}
	assertBandOnlyGrid(t, boot, "at boot")

	// Drive one prompt through the band editor (the band rows) and watch the
	// conversation land in #blocks — never in #grid.
	consoleFocus(t, p)
	consoleRun(t, p, "bandprobe1")
	waitReply(t, p)

	after := consoleProbe(t, p)
	if !strings.Contains(after.BlocksText, "bandprobe1") {
		t.Fatalf("console page did not render the user prompt as a block: %.300q", after.BlocksText)
	}
	if !strings.Contains(after.BlocksText, "DEFAULT-MOCK-OK") {
		t.Fatalf("console page did not render the assistant reply as a block: %.300q", after.BlocksText)
	}
	if strings.Contains(after.RowsText, "DEFAULT-MOCK-OK") {
		t.Fatalf("conversation leaked into #grid: %.200q", after.RowsText)
	}
	assertBandOnlyGrid(t, after, "after a turn")
}

// TestConsolePlaneCursorVisibleOnInputLine is bugs.md item 5: both console
// surfaces show the active caret, and it follows the input line as text is
// typed (positioned on the editor row at the cursor's column).
func TestConsolePlaneCursorVisibleOnInputLine(t *testing.T) {
	for _, plane := range []string{"blocks", "cells"} {
		plane := plane
		t.Run(plane, func(t *testing.T) { assertCaretFollowsInputLine(t, plane) })
	}
}

// assertCaretFollowsInputLine opens one console surface, types into the editor
// and checks the caret is visible and carried by the input row at the cursor's
// column.
func assertCaretFollowsInputLine(t *testing.T, plane string) {
	t.Helper()
	srv := newTestServer(t, serverSpec{label: "console-caret-" + plane, extraArgs: []string{"--server-ui", plane}})
	p := openConsolePage(t, srv, serverSessionID(srv), plane)

	boot := consoleProbe(t, p)
	if boot.CaretHid {
		t.Fatalf("caret is hidden at boot on the %s plane: %+v", plane, boot)
	}
	if boot.CellW <= 0 || boot.CellH <= 0 {
		t.Fatalf("cell metrics not published: %+v", boot)
	}

	consoleFocus(t, p)
	const typed = "cze"
	consoleTypeEchoed(t, p, typed)

	st := consoleProbe(t, p)
	if st.CaretHid {
		t.Fatalf("caret hidden after typing on the %s plane: %+v", plane, st)
	}
	// The caret sits after the typed text: PAD + len x cell width.
	wantLeft := st.Pad + float64(len(typed))*st.CellW
	if !approximate(st.CaretLeft, wantLeft) {
		t.Fatalf("%s caret left %.2f, want %.2f (PAD + %d cells): %+v",
			plane, st.CaretLeft, wantLeft, len(typed), st)
	}
	// The caret rides the row element that holds the typed text — the input
	// line — not merely somewhere in the grid.
	rowIdx, ok := rowsChildContaining(t, p, typed)
	if !ok {
		t.Fatalf("no #rows child holds the typed text %q", typed)
	}
	// The cells plane keeps the grid's top padding in the caret offset; the
	// blocks band has none (padding-top: 0).
	wantTop := float64(rowIdx) * st.CellH
	if plane == "cells" {
		wantTop += st.Pad
	}
	if !approximate(st.CaretTop, wantTop) {
		t.Fatalf("%s caret top %.2f, want %.2f (input row %d): %+v",
			plane, st.CaretTop, wantTop, rowIdx, st)
	}
}

// rowsChildContaining returns the index of the #rows child whose text holds
// needle.
func rowsChildContaining(t *testing.T, p *page, needle string) (int, bool) {
	t.Helper()
	expr := fmt.Sprintf(`(function(){
  var rows = document.getElementById('rows').children;
  for (var i = 0; i < rows.length; i++) {
    if ((rows[i].textContent || '').indexOf(%q) >= 0) return String(i);
  }
  return '';
})()`, needle)
	got, err := p.evalString(expr)
	if err != nil || got == "" {
		return -1, false
	}
	var idx int
	if _, err := fmt.Sscanf(got, "%d", &idx); err != nil {
		return -1, false
	}
	return idx, true
}

// assertCellsGridIsWholeScreen fails unless the cells plane #rows is the whole
// live screen: every row the geometry asks for, mascot included.
func assertCellsGridIsWholeScreen(t *testing.T, st consoleState) {
	t.Helper()
	// The cells plane renders the WHOLE screen: far more rows than the chrome
	// band, matching the layout the browser computed.
	if st.Rows <= 20 {
		t.Fatalf("cells plane #rows holds only %d rows (a band?), want the whole screen: %+v", st.Rows, st)
	}
	// The screen box carries --pad above and below the row stack.
	wantRows := int(math.Floor((st.ClientH - 2*st.Pad) / st.CellH))
	if st.Rows != wantRows {
		t.Fatalf("cells plane #rows holds %d rows, want the %d rows the screen geometry asks for: %+v",
			st.Rows, wantRows, st)
	}
	if !strings.Contains(st.RowsText, "▄▄") {
		t.Fatalf("cells plane does not render the live screen (mascot missing): %.200q", st.RowsText)
	}
	if st.CaretHid {
		t.Fatalf("caret hidden on the cells plane: %+v", st)
	}
}

// setScreenScrollTop writes #screen.scrollTop and lets the browser apply it.
func setScreenScrollTop(t *testing.T, p *page, top float64) {
	t.Helper()
	if _, err := p.eval(fmt.Sprintf(
		`(function(){ document.getElementById('screen').scrollTop = %g; return true; })()`, top)); err != nil {
		t.Fatalf("set scrollTop %g: %v", top, err)
	}
	time.Sleep(250 * time.Millisecond)
}

// assertScrollbackScrolls fails unless scrolled-off output accumulated in
// #scrollback and #screen really scrolls through it.
func assertScrollbackScrolls(t *testing.T, p *page) {
	t.Helper()
	st := consoleProbe(t, p)
	if st.SBChildren <= 0 {
		t.Fatalf("#scrollback holds no rows after overflowing output: %+v", st)
	}
	if st.ScrollH <= st.ClientH {
		t.Fatalf("#screen has no scroll range: scrollHeight=%.0f clientHeight=%.0f", st.ScrollH, st.ClientH)
	}
	// The scroll offset must stick where the user put it: the terminal is
	// driven by the browser's own scroll container, so a re-render must not
	// snap it back.
	setScreenScrollTop(t, p, 120)
	if got := consoleProbe(t, p); !approximate(got.ScrollTop, 120) {
		t.Fatalf("scrollTop write did not stick: got %.0f, want 120 (scrollHeight=%.0f clientHeight=%.0f)",
			got.ScrollTop, got.ScrollH, got.ClientH)
	}
	// Scrolling back to the top is reachable too (the range is real).
	setScreenScrollTop(t, p, 0)
	if got := consoleProbe(t, p); !approximate(got.ScrollTop, 0) {
		t.Fatalf("scrollTop = %.0f after scrolling to the top, want 0", got.ScrollTop)
	}
}

// TestTerminalPlaneShowsLiveGridWithScrollingScrollback is bugs.md items 4 and
// 7 for the cells plane: #rows is the whole live screen (not a band), scrolled
// off output accumulates in #scrollback, and the screen really scrolls through
// it.
func TestTerminalPlaneShowsLiveGridWithScrollingScrollback(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "console-cells", extraArgs: []string{"--server-ui", "cells"}})
	p := openConsolePage(t, srv, serverSessionID(srv), "cells")

	assertCellsGridIsWholeScreen(t, consoleProbe(t, p))

	consoleFocus(t, p)
	// Produce more output than the screen holds so rows scroll off the top.
	consoleRun(t, p, "/help")
	waitFrameSettled(t, p, "scrollback accumulated", 15*time.Second,
		`document.getElementById('scrollback').children.length > 0`)

	// Two prompts afterwards: the conversation keeps flowing into the
	// transcript the user can scroll through.
	for _, prompt := range []string{"scroll-a", "scroll-b"} {
		consoleRun(t, p, prompt)
		waitReply(t, p)
	}
	assertScrollbackScrolls(t, p)
}
