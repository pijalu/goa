// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
	"github.com/stretchr/testify/require"
)

func TestChatTapActiveGateAndSeedFull(t *testing.T) {
	dir := t.TempDir()
	subs := testSubsystems()
	subs.projectDir = dir
	am, store, _ := newChatTestAgentManager(t, dir)
	subs.agentMgr = am
	subs.sessionStore = store
	store.StartSessionWithID("tap-s1")
	subs.registry = core.NewCommandRegistry()

	msgID := subs.chat.AddUserMessageMeta("seeded user message", nil)
	app := &App{subs: subs}
	proj := chat.NewProjector(newChatFixedClock())
	// Inline runner WITHOUT seedFullOnLoop starts no ticker: safe to drive manually.
	tap := newChatTap(app, chatSyncRunner{}, proj, newChatFixedClock())
	t.Cleanup(tap.close)
	app.chatTap = tap

	// Inert before seedFullOnLoop: no hooks emit anything.
	seqBefore := proj.CutSeq()
	tap.afterChatBatch()
	tap.afterAgentBatch([]event.AgentEvent{{}})
	tap.afterFooterBatch()
	tap.afterControl()
	tap.afterCommandBoundary()
	tap.flushOnLoop()
	tap.flushTickOnLoop()
	require.Equal(t, seqBefore, proj.CutSeq(), "inactive chatTap must emit zero ops")
	require.Empty(t, proj.Snapshot().Items)

	// Seed full baseline directly (test disables ticker afterwards immediately).
	seedNoTicker(t, tap)
	require.True(t, tap.active)
	require.False(t, tap.closed.Load())

	snap := proj.Snapshot()
	require.Len(t, snap.Items, 1)
	require.Equal(t, strconv.Itoa(msgID), snap.Items[0].ID)
	require.Equal(t, "user", snap.Items[0].Kind)
	require.Equal(t, "seeded user message", snap.Items[0].Markdown)
	require.NotNil(t, snap.Steering)
	require.NotNil(t, snap.Followups)
	require.NotNil(t, snap.ThinkingLevels)
	require.Equal(t, "tap-s1", tap.lastSessionID)

	// After seed, appending user message produces message.upsert on flush.
	seqAfterSeed := proj.CutSeq()
	subID := subs.chat.AddUserMessageMeta("second message", map[string]string{"goa_client_request_id": "crid-42"})
	tap.afterChatBatch()
	require.Greater(t, proj.CutSeq(), seqAfterSeed, "active tap must emit ops on chat change")
	snap = proj.Snapshot()
	require.Len(t, snap.Items, 2)
	require.Equal(t, "crid-42", snap.Items[1].ClientRequestID)
	require.Equal(t, strconv.Itoa(subID), snap.Items[1].ID)

	// /clear -> history.reset reason "clear" and empty snapshot items.
	subs.chat.Clear()
	tap.flushOnLoop()
	snap = proj.Snapshot()
	require.Empty(t, snap.Items, "after clear flush projector items empty")
}

// seedNoTicker seeds tap state through seedFullOnLoop logic without starting a
// background ticker when runner is inline. We call seedFullOnLoop only with real
// loop runner; here emulate the non-ticker seed steps explicitly.
func seedNoTicker(t *testing.T, tap *chatTap) {
	t.Helper()
	tap.resetSessionScopedMaps()
	items, _ := projectConversationEntries(tap.app, tap)
	tap.proj.ResetHistoryWithOutputs(items, "restore", tap.fullOutputsForTools(items))
	tap.seedNonItemMirrorsOnLoop(items)
	tap.recordProjectedState(items)
	tap.lastSessionID = tap.app.liveSessionID()
	tap.turnBusy = tap.app.subs.agentMgr != nil && tap.app.subs.agentMgr.IsBusy()
	tap.active = true
}

