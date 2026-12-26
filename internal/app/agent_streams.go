// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/tooltracker"
	"github.com/pijalu/goa/tui"
)

// agentStreamState tracks one agent's in-place streaming blocks in the chat
// viewport. Each agent gets its own state so multiple agents can stream
// concurrently without overwriting each other.
type agentStreamState struct {
	label       string
	thinking    strings.Builder
	content     strings.Builder
	kind        tui.ConsoleItemType
	thinkView   tui.Component
	contentView tui.Component
	// rendered accumulates every content segment already shown for this agent
	// turn (a tool call ends a segment); segStart is len(rendered) when the
	// current segment began. agent_finished carries the WHOLE turn text, so
	// reconciliation compares against rendered to add only what was never
	// streamed — never a second copy of what the user already sees.
	rendered strings.Builder
	segStart int
	// tracker owns this agent's tool widgets (one per logical call, with
	// late-id adoption). Replaces the per-state tools map + activeTool fallback
	// that could orphan streaming widgets.
	tracker *tooltracker.Tracker
}

// endSegment closes the current thinking/content segment so the next chunk
// starts a fresh block. It resets the in-memory buffers and clears the view
// references so the next chunk creates a new component.
func (s *agentStreamState) endSegment() {
	s.kind = 0
	s.thinking.Reset()
	s.content.Reset()
	s.thinkView = nil
	s.contentView = nil
	s.segStart = s.rendered.Len()
}

// tailStreamTracker records the single stream segment currently open at the
// bottom of the shared ChatViewport. owner/kind identify the logical stream and
// segment kind; view identifies the exact block component (unlike *MessageEntry
// pointers, view identity survives slice reallocation on Append).
type tailStreamTracker struct {
	owner string
	kind  tui.ConsoleItemType
	view  tui.Component
}

func (t *tailStreamTracker) clear() {
	t.owner = ""
	t.kind = 0
	t.view = nil
}

// agentStreamRegistry owns per-agent streaming state. It is only non-nil during
// orchestration; the main-agent path ignores it.
type agentStreamRegistry struct {
	mu          sync.Mutex
	streams     map[string]*agentStreamState // key = agentID
	finished    map[string]bool              // agentIDs whose agent_finished was applied
	runFinished bool                         // source run finished (run_finished / src.Done)
	tail        tailStreamTracker            // segment currently at transcript tail

	// Active-set status tracking: membership + per-agent activity suffix
	// ("thinking...", "answering...", "tool calling: <name>"). Status text is
	// derived deterministically from the set so interleaved token chunks from
	// different agents never alternate labels on statusMsg.Show.
	statusActive map[string]string
	statusOrder  []string
	statusText   string
}

// newAgentStreamRegistry returns an empty registry.
func newAgentStreamRegistry() *agentStreamRegistry {
	return &agentStreamRegistry{
		streams:      map[string]*agentStreamState{},
		finished:     map[string]bool{},
		statusActive: map[string]string{},
	}
}

// begin starts or reuses a stream for agentID on an explicit agent_started
// event. The label is disambiguated only when another stream of the same role is
// currently active; when the previous agent of that role has finished, the base
// role label is reused so the UI does not create "coder·2", "coder·3" for
// sequential delegations to the same role. Persistent agents (e.g. the hub
// orchestrator) emit agent_started per turn on the same agentID, so a new
// agent_started clears that handle's previous-turn finished marker and opens a
// fresh turn stream. Stray deltas after end never call begin (and get/noteStatus
// still see no stream until the next agent_started), and runFinished blocks all
// starts once the whole run has finished.
func (r *agentStreamRegistry) begin(role, agentID string) *agentStreamState {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runFinished {
		return nil
	}
	if s, ok := r.streams[agentID]; ok {
		return s
	}
	delete(r.finished, agentID)
	label := r.nextLabel(role)
	s := &agentStreamState{label: label}
	r.streams[agentID] = s
	return s
}

