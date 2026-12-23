// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/tui"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

func newSteeringViewScenario(t *testing.T, w, h int) (*orchViewScenario, *core.SessionStore) {
	t.Helper()
	sc := newOrchViewScenario(t, w, h)
	sc.app.subs.steeringChrome = tui.NewSteeringChrome()
	sc.engine.AddChild(sc.app.subs.steeringChrome)

	store := core.NewSessionStore(t.TempDir())
	store.StartSession()
	sc.app.subs.sessionStore = store
	t.Cleanup(func() { _ = store.Close() })

	sc.app.attachOrchView(newFakeOrchSource())
	sc.flush()
	return sc, store
}

func TestHandleOrchViewEvent_SteeringDrainedClearsBubbleAndRendersOnce(t *testing.T) {
	t.Run("matching_bubble_removed_chat_and_session_written_once", testSteeringDrainedMatchingBubbleOnce)
	t.Run("unmatched_text_keeps_other_bubbles_and_still_renders", testSteeringDrainedUnmatchedKeepsBubbles)
	t.Run("translate_and_log_mapping", testTranslateSteeringDrainedEventFields)
}

func testSteeringDrainedMatchingBubbleOnce(t *testing.T) {
	sc, store := newSteeringViewScenario(t, 120, 40)
	chrome := sc.app.subs.steeringChrome
	chrome.Add("focus on docs")
	chrome.Add("focus on github")

	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentStarted, AgentID: "o-1", Role: "orchestrator", Model: "m"})
	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentMessage, AgentID: "o-1", Role: "orchestrator",
		Payload: map[string]any{"text": "Working on repo. "}})
	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentSteered, AgentID: "o-1", Role: "orchestrator",
		Payload: map[string]any{"text": "focus on github", "from": "user"}})

	// EvAgentSteered is the enqueue notification (drives title/stats), not a chat
	// line: it must neither render into ChatViewport nor clear pending bubbles.
	if n := strings.Count(orchChatText(t, sc), "focus on github"); n != 0 {
		t.Fatalf("EvAgentSteered rendered %d chat occurrences of steering text, want 0 (render on drain only)", n)
	}
	if got := chrome.Messages(); len(got) != 2 {
		t.Fatalf("steering bubbles after EvAgentSteered = %v, want both still pending", got)
	}

	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentSteeringDrained, AgentID: "o-1", Role: "orchestrator",
		Payload: map[string]any{"text": "focus on github"}})

	if got := chrome.Messages(); !reflect.DeepEqual(got, []string{"focus on docs"}) {
		t.Fatalf("chrome.Messages() after drain of second item = %v, want [focus on docs] (must remove MATCHING, not oldest)", got)
	}
	assertChatTextCounts(t, sc, map[string]int{"focus on github": 1, "focus on docs": 0})
	if strings.Contains(strings.Join(chrome.Render(120), ""), "focus on github") {
		t.Errorf("SteeringChrome render still shows drained bubble text")
	}
	assertSteeringUserLineInSnapshot(t, sc.chat.Snapshot(), "focus on github")

	applySteeringDrainedDirect(sc, "o-1", "orchestrator", "focus on docs")
	if chrome.HasPending() || len(chrome.Render(120)) != 0 {
		t.Errorf("chrome still pending after last matching bubble drained: msgs=%v rows=%d", chrome.Messages(), len(chrome.Render(120)))
	}

	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentMessage, AgentID: "o-1", Role: "orchestrator",
		Payload: map[string]any{"text": "After steering reply."}})
	applyOrch(t, sc, orchestrator.Event{Type: orchestrator.EventAgentFinished, AgentID: "o-1", Role: "orchestrator",
		Payload: map[string]any{"outcome": "ok", "text": "Working on repo. After steering reply."}})

	assertChatTextCounts(t, sc, map[string]int{"Working on repo.": 1, "After steering reply.": 1, "focus on github": 1, "focus on docs": 1})
	assertSnapshotOrder(t, sc.chat.Snapshot(), "Working on repo.", "focus on github", "After steering reply.")

	sessionID := store.SessionID()
	if err := store.Close(); err != nil {
		t.Fatalf("store.Close: %v", err)
	}
	assertSessionPersistedSteeringOnce(t, store, sessionID, "focus on github")
	assertSessionPersistedSteeringOnce(t, store, sessionID, "focus on docs")
}

func testSteeringDrainedUnmatchedKeepsBubbles(t *testing.T) {
	sc, _ := newSteeringViewScenario(t, 120, 40)
	chrome := sc.app.subs.steeringChrome
	chrome.Add("bubble for another target")

	applySteeringDrainedDirect(sc, "o-1", "orchestrator", "slash-steered text with no bubble")

	if got := chrome.Messages(); !reflect.DeepEqual(got, []string{"bubble for another target"}) {
		t.Errorf("unmatched drain removed wrong bubble: chrome.Messages() = %v, want [bubble for another target]", got)
	}
	assertChatTextCount(t, sc, "slash-steered text with no bubble", 1)
}