func TestChatTapSeedFullOnLoopRealLoop(t *testing.T) {
	dir := t.TempDir()
	subs := testSubsystems()
	subs.projectDir = dir
	am, store, _ := newChatTestAgentManager(t, dir)
	subs.agentMgr = am
	subs.sessionStore = store
	store.StartSessionWithID("real-seed-s")
	eng := newChatTestLoopEngine(t)
	subs.tuiEngine = eng
	app := &App{subs: subs}
	runner := &appCommandRunner{engineFn: func() *tui.TUI { return eng }}
	proj := chat.NewProjector(nil)
	tap := newChatTap(app, runner, proj, nil)
	defer tap.close()

	subs.chat.AddUserMessageMeta("hello loop", nil)
	eng.ApplySync(func() {
		require.NoError(t, tap.seedFullOnLoop())
		require.True(t, tap.active)
	})
	require.NotEmpty(t, proj.Snapshot().Items)
	// Rotation seed on loop has non-nil slices and consistent session.
	var seed chat.RotationSeed
	eng.ApplySync(func() { seed = tap.rotationSeedOnLoop() })
	require.NotNil(t, seed.Items)
	require.NotNil(t, seed.Steering)
	require.NotNil(t, seed.ThinkingLevels)
}

func TestChatTapDiffItemsAndToolLatch(t *testing.T) {
	tap := newChatTap(nil, nil, chat.NewProjector(nil), newChatFixedClock())
	defer tap.close()

	t.Run("message.append UTF-16 from offset", func(t *testing.T) {
		prev := chat.ChatItem{ID: "10", Kind: "assistant", Markdown: "Hi 🚀"}
		next := chat.ChatItem{ID: "10", Kind: "assistant", Markdown: "Hi 🚀 world"}
		tap.prevItems = map[string]chat.ChatItem{"10": prev}
		tap.prevOrder = []string{"10"}

		res := tap.diffItems([]chat.ChatItem{next})
		require.Len(t, res.ops, 1)
		require.Equal(t, chat.OpMessageAppend, res.ops[0].Op)
		var d struct {
			ItemID string `json:"item_id"`
			Field  string `json:"field"`
			From   int    `json:"from"`
			Text   string `json:"text"`
		}
		require.NoError(t, json.Unmarshal(res.ops[0].Data, &d))
		require.Equal(t, "10", d.ItemID)
		require.Equal(t, "markdown", d.Field)
		require.Equal(t, 5, d.From, "UTF-16 code units of 'Hi 🚀' = 3 + 2 = 5 (not bytes=7)")
		require.Equal(t, " world", d.Text)

		// Non-prefix rewrite -> message.upsert, never append.
		rew := chat.ChatItem{ID: "10", Kind: "assistant", Markdown: "Hi ✨"}
		res = tap.diffItems([]chat.ChatItem{rew})
		require.Len(t, res.ops, 1)
		require.Equal(t, chat.OpMessageUpsert, res.ops[0].Op)
	})

	t.Run("tool.append prefix growth and truncation latch", func(t *testing.T) {
		mkTool := func(out string, trunc bool, total int) chat.ChatItem {
			return chat.ChatItem{ID: "20", Kind: "tool", Tool: &chat.ToolItem{
				ToolCallID: "call-1", Name: "bash", Status: "running", Args: "{}", Output: out,
				OutputTruncated: trunc, OutputTotalBytes: total,
			}}
		}
		// Untruncated prefix growth -> tool.append output.
		prev := mkTool("abc", false, 0)
		tap.prevItems = map[string]chat.ChatItem{"20": prev}
		tap.prevOrder = []string{"20"}
		tap.toolFullOutputs["20"] = "abcde"
		tap.toolLatched = map[string]bool{}

		res := tap.diffItems([]chat.ChatItem{mkTool("abcde", false, 0)})
		require.Len(t, res.ops, 1)
		require.Equal(t, chat.OpToolAppend, res.ops[0].Op)
		var d struct {
			ToolCallID string `json:"tool_call_id"`
			Field      string `json:"field"`
			From       int    `json:"from"`
			Text       string `json:"text"`
		}
		require.NoError(t, json.Unmarshal(res.ops[0].Data, &d))
		require.Equal(t, "call-1", d.ToolCallID)
		require.Equal(t, "output", d.Field)
		require.Equal(t, 3, d.From)
		require.Equal(t, "de", d.Text)

		// Crossing into >32 KiB latches -> upsert with OutputTruncated and full output side map.
		big := strings.Repeat("x", chat.ToolInlineOutputBytes+128)
		tap.toolFullOutputs["20"] = big
		nextBig := mkTool(big, false, 0)
		res = tap.diffItems([]chat.ChatItem{nextBig})
		require.Len(t, res.ops, 1)
		require.Equal(t, chat.OpMessageUpsert, res.ops[0].Op, "crossing into truncation emits one tool.upsert")
		require.Equal(t, big, res.fullOuts["20"], "full uncapped output carried to projector side map")
		var ups struct {
			Item chat.ChatItem `json:"item"`
		}
		require.NoError(t, json.Unmarshal(res.ops[0].Data, &ups))
		require.True(t, ups.Item.Tool.OutputTruncated)
		require.Equal(t, len(big), ups.Item.Tool.OutputTotalBytes)
		require.LessOrEqual(t, len(ups.Item.Tool.Output), chat.ToolInlineOutputBytes)

		// Feed upserted inline item into prevItems (simulating recordProjectedState).
		tap.prevItems["20"] = ups.Item
		// Byte-only growth on latched tool emits ZERO wire ops; only quietFull side-map update.
		big2 := big + strings.Repeat("y", 64)
		tap.toolFullOutputs["20"] = big2
		res = tap.diffItems([]chat.ChatItem{mkTool(big2, true, len(big2))})
		require.Empty(t, res.ops, "byte-only growth on latched tool must emit zero wire ops")
		require.Equal(t, big2, res.quietFull["20"])
	})

	t.Run("tail removal vs non-tail removal history.reset reason", func(t *testing.T) {
		tap.prevItems = map[string]chat.ChatItem{
			"1": {ID: "1", Kind: "user", Markdown: "a"},
			"2": {ID: "2", Kind: "assistant", Markdown: "b"},
			"3": {ID: "3", Kind: "user", Markdown: "c"},
		}
		tap.prevOrder = []string{"1", "2", "3"}

		// Tail removal -> message.remove, no reset.
		res := tap.diffItems([]chat.ChatItem{tap.prevItems["1"], tap.prevItems["2"]})
		require.False(t, tap.needsHistoryReset([]chat.ChatItem{tap.prevItems["1"], tap.prevItems["2"]}))
		require.Len(t, res.ops, 1)
		require.Equal(t, chat.OpMessageRemove, res.ops[0].Op)

		// Pure prefix cut (survivors are previous IDs only) -> reset reason "truncate".
		surviving := []chat.ChatItem{tap.prevItems["2"], tap.prevItems["3"]}
		require.True(t, tap.needsHistoryReset(surviving))
		require.Equal(t, "truncate", resetReasonForItems(tap.prevOrder, surviving))

		// Middle removal of previous IDs only -> also "truncate".
		middleCut := []chat.ChatItem{tap.prevItems["1"], tap.prevItems["3"]}
		require.True(t, tap.needsHistoryReset(middleCut))
		require.Equal(t, "truncate", resetReasonForItems(tap.prevOrder, middleCut))

		// Compaction summary replacement (new summary ID + surviving tail) -> "compact".
		compacted := []chat.ChatItem{
			{ID: "sum-1", Kind: "system", Markdown: "summary"},
			tap.prevItems["2"], tap.prevItems["3"],
		}
		require.True(t, tap.needsHistoryReset(compacted))
		require.Equal(t, "compact", resetReasonForItems(tap.prevOrder, compacted))

		// Empty -> clear.
		require.True(t, tap.needsHistoryReset(nil))
		require.Equal(t, "clear", resetReasonForItems(tap.prevOrder, nil))

		// Reorder of survivors -> reset.
		reord := []chat.ChatItem{tap.prevItems["2"], tap.prevItems["1"], tap.prevItems["3"]}
		require.True(t, tap.needsHistoryReset(reord))
	})

	t.Run("turn.finished status ok vs cancelled", func(t *testing.T) {
		tap.activeTurnID = "t_12345678_1"
		tap.lastTurnCancelled = false
		op := tap.turnFinishedOp()
		require.Equal(t, chat.OpTurnFinished, op.Op)
		require.Contains(t, string(op.Data), `"status":"ok"`)

		tap.lastTurnCancelled = true
		op = tap.turnFinishedOp()
		require.Contains(t, string(op.Data), `"status":"cancelled"`)
	})
}