// nextLabel returns the smallest available label for role. It prefers the base
// role name and only adds a ·N suffix when necessary for concurrent agents.
func (r *agentStreamRegistry) nextLabel(role string) string {
	used := map[int]struct{}{}
	for _, s := range r.streams {
		if s.label == role {
			used[1] = struct{}{}
			continue
		}
		if !strings.HasPrefix(s.label, role+"·") {
			continue
		}
		suffix := strings.TrimPrefix(s.label, role+"·")
		if n, err := strconv.Atoi(suffix); err == nil && n > 0 {
			used[n] = struct{}{}
		}
	}
	if _, ok := used[1]; !ok {
		return role
	}
	n := 2
	for {
		if _, ok := used[n]; !ok {
			return fmt.Sprintf("%s·%d", role, n)
		}
		n++
	}
}

// get returns the stream for agentID, or nil if unknown.
func (r *agentStreamRegistry) get(agentID string) *agentStreamState {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.streams[agentID]
}

// clearTailForLocked clears r.tail when it references one of s's blocks.
// Caller must hold r.mu.
func (r *agentStreamRegistry) clearTailForLocked(s *agentStreamState) {
	if s == nil || r.tail.view == nil {
		return
	}
	if r.tail.view == s.thinkView || r.tail.view == s.contentView {
		r.tail.clear()
	}
}

// endSegment closes s's open segment and clears the tail tracker if it pointed
// at s's blocks. Prefer this over s.endSegment() so the tail tracker never
// references a closed segment.
func (r *agentStreamRegistry) endSegment(s *agentStreamState) {
	if r == nil || s == nil {
		return
	}
	r.mu.Lock()
	r.clearTailForLocked(s)
	s.endSegment()
	r.mu.Unlock()
}

// endOpenTailSegments closes whichever stream segment is currently open at the
// tail before a non-segment transcript row is appended below it.
func (r *agentStreamRegistry) endOpenTailSegments() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.tail.view != nil {
		if s := r.streams[r.tail.owner]; s != nil {
			s.endSegment()
		}
		r.tail.clear()
	}
	r.mu.Unlock()
}

// canContinueTail reports whether (agentID, kind, view) is still the open tail
// segment: same owner, same segment kind, same tracked view, and nothing
// appended below that view in the shared chat viewport.
func (r *agentStreamRegistry) canContinueTail(chat *tui.ChatViewport, owner string, kind tui.ConsoleItemType, view tui.Component) bool {
	if r == nil || chat == nil || view == nil {
		return false
	}
	r.mu.Lock()
	match := r.tail.view == view && r.tail.owner == owner && r.tail.kind == kind
	r.mu.Unlock()
	return match && chat.IsLastView(view)
}

// setTail records the segment just opened (or continued) at the chat tail.
func (r *agentStreamRegistry) setTail(owner string, kind tui.ConsoleItemType, view tui.Component) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.tail.owner = owner
	r.tail.kind = kind
	r.tail.view = view
	r.mu.Unlock()
}

// end closes any open segment for agentID and removes the stream so the label
// can be reused for a later agent of the same role. Records the handle as
// finished so late deltas for this agent turn never re-open a stream or status.
func (r *agentStreamRegistry) end(agentID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.finished[agentID] = true
	s, ok := r.streams[agentID]
	if ok {
		r.clearTailForLocked(s)
		s.endSegment()
		delete(r.streams, agentID)
	}
	r.mu.Unlock()
	if ok && s.tracker != nil {
		// A finished/cancelled agent turn never receives further tool results:
		// mark still-running tool widgets interrupted (✗) so no ⣾ spinner hangs.
		s.tracker.FailAll()
	}
}

// markRunFinished records that the source run finished (run_finished / src.Done).
func (r *agentStreamRegistry) markRunFinished() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.runFinished = true
	r.tail.clear()
	r.statusActive = make(map[string]string)
	r.statusOrder = nil
	r.statusText = ""
	var trackers []*tooltracker.Tracker
	for id, s := range r.streams {
		if s.tracker != nil {
			trackers = append(trackers, s.tracker)
		}
		s.endSegment()
		delete(r.streams, id)
	}
	r.mu.Unlock()
	for _, tr := range trackers {
		tr.FailAll()
	}
}

