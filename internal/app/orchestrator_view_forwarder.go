// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"fmt"

	orchpanel "github.com/pijalu/goa/tui/orchestrator"

	"github.com/pijalu/goa/core/orchestrator"
)

// orchEventSource is the runtime surface the view forwarder depends on. It is
// satisfied by *orchestrator.Runtime and by test fakes, so the forwarder logic
// is unit-testable without a live model (the orchestrator.Event type is the
// only thing crossing this seam).
type orchEventSource interface {
	Subscribe() <-chan orchestrator.Event
	Done() <-chan struct{}
}

// orchBaselineSource is the optional capability of a live orchestrator.Runtime
// to prime a new subscription with the current run's active lifecycle events
// atomically. Fake/test sources without it keep their plain Subscribe() feed.
type orchBaselineSource interface {
	SubscribeReplay() <-chan orchestrator.Event
}

func subscribeOrchViewEvents(src orchEventSource) <-chan orchestrator.Event {
	if bs, ok := src.(orchBaselineSource); ok {
		return bs.SubscribeReplay()
	}
	return src.Subscribe()
}

// runOrchestratorViewForwarder is the single owner of the persistent tabbed
// multi-agent run view. It watches the active-runtime holder; whenever a new run
// becomes active it attaches a fresh MultiAgentView to the AgentContent and
// AgentTabBar components and drains that run's events ON THE COMMAND LOOP (via
// a.apply) so view state is mutated only by the loop — preserving the R1
// single-owner invariant. Unlike the old panel overlay, the view is PERSISTENT:
// it stays after the run finishes until a new run replaces it.
func (a *App) runOrchestratorViewForwarder(done <-chan struct{}) {
	defer a.stopOrchSessionPersister()
	for {
		select {
		case <-done:
			return
		case <-a.subs.orchActive.Notify():
			src := a.subs.orchActive.Get()
			if src == nil {
				// ActiveRuntime cleared (or Set(nil)): reset steer title promptly
				// rather than leaving a stale steer divider on the editor.
				a.apply(a.updateOrchInputPrompt)
				continue
			}
			a.attachOrchView(src)
			a.drainOrchView(done, src)
		}
	}
}

// attachOrchView creates the view for a new run and wires it to the chat
// viewport and footer. The chat is always visible in the simplified UI; stats
// are shown in the footer below the input line.
func (a *App) attachOrchView(src orchEventSource) {
	view := orchpanel.NewMultiAgentView("orchestration")
	a.apply(func() {
		a.subs.agentView = view
		if a.subs.chat != nil {
			// The chat is the single persistent view; never suppress it.
			a.subs.chat.SetSuppressed(false)
		}
		// Fresh stream registry per run, unconditionally.
		a.subs.agentStreams = newAgentStreamRegistry()
		a.updateOrchInputPrompt()
		a.updateOrchFooterStats()
		a.orchLastChromeBuild = a.orchNow()
	})
}

// drainOrchView translates each orchestrator event into a neutral
// AgentViewEvent and applies it on the command loop. It returns when the run
// finishes (leaving the view attached and persistent) or when the app is
// stopping.
//
// Runtime closes Done() AFTER closeBus (all fanout complete); closeBus closes
// Subscribe() channels after their final fanout, and Done() closes last. When src.Done() closes, remaining run_finished /
// agent_finished events may still sit unread in sub's buffer and select could
// otherwise pick src.Done() first — dropping terminal cancelled outcomes and
// stranding the spinner/title. On src.Done() we therefore drain everything
// already buffered on sub before final cleanup.
//
// If sub IS closed (ev, ok == false): set sub = nil so select never busy-spins
// on a closed channel, and never call finishOrchViewCleanup while src.Done() is
// still open — premature cleanup would mark agentStreams run-finished and clear
// the live spinner/title. Instead keep waiting on src.Done() / app stop so
// finish cleanup runs only once the source actually finishes.
func (a *App) drainOrchView(done <-chan struct{}, src orchEventSource) {
	// Use baseline-primed SubscribeReplay when available: rt.Run may already
	// have fanned out run_started/agent_started before this forwarder goroutine
	// reached Subscribe (Active.Set notifies us before launch starts Run).
	sub := subscribeOrchViewEvents(src)
	for {
		select {
		case <-done:
			return
		case <-src.Done():
			a.drainPendingOrchEvents(sub)
			a.apply(a.finishOrchViewCleanup)
			return
		case ev, ok := <-sub:
			if !ok {
				sub = nil
				if orchSourceDone(src) {
					a.apply(a.finishOrchViewCleanup)
					return
				}
				continue
			}
			a.applyOrchViewSourceEvent(ev)
		}
	}
}

func orchSourceDone(src orchEventSource) bool {
	select {
	case <-src.Done():
		return true
	default:
		return false
	}
}

func (a *App) applyOrchViewSourceEvent(ev orchestrator.Event) {
	ne, ok := translateOrchEvent(ev)
	if !ok {
		return
	}
	a.apply(func() {
		a.handleOrchViewEvent(ne)
		if a.orchViewFinished() {
			// Once run_finished has landed, late events (agent_stats always
			// follows run_finished, plus any trailing chunks) must not restore
			// the "steer all" title or status spinner via updateOrchInputPrompt.
			a.finishOrchViewCleanup()
			a.updateOrchFooterForEvent(ne)
			return
		}
		a.updateOrchChromeForEvent(ne)
	})
}

