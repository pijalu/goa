// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"sort"
	"sync"
	"time"
)

const (
	// defaultCoalesceWindow is the maximum time a streamed chunk waits for more
	// chunks before being flushed by the coalescer ticker. 20ms keeps delivery
	// latency near frame rate (~50Hz ceiling) while merging multi-chunk bursts,
	// and stays well below typical inactivity timeouts (e.g. 50ms+).
	defaultCoalesceWindow = 20 * time.Millisecond
	// defaultCoalesceMaxBytes bounds buffered text per handle before an
	// immediate size-threshold flush (2 KiB).
	defaultCoalesceMaxBytes = 2048
)

// coalesceSegment holds a run of adjacent chunks of one EventType for one handle.
type coalesceSegment struct {
	typ  EventType
	role string
	b    []byte
}

// coalesceHandle holds the FIFO segment queue and byte count for one handle.
type coalesceHandle struct {
	segs  []coalesceSegment
	bytes int
}

// streamCoalescer batches EventAgentThinking and EventAgentMessage chunks per
// handle over a short time window or size threshold, emitting one combined
// event per adjacent same-type segment with exact text concatenation.
//
// Ordering invariants:
//   - Lock order is always emitMu -> mu (mu is never held while calling emit).
//   - emitMu serializes drain + emit sequences so ticker flushes, size flushes,
//     pre-nonchunk flushes, and stop drains can never reorder emitted text.
//   - Every non-chunk event flushes pending chunks for its handle (or ALL handles
//     when AgentID is empty) before the non-chunk event is emitted, so coalesced
//     text never appears after a tool call, tool result, stats, or agent_finished.
//   - One background goroutine and one ticker; stop() flushes remaining chunks,
//     clears per-handle maps, joins the goroutine via done, and is idempotent.
type streamCoalescer struct {
	emit     func(Event)
	window   time.Duration
	maxBytes int

	emitMu sync.Mutex

	mu       sync.Mutex
	pending  map[string]*coalesceHandle
	lastEmit map[string]time.Time
	closed   map[string]bool // handles after agent_finished: late chunks pass through
	stopped  bool

	stopCh   chan struct{}
	done     chan struct{}
	stopOnce sync.Once
}

// newStreamCoalescer constructs a coalescer and starts its single flush ticker
// goroutine. Call stop to drain and join it.
func newStreamCoalescer(window time.Duration, maxBytes int, emit func(Event)) *streamCoalescer {
	if window <= 0 {
		window = defaultCoalesceWindow
	}
	if maxBytes <= 0 {
		maxBytes = defaultCoalesceMaxBytes
	}
	c := &streamCoalescer{
		emit:     emit,
		window:   window,
		maxBytes: maxBytes,
		pending:  make(map[string]*coalesceHandle),
		lastEmit: make(map[string]time.Time),
		closed:   make(map[string]bool),
		stopCh:   make(chan struct{}),
		done:     make(chan struct{}),
	}
	go c.loop()
	return c
}

func (c *streamCoalescer) loop() {
	defer close(c.done)
	ticker := time.NewTicker(c.window)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			c.flushAll(false)
		case <-c.stopCh:
			c.flushAll(true)
			return
		}
	}
}

// stop flushes all pending chunks, clears per-handle state, stops the ticker
// goroutine, and waits until it has exited. Idempotent and safe concurrently.
func (c *streamCoalescer) stop() {
	if c == nil {
		return
	}
	c.stopOnce.Do(func() {
		c.mu.Lock()
		c.stopped = true
		c.mu.Unlock()
		close(c.stopCh)
	})
	<-c.done
}

// add records one thinking/message chunk. Chunks for handles that already
// finished (or after stop) are emitted immediately rather than buffered, so
// late stragglers are never delayed or dropped.
func (c *streamCoalescer) add(evt Event) {
	if c == nil {
		return
	}
	c.emitMu.Lock()
	defer c.emitMu.Unlock()

	c.mu.Lock()
	if c.stopped || c.closed[evt.AgentID] {
		c.mu.Unlock()
		c.emitOne(evt)
		return
	}
	batch := c.bufferLocked(evt)
	c.mu.Unlock()

	c.emitBatch(batch)
}