// isRunFinished reports whether the source run has finished.
func (r *agentStreamRegistry) isRunFinished() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runFinished
}

// activeCount returns how many unfinished agent streams remain open.
func (r *agentStreamRegistry) activeCount() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.streams)
}

// reconcileAgentContent snaps an agent's displayed content to the authoritative
// full turn text. It is called on EvAgentFinished so that any content deltas
// dropped by the live fanout (a lossy best-effort path) are repaired from the
// durable source of truth — the handle's accumulated message, carried on the
// finished event. The final text is the WHOLE turn — every content segment,
// before and after tool calls — while the viewport already holds the streamed
// segments, so reconciliation must never add a second copy of what the user
// already sees. Rules:
//   - nothing was streamed (provider without content deltas): show the text;
//   - the streamed segments are an exact prefix of the final text: show only
//     the unstreamed tail;
//   - the final text already ends with what was shown: nothing to do;
//   - the final text diverged from the stream: update in place ONLY when the
//     segment is still the viewport's last entry; otherwise append a tail
//     continuation block so buried rows never shift.
//
// Thinking is intentionally not reconciled (it is transient and may be lossy
// by design).
func (a *App) reconcileAgentContent(agentID, text string) {
	if a.subs.agentStreams == nil || a.subs.chat == nil || text == "" {
		return
	}
	state := a.subs.agentStreams.get(agentID)
	if state == nil {
		return
	}
	rendered := state.rendered.String()
	switch {
	case rendered == "":
		a.openContentSegment(agentID, state, text)
	case strings.HasSuffix(text, rendered):
		// Every streamed segment is already on screen, verbatim.
	case strings.HasPrefix(text, rendered):
		a.openContentSegment(agentID, state, text[len(rendered):])
	default:
		a.reconcileDivergentAgentContent(state, text)
	}
}

// reconcileDivergentAgentContent handles the divergent reconcile branch without
// ever mutating a buried entry (never label-scans, never touches non-last rows).
// Both branches seal rendered = text and close the segment so repeated
// reconciliation with the same authoritative text is a no-op.
func (a *App) reconcileDivergentAgentContent(state *agentStreamState, text string) {
	reg := a.subs.agentStreams
	rendered := state.rendered.String()
	final := divergentTailText(text, rendered, state.segStart, state.content.String())
	if final != "" && state.contentView != nil && a.updateLastAgentContent(state, final) {
		state.rendered.Reset()
		state.rendered.WriteString(text)
		reg.endSegment(state)
		return
	}
	reg.endSegment(state)
	if final != "" {
		a.subs.chat.AddAgentContent(state.label, final)
	}
	state.rendered.Reset()
	state.rendered.WriteString(text)
	reg.endSegment(state)
}

// divergentTailText returns the reconciled text for the current segment (plus
// any later unstreamed suffix), preferring earlier unchanged segments so already
// displayed segments are never repeated.
func divergentTailText(text, rendered string, segStart int, seg string) string {
	if seg != "" {
		if i := strings.LastIndex(text, seg); i >= 0 {
			return text[i:]
		}
	}
	if segStart >= 0 && segStart <= len(rendered) && segStart <= len(text) &&
		strings.HasPrefix(text, rendered[:segStart]) {
		return text[segStart:]
	}
	return text
}

func (a *App) beginAgentStream(role, agentID string) {
	if a.subs.agentStreams == nil {
		return
	}
	a.subs.agentStreams.begin(role, agentID)
}

func (a *App) endAgentStream(agentID string) {
	reg := a.subs.agentStreams
	if reg == nil {
		return
	}
	reg.end(agentID)
	text, changed, empty := reg.endStatusAgent(agentID)
	if a.subs.statusMsg == nil {
		return
	}
	if empty {
		a.subs.statusMsg.Clear()
		return
	}
	if changed && text != "" {
		a.showAgentStreamStatus(text)
	}
}

