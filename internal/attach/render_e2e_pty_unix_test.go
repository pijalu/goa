//go:build darwin || linux

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package attach

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/pijalu/goa/internal/webui"
	"github.com/pijalu/goa/tui"
)

// This file is the end-to-end rendering gate for `goa attach`: a real server
// is attached over a real WebSocket by the real attach client, whose screen
// bytes flow through a real pseudo-terminal into tui's own terminal emulator.
// A deterministic workload (multi-line styled output, status/spinner churn,
// transcript scrolls, resizes) must leave the attached screen and scrollback
// byte-for-byte equal to the server's own grid: no duplicated or garbled rows.

const (
	e2eCols, e2eRows = 40, 8
	e2eSession       = "e2e-attach-session"
)

// e2eHarness owns one end-to-end run: the live server, the PTY the client
// writes into, the emulator decoding those bytes, and the attach client.
type e2eHarness struct {
	t         *testing.T
	vt        *webui.VirtualTerminal
	srv       *webui.Server
	serverURL string
	master    *os.File
	term      *e2eTerminal
	emu       *tui.TermEmulator
	mu        sync.Mutex
	raw       strings.Builder
}

// TestAttachPTYEndToEnd runs the whole scenario; each phase is a helper whose
// workload ends in a settle() against the server's own grid.
func TestAttachPTYEndToEnd(t *testing.T) {
	h := newE2EHarness(t)
	h.settle("attach") // phase A: the authoritative snapshot painted a clean screen
	h.churnStyledOutput()
	h.churnSpinner()
	h.churnScrollback()
	h.churnResize()
	h.churnFullRepublish()
}

// newE2EHarness wires server, PTY and attach client, and returns once the
// client is on (the hub sees a cells attachment).
func newE2EHarness(t *testing.T) *e2eHarness {
	t.Helper()
	h := &e2eHarness{t: t}
	h.startServer()
	h.startPTY()
	h.startAttachClient()
	waitFor(t, "attach connects", func() bool {
		return h.srv.Hub().HasClientsFor(webui.PlaneCells)
	})
	return h
}

func (h *e2eHarness) startServer() {
	h.vt = webui.NewVirtualTerminal(e2eCols, e2eRows)
	h.srv = webui.NewServer(h.vt, e2eCols, e2eRows, webui.ServerOptions{
		SessionID: func() string { return e2eSession },
	})
	ts := httptest.NewServer(h.srv.Handler())
	h.serverURL = ts.URL
	h.t.Cleanup(ts.Close)
}

func (h *e2eHarness) startPTY() {
	master, slave, err := pty.Open()
	if err != nil {
		h.t.Fatalf("open PTY: %v", err)
	}
	h.t.Cleanup(func() { _ = master.Close() })
	h.t.Cleanup(func() { _ = slave.Close() })
	if err := pty.Setsize(master, &pty.Winsize{Rows: e2eRows, Cols: e2eCols}); err != nil {
		h.t.Fatalf("set PTY size: %v", err)
	}
	h.master = master
	// The outer terminal emulator: whatever a real terminal would decode
	// from the client's byte stream. Its reader goroutine feeds it while
	// the assertions read it, hence the mutex.
	h.emu = tui.NewTermEmulator(e2eRows, e2eCols)
	h.term = newE2ETerminal(slave, e2eCols, e2eRows)
	go h.readMaster(master)
}

// readMaster consumes the PTY the way a real terminal would, feeding both the
// emulator and the raw byte capture used in failure reports.
func (h *e2eHarness) readMaster(master *os.File) {
	buf := make([]byte, 8192)
	for {
		n, err := master.Read(buf)
		if n > 0 {
			h.ingest(string(buf[:n]))
		}
		if err != nil {
			return
		}
	}
}

func (h *e2eHarness) ingest(chunk string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.emu.Process(chunk)
	h.raw.WriteString(chunk)
}

func (h *e2eHarness) startAttachClient() {
	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() {
		runErr <- Run(ctx, Options{
			Server:         h.serverURL,
			Session:        e2eSession,
			Plane:          "cells",
			ReconnectDelay: 20 * time.Millisecond,
		}, h.term)
	}()
	h.t.Cleanup(func() {
		cancel()
		h.awaitClientExit(runErr)
	})
}

