// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/tui"
)

// orchChatText returns the visible chat text of the scenario's final frame.
func orchChatText(t *testing.T, sc *orchViewScenario) string {
	t.Helper()
	frame := sc.frame()
	chat := frame.FindNode("ChatViewport")
	if chat == nil {
		t.Fatal("ChatViewport missing")
	}
	return chat.Text
}

func applyOrch(t *testing.T, sc *orchViewScenario, ev orchestrator.Event) {
	t.Helper()
	ne, ok := translateOrchEvent(ev)
	if !ok {
		t.Fatalf("event %s not translatable", ev.Type)
	}
	sc.engine.ApplySync(func() { sc.app.handleOrchViewEvent(ne) })
}

// TestOrchestratorContent_NoDuplicateAcrossToolSplitTurn is the regression
// test for the doubled agent answers seen in the e2e filmstrip: agent_finished
// carries the WHOLE turn text (before AND after the tool call), and the old
// reconciliation replaced the post-tool segment with that whole text — so the
// pre-tool answer was rendered twice. Each sentence must appear exactly once.
func TestOrchestratorContent_NoDuplicateAcrossToolSplitTurn(t *testing.T) {
	sc := newOrchViewScenario(t, 100, 30)
	sc.app.attachOrchView(newFakeOrchSource())
	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentStarted, AgentID: "o-1", Role: "orchestrator", Model: "m"})
	for _, chunk := range []string{"Plan first. ", "Delegating now."} {
		applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentMessage, AgentID: "o-1", Role: "orchestrator", Payload: map[string]any{"text": chunk}})
	}
	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentToolCall, AgentID: "o-1", Role: "orchestrator",
		Payload: map[string]any{"tool": "delegate", "input": `{"role":"coder","task":"x"}`, "call_id": "c1"}})
	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentToolResult, AgentID: "o-1", Role: "orchestrator",
		Payload: map[string]any{"call_id": "c1", "text": "delegated", "ok": true}})
	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentMessage, AgentID: "o-1", Role: "orchestrator", Payload: map[string]any{"text": "Step 1 delegated; step 2 next turn."}})
	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentFinished, AgentID: "o-1", Role: "orchestrator",
		Payload: map[string]any{"outcome": "ok", "text": "Plan first. Delegating now.Step 1 delegated; step 2 next turn."}})

	got := orchChatText(t, sc)
	for _, sentence := range []string{"Plan first.", "Delegating now.", "Step 1 delegated; step 2 next turn."} {
		if n := strings.Count(got, sentence); n != 1 {
			t.Errorf("%q rendered %d times, want exactly once:\n%s", sentence, n, got)
		}
	}
}

// TestOrchestratorContent_UnstreamedFinalTextIsShownOnce covers the case
// reconciliation was written for: a provider that emits no content deltas.
// The finished text must be rendered, exactly once.
func TestOrchestratorContent_UnstreamedFinalTextIsShownOnce(t *testing.T) {
	sc := newOrchViewScenario(t, 100, 30)
	sc.app.attachOrchView(newFakeOrchSource())
	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentStarted, AgentID: "r-1", Role: "reviewer", Model: "m"})
	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentFinished, AgentID: "r-1", Role: "reviewer",
		Payload: map[string]any{"outcome": "ok", "text": "Verdict: correct."}})

	got := orchChatText(t, sc)
	if n := strings.Count(got, "Verdict: correct."); n != 1 {
		t.Errorf("unstreamed final text rendered %d times, want 1:\n%s", n, got)
	}
}

// TestOrchestratorContent_UnstreamedTailIsAppended: deltas stop early (live
// fanout is lossy) and the finished text is longer — only the missing tail is
// added, the streamed part is not repeated.
func TestOrchestratorContent_UnstreamedTailIsAppended(t *testing.T) {
	sc := newOrchViewScenario(t, 100, 30)
	sc.app.attachOrchView(newFakeOrchSource())
	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentStarted, AgentID: "c-1", Role: "coder", Model: "m"})
	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentMessage, AgentID: "c-1", Role: "coder", Payload: map[string]any{"text": "Wrote the file. "}})
	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentFinished, AgentID: "c-1", Role: "coder",
		Payload: map[string]any{"outcome": "ok", "text": "Wrote the file. Verified with python."}})

	got := orchChatText(t, sc)
	if n := strings.Count(got, "Wrote the file."); n != 1 {
		t.Errorf("streamed prefix rendered %d times, want 1:\n%s", n, got)
	}
	if !strings.Contains(got, "Verified with python.") {
		t.Errorf("unstreamed tail missing:\n%s", got)
	}
}

var _ = tui.NewFilmstrip

// TestOrchestratorStarted_ShowsDelegatedTask pins that a specialist's start
// renders WHAT was delegated ("↳ coder ← task"), not only the delegate widget,
// and that the task is persisted for session replay.
func TestOrchestratorStarted_ShowsDelegatedTask(t *testing.T) {
	sc := newOrchViewScenario(t, 100, 30)
	sc.app.attachOrchView(newFakeOrchSource())
	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentStarted, AgentID: "c-1", Role: "coder", Model: "deepseek",
		Payload: map[string]any{"delegated": true, "task": "Create calc.py with add(a,b)."}})
	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentStarted, AgentID: "o-1", Role: "orchestrator", Model: "glm"})

	got := orchChatText(t, sc)
	if !strings.Contains(got, "↳ coder ← Create calc.py with add(a,b).") {
		t.Errorf("delegated task not shown:\n%s", got)
	}
	ne, _ := translateOrchEvent(orchestrator.Event{Type: orchestrator.EventAgentStarted, Role: "coder",
		Payload: map[string]any{"task": "T1", "provider": "p", "model": "m"}})
	if ne.Task != "T1" {
		t.Errorf("translateAgentStarted.Task = %q, want T1", ne.Task)
	}
	if s := orchLogText(ne); !strings.Contains(s, "task: T1") {
		t.Errorf("persisted start line lacks the task: %q", s)
	}
}