// thinkingStreamEnabled reports whether agent thinking deltas may update the
// chat viewport for this run.
func (a *App) thinkingStreamEnabled() bool {
	return a.subs.agentStreams != nil && a.subs.chat != nil &&
		!a.subs.agentStreams.isRunFinished() &&
		(a.subs.cfg == nil || a.subs.cfg.TUI.Transparency.ShowThinking)
}

// appendSegmentText appends a delta to b, or replaces b's text for non-delta
// segment snapshots.
func appendSegmentText(b *strings.Builder, text string, isDelta bool) {
	if !isDelta {
		b.Reset()
	}
	b.WriteString(text)
}

// updateLastAgentThinking updates state.thinkView in place only when it is still
// the viewport's last entry (checked by View identity, never by label).
func (a *App) updateLastAgentThinking(state *agentStreamState, text string) bool {
	last := a.subs.chat.LastEntry()
	if last == nil || last.View != state.thinkView {
		return false
	}
	return a.subs.chat.UpdateLastAgentThinking(last, state.label, text)
}

// updateLastAgentContent updates state.contentView in place only when it is
// still the viewport's last entry (checked by View identity, never by label).
func (a *App) updateLastAgentContent(state *agentStreamState, text string) bool {
	last := a.subs.chat.LastEntry()
	if last == nil || last.View != state.contentView {
		return false
	}
	return a.subs.chat.UpdateLastAgentContent(last, state.label, text)
}

// openThinkingSegment closes any previous open segment and appends a fresh
// thinking block strictly at the chat tail with body.
func (a *App) openThinkingSegment(agentID string, state *agentStreamState, body string) {
	reg := a.subs.agentStreams
	reg.endSegment(state)
	state.thinking.WriteString(body)
	expanded := a.subs.cfg == nil || !a.subs.cfg.TUI.Transparency.ThinkingCollapsed
	state.thinkView = a.subs.chat.AddAgentThinkingBlock(state.label, body, expanded)
	state.kind = tui.ConsoleThinkingBlock
	reg.setTail(agentID, tui.ConsoleThinkingBlock, state.thinkView)
}

func (a *App) handleAgentThinking(agentID, text string, isDelta bool) {
	if !a.thinkingStreamEnabled() {
		return
	}
	reg := a.subs.agentStreams
	state := reg.get(agentID)
	if state == nil {
		return
	}
	body := text
	if state.kind == tui.ConsoleThinkingBlock &&
		reg.canContinueTail(a.subs.chat, agentID, tui.ConsoleThinkingBlock, state.thinkView) {
		appendSegmentText(&state.thinking, text, isDelta)
		body = state.thinking.String()
		if a.updateLastAgentThinking(state, body) {
			a.showStreamActivity(agentID, "thinking...")
			return
		}
	}
	a.openThinkingSegment(agentID, state, body)
	a.showStreamActivity(agentID, "thinking...")
}

// continueContentSegment accumulates a delta (or replaces current segment text
// for non-delta) in both the segment builder and whole-turn rendered buffer.
func continueContentSegment(state *agentStreamState, text string, isDelta bool) string {
	if isDelta {
		state.content.WriteString(text)
		state.rendered.WriteString(text)
		return state.content.String()
	}
	// Non-delta = complete text of the CURRENT segment: earlier segments before
	// segStart in rendered remain untouched.
	prefix := ""
	if state.segStart > 0 && state.segStart <= state.rendered.Len() {
		prefix = state.rendered.String()[:state.segStart]
	}
	state.content.Reset()
	state.content.WriteString(text)
	state.rendered.Reset()
	state.rendered.WriteString(prefix)
	state.rendered.WriteString(text)
	return state.content.String()
}

