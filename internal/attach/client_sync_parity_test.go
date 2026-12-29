// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package attach

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pijalu/goa/internal/webui"
	"github.com/pijalu/goa/tui"
)

// emuWriter feeds every byte the Screen renders into a real terminal emulator
// with scrollback retention enabled, so tests assert what a terminal ends up
// holding rather than grepping escape strings.
type emuWriter struct {
	emu *tui.TermEmulator
}

func (w *emuWriter) WriteString(s string) { w.emu.Process(s) }

func newEmuWriter(cols, rows int) *emuWriter {
	emu := tui.NewTermEmulator(rows, cols)
	emu.SetScrollbackStorage(true)
	return &emuWriter{emu: emu}
}

func newTestClientForWire(w writer, cols, rows int) (*Client, *webui.FrameCodec) {
	c := &Client{
		screen: NewScreen(w, cols, rows),
		sends:  make(chan []byte, 64),
		done:   make(chan struct{}),
	}
	c.resetStreamState()
	return c, webui.NewFrameCodec()
}

func mustEncodeFrame(t *testing.T, codec *webui.FrameCodec, f *webui.Frame) []byte {
	t.Helper()
	data, err := codec.EncodeFrame(f)
	if err != nil {
		t.Fatalf("EncodeFrame: %v", err)
	}
	return data
}

func mustEncodeBatch(t *testing.T, codec *webui.FrameCodec, seq uint64, b webui.TranscriptBatch) []byte {
	t.Helper()
	data, err := codec.EncodeScrollback(seq, b)
	if err != nil {
		t.Fatalf("EncodeScrollback: %v", err)
	}
	return data
}

func rowRuns(text string) []webui.Run { return []webui.Run{{Text: text}} }

func drainHelloSince(t *testing.T, ch chan []byte) []uint64 {
	t.Helper()
	var since []uint64
	for {
		select {
		case data := <-ch:
			var m struct {
				T     string `json:"t"`
				Since uint64 `json:"since"`
			}
			if err := json.Unmarshal(data, &m); err == nil && m.T == webui.MsgHello {
				since = append(since, m.Since)
			}
		default:
			return since
		}
	}
}

func TestAttachClientDropsStaleAndHealsSeqGapsWithThrottledHello(t *testing.T) {
	var w bufWriter
	c, codec := newTestClientForWire(&w, 40, 8)
	fakeNow := time.Unix(1_700_000_000, 0)
	c.now = func() time.Time { return fakeNow }

	// Initial Full snapshot is the authoritative base on the new socket.
	c.dispatch(codec, mustEncodeFrame(t, codec, &webui.Frame{
		Seq: 10, Cols: 40, Rows: 8, Full: true,
		Patches: []webui.RowPatch{{Row: 0, Runs: rowRuns("snap-10")}},
	}))
	assertClientSeqState(t, c, &w, 10, "")
	assertHelloList(t, drainHelloSince(t, c.sends), nil)

	// Stale and duplicate deltas are ignored without touching lastSeq.
	w.b.Reset()
	for _, seq := range []uint64{9, 10} {
		feedDeltaFrame(t, c, codec, seq, "stale-or-dup-text")
	}
	assertClientSeqState(t, c, &w, 10, "stale-or-dup-text")

	// Contiguous delta applies.
	feedDeltaFrame(t, c, codec, 11, "delta-11")
	assertClientSeqState(t, c, &w, 11, "")
	w.b.Reset()

	// First gap: sends hello{since:11} and skips gapped delta.
	feedDeltaFrame(t, c, codec, 15, "gap-15")
	assertHelloList(t, drainHelloSince(t, c.sends), []uint64{11})
	assertClientSeqState(t, c, &w, 11, "gap-15")

	// Second gap inside throttle window: skipped, NO second hello.
	fakeNow = fakeNow.Add(50 * time.Millisecond)
	feedDeltaFrame(t, c, codec, 16, "gap-16")
	assertHelloList(t, drainHelloSince(t, c.sends), nil)
	assertClientSeqState(t, c, &w, 11, "gap-16")

	// After throttle interval: re-sends hello{since:lastSeq}.
	fakeNow = fakeNow.Add(60 * time.Millisecond)
	feedDeltaFrame(t, c, codec, 17, "gap-17")
	assertHelloList(t, drainHelloSince(t, c.sends), []uint64{11})

	// Full snapshot recovers sequence state and subsequent deltas flow.
	feedFullFrame(t, c, codec, 20, "snap-20")
	feedDeltaFrame(t, c, codec, 21, "delta-21")
	assertClientSeqState(t, c, &w, 21, "")
	if !strings.Contains(w.b.String(), "snap-20") {
		t.Fatal("recovery Full snapshot text missing from output")
	}
}

func feedDeltaFrame(t *testing.T, c *Client, codec *webui.FrameCodec, seq uint64, text string) {
	t.Helper()
	c.dispatch(codec, mustEncodeFrame(t, codec, &webui.Frame{
		Seq: seq, Cols: 40, Rows: 8,
		Patches: []webui.RowPatch{{Row: 1, Runs: rowRuns(text)}},
	}))
}

