// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	agentprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
	"github.com/stretchr/testify/require"
)

func newSessionCmdRig(t *testing.T, initialSID string) (*App, *chatAppRuntime, *core.AgentManager, *core.SessionStore, string) {
	t.Helper()
	dir := t.TempDir()
	subs := testSubsystems()
	subs.projectDir = dir
	am, store, cfg := newChatTestAgentManager(t, dir)
	subs.agentMgr = am
	subs.sessionStore = store

	// Start real agent session so CurrentAgent() exists and has a CacheKey().
	mdl := agentprovider.Model{
		ID: "restore-test-model", Name: "restore-test-model",
		Api: agentprovider.ApiOpenAICompletions, Provider: agentprovider.ProviderCustom,
		BaseURL: "http://127.0.0.1:9/v1/chat/completions",
	}
	_, err := am.StartSession(mdl, agentprovider.StreamOptions{}, "sys", nil, cfg)
	require.NoError(t, err, "StartSession")

	reg := core.NewCommandRegistry()
	require.NoError(t, reg.Register(&commands.SessionCommand{}))
	subs.registry = reg
	subs.cmdRouter = core.NewCommandRouter(reg, nil)

	app, rt := newChatRTTestApp(t, subs)
	store.StartSessionWithID(initialSID)
	subs.inputEditor = tui.NewEditor()
	subs.inputEditor.SetTUI(subs.tuiEngine)
	subs.tuiEngine.ApplySync(func() {
		subs.tuiEngine.AddChild(subs.chat)
		subs.tuiEngine.AddChild(subs.inputEditor)
	})
	return app, rt, am, store, dir
}

func waitForCommandIdle(t *testing.T, rt *chatAppRuntime) {
	t.Helper()
	require.Eventually(t, func() bool {
		busy := true
		rt.runner.ApplySync(func() { busy = rt.app.isCommandBusy() })
		return !busy
	}, 5*time.Second, 5*time.Millisecond, "async session command never finished (commandBusy stuck true)")
}

func sessionRotatedFromEnvelope(t *testing.T, e chat.Envelope) chat.SessionRotatedData {
	t.Helper()
	require.Equal(t, chat.TypeSessionRotated, e.T)
	var sd chat.SessionRotatedData
	require.NoError(t, json.Unmarshal(e.Data, &sd))
	return sd
}

func TestLoadSessionRestoresDifferentNameWithCacheKeyRotation(t *testing.T) {
	_, rt, am, store, dir := newSessionCmdRig(t, "orig-live-sid")
	writeOtherSessionFile(t, dir, "saved-alpha", "RESTORED_MARKER_ALPHA")

	agent := am.CurrentAgent()
	require.NotNil(t, agent)
	cacheBefore := agent.CacheKey()
	require.NotEmpty(t, cacheBefore)
	epochBefore := rt.proj.CurrentEpoch()

	ts := newChatSSEServer(t, rt.chatServer())
	st := openChatSSEStream(t, ts, validChatTestCID(401))

	liveSID := store.SessionID()
	ctx := ctxWithResultSink()
	require.NoError(t, rt.actions.LoadSession(ctx, chat.SessionLoadRequest{
		Name: "saved-alpha", Confirm: true, ExpectedSessionID: liveSID,
	}))
	require.Equal(t, true, actionResultMap(t, ctx)["accepted"])

	env := nextSSEEnvelope(t, st, func(e chat.Envelope) bool { return e.T == chat.TypeSessionRotated }, 4*time.Second)
	sd := sessionRotatedFromEnvelope(t, env)
	require.Equal(t, "restore", sd.Reason, "session.rotated reason")
	require.Equal(t, "saved-alpha", sd.NewSessionID)
	require.NotEqual(t, epochBefore, sd.NewEpoch, "restore must produce a fresh epoch")

	waitForCommandIdle(t, rt)

	require.Equal(t, "saved-alpha", store.SessionID(), "store SessionID must switch to restored name")
	require.Equal(t, "saved-alpha", agent.StreamOptions().SessionID)
	cacheAfter := agent.CacheKey()
	require.NotEqual(t, cacheBefore, cacheAfter, "Hard Rule 7: restore must rotate agent cache key")

	require.Eventually(t, func() bool {
		snap := rt.proj.Snapshot()
		for _, it := range snap.Items {
			if strings.Contains(it.Markdown, "RESTORED_MARKER_ALPHA") {
				return true
			}
		}
		return false
	}, 3*time.Second, 10*time.Millisecond, "projector snapshot must contain restored transcript items")
}

