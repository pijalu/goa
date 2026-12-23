// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
)

// writeSpy counts underlying Write calls made by the store's writer and records
// bytes actually written to the sink, plus bytes present at Close time.
type writeSpy struct {
	mu            sync.Mutex
	calls         int
	closed        int
	buf           bytes.Buffer
	bytesAtClose  int
	closeObserved bool
}

func (w *writeSpy) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls++
	return w.buf.Write(p)
}

func (w *writeSpy) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.bytesAtClose = w.buf.Len()
	w.closeObserved = true
	w.closed++
	return nil
}

func (w *writeSpy) stats() (calls, closed, bufLen, atClose int, closeSeen bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.calls, w.closed, w.buf.Len(), w.bytesAtClose, w.closeObserved
}

func (w *writeSpy) bytesCopy() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]byte(nil), w.buf.Bytes()...)
}

func attachWriteSpy(s *FileEventStore, spy *writeSpy) {
	s.openSink = func() (io.Writer, io.Closer, error) {
		return spy, spy, nil
	}
}

func decodeJSONLines(t *testing.T, raw []byte) []Event {
	t.Helper()
	trimmed := bytes.TrimRight(raw, "\n")
	if len(trimmed) == 0 {
		return nil
	}
	lines := bytes.Split(trimmed, []byte{'\n'})
	out := make([]Event, 0, len(lines))
	for i, ln := range lines {
		if !json.Valid(ln) {
			t.Fatalf("line %d is not valid JSON: %q", i, ln)
		}
		var ev Event
		if err := json.Unmarshal(ln, &ev); err != nil {
			t.Fatalf("unmarshal line %d: %v", i, err)
		}
		out = append(out, ev)
	}
	return out
}

func smallPayloadEvent(i int) Event {
	return Event{
		Type:    EventAgentMessage,
		RunID:   "run-buf",
		AgentID: "coder-1",
		Role:    "coder",
		Payload: map[string]any{"text": fmt.Sprintf("tok-%d|", i)},
	}
}

