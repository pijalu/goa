// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"strings"
	"sync"
	"testing"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
)

func TestSessionRestoreAsyncHintOnlyForNamedRestore(t *testing.T) {
	cmd := &SessionCommand{}
	for _, args := range [][]string{{"restore", "my-work"}, {"restore", "my-work", "x"}} {
		if got := core.AsyncHintOf(cmd, args); got == "" {
			t.Errorf("AsyncHintOf(%v) = %q, want non-empty label for named restore", args, got)
		}
	}
	for _, args := range [][]string{
		nil, {}, {"restore"}, {"restore", ""}, {"list"}, {"save", "foo"},
		{"new"}, {"delete", "foo"}, {"import", "x.zip"},
	} {
		if got := core.AsyncHintOf(cmd, args); got != "" {
			t.Errorf("AsyncHintOf(%v) = %q, want empty (must stay synchronous)", args, got)
		}
	}
}

// batchReplaySink satisfies core.EventSink (via fakeEventSink) plus the optional
// batch transcript replay interface via structural method matching.
type batchReplaySink struct {
	*fakeEventSink
	muBatch                     sync.Mutex
	acceptBatch                 bool
	calls                       int
	events                      []agentic.OutputEvent
	doneCalled                  bool
	clearBefore, clearAfter     bool
	replaysBefore, replaysAfter int
}

func (b *batchReplaySink) ReplaySessionTranscript(events []agentic.OutputEvent, onDone func()) bool {
	b.muBatch.Lock()
	b.calls++
	b.events = append([]agentic.OutputEvent(nil), events...)
	accept := b.acceptBatch
	b.clearBefore = b.ClearCalled()
	b.replaysBefore = len(b.Replayed())
	b.muBatch.Unlock()
	if !accept {
		return false
	}
	if onDone != nil {
		onDone()
	}
	b.muBatch.Lock()
	b.doneCalled = true
	b.clearAfter = b.ClearCalled()
	b.replaysAfter = len(b.Replayed())
	b.muBatch.Unlock()
	return true
}

func newBatchReplaySink(accept bool) *batchReplaySink {
	return &batchReplaySink{fakeEventSink: &fakeEventSink{}, acceptBatch: accept}
}

func containsFlashWith(es *fakeEventSink, sub string) bool {
	for _, f := range es.Flashes() {
		if strings.Contains(f, sub) {
			return true
		}
	}
	return false
}

func assertCleanBatchSink(t *testing.T, s *batchReplaySink, wantEvents int) {
	t.Helper()
	s.muBatch.Lock()
	defer s.muBatch.Unlock()
	if s.calls != 1 || len(s.events) != wantEvents {
		t.Errorf("batch calls = %d (events=%d), want 1 call with %d events", s.calls, len(s.events), wantEvents)
	}
	if !s.doneCalled {
		t.Error("batch onDone callback was not invoked")
	}
	if s.clearBefore || s.clearAfter || s.replaysBefore != 0 || s.replaysAfter != 0 {
		t.Errorf("legacy side effects ran on batch path: clear=%v/%v replays=%d/%d",
			s.clearBefore, s.clearAfter, s.replaysBefore, s.replaysAfter)
	}
}

func TestRestoreSessionUsesBatchReplayAndDoneCallback(t *testing.T) {
	sink := newBatchReplaySink(true)
	store := newSessionStore(nil)
	store.AddEvents("my-session", []agentic.OutputEvent{
		{Type: agentic.EventContent, Role: agentic.User, Text: "hello"},
		{Type: agentic.EventContent, Role: agentic.Assistant, Text: "world"},
		{Type: agentic.EventEnd},
	})

	if err := restoreSession(newWriter(), sink, store, nil, "my-session", 0); err != nil {
		t.Fatalf("restoreSession: %v", err)
	}
	assertCleanBatchSink(t, sink, 3)
	if !containsFlashWith(sink.fakeEventSink, "Loaded session: my-session (3 events)") {
		t.Errorf("onDone flash missing 'Loaded session: my-session (3 events)', flashes=%q", sink.Flashes())
	}
}

func TestRestoreSessionFallsBackWhenBatchDeclined(t *testing.T) {
	sink := newBatchReplaySink(false)
	store := newSessionStore(nil)
	store.AddEvents("my-session", []agentic.OutputEvent{
		{Type: agentic.EventContent, Role: agentic.User, Text: "hello"},
		{Type: agentic.EventContent, Role: agentic.Assistant, Text: "world"},
	})

	if err := restoreSession(newWriter(), sink, store, nil, "my-session", 0); err != nil {
		t.Fatalf("restoreSession: %v", err)
	}
	if !sink.ClearCalled() {
		t.Error("declined batch must fall back to legacy ClearChat")
	}
	if !waitReplay(sink.fakeEventSink, 2) {
		t.Errorf("declined batch legacy ReplayAgentEvent count = %d, want 2", len(sink.Replayed()))
	}
}

func TestForkAtTurnUsesBatchReplayAndDoneCallback(t *testing.T) {
	sink := newBatchReplaySink(true)
	store := newSessionStore(nil)
	events := forkFixtureEvents()

	if err := forkAtTurn(newWriter(), sink, store, nil, "src", events, 4, 1, 3, 0); err != nil {
		t.Fatalf("forkAtTurn: %v", err)
	}
	assertCleanBatchSink(t, sink, 4)
	if !containsFlashWith(sink.fakeEventSink, "Forked session: ") {
		t.Errorf("fork onDone flash missing 'Forked session: ...', flashes=%q", sink.Flashes())
	}
}