func TestLoadSessionSameSessionNameStillRotatesEpochAndCacheKey(t *testing.T) {
	_, rt, am, store, dir := newSessionCmdRig(t, "same-restore-sid")
	writeOtherSessionFile(t, dir, "same-restore-sid", "SAME_NAME_RESTORE_MARKER")

	agent := am.CurrentAgent()
	require.NotNil(t, agent)
	cacheBefore := agent.CacheKey()
	epochBefore := rt.proj.CurrentEpoch()
	liveSID := store.SessionID()
	require.Equal(t, "same-restore-sid", liveSID)

	ts := newChatSSEServer(t, rt.chatServer())
	st := openChatSSEStream(t, ts, validChatTestCID(402))

	require.NoError(t, rt.actions.LoadSession(ctxWithResultSink(), chat.SessionLoadRequest{
		Name: "same-restore-sid", Confirm: true, ExpectedSessionID: liveSID,
	}))

	env := nextSSEEnvelope(t, st, func(e chat.Envelope) bool { return e.T == chat.TypeSessionRotated }, 2*time.Second)
	sd := sessionRotatedFromEnvelope(t, env)
	require.Equal(t, "restore", sd.Reason)
	require.Equal(t, "same-restore-sid", sd.NewSessionID)
	require.NotEqual(t, epochBefore, sd.NewEpoch, "same-name restore must still rotate epoch (spec §20)")

	waitForCommandIdle(t, rt)

	require.Equal(t, "same-restore-sid", agent.StreamOptions().SessionID)
	require.NotEqual(t, cacheBefore, agent.CacheKey(), "Hard Rule 7: same-name restore SetHistory must rotate cacheGeneration")
}

func TestNewSessionRotatesOnceAndCancelsPendingBrokerPrompts(t *testing.T) {
	_, rt, _, store, _ := newSessionCmdRig(t, "before-new-sid")
	liveSID := store.SessionID()

	// Open a pending session-scoped confirm via presenter and capture callback value.
	cbCount := make(chan string, 4)
	rt.presenter.Confirm(context.Background(), ConfirmOptions{
		Title: "Delete?", AllowCancel: true, Options: confirmOptionsFromPairs("yes", "Yes", "no", "No"),
	}, func(val string) {
		cbCount <- val
	})
	pending := rt.broker.Pending()
	require.Len(t, pending, 1, "confirm modal must be pending before NewSession")

	epochBefore := rt.proj.CurrentEpoch()
	ts := newChatSSEServer(t, rt.chatServer())
	st := openChatSSEStream(t, ts, validChatTestCID(403))

	ctx := ctxWithResultSink()
	require.NoError(t, rt.actions.NewSession(ctx, chat.SessionNewRequest{Confirm: true, ExpectedSessionID: liveSID}))
	require.Equal(t, true, actionResultMap(t, ctx)["rotated"])

	env := nextSSEEnvelope(t, st, func(e chat.Envelope) bool { return e.T == chat.TypeSessionRotated }, 3*time.Second)
	sd := sessionRotatedFromEnvelope(t, env)
	require.Equal(t, "new", sd.Reason)
	require.NotEqual(t, epochBefore, sd.NewEpoch)

	// Pending interaction must be cleared and confirm callback fail-closed once.
	require.Eventually(t, func() bool { return len(rt.broker.Pending()) == 0 }, 2*time.Second, 5*time.Millisecond)
	select {
	case val := <-cbCount:
		require.Equal(t, "", val, "session_changed cancel must deliver fail-closed value to confirm callback")
	case <-time.After(2 * time.Second):
		t.Fatal("confirm callback never received fail-closed value on NewSession")
	}

	waitForCommandIdle(t, rt)
	// Drain broker/user callback follow-ups then verify no second session.rotated
	// was emitted after the first rotation (no double-rotation).
	emitSSEBarrier(t, rt.proj, "new-post-rot")
	// Track epoch changes via Projector CurrentEpoch staying at sd.NewEpoch.
	require.Equal(t, sd.NewEpoch, rt.proj.CurrentEpoch(), "NewSession must rotate epoch exactly once (no second epoch bump)")
	_ = sseOpsUntilNotice(t, st, "new-post-rot")
}

func confirmOptionsFromPairs(pairs ...string) (out []tui.ConfirmOption) {
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, tui.ConfirmOption{ID: pairs[i], Label: pairs[i+1]})
	}
	return out
}

// TestPhase5NeverCallsResetConversationID is a static source guard for Hard Rule 7.
func TestPhase5NeverCallsResetConversationID(t *testing.T) {
	files, err := filepath.Glob("chat_*.go")
	require.NoError(t, err)
	extra := []string{
		"app_chat.go", "webui_chat.go", "prompter.go", "interaction_coordinator.go",
		"interaction_coordinator_dual.go", "tui_selector_policy.go", "app.go", "submithandler.go",
	}
	files = append(files, extra...)
	seen := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		if _, err := os.Stat(f); err != nil {
			continue
		}
		raw, err := os.ReadFile(f)
		require.NoError(t, err)
		require.NotContains(t, string(raw), ".ResetConversationID(", "Hard Rule 7 violation in %s: ResetConversationID must never be called on restore/preview", f)
		seen++
	}
	require.GreaterOrEqual(t, seen, 15, "source guard must inspect the Phase 5 files")
}