// bufferLocked appends evt to its handle's FIFO (merging only adjacent segments
// of identical type and role) and extracts the handle's queue when the size
// threshold is reached. Caller must hold c.mu (and c.emitMu when emitting batch).
func (c *streamCoalescer) bufferLocked(evt Event) []Event {
	p := c.pending[evt.AgentID]
	if p == nil {
		p = &coalesceHandle{}
		c.pending[evt.AgentID] = p
	}
	text := chunkText(evt)
	n := len(p.segs)
	if n > 0 && p.segs[n-1].typ == evt.Type && p.segs[n-1].role == evt.Role {
		p.segs[n-1].b = append(p.segs[n-1].b, text...)
	} else {
		seg := coalesceSegment{typ: evt.Type, role: evt.Role}
		seg.b = append(seg.b, text...)
		p.segs = append(p.segs, seg)
	}
	p.bytes += len(text)
	if p.bytes < c.maxBytes {
		return nil
	}
	out := handleEvents(p, evt.AgentID)
	delete(c.pending, evt.AgentID)
	c.lastEmit[evt.AgentID] = time.Now()
	return out
}

func chunkText(evt Event) string {
	s, _ := evt.Payload["text"].(string)
	return s
}

func handleEvents(p *coalesceHandle, agentID string) []Event {
	var out []Event
	for _, seg := range p.segs {
		if len(seg.b) == 0 {
			continue
		}
		out = append(out, Event{
			Type:    seg.typ,
			AgentID: agentID,
			Role:    seg.role,
			Payload: map[string]any{"text": string(seg.b)},
		})
	}
	return out
}

func (c *streamCoalescer) emitOne(ev Event) {
	if c.emit != nil {
		c.emit(ev)
	}
}

// emitBatch emits extracted events outside c.mu while caller holds c.emitMu.
func (c *streamCoalescer) emitBatch(events []Event) {
	for _, ev := range events {
		c.emitOne(ev)
	}
}

// flushAll drains all buffered handles (sorted by handle ID for determinism)
// and, when final is true, clears all per-handle state maps.
func (c *streamCoalescer) flushAll(final bool) {
	c.emitMu.Lock()
	defer c.emitMu.Unlock()

	c.mu.Lock()
	events := c.takePendingLocked(c.pendingIDsLocked(""))
	if final {
		clear(c.pending)
		clear(c.lastEmit)
		clear(c.closed)
	}
	c.mu.Unlock()

	c.emitBatch(events)
}

// beforeEvent flushes pending chunks for evt's handle (or all handles when
// AgentID is empty) before invoking emitFn(evt), strictly in that order.
func (c *streamCoalescer) beforeEvent(evt Event, emitFn func(Event)) {
	c.beforeNonChunk(evt, emitFn)
}

// beforeLiveEvent is beforeEvent for live-only non-chunk events: pending chunks
// are still flushed through c.emit (durable + live) so their text is preserved
// exactly once and precedes the live-only event emitted via emitFn.
func (c *streamCoalescer) beforeLiveEvent(evt Event, emitFn func(Event)) {
	c.beforeNonChunk(evt, emitFn)
}

func (c *streamCoalescer) beforeNonChunk(evt Event, emitFn func(Event)) {
	if c == nil {
		emitFn(evt)
		return
	}
	c.emitMu.Lock()
	defer c.emitMu.Unlock()

	c.flushForEvent(evt)
	emitFn(evt)
}

func (c *streamCoalescer) flushForEvent(evt Event) {
	c.mu.Lock()
	events := c.takePendingLocked(c.pendingIDsLocked(evt.AgentID))
	c.noteLifecycleLocked(evt)
	c.mu.Unlock()

	c.emitBatch(events)
}

// pendingIDsLocked returns the handle IDs affected by a non-chunk event.
func (c *streamCoalescer) pendingIDsLocked(agentID string) []string {
	if agentID != "" {
		return []string{agentID}
	}
	ids := make([]string, 0, len(c.pending))
	for id := range c.pending {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (c *streamCoalescer) takePendingLocked(ids []string) []Event {
	var out []Event
	now := time.Now()
	for _, id := range ids {
		p, ok := c.pending[id]
		if !ok {
			continue
		}
		out = append(out, handleEvents(p, id)...)
		delete(c.pending, id)
		c.lastEmit[id] = now
	}
	return out
}

func (c *streamCoalescer) noteLifecycleLocked(evt Event) {
	switch evt.Type {
	case EventAgentFinished:
		if evt.AgentID != "" {
			delete(c.lastEmit, evt.AgentID)
			c.closed[evt.AgentID] = true
			return
		}
		clear(c.lastEmit)
	case EventAgentStarted:
		if evt.AgentID != "" {
			delete(c.closed, evt.AgentID)
			delete(c.lastEmit, evt.AgentID)
		}
	}
}
