// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic"
)

func TestSessionMetaRejectsUnsafeNames(t *testing.T) {
	dir := t.TempDir()
	ss := NewSessionStore(dir)
	sessionDir := filepath.Join(dir, "sessions")
	requireMkdir(t, sessionDir)

	// Valid session file on disk that naive traversal could reach.
	validLines := `{"Type":"content","Role":"user","Text":"secret prompt"}` + "\n" +
		`{"Type":"content","Role":"assistant","Text":"secret reply"}` + "\n"
	requireWriteFile(t, filepath.Join(sessionDir, "real.jsonl"), validLines)

	assertUnsafeSessionNamesRejected(t, ss)

	// Valid name returns true with ListSessions-identical fields.
	assertSessionMetaMatchesList(t, ss, "real")

	// Non-regular file (directory named *.jsonl) is rejected.
	requireMkdir(t, filepath.Join(sessionDir, "adir.jsonl"))
	if _, ok := ss.SessionMeta("adir"); ok {
		t.Fatal("SessionMeta accepted directory named adir.jsonl")
	}

	// Nil receiver safety.
	var nilSS *SessionStore
	if _, ok := nilSS.SessionMeta("real"); ok {
		t.Fatal("nil SessionStore SessionMeta returned true")
	}
}

// requireMkdir creates path (and parents), failing the test on error.
func requireMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// requireWriteFile writes body to path, failing the test on error.
func requireWriteFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// assertUnsafeSessionNamesRejected asserts every traversal-ish name is rejected.
func assertUnsafeSessionNamesRejected(t *testing.T, ss *SessionStore) {
	t.Helper()
	badNames := []string{
		"", ".", "..", "../real", "..\\real", "sub/real", `sub\real`, "/real",
		"real\n", "real\t", "real\x00", "re\x01al", "real\x7f", "./real",
		"real.jsonl/../real", "does-not-exist",
	}
	for _, name := range badNames {
		if info, ok := ss.SessionMeta(name); ok {
			t.Errorf("SessionMeta(%q) = %+v, true; want rejected", name, info)
		}
	}
}

// sessionMetaMismatch reports whether got diverges from want in any field
// SessionMeta must reproduce exactly like ListSessions.
func sessionMetaMismatch(got, want SessionInfo) bool {
	if got.Name != want.Name || got.EventCount != want.EventCount || got.TokenTotal != want.TokenTotal {
		return true
	}
	if got.FirstMessage != want.FirstMessage || got.HasModelTurn != want.HasModelTurn {
		return true
	}
	return !got.Date.Equal(want.Date)
}

// assertSessionMetaMatchesList asserts SessionMeta(name) is present and exactly
// matches the ListSessions entry for that session.
func assertSessionMetaMatchesList(t *testing.T, ss *SessionStore, name string) {
	t.Helper()
	got, ok := ss.SessionMeta(name)
	if !ok {
		t.Fatalf("SessionMeta(%s) = false, want true", name)
	}
	list, err := ss.ListSessions()
	if err != nil || len(list) != 1 {
		t.Fatalf("ListSessions = %+v err=%v", list, err)
	}
	if sessionMetaMismatch(got, list[0]) {
		t.Fatalf("SessionMeta = %+v, want match ListSessions %+v", got, list[0])
	}
}

// sessionMetaFixture holds a session store plus its on-disk sessions directory.
type sessionMetaFixture struct {
	t          *testing.T
	ss         *SessionStore
	sessionDir string
}

func newSessionMetaFixture(t *testing.T) *sessionMetaFixture {
	t.Helper()
	dir := t.TempDir()
	f := &sessionMetaFixture{t: t, ss: NewSessionStore(dir), sessionDir: filepath.Join(dir, "sessions")}
	requireMkdir(t, f.sessionDir)
	return f
}

// writeRaw writes a raw jsonl body under the sessions directory.
func (f *sessionMetaFixture) writeRaw(name, body string) {
	f.t.Helper()
	requireWriteFile(f.t, filepath.Join(f.sessionDir, name+".jsonl"), body)
}

