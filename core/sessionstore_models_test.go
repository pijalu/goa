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

	// Session A: two distinct models, one repeated, plus a malformed marker
	// (no model) that must be ignored.
	ss.StartSession()
	ss.WriteEvent(agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.User, Text: "A prompt"})
	ss.WriteEvent(ModelSelectedMarker(ModelMarkerSourceStart, "zai", "glm-4.5-flash"))
	ss.WriteEvent(agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.Assistant, Text: "A reply"})
	ss.WriteEvent(ModelSelectedMarker(ModelMarkerSourceSwitch, "opencode-go", "deepseek-v4-1-flash"))
	ss.WriteEvent(ModelSelectedMarker(ModelMarkerSourceSwitch, "zai", "glm-4.5-flash"))
	ss.WriteEvent(agentic.OutputEvent{Type: agentic.EventProgress, Metadata: map[string]string{
		"event": ModelSelectedEventKey, "provider": "zai", "model": "",
	}})
	nameA := ss.SessionID()
	if err := ss.Close(); err != nil {
		t.Fatalf("Close session A: %v", err)
	}

	// Session B: legacy file with no marker at all.
	ss.StartSession()
	ss.WriteEvent(agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.User, Text: "B prompt"})
	ss.WriteEvent(agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.Assistant, Text: "B reply"})
	nameB := ss.SessionID()
	if err := ss.Close(); err != nil {
		t.Fatalf("Close session B: %v", err)
	}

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

	gotA := byFirst["A prompt"]
	if len(gotA.Models) != 2 || gotA.Models[0] != "glm-4.5-flash" || gotA.Models[1] != "deepseek-v4-1-flash" {
		t.Errorf("session A models = %v, want [glm-4.5-flash deepseek-v4-1-flash]", gotA.Models)
	}
	if gotB := byFirst["B prompt"]; len(gotB.Models) != 0 {
		t.Errorf("marker-less session reported models %v, want none", gotB.Models)
	}

	meta, ok := ss.SessionMeta(nameA)
	if !ok {
		t.Fatalf("SessionMeta(%q) not found", nameA)
	}
	if len(meta.Models) != 2 || meta.Models[0] != "glm-4.5-flash" || meta.Models[1] != "deepseek-v4-1-flash" {
		t.Errorf("SessionMeta models = %v, want [glm-4.5-flash deepseek-v4-1-flash]", meta.Models)
	}
	if metaB, ok := ss.SessionMeta(nameB); !ok || len(metaB.Models) != 0 {
		t.Errorf("SessionMeta(%q) = %v, %v; want no models", nameB, metaB.Models, ok)
	}
}