func (h *e2eHarness) awaitClientExit(runErr <-chan error) {
	select {
	case err := <-runErr:
		if err != nil && !errors.Is(err, context.Canceled) {
			h.t.Errorf("attach client ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		h.t.Error("attach client did not stop after cancel")
	}
}

// probeAgrees snapshots the attached terminal under the reader lock and
// compares it wholesale with the server grid.
func (h *e2eHarness) probeAgrees() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return e2eScreensAgree(h.emu, h.vt.Grid())
}

// settle waits until the attached screen matches the server's own grid
// for a few consecutive probes (so mid-flight frames can't fake a pass).
func (h *e2eHarness) settle(phase string) {
	h.t.Helper()
	matches := 0
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if h.probeAgrees() {
			matches++
			if matches == 3 {
				return
			}
		} else {
			matches = 0
		}
		time.Sleep(15 * time.Millisecond)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.t.Fatalf("phase %q: attached screen never matched the server grid\n%s\nRAW TAIL: %q",
		phase, e2eDump(h.emu, h.vt.Grid()), tailOf(h.raw.String(), 3000))
}

// churnStyledOutput is phase B: multi-line styled output, engine-style —
// absolute cursor positioning, SGR runs, a full-width rule row (the
// pending-wrap hazard), hidden caret while painting.
func (h *e2eHarness) churnStyledOutput() {
	h.t.Helper()
	h.vt.WriteString(e2eStyledFrame())
	h.settle("multi-line output")
}

func e2eStyledFrame() string {
	var b strings.Builder
	b.WriteString("\x1b[2J\x1b[H\x1b[?25l")
	b.WriteString("\x1b[1;1H\x1b[2m2026-12-28 10:00:01\x1b[0m session started")
	b.WriteString("\x1b[2;1H\x1b[1;31mERROR\x1b[0m upstream refused (retry 1/3)")
	b.WriteString("\x1b[3;1H" + strings.Repeat("─", e2eCols)) // full-width row
	b.WriteString("\x1b[4;1H\x1b[7m inverted \x1b[0m normal again")
	b.WriteString("\x1b[5;1Htranscript line five")
	b.WriteString("\x1b[6;1Htranscript line six")
	b.WriteString("\x1b[7;1Htranscript line seven")
	b.WriteString("\x1b[8;1H\x1b[1m›\x1b[0m \x1b[?25h")
	return b.String()
}

// churnSpinner is phase C: status/spinner churn — the bottom row repaints
// over and over with rotating glyphs, changing styles and caret visibility,
// exactly the traffic a running engine produces.
func (h *e2eHarness) churnSpinner() {
	h.t.Helper()
	spinners := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	for i := 0; i < 40; i++ {
		h.vt.WriteString(e2eSpinnerFrame(spinners, i))
	}
	h.settle("spinner churn")
}

func e2eSpinnerFrame(spinners []string, i int) string {
	vis := "\x1b[?25l"
	if i%7 == 0 {
		vis = "\x1b[?25h"
	}
	style := "\x1b[36m"
	if i%5 == 0 {
		style = "\x1b[1;35m"
	}
	return fmt.Sprintf("\x1b[8;1H\x1b[2K%s %sworking hard (%03d)%s%s",
		spinners[i%len(spinners)], style, i, "\x1b[0m", vis)
}

// churnScrollback is phase D: transcript scrolls — new rows push older ones
// into the scrollback, shipped as transcript batches and replayed into the
// terminal's native scrollback.
func (h *e2eHarness) churnScrollback() {
	h.t.Helper()
	for i := 0; i < 24; i++ {
		h.vt.WriteString(fmt.Sprintf("\x1b[8;1Hscrolled transcript row %03d\x1b[0m\n", i))
	}
	h.settle("scrollback churn")
}

// churnResize is phase E: the terminal shrinks, the server re-renders at the
// new geometry, then it grows back. The screen and the scrollback must agree
// with the server grid at every step.
func (h *e2eHarness) churnResize() {
	h.t.Helper()
	h.resize(30, 6)
	h.vt.WriteString("\x1b[2J\x1b[H\x1b[1;1H\x1b[1mrepainted\x1b[0m at 30x6\x1b[2;1H" + strings.Repeat("=", 30))
	h.settle("resize down")
	h.resize(e2eCols, e2eRows)
	h.vt.WriteString("\x1b[2J\x1b[H\x1b[1;1Hback at full size\x1b[3;1H" + strings.Repeat("─", e2eCols) + "\x1b[4;1Htail row")
	h.settle("resize up")
}

func (h *e2eHarness) resize(cols, rows int) {
	h.t.Helper()
	if err := pty.Setsize(h.master, &pty.Winsize{Rows: uint16(rows), Cols: uint16(cols)}); err != nil {
		h.t.Fatalf("resize PTY: %v", err)
	}
	h.mu.Lock()
	h.emu.Resize(cols, rows)
	h.mu.Unlock()
	h.term.setSize(cols, rows)
	h.term.fireResize()
}

// churnFullRepublish is phase F: frame idempotence — the server re-publishes
// the full frame (what a reconnect or resync triggers) and the screen must
// not change: a repaint that duplicated or shifted rows would fail the
// settle check against the same grid.
func (h *e2eHarness) churnFullRepublish() {
	h.t.Helper()
	h.vt.WriteString("\x1b[8;1H\x1b[2K\x1b[32mfinal status\x1b[0m row")
	h.settle("before full republish")
	h.vt.PublishFull()
	h.settle("full-frame idempotence")
}

// tailOf returns the last n bytes of s.
func tailOf(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// e2eTerminal is the local half of the attach client for this test: the
// production Terminal contract over a PTY slave, with the resize callback
// the production ProcessTerminal fires on SIGWINCH.
type e2eTerminal struct {
	mu       sync.Mutex
	out      interface{ Write([]byte) (int, error) }
	cols     int
	rows     int
	onResize func()
}

func newE2ETerminal(out interface{ Write([]byte) (int, error) }, cols, rows int) *e2eTerminal {
	return &e2eTerminal{out: out, cols: cols, rows: rows}
}

func (t *e2eTerminal) Start(onInput func(string), onResize func()) {
	t.mu.Lock()
	t.onResize = onResize
	t.mu.Unlock()
}

func (t *e2eTerminal) Stop() {}

func (t *e2eTerminal) Size() (int, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cols, t.rows
}

func (t *e2eTerminal) WriteString(s string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, _ = t.out.Write([]byte(s))
}

func (t *e2eTerminal) setSize(cols, rows int) {
	t.mu.Lock()
	t.cols, t.rows = cols, rows
	t.mu.Unlock()
}

func (t *e2eTerminal) fireResize() {
	t.mu.Lock()
	cb := t.onResize
	t.mu.Unlock()
	if cb != nil {
		cb()
	}
}

// e2eScreensAgree compares the attached terminal's whole state — visible
// screen, caret, scrollback — cell by cell against the server grid.
func e2eScreensAgree(emu *tui.TermEmulator, grid *webui.CellGrid) bool {
	if !e2eGeometryAgrees(emu, grid) {
		return false
	}
	if !e2eVisibleAgrees(emu, grid) {
		return false
	}
	if !e2eCursorAgrees(emu, grid) {
		return false
	}
	return e2eScrollbackAgrees(emu, grid)
}

func e2eGeometryAgrees(emu *tui.TermEmulator, grid *webui.CellGrid) bool {
	ew, eh := emu.Size()
	gw, gh := grid.Size()
	return ew == gw && eh == gh
}

func e2eVisibleAgrees(emu *tui.TermEmulator, grid *webui.CellGrid) bool {
	_, rows := grid.Size()
	for r := 0; r < rows; r++ {
		if !e2eRowAgrees(grid.Cells(r), normalizeCellsForTest(emu.Cells(r))) {
			return false
		}
	}
	return true
}

// e2eRowAgrees compares one normalized visible row cell by cell.
func e2eRowAgrees(want, got []tui.CellAttrs) bool {
	if len(got) != len(want) {
		return false
	}
	for c := range want {
		if got[c] != want[c] {
			return false
		}
	}
	return true
}

func e2eCursorAgrees(emu *tui.TermEmulator, grid *webui.CellGrid) bool {
	erow, ecol := emu.Cursor()
	cur := grid.Cursor()
	return erow == cur.Row && ecol == cur.Col && emu.CursorVisible() == cur.Visible
}

func e2eScrollbackAgrees(emu *tui.TermEmulator, grid *webui.CellGrid) bool {
	wantSB, gotSB := grid.Scrollback(), emu.ScrollbackCells()
	if len(wantSB) != len(gotSB) {
		return false
	}
	for r := range wantSB {
		if !e2eScrollRowAgrees(wantSB[r], gotSB[r]) {
			return false
		}
	}
	return true
}

func e2eScrollRowAgrees(want, got []tui.CellAttrs) bool {
	if len(want) != len(got) {
		return false
	}
	for c := range want {
		if normalizeCellForTest(want[c]) != normalizeCellForTest(got[c]) {
			return false
		}
	}
	return true
}

func normalizeCellForTest(c tui.CellAttrs) tui.CellAttrs {
	if c.Text == "" {
		c.Text = " "
	}
	return c
}

// e2eDump renders both screens side by side for a failure message.
func e2eDump(emu *tui.TermEmulator, grid *webui.CellGrid) string {
	var b strings.Builder
	e2eDumpScreen(&b, emu, grid)
	e2eDumpCursor(&b, emu, grid)
	e2eDumpScrollback(&b, emu, grid)
	return b.String()
}

// e2eRowText concatenates cell texts, optionally normalizing empty cells.
func e2eRowText(cells []tui.CellAttrs, normalize bool) string {
	var b strings.Builder
	for _, cell := range cells {
		if normalize {
			b.WriteString(normalizeCellForTest(cell).Text)
			continue
		}
		b.WriteString(cell.Text)
	}
	return b.String()
}

func e2eDumpScreen(b *strings.Builder, emu *tui.TermEmulator, grid *webui.CellGrid) {
	_, rows := grid.Size()
	for r := 0; r < rows; r++ {
		want := e2eRowText(grid.Cells(r), false)
		got := e2eRowText(normalizeCellsForTest(emu.Cells(r)), false)
		e2eDumpRow(b, r, want, got)
	}
}

func e2eDumpCursor(b *strings.Builder, emu *tui.TermEmulator, grid *webui.CellGrid) {
	cur := grid.Cursor()
	erow, ecol := emu.Cursor()
	fmt.Fprintf(b, "  cursor server=(%d,%d,%v) attached=(%d,%d,%v)\n",
		cur.Row, cur.Col, cur.Visible, erow, ecol, emu.CursorVisible())
}

func e2eDumpScrollback(b *strings.Builder, emu *tui.TermEmulator, grid *webui.CellGrid) {
	wsb, gsb := grid.Scrollback(), emu.ScrollbackCells()
	fmt.Fprintf(b, "  scrollback server=%d rows attached=%d rows\n", len(wsb), len(gsb))
	for r := 0; r < len(wsb) || r < len(gsb); r++ {
		wt, gt := e2eScrollTexts(wsb, gsb, r)
		e2eDumpScrollRow(b, r, wt, gt)
	}
}

func e2eScrollTexts(wsb, gsb [][]tui.CellAttrs, r int) (string, string) {
	if r >= len(wsb) && r >= len(gsb) {
		return "", ""
	}
	var wt, gt string
	if r < len(wsb) {
		wt = e2eRowText(wsb[r], false)
	}
	if r < len(gsb) {
		gt = e2eRowText(normalizeCellsForTest(gsb[r]), false)
	}
	return wt, gt
}

func e2eDumpRow(b *strings.Builder, r int, want, got string) {
	marker := " "
	if want != got {
		marker = "!"
	}
	fmt.Fprintf(b, "%s row %d server=%q attached=%q\n", marker, r, want, got)
}

func e2eDumpScrollRow(b *strings.Builder, r int, want, got string) {
	marker := " "
	if want != got {
		marker = "!"
	}
	fmt.Fprintf(b, "  %s sb[%02d] server=%-44q attached=%q\n", marker, r, want, got)
}