func appendCheckedStoreBatch(t *testing.T, s *FileEventStore, spy *writeSpy, b int) {
	t.Helper()
	beforeCalls, _, _, _, _ := spy.stats()
	for i := 0; i < 20; i++ {
		if err := s.Append(smallPayloadEvent(b*20 + i)); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
	midCalls, _, _, _, _ := spy.stats()
	if midCalls != beforeCalls {
		t.Errorf("batch %d wrote %d times before Flush, want 0 (buffered)", b, midCalls-beforeCalls)
	}
	s.Flush()
	afterCalls, _, _, _, _ := spy.stats()
	if delta := afterCalls - midCalls; delta < 1 || delta > 3 {
		t.Errorf("batch %d Flush produced %d writes, want 1..3", b, delta)
	}
}

func assertBatchedLineContents(t *testing.T, got []Event) {
	t.Helper()
	if len(got) != 100 {
		t.Fatalf("decoded lines = %d, want 100", len(got))
	}
	for i, ev := range got {
		if ev.Seq != int64(i+1) {
			t.Fatalf("line %d seq = %d, want %d", i, ev.Seq, i+1)
		}
		wantText := fmt.Sprintf("tok-%d|", i)
		if ev.Payload["text"] != wantText {
			t.Fatalf("line %d text = %v, want %q", i, ev.Payload["text"], wantText)
		}
	}
}

func testBatchedStoreBuffering(t *testing.T) {
	s := NewFileEventStore(t.TempDir(), "run-buf")
	spy := &writeSpy{}
	attachWriteSpy(s, spy)

	// 5 flush batches of 20 small appends: 100 appends must produce <= 5
	// underlying Write calls, and 0 unflushed Write calls between flushes.
	for b := 0; b < 5; b++ {
		appendCheckedStoreBatch(t, s, spy, b)
	}
	calls, _, _, _, _ := spy.stats()
	if calls < 1 || calls > 5 {
		t.Errorf("underlying Write calls = %d for 100 appends across 5 flushes, want <= 5 (unbatched is 100)", calls)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	assertBatchedLineContents(t, decodeJSONLines(t, spy.bytesCopy()))
}

func assertSpyFlushedBeforeSingleClose(t *testing.T, spy *writeSpy) {
	t.Helper()
	calls, closed, bufLen, atClose, closeSeen := spy.stats()
	if closed != 1 || !closeSeen {
		t.Fatalf("Close called %d times on sink, want 1", closed)
	}
	if atClose != bufLen || bufLen == 0 {
		t.Errorf("bytes flushed before Close = %d, total flushed = %d; want all bytes flushed BEFORE close", atClose, bufLen)
	}
	if calls > 2 {
		t.Errorf("Close flush produced %d total underlying writes, want <= 2", calls)
	}
}

func testBatchedStoreCloseFlushesBeforeClosing(t *testing.T) {
	s := NewFileEventStore(t.TempDir(), "run-buf")
	spy := &writeSpy{}
	attachWriteSpy(s, spy)

	for i := 0; i < 3; i++ {
		if err := s.Append(smallPayloadEvent(i)); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
	if callsBefore, _, _, _, _ := spy.stats(); callsBefore != 0 {
		t.Errorf("underlying writes before Flush/Close = %d, want 0 for small partial buffer", callsBefore)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	assertSpyFlushedBeforeSingleClose(t, spy)
	// Idempotent Close on already-closed store.
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, closed2, _, _, _ := spy.stats(); closed2 != 1 {
		t.Errorf("second Close closed underlying writer again (%d times)", closed2)
	}
	if got := decodeJSONLines(t, spy.bytesCopy()); len(got) != 3 {
		t.Errorf("flushed lines on Close = %d, want 3", len(got))
	}
}

func TestFileEventStore_WriteBatchingAndCloseFlush(t *testing.T) {
	t.Run("bufio_reduces_write_syscalls_per_batch", testBatchedStoreBuffering)
	t.Run("close_flushes_then_closes", testBatchedStoreCloseFlushesBeforeClosing)
}

func appendConcurrentBatch(t *testing.T, s *FileEventStore, g int) {
	t.Helper()
	for i := 0; i < 125; i++ {
		ev := Event{Type: EventAgentMessage, RunID: "run-conc", Payload: map[string]any{"g": g, "i": i, "text": "payload"}}
		if err := s.Append(ev); err != nil {
			t.Errorf("Append: %v", err)
			return
		}
	}
}

func TestFileEventStore_ConcurrentAppendFlushValidSeqOrder(t *testing.T) {
	s := NewFileEventStore(t.TempDir(), "run-conc")
	stopFlush := make(chan struct{})
	flusherDone := make(chan struct{})
	go func() {
		defer close(flusherDone)
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stopFlush:
				s.Flush()
				return
			case <-tick.C:
				s.Flush()
			}
		}
	}()

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			appendConcurrentBatch(t, s, g)
		}(g)
	}
	wg.Wait()
	close(stopFlush)
	<-flusherDone
	s.Flush()
	defer s.Close()

	raw, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	evts := decodeJSONLines(t, raw)
	if len(evts) != 1000 {
		t.Fatalf("line count = %d, want 1000", len(evts))
	}
	seen := make(map[[2]int]bool, 1000)
	for i, ev := range evts {
		if ev.Seq != int64(i+1) {
			t.Fatalf("line %d seq = %d, want %d (file order must match seq order)", i, ev.Seq, i+1)
		}
		g := int(ev.Payload["g"].(float64))
		idx := int(ev.Payload["i"].(float64))
		seen[[2]int{g, idx}] = true
	}
	if len(seen) != 1000 {
		t.Errorf("distinct events persisted = %d, want 1000", len(seen))
	}
	replayed, err := s.Replay()
	if err != nil || len(replayed) != 1000 {
		t.Fatalf("Replay got %d events err=%v, want 1000", len(replayed), err)
	}
}