// openContentSegment closes any previous segment and appends a fresh content
// block strictly at the chat tail, maintaining rendered/segStart invariants.
func (a *App) openContentSegment(agentID string, state *agentStreamState, body string) {
	reg := a.subs.agentStreams
	reg.endSegment(state)
	state.content.WriteString(body)
	state.rendered.WriteString(body)
	state.contentView = a.subs.chat.AddAgentContent(state.label, body)
	state.kind = tui.ConsoleAgentMessage
	reg.setTail(agentID, tui.ConsoleAgentMessage, state.contentView)
}

func (a *App) handleAgentContent(agentID, text string, isDelta bool) {
	if a.subs.agentStreams == nil || a.subs.chat == nil || a.subs.agentStreams.isRunFinished() {
		return
	}
	reg := a.subs.agentStreams
	state := reg.get(agentID)
	if state == nil {
		return
	}
	body := text
	if state.kind == tui.ConsoleAgentMessage &&
		reg.canContinueTail(a.subs.chat, agentID, tui.ConsoleAgentMessage, state.contentView) {
		body = continueContentSegment(state, text, isDelta)
		if a.updateLastAgentContent(state, body) {
			a.showStreamActivity(agentID, "answering...")
			return
		}
	}
	a.openContentSegment(agentID, state, body)
	a.showStreamActivity(agentID, "answering...")
}

func (a *App) handleAgentToolCall(agentID, name, input, callID string, isDelta bool) {
	if a.subs.agentStreams == nil || a.subs.chat == nil || a.subs.agentStreams.isRunFinished() {
		return
	}
	reg := a.subs.agentStreams
	state := reg.get(agentID)
	if state == nil {
		return
	}
	// Tool widget add/append is a non-segment transcript append: close open tail
	// segments first so subsequent stream chunks start fresh below it.
	reg.endOpenTailSegments()
	reg.endSegment(state)

	a.agentTracker(state).OnCall(&agentic.OutputEvent{
		Type:       agentic.EventToolCall,
		ToolName:   name,
		ToolInput:  input,
		ToolCallID: callID,
		IsDelta:    isDelta,
	})
	a.showToolStatus(agentID, name)
}

// agentTracker returns the per-agent tool-call tracker, lazily binding it to
// the chat viewport with the agent's label so every widget it creates is
// attributed to this agent.
func (a *App) agentTracker(state *agentStreamState) *tooltracker.Tracker {
	if state.tracker == nil {
		chat := a.subs.chat
		label := state.label
		state.tracker = tooltracker.New(func(name, input string) *tui.ToolExecutionComponent {
			if chat == nil {
				return nil
			}
			return chat.AddAgentToolExecution(label, name, input)
		})
	}
	return state.tracker
}

// showToolStatus updates the status bar to identify the tool being called.
func (a *App) showToolStatus(agentID, name string) {
	// Include the tool name so the spinner identifies which tool the agent
	// is invoking (e.g. "coder tool calling: bash"), not just the generic
	// "tool calling". Keeps the "tool calling" substring so existing
	// footer/status assertions still match.
	a.showStreamActivity(agentID, "tool calling: "+name)
}

