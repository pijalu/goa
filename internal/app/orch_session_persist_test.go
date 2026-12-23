// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/plugins"
	"github.com/pijalu/goa/tui"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

// parkedSessionWriter blocks inside WriteEvent until release is closed and
// records every delivered event in FIFO order afterwards.
type parkedSessionWriter struct {
	entered  chan struct{}
	release  chan struct{}
	parkOnce sync.Once
	mu       sync.Mutex
	events   []agentic.OutputEvent
	notify   chan struct{} // cap 1 signaled after each recorded event
}

func newParkedSessionWriter(park bool) *parkedSessionWriter {
	w := &parkedSessionWriter{
		entered: make(chan struct{}),
		release: make(chan struct{}),
		notify:  make(chan struct{}, 1),
	}
	if !park {
		close(w.release)
	}
	return w
}

func (w *parkedSessionWriter) WriteEvent(ev agentic.OutputEvent) {
	w.parkOnce.Do(func() { close(w.entered) })
	<-w.release
	w.mu.Lock()
	w.events = append(w.events, ev)
	w.mu.Unlock()
	select {
	case w.notify <- struct{}{}:
	default:
	}
}

func (w *parkedSessionWriter) unblock() {
	select {
	case <-w.release:
	default:
		close(w.release)
	}
}

func (w *parkedSessionWriter) snapshot() []agentic.OutputEvent {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]agentic.OutputEvent(nil), w.events...)
}

func (w *parkedSessionWriter) joinText() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var b strings.Builder
	for _, ev := range w.events {
		b.WriteString(ev.Text)
		b.WriteByte('\n')
	}
	return b.String()
}

func TestOrchSessionPersister_BlockedWriterNeverBlocksHandlerCaller(t *testing.T) {
	t.Run("channel_parked_writer_caller_returns_without_disk_unblock", testPersisterBlockedWriterCallerReturns)
}

func testPersisterBlockedWriterCallerReturns(t *testing.T) {
	w := newParkedSessionWriter(true)
	t.Cleanup(w.unblock) // guaranteed release via channel even on test failure

	subs := testSubsystems()
	subs.sessionStore = nil // force fake writer override path
	a := &App{subs: subs, orchSessionWriter: w}

	// First lifecycle event enqueues a critical item and wakes worker.
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvSourceStarted, Meta: map[string]string{"objective": "blocked"}})
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: "coder-1", Role: "coder", Model: "m"})

	// Synchronize until writer goroutine has entered WriteEvent and is parked.
	select {
	case <-w.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("worker never entered fake WriteEvent")
	}

	// While writer is parked on release channel, caller feeds 1,000 chunks plus
	// tool calls, tool results and final/finish events on a caller goroutine.
	callerDone := make(chan struct{})
	go func() {
		defer close(callerDone)
		feedThousandOrchEvents(a)
	}()

	// Assert caller finished BEFORE releasing the parked disk writer (no sleeps;
	// timeout is strictly a deadlock failure guard).
	select {
	case <-callerDone:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("handleOrchViewEvent blocked >500ms while fake session writer was parked")
	}
	select {
	case <-w.release:
		t.Fatal("writer release was closed early (test invariant broken)")
	default:
	}

	// Release parked writer via channel and cleanly stop/flush persister.
	w.unblock()
	a.stopOrchSessionPersister()

	out := w.joinText()
	for _, want := range []string{"— run started: blocked —", "— agent started", "tool bash ", "tool result (bash)", "— agent finished (ok) —", "— run finished (ok) —", "FINAL_REPLY_MARKER_42"} {
		if !strings.Contains(out, want) {
			t.Errorf("persisted output missing guaranteed item %q", want)
		}
	}
	if n := strings.Count(out, "FINAL_REPLY_MARKER_42"); n != 1 {
		t.Errorf("final assistant text marker persisted %d times, want exactly 1", n)
	}
}

func feedThousandOrchEvents(a *App) {
	const wantFinal = "prefix FINAL_REPLY_MARKER_42 suffix"
	for i := 0; i < 500; i++ {
		a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: "coder-1", Role: "coder", Text: "tk "})
		a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: "coder-1", Role: "coder", Text: "chunk "})
		if i%100 == 0 {
			a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentToolCall, AgentID: "coder-1", Role: "coder", Tool: "bash", ToolInput: `{"command":"true"}`, CallID: "c"})
			a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentToolResult, AgentID: "coder-1", Role: "coder", Tool: "bash", CallID: "c", Text: "ok", OK: true})
		}
	}
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: "coder-1", Role: "coder", Text: ""})
	// Agent finishes with authoritative whole-turn text (covers any flushed segments).
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentFinished, AgentID: "coder-1", Role: "coder", Status: "ok", Text: wantFinal})
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvSourceFinished, Status: "ok"})
}