func TestFileEventStore_CrossInstanceReplaySeesUnflushedAppends(t *testing.T) {
	dir := t.TempDir()
	s1 := NewFileEventStore(dir, "run-shared")
	if err := s1.Append(Event{Type: EventRunStarted, RunID: "run-shared", Payload: map[string]any{"objective": "shared"}}); err != nil {
		t.Fatalf("Append: %v", err)
	}
	// A fresh store handle for the same log must observe appended events via
	// Replay (which flushes buffered bytes for that log before reading).
	s2 := NewFileEventStore(dir, "run-shared")
	got, err := s2.Replay()
	if err != nil || len(got) != 1 {
		t.Fatalf("fresh instance Replay = %d events, err=%v, want 1", len(got), err)
	}
	sums, err := ListRuns(dir)
	if err != nil || len(sums) != 1 || sums[0].Objective != "shared" {
		t.Fatalf("ListRuns = %+v err=%v, want run objective 'shared'", sums, err)
	}
	s1.Flush()
}

type memReplayStore struct {
	path   string
	events []Event
}

func (m *memReplayStore) Append(evt Event) error {
	evt.Seq = int64(len(m.events) + 1)
	m.events = append(m.events, evt)
	return nil
}
func (m *memReplayStore) Replay() ([]Event, error) { return append([]Event(nil), m.events...), nil }
func (m *memReplayStore) Path() string             { return m.path }

func replayFixtureEvents() []Event {
	base := time.Unix(1700000000, 0).UTC()
	evs := []Event{
		{Type: EventRunStarted, RunID: "run-snap", Timestamp: base, Payload: map[string]any{
			"objective": "batch objective", "name": "calm.otter", "goal_id": "g-77", "topology": "fanout",
		}},
		{Type: EventAgentStarted, RunID: "run-snap", AgentID: "coder-1", Role: "coder", Model: "m1", Timestamp: base},
	}
	for i := 0; i < 25; i++ {
		evs = append(evs, Event{
			Type: EventAgentMessage, RunID: "run-snap", AgentID: "coder-1", Role: "coder",
			Timestamp: base.Add(time.Duration(i) * time.Millisecond),
			Payload:   map[string]any{"text": fmt.Sprintf("part-%d ", i)},
		})
	}
	return append(evs,
		Event{Type: EventAgentSteered, RunID: "run-snap", AgentID: "coder-1", Role: "coder", Timestamp: base, Payload: map[string]any{"text": "steer faster"}},
		Event{Type: EventAgentStats, RunID: "run-snap", AgentID: "coder-1", Role: "coder", Timestamp: base, Payload: map[string]any{
			"turns": 1, "tokens_in": 120, "tokens_out": 45, "tool_calls": 2,
		}},
		Event{Type: EventAgentFinished, RunID: "run-snap", AgentID: "coder-1", Role: "coder", Timestamp: base, Payload: map[string]any{"outcome": "ok"}},
		Event{Type: EventRunFinished, RunID: "run-snap", Timestamp: base, Payload: map[string]any{"ok": true, "cancelled": false}},
	)
}

func mustReplaySnapshot(t *testing.T, store EventStore) *RunSnapshot {
	t.Helper()
	snap, err := ReplaySnapshot(store)
	if err != nil {
		t.Fatalf("ReplaySnapshot(%s): %v", store.Path(), err)
	}
	return snap
}