func feedFullFrame(t *testing.T, c *Client, codec *webui.FrameCodec, seq uint64, text string) {
	t.Helper()
	c.dispatch(codec, mustEncodeFrame(t, codec, &webui.Frame{
		Seq: seq, Cols: 40, Rows: 8, Full: true,
		Patches: []webui.RowPatch{{Row: 0, Runs: rowRuns(text)}},
	}))
}

func assertClientSeqState(t *testing.T, c *Client, w *bufWriter, wantSeq uint64, forbidden string) {
	t.Helper()
	if c.lastSeq != wantSeq {
		t.Fatalf("lastSeq = %d, want %d (out=%q)", c.lastSeq, wantSeq, w.b.String())
	}
	if forbidden != "" && strings.Contains(w.b.String(), forbidden) {
		t.Fatalf("forbidden text %q was painted: %q", forbidden, w.b.String())
	}
}

func assertHelloList(t *testing.T, got, want []uint64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("hello since list = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("hello since list = %v, want %v", got, want)
		}
	}
}

func TestAttachClientPairsScrollbackWithFrameAndDropsOrphans(t *testing.T) {
	w := newEmuWriter(20, 4)
	c, codec := newTestClientForWire(w, 20, 4)
	c.screen.Start()

	// Initial Full snapshot establishes lastSeq = 5.
	c.dispatch(codec, mustEncodeFrame(t, codec, &webui.Frame{
		Seq: 5, Cols: 20, Rows: 4, Full: true,
		Patches: []webui.RowPatch{{Row: 0, Runs: rowRuns("init-row0")}},
	}))
	sbBefore := len(w.emu.ScrollbackCells())

	// Scrollback batch for seq 6 arrives BEFORE its frame: nothing may change yet.
	batch6 := webui.TranscriptBatch{Rows: []webui.RowPatch{
		{Row: 0, Runs: rowRuns("sb-row-0")},
		{Row: 1, Runs: rowRuns("sb-row-1")},
	}}
	c.dispatch(codec, mustEncodeBatch(t, codec, 6, batch6))
	if got := len(w.emu.ScrollbackCells()); got != sbBefore {
		t.Fatalf("MsgScrollback mutated scrollback before its MsgFrame arrived (%d -> %d)", sbBefore, got)
	}

	// Matching MsgFrame seq 6 applies batch + patches together in one update.
	f6 := &webui.Frame{
		Seq: 6, Cols: 20, Rows: 4,
		Patches: []webui.RowPatch{
			{Row: 0, Runs: rowRuns("live0")},
			{Row: 1, Runs: rowRuns("live1")},
			{Row: 2, Runs: rowRuns("live2")},
			{Row: 3, Runs: rowRuns("live3")},
		},
	}
	c.dispatch(codec, mustEncodeFrame(t, codec, f6))
	assertEmuScrollbackTexts(t, w.emu, []string{"sb-row-0", "sb-row-1"})
	assertEmuVisibleTexts(t, w.emu, []string{"live0", "live1", "live2", "live3"})

	// Orphan batch (seq 99) followed by a frame of seq 7 is discarded, never stamped late.
	c.dispatch(codec, mustEncodeBatch(t, codec, 99, webui.TranscriptBatch{
		Rows: []webui.RowPatch{{Row: 2, Runs: rowRuns("ORPHAN-ROW")}},
	}))
	c.dispatch(codec, mustEncodeFrame(t, codec, &webui.Frame{
		Seq: 7, Cols: 20, Rows: 4,
		Patches: []webui.RowPatch{{Row: 3, Runs: rowRuns("live3-updated")}},
	}))
	assertEmuScrollbackTexts(t, w.emu, []string{"sb-row-0", "sb-row-1"})
	if strings.Contains(emuVisibleJoined(w.emu), "ORPHAN-ROW") {
		t.Fatal("orphan batch row leaked onto visible screen")
	}

	// Bounded pending map: flood orphan scrollback messages -> capped at maxPendingBatches.
	for seq := uint64(100); seq < 120; seq++ {
		c.onScrollback(codec, mustEncodeBatch(t, codec, seq, webui.TranscriptBatch{
			Rows: []webui.RowPatch{{Row: 5, Runs: rowRuns("junk")}},
		}))
	}
	if len(c.pendingBatches) != maxPendingBatches {
		t.Fatalf("pending batch map size = %d, want bounded %d", len(c.pendingBatches), maxPendingBatches)
	}
	for seq := range c.pendingBatches {
		if seq < 120-maxPendingBatches {
			t.Fatalf("oldest orphan batches were not evicted first: found seq %d", seq)
		}
	}
}

