// SPDX-License-Identifier: GPL-3.0-or-later

package multiagent

import (
	"fmt"
	"strings"
	"sync"

	"github.com/pijalu/goa/internal/agentic"
)

type agentOutputState struct {
	mu             sync.Mutex
	agentBuf       string
	thinkingBuf    string
	streamActive   bool
	thinkingActive bool
}

func handleAgentOutputEvent(o *ForegroundOrchestrator, role string, state *agentOutputState, ev agentic.OutputEvent) {
	switch ev.Type {
	case agentic.EventToolCall:
		// Track tool calls during this stage. WorkflowNextTool uses this
		// to validate that actual work was done before allowing advancement.
		if ev.ToolName != "workflows_next" {
			o.stageToolCount.Add(1)
		}
		// Surface sub-agent tool activity to the TUI: without this, companion
		// sections show only thinking and the user never sees what the
		// sub-agent actually does (team UI bug RC-2).
		o.emitKind(role, "tool_call", ev.ToolName, "tool_call")
	case agentic.EventToolResult:
		// Companion/delegate tool results: forward a short preview so the
		// role's section shows completion of the tool call. Full results stay
		// in the sub-agent's history; the TUI line is a status marker only.
		o.emitKind(role, "tool_result", toolResultPreview(ev.Text), "tool_result")
	case agentic.EventContent:
		handleAgentContentEvent(o, role, state, ev)
	case agentic.EventEnd:
		handleAgentEndEvent(o, role, state)
	}
}

// toolResultPreview truncates a tool result to a single-line preview for the
// TUI section tool marker.
func toolResultPreview(text string) string {
	text = strings.TrimSpace(text)
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = text[:i]
	}
	const maxPreview = 80
	if len(text) > maxPreview {
		text = text[:maxPreview] + "…"
	}
	return text
}

func handleAgentContentEvent(o *ForegroundOrchestrator, role string, state *agentOutputState, ev agentic.OutputEvent) {
	if ev.Text == "" || ev.Role != agentic.Assistant {
		return
	}
	if ev.State == agentic.StateThinking {
		state.mu.Lock()
		first := !state.thinkingActive
		if first {
			state.thinkingActive = true
			state.thinkingBuf = ""
		}
		state.thinkingBuf += ev.Text
		state.mu.Unlock()
		if first {
			o.emitKind(role, "stream_start", "", "thinking_start")
		}
		o.emitKind(role, "stream_chunk", ev.Text, "thinking_chunk")
		return
	}

	state.mu.Lock()
	finishThink := state.thinkingActive
	thinkingFull := state.thinkingBuf
	state.thinkingActive = false
	state.thinkingBuf = ""
	openContent := !state.streamActive
	if openContent {
		state.streamActive = true
	}
	state.agentBuf += ev.Text
	state.mu.Unlock()

	if finishThink {
		o.emitKind(role, "thinking_end", thinkingFull, "thinking_end")
	}
	if openContent {
		o.emitKind(role, "stream_start", "", "content")
	}
	o.emitKind(role, "stream_chunk", ev.Text, "content")
}

func handleAgentEndEvent(o *ForegroundOrchestrator, role string, state *agentOutputState) {
	state.mu.Lock()
	finishThink := state.thinkingActive
	thinkingFull := state.thinkingBuf
	full := state.agentBuf
	state.agentBuf = ""
	state.thinkingBuf = ""
	state.streamActive = false
	state.thinkingActive = false
	state.mu.Unlock()

	if finishThink {
		o.emitKind(role, "thinking_end", thinkingFull, "thinking_end")
	}
	o.RecordOutput(role, full)
	o.emitKind(role, "stream_end", full, "content")
}

// resetAgentOutput drops partial stream/thinking buffers accumulated for a
// pool agent (e.g. from a cancelled or failed turn that aborted before
// EventEnd), closes any still-open UI stream/thinking blocks, and clears
// lastOutputs for role so subsequent stages/reviews never inherit stale text
// or stale results. Emits outside state.mu so a slow consumer on o.events
// never wedges other producers of this agent's buffers.
func (o *ForegroundOrchestrator) resetAgentOutput(role string, agent *agentic.Agent) {
	o.RecordOutput(role, "")
	if agent == nil {
		return
	}
	o.mu.RLock()
	state := o.agentStates[agent]
	o.mu.RUnlock()
	if state != nil {
		state.resetBuffers(o, role)
	}
}

func (s *agentOutputState) resetBuffers(o *ForegroundOrchestrator, role string) {
	s.mu.Lock()
	finishThink := s.thinkingActive
	thinkingFull := s.thinkingBuf
	s.agentBuf = ""
	s.thinkingBuf = ""
	s.streamActive = false
	s.thinkingActive = false
	s.mu.Unlock()

	if finishThink {
		o.emitKind(role, "thinking_end", thinkingFull, "thinking_end")
	}
	o.emitKind(role, "stream_end", "", "content")
}

func (o *ForegroundOrchestrator) emitGateApproval(stageID, stageName, prompt string) {
	// The TUI layer will detect the special gate message format and show a selector
	o.emit("gate", "user", fmt.Sprintf("GATE_APPROVAL:%s|%s|%s", stageID, stageName, prompt))
}
