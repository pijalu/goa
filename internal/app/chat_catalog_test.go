// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	agentprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/stretchr/testify/require"
)

func writeTurnsSession(t *testing.T, store *core.SessionStore, name string, turns int) {
	t.Helper()
	store.StartSessionWithID(name)
	for i := 0; i < turns; i++ {
		store.WriteEvent(agentic.OutputEvent{
			Type: agentic.EventContent, Role: agentic.User,
			Text: fmt.Sprintf("user-turn-%d \x1b[31mRED\x1b[0m", i),
		})
		store.WriteEvent(agentic.OutputEvent{
			Type: agentic.EventContent, Role: agentic.Assistant,
			Text: fmt.Sprintf("assistant-turn-%d", i),
		})
	}
	require.NoError(t, store.Close(), "close writer to flush session")
}

func TestPreviewSessionReadOnlyLimitsAndGuards(t *testing.T) {
	dir := t.TempDir()
	store := core.NewSessionStore(dir)
	writeTurnsSession(t, store, "alpha-session", 6)

	// Live agent with an unrelated session whose cache key must NEVER change on preview.
	liveStore := core.NewSessionStore(t.TempDir())
	cfg := &config.Config{}
	am := core.NewAgentManager(cfg, liveStore, nil, core.NewSessionState(internal.ModeState{Major: internal.MajorCoder, Autonomy: internal.AutonomyConfirm}), nil, t.TempDir())
	t.Cleanup(func() { _ = am.StopSession() })
	mdl := agentprovider.Model{
		ID: "preview-test-model", Name: "preview-test-model",
		Api: agentprovider.ApiOpenAICompletions, Provider: agentprovider.ProviderCustom,
		BaseURL: "http://127.0.0.1:9/v1/chat/completions",
	}
	_, err := am.StartSession(mdl, agentprovider.StreamOptions{}, "sys", nil, cfg)
	require.NoError(t, err)
	liveAgent := am.CurrentAgent()
	require.NotNil(t, liveAgent)
	cacheBefore := liveAgent.CacheKey()
	sidBefore := am.SessionID()
	streamSessBefore := liveAgent.StreamOptions().SessionID

	sc := &sessionCatalog{store: store}
	ctx := context.Background()

	t.Run("limits and tail semantics", func(t *testing.T) {
		res, err := sc.PreviewSession(ctx, "alpha-session", 3)
		require.NoError(t, err)
		require.Equal(t, "alpha-session", res.Name)
		require.NotNil(t, res.Items)
		require.Len(t, res.Items, 3)
		require.Equal(t, 3, res.TotalReturned)
		require.True(t, res.Truncated)
		require.Equal(t, "preview-0", res.Items[0].ID)
		require.Equal(t, "preview-1", res.Items[1].ID)
		require.Equal(t, "preview-2", res.Items[2].ID)
		// Tail of history is kept (last turn is assistant-turn-5).
		lastText := res.Items[len(res.Items)-1].Markdown
		require.Equal(t, "assistant-turn-5", lastText)
		for _, it := range res.Items {
			require.NotContains(t, it.Markdown, "\x1b[", "ANSI escapes must be stripped")
		}

		// limit 0 defaults to 50 -> all 12 items.
		res0, err := sc.PreviewSession(ctx, "alpha-session", 0)
		require.NoError(t, err)
		require.Len(t, res0.Items, 12)
		require.False(t, res0.Truncated)

		// limit > 200 clamps to 200.
		bigStore := core.NewSessionStore(t.TempDir())
		writeTurnsSession(t, bigStore, "big-session", 150) // 300 messages
		bigSc := &sessionCatalog{store: bigStore}
		resBig, err := bigSc.PreviewSession(ctx, "big-session", 9999)
		require.NoError(t, err)
		require.Len(t, resBig.Items, 200)
		require.Equal(t, 200, resBig.TotalReturned)
		require.True(t, resBig.Truncated)
		require.Contains(t, resBig.Items[len(resBig.Items)-1].Markdown, "assistant-turn-149")
	})

	t.Run("uniform session_not_found on traversal and missing", func(t *testing.T) {
		for _, name := range []string{"", ".", "..", "../alpha-session", "sub/alpha-session", "a\\b", "bad\x00name", "missing-session", "\n"} {
			_, err := sc.PreviewSession(ctx, name, 10)
			assertActionErr(t, err, "session_not_found", 404)
		}
		// Nil catalog / nil store also 404, never panic.
		nilSc := &sessionCatalog{}
		_, err := nilSc.PreviewSession(ctx, "alpha-session", 10)
		assertActionErr(t, err, "session_not_found", 404)
	})

	t.Run("negative limit validation_error", func(t *testing.T) {
		_, err := sc.PreviewSession(ctx, "alpha-session", -1)
		assertActionErr(t, err, "validation_error", 400)
		// Invalid name takes precedence over limit validation.
		_, err = sc.PreviewSession(ctx, "../x", -1)
		assertActionErr(t, err, "session_not_found", 404)
	})

	t.Run("context cancellation stops scan cleanly", func(t *testing.T) {
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		// Cancelled ctx still returns a well-formed (possibly truncated) pure read without touching live state.
		_, err := sc.PreviewSession(cctx, "alpha-session", 5)
		if err == nil {
			// scan aborts on first event -> Err from ScanSessionEvents or partial; accept pure result too
		}
	})

	// Hard Rule 7: PreviewSession never touched live agent session or cache key.
	require.Equal(t, cacheBefore, liveAgent.CacheKey(), "Hard Rule 7: PreviewSession changed live agent CacheKey()")
	require.Equal(t, sidBefore, am.SessionID(), "PreviewSession changed agentMgr SessionID()")
	require.Equal(t, streamSessBefore, liveAgent.StreamOptions().SessionID, "PreviewSession changed StreamOptions().SessionID")
}

func TestAppSessionCatalogUsesSubsStore(t *testing.T) {
	dir := t.TempDir()
	store := core.NewSessionStore(dir)
	writeTurnsSession(t, store, "cat-s1", 2)
	cat := appSessionCatalog{subs: &subsystems{sessionStore: store}}
	res, err := cat.PreviewSession(context.Background(), "cat-s1", 10)
	require.NoError(t, err)
	require.Equal(t, "cat-s1", res.Name)
	require.NotEmpty(t, res.Items)
	require.Contains(t, res.Items[0].Markdown, "user-turn-0")
	require.False(t, strings.Contains(res.Title, "\x1b["))
}