func TestAttachClientScrollbackHighWaterDedupe(t *testing.T) {
	w := newEmuWriter(20, 4)
	c, codec := newTestClientForWire(w, 20, 4)

	// Fresh client, non-Replace batch starting at non-zero base Row=7.
	c.onScrollback(codec, mustEncodeBatch(t, codec, 1, webui.TranscriptBatch{
		Rows: []webui.RowPatch{
			{Row: 7, Runs: rowRuns("row-7")},
			{Row: 8, Runs: rowRuns("row-8")},
			{Row: 9, Runs: rowRuns("row-9")},
		},
	}))
	c.onFrame(codec, mustEncodeFrame(t, codec, &webui.Frame{
		Seq: 1, Cols: 20, Rows: 4,
		Patches: []webui.RowPatch{{Row: 0, Runs: rowRuns("top")}},
	}))
	assertEmuScrollbackTexts(t, w.emu, []string{"row-7", "row-8", "row-9"})

	// Overlapping non-Replace batch repeats 8,9 (< mark 10) and adds 10,11.
	c.onScrollback(codec, mustEncodeBatch(t, codec, 2, webui.TranscriptBatch{
		Rows: []webui.RowPatch{
			{Row: 8, Runs: rowRuns("DUP-8")},
			{Row: 9, Runs: rowRuns("DUP-9")},
			{Row: 10, Runs: rowRuns("row-10")},
			{Row: 11, Runs: rowRuns("row-11")},
		},
	}))
	c.onFrame(codec, mustEncodeFrame(t, codec, &webui.Frame{
		Seq: 2, Cols: 20, Rows: 4,
		Patches: []webui.RowPatch{{Row: 1, Runs: rowRuns("second")}},
	}))
	assertEmuScrollbackTexts(t, w.emu, []string{"row-7", "row-8", "row-9", "row-10", "row-11"})

	// Fully filtered non-Replace batch passes nil to Screen (plain delta fast path).
	got := c.filterScrollback(&webui.TranscriptBatch{Rows: []webui.RowPatch{{Row: 5, Runs: rowRuns("old")}}})
	if got != nil {
		t.Fatalf("fully-filtered non-replace batch should return nil, got %+v", got)
	}

	// Empty Replace batch returns non-nil with Replace=true and wipes native scrollback.
	c.onScrollback(codec, mustEncodeBatch(t, codec, 3, webui.TranscriptBatch{Replace: true}))
	c.onFrame(codec, mustEncodeFrame(t, codec, &webui.Frame{
		Seq: 3, Cols: 20, Rows: 4,
		Patches: []webui.RowPatch{{Row: 0, Runs: rowRuns("after-clear")}},
	}))
	assertEmuScrollbackTexts(t, w.emu, nil)
	// Row 1's model still holds "second" from seq 2 and must be repainted.
	assertEmuVisibleTexts(t, w.emu, []string{"after-clear", "second", "", ""})

	// New session Full snapshot resets sbMark from its Replace baseline at another base.
	c.resetStreamState()
	full := &webui.Frame{
		Seq: 40, Cols: 20, Rows: 4, Full: true,
		Patches: []webui.RowPatch{{Row: 0, Runs: rowRuns("rebased")}},
	}
	b := webui.TranscriptBatch{Replace: true, Rows: []webui.RowPatch{
		{Row: 30, Runs: rowRuns("b30")},
		{Row: 31, Runs: rowRuns("b31")},
	}}
	c.onScrollback(codec, mustEncodeBatch(t, codec, 40, b))
	c.onFrame(codec, mustEncodeFrame(t, codec, full))
	assertEmuScrollbackTexts(t, w.emu, []string{"b30", "b31"})
}

func emuCellText(cells []tui.CellAttrs) string {
	var b strings.Builder
	for _, c := range cells {
		txt := c.Text
		if txt == "" {
			txt = " "
		}
		b.WriteString(txt)
	}
	return strings.TrimRight(b.String(), " ")
}

func emuVisibleJoined(emu *tui.TermEmulator) string {
	_, rows := emu.Size()
	var out []string
	for r := 0; r < rows; r++ {
		out = append(out, emuCellText(emu.Cells(r)))
	}
	return strings.Join(out, "\n")
}

func assertEmuScrollbackTexts(t *testing.T, emu *tui.TermEmulator, want []string) {
	t.Helper()
	sb := emu.ScrollbackCells()
	got := make([]string, len(sb))
	for i, row := range sb {
		got[i] = emuCellText(row)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("scrollback rows = %q, want %q", got, want)
	}
}

func assertEmuVisibleTexts(t *testing.T, emu *tui.TermEmulator, want []string) {
	t.Helper()
	_, rows := emu.Size()
	for r := 0; r < rows && r < len(want); r++ {
		if got := emuCellText(emu.Cells(r)); got != want[r] {
			t.Fatalf("visible row %d = %q, want %q (all=%q)", r, got, want[r], emuVisibleJoined(emu))
		}
	}
}

// ---------------------------------------------------------------------------
// Full Screen <-> server CellGrid parity through real hub Publish + wire codec.
// ---------------------------------------------------------------------------

type hubPayloadRecorder struct {
	mu   sync.Mutex
	list []*webui.Payload
}

func (r *hubPayloadRecorder) Send(p *webui.Payload) bool {
	r.mu.Lock()
	r.list = append(r.list, p)
	r.mu.Unlock()
	return true
}

func (r *hubPayloadRecorder) SendControl(webui.Control) error { return nil }
func (r *hubPayloadRecorder) Close() error                    { return nil }

func (r *hubPayloadRecorder) drain() []*webui.Payload {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := append([]*webui.Payload(nil), r.list...)
	r.list = nil
	return out
}

func assertRowCellsEqual(t *testing.T, what string, rowIdx int, want, got []tui.CellAttrs, dump func() string) {
	t.Helper()
	if len(want) != len(got) {
		t.Fatalf("%s row %d width %d != %d\n%s", what, rowIdx, len(want), len(got), dump())
	}
	for c := range want {
		if want[c] != got[c] {
			t.Fatalf("%s row %d col %d differs: grid=%+v emu=%+v\n%s", what, rowIdx, c, want[c], got[c], dump())
		}
	}
}