func TestOrchSessionPersister_SegmentAggregationPartialFlushAndGuaranteedDelivery(t *testing.T) {
	t.Run("stop_flushes_open_segments_deterministically", testPersisterStopFlushesOpenSegments)
	t.Run("periodic_partial_flush_while_segment_open", testPersisterPeriodicPartialFlush)
	t.Run("size_cap_partial_flush", testPersisterSizeCapFlush)
	t.Run("overflow_drops_only_thinking_never_critical", testPersisterOverflowKeepsCritical)
	t.Run("session_store_close_hook_flushes_persister", testPersisterCloseHookFlushes)
}

func testPersisterStopFlushesOpenSegments(t *testing.T) {
	w := newParkedSessionWriter(false)
	p := newOrchSessionPersister(w, orchPersisterConfig{flushInterval: time.Hour, maxSegment: 1 << 20})
	defer p.Stop()

	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: "a1", Role: "coder", Text: "think-part-1 "})
	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: "a1", Role: "coder", Text: "think-part-2"})
	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: "a1", Role: "coder", Text: "body-part-1 "})
	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: "a1", Role: "coder", Text: "body-part-2"})
	p.Stop() // synchronous clean shutdown flush joins worker before returning

	out := w.joinText()
	if !strings.Contains(out, "(thinking) think-part-1 think-part-2") {
		t.Errorf("Stop did not flush aggregated thinking segment verbatim, got:\n%s", out)
	}
	if strings.Count(out, "body-part-1 body-part-2") != 1 {
		t.Errorf("Stop did not persist aggregated assistant segment exactly once, got:\n%s", out)
	}
	// Idempotent second Stop must be safe and not duplicate writes.
	p.Stop()
	if got := len(w.snapshot()); got != 2 {
		t.Errorf("event count after idempotent Stop = %d, want 2", got)
	}
}

func testPersisterPeriodicPartialFlush(t *testing.T) {
	w := newParkedSessionWriter(false)
	p := newOrchSessionPersister(w, orchPersisterConfig{flushInterval: 20 * time.Millisecond, maxSegment: 1 << 20})
	defer p.Stop()

	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: "a1", Role: "coder", Text: "periodic-think-marker"})
	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: "a1", Role: "coder", Text: "periodic-body-marker"})

	// Wait on channel notification (no sleeps) until both open segments flushed.
	waitWriterEvents(t, w, 2)
	out := w.joinText()
	if !strings.Contains(out, "(thinking) periodic-think-marker") || !strings.Contains(out, "periodic-body-marker") {
		t.Errorf("periodic partial flush output missing open segment text:\n%s", out)
	}
}

func testPersisterSizeCapFlush(t *testing.T) {
	w := newParkedSessionWriter(false)
	p := newOrchSessionPersister(w, orchPersisterConfig{flushInterval: time.Hour, maxSegment: 50})
	defer p.Stop()

	for i := 0; i < 6; i++ {
		p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: "a1", Role: "coder", Text: "0123456789"})
	}
	// 60 bytes > 50 cap with 1h timer -> size cap must flush without waiting for timer.
	waitWriterEvents(t, w, 1)
	out := w.joinText()
	if !strings.Contains(out, "(thinking) 0123456789") {
		t.Errorf("size-cap flush missing thinking text:\n%s", out)
	}
}

