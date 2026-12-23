// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/tui"
)

// orchStreamEvents is a sequence of orchestrator events that represent one
// agent (coder) streaming thinking → content → tool call → tool result.
func orchStreamEvents() []orchestrator.Event {
	return []orchestrator.Event{
		{Type: orchestrator.EventRunStarted, Payload: map[string]any{"objective": "build it", "topology": "hub"}},
		{Type: orchestrator.EventAgentStarted, AgentID: "c-1", Role: "coder", Model: "gemma",
			Payload: map[string]any{"provider": "google", "thinking": "off"}},
		{Type: orchestrator.EventAgentThinking, AgentID: "c-1", Role: "coder", Payload: map[string]any{"text": "planning "}},
		{Type: orchestrator.EventAgentThinking, AgentID: "c-1", Role: "coder", Payload: map[string]any{"text": "the design"}},
		{Type: orchestrator.EventAgentMessage, AgentID: "c-1", Role: "coder", Payload: map[string]any{"text": "hello "}},
		{Type: orchestrator.EventAgentMessage, AgentID: "c-1", Role: "coder", Payload: map[string]any{"text": "world"}},
		{Type: orchestrator.EventAgentToolCall, AgentID: "c-1", Role: "coder", Payload: map[string]any{"tool": "bash", "input": `{"command":"ls"}`, "call_id": "t1"}},
		{Type: orchestrator.EventAgentToolResult, AgentID: "c-1", Role: "coder", Payload: map[string]any{"call_id": "t1", "text": "written", "ok": true}},
		{Type: orchestrator.EventAgentFinished, AgentID: "c-1", Role: "coder", Payload: map[string]any{"outcome": "ok"}},
		{Type: orchestrator.EventRunFinished, Payload: map[string]any{"ok": true}},
	}
}

func captureOrchFilmstrip(t *testing.T, sc *orchViewScenario, events []orchestrator.Event) *tui.Filmstrip {
	t.Helper()
	film := tui.NewFilmstrip()
	film.Capture("pre-run", sc.frame(), "")

	var head, tail []orchestrator.Event
	for i, ev := range events {
		if ev.Type == orchestrator.EventRunStarted {
			head = events[:i+1]
			if i+1 < len(events) {
				tail = events[i+1:]
			}
			break
		}
	}
	if head == nil {
		head = events
	}

	for _, ev := range head {
		ne, ok := translateOrchEvent(ev)
		if !ok {
			continue
		}
		sc.engine.ApplySync(func() { sc.app.handleOrchViewEvent(ne) })
		film.Capture(string(ev.Type), sc.frame(), sc.app.subs.statusMsg.Text())
	}

	for _, ev := range tail {
		ne, ok := translateOrchEvent(ev)
		if !ok {
			continue
		}
		sc.engine.ApplySync(func() { sc.app.handleOrchViewEvent(ne) })
		film.Capture(string(ev.Type), sc.frame(), sc.app.subs.statusMsg.Text())
	}
	return film
}

// captureOrchFilmstripOnConversationTab is a compatibility wrapper for the
// simplified UI: there is only one chat view, so no tab switch is needed.
func captureOrchFilmstripOnConversationTab(t *testing.T, sc *orchViewScenario, events []orchestrator.Event) *tui.Filmstrip {
	return captureOrchFilmstrip(t, sc, events)
}

// captureOrchFilmstripOnTab is a compatibility wrapper for the simplified UI:
// tab switching was removed, so it behaves like captureOrchFilmstrip.
func captureOrchFilmstripOnTab(t *testing.T, sc *orchViewScenario, events []orchestrator.Event, _ string) *tui.Filmstrip {
	return captureOrchFilmstrip(t, sc, events)
}

// chatViewportFromFilmstrip returns the ChatViewport node from the final
// frame, failing the test if it is missing or empty.
func chatViewportFromFilmstrip(t *testing.T, film *tui.Filmstrip) *tui.AgentNode {
	t.Helper()
	frames := film.Frames()
	if len(frames) == 0 {
		t.Fatal("no frames captured")
	}
	last := frames[len(frames)-1]
	node := last.Frame.FindNode("ChatViewport")
	if node == nil {
		t.Logf("Filmstrip:\n%s", film.Render())
		t.Fatal("ChatViewport is suppressed or missing from frame")
	}
	if strings.TrimSpace(node.Text) == "" {
		t.Logf("Filmstrip:\n%s", film.Render())
		t.Fatal("ChatViewport is empty")
	}
	return node
}

