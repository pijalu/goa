// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/stretchr/testify/require"
)

func sessionJSONLine(t *testing.T, ev agentic.OutputEvent) string {
	t.Helper()
	b, err := json.Marshal(ev)
	require.NoError(t, err)
	return string(b)
}

func writeRawSessionFile(t *testing.T, rootDir, name string, mtime time.Time, lines ...string) string {
	t.Helper()
	sdir := filepath.Join(rootDir, "sessions")
	require.NoError(t, os.MkdirAll(sdir, 0o755))
	path := filepath.Join(sdir, name+".jsonl")
	content := ""
	if len(lines) > 0 {
		content = strings.Join(lines, "\n") + "\n"
	}
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	require.NoError(t, os.Chtimes(path, mtime, mtime))
	return path
}

func userTextLine(t *testing.T, text string) string {
	t.Helper()
	return sessionJSONLine(t, agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.User, Text: text})
}

func assistantTextLine(t *testing.T, text string) string {
	t.Helper()
	return sessionJSONLine(t, agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.Assistant, Text: text})
}

func TestSessionStoreLatestSession_NoRestorableSessionTable(t *testing.T) {
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	cases := []struct {
		name    string
		wantErr bool
		setup   func(t *testing.T, root string)
	}{
		{name: "missing sessions dir", setup: func(*testing.T, string) {}},
		{
			name: "only empty and non-conversation sessions",
			setup: func(t *testing.T, root string) {
				writeRawSessionFile(t, root, "100_empty", base.Add(10*time.Minute))
				writeRawSessionFile(t, root, "200_system_only", base.Add(20*time.Minute),
					sessionJSONLine(t, agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.System, Text: "banner"}),
					sessionJSONLine(t, ModelSelectedMarker(ModelMarkerSourceStart, "p", "m")),
					"{not valid json",
				)
				writeRawSessionFile(t, root, "300_newer_empty", base.Add(30*time.Minute))
			},
		},
		{
			name:    "sessions path is a regular file not a directory",
			wantErr: true,
			setup: func(t *testing.T, root string) {
				require.NoError(t, os.WriteFile(filepath.Join(root, "sessions"), []byte("file"), 0o644))
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.setup(t, root)
			info, ok, err := NewSessionStore(root).LatestSession()
			if tc.wantErr {
				require.Error(t, err)
				require.False(t, ok)
				return
			}
			require.NoError(t, err)
			require.False(t, ok)
			require.Equal(t, SessionInfo{}, info)
		})
	}
}

func seedLatestOrderingNoise(t *testing.T, root string, future time.Time) {
	t.Helper()
	sdir := filepath.Join(root, "sessions")
	nonJSON := filepath.Join(sdir, "notes.txt")
	require.NoError(t, os.WriteFile(nonJSON, []byte("not a session"), 0o644))
	require.NoError(t, os.Chtimes(nonJSON, future, future))

	subdir := filepath.Join(sdir, "dir-session.jsonl")
	require.NoError(t, os.MkdirAll(subdir, 0o755))
	require.NoError(t, os.Chtimes(subdir, future, future))

	// Broken symlinks have no regular target and must be skipped.
	require.NoError(t, os.Symlink(filepath.Join(sdir, "does-not-exist.jsonl"), filepath.Join(sdir, "broken-link.jsonl")))
}

func TestSessionStoreLatestSession_OrderingFilteringAndTieBreak(t *testing.T) {
	root := t.TempDir()
	store := NewSessionStore(root)
	base := time.Now().Add(-2 * time.Hour).Truncate(time.Second)

	writeRawSessionFile(t, root, "old", base, userTextLine(t, "older question"), assistantTextLine(t, "older answer"))
	// Newest non-empty session is user-only (e.g. last run errored before reply):
	// still the last conversation to resume.
	latestTime := base.Add(30 * time.Minute)
	writeRawSessionFile(t, root, "latest-user-only", latestTime, userTextLine(t, "latest unfinished question"))
	// Newer startup sessions without conversation content must not hide it.
	writeRawSessionFile(t, root, "newest-empty-startup", base.Add(50*time.Minute))
	writeRawSessionFile(t, root, "newest-marker-only", base.Add(55*time.Minute),
		sessionJSONLine(t, ModelSelectedMarker(ModelMarkerSourceStart, "p", "m")))
	seedLatestOrderingNoise(t, root, base.Add(90*time.Minute))

	info, ok, err := store.LatestSession()
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "latest-user-only", info.Name)
	require.Equal(t, "latest unfinished question", info.FirstMessage)
	require.False(t, info.HasModelTurn)
	require.True(t, info.Date.Equal(latestTime))

	// Tie-break on identical ModTime: higher name wins, matching ListSessions.
	tieTime := base.Add(60 * time.Minute)
	writeRawSessionFile(t, root, "tie-a", tieTime, userTextLine(t, "tie a"), assistantTextLine(t, "a"))
	writeRawSessionFile(t, root, "tie-b", tieTime, userTextLine(t, "tie b"), assistantTextLine(t, "b"))

	info, ok, err = store.LatestSession()
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "tie-b", info.Name)

	// Metadata fields match ListSessions for the same session.
	listed, err := store.ListSessions()
	require.NoError(t, err)
	require.NotEmpty(t, listed)
	require.Equal(t, listed[0], info)
}

func TestSessionStoreLatestSession_SymlinkMatchesListSessions(t *testing.T) {
	root := t.TempDir()
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeRawSessionFile(t, root, "regular-old", base, userTextLine(t, "target question"), assistantTextLine(t, "target answer"))
	require.NoError(t, os.Symlink(
		filepath.Join(root, "sessions", "regular-old.jsonl"),
		filepath.Join(root, "sessions", "symlink-alias.jsonl"),
	))
	require.NoError(t, os.Symlink(
		filepath.Join(root, "sessions", "missing-target.jsonl"),
		filepath.Join(root, "sessions", "broken-alias.jsonl"),
	))

	listed, err := NewSessionStore(root).ListSessions()
	require.NoError(t, err)
	require.NotEmpty(t, listed)
	info, ok, err := NewSessionStore(root).LatestSession()
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, listed[0], info)
}

func TestSessionStoreLatestSession_ProjectScopedAndNilSafe(t *testing.T) {
	var nilStore *SessionStore
	_, ok, err := nilStore.LatestSession()
	require.NoError(t, err)
	require.False(t, ok)

	baseDir := t.TempDir()
	projA := filepath.Join(baseDir, "a", ".goa")
	projB := filepath.Join(baseDir, "b", ".goa")
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeRawSessionFile(t, projA, "a-session", base, userTextLine(t, "project A prompt"), assistantTextLine(t, "A"))
	writeRawSessionFile(t, projB, "b-session", base.Add(30*time.Minute), userTextLine(t, "project B prompt"), assistantTextLine(t, "B"))

	infoA, ok, err := NewSessionStore(projA).LatestSession()
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "a-session", infoA.Name)

	infoB, ok, err := NewSessionStore(projB).LatestSession()
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "b-session", infoB.Name)
}