func (a *App) orchViewFinished() bool {
	return a.subs.agentView != nil && a.subs.agentView.Finished()
}

func (a *App) drainPendingOrchEvents(sub <-chan orchestrator.Event) {
	for {
		select {
		case ev, ok := <-sub:
			if !ok {
				return
			}
			a.applyOrchViewSourceEvent(ev)
		default:
			return
		}
	}
}

// handleOrchViewEvent routes a neutral agent view event to either the chat
// viewport (conversation streaming) or the persistent stats panel (lifecycle,
// stats, steering). It must be called on the command loop.
func (a *App) handleOrchViewEvent(ne orchpanel.AgentViewEvent) {
	a.persistOrchViewEvent(ne)
	switch ne.Kind {
	case orchpanel.EvAgentThinking:
		a.handleAgentThinking(ne.AgentID, ne.Text, true)
	case orchpanel.EvAgentMessage:
		a.handleAgentContent(ne.AgentID, ne.Text, true)
	case orchpanel.EvAgentToolCall:
		a.handleAgentToolCall(ne.AgentID, ne.Tool, ne.ToolInput, ne.CallID, ne.IsDelta)
	case orchpanel.EvAgentToolResult:
		a.handleAgentToolResult(ne.AgentID, ne.CallID, ne.Text, ne.OK)
	case orchpanel.EvAgentStarted:
		a.applyAgentStarted(ne)
	case orchpanel.EvAgentFinished:
		a.applyAgentFinished(ne)
	case orchpanel.EvSourceFinished:
		a.applySourceFinished(ne)
	case orchpanel.EvAskUser:
		a.displayOrchestratorQuestion(ne)
	case orchpanel.EvAgentSteeringDrained:
		a.applyAgentSteeringDrained(ne)
	default:
		a.applyToView(ne)
	}
}

// persistOrchViewEvent hands sub-agent work to the forwarder-local segment
// persister so a saved session holds the FULL orchestration run — not just the
// bare /orchestrate command line (item K: "orchestrate must log more — all sub
// agents work must exist in the session") — without blocking commandLoop on
// per-token WriteEvent channel pushes.
//
// Sub-agent turns are persisted as SYSTEM content tagged with the role/agent id,
// NOT as assistant turns: on restore, EventsToHistory folds assistant/tool
// events into the MAIN agent's conversation history, and sub-agent output is
// not the main agent's own words — injecting it there would poison the
// restored model context. System content is skipped by EventsToHistory (no
// history pollution) yet still replays into the chat transcript via
// ReplayAgentEvent, so a restored session shows every sub-agent's work.
// Thinking and text deltas are coalesced into segment blocks (never 1-token
// lines); final assistant text from agent_finished is reconciled so complete
// final text appears exactly once.
//
// Session-store writes are local JSONL appends, not prompt bytes, so this is
// cache-hit-first neutral (guideline #9).
func (a *App) persistOrchViewEvent(ne orchpanel.AgentViewEvent) {
	if p := a.getOrchSessionPersister(); p != nil {
		p.record(ne)
	}
}

// orchLogText maps a sub-agent view event to the line persisted in the
// session store (empty string = nothing to persist for this event kind).
func orchLogText(ne orchpanel.AgentViewEvent) string {
	switch ne.Kind {
	case orchpanel.EvAgentMessage:
		return ne.Text
	case orchpanel.EvAgentThinking:
		return "(thinking) " + ne.Text
	case orchpanel.EvAgentStarted:
		if ne.Task != "" {
			return fmt.Sprintf("— agent started (model=%s provider=%s) — task: %s", ne.Model, ne.Provider, ne.Task)
		}
		return fmt.Sprintf("— agent started (model=%s provider=%s) —", ne.Model, ne.Provider)
	case orchpanel.EvAgentFinished:
		return fmt.Sprintf("— agent finished (%s) —", ne.Status)
	case orchpanel.EvSourceStarted:
		return fmt.Sprintf("— run started: %s —", ne.Meta["objective"])
	case orchpanel.EvSourceFinished:
		return fmt.Sprintf("— run finished (%s) —", ne.Status)
	case orchpanel.EvAskUser:
		return "[orchestrator asks] " + ne.Question
	default:
		return orchLogActivityText(ne)
	}
}

// orchLogActivityText formats tool and steering-consumption log lines (the
// non-turn-text half of orchLogText, kept separate so both stay simple).
func orchLogActivityText(ne orchpanel.AgentViewEvent) string {
	switch ne.Kind {
	case orchpanel.EvAgentToolCall:
		if ne.IsDelta {
			return ""
		}
		return fmt.Sprintf("tool %s %s", ne.Tool, ne.ToolInput)
	case orchpanel.EvAgentToolResult:
		return fmt.Sprintf("tool result (%s): %s", ne.Tool, truncateOrchLog(ne.Text))
	case orchpanel.EvAgentSteeringDrained:
		if ne.Text == "" {
			return ""
		}
		return "[steer] " + ne.Text
	}
	return ""
}

