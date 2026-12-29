// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/gorilla/websocket"
	"github.com/pijalu/goa/tui"
)

type wsWireItem struct {
	kind  string // "frame", "sb", "ctrl"
	frame *Frame
	seq   uint64
	batch TranscriptBatch
}

func classifyWSData(data []byte, codec *FrameCodec) (wsWireItem, error) {
	var probe struct {
		T string `json:"t"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return wsWireItem{kind: "ctrl"}, nil
	}
	switch probe.T {
	case MsgFrame:
		f, err := codec.DecodeFrame(data)
		if err != nil {
			return wsWireItem{}, err
		}
		return wsWireItem{kind: "frame", frame: f}, nil
	case MsgScrollback:
		seq, batch, err := codec.DecodeScrollback(data)
		if err != nil {
			return wsWireItem{}, err
		}
		return wsWireItem{kind: "sb", seq: seq, batch: batch}, nil
	default:
		return wsWireItem{kind: "ctrl"}, nil
	}
}

// wsStream continuously pumps one websocket's messages into a buffered channel
// so tests can time windows with timers instead of SetReadDeadline (whose
// timeout poisons gorilla/websocket's read loop permanently).
type wsStream struct {
	ch   chan wsWireItem
	done chan struct{}
}

func dialCellsWSStream(t *testing.T, baseURL string) (*websocket.Conn, *wsStream) {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(wsURL(baseURL, "sess-1")+"&plane=cells", nil)
	if err != nil {
		t.Fatalf("dial cells ws: %v", err)
	}
	r := &wsStream{ch: make(chan wsWireItem, 4096), done: make(chan struct{})}
	stop := make(chan struct{})
	go func() {
		defer close(r.done)
		defer close(r.ch)
		codec := NewFrameCodec()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			it, err := classifyWSData(data, codec)
			if err != nil {
				return
			}
			select {
			case r.ch <- it:
			case <-stop:
				return
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		_ = conn.Close()
		select {
		case <-r.done:
		case <-time.After(2 * time.Second):
		}
	})
	return conn, r
}

func nextStreamItem(r *wsStream, timer *time.Timer) (wsWireItem, bool) {
	select {
	case it, ok := <-r.ch:
		return it, ok
	case <-timer.C:
		return wsWireItem{}, false
	}
}

func newCellsWSServer(t *testing.T, cols, rows int) (*httptest.Server, *VirtualTerminal, *Server) {
	t.Helper()
	vt := NewVirtualTerminal(cols, rows)
	srv := NewServer(vt, cols, rows, ServerOptions{
		Plane:     PlaneCells,
		SessionID: func() string { return "sess-1" },
		Logger:    discardLogger(),
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		_ = srv.Close()
		ts.Close()
	})
	return ts, vt, srv
}

func cellsText(cells []tui.CellAttrs) string {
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

func gridVisibleStrings(g *CellGrid) []string {
	_, rows := g.Size()
	out := make([]string, rows)
	for r := 0; r < rows; r++ {
		out[r] = cellsText(g.Cells(r))
	}
	return out
}

func gridScrollbackStrings(g *CellGrid) []string {
	sb := g.Scrollback()
	out := make([]string, len(sb))
	for i, row := range sb {
		out[i] = cellsText(row)
	}
	return out
}

type transcriptModel struct {
	byRow map[int]string
	mark  int
}

func (m *transcriptModel) apply(b TranscriptBatch) {
	if m.byRow == nil {
		m.byRow = map[int]string{}
	}
	if b.Replace {
		m.byRow = map[int]string{}
		m.mark = -1
	}
	for _, rp := range b.Rows {
		if m.mark >= 0 && rp.Row < m.mark {
			continue
		}
		m.byRow[rp.Row] = strings.TrimRight(RunsText(rp.Runs), " ")
		m.mark = rp.Row + 1
	}
}

func applyFrameToScreen(model map[int]string, f *Frame) {
	if f.Full {
		for k := range model {
			delete(model, k)
		}
	}
	for _, p := range f.Patches {
		model[p.Row] = strings.TrimRight(RunsText(p.Runs), " ")
	}
}

type screenTranscript struct {
	model map[int]string
	tm    transcriptModel
	seq   uint64
}

func newScreenTranscript(f *Frame, snapBatch *TranscriptBatch) *screenTranscript {
	st := &screenTranscript{model: map[int]string{}, tm: transcriptModel{mark: -1, byRow: map[int]string{}}, seq: f.Seq}
	if snapBatch != nil {
		st.tm.apply(*snapBatch)
	}
	applyFrameToScreen(st.model, f)
	return st
}

func nonCtrlWireItems(items []wsWireItem) []wsWireItem {
	out := make([]wsWireItem, 0, len(items))
	for _, it := range items {
		if it.kind != "ctrl" {
			out = append(out, it)
		}
	}
	return out
}

// foldStrict folds post-snapshot wire items asserting:
//  1. any sb batch is IMMEDIATELY followed by its own frame of the same seq;
//  2. non-Full delta frames form a contiguous sequence (f.Seq == prevSeq+1);
//     Full frames must never regress the sequence.
//
// An unpaired trailing sb at a read-chunk boundary is returned in rest for
// the caller to prepend to the next chunk.
func (st *screenTranscript) foldStrict(items []wsWireItem) (rest []wsWireItem, err error) {
	clean := nonCtrlWireItems(items)
	prevSeq := st.seq
	for i := 0; i < len(clean); {
		if clean[i].kind == "sb" {
			next, stepErr := st.foldBatchFramePair(clean, i, prevSeq)
			if stepErr != nil {
				return nil, stepErr
			}
			if next < 0 {
				return clean[i:], nil // incomplete trailing pair: carry to next chunk
			}
			i, prevSeq = next, st.seq
			continue
		}
		if err := st.applyStandaloneFrame(clean[i].frame, prevSeq); err != nil {
			return nil, err
		}
		prevSeq = st.seq
		i++
	}
	return nil, nil
}

// foldBatchFramePair consumes clean[i] (an sb) plus its immediately following
// frame; returns next index, or (-1, nil) when the frame has not arrived yet.
func (st *screenTranscript) foldBatchFramePair(clean []wsWireItem, i int, prevSeq uint64) (int, error) {
	if i+1 >= len(clean) {
		return -1, nil
	}
	sb, fr := clean[i], clean[i+1]
	if fr.kind != "frame" || fr.frame.Seq != sb.seq {
		return 0, fmt.Errorf("scrollback batch seq=%d not immediately followed by its frame", sb.seq)
	}
	st.tm.apply(sb.batch)
	if err := st.applyFrameSeq(fr.frame, prevSeq); err != nil {
		return 0, err
	}
	return i + 2, nil
}

func (st *screenTranscript) applyStandaloneFrame(f *Frame, prevSeq uint64) error {
	if f.Full {
		st.tm.mark = -1
	}
	return st.applyFrameSeq(f, prevSeq)
}

func (st *screenTranscript) applyFrameSeq(f *Frame, prevSeq uint64) error {
	if f.Full {
		if f.Seq < prevSeq {
			return fmt.Errorf("full snapshot seq=%d regressed below previous seq=%d", f.Seq, prevSeq)
		}
	} else if prevSeq != 0 && f.Seq != prevSeq+1 {
		return fmt.Errorf("delta seq=%d not contiguous after seq=%d (lost frame)", f.Seq, prevSeq)
	}
	st.seq = f.Seq
	applyFrameToScreen(st.model, f)
	return nil
}

func readInitialSnapshot(t *testing.T, r *wsStream) (*Frame, *TranscriptBatch) {
	t.Helper()
	var lastSB *TranscriptBatch
	var lastSBSeq uint64
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		it, ok := nextStreamItem(r, timer)
		if !ok {
			t.Fatal("timed out or stream ended before initial snapshot frame")
		}
		switch it.kind {
		case "sb":
			b := it.batch
			lastSB, lastSBSeq = &b, it.seq
		case "frame":
			if lastSB != nil && lastSBSeq == it.frame.Seq {
				return it.frame, lastSB
			}
			return it.frame, nil
		}
	}
}

func collectWSUntilQuiet(r *wsStream, quiet time.Duration) []wsWireItem {
	var items []wsWireItem
	hard := time.NewTimer(3 * time.Second)
	defer hard.Stop()
	t := time.NewTimer(quiet)
	defer t.Stop()
	for {
		select {
		case it, ok := <-r.ch:
			if !ok {
				return items
			}
			items = append(items, it)
			if !t.Stop() {
				select {
				case <-t.C:
				default:
				}
			}
			t.Reset(quiet)
		case <-t.C:
			return items
		case <-hard.C:
			return items
		}
	}
}

func assertSTMatchesGrid(t *testing.T, who string, st *screenTranscript, g *CellGrid) {
	t.Helper()
	wantScreen := gridVisibleStrings(g)
	for r, w := range wantScreen {
		if st.model[r] != w {
			t.Errorf("%s screen row %d = %q, want %q\n full model=%v\n full want =%v", who, r, st.model[r], w, st.model, wantScreen)
		}
	}
	// Compare the emulator's retained absolute row window [base, base+len):
	// the emulator bounds its own retention, while a client's local history
	// may hold older rows it already received.
	mismatch := 0
	g.mu.RLock()
	base := g.emu.ScrollbackBase()
	end := base + g.emu.ScrollbackLen()
	for abs := base; abs < end; abs++ {
		w := cellsText(g.emu.ScrollbackRow(abs))
		got, ok := st.tm.byRow[abs]
		if !ok || got != w {
			if mismatch < 8 {
				t.Errorf("%s scrollback row %d = %q (present=%v), want %q", who, abs, got, ok, w)
			}
			mismatch++
		}
	}
	g.mu.RUnlock()
	if mismatch > 0 {
		t.Errorf("%s had %d mismatched scrollback rows in retained window [%d,%d)", who, mismatch, base, end)
	}
}

func collectWSForDuration(r *wsStream, d time.Duration) []wsWireItem {
	var items []wsWireItem
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		select {
		case it, ok := <-r.ch:
			if !ok {
				return items
			}
			items = append(items, it)
		case <-t.C:
			return items
		}
	}
}

func TestWSDeliversEveryDeltaFrameWithoutSilentDrops(t *testing.T) {
	assertWSLosslessFIFOOrder(t)
}

func assertWSLosslessFIFOOrder(t *testing.T) {
	const frames = 30
	ts, vt, _ := newCellsWSServer(t, 40, 6)
	_, r := dialCellsWSStream(t, ts.URL)
	fSnap, _ := readInitialSnapshot(t, r)
	snapSeq := fSnap.Seq

	for i := 1; i <= frames; i++ {
		vt.WriteString(fmt.Sprintf("\x1b[6;1Hmarker-%02d\n", i))
	}

	items := collectDeltaFrameItems(t, r, frames)
	if len(items) != 2*frames {
		t.Fatalf("wire item count = %d, want %d (every frame with its own scrollback batch)", len(items), 2*frames)
	}
	for p := 0; p < frames; p++ {
		assertLosslessDeltaPair(t, items[2*p], items[2*p+1], snapSeq+uint64(p+1), p+1)
	}
}

func collectDeltaFrameItems(t *testing.T, r *wsStream, frames int) []wsWireItem {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	var items []wsWireItem
	fcount := 0
	for fcount < frames {
		it, ok := nextStreamItem(r, timer)
		if !ok {
			t.Fatalf("stream ended or timed out with %d/%d frames (silent delta frame drops)", fcount, frames)
		}
		if it.kind == "ctrl" {
			continue
		}
		items = append(items, it)
		if it.kind == "frame" {
			fcount++
		}
	}
	return items
}

func assertLosslessDeltaPair(t *testing.T, sb, fr wsWireItem, wantSeq uint64, index int) {
	t.Helper()
	if sb.kind != "sb" || fr.kind != "frame" || sb.seq != wantSeq || fr.frame.Seq != wantSeq {
		t.Fatalf("pair %d not contiguous sb/frame at seq %d: sbSeq=%d frame=%+v", index, wantSeq, sb.seq, fr.frame)
	}
	if !patchListContains(fr.frame.Patches, fmt.Sprintf("marker-%02d", index)) {
		t.Fatalf("delta frame seq=%d missing its own patch marker-%02d", fr.frame.Seq, index)
	}
}

func patchListContains(patches []RowPatch, want string) bool {
	for _, p := range patches {
		if strings.Contains(RunsText(p.Runs), want) {
			return true
		}
	}
	return false
}

type gridStateSnap struct {
	prev           [][]tui.CellAttrs
	pend           []bool
	sent           int
	repl, stateDty bool
}

func captureGridState(g *CellGrid) gridStateSnap {
	g.mu.RLock()
	defer g.mu.RUnlock()
	s := gridStateSnap{
		prev:     make([][]tui.CellAttrs, len(g.prev)),
		pend:     append([]bool(nil), g.pending...),
		sent:     g.sentScrollback,
		repl:     g.replacePending,
		stateDty: g.stateDirty,
	}
	for r := range g.prev {
		s.prev[r] = append([]tui.CellAttrs(nil), g.prev[r]...)
	}
	return s
}

func TestFullFrameSnapshotLeavesGridDiffAndScrollbackUntouched(t *testing.T) {
	vt := NewVirtualTerminal(24, 4)
	g := vt.Grid()
	g.SetScrollbackStorage(true)
	vt.WriteString("\x1b[1;1Hbaseline")

	// Create unshipped changes, a pending transcript replacement and dirty state.
	g.Process("\x1b[3J") // replacePending = true
	g.Process("\x1b[4;1Hunshipped-sb-1\nunshipped-sb-2\n")
	g.Process("\x1b[1;1Hmutated-row-0")
	g.MarkState()
	before := captureGridState(g)

	f := vt.FullFrame()
	if after := captureGridState(g); !reflect.DeepEqual(after, before) {
		t.Fatalf("FullFrame mutated grid diff/scrollback state:\nbefore: sent=%d repl=%v state=%v\nafter:  sent=%d repl=%v state=%v",
			before.sent, before.repl, before.stateDty, after.sent, after.repl, after.stateDty)
	}
	if !f.Full {
		t.Fatal("FullFrame.Full is false")
	}
	if !f.ScrollbackReplace {
		t.Fatal("FullFrame.ScrollbackReplace is false, want true")
	}
	if len(f.Patches) != 4 {
		t.Fatalf("snapshot carried %d row patches, want all 4 rows", len(f.Patches))
	}
	assertSnapshotScrollbackMatchesRetained(t, f, g)
	assertWireCarriesSBaseline(t, f)

	// Empty retained scrollback must ALSO produce an sbr:true wire baseline.
	assertWireCarriesSBaseline(t, NewVirtualTerminal(20, 3).FullFrame())
}

func assertWireCarriesSBaseline(t *testing.T, f *Frame) {
	t.Helper()
	p, err := EncodePayload(f)
	if err != nil {
		t.Fatalf("EncodePayload: %v", err)
	}
	if len(p.Scrollback) == 0 {
		t.Fatal("snapshot payload has empty Scrollback bytes despite ScrollbackReplace")
	}
	seq, decoded, err := NewFrameCodec().DecodeScrollback(p.Scrollback)
	if err != nil || !decoded.Replace || seq != f.Seq {
		t.Fatalf("decoded snapshot scrollback: seq=%d (want %d) replace=%v err=%v", seq, f.Seq, decoded.Replace, err)
	}
}

func assertSnapshotScrollbackMatchesRetained(t *testing.T, f *Frame, g *CellGrid) {
	t.Helper()
	wantSB := gridScrollbackStrings(g)
	if len(f.Scrollback) != len(wantSB) {
		t.Fatalf("snapshot scrollback has %d rows, want %d retained rows", len(f.Scrollback), len(wantSB))
	}
	gotSB := sbStrings(TranscriptBatch{Rows: f.Scrollback})
	for i := range wantSB {
		if gotSB[i] != wantSB[i] {
			t.Errorf("snapshot sb row %d = %q, want %q", i, gotSB[i], wantSB[i])
		}
	}
}

func sbStrings(b TranscriptBatch) []string {
	out := make([]string, len(b.Rows))
	for i, rp := range b.Rows {
		out[i] = strings.TrimRight(RunsText(rp.Runs), " ")
	}
	return out
}

func TestAttachFrameSnapshotDoesNotStealStateFromExistingClients(t *testing.T) {
	ts, vt, _ := newCellsWSServer(t, 24, 5)
	_, ra := dialCellsWSStream(t, ts.URL)
	fA, sbA := readInitialSnapshot(t, ra)
	stA := newScreenTranscript(fA, sbA)

	// Leave unpublished deltas and transcript replacements pending on the grid.
	g := vt.Grid()
	g.Process("\x1b[3J") // replacePending = true
	g.Process("\x1b[1;1Hhist-A\r\nhist-B\x1b[5;1Hpush-1\npush-2\n")
	g.Process("\x1b[2;1Hpending-screen-row")
	g.MarkState()

	// Build FullFrame directly for a non-socket consumer: must be non-mutating.
	fullB := vt.FullFrame()
	if !fullB.Full {
		t.Fatal("FullFrame.Full is false")
	}

	// Attach a real second WebSocket client at the same geometry mid-flight.
	_, rb := dialCellsWSStream(t, ts.URL)
	fB, sbB := readInitialSnapshot(t, rb)
	if !fB.Full {
		t.Fatal("second client first frame must be full snapshot")
	}
	stB := newScreenTranscript(fB, sbB)

	// Publish deltas through the hub and let further frames settle.
	vt.publish(false)
	vt.WriteString("\x1b[3;1Hpost-attach-line")

	var restA, restB []wsWireItem
	var err error
	if restA, err = stA.foldStrict(collectWSUntilQuiet(ra, 120*time.Millisecond)); err != nil {
		t.Fatalf("client A stream violation: %v", err)
	}
	if restB, err = stB.foldStrict(collectWSUntilQuiet(rb, 120*time.Millisecond)); err != nil {
		t.Fatalf("client B stream violation: %v", err)
	}
	if len(restA) > 0 || len(restB) > 0 {
		t.Fatalf("unpaired trailing scrollback left over: A=%d B=%d", len(restA), len(restB))
	}
	assertSTMatchesGrid(t, "client A", stA, g)
	assertSTMatchesGrid(t, "client B", stB, g)
}

func TestWSSnapshotPrecedesHubDeltasForJoiningClient(t *testing.T) {
	ts, vt, _ := newCellsWSServer(t, 24, 6)
	vt.WriteString("\x1b[1;1Hseed")

	stop := make(chan struct{})
	pubDone := make(chan struct{})
	go func() {
		defer close(pubDone)
		i := 0
		for {
			select {
			case <-stop:
				return
			default:
			}
			i++
			vt.WriteString(fmt.Sprintf("\x1b[6;1Hline-%04d\n", i))
			time.Sleep(200 * time.Microsecond)
		}
	}()

	// Join 6 clients concurrently while publishes stream, keep them all
	// attached during the burst, then stop publishes and drain each socket to
	// quiet before comparing convergence with the final server grid.
	streams := make([]*wsStream, 0, 6)
	sts := make([]*screenTranscript, 0, 6)
	rests := make([][]wsWireItem, 0, 6)
	for k := 0; k < 6; k++ {
		_, r := dialCellsWSStream(t, ts.URL)
		streams = append(streams, r)
		fSnap, sbSnap := readInitialSnapshot(t, r)
		if !fSnap.Full {
			t.Fatalf("client %d first frame Full = false, want authoritative snapshot first", k)
		}
		st := newScreenTranscript(fSnap, sbSnap)
		sts = append(sts, st)
		rest, err := st.foldStrict(collectWSForDuration(r, 60*time.Millisecond))
		if err != nil {
			t.Fatalf("client %d mid-burst stream violated snapshot/delta order: %v", k, err)
		}
		rests = append(rests, rest)
	}
	close(stop)
	<-pubDone
	for k, r := range streams {
		items := append(rests[k], collectWSUntilQuiet(r, 200*time.Millisecond)...)
		rest, err := sts[k].foldStrict(items)
		if err != nil || len(rest) > 0 {
			t.Fatalf("client %d final drain stream violation: err=%v rest=%d", k, err, len(rest))
		}
		assertSTMatchesGrid(t, fmt.Sprintf("client %d", k), sts[k], vt.Grid())
	}
}

func TestClientJSScrollbackDeduplicatesByAbsoluteRow(t *testing.T) {
	h := newClientHarness(t)
	deliverSBRows(t, h, false, 10, "a", "b", "c")
	if got := transcriptRowCount(t, h); got != 3 {
		t.Fatalf("initial non-zero-base batch gave %d rows, want 3", got)
	}

	// Overlapping post-snapshot rows 11,12 must be skipped; 13,14 appended.
	deliverSBRows(t, h, false, 11, "DUP-b", "DUP-c", "d", "e")
	if got := transcriptRowCount(t, h); got != 5 {
		t.Fatalf("after overlapping batch transcript has %d rows, want 5", got)
	}
	txt := h.text(t, h.transcript(t))
	if strings.Contains(txt, "DUP-") || !strings.Contains(txt, "d") || !strings.Contains(txt, "e") {
		t.Fatalf("overlap dedupe wrong text: %q", txt)
	}

	// Entirely duplicate batch below high-water mark is ignored.
	deliverSBRows(t, h, false, 10, "DUP-a", "DUP-b", "DUP-c")
	if got := transcriptRowCount(t, h); got != 5 {
		t.Errorf("fully duplicate batch changed transcript count to %d", got)
	}

	// sbr resets transcript and mark even for non-zero base rows.
	deliverSBRows(t, h, true, 50, "x50", "x51")
	if got := transcriptRowCount(t, h); got != 2 {
		t.Fatalf("after sbr transcript count = %d, want 2", got)
	}
	deliverSBRows(t, h, false, 50, "DUP-x50", "DUP-x51", "x52")
	if got := transcriptRowCount(t, h); got != 3 {
		t.Errorf("post-sbr overlapping batch left %d rows, want 3 (mark should be 52)", got)
	}

	// Empty sbr wipes transcript and still resets mark for arbitrary next base.
	deliverSBRows(t, h, true, 0)
	if got := transcriptRowCount(t, h); got != 0 {
		t.Fatalf("empty sbr left %d rows, want 0", got)
	}
	deliverSBRows(t, h, false, 200, "z200", "z201")
	if got := transcriptRowCount(t, h); got != 2 {
		t.Fatalf("non-zero-base batch after empty sbr gave %d rows, want 2", got)
	}
}

func deliverSBRows(t *testing.T, h *clientHarness, replace bool, start int, texts ...string) {
	t.Helper()
	rows := make([]RowPatch, 0, len(texts))
	for i, txt := range texts {
		rows = append(rows, RowPatch{Row: start + i, Runs: []Run{{Text: txt}}})
	}
	b, err := NewFrameCodec().EncodeScrollback(1, TranscriptBatch{Rows: rows, Replace: replace})
	if err != nil {
		t.Fatalf("encode scrollback: %v", err)
	}
	h.deliver(t, string(b))
}

func socketCloseCalledByPage(h *clientHarness) bool {
	v := h.vm.Get("__closed")
	return v != nil && !goja.IsUndefined(v)
}

func TestClientJSSlowClientByeReconnectsWhileSessionByeStops(t *testing.T) {
	h := newClientHarness(t)
	h.open(t)
	h.deliver(t, `{"t":"bye","text":"slow_client"}`)
	if !socketCloseCalledByPage(h) {
		t.Fatal("slow_client bye did not close the live socket to trigger reconnect")
	}
	h.call(t, "__wsDropped") // browser completes socket close -> onclose fires
	if len(timerDelays(t, h)) == 0 {
		t.Fatal("slow_client bye disabled reconnect timers (client stayed closed)")
	}

	h2 := newClientHarness(t)
	h2.open(t)
	before := len(timerDelays(t, h2))
	h2.deliver(t, `{"t":"bye","text":"session ended"}`)
	if socketCloseCalledByPage(h2) {
		t.Fatal("session ended bye should not close socket itself before server close")
	}
	h2.call(t, "__wsDropped") // onclose fires with detached=true: must not retry
	if after := len(timerDelays(t, h2)); after != before {
		t.Fatalf("session ended bye scheduled reconnect timers (%d -> %d), want none added", before, after)
	}
}

func TestClientJSScrollbackUntouchedOnBlocksPlane(t *testing.T) {
	h := newClientHarnessIn(t, "blocks")
	deliverSBRows(t, h, true, 0, "one", "two")
	deliverSBRows(t, h, false, 2, "three")
	if got := transcriptRowCount(t, h); got != 0 {
		t.Fatalf("blocks plane appended %d scrollback rows, want 0", got)
	}
}
