// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

const (
	defaultOrchPersistFlushInterval = 2 * time.Second
	defaultOrchPersistMaxSegment    = 32 * 1024 // 32 KiB per unflushed segment
	defaultOrchPersistSoftMaxQueue  = 1024      // soft bound on pending queued items
)

// orchSessionEventWriter is the minimal write seam for orchestration session
// persistence (satisfied by *core.SessionStore and test doubles).
type orchSessionEventWriter interface {
	WriteEvent(agentic.OutputEvent)
}

type orchPersisterConfig struct {
	flushInterval time.Duration // periodic partial flush of open segments
	maxSegment    int           // byte cap before flushing an open segment early
	softMaxQueue  int           // soft bound on queued items (drops non-critical thinking above it)
}

func (c orchPersisterConfig) withDefaults() orchPersisterConfig {
	if c.flushInterval <= 0 {
		c.flushInterval = defaultOrchPersistFlushInterval
	}
	if c.maxSegment <= 0 {
		c.maxSegment = defaultOrchPersistMaxSegment
	}
	if c.softMaxQueue <= 0 {
		c.softMaxQueue = defaultOrchPersistSoftMaxQueue
	}
	return c
}

type orchPersistItem struct {
	ev       agentic.OutputEvent
	critical bool
}

// orchPersistAgent holds per-(agent,kind) coalescing buffers for the current turn.
type orchPersistAgent struct {
	tag      string
	thinking strings.Builder
	pending  strings.Builder // unflushed assistant content deltas
	flushed  strings.Builder // content already emitted to the queue this turn
}

// orchSessionPersister coalesces sub-agent thinking/content fragments into
// complete segment blocks and writes completed OutputEvents from a single
// background worker goroutine. The caller (commandLoop) only appends to a
// mutex-protected FIFO slice under a short lock and signals a cap-1 wake channel
// non-blockingly — it NEVER calls store.WriteEvent or waits on disk.
//
// Guaranteed delivery: tool calls, tool results, lifecycle, steering, questions
// and assistant content/final text are marked critical and never dropped or
// blocked on enqueue. Only aggregated thinking blocks are non-critical and
// droppable on soft-bound queue overflow (counted via DroppedCount). Persisted
// thinking keeps the "(thinking) " body marker and System role lines keep
// "[tag] " prefixes so session replay/resume stays compatible while avoiding
// thousands of per-token system lines and keeping System role out of
// EventsToHistory (no main-agent context poisoning).
type orchSessionPersister struct {
	writer orchSessionEventWriter
	cfg    orchPersisterConfig

	mu      sync.Mutex
	agents  map[string]*orchPersistAgent
	queue   []orchPersistItem
	closed  bool
	dropped int
	wake    chan struct{} // cap 1
	stopCh  chan struct{}
	wg      sync.WaitGroup
	once    sync.Once
}

func newOrchSessionPersister(writer orchSessionEventWriter, cfg orchPersisterConfig) *orchSessionPersister {
	p := &orchSessionPersister{
		writer: writer,
		cfg:    cfg.withDefaults(),
		agents: make(map[string]*orchPersistAgent),
		wake:   make(chan struct{}, 1),
		stopCh: make(chan struct{}),
	}
	p.wg.Add(1)
	go p.run()
	return p
}

// record routes one orchestrator view event into segment buffers or the
// guaranteed queue. Thread-safe and non-blocking on disk.
func (p *orchSessionPersister) record(ne orchpanel.AgentViewEvent) {
	if p == nil {
		return
	}
	switch ne.Kind {
	case orchpanel.EvAgentThinking:
		p.recordThinking(ne)
	case orchpanel.EvAgentMessage:
		p.recordContent(ne)
	case orchpanel.EvAgentFinished:
		p.recordFinished(ne)
	default:
		p.recordOther(ne)
	}
}