func assertEmuVisibleMatchesGrid(t *testing.T, label string, emu *tui.TermEmulator, grid *webui.CellGrid) {
	t.Helper()
	cols, rows := grid.Size()
	ew, eh := emu.Size()
	if ew != cols || eh != rows {
		t.Fatalf("%s geometry: emu %dx%d vs grid %dx%d", label, ew, eh, cols, rows)
	}
	for r := 0; r < rows; r++ {
		want := normalizeCellsForTest(grid.Cells(r))
		got := normalizeCellsForTest(emu.Cells(r))
		assertRowCellsEqual(t, label+" visible", r, want, got, func() string {
			return "emu:\n" + emuVisibleJoined(emu) + "\ngrid:\n" + grid.Text()
		})
	}
	cur := grid.Cursor()
	er, ec := emu.Cursor()
	if cur.Row != er || cur.Col != ec || cur.Visible != emu.CursorVisible() {
		t.Errorf("%s cursor: grid=(%d,%d,%v) emu=(%d,%d,%v)", label, cur.Row, cur.Col, cur.Visible, er, ec, emu.CursorVisible())
	}
}

func assertEmuScrollbackMatchesGrid(t *testing.T, label string, emu *tui.TermEmulator, grid *webui.CellGrid) {
	t.Helper()
	wantSB, gotSB := grid.Scrollback(), emu.ScrollbackCells()
	if len(wantSB) != len(gotSB) {
		t.Fatalf("%s scrollback length: grid=%d emu=%d (emu rows=%q)", label, len(wantSB), len(gotSB), emuScrollTexts(emu))
	}
	for r := range wantSB {
		w := normalizeCellsForTest(wantSB[r])
		g := normalizeCellsForTest(gotSB[r])
		assertRowCellsEqual(t, label+" scrollback", r, w, g, func() string {
			return "grid sb=" + fmt.Sprint(gridScrollTexts(grid)) + "\nemu sb=" + fmt.Sprint(emuScrollTexts(emu))
		})
	}
}

func assertEmulatorMatchesGridParity(t *testing.T, label string, emu *tui.TermEmulator, grid *webui.CellGrid) {
	t.Helper()
	assertEmuVisibleMatchesGrid(t, label, emu, grid)
	assertEmuScrollbackMatchesGrid(t, label, emu, grid)
}

func emuScrollTexts(emu *tui.TermEmulator) []string {
	sb := emu.ScrollbackCells()
	out := make([]string, len(sb))
	for i, row := range sb {
		out[i] = emuCellText(row)
	}
	return out
}

func gridScrollTexts(g *webui.CellGrid) []string {
	sb := g.Scrollback()
	out := make([]string, len(sb))
	for i, row := range sb {
		out[i] = emuCellText(row)
	}
	return out
}

// deliverPayloadsToClient pushes each encoded payload in server wire order
// (Scrollback immediately before Data) through the attach Client's dispatch.
func deliverPayloadsToClient(t *testing.T, c *Client, codec *webui.FrameCodec, payloads []*webui.Payload) {
	t.Helper()
	for _, p := range payloads {
		if len(p.Scrollback) > 0 {
			if err := c.dispatch(codec, p.Scrollback); err != nil {
				t.Fatalf("dispatch scrollback: %v", err)
			}
		}
		if err := c.dispatch(codec, p.Data); err != nil {
			t.Fatalf("dispatch frame: %v", err)
		}
	}
}