func testTranslateSteeringDrainedEventFields(t *testing.T) {
	ne, ok := translateOrchEvent(orchestrator.Event{
		Type:    orchestrator.EventAgentSteeringDrained,
		AgentID: "e-7", Role: "executor",
		Payload: map[string]any{"text": "verify tests"},
	})
	if !ok {
		t.Fatal("translateOrchEvent returned ok=false for EventAgentSteeringDrained")
	}
	if ne.Kind != orchpanel.EvAgentSteeringDrained || ne.AgentID != "e-7" || ne.Role != "executor" || ne.Text != "verify tests" {
		t.Errorf("translated view event = %+v, want kind=%s id=e-7 role=executor text=%q",
			ne, orchpanel.EvAgentSteeringDrained, "verify tests")
	}
	logLine := orchLogText(ne)
	if !strings.Contains(logLine, "verify tests") {
		t.Errorf("orchLogText for EvAgentSteeringDrained = %q, want it to include steering text once for session log", logLine)
	}
	if n := strings.Count(logLine, "verify tests"); n != 1 {
		t.Errorf("orchLogText repeats steering text %d times, want 1", n)
	}

	steeredNE, ok := translateOrchEvent(orchestrator.Event{
		Type: orchestrator.EventAgentSteered, AgentID: "e-7", Role: "executor",
		Payload: map[string]any{"text": "verify tests"},
	})
	if !ok {
		t.Fatal("translateOrchEvent returned ok=false for EventAgentSteered")
	}
	if got := orchLogText(steeredNE); got != "" {
		t.Errorf("orchLogText for EvAgentSteered = %q, want empty (steer enqueue must not double-log in session)", got)
	}
}

func applySteeringDrainedDirect(sc *orchViewScenario, agentID, role, text string) {
	sc.engine.ApplySync(func() {
		sc.app.handleOrchViewEvent(orchpanel.AgentViewEvent{
			Kind:    orchpanel.EvAgentSteeringDrained,
			AgentID: agentID,
			Role:    role,
			Text:    text,
		})
	})
}

func assertChatTextCount(t *testing.T, sc *orchViewScenario, substr string, want int) {
	t.Helper()
	assertChatTextCounts(t, sc, map[string]int{substr: want})
}

func assertChatTextCounts(t *testing.T, sc *orchViewScenario, wants map[string]int) {
	t.Helper()
	got := orchChatText(t, sc)
	for substr, want := range wants {
		if n := strings.Count(got, substr); n != want {
			t.Errorf("ChatViewport contains %q %d times, want %d:\n%s", substr, n, want, got)
		}
	}
}

func assertSteeringUserLineInSnapshot(t *testing.T, snap []tui.MessageData, substr string) {
	t.Helper()
	userCount, otherCount := 0, 0
	for _, m := range snap {
		if !strings.Contains(m.Text, substr) {
			continue
		}
		if m.Type == tui.ConsoleUserMessage {
			userCount++
		} else {
			otherCount++
		}
	}
	if userCount != 1 || otherCount != 0 {
		t.Errorf("chat snapshot has %d user entries and %d non-user entries containing %q, want 1 user and 0 non-user",
			userCount, otherCount, substr)
	}
}

func assertSnapshotOrder(t *testing.T, snap []tui.MessageData, firstSubstr, midSubstr, lastSubstr string) {
	t.Helper()
	i1 := firstIndexContaining(snap, firstSubstr)
	i2 := firstIndexContaining(snap, midSubstr)
	i3 := firstIndexContaining(snap, lastSubstr)
	if i1 < 0 || i2 < 0 || i3 < 0 || !(i1 < i2 && i2 < i3) {
		t.Errorf("chat snapshot order want %q < %q < %q, got indices %d, %d, %d (snap=%+v)",
			firstSubstr, midSubstr, lastSubstr, i1, i2, i3, snap)
	}
}

func firstIndexContaining(snap []tui.MessageData, substr string) int {
	for i, m := range snap {
		if strings.Contains(m.Text, substr) {
			return i
		}
	}
	return -1
}

func assertSessionPersistedSteeringOnce(t *testing.T, store *core.SessionStore, sessionID, text string) {
	t.Helper()
	events, err := store.LoadSession(sessionID)
	if err != nil {
		t.Fatalf("LoadSession(%q): %v", sessionID, err)
	}
	total := 0
	for _, ev := range events {
		total += strings.Count(ev.Text, text)
	}
	if total != 1 {
		t.Errorf("session JSONL contains %q %d times across %d events, want exactly 1", text, total, len(events))
	}
	for _, m := range agentic.EventsToHistory(events) {
		if strings.Contains(m.Content, text) {
			t.Errorf("persisted steering line %q leaked into main agent EventsToHistory (would poison restored model context)", text)
		}
	}
}
