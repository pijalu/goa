// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// coalesceCollector collects emitted events synchronously via channel (never
// sleeps) and also supports deterministic slice capture in single-goroutine tests.
type coalesceCollector struct {
	mu  sync.Mutex
	out []Event
	ch  chan Event
}

func newCoalesceCollector(buf int) *coalesceCollector {
	c := &coalesceCollector{}
	if buf > 0 {
		c.ch = make(chan Event, buf)
	}
	return c
}

func (c *coalesceCollector) emit(ev Event) {
	c.mu.Lock()
	c.out = append(c.out, ev)
	c.mu.Unlock()
	if c.ch != nil {
		c.ch <- ev
	}
}

func (c *coalesceCollector) events() []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Event(nil), c.out...)
}

func thinkingEvt(agentID, text string) Event {
	return Event{Type: EventAgentThinking, AgentID: agentID, Role: "coder", Payload: map[string]any{"text": text}}
}

func messageEvt(agentID, text string) Event {
	return Event{Type: EventAgentMessage, AgentID: agentID, Role: "coder", Payload: map[string]any{"text": text}}
}

func testCoalescerTimeWindowFlushRealTicker(t *testing.T) {
	col := newCoalesceCollector(32)
	// 2 KiB size cap so small chunks never trigger size flush; 20ms window.
	c := newStreamCoalescer(20*time.Millisecond, 2048, col.emit)
	defer c.stop()

	parts := []string{"a", "b", "c", "d", "e"}
	want := strings.Join(parts, "")
	for _, p := range parts {
		c.add(thinkingEvt("h1", p))
	}

	got := make([]Event, 0, 8)
	deadline := time.After(2 * time.Second)
	for concatTextOfType(got, EventAgentThinking) != want {
		select {
		case ev := <-col.ch:
			got = append(got, ev)
		case <-deadline:
			t.Fatalf("time window flush did not deliver all text: got %q want %q", concatTextOfType(got, EventAgentThinking), want)
		}
	}
	if n := countType(got, EventAgentThinking); n == 0 || n >= len(parts) {
		t.Errorf("coalesced thinking event count = %d, want >0 and < %d", n, len(parts))
	}
	if n := countType(got, EventAgentThinking); n >= 5 {
		t.Errorf("uncoalesced emission detected: %d events for 5 chunks", n)
	}
}

func testCoalescerSizeThresholdFlushDeterministic(t *testing.T) {
	col := newCoalesceCollector(0)
	// 1 hour window disables time-flush interference; only size/non-chunk/stop flush.
	c := newStreamCoalescer(time.Hour, 64, col.emit)
	defer c.stop()

	chunk := "0123456789ab" // 12 bytes
	// First 5 chunks = 60B (< 64B cap) must stay buffered (0 emissions).
	for i := 0; i < 5; i++ {
		c.add(thinkingEvt("h1", chunk))
	}
	if n := len(col.events()); n != 0 {
		t.Fatalf("emitted %d events below 64B size threshold, want 0", n)
	}
	// 6th chunk crosses 64B (72B) -> size flush #1.
	c.add(thinkingEvt("h1", chunk))
	// Next 6 chunks cross 64B a second time -> size flush #2 (proves counter reset).
	for i := 0; i < 6; i++ {
		c.add(thinkingEvt("h1", chunk))
	}
	got := col.events()
	if len(got) != 2 {
		t.Fatalf("emitted events after two 64B threshold crossings = %d, want 2 size-flushed batches", len(got))
	}
	if gotText := concatTextOfType(got, EventAgentThinking); gotText != strings.Repeat(chunk, 12) {
		t.Errorf("size-flushed concatenation = %q, want %q", gotText, strings.Repeat(chunk, 12))
	}
	for i, ev := range got {
		if textPayload(ev) != strings.Repeat(chunk, 6) {
			t.Errorf("size-flushed batch %d text = %q, want single concatenated segment %q", i, textPayload(ev), strings.Repeat(chunk, 6))
		}
	}
}