func appendEventsOrFail(t *testing.T, store EventStore, events []Event) {
	t.Helper()
	for _, e := range events {
		if err := store.Append(e); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
}

func assertSnakeCaseJSONLSchema(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if strings.Contains(string(raw), `"Payload"`) || !strings.Contains(string(raw), `"run_id"`) {
		t.Errorf("JSONL schema changed")
	}
}

func TestFileEventStore_ReplaySnapshotIdenticalWithBatching(t *testing.T) {
	dir := t.TempDir()
	events := replayFixtureEvents()
	ref := &memReplayStore{path: "mem"}
	appendEventsOrFail(t, ref, events)
	snapRef := mustReplaySnapshot(t, ref)

	s := NewFileEventStore(dir, "run-snap")
	appendEventsOrFail(t, s, events)
	// Close must flush all buffered appends to disk before closing fd.
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	fresh := NewFileEventStore(dir, "run-snap")
	if snapDisk := mustReplaySnapshot(t, fresh); !reflect.DeepEqual(snapDisk, snapRef) {
		t.Errorf("ReplaySnapshot after batched Close differs from reference:\ngot  %+v\nwant %+v", snapDisk, snapRef)
	}
	if snapSameHandle := mustReplaySnapshot(t, s); !reflect.DeepEqual(snapSameHandle, snapRef) {
		t.Errorf("ReplaySnapshot on closed store handle differs from reference")
	}
	// JSONL line schema stays unchanged (snake_case keys only).
	assertSnakeCaseJSONLSchema(t, fresh.Path())
}

// parkingAppendStore parks the writer inside its first Append until gate closes,
// guaranteeing events submitted meanwhile are still queued in durableSink.ch.
type parkingAppendStore struct {
	inner   *FileEventStore
	entered chan struct{}
	gate    chan struct{}
	once    sync.Once
}

func (p *parkingAppendStore) Append(evt Event) error {
	parked := false
	p.once.Do(func() {
		parked = true
	})
	if parked {
		close(p.entered)
		<-p.gate
	}
	return p.inner.Append(evt)
}
func (p *parkingAppendStore) Replay() ([]Event, error) { return p.inner.Replay() }
func (p *parkingAppendStore) Path() string             { return p.inner.Path() }
func (p *parkingAppendStore) Flush()                   { p.inner.Flush() }

// observingCloseStore records flush-before-close ordering and how many complete
// lines are physically readable on the OS file descriptor at Close time.
type observingCloseStore struct {
	inner                EventStore
	closeInner           io.Closer
	mu                   sync.Mutex
	lastOpFlush          bool
	lastFlushBeforeClose bool
	closeCalled          bool
	linesAtClose         int
	closeCalls           int
}

func (o *observingCloseStore) Append(evt Event) error   { return o.inner.Append(evt) }
func (o *observingCloseStore) Replay() ([]Event, error) { return o.inner.Replay() }
func (o *observingCloseStore) Path() string             { return o.inner.Path() }

func (o *observingCloseStore) Flush() {
	o.mu.Lock()
	o.lastOpFlush = true
	o.mu.Unlock()
	if f, ok := o.inner.(flusher); ok {
		f.Flush()
	}
}

func (o *observingCloseStore) Close() error {
	o.mu.Lock()
	if o.closeCalled {
		o.mu.Unlock()
		return nil
	}
	o.closeCalled = true
	o.lastFlushBeforeClose = o.lastOpFlush
	o.linesAtClose = countNewlinesOnDisk(o.inner.Path())
	o.closeCalls++
	o.mu.Unlock()
	return o.closeInner.Close()
}

func countNewlinesOnDisk(path string) int {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return bytes.Count(raw, []byte{'\n'})
}

func (o *observingCloseStore) snapshot() (closeCalled, lastFlushBeforeClose bool, linesAtClose, closeCalls int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.closeCalled, o.lastFlushBeforeClose, o.linesAtClose, o.closeCalls
}

func parkSinkWriterOrFail(t *testing.T, sink *durableSink, parking *parkingAppendStore) {
	t.Helper()
	sink.submit(Event{Type: EventAgentMessage, RunID: "run-stop-tail", AgentID: "a", Payload: map[string]any{"idx": 0}})
	select {
	case <-parking.entered:
	case <-time.After(time.Second):
		close(parking.gate)
		sink.close()
		t.Fatal("writer never entered parking Append")
	}
}

func drainAndCloseParkedStore(t *testing.T, sink *durableSink, parking *parkingAppendStore, obs *observingCloseStore) {
	t.Helper()
	close(parking.gate)
	stopDone := make(chan error, 1)
	go func() {
		sink.close()
		stopDone <- obs.Close()
	}()
	select {
	case err := <-stopDone:
		if err != nil {
			t.Fatalf("Close returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sink close + store Close did not finish draining queued batches")
	}
	sink.close() // idempotent
	_ = obs.Close()
}

func assertObservedCloseFlushedLines(t *testing.T, obs *observingCloseStore, wantLines int) {
	t.Helper()
	closed, flushBeforeClose, linesAtClose, closeCalls := obs.snapshot()
	if !closed || closeCalls != 1 {
		t.Errorf("store Close calls = %d (called=%v), want 1 idempotent close", closeCalls, closed)
	}
	if !flushBeforeClose {
		t.Errorf("store Flush was not called before store Close")
	}
	if linesAtClose != wantLines {
		t.Errorf("complete lines physically on disk at store Close = %d, want %d (flush must run BEFORE store close; zero lost tail lines)", linesAtClose, wantLines)
	}
}

func assertSeqAndIdxOrder(t *testing.T, got []Event) {
	t.Helper()
	for i, ev := range got {
		if ev.Seq != int64(i+1) || int(ev.Payload["idx"].(float64)) != i {
			t.Fatalf("event %d seq=%d payload=%v, want seq/idx=%d", i, ev.Seq, ev.Payload, i)
		}
	}
}

func TestDurableSink_StopFlushesQueuedBatchesBeforeStoreClose(t *testing.T) {
	dir := t.TempDir()
	fileStore := NewFileEventStore(dir, "run-stop-tail")
	parking := &parkingAppendStore{
		inner:   fileStore,
		entered: make(chan struct{}),
		gate:    make(chan struct{}),
	}
	obs := &observingCloseStore{inner: parking, closeInner: fileStore}
	sink := newDurableSink(obs)
	parkSinkWriterOrFail(t, sink, parking)
	const tail = 500
	for i := 1; i <= tail; i++ {
		sink.submit(Event{Type: EventAgentMessage, RunID: "run-stop-tail", AgentID: "a", Payload: map[string]any{"idx": i}})
	}

	// Close gate and immediately stop sink + close store (the ordering Runtime.Stop
	// must guarantee: drain+flush sink before closing store).
	drainAndCloseParkedStore(t, sink, parking, obs)
	assertObservedCloseFlushedLines(t, obs, tail+1)
	got, err := fileStore.Replay()
	if err != nil || len(got) != tail+1 {
		t.Fatalf("Replay after Stop = %d events err=%v, want %d", len(got), err, tail+1)
	}
	assertSeqAndIdxOrder(t, got)
}

func TestRuntimeStop_FlushesSinkBatchesBeforeStoreClose(t *testing.T) {
	dir := t.TempDir()
	fileStore := NewFileEventStore(dir, "run-rt-stop")
	obs := &observingCloseStore{inner: fileStore, closeInner: fileStore}
	cfg := config.OrchestratorConfig{Roles: map[string]config.OrchestratorRole{"coder": {Model: "m"}}}
	rt, err := NewRuntime(cfg, NewBoundedAgentPool(cfg, nopFactory()), obs, dir)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rt.runID = "run-rt-stop"
	const n = 300
	for i := 0; i < n; i++ {
		rt.emit(Event{Type: EventAgentMessage, AgentID: "coder-1", Role: "coder", Payload: map[string]any{"text": fmt.Sprintf("m%d", i)}})
	}
	// Also direct Append outside sink (like persistRunStarted) must be flushed too.
	if err := fileStore.Append(Event{Type: EventRunStarted, RunID: "run-rt-stop", Payload: map[string]any{"objective": "o"}}); err != nil {
		t.Fatal(err)
	}
	rt.Stop()
	rt.Stop() // idempotent

	closed, flushBeforeClose, linesAtClose, closeCalls := obs.snapshot()
	if !closed || closeCalls != 1 {
		t.Errorf("Runtime.Stop store Close calls = %d (closed=%v), want exactly 1", closeCalls, closed)
	}
	if !flushBeforeClose {
		t.Errorf("Runtime.Stop closed store without flushing sink first")
	}
	// 300 message events + 1 run_started; if coalescing collapses messages at runtime
	// level, rt.emit bypasses coalescing, so exactly n+1 lines reach the sink.
	if linesAtClose != n+1 {
		t.Errorf("lines on fd at store Close = %d, want %d (zero lost tail lines)", linesAtClose, n+1)
	}
	replayed, err := fileStore.Replay()
	if err != nil || len(replayed) != n+1 {
		t.Errorf("Replay after Runtime.Stop = %d events, err=%v, want %d", len(replayed), err, n+1)
	}
}