func TestScreenParityWithServerGridAcrossBurstsClearsAndResizes(t *testing.T) {
	const cols, rows = 40, 8
	vt := webui.NewVirtualTerminal(cols, rows)
	hub := webui.NewHub(4)
	vt.SetSink(hub)
	rec := &hubPayloadRecorder{}
	detach, _ := hub.Attach(rec, webui.PlaneCells)
	defer detach()
	vt.Grid().SetScrollbackStorage(true)

	w := newEmuWriter(cols, rows)
	c, codec := newTestClientForWire(w, cols, rows)
	c.screen.Start()

	// Initial attach snapshot via EncodePayload in server wire order.
	snapPayload, err := webui.EncodePayload(vt.FullFrame())
	if err != nil {
		t.Fatal(err)
	}
	deliverPayloadsToClient(t, c, codec, []*webui.Payload{snapPayload})
	assertEmulatorMatchesGridParity(t, "initial snapshot", w.emu, vt.Grid())
	rec.drain()

	// Phase 1: styled output with colours, bold, inverse, full-width rule.
	vt.WriteString("\x1b[2J\x1b[H\x1b[1;1H\x1b[1;31mERROR\x1b[0m styled line one\r\n" +
		"\x1b[32mgreen line\x1b[0m and \x1b[7m inverse \x1b[0m\r\n" +
		strings.Repeat("─", cols) + "\r\nnormal tail")
	deliverPayloadsToClient(t, c, codec, rec.drain())
	assertEmulatorMatchesGridParity(t, "styled output", w.emu, vt.Grid())

	// Phase 2: multi-scroll burst with non-scroll patches interleaved.
	for i := 0; i < 30; i++ {
		vt.WriteString(fmt.Sprintf("\x1b[3;1Hstatus-%02d\x1b[8;1Hline-%02d\x1b[0m\n", i, i))
	}
	deliverPayloadsToClient(t, c, codec, rec.drain())
	assertEmulatorMatchesGridParity(t, "multi-scroll burst", w.emu, vt.Grid())

	// Phase 3: transcript wipe (CSI 3J -> replacePending) + re-emitted history.
	vt.WriteString("\x1b[3J\x1b[H\x1b[1;1Hrebuilt-1\r\nrebuilt-2\r\n")
	for i := 0; i < 6; i++ {
		vt.WriteString(fmt.Sprintf("reemit-%d\n", i))
	}
	deliverPayloadsToClient(t, c, codec, rec.drain())
	assertEmulatorMatchesGridParity(t, "after 3J replacement", w.emu, vt.Grid())

	// Phase 4: resizes down and up (local emu geometry changes with terminal;
	// server Resize wipes old-geometry scrollback and ships replacePending).
	emuW, emuH := 30, 6
	w.emu.Resize(emuW, emuH)
	vt.Resize(emuW, emuH)
	deliverPayloadsToClient(t, c, codec, rec.drain())
	vt.WriteString("\x1b[6;1Hresized-row\n")
	deliverPayloadsToClient(t, c, codec, rec.drain())
	assertEmulatorMatchesGridParity(t, "resize down 30x6", w.emu, vt.Grid())

	w.emu.Resize(44, 10)
	vt.Resize(44, 10)
	deliverPayloadsToClient(t, c, codec, rec.drain())
	vt.WriteString("\x1b[10;1Hgrown-line-1\ngrown-line-2\ngrown-line-3\n")
	deliverPayloadsToClient(t, c, codec, rec.drain())
	assertEmulatorMatchesGridParity(t, "resize up 44x10", w.emu, vt.Grid())

	// Phase 5: ClearScreen and PublishFull (full-snapshot idempotence).
	vt.ClearScreen()
	vt.WriteString("\x1b[1;1Hcleared-start")
	deliverPayloadsToClient(t, c, codec, rec.drain())
	vt.PublishFull()
	deliverPayloadsToClient(t, c, codec, rec.drain())
	assertEmulatorMatchesGridParity(t, "clear + full republish", w.emu, vt.Grid())
}

// TestAttachWireProtocolHealsStaleGapAndPairsBatchesOverWebSocket drives a
// real attach Client over a real WebSocket against a scripted server that
// emits an initial Full snapshot, a stale delta, a contiguous delta with
// scrollback, a seq-gapped delta, a Full snapshot answering hello{since:11},
// and a follow-up delta whose scrollback overlaps a snapshot baseline.
func TestAttachWireProtocolHealsStaleGapAndPairsBatchesOverWebSocket(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	sentAll := make(chan struct{})
	scriptErr := make(chan error, 1)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveScriptedAttachWS(upgrader, w, r, sentAll, scriptErr)
	}))
	defer ts.Close()

	term := newEmuTerminal(40, 8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runDone := make(chan error, 1)
	go func() {
		runDone <- Run(ctx, Options{Server: ts.URL, Session: "sess-1", Plane: "cells", ReconnectDelay: 20 * time.Millisecond}, term)
	}()

	select {
	case <-sentAll:
	case err := <-scriptErr:
		t.Fatalf("scripted server failed: %v", err)
	case <-time.After(6 * time.Second):
		t.Fatal("scripted server never completed (client failed to send gap hello{since:11}?)")
	}

	waitFor(t, "healed screen and paired scrollback painted", func() bool {
		term.mu.Lock()
		defer term.mu.Unlock()
		return strings.Contains(emuVisibleJoined(term.emu), "after-heal-21")
	})
	assertHealedClientTerminal(t, term)

	cancel()
	select {
	case <-runDone:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}
}

func serveScriptedAttachWS(upgrader websocket.Upgrader, w http.ResponseWriter, r *http.Request, sentAll chan struct{}, scriptErr chan error) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		scriptErr <- err
		return
	}
	defer conn.Close()
	if err := runScriptedAttachServer(conn); err != nil {
		scriptErr <- err
		return
	}
	close(sentAll)
	// Keep the socket open until the client closes it on cancel.
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

func assertHealedClientTerminal(t *testing.T, term *emuTerminal) {
	t.Helper()
	term.mu.Lock()
	defer term.mu.Unlock()
	rawOut := term.raw.String()
	visible := emuVisibleJoined(term.emu)
	sb := emuScrollTexts(term.emu)
	if strings.Contains(rawOut, "STALE-9-SHOULD-NOT-PAINT") {
		t.Fatal("client painted stale seq 9 delta")
	}
	if strings.Contains(rawOut, "GAP-20-SHOULD-NOT-PAINT") {
		t.Fatal("client painted seq-gapped seq 20 delta")
	}
	if strings.Contains(visible, "STALE") || strings.Contains(visible, "GAP-20") || !strings.Contains(visible, "after-heal-21") {
		t.Fatalf("final visible screen wrong: %q", visible)
	}
	wantSB := []string{"hist-0", "sb-1", "sb-2"}
	if strings.Join(sb, "|") != strings.Join(wantSB, "|") {
		t.Fatalf("client native scrollback = %q, want %q (duplicates or missing rows)", sb, wantSB)
	}
}