func testCoalescerStrictPreNonChunkOrdering(t *testing.T) {
	var order []string
	c := newStreamCoalescer(time.Hour, 2048, func(ev Event) {
		order = append(order, "chunk:"+string(ev.Type)+":"+textPayload(ev))
	})
	defer c.stop()

	c.add(thinkingEvt("h1", "t1"))
	c.add(thinkingEvt("h1", "t2"))
	c.add(messageEvt("h1", "m1"))
	// Non-chunk tool call for h1 flushes h1 pending synchronously BEFORE tool event.
	toolEv := Event{Type: EventAgentToolCall, AgentID: "h1", Role: "coder", Payload: map[string]any{"tool": "bash"}}
	c.beforeEvent(toolEv, func(ev Event) {
		order = append(order, "emit:"+string(ev.Type))
	})

	// Now pending h1 should be empty; finish cleans handle stream state.
	c.add(thinkingEvt("h1", "pre-finish"))
	finEv := Event{Type: EventAgentFinished, AgentID: "h1", Role: "coder", Payload: map[string]any{"outcome": "ok"}}
	c.beforeEvent(finEv, func(ev Event) {
		order = append(order, "emit:"+string(ev.Type))
	})

	// Live-only non-chunk path flushes pending chunks via durable+live chunk emit
	// BEFORE invoking the live-only emitter for the non-chunk event.
	c.add(thinkingEvt("h2", "live-pre"))
	liveTool := Event{Type: EventAgentToolCall, AgentID: "h2", Role: "coder", Payload: map[string]any{"is_delta": true}}
	c.beforeLiveEvent(liveTool, func(ev Event) {
		order = append(order, "live:"+string(ev.Type))
	})

	// Run-level non-chunk with empty AgentID flushes ALL handles before itself.
	c.add(thinkingEvt("h3", "other-handle"))
	runFin := Event{Type: EventRunFinished, Role: "", Payload: map[string]any{"ok": true}}
	c.beforeEvent(runFin, func(ev Event) {
		order = append(order, "emit:"+string(ev.Type))
	})

	joined := strings.Join(order, "\n")
	assertCoalescerNonChunkOrder(t, joined)
	assertCoalescerHandleCleaned(t, c, "h1")
}

func assertCoalescerNonChunkOrder(t *testing.T, joined string) {
	t.Helper()
	idxs := []int{
		strings.Index(joined, "chunk:agent_thinking:"),
		strings.Index(joined, "emit:agent_tool_call"),
		strings.Index(joined, "emit:agent_finished"),
		strings.Index(joined, "live:agent_tool_call"),
		strings.Index(joined, "emit:run_finished"),
	}
	for i := 0; i+1 < len(idxs); i++ {
		if idxs[i] < 0 || idxs[i] >= idxs[i+1] {
			t.Fatalf("missing or out-of-order entries (indices %v) in order log:\n%s", idxs, joined)
		}
	}
	if !strings.Contains(joined, "chunk:agent_thinking:t1t2\nchunk:agent_message:m1\nemit:agent_tool_call") {
		t.Errorf("expected merged thinking 't1t2' and message 'm1' immediately before tool call:\n%s", joined)
	}
	if strings.Count(joined, "live-pre") != 1 || !strings.Contains(joined, "chunk:agent_thinking:live-pre\nlive:agent_tool_call") {
		t.Errorf("live-only non-chunk did not flush chunk via chunk emit first or duplicated text:\n%s", joined)
	}
}

func assertCoalescerHandleCleaned(t *testing.T, c *streamCoalescer, id string) {
	t.Helper()
	c.mu.Lock()
	_, lastOK := c.lastEmit[id]
	_, pendOK := c.pending[id]
	c.mu.Unlock()
	if lastOK || pendOK {
		t.Errorf("handle %s state not cleaned after agent_finished (lastEmit=%v pending=%v)", id, lastOK, pendOK)
	}
}

