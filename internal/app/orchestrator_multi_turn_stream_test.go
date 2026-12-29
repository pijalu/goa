// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/tui"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

func newStreamViewTestApp() *App {
	a := &App{}
	a.subs = &subsystems{
		chat:         tui.NewChatViewport(),
		agentStreams: newAgentStreamRegistry(),
	}
	return a
}

func sendOrchViewEvents(a *App, events ...orchpanel.AgentViewEvent) {
	for _, ev := range events {
		a.handleOrchViewEvent(ev)
	}
}

func chatIndicesContaining(a *App, typ tui.ConsoleItemType, substr string) []int {
	var out []int
	for i, m := range a.subs.chat.Messages() {
		if m.Type == typ && strings.Contains(m.Content, substr) {
			out = append(out, i)
		}
	}
	return out
}

// TestHubOrchestratorMultiTurnStreamRendersLaterTurnSynthesis verifies that a
// persistent hub orchestrator reusing the same AgentID across turns renders each
// turn's streamed text exactly once in chronological order relative to the
// command-loop lifecycle markers and interleaved worker streams.
func TestHubOrchestratorMultiTurnStreamRendersLaterTurnSynthesis(t *testing.T) {
	a := newStreamViewTestApp()
	const orchID = "orch-persistent-1"

	sendOrchViewEvents(a,
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: orchID, Role: "orchestrator", Model: "mock-orch", Task: "Delegate and synthesize"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: orchID, Role: "orchestrator", Text: "Turn one plan"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: orchID, Role: "orchestrator", Text: "ORCHESTRATOR_INNER_DONE"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentFinished, AgentID: orchID, Role: "orchestrator", Status: "ok", Text: "ORCHESTRATOR_INNER_DONE"},
	)

	// Interleaved specialist turn on its own identity.
	sendOrchViewEvents(a,
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: "worker-1", Role: "worker", Model: "mock-work", Task: "Write artifact"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: "worker-1", Role: "worker", Text: "WORKER_DONE"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentFinished, AgentID: "worker-1", Role: "worker", Status: "ok", Text: "WORKER_DONE"},
	)

	// Lifecycle marker emitted via ctx.InterAgent for hub turn 2.
	a.subs.chat.AddSystemMessage("↻ orchestrator · turn 2")

	sendOrchViewEvents(a,
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: orchID, Role: "orchestrator", Model: "mock-orch"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: orchID, Role: "orchestrator", Text: "Turn two synthesis plan"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: orchID, Role: "orchestrator", Text: "ORCHESTRATOR_SYNTHESIS_OK "},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: orchID, Role: "orchestrator", Text: "worker verified"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentFinished, AgentID: orchID, Role: "orchestrator", Status: "ok", Text: "ORCHESTRATOR_SYNTHESIS_OK worker verified"},
	)
	a.subs.chat.AddSystemMessage("■ orchestrator ok")
	sendOrchViewEvents(a, orchpanel.AgentViewEvent{Kind: orchpanel.EvSourceFinished, Text: "ok"})

	inner := chatIndicesContaining(a, tui.ConsoleAgentMessage, "ORCHESTRATOR_INNER_DONE")
	if len(inner) != 1 {
		t.Fatalf("turn 1 content entries = %d, want exactly 1", len(inner))
	}
	worker := chatIndicesContaining(a, tui.ConsoleAgentMessage, "WORKER_DONE")
	if len(worker) != 1 {
		t.Fatalf("worker content entries = %d, want exactly 1", len(worker))
	}
	synthesis := chatIndicesContaining(a, tui.ConsoleAgentMessage, "ORCHESTRATOR_SYNTHESIS_OK worker verified")
	if len(synthesis) != 1 {
		t.Fatalf("turn 2 synthesis entries = %d, want exactly 1 (later turns on persistent hub AgentID must render)", len(synthesis))
	}
	turnTwoThinking := chatIndicesContaining(a, tui.ConsoleThinkingBlock, "Turn two synthesis plan")
	if len(turnTwoThinking) != 1 {
		t.Fatalf("turn 2 thinking blocks = %d, want exactly 1", len(turnTwoThinking))
	}

	markerIdx := chatIndicesContaining(a, tui.ConsoleSystemMessage, "↻ orchestrator · turn 2")
	okIdx := chatIndicesContaining(a, tui.ConsoleSystemMessage, "■ orchestrator ok")
	if len(markerIdx) != 1 || len(okIdx) != 1 {
		t.Fatalf("lifecycle marker counts = (%d, %d), want (1, 1)", len(markerIdx), len(okIdx))
	}
	if !(inner[0] < worker[0] && worker[0] < markerIdx[0] && markerIdx[0] < synthesis[0] && synthesis[0] < okIdx[0]) {
		t.Fatalf("unexpected chat ordering: inner=%d worker=%d marker=%d synthesis=%d ok=%d",
			inner[0], worker[0], markerIdx[0], synthesis[0], okIdx[0])
	}
}