// scriptWriter batches sequential writes keeping the first error so a long
// deterministic wire script reads linearly without repetitive error branches.
type scriptWriter struct {
	conn  *websocket.Conn
	codec *webui.FrameCodec
	err   error
}

func (w *scriptWriter) write(data []byte, err error) {
	if w.err != nil {
		return
	}
	if err != nil {
		w.err = err
		return
	}
	w.err = w.conn.WriteMessage(websocket.TextMessage, data)
}

func (w *scriptWriter) batch(seq uint64, replace bool, rows ...webui.RowPatch) {
	if w.err != nil {
		return
	}
	data, err := w.codec.EncodeScrollback(seq, webui.TranscriptBatch{Rows: rows, Replace: replace})
	w.write(data, err)
}

func (w *scriptWriter) frame(f *webui.Frame) {
	if w.err != nil {
		return
	}
	data, err := w.codec.EncodeFrame(f)
	w.write(data, err)
}

func runScriptedAttachServer(conn *websocket.Conn) error {
	w := &scriptWriter{conn: conn, codec: webui.NewFrameCodec()}
	// 1. Initial Full snapshot seq 10 with scrollback baseline Row=0.
	w.batch(10, true, webui.RowPatch{Row: 0, Runs: rowRuns("hist-0")})
	w.frame(&webui.Frame{Seq: 10, Cols: 40, Rows: 8, Full: true,
		Patches: []webui.RowPatch{{Row: 0, Runs: rowRuns("snap-10")}}})
	// 2. Stale delta seq 9 and contiguous delta seq 11 with scrollback batch.
	w.frame(&webui.Frame{Seq: 9, Cols: 40, Rows: 8,
		Patches: []webui.RowPatch{{Row: 0, Runs: rowRuns("STALE-9-SHOULD-NOT-PAINT")}}})
	w.batch(11, false, webui.RowPatch{Row: 0, Runs: rowRuns("sb-1")})
	w.frame(&webui.Frame{Seq: 11, Cols: 40, Rows: 8,
		Patches: []webui.RowPatch{{Row: 1, Runs: rowRuns("delta-11")}}})
	// 3. Gapped delta seq 20 (12..19 missing): must be skipped -> hello{since:11}.
	w.frame(&webui.Frame{Seq: 20, Cols: 40, Rows: 8,
		Patches: []webui.RowPatch{{Row: 0, Runs: rowRuns("GAP-20-SHOULD-NOT-PAINT")}}})
	if w.err != nil {
		return w.err
	}
	if err := awaitGapHello(conn, 11); err != nil {
		return err
	}

	// 4. Full snapshot at seq 20 restoring state (re-baselines transcript).
	w.batch(20, true,
		webui.RowPatch{Row: 0, Runs: rowRuns("hist-0")},
		webui.RowPatch{Row: 1, Runs: rowRuns("sb-1")})
	w.frame(&webui.Frame{Seq: 20, Cols: 40, Rows: 8, Full: true,
		Patches: []webui.RowPatch{
			{Row: 0, Runs: rowRuns("healed-20")},
			{Row: 1, Runs: rowRuns("delta-11")},
		}})
	// 5. Contiguous delta seq 21 with its scrollback row 2.
	w.batch(21, false, webui.RowPatch{Row: 2, Runs: rowRuns("sb-2")})
	w.frame(&webui.Frame{Seq: 21, Cols: 40, Rows: 8,
		Patches: []webui.RowPatch{{Row: 2, Runs: rowRuns("after-heal-21")}}})
	return w.err
}

func awaitGapHello(conn *websocket.Conn, wantSince uint64) error {
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	defer conn.SetReadDeadline(time.Time{})
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return fmt.Errorf("never received hello{since:%d} after seq gap: %w", wantSince, err)
		}
		var m struct {
			T     string `json:"t"`
			Since uint64 `json:"since"`
		}
		if json.Unmarshal(data, &m) == nil && m.T == webui.MsgHello && m.Since == wantSince {
			return nil
		}
	}
}