func testCoalescerConcurrentTicksNeverOvertakeFinish(t *testing.T) {
	col := newCoalesceCollector(0)
	// Short real window so ticker goroutine races with concurrent Record/beforeEvent.
	c := newStreamCoalescer(2*time.Millisecond, 256, col.emit)
	defer c.stop()

	const chunks = 400
	var expected strings.Builder
	doneFeeding := make(chan struct{})
	go func() {
		defer close(doneFeeding)
		for i := 0; i < chunks; i++ {
			s := fmt.Sprintf("%03d|", i)
			expected.WriteString(s)
			c.add(thinkingEvt("race-h", s))
		}
	}()
	<-doneFeeding

	// Emit non-chunk agent_finished AFTER all chunks were added: pre-nonchunk flush
	// must guarantee zero thinking events appear after it in emit order.
	finDone := make(chan struct{})
	go func() {
		c.beforeEvent(Event{Type: EventAgentFinished, AgentID: "race-h"}, func(ev Event) {
			col.emit(ev)
		})
		close(finDone)
	}()
	select {
	case <-finDone:
	case <-time.After(time.Second):
		t.Fatal("beforeEvent timed out")
	}
	c.stop()

	got := col.events()
	lastThink := -1
	finAt := -1
	var b strings.Builder
	for i, ev := range got {
		if ev.Type == EventAgentThinking {
			lastThink = i
			b.WriteString(textPayload(ev))
		}
		if ev.Type == EventAgentFinished {
			finAt = i
		}
	}
	if finAt == -1 || lastThink > finAt {
		t.Errorf("thinking emitted after agent_finished: lastThink=%d fin=%d", lastThink, finAt)
	}
	if b.String() != expected.String() {
		t.Errorf("concurrent coalesced text corrupted: got %d chars, want %d chars (equal=%v)", b.Len(), expected.Len(), b.String() == expected.String())
	}
}

func testCoalescerStopJoinsAndClearsState(t *testing.T) {
	col := newCoalesceCollector(0)
	c := newStreamCoalescer(time.Hour, 4096, col.emit)

	// Buffer chunks below size cap so stop's drain must flush them.
	c.add(thinkingEvt("h1", "first"))
	c.add(thinkingEvt("h1", "-tail1"))
	c.add(messageEvt("h1", "-tail2"))

	stopped := make(chan struct{})
	go func() {
		c.stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("coalescer stop did not return within timeout")
	}
	// Join background goroutine explicitly via done channel (never sleep).
	select {
	case <-c.done:
	case <-time.After(time.Second):
		t.Fatal("coalescer background goroutine did not exit after stop (c.done open)")
	}
	c.stop() // idempotent second stop must return promptly without deadlock
	c.mu.Lock()
	pendLen := len(c.pending)
	lastLen := len(c.lastEmit)
	c.mu.Unlock()
	if pendLen != 0 || lastLen != 0 {
		t.Errorf("coalescer maps not empty after stop: pending=%d lastEmit=%d, want 0/0", pendLen, lastLen)
	}
	gotText := concatTextOfType(col.events(), EventAgentThinking)
	if gotText != "first-tail1" {
		t.Errorf("stop drain lost thinking text: got %q, want %q", gotText, "first-tail1")
	}
	// Post-stop add still passes through without restarting goroutine or dropping text.
	c.add(thinkingEvt("h1", "post-stop"))
	if !strings.Contains(concatTextOfType(col.events(), EventAgentThinking), "post-stop") {
		t.Errorf("post-stop add dropped chunk: %q", concatTextOfType(col.events(), EventAgentThinking))
	}
}

func TestStreamCoalescer_Contracts(t *testing.T) {
	t.Run("time_window_flush_real_ticker", testCoalescerTimeWindowFlushRealTicker)
	t.Run("size_threshold_flush_exact_concat", testCoalescerSizeThresholdFlushDeterministic)
	t.Run("strict_pre_nonchunk_and_liveonly_ordering", testCoalescerStrictPreNonChunkOrdering)
	t.Run("concurrent_ticks_never_overtake_finish", testCoalescerConcurrentTicksNeverOvertakeFinish)
	t.Run("stop_joins_goroutine_and_clears_maps", testCoalescerStopJoinsAndClearsState)
}
