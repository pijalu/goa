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

// agentStreamRegistry owns per-agent streaming state. It is only non-nil during
// orchestration; the main-agent path ignores it.
type agentStreamRegistry struct {
	mu          sync.Mutex
	streams     map[string]*agentStreamState // key = agentID
	finished    map[string]bool              // agentIDs whose agent_finished was applied
	runFinished bool                         // source run finished (run_finished / src.Done)
}

// newAgentStreamRegistry returns an empty registry.
func newAgentStreamRegistry() *agentStreamRegistry {
	return &agentStreamRegistry{
		streams:  map[string]*agentStreamState{},
		finished: map[string]bool{},
	}
}

// begin starts or reuses a stream for agentID. The label is disambiguated only
// when another stream of the same role is currently active; when the previous
// agent of that role has finished, the base role label is reused so the UI does
// not create "coder·2", "coder·3" for sequential delegations to the same role.
func (r *agentStreamRegistry) begin(role, agentID string) *agentStreamState {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runFinished || r.finished[agentID] {
		return nil
	}
	if s, ok := r.streams[agentID]; ok {
		return s
	}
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
//   - the final text diverged from the stream: replace the LAST segment's
//     entry with the corresponding tail so the answer is the model's final
//     wording.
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
		state.content.Reset()
		state.content.WriteString(text)
		state.rendered.WriteString(text)
		state.contentView = a.subs.chat.AddAgentContent(state.label, text)
		state.kind = tui.ConsoleAgentMessage
	case strings.HasSuffix(text, rendered):
		// Every streamed segment is already on screen, verbatim.
	case strings.HasPrefix(text, rendered):
		tail := text[len(rendered):]
		state.endSegment()
		state.content.WriteString(tail)
		state.rendered.WriteString(tail)
		state.contentView = a.subs.chat.AddAgentContent(state.label, tail)
		state.kind = tui.ConsoleAgentMessage
	default:
		seg := state.content.String()
		if state.contentView != nil && seg != "" {
			if i := strings.LastIndex(text, seg); i >= 0 {
				final := text[i:]
				state.content.Reset()
				state.content.WriteString(final)
				a.subs.chat.UpdateAgentContent(state.label, final)
				return
			}
			a.subs.chat.UpdateAgentContent(state.label, text)
			return
		}
		state.endSegment()
		state.content.WriteString(text)
		state.rendered.WriteString(text)
		state.contentView = a.subs.chat.AddAgentContent(state.label, text)
		state.kind = tui.ConsoleAgentMessage
	}
}

func (a *App) beginAgentStream(role, agentID string) {
	if a.subs.agentStreams == nil {
		return
	}
	a.subs.agentStreams.begin(role, agentID)
}

func (a *App) endAgentStream(agentID string) {
	if a.subs.agentStreams == nil {
		return
	}
	a.subs.agentStreams.end(agentID)
}

func (a *App) handleAgentThinking(agentID, text string, isDelta bool) {
	if a.subs.agentStreams == nil || a.subs.chat == nil || a.subs.agentStreams.isRunFinished() {
		return
	}
	if a.subs.cfg != nil && !a.subs.cfg.TUI.Transparency.ShowThinking {
		return
	}
	state := a.subs.agentStreams.get(agentID)
	if state == nil {
		return
	}
	if state.kind != tui.ConsoleThinkingBlock && state.kind != 0 {
		state.endSegment()
	}
	if isDelta {
		state.thinking.WriteString(text)
	} else {
		state.thinking.Reset()
		state.thinking.WriteString(text)
	}
	if state.thinkView == nil {
		expanded := a.subs.cfg == nil || !a.subs.cfg.TUI.Transparency.ThinkingCollapsed
		state.thinkView = a.subs.chat.AddAgentThinkingBlock(state.label, state.thinking.String(), expanded)
		state.kind = tui.ConsoleThinkingBlock
	} else {
		a.subs.chat.UpdateAgentThinking(state.label, state.thinking.String())
	}
	a.showAgentStreamStatus(state.label + " thinking...")
}

func (a *App) handleAgentContent(agentID, text string, isDelta bool) {
	if a.subs.agentStreams == nil || a.subs.chat == nil || a.subs.agentStreams.isRunFinished() {
		return
	}
	state := a.subs.agentStreams.get(agentID)
	if state == nil {
		return
	}
	if state.kind != tui.ConsoleAgentMessage && state.kind != 0 {
		state.endSegment()
	}
	rendered := state.rendered.String()
	if isDelta {
		state.content.WriteString(text)
		state.rendered.WriteString(text)
	} else {
		// Non-delta = the complete text of the CURRENT segment: drop whatever
		// was streamed for this segment so far and re-add the authoritative
		// text (earlier segments, before the last tool call, are untouched).
		state.content.Reset()
		state.content.WriteString(text)
		state.rendered.Reset()
		state.rendered.WriteString(rendered[:state.segStart])
		state.rendered.WriteString(text)
	}
	if state.contentView == nil {
		state.contentView = a.subs.chat.AddAgentContent(state.label, state.content.String())
		state.kind = tui.ConsoleAgentMessage
	} else {
		a.subs.chat.UpdateAgentContent(state.label, state.content.String())
	}
	a.showAgentStreamStatus(state.label + " answering...")
}

func (a *App) handleAgentToolCall(agentID, name, input, callID string, isDelta bool) {
	if a.subs.agentStreams == nil || a.subs.chat == nil || a.subs.agentStreams.isRunFinished() {
		return
	}
	state := a.subs.agentStreams.get(agentID)
	if state == nil {
		return
	}
	state.endSegment()

	a.agentTracker(state).OnCall(&agentic.OutputEvent{
		Type:       agentic.EventToolCall,
		ToolName:   name,
		ToolInput:  input,
		ToolCallID: callID,
		IsDelta:    isDelta,
	})
	a.showToolStatus(state, name)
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
func (a *App) showToolStatus(state *agentStreamState, name string) {
	// Include the tool name so the spinner identifies which tool the agent
	// is invoking (e.g. "coder tool calling: bash"), not just the generic
	// "tool calling". Keeps the "tool calling" substring so existing
	// footer/status assertions still match.
	a.showAgentStreamStatus(state.label + " tool calling: " + name)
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
	// Close any open segment so the next thinking/content chunk starts a
	// fresh block rather than appending to the pre-tool block.
	state.endSegment()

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