// assertConversationHasNoPerChunkLines fails if the rendered text contains the
// tell-tale per-chunk log lines that the bug produced.
func assertConversationHasNoPerChunkLines(t *testing.T, rendered, film string) {
	t.Helper()
	for _, bad := range []string{"[coder] he ", "[coder] llo", "[coder] world"} {
		if strings.Contains(rendered, bad) {
			t.Logf("Filmstrip:\n%s", film)
			t.Fatal("rendered text contains per-chunk [coder] lines")
		}
	}
}

// TestOrchestratorConversation_SingleAgentStreamsThinkingContentTool is a RED
// test for the broken conversation rendering bug. It asserts that the chat
// viewport is not suppressed and that a single agent's thinking, content, and
// tool widgets accumulate in-place rather than being appended as one-line log
// entries per chunk.
func TestOrchestratorConversation_SingleAgentStreamsThinkingContentTool(t *testing.T) {
	sc := newOrchViewScenario(t, 100, 30)
	sc.app.attachOrchView(newFakeOrchSource())
	sc.flush()

	film := captureOrchFilmstripOnConversationTab(t, sc, orchStreamEvents())
	node := chatViewportFromFilmstrip(t, film)
	rendered := node.Text
	filmStr := film.Render()

	assertConversationHasNoPerChunkLines(t, rendered, filmStr)

	if strings.Count(rendered, "coder thinking...") < 1 {
		t.Logf("Filmstrip:\n%s", filmStr)
		t.Fatalf("expected at least one 'coder thinking...' header, got:\n%s", rendered)
	}
	if !strings.Contains(rendered, "planning the design") {
		t.Logf("Filmstrip:\n%s", filmStr)
		t.Fatalf("expected accumulated thinking text, got:\n%s", rendered)
	}
	if !strings.Contains(rendered, "hello world") {
		t.Logf("Filmstrip:\n%s", filmStr)
		t.Fatalf("expected accumulated content text, got:\n%s", rendered)
	}
	if !strings.Contains(rendered, "$ ls") {
		t.Logf("Filmstrip:\n%s", filmStr)
		t.Fatalf("expected bash tool widget, got:\n%s", rendered)
	}
	assertChatAlwaysVisible(t, film)
}

func assertChatAlwaysVisible(t *testing.T, film *tui.Filmstrip) {
	t.Helper()
	for _, f := range film.Frames() {
		if f.Frame.FindNode("ChatViewport") == nil {
			t.Errorf("ChatViewport should be visible in every frame; missing in %s", f.Label)
		}
	}
}

// TestOrchestratorConversation_TwoAgentsConcurrentThinking asserts that two
// agents streaming thinking concurrently render chronological, non-interleaved
// tail segments (close-and-reopen on interleave) rather than mutating buried
// blocks mid-transcript (which triggers the compositor scrollback-reset storm)
// or emitting per-chunk log lines for un-interleaved runs. Interleaved agent A
// then B then A therefore yields A(a1) → B(b1) → A(a2), never one merged a1a2
// block edited underneath B's block.
func TestOrchestratorConversation_TwoAgentsConcurrentThinking(t *testing.T) {
	sc := newOrchViewScenario(t, 100, 30)
	sc.app.attachOrchView(newFakeOrchSource())
	sc.flush()

	events := []orchestrator.Event{
		{Type: orchestrator.EventRunStarted, Payload: map[string]any{"objective": "build it", "topology": "hub"}},
		{Type: orchestrator.EventAgentStarted, AgentID: "c-1", Role: "coder", Model: "gemma"},
		{Type: orchestrator.EventAgentStarted, AgentID: "r-1", Role: "reviewer", Model: "qwen"},
		{Type: orchestrator.EventAgentThinking, AgentID: "c-1", Role: "coder", Payload: map[string]any{"text": "a1"}},
		{Type: orchestrator.EventAgentThinking, AgentID: "r-1", Role: "reviewer", Payload: map[string]any{"text": "b1"}},
		{Type: orchestrator.EventAgentThinking, AgentID: "c-1", Role: "coder", Payload: map[string]any{"text": "a2"}},
		{Type: orchestrator.EventAgentThinking, AgentID: "r-1", Role: "reviewer", Payload: map[string]any{"text": "b2"}},
		{Type: orchestrator.EventAgentFinished, AgentID: "c-1", Role: "coder"},
		{Type: orchestrator.EventAgentFinished, AgentID: "r-1", Role: "reviewer"},
		{Type: orchestrator.EventRunFinished, Payload: map[string]any{"ok": true}},
	}
	film := captureOrchFilmstripOnConversationTab(t, sc, events)
	node := chatViewportFromFilmstrip(t, film)
	rendered := node.Text

	snap := sc.app.subs.chat.Snapshot()
	coderTexts := agentTextsByType(snap, "coder", tui.ConsoleThinkingBlock)
	reviewerTexts := agentTextsByType(snap, "reviewer", tui.ConsoleThinkingBlock)
	if !reflect.DeepEqual(coderTexts, []string{"a1", "a2"}) {
		t.Errorf("expected coder tail-rotated thinking segments [a1 a2], got %q\nFilmstrip:\n%s", coderTexts, film.Render())
	}
	if !reflect.DeepEqual(reviewerTexts, []string{"b1", "b2"}) {
		t.Errorf("expected reviewer tail-rotated thinking segments [b1 b2], got %q\nFilmstrip:\n%s", reviewerTexts, film.Render())
	}
	var order []string
	for _, d := range snap {
		if d.Type == tui.ConsoleThinkingBlock {
			order = append(order, d.Text)
		}
	}
	if !reflect.DeepEqual(order, []string{"a1", "b1", "a2", "b2"}) {
		t.Errorf("expected chronological append-only thinking order [a1 b1 a2 b2], got %q", order)
	}
	if strings.Count(rendered, "coder thinking...") != 2 || strings.Count(rendered, "reviewer thinking...") != 2 {
		t.Errorf("expected 2 distinct thinking headers per agent, got:\n%s", rendered)
	}
}