func testPersisterOverflowKeepsCritical(t *testing.T) {
	w := newParkedSessionWriter(true)
	t.Cleanup(w.unblock)
	p := newOrchSessionPersister(w, orchPersisterConfig{softMaxQueue: 8, maxSegment: 16, flushInterval: time.Hour})
	defer p.Stop()

	// Park worker on first thinking item, then overflow queue with non-critical thinking.
	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: "a1", Role: "coder", Text: strings.Repeat("x", 20)})
	select {
	case <-w.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("worker never parked")
	}
	for i := 0; i < 100; i++ {
		p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: "a1", Role: "coder", Text: strings.Repeat("y", 20)})
	}
	if p.DroppedCount() == 0 {
		t.Error("DroppedCount = 0 after 100 non-critical thinking items over softMaxQueue=8, want >0")
	}

	// Critical events must never be dropped even when soft bound exceeded.
	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentToolCall, AgentID: "a1", Role: "coder", Tool: "edit", ToolInput: `{"path":"a.go"}`, CallID: "c1"})
	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentToolResult, AgentID: "a1", Role: "coder", Tool: "edit", CallID: "c1", Text: "done", OK: true})
	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: "a1", Role: "coder", Text: "critical-answer"})
	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentFinished, AgentID: "a1", Role: "coder", Status: "ok", Text: "critical-answer"})
	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvSourceFinished, Status: "ok"})

	w.unblock()
	p.Stop()

	out := w.joinText()
	for _, want := range []string{"tool edit ", "tool result (edit)", "critical-answer", "— agent finished (ok) —", "— run finished (ok) —"} {
		if !strings.Contains(out, want) {
			t.Errorf("overflow dropped guaranteed event %q; output:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "critical-answer"); n != 1 {
		t.Errorf("critical-answer count = %d, want exactly 1", n)
	}
}

func testPersisterCloseHookFlushes(t *testing.T) {
	dir := t.TempDir()
	store := core.NewSessionStore(dir)
	store.StartSession()
	sessDir := dir

	w := newOrchSessionPersister(store, orchPersisterConfig{flushInterval: time.Hour, maxSegment: 1 << 20})
	store.SetBeforeCloseHook(w.Stop)
	defer w.Stop()

	w.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvSourceStarted, Meta: map[string]string{"objective": "hook-test"}})
	w.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: "a1", Role: "coder"})
	w.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: "a1", Role: "coder", Text: "hook-final-answer"})
	w.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentFinished, AgentID: "a1", Role: "coder", Status: "ok", Text: "hook-final-answer"})

	sid := store.SessionID()
	if err := store.Close(); err != nil {
		t.Fatalf("store.Close: %v", err)
	}
	events := readSessionJSONLStrict(t, sessDir, sid)
	joined := ""
	for _, ev := range events {
		joined += ev.Text + "\n"
	}
	if strings.Count(joined, "hook-final-answer") != 1 {
		t.Errorf("store.Close() hook flush final text count = %d, want 1; JSONL:\n%s", strings.Count(joined, "hook-final-answer"), joined)
	}
}

func waitWriterEvents(t *testing.T, w *parkedSessionWriter, want int) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for {
		if len(w.snapshot()) >= want {
			return
		}
		select {
		case <-w.notify:
		case <-deadline.C:
			t.Fatalf("timeout waiting for %d writer events (have %d)", want, len(w.snapshot()))
		}
	}
}

func TestOrchForwarder_FooterThrottleIntervalFakeClock(t *testing.T) {
	t.Run("interval_elapsed_refreshes_footer_without_sleep", testFooterThrottleFakeClockInterval)
}

func testFooterThrottleFakeClockInterval(t *testing.T) {
	// Reuse counting quota bridge and set fake clock for chrome throttle.
	var calls int
	ui := plugins.NewUIBridge()
	ui.RegisterProviderStatus("quota", func(pid string) (string, bool) {
		calls++
		return "[1%]", true
	})
	subs := testSubsystems()
	subs.inputEditor = tui.NewEditor()
	subs.setPluginRT(&pluginRuntime{ui: ui})
	a := &App{subs: subs}
	baseTime := time.Unix(20_000, 0)
	a.orchChromeNow = func() time.Time { return baseTime }

	a.attachOrchView(newFakeOrchSource())
	a.applyOrchViewSourceEvent(orchestrator.Event{Type: orchestrator.EventRunStarted, Payload: map[string]any{"objective": "clock"}})
	a.applyOrchViewSourceEvent(orchestrator.Event{Type: orchestrator.EventAgentStarted, AgentID: "c-1", Role: "coder", Model: "m", Payload: map[string]any{"provider": "p"}})

	base := calls
	feedThinkingViaSource(a, 100)
	if delta := calls - base; delta != 0 {
		t.Errorf("footer quota calls during 100 thinking chunks within interval = %d, want 0", delta)
	}

	baseTime = baseTime.Add(liveStatsInterval - time.Millisecond)
	feedThinkingViaSource(a, 10)
	if delta := calls - base; delta != 0 {
		t.Errorf("footer rebuilt before throttle interval elapsed (delta=%d)", delta)
	}

	baseTime = baseTime.Add(2 * time.Millisecond) // now past liveStatsInterval
	feedThinkingViaSource(a, 1)
	if delta := calls - base; delta != 1 {
		t.Errorf("footer quota calls after throttle interval elapsed = %d, want 1 rebuild", delta)
	}

	feedThinkingViaSource(a, 50)
	if delta := calls - base; delta != 1 {
		t.Errorf("footer rebuilt repeatedly after single interval refresh (delta=%d, want 1)", delta)
	}
}

