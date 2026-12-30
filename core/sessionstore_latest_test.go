// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic"
)

func sessionJSONLine(t *testing.T, ev agentic.OutputEvent) string {
	t.Helper()
	b, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	return string(b)
}

func writeRawSessionFile(t *testing.T, rootDir, name string, mtime time.Time, lines ...string) string {
	t.Helper()
	sdir := filepath.Join(rootDir, "sessions")
	if err := os.MkdirAll(sdir, 0o755); err != nil {
		t.Fatalf("mkdir sessions dir: %v", err)
	}
	path := filepath.Join(sdir, name+".jsonl")
	content := ""
	if len(lines) > 0 {
		content = strings.Join(lines, "\n") + "\n"
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatalf("chtimes %s: %v", path, err)
	}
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
		name  string
		setup func(t *testing.T, root string)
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
			name: "sessions path is a regular file not a directory",
			setup: func(t *testing.T, root string) {
				if err := os.MkdirAll(root, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "sessions"), []byte("file"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.setup(t, root)
			info, ok, err := NewSessionStore(root).LatestSession()
			if tc.name == "sessions path is a regular file not a directory" {
				if err == nil || ok {
					t.Fatalf("LatestSession: ok=%v err=%v, want error", ok, err)
				}
				return
			}
			if err != nil || ok || !reflect.DeepEqual(info, SessionInfo{}) {
				t.Fatalf("LatestSession: info=%+v ok=%v err=%v, want zero/false/nil", info, ok, err)
			}
		})
	}
}

func TestSessionStoreLatestSession_OrderingFilteringAndTieBreak(t *testing.T) {
	root := t.TempDir()
	store := NewSessionStore(root)
	base := time.Now().Add(-2 * time.Hour).Truncate(time.Second)

	writeRawSessionFile(t, root, "old", base,
		userTextLine(t, "older question"),
		assistantTextLine(t, "older answer"),
	)
	// Newest by ModTime among non-empty sessions, even though it has no model turn yet
	// (e.g. last run errored before the reply — still the last conversation to resume).
	writeRawSessionFile(t, root, "latest-user-only", base.Add(30*time.Minute),
		userTextLine(t, "latest unfinished question"),
	)
	// Newer empty sessions (created on subsequent startups that never got input) must not win.
	writeRawSessionFile(t, root, "newest-empty-startup", base.Add(50*time.Minute))
	writeRawSessionFile(t, root, "newest-marker-only", base.Add(55*time.Minute),
		sessionJSONLine(t, ModelSelectedMarker(ModelMarkerSourceStart, "p", "m")),
	)

	// Non-.jsonl sibling with highest mtime must be ignored.
	nonJSON := filepath.Join(root, "sessions", "notes.txt")
	if err := os.WriteFile(nonJSON, []byte("not a session"), 0o644); err != nil {
		t.Fatal(err)
	}
	future := base.Add(90 * time.Minute)
	_ = os.Chtimes(nonJSON, future, future)

	// A directory named like a session must be skipped.
	subdir := filepath.Join(root, "sessions", "dir-session.jsonl")
	if err := os.MkdirAll(subdir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(subdir, future, future)

	// A symlink pointing at the old session must not be treated as a regular session file.
	linkPath := filepath.Join(root, "sessions", "symlink-newest.jsonl")
	if err := os.Symlink(filepath.Join(root, "sessions", "old.jsonl"), linkPath); err != nil {
		t.Logf("symlink unavailable (%v), skipping symlink assertion", err)
	}

	info, ok, err := store.LatestSession()
	if err != nil || !ok {
		t.Fatalf("LatestSession: ok=%v err=%v, want found", ok, err)
	}
	if info.Name != "latest-user-only" {
		t.Fatalf("LatestSession.Name = %q, want latest-user-only", info.Name)
	}
	if info.FirstMessage != "latest unfinished question" || !strings.Contains(info.FirstMessage, "unfinished") {
		t.Errorf("FirstMessage = %q", info.FirstMessage)
	}
	if info.HasModelTurn {
		t.Errorf("HasModelTurn = true, want false for user-only session")
	}
	if !info.Date.Equal(base.Add(30 * time.Minute)) {
		t.Errorf("Date = %v, want mtime %v", info.Date, base.Add(30*time.Minute))
	}

	// Tie-break on identical ModTime: higher name wins, matching ListSessions.
	tieTime := base.Add(60 * time.Minute)
	writeRawSessionFile(t, root, "tie-a", tieTime, userTextLine(t, "tie a"), assistantTextLine(t, "a"))
	writeRawSessionFile(t, root, "tie-b", tieTime, userTextLine(t, "tie b"), assistantTextLine(t, "b"))

	info, ok, err = store.LatestSession()
	if err != nil || !ok || info.Name != "tie-b" {
		t.Fatalf("tie-break LatestSession = %+v ok=%v err=%v, want tie-b", info, ok, err)
	}

	// Metadata must match ListSessions' newest non-empty entry for the same name.
	listed, err := store.ListSessions()
	if err != nil || len(listed) == 0 {
		t.Fatalf("ListSessions: len=%d err=%v", len(listed), err)
	}
	var want SessionInfo
	for _, s := range listed {
		if s.Name == info.Name {
			want = s
			break
		}
	}
	if info.Name != want.Name || info.EventCount != want.EventCount || info.TokenTotal != want.TokenTotal ||
		info.FirstMessage != want.FirstMessage || info.HasModelTurn != want.HasModelTurn || !info.Date.Equal(want.Date) {
		t.Errorf("LatestSession %+v does not match ListSessions entry %+v", info, want)
	}
}

func TestSessionStoreLatestSession_ProjectScopedAndNilSafe(t *testing.T) {
	var nilStore *SessionStore
	if _, ok, err := nilStore.LatestSession(); err != nil || ok {
		t.Fatalf("nil store LatestSession: ok=%v err=%v, want false/nil", ok, err)
	}

	baseDir := t.TempDir()
	projA := filepath.Join(baseDir, "a", ".goa")
	projB := filepath.Join(baseDir, "b", ".goa")
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeRawSessionFile(t, projA, "a-session", base, userTextLine(t, "project A prompt"), assistantTextLine(t, "A"))
	writeRawSessionFile(t, projB, "b-session", base.Add(30*time.Minute), userTextLine(t, "project B prompt"), assistantTextLine(t, "B"))

	infoA, ok, err := NewSessionStore(projA).LatestSession()
	if err != nil || !ok || infoA.Name != "a-session" {
		t.Fatalf("project A LatestSession = %q ok=%v err=%v, want a-session", infoA.Name, ok, err)
	}
	infoB, ok, err := NewSessionStore(projB).LatestSession()
	if err != nil || !ok || infoB.Name != "b-session" {
		t.Fatalf("project B LatestSession = %q ok=%v err=%v, want b-session", infoB.Name, ok, err)
	}
}

func TestSessionStoreLatestSession_SessionsPathNotDirErrors(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Replace sessions dir with a regular file so os.ReadDir fails with ENOTDIR.
	sessionsPath := filepath.Join(root, "sessions")
	if err := os.Remove(sessionsPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sessionsPath, []byte("blocking file"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, ok, err := NewSessionStore(root).LatestSession()
	if err == nil || ok {
		t.Fatalf("LatestSession with non-directory sessions path: ok=%v err=%v, want error", ok, err)
	}
}