// noteStatus records agentID's activity in the active status set and returns
// the chosen status text plus whether it changed since the last chosen text.
// Never adds activity for finished agents or after run finish (M1.3 guard).
func (r *agentStreamRegistry) noteStatus(agentID, suffix string) (string, bool) {
	if r == nil {
		return "", false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runFinished || r.finished[agentID] || r.streams[agentID] == nil {
		return "", false
	}
	if r.statusActive == nil {
		r.statusActive = map[string]string{}
	}
	if _, exists := r.statusActive[agentID]; !exists {
		r.statusOrder = append(r.statusOrder, agentID)
	}
	r.statusActive[agentID] = suffix
	text := r.chosenStatusLocked()
	changed := text != r.statusText
	r.statusText = text
	return text, changed
}

func (r *agentStreamRegistry) chosenStatusLocked() string {
	if label, suffix, ok := r.pickStatusLocked(true); ok {
		return label + " " + suffix
	}
	if label, suffix, ok := r.pickStatusLocked(false); ok {
		return label + " " + suffix
	}
	return ""
}

// pickStatusLocked returns the earliest-joined still-active agent (optionally
// restricted to tool-calling agents) so interleaved chunks from non-selected
// agents never change the chosen status string.
func (r *agentStreamRegistry) pickStatusLocked(toolOnly bool) (string, string, bool) {
	for _, id := range r.statusOrder {
		suffix, ok := r.statusActive[id]
		if !ok {
			continue
		}
		if toolOnly && !strings.HasPrefix(suffix, "tool calling:") {
			continue
		}
		if s := r.streams[id]; s != nil {
			return s.label, suffix, true
		}
	}
	return "", "", false
}

// endStatusAgent removes agentID from the active status set and returns the
// next chosen status text (changed flag, empty=true when no active agent left).
func (r *agentStreamRegistry) endStatusAgent(agentID string) (string, bool, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.statusActive[agentID]; !exists {
		return "", false, len(r.statusActive) == 0
	}
	delete(r.statusActive, agentID)
	pruned := r.statusOrder[:0]
	for _, id := range r.statusOrder {
		if id != agentID {
			pruned = append(pruned, id)
		}
	}
	r.statusOrder = pruned
	next := r.chosenStatusLocked()
	changed := next != r.statusText
	r.statusText = next
	return next, changed, next == ""
}

// showStreamActivity updates statusMsg only when the active-set chosen status
// text changes (or spinner was cleared externally), never per token chunk.
func (a *App) showStreamActivity(agentID, suffix string) {
	reg := a.subs.agentStreams
	if reg == nil || a.subs.statusMsg == nil {
		return
	}
	visible := a.subs.statusMsg.IsVisible()
	text, changed := reg.noteStatus(agentID, suffix)
	if text != "" && (changed || !visible) {
		a.showAgentStreamStatus(text)
	}
}

// showAgentStreamStatus updates the shared status spinner for an orchestrator
// stream unless the source run already finished. Late chunks arriving after
// run_finished must never resurrect a cleared spinner.
func (a *App) showAgentStreamStatus(text string) {
	if a.subs.statusMsg == nil {
		return
	}
	if a.subs.agentStreams != nil && a.subs.agentStreams.isRunFinished() {
		return
	}
	a.subs.statusMsg.Show(text)
}

// clearSpinnerIfNoActiveStreams hides the status spinner once an agent finishes
// and no other unfinished agent streams remain (run still active).
func (a *App) clearSpinnerIfNoActiveStreams() {
	if a.subs.statusMsg == nil || a.subs.agentStreams == nil {
		return
	}
	if a.subs.agentStreams.isRunFinished() || a.subs.agentStreams.activeCount() > 0 {
		return
	}
	a.subs.statusMsg.Clear()
}

func (a *App) handleAgentToolResult(agentID, callID, text string, ok bool) {
	if a.subs.agentStreams == nil || a.subs.chat == nil {
		return
	}
	state := a.subs.agentStreams.get(agentID)
	if state == nil {
		return
	}
	// Close open tail segments so the next thinking/content chunk starts a
	// fresh block rather than appending to a pre-tool block.
	a.subs.agentStreams.endOpenTailSegments()
	a.subs.agentStreams.endSegment(state)

	if state.tracker != nil {
		tc := state.tracker.OnResultOK(&agentic.OutputEvent{
			Type:       agentic.EventToolResult,
			ToolCallID: callID,
			Text:       text,
		}, ok)
		if tc != nil {
			a.echoScrolledOffToolResult(tc, &agentic.OutputEvent{
				Type:     agentic.EventToolResult,
				ToolName: tc.ToolName(),
				Text:     text,
			})
			return
		}
	}
	// Fallback: render a plain tool result entry if no matching widget exists.
	a.subs.chat.AddToolResult(text)
}