// TestAgentStreamLateDeltasAndFinishedRunDoNotResurrectStream verifies that
// dropping per-turn finished state on an explicit new agent_started does not
// allow stray post-finish deltas or post-run events to reopen a stream.
func TestAgentStreamLateDeltasAndFinishedRunDoNotResurrectStream(t *testing.T) {
	a := newStreamViewTestApp()
	const agentID = "worker-persistent-1"

	sendOrchViewEvents(a,
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: agentID, Role: "worker", Model: "mock-work"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: agentID, Role: "worker", Text: "TURN_ONE_OK"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentFinished, AgentID: agentID, Role: "worker", Status: "ok", Text: "TURN_ONE_OK"},
	)

	// Late deltas after agent_finished without a new agent_started must not render.
	sendOrchViewEvents(a,
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: agentID, Role: "worker", Text: "LATE_DELTA_AFTER_FINISH"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: agentID, Role: "worker", Text: "LATE_THINKING_AFTER_FINISH"},
	)
	if got := chatIndicesContaining(a, tui.ConsoleAgentMessage, "LATE_DELTA_AFTER_FINISH"); len(got) != 0 {
		t.Fatalf("late content delta after finish rendered %d entries, want 0", len(got))
	}
	if got := chatIndicesContaining(a, tui.ConsoleThinkingBlock, "LATE_THINKING_AFTER_FINISH"); len(got) != 0 {
		t.Fatalf("late thinking delta after finish rendered %d entries, want 0", len(got))
	}
	if s := a.subs.agentStreams.get(agentID); s != nil {
		t.Fatalf("late delta reopened stream state for %s, want nil", agentID)
	}

	// Explicit new turn on the same handle renders cleanly again.
	sendOrchViewEvents(a,
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: agentID, Role: "worker", Model: "mock-work"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: agentID, Role: "worker", Text: "TURN_TWO_OK"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentFinished, AgentID: agentID, Role: "worker", Status: "ok", Text: "TURN_TWO_OK"},
	)
	if got := chatIndicesContaining(a, tui.ConsoleAgentMessage, "TURN_TWO_OK"); len(got) != 1 {
		t.Fatalf("turn 2 content entries = %d, want 1", len(got))
	}

	// Once the whole run finishes, nothing may reopen streams.
	sendOrchViewEvents(a,
		orchpanel.AgentViewEvent{Kind: orchpanel.EvSourceFinished, Text: "ok"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: agentID, Role: "worker", Model: "mock-work"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: agentID, Role: "worker", Text: "POST_RUN_SAME_ID"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: "worker-new-after-run", Role: "worker", Model: "mock-work"},
		orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: "worker-new-after-run", Role: "worker", Text: "POST_RUN_NEW_ID"},
	)
	if got := chatIndicesContaining(a, tui.ConsoleAgentMessage, "POST_RUN_"); len(got) != 0 {
		t.Fatalf("post-run content rendered %d entries, want 0", len(got))
	}
	if s := a.subs.agentStreams.get(agentID); s != nil {
		t.Fatalf("post-run agent_started reopened stream for %s, want nil", agentID)
	}
	if s := a.subs.agentStreams.get("worker-new-after-run"); s != nil {
		t.Fatalf("post-run agent_started created stream for new id, want nil")
	}
}
