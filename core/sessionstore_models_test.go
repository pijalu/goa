// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"testing"

	"github.com/pijalu/goa/internal/agentic"
)

// TestSessionListingCarriesModelsFromMarkers proves a session listing names the
// models a session ran on: the model_selected persistence markers written by
// the model binding (session_model.go) are folded into SessionInfo.Models in
// first-use order, deduplicated, with legacy marker-less sessions reporting no
// models (bugs.md item 12 — the sidebar tooltip needs the model list).
func TestSessionListingCarriesModelsFromMarkers(t *testing.T) {
	dir, cleanup := setupTestSession(t)
	defer cleanup()

	ss := NewSessionStore(dir)
	nameA := writeMarkerSession(t, ss)
	nameB := writeMarkerlessSession(t, ss)

	sessions, err := ss.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 2 {
		t.Fatalf("expected 2 listed sessions, got %d", len(sessions))
	}

	byFirst := make(map[string]SessionInfo, len(sessions))
	for _, s := range sessions {
		byFirst[s.FirstMessage] = s
	}

	wantModels := []string{"glm-4.5-flash", "deepseek-v4-1-flash"}
	assertModelList(t, byFirst["A prompt"].Models, wantModels, "session A models")
	assertModelList(t, byFirst["B prompt"].Models, nil, "marker-less session models")

	metaA, okA := ss.SessionMeta(nameA)
	if !okA {
		t.Fatalf("SessionMeta(%q) not found", nameA)
	}
	assertModelList(t, metaA.Models, wantModels, "SessionMeta models")

	metaB, okB := ss.SessionMeta(nameB)
	if !okB {
		t.Fatalf("SessionMeta(%q) not found", nameB)
	}
	assertModelList(t, metaB.Models, nil, "SessionMeta marker-less models")
}

// writeMarkerSession records a session carrying two distinct models, one
// repeated, plus a malformed marker (no model) that must be ignored.
func writeMarkerSession(t *testing.T, ss *SessionStore) string {
	t.Helper()
	ss.StartSession()
	ss.WriteEvent(agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.User, Text: "A prompt"})
	ss.WriteEvent(ModelSelectedMarker(ModelMarkerSourceStart, "zai", "glm-4.5-flash"))
	ss.WriteEvent(agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.Assistant, Text: "A reply"})
	ss.WriteEvent(ModelSelectedMarker(ModelMarkerSourceSwitch, "opencode-go", "deepseek-v4-1-flash"))
	ss.WriteEvent(ModelSelectedMarker(ModelMarkerSourceSwitch, "zai", "glm-4.5-flash"))
	ss.WriteEvent(agentic.OutputEvent{Type: agentic.EventProgress, Metadata: map[string]string{
		"event": ModelSelectedEventKey, "provider": "zai", "model": "",
	}})
	name := ss.SessionID()
	if err := ss.Close(); err != nil {
		t.Fatalf("Close session A: %v", err)
	}
	return name
}

// writeMarkerlessSession records a legacy session file with no marker at all.
func writeMarkerlessSession(t *testing.T, ss *SessionStore) string {
	t.Helper()
	ss.StartSession()
	ss.WriteEvent(agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.User, Text: "B prompt"})
	ss.WriteEvent(agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.Assistant, Text: "B reply"})
	name := ss.SessionID()
	if err := ss.Close(); err != nil {
		t.Fatalf("Close session B: %v", err)
	}
	return name
}

// assertModelList compares a folded model list in first-use order.
func assertModelList(t *testing.T, got, want []string, what string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s = %v, want %v", what, got, want)
		return
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s = %v, want %v", what, got, want)
			return
		}
	}
}