// truncateOrchLog caps a persisted tool-result body so a huge result does not
// bloat the session file; the full text remains in the live view.
func truncateOrchLog(s string) string {
	const max = 4000
	if len(s) <= max {
		return s
	}
	return s[:max] + fmt.Sprintf("… (%d bytes elided)", len(s)-max)
}

// applyAgentSteeringDrained handles live consumption of mid-turn steering:
// removes the MATCHING pending bubble from SteeringChrome (never a wrong
// neighbour when several messages are queued), ends the agent's current
// content segment so subsequent chunks start a fresh block AFTER the steering
// line, and renders + persists (via handleOrchViewEvent's persistOrchViewEvent)
// the steering user line exactly once.
func (a *App) applyAgentSteeringDrained(ne orchpanel.AgentViewEvent) {
	if ne.Text == "" {
		return
	}
	if chrome := a.subs.steeringChrome; chrome != nil {
		chrome.RemoveMatching(ne.Text)
	}
	// Close the open tail segment (and this agent's segment if different)
	// before appending the steering user line at the chat tail.
	a.subs.agentStreams.endOpenTailSegments()
	if a.subs.agentStreams != nil {
		if state := a.subs.agentStreams.get(ne.AgentID); state != nil {
			a.subs.agentStreams.endSegment(state)
		}
	}
	if a.subs.chat != nil {
		a.subs.chat.AddUserMessage(formatSteeringDrainedLine(ne))
	}
	if a.subs.tuiEngine != nil {
		a.subs.tuiEngine.RequestRender()
	}
}

func formatSteeringDrainedLine(ne orchpanel.AgentViewEvent) string {
	label := ne.Role
	if label == "" {
		label = ne.AgentID
	}
	if label != "" {
		return "[steer " + label + "] " + ne.Text
	}
	return "[steer] " + ne.Text
}

// displayOrchestratorQuestion surfaces the orchestrator's ask_user question in
// the chat viewport so the user can see what they are being asked before the
// app blocks for input.
func (a *App) displayOrchestratorQuestion(ne orchpanel.AgentViewEvent) {
	if ne.Question == "" || a.subs.chat == nil {
		return
	}
	a.subs.agentStreams.endOpenTailSegments()
	a.subs.chat.AddSystemMessage("[orchestrator asks] " + ne.Question)
	if a.subs.tuiEngine != nil {
		a.subs.tuiEngine.RequestRender()
	}
}

// applyAgentStarted begins the agent's stream, shows the delegated task (so
// the user sees what the orchestrator handed to this specialist) and forwards
// the event to the persistent view.
func (a *App) applyAgentStarted(ne orchpanel.AgentViewEvent) {
	a.beginAgentStream(ne.Role, ne.AgentID)
	if ne.Task != "" {
		if a.subs.chat != nil {
			a.subs.agentStreams.endOpenTailSegments()
			a.subs.chat.AddSystemMessage(fmt.Sprintf("↳ %s ← %s", ne.Role, ne.Task))
		}
		if a.subs.tuiEngine != nil {
			a.subs.tuiEngine.RequestRender()
		}
	}
	a.applyToView(ne)
}

// applyAgentFinished reconciles the agent's final content, forwards the event,
// and ends the stream.
func (a *App) applyAgentFinished(ne orchpanel.AgentViewEvent) {
	if ne.Text != "" {
		a.reconcileAgentContent(ne.AgentID, ne.Text)
	}
	a.applyToView(ne)
	a.endAgentStream(ne.AgentID)
	a.clearSpinnerIfNoActiveStreams()
}

// applySourceFinished clears the shared status spinner, input steer title and
// stop state once the run finishes so nothing lingers or resurrects, then
// forwards the event.
func (a *App) applySourceFinished(ne orchpanel.AgentViewEvent) {
	if a.subs.agentStreams != nil {
		a.subs.agentStreams.markRunFinished()
	}
	a.applyToView(ne)
	a.finishOrchViewCleanup()
}

// finishOrchViewCleanup resets finish-sensitive chrome on the command loop:
// clears status spinner, steer title, and per-stop orchStopping flag. Runs on
// EvSourceFinished and once after draining src.Done() trailing events.
func (a *App) finishOrchViewCleanup() {
	a.orchStopping.Store(false)
	if a.subs.agentStreams != nil {
		a.subs.agentStreams.markRunFinished()
	}
	if a.subs.statusMsg != nil {
		a.subs.statusMsg.Clear()
	}
	if a.pendingInput == nil {
		if inp := a.subs.getInput(); inp != nil {
			inp.SetTitle("")
		}
	}
	if a.subs.tuiEngine != nil {
		a.subs.tuiEngine.RequestRender()
	}
}

// applyToView forwards an event to the persistent agent view (no-op when no
// view is attached).
func (a *App) applyToView(ne orchpanel.AgentViewEvent) {
	if a.subs.agentView != nil {
		a.subs.agentView.ApplyEvent(ne)
	}
}