func feedThinkingViaSource(a *App, n int) {
	for i := 0; i < n; i++ {
		a.applyOrchViewSourceEvent(orchestrator.Event{Type: orchestrator.EventAgentThinking, AgentID: "c-1", Role: "coder", Payload: map[string]any{"text": "x"}})
	}
}

type owedFinishCase struct {
	name                   string
	full, flushed, pending string
	want                   string
}

func TestOrchSessionPersister_OwedFinishContentReconciliation(t *testing.T) {
	t.Run("reconcile_cases_no_duplication_no_loss", testOwedFinishContentCases)
}

func testOwedFinishContentCases(t *testing.T) {
	cases := []owedFinishCase{
		{name: "nothing_flushed_full_equals_pending", full: "Hello world", pending: "Hello world", want: "Hello world"},
		{name: "partial_flushed_remainder_completes_full", full: "Hello world", flushed: "Hello ", pending: "wor", want: "world"},
		{name: "all_flushed_prefix_of_full_emits_missing_tail", full: "First part. Second part.", flushed: "First part. ", want: "Second part."},
		{name: "empty_full_keeps_unflushed_pending_without_repeating_flushed", full: "", flushed: "Hello ", pending: "world", want: "world"},
		{name: "divergent_full_ending_with_already_flushed_text_does_not_repeat", full: "Summary: Hello world", flushed: "Hello world", pending: "", want: ""},
		{name: "divergent_full_ending_with_total_rendered_flushes_only_pending_once", full: "Prefix Summary: Hello world", flushed: "Hello ", pending: "world", want: "world"},
		{name: "divergent_pending_located_in_full_emits_from_pending_once", full: "Answer B revised", flushed: "Old lead. ", pending: "Answer B", want: "Answer B revised"},
	}
	for _, tc := range cases {
		if got := owedFinishContent(tc.full, tc.flushed, tc.pending); got != tc.want {
			t.Errorf("%s: owedFinishContent(%q, %q, %q) = %q, want %q", tc.name, tc.full, tc.flushed, tc.pending, got, tc.want)
		}
	}
}

func TestOrchSessionPersister_ThinkingTrimAndSegmentOrder(t *testing.T) {
	t.Run("trimmed_coherent_thinking_and_chronological_tool_order", testThinkingTrimAndSegmentOrder)
}

func testThinkingTrimAndSegmentOrder(t *testing.T) {
	w := newParkedSessionWriter(false)
	p := newOrchSessionPersister(w, orchPersisterConfig{flushInterval: time.Hour, maxSegment: 1024 * 1024})
	defer p.Stop()

	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: "a1", Role: "coder", Text: "\n\nplanning "})
	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: "a1", Role: "coder", Text: "the design"})
	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentToolCall, AgentID: "a1", Role: "coder", Tool: "bash", ToolInput: `{"command":"ls"}`, IsDelta: false})
	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: "a1", Role: "coder", Text: "Done."})
	p.record(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentFinished, AgentID: "a1", Role: "coder", Status: "ok", Text: "Done."})
	p.Stop()

	evs := w.snapshot()
	if len(evs) != 4 {
		t.Fatalf("persisted events = %d, want 4 (thinking block, tool call, content, finish); got %+v", len(evs), evs)
	}
	wantTexts := []string{
		"[coder] (thinking) planning the design",
		"[coder] tool bash {\"command\":\"ls\"}",
		"[coder] Done.",
		"[coder] — agent finished (ok) —",
	}
	for i, want := range wantTexts {
		if evs[i].Text != want {
			t.Errorf("event %d Text = %q, want %q", i, evs[i].Text, want)
		}
	}
}