// seedSessionMetaBodies writes the fixture session bodies used by the meta test.
func seedSessionMetaBodies(f *sessionMetaFixture) {
	f.t.Helper()
	// Full turn: hasConversation + hasModelTurn + tokens.
	f.writeRaw("full",
		`{"Type":"content","Role":"user","Text":"first question"}`+"\n"+
			`{"Type":"token_stats","timings":{"prompt_n":10,"predicted_n":5}}`+"\n"+
			`{"Type":"content","Role":"assistant","Text":"answer"}`+"\n")
	// User-only: hasConversation true, hasModelTurn false -> still in ListSessions.
	f.writeRaw("user-only",
		`{"Type":"content","Role":"user","Text":"only user msg"}`+"\n")
	// Stats-only: hasConversation false -> excluded from both ListSessions and SessionMeta.
	f.writeRaw("stats-only",
		`{"Type":"token_stats","timings":{"prompt_n":4,"predicted_n":1}}`+"\n"+
			`{"Type":"end"}`+"\n")
	// Empty file -> excluded.
	f.writeRaw("empty-file", "")
	// Non-jsonl file -> ignored by ListSessions; stem "notes" maps to notes.jsonl which doesn't exist.
	requireWriteFile(f.t, filepath.Join(f.sessionDir, "notes.txt"), "ignore")
}

// assertSessionMetaMatchesListed asserts SessionMeta agrees with the already
// listed entry for each name.
func assertSessionMetaMatchesListed(t *testing.T, ss *SessionStore, byName map[string]SessionInfo, names ...string) {
	t.Helper()
	for _, name := range names {
		got, ok := ss.SessionMeta(name)
		if !ok {
			t.Fatalf("SessionMeta(%q) = false, want true", name)
		}
		want := byName[name]
		if sessionMetaMismatch(got, want) {
			t.Errorf("SessionMeta(%q) = %+v, ListSessions has %+v", name, got, want)
		}
	}
}

// assertSessionMetaListedFields checks the parsed fields of the listed sessions.
func assertSessionMetaListedFields(t *testing.T, byName map[string]SessionInfo) {
	t.Helper()
	if got := byName["full"]; got.EventCount != 3 || got.TokenTotal != 15 || !got.HasModelTurn || got.FirstMessage != "first question" {
		t.Errorf("unexpected full fields: %+v", got)
	}
	if got := byName["user-only"]; got.HasModelTurn {
		t.Errorf("user-only HasModelTurn = true, want false")
	}
}

// assertSessionMetaExcluded asserts names absent from ListSessions are rejected.
func assertSessionMetaExcluded(t *testing.T, ss *SessionStore, names ...string) {
	t.Helper()
	for _, name := range names {
		if info, ok := ss.SessionMeta(name); ok {
			t.Errorf("SessionMeta(%q) = %+v, true; want excluded like ListSessions", name, info)
		}
	}
}

// assertLiveSessionMeta checks a freshly written live session matches after Close.
func assertLiveSessionMeta(t *testing.T) {
	t.Helper()
	ss2 := NewSessionStore(t.TempDir())
	id := ss2.StartSession()
	ss2.WriteEvent(agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.User, Text: "live hello"})
	ss2.WriteEvent(agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.Assistant, Text: "live hi"})
	if err := ss2.Close(); err != nil {
		t.Fatal(err)
	}
	_ = time.Now()
	if meta, ok := ss2.SessionMeta(id); !ok || meta.Name != id || meta.FirstMessage != "live hello" || !meta.HasModelTurn {
		t.Fatalf("live session SessionMeta(%q) = %+v, %v", id, meta, ok)
	}
}

func TestSessionMetaMatchesListSessionsFilteringAndFields(t *testing.T) {
	f := newSessionMetaFixture(t)
	seedSessionMetaBodies(f)

	list, err := f.ss.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions err: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("ListSessions len = %d, want 2 (full, user-only)", len(list))
	}

	byName := map[string]SessionInfo{}
	for _, info := range list {
		byName[info.Name] = info
	}
	assertSessionMetaMatchesListed(t, f.ss, byName, "full", "user-only")
	assertSessionMetaListedFields(t, byName)
	assertSessionMetaExcluded(t, f.ss, "stats-only", "empty-file", "notes")

	// Dot-prefixed stem (legal filename inside sessions dir) still roundtrips ListSessions.
	f.writeRaw(".dot-name", `{"Type":"content","Role":"user","Text":"dot file"}`+"\n")
	if _, ok := f.ss.SessionMeta(".dot-name"); !ok {
		t.Error("SessionMeta rejected legitimate .dot-name stem present in sessions dir")
	}

	// Live session via StartSession + WriteEvent also matches after Close.
	assertLiveSessionMeta(t)
}