// TestAttachSlowClientByeReconnectsForSnapshotInsteadOfExiting drives a real
// Run client against a server that drops it with a slow_client bye on socket 1
// and serves a clean snapshot on socket 2: Run must reconnect, not exit.
func TestAttachSlowClientByeReconnectsForSnapshotInsteadOfExiting(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var conns atomic.Int32

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := conns.Add(1)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		codec := webui.NewFrameCodec()
		writeCtrl := func(ctrl webui.Control) {
			b, _ := codec.EncodeControl(ctrl)
			_ = conn.WriteMessage(websocket.TextMessage, b)
		}
		writeFrame := func(f *webui.Frame) {
			b, _ := codec.EncodeFrame(f)
			_ = conn.WriteMessage(websocket.TextMessage, b)
		}
		if n == 1 {
			writeFrame(&webui.Frame{Seq: 5, Cols: 40, Rows: 8, Full: true,
				Patches: []webui.RowPatch{{Row: 0, Runs: rowRuns("before-slow")}}})
			writeCtrl(webui.Control{Kind: webui.CtrlBye, Text: "slow_client"})
		} else {
			writeFrame(&webui.Frame{Seq: 50, Cols: 40, Rows: 8, Full: true,
				Patches: []webui.RowPatch{{Row: 0, Runs: rowRuns("after-slow-snapshot")}}})
		}
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer ts.Close()
	defer ts.CloseClientConnections()

	term := newEmuTerminal(40, 8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runDone := make(chan error, 1)
	go func() {
		runDone <- Run(ctx, Options{Server: ts.URL, Session: "sess-1", Plane: "cells", ReconnectDelay: 20 * time.Millisecond}, term)
	}()

	waitFor(t, "second connection established and snapshot painted", func() bool {
		term.mu.Lock()
		defer term.mu.Unlock()
		return conns.Load() >= 2 && strings.Contains(emuVisibleJoined(term.emu), "after-slow-snapshot")
	})
	select {
	case err := <-runDone:
		t.Fatalf("Run exited instead of reconnecting after slow_client bye: %v", err)
	default:
	}
	if strings.Contains(mustDrawnString(term), "before-slow") {
		t.Fatal("stale screen content survived reconnect snapshot repaint")
	}

	cancel()
	select {
	case <-runDone:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not exit on cancel after reconnect")
	}
}

func mustDrawnString(term *emuTerminal) string {
	term.mu.Lock()
	defer term.mu.Unlock()
	return emuVisibleJoined(term.emu)
}

func TestAttachClientSlowClientByeIsRetryableWhileSessionByeFinishes(t *testing.T) {
	var w bufWriter
	c, codec := newTestClientForWire(&w, 40, 8)
	c.screen = NewScreen(&w, 40, 8)

	slowBye, err := codec.EncodeControl(webui.Control{Kind: webui.CtrlBye, Text: "slow_client"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.dispatch(codec, slowBye); err == nil {
		t.Fatal("slow_client bye must return retryable error to readLoop")
	}
	if c.isDone() {
		t.Fatal("slow_client bye closed client done channel (permanent teardown)")
	}
	if c.detached.Load() {
		t.Fatal("slow_client bye marked client as intentionally detached")
	}

	endBye, err := codec.EncodeControl(webui.Control{Kind: webui.CtrlBye, Text: "session ended"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.dispatch(codec, endBye); err == nil {
		t.Fatal("session ended bye must return error")
	} else if asSessionEnded(err) == nil {
		t.Fatalf("session ended bye returned %T (%v), want *SessionEnded", err, err)
	}
	if !c.isDone() {
		t.Fatal("session ended bye did not finish the client")
	}
}

// TestClientResetPerConnectionSeqAndScrollback verifies reconnect resets seq
// and high-water state so a fresh Full snapshot on the new socket is accepted.
func TestClientResetPerConnectionSeqAndScrollback(t *testing.T) {
	var w bufWriter
	c, codec := newTestClientForWire(&w, 40, 8)
	c.onFrame(codec, mustEncodeFrame(t, codec, &webui.Frame{
		Seq: 500, Cols: 40, Rows: 8, Full: true,
	}))
	if c.lastSeq != 500 {
		t.Fatalf("lastSeq = %d, want 500", c.lastSeq)
	}
	// Simulate reconnect establishing a new socket: server seq restarted or
	// snapshot has its own seq; resetStreamState is what attachAndServe runs.
	c.resetStreamState()
	c.onFrame(codec, mustEncodeFrame(t, codec, &webui.Frame{
		Seq: 3, Cols: 40, Rows: 8, Full: true,
		Patches: []webui.RowPatch{{Row: 0, Runs: rowRuns("new-socket-snap")}},
	}))
	if c.lastSeq != 3 || !strings.Contains(w.b.String(), "new-socket-snap") {
		t.Fatalf("after socket reset snapshot not accepted: lastSeq=%d out=%q", c.lastSeq, w.b.String())
	}
}

// emuTerminal implements Terminal over a real tui.TermEmulator for multi-client
// real-WebSocket parity tests without external processes.
type emuTerminal struct {
	mu       sync.Mutex
	emu      *tui.TermEmulator
	raw      strings.Builder
	cols     int
	rows     int
	onInput  func(string)
	onResize func()
}

func newEmuTerminal(cols, rows int) *emuTerminal {
	emu := tui.NewTermEmulator(rows, cols)
	emu.SetScrollbackStorage(true)
	return &emuTerminal{emu: emu, cols: cols, rows: rows}
}

func (t *emuTerminal) Start(onInput func(string), onResize func()) {
	t.mu.Lock()
	t.onInput, t.onResize = onInput, onResize
	t.mu.Unlock()
}

func (t *emuTerminal) Stop() {}

func (t *emuTerminal) Size() (int, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cols, t.rows
}

func (t *emuTerminal) WriteString(s string) {
	t.mu.Lock()
	t.emu.Process(s)
	t.raw.WriteString(s)
	t.mu.Unlock()
}

func (t *emuTerminal) resize(cols, rows int) {
	t.mu.Lock()
	t.cols, t.rows = cols, rows
	t.emu.Resize(cols, rows)
	cb := t.onResize
	t.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func (t *emuTerminal) withEmu(fn func(emu *tui.TermEmulator)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	fn(t.emu)
}

func TestMultiClientWebSocketParityThroughBurstsJoinsAndResizes(t *testing.T) {
	const cols, rows = 40, 8
	vt := webui.NewVirtualTerminal(cols, rows)
	srv := webui.NewServer(vt, cols, rows, webui.ServerOptions{
		Plane:     webui.PlaneCells,
		SessionID: func() string { return "sess-1" },
	})
	ts := httptest.NewServer(srv.Handler())
	defer func() {
		_ = srv.Close()
		ts.Close()
	}()

	termA := newEmuTerminal(cols, rows)
	termB := newEmuTerminal(cols, rows)
	termC := newEmuTerminal(cols, rows)

	ctxA, cancelA := context.WithCancel(context.Background())
	ctxB, cancelB := context.WithCancel(context.Background())
	ctxC, cancelC := context.WithCancel(context.Background())
	runCh := make(chan error, 3)
	t.Cleanup(func() {
		cancelA()
		cancelB()
		cancelC()
	})

	go func() {
		runCh <- Run(ctxA, Options{Server: ts.URL, Session: "sess-1", Plane: "cells", ReconnectDelay: 20 * time.Millisecond}, termA)
	}()
	waitForTermParity(t, vt, "client A initial attach", []*emuTerminal{termA})

	// Start continuous burst in background while B joins.
	stopBurst := make(chan struct{})
	burstDone := make(chan struct{})
	go func() {
		defer close(burstDone)
		i := 0
		for {
			select {
			case <-stopBurst:
				return
			default:
			}
			i++
			vt.WriteString(fmt.Sprintf("\x1b[8;1Hburst-line-%04d\x1b[0m\n", i))
			time.Sleep(time.Millisecond)
		}
	}()

	go func() {
		runCh <- Run(ctxB, Options{Server: ts.URL, Session: "sess-1", Plane: "cells", ReconnectDelay: 20 * time.Millisecond}, termB)
	}()
	time.Sleep(120 * time.Millisecond)
	close(stopBurst)
	<-burstDone

	// Stop the test-owned background burst's effect before comparing by writing a quiet tail,
	// then verify both A and B converge to the exact server grid.
	waitForTermParity(t, vt, "A and B after burst join", []*emuTerminal{termA, termB})

	// Leave unshipped pending state (bypassing vt.publish) then attach C: C must
	// not steal client A/B's pending state via snapshot.
	vt.Grid().Process("\x1b[3J")
	vt.Grid().Process("\x1b[1;1Hunshipped-1\r\nunshipped-2")
	go func() {
		runCh <- Run(ctxC, Options{Server: ts.URL, Session: "sess-1", Plane: "cells", ReconnectDelay: 20 * time.Millisecond}, termC)
	}()
	vt.WriteString("\x1b[8;1Htail-after-C\r\n")
	waitForTermParity(t, vt, "A, B, C after unshipped-state join", []*emuTerminal{termA, termB, termC})

	// Resize all local terminals together (same geometry across clients).
	for _, term := range []*emuTerminal{termA, termB, termC} {
		term.resize(32, 6)
	}
	vt.WriteString("\x1b[6;1Hafter-32x6\nrow-2\nrow-3\n")
	waitForTermParity(t, vt, "all after resize 32x6", []*emuTerminal{termA, termB, termC})

	cancelA()
	cancelB()
	cancelC()
	for i := 0; i < 3; i++ {
		select {
		case <-runCh:
		case <-time.After(5 * time.Second):
			t.Fatal("an attach Run client did not exit after context cancel")
		}
	}
}

func waitForTermParity(t *testing.T, vt *webui.VirtualTerminal, label string, terms []*emuTerminal) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	streak := 0
	for time.Now().Before(deadline) {
		allOK := true
		for _, term := range terms {
			term.withEmu(func(emu *tui.TermEmulator) {
				if !emuAgreesGrid(emu, vt.Grid()) {
					allOK = false
				}
			})
		}
		if allOK {
			streak++
			if streak >= 3 {
				return
			}
		} else {
			streak = 0
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Helper()
	for i, term := range terms {
		term.withEmu(func(emu *tui.TermEmulator) {
			assertEmulatorMatchesGridParity(t, fmt.Sprintf("%s term[%d]", label, i), emu, vt.Grid())
		})
	}
}

func rowsCellsEqual(want, got []tui.CellAttrs) bool {
	if len(want) != len(got) {
		return false
	}
	for i := range want {
		if want[i] != got[i] {
			return false
		}
	}
	return true
}

func emuScreenRowsAgree(emu *tui.TermEmulator, grid *webui.CellGrid) bool {
	cols, rows := grid.Size()
	ew, eh := emu.Size()
	if ew != cols || eh != rows {
		return false
	}
	for r := 0; r < rows; r++ {
		if !rowsCellsEqual(normalizeCellsForTest(grid.Cells(r)), normalizeCellsForTest(emu.Cells(r))) {
			return false
		}
	}
	return true
}

func emuScrollbackRowsAgree(emu *tui.TermEmulator, grid *webui.CellGrid) bool {
	wantSB, gotSB := grid.Scrollback(), emu.ScrollbackCells()
	if len(wantSB) != len(gotSB) {
		return false
	}
	for r := range wantSB {
		if !rowsCellsEqual(normalizeCellsForTest(wantSB[r]), normalizeCellsForTest(gotSB[r])) {
			return false
		}
	}
	return true
}

func emuAgreesGrid(emu *tui.TermEmulator, grid *webui.CellGrid) bool {
	return emuScreenRowsAgree(emu, grid) && emuScrollbackRowsAgree(emu, grid)
}
