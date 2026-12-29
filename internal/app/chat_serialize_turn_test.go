// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"testing"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
	"github.com/stretchr/testify/require"
)

// TestItemForEntryAssignsStableTurnIDs walks all semantic item kinds through
// provenance assignment: a live turn tags user, thinking, tool, and assistant
// with one stable ID; a later turn does not rewrite earlier IDs; restored
// history stays ungrouped (empty turn ID); and a new live turn after restore
// tags only newly created messages.
func TestItemForEntryAssignsStableTurnIDs(t *testing.T) {
	tap := newChatTap(nil, nil, nil, newChatFixedClock())
	tap.activeTurnID = "t1"
	pctx := &projectionCtx{
		tap:          tap,
		nowMS:        1000,
		activeTurnID: "t1",
		providerID:   "prov",
		modelID:      "model",
	}

	entries := []tui.EntrySnapshot{
		{Data: tui.MessageData{ID: 10, Type: tui.ConsoleUserMessage, Text: "question"}},
		{Data: tui.MessageData{ID: 11, Type: tui.ConsoleThinkingBlock, Text: "reasoning"}},
		{Data: tui.MessageData{ID: 12, Type: tui.ConsoleToolCall, Text: "tool"}, RawKind: "tool", RawSummary: tui.ToolSnapshot{
			ToolCallID: "call-1", Name: "bash", Status: "running", ArgsText: "{}",
		}},
		{Data: tui.MessageData{ID: 13, Type: tui.ConsoleAssistantMessage, Text: "answer"}},
	}
	items := projectEntriesForTest(t, pctx, entries)
	for _, it := range items {
		require.Equal(t, "t1", it.TurnID, "item %s kind %s must belong to first turn", it.ID, it.Kind)
	}

	// The first snapshot is now the baseline for new-message provenance.
	tap.prevOrder = []string{"10", "11", "12", "13"}
	tap.activeTurnID = "t2"
	pctx.activeTurnID = "t2"
	next := projectEntriesForTest(t, pctx, []tui.EntrySnapshot{
		{Data: tui.MessageData{ID: 14, Type: tui.ConsoleUserMessage, Text: "second question"}},
		{Data: tui.MessageData{ID: 15, Type: tui.ConsoleAssistantMessage, Text: "second answer"}},
	})
	require.Equal(t, "t2", next[0].TurnID)
	require.Equal(t, "t2", next[1].TurnID)

	// A previously mapped ID keeps its original turn.
	again := projectEntriesForTest(t, pctx, entries[:1])
	require.Equal(t, "t1", again[0].TurnID)

	// Restored history has no persisted turn metadata: it must stay ungrouped.
	tap.resetSessionScopedMaps()
	tap.activeTurnID = ""
	pctx.activeTurnID = ""
	tap.prevOrder = []string{"10", "11", "12", "13", "14", "15"}
	restored := projectEntriesForTest(t, pctx, entries)
	for _, it := range restored {
		require.Empty(t, it.TurnID, "restored legacy item %s must not be grouped", it.ID)
	}

	// A new turn after restore may tag only its own new entries, never history.
	tap.activeTurnID = "t3"
	pctx.activeTurnID = "t3"
	afterRestore := projectEntriesForTest(t, pctx, []tui.EntrySnapshot{
		entries[0],
		{Data: tui.MessageData{ID: 16, Type: tui.ConsoleUserMessage, Text: "third question"}},
		{Data: tui.MessageData{ID: 17, Type: tui.ConsoleAssistantMessage, Text: "third answer"}},
	})
	require.Empty(t, afterRestore[0].TurnID, "historical entry must not be absorbed into the new turn")
	require.Equal(t, "t3", afterRestore[1].TurnID)
	require.Equal(t, "t3", afterRestore[2].TurnID)
}

func projectEntriesForTest(t *testing.T, pctx *projectionCtx, entries []tui.EntrySnapshot) []chat.ChatItem {
	t.Helper()
	out := make([]chat.ChatItem, 0, len(entries))
	for _, es := range entries {
		it, ok := pctx.itemForEntry(es)
		require.True(t, ok, "entry %d did not project", es.Data.ID)
		out = append(out, it)
	}
	return out
}

// TestProjectionPropagatesLiveThinkingStreaming drives the real app stream
// handlers. Active reasoning and answer blocks report streaming while their
// segment is live; ending the turn settles both. Thinking keeps its turn tag.
func TestProjectionPropagatesLiveThinkingStreaming(t *testing.T) {
	sc := newUIScenario(t, 120, 30)
	sc.engine.ApplySync(func() { sc.chat.AddUserMessage("question") })

	sc.apply(stateDelta(agentic.StateThinking, "plan"))
	tap := newChatTap(sc.app, chatSyncRunner{}, chat.NewProjector(newChatFixedClock()), newChatFixedClock())
	tap.activeTurnID = "t_live"
	items, _ := projectConversationEntries(sc.app, tap)
	require.Len(t, items, 2)
	require.Equal(t, "user", items[0].Kind)
	require.Equal(t, "t_live", items[0].TurnID)
	require.Equal(t, "thinking", items[1].Kind)
	require.Equal(t, "t_live", items[1].TurnID)
	require.True(t, items[1].Streaming, "active reasoning must propagate streaming state")

	sc.apply(stateDelta(agentic.StateContent, "answer"))
	items, _ = projectConversationEntries(sc.app, tap)
	thinking, answer := findKinds(items, "thinking", "assistant")
	require.NotNil(t, thinking)
	require.NotNil(t, answer)
	require.True(t, thinking.Streaming, "reasoning in the active segment remains live")
	require.True(t, answer.Streaming, "active answer must propagate streaming state")
	require.Equal(t, "t_live", answer.TurnID)

	sc.apply(&agentic.OutputEvent{Type: agentic.EventEnd})
	items, _ = projectConversationEntries(sc.app, tap)
	thinking, answer = findKinds(items, "thinking", "assistant")
	require.NotNil(t, thinking)
	require.NotNil(t, answer)
	require.False(t, thinking.Streaming, "finished turn must settle thinking")
	require.False(t, answer.Streaming, "finished turn must settle assistant")
	require.Equal(t, "t_live", thinking.TurnID)
	require.Equal(t, "t_live", answer.TurnID)
}

func findKinds(items []chat.ChatItem, a, b string) (first, second *chat.ChatItem) {
	for i := range items {
		switch items[i].Kind {
		case a:
			first = &items[i]
		case b:
			second = &items[i]
		}
	}
	return first, second
}