func (p *orchSessionPersister) recordThinking(ne orchpanel.AgentViewEvent) {
	if ne.Text == "" {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	before := len(p.queue)
	st := p.agentForLocked(ne.AgentID, orchPersistTag(ne))
	st.thinking.WriteString(ne.Text)
	if st.thinking.Len() >= p.cfg.maxSegment {
		p.flushAgentThinkingLocked(st)
	}
	grew := len(p.queue) > before
	p.mu.Unlock()
	if grew {
		p.signalWake()
	}
}

func (p *orchSessionPersister) recordContent(ne orchpanel.AgentViewEvent) {
	if ne.Text == "" {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	before := len(p.queue)
	st := p.agentForLocked(ne.AgentID, orchPersistTag(ne))
	st.pending.WriteString(ne.Text)
	if st.pending.Len() >= p.cfg.maxSegment {
		p.flushAgentContentLocked(st)
	}
	grew := len(p.queue) > before
	p.mu.Unlock()
	if grew {
		p.signalWake()
	}
}

func (p *orchSessionPersister) recordFinished(ne orchpanel.AgentViewEvent) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	st := p.agentForLocked(ne.AgentID, orchPersistTag(ne))
	p.flushAgentThinkingLocked(st)
	owed := owedFinishContent(ne.Text, st.flushed.String(), st.pending.String())
	delete(p.agents, ne.AgentID)
	if owed != "" {
		p.enqueueLocked(orchPersistItem{ev: orchPersistOutput(orchPersistTag(ne), owed), critical: true})
	}
	p.enqueueBodyLocked(orchPersistTag(ne), orchLogText(ne), true)
	p.mu.Unlock()
	p.signalWake()
}

func (p *orchSessionPersister) recordOther(ne orchpanel.AgentViewEvent) {
	body := orchLogText(ne)
	if body == "" {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.flushBoundaryLocked(ne)
	p.enqueueBodyLocked(orchPersistTag(ne), body, true)
	p.mu.Unlock()
	p.signalWake()
}

// flushBoundaryLocked flushes open segments before a non-segment line so the
// persisted transcript preserves chronological order (text before tool/steer).
func (p *orchSessionPersister) flushBoundaryLocked(ne orchpanel.AgentViewEvent) {
	switch ne.Kind {
	case orchpanel.EvSourceStarted:
		p.flushAllLocked()
		p.agents = make(map[string]*orchPersistAgent)
	case orchpanel.EvSourceFinished:
		p.flushAllLocked()
	default:
		if st, ok := p.agents[ne.AgentID]; ok && ne.AgentID != "" {
			p.flushAgentThinkingLocked(st)
			p.flushAgentContentLocked(st)
		}
	}
}

// owedFinishContent computes the unwritten assistant tail for a finishing turn
// from the authoritative whole-turn text carried on agent_finished, mirroring
// reconcileAgentContent's rendered bookkeeping so already-written content is
// never repeated and unflushed pending text is never dropped.
func owedFinishContent(full, alreadyFlushed, pending string) string {
	if full == "" {
		return pending
	}
	rendered := alreadyFlushed + pending
	switch {
	case rendered == "":
		return full
	case strings.HasSuffix(full, rendered):
		return pending
	case strings.HasPrefix(full, rendered):
		return pending + full[len(rendered):]
	default:
		return divergentTailText(full, rendered, len(alreadyFlushed), pending)
	}
}

func (p *orchSessionPersister) agentForLocked(agentID, tag string) *orchPersistAgent {
	st, ok := p.agents[agentID]
	if !ok {
		st = &orchPersistAgent{tag: tag}
		p.agents[agentID] = st
	}
	return st
}

func orchPersistTag(ne orchpanel.AgentViewEvent) string {
	if ne.Role != "" {
		return ne.Role
	}
	return ne.AgentID
}

func orchPersistOutput(tag, body string) agentic.OutputEvent {
	return agentic.OutputEvent{
		Type: agentic.EventContent,
		Role: agentic.System,
		Text: fmt.Sprintf("[%s] %s", tag, body),
	}
}

func (p *orchSessionPersister) enqueueBodyLocked(tag, body string, critical bool) {
	if body == "" {
		return
	}
	p.enqueueLocked(orchPersistItem{ev: orchPersistOutput(tag, body), critical: critical})
}

func (p *orchSessionPersister) flushAgentThinkingLocked(st *orchPersistAgent) {
	// Trim leading whitespace prefix consistently on the aggregated segment
	// block (never per chunk and never trailing whitespace, which would eat
	// intra-sentence or cross-block token boundary spaces).
	txt := strings.TrimLeft(st.thinking.String(), " \t\r\n")
	st.thinking.Reset()
	if txt == "" {
		return
	}
	p.enqueueBodyLocked(st.tag, "(thinking) "+txt, false)
}

func (p *orchSessionPersister) flushAgentContentLocked(st *orchPersistAgent) {
	txt := st.pending.String()
	if txt == "" {
		return
	}
	st.pending.Reset()
	st.flushed.WriteString(txt)
	p.enqueueBodyLocked(st.tag, txt, true)
}

func (p *orchSessionPersister) flushAllLocked() {
	for _, st := range p.agents {
		p.flushAgentThinkingLocked(st)
		p.flushAgentContentLocked(st)
	}
}

// enqueueLocked appends to the FIFO queue. Above the soft bound only
// non-critical (thinking) items are dropped and counted; critical items never
// drop and never block the enqueueing goroutine.
func (p *orchSessionPersister) enqueueLocked(item orchPersistItem) {
	if !item.critical && len(p.queue) >= p.cfg.softMaxQueue {
		p.dropped++
		return
	}
	p.queue = append(p.queue, item)
}

// DroppedCount returns how many non-critical thinking blocks were dropped under
// queue overflow since construction.
func (p *orchSessionPersister) DroppedCount() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dropped
}

func (p *orchSessionPersister) isStopped() bool {
	if p == nil {
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

func (p *orchSessionPersister) signalWake() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *orchSessionPersister) run() {
	defer p.wg.Done()
	ticker := time.NewTicker(p.cfg.flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-p.stopCh:
			p.flushAndDrain()
			return
		case <-p.wake:
			p.drainQueue()
		case <-ticker.C:
			p.flushAndDrain()
		}
	}
}

func (p *orchSessionPersister) flushAndDrain() {
	p.mu.Lock()
	p.flushAllLocked()
	p.mu.Unlock()
	p.drainQueue()
}

func (p *orchSessionPersister) nextQueued() (agentic.OutputEvent, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queue) == 0 {
		p.queue = nil
		return agentic.OutputEvent{}, false
	}
	ev := p.queue[0].ev
	p.queue[0] = orchPersistItem{}
	p.queue = p.queue[1:]
	return ev, true
}

