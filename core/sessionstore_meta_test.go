// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic"
)

func writeSessionJSONL(t *testing.T, path string, events []agentic.OutputEvent) {
	t.Helper()
	var b strings.Builder
	for _, ev := range events {
		b.WriteString(fmt.Sprintf(`{"Type":%q,"Role":%q,"Text":%s}`, ev.Type, string(ev.Role), jsonStringForTest(ev.Text)))
		if ev.Timings != nil {
			b.WriteString("")
		}
		b.WriteString("\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func jsonStringForTest(s string) string {
	return fmt.Sprintf("%q", s)
}

func TestSessionMetaRejectsUnsafeNames(t *testing.T) {
	dir := t.TempDir()
	ss := NewSessionStore(dir)
	sessionDir := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Valid session file on disk that naive traversal could reach.
	validLines := `{"Type":"content","Role":"user","Text":"secret prompt"}` + "\n" +
		`{"Type":"content","Role":"assistant","Text":"secret reply"}` + "\n"
	if err := os.WriteFile(filepath.Join(sessionDir, "real.jsonl"), []byte(validLines), 0o644); err != nil {
		t.Fatal(err)
	}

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

	// Valid name returns true with ListSessions-identical fields.
	got, ok := ss.SessionMeta("real")
	if !ok {
		t.Fatal("SessionMeta(real) = false, want true")
	}
	list, err := ss.ListSessions()
	if err != nil || len(list) != 1 {
		t.Fatalf("ListSessions = %+v err=%v", list, err)
	}
	want := list[0]
	if got.Name != want.Name || got.EventCount != want.EventCount || got.TokenTotal != want.TokenTotal ||
		got.FirstMessage != want.FirstMessage || got.HasModelTurn != want.HasModelTurn || !got.Date.Equal(want.Date) {
		t.Fatalf("SessionMeta = %+v, want match ListSessions %+v", got, want)
	}

	// Non-regular file (directory named *.jsonl) is rejected.
	if err := os.Mkdir(filepath.Join(sessionDir, "adir.jsonl"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, ok := ss.SessionMeta("adir"); ok {
		t.Fatal("SessionMeta accepted directory named adir.jsonl")
	}

	// Nil receiver safety.
	var nilSS *SessionStore
	if _, ok := nilSS.SessionMeta("real"); ok {
		t.Fatal("nil SessionStore SessionMeta returned true")
	}
}

func TestSessionMetaMatchesListSessionsFilteringAndFields(t *testing.T) {
	dir := t.TempDir()
	ss := NewSessionStore(dir)
	sessionDir := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatal(err)
	}

	writeRaw := func(name, body string) {
		p := filepath.Join(sessionDir, name+".jsonl")
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Full turn: hasConversation + hasModelTurn + tokens.
	writeRaw("full",
		`{"Type":"content","Role":"user","Text":"first question"}`+"\n"+
			`{"Type":"token_stats","timings":{"prompt_n":10,"predicted_n":5}}`+"\n"+
			`{"Type":"content","Role":"assistant","Text":"answer"}`+"\n")
	// User-only: hasConversation true, hasModelTurn false -> still in ListSessions.
	writeRaw("user-only",
		`{"Type":"content","Role":"user","Text":"only user msg"}`+"\n")
	// Stats-only: hasConversation false -> excluded from both ListSessions and SessionMeta.
	writeRaw("stats-only",
		`{"Type":"token_stats","timings":{"prompt_n":4,"predicted_n":1}}`+"\n"+
			`{"Type":"end"}`+"\n")
	// Empty file -> excluded.
	writeRaw("empty-file", "")
	// Non-jsonl file -> ignored by ListSessions; stem "notes" maps to notes.jsonl which doesn't exist.
	if err := os.WriteFile(filepath.Join(sessionDir, "notes.txt"), []byte("ignore"), 0o644); err != nil {
		t.Fatal(err)
	}

	list, err := ss.ListSessions()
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
	for _, name := range []string{"full", "user-only"} {
		got, ok := ss.SessionMeta(name)
		if !ok {
			t.Fatalf("SessionMeta(%q) = false, want true", name)
		}
		want := byName[name]
		if got.Name != want.Name || got.EventCount != want.EventCount || got.TokenTotal != want.TokenTotal ||
			got.FirstMessage != want.FirstMessage || got.HasModelTurn != want.HasModelTurn || !got.Date.Equal(want.Date) {
			t.Errorf("SessionMeta(%q) = %+v, ListSessions has %+v", name, got, want)
		}
	}
	if got := byName["full"]; got.EventCount != 3 || got.TokenTotal != 15 || !got.HasModelTurn || got.FirstMessage != "first question" {
		t.Errorf("unexpected full fields: %+v", got)
	}
	if got := byName["user-only"]; got.HasModelTurn {
		t.Errorf("user-only HasModelTurn = true, want false")
	}

	for _, name := range []string{"stats-only", "empty-file", "notes"} {
		if info, ok := ss.SessionMeta(name); ok {
			t.Errorf("SessionMeta(%q) = %+v, true; want excluded like ListSessions", name, info)
		}
	}

	// Dot-prefixed stem (legal filename inside sessions dir) still roundtrips ListSessions.
	writeRaw(".dot-name", `{"Type":"content","Role":"user","Text":"dot file"}`+"\n")
	if _, ok := ss.SessionMeta(".dot-name"); !ok {
		t.Error("SessionMeta rejected legitimate .dot-name stem present in sessions dir")
	}

	// Live session via StartSession + WriteEvent also matches after Close.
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