// TestOrchestratorConversation_ThinkingSeparatedByToolCall asserts that a tool
// call ends the previous thinking block and the post-tool thinking starts a
// fresh block, rather than being appended to the pre-tool thinking block.
func TestOrchestratorConversation_ThinkingSeparatedByToolCall(t *testing.T) {
	sc := newOrchViewScenario(t, 100, 30)
	sc.app.attachOrchView(newFakeOrchSource())
	sc.flush()

	events := []orchestrator.Event{
		{Type: orchestrator.EventRunStarted, Payload: map[string]any{"objective": "fix it", "topology": "hub"}},
		{Type: orchestrator.EventAgentStarted, AgentID: "c-1", Role: "coder", Model: "gemma"},
		{Type: orchestrator.EventAgentThinking, AgentID: "c-1", Role: "coder", Payload: map[string]any{"text": "before "}},
		{Type: orchestrator.EventAgentThinking, AgentID: "c-1", Role: "coder", Payload: map[string]any{"text": "tool"}},
		{Type: orchestrator.EventAgentToolCall, AgentID: "c-1", Role: "coder", Payload: map[string]any{"tool": "bash", "input": `{"command":"ls"}`, "call_id": "t1"}},
		{Type: orchestrator.EventAgentToolResult, AgentID: "c-1", Role: "coder", Payload: map[string]any{"call_id": "t1", "text": "ok", "ok": true}},
		{Type: orchestrator.EventAgentThinking, AgentID: "c-1", Role: "coder", Payload: map[string]any{"text": "after "}},
		{Type: orchestrator.EventAgentThinking, AgentID: "c-1", Role: "coder", Payload: map[string]any{"text": "tool"}},
		{Type: orchestrator.EventAgentFinished, AgentID: "c-1", Role: "coder"},
		{Type: orchestrator.EventRunFinished, Payload: map[string]any{"ok": true}},
	}
	film := captureOrchFilmstripOnConversationTab(t, sc, events)
	node := chatViewportFromFilmstrip(t, film)
	rendered := node.Text

	// Pre-tool and post-tool thinking should be in separate blocks.
	if strings.Count(rendered, "coder thinking...") < 2 {
		t.Logf("Filmstrip:\n%s", film.Render())
		t.Fatalf("expected two distinct thinking blocks, got:\n%s", rendered)
	}
	if !strings.Contains(rendered, "before tool") {
		t.Logf("Filmstrip:\n%s", film.Render())
		t.Fatalf("pre-tool thinking missing, got:\n%s", rendered)
	}
	if !strings.Contains(rendered, "after tool") {
		t.Logf("Filmstrip:\n%s", film.Render())
		t.Fatalf("post-tool thinking missing, got:\n%s", rendered)
	}
}