// drainQueue writes queued events from the worker goroutine only (never under p.mu).
func (p *orchSessionPersister) drainQueue() {
	for {
		ev, ok := p.nextQueued()
		if !ok {
			return
		}
		p.writer.WriteEvent(ev)
	}
}

// Stop flushes every open segment and all queued events to the writer, waits for
// worker exit, and is idempotent. Called by the forwarder shutdown path and by
// the SessionStore before-close hook (outside store locks, before writer close).
func (p *orchSessionPersister) Stop() {
	if p == nil {
		return
	}
	p.once.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.mu.Unlock()
		close(p.stopCh)
		p.wg.Wait()
	})
}

// getOrchSessionPersister returns the live persister for the current session
// writer (test override a.orchSessionWriter, else subs.sessionStore), lazily
// creating one and registering the before-close flush hook on *core.SessionStore.
func (a *App) getOrchSessionPersister() *orchSessionPersister {
	a.orchPersistMu.Lock()
	defer a.orchPersistMu.Unlock()

	var writer orchSessionEventWriter = a.orchSessionWriter
	if writer == nil && a.subs != nil && a.subs.sessionStore != nil {
		writer = a.subs.sessionStore
	}
	if writer == nil {
		return nil
	}
	if p := a.orchPersister; p != nil && !p.isStopped() && p.writer == writer {
		return p
	}
	if old := a.orchPersister; old != nil {
		old.Stop()
	}
	p := newOrchSessionPersister(writer, orchPersisterConfig{})
	if cs, ok := writer.(*core.SessionStore); ok {
		cs.SetBeforeCloseHook(p.Stop)
	}
	a.orchPersister = p
	return p
}

// stopOrchSessionPersister stops and detaches the persister after a clean flush.
func (a *App) stopOrchSessionPersister() {
	a.orchPersistMu.Lock()
	p := a.orchPersister
	a.orchPersister = nil
	a.orchPersistMu.Unlock()
	if p != nil {
		p.Stop()
	}
}
