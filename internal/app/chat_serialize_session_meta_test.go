// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/webui/chat"
)

// TestSessionEntryMetaCarriesModelsAndPreview proves the published sidebar
// session row carries what the UI needs: the stripped conversation preview and
// the model list the session ran on (bugs.md item 12 — the hover tooltip names
// the models, so the row payload must transport them).
func TestSessionEntryMetaCarriesModelsAndPreview(t *testing.T) {
	t.Parallel()
	date := time.UnixMilli(1798371000000)
	info := core.SessionInfo{
		Name:         "1798371000_abc123",
		Date:         date,
		EventCount:   42,
		TokenTotal:   12345,
		FirstMessage: "\x1b[1mexplain cache forensics\x1b[0m",
		HasModelTurn: true,
		Models:       []string{"deepseek-v4-1-flash", "glm-4.5-flash"},
	}

	meta := sessionEntryMetaFromInfo(info, "1798371000_abc123")
	if meta.FirstMessage != "explain cache forensics" {
		t.Errorf("FirstMessage = %q, want the ANSI-stripped preview", meta.FirstMessage)
	}
	if len(meta.Models) != 2 || meta.Models[0] != "deepseek-v4-1-flash" || meta.Models[1] != "glm-4.5-flash" {
		t.Errorf("Models = %v, want [deepseek-v4-1-flash glm-4.5-flash]", meta.Models)
	}
	if !meta.Active {
		t.Error("Active = false, want true for the active session name")
	}

	// The row payload must serialize the model list for the client, and the
	// live slice must not alias the store's.
	info.Models[0] = "mutated"
	if meta.Models[0] != "deepseek-v4-1-flash" {
		t.Errorf("meta.Models aliases the core slice: %v", meta.Models)
	}
	raw, err := json.Marshal(sessionEntryMetaFromInfo(info, "other"))
	if err != nil {
		t.Fatalf("marshal session entry: %v", err)
	}
	if !strings.Contains(string(raw), `"models":["mutated","glm-4.5-flash"]`) {
		t.Errorf("serialized row missing models: %s", raw)
	}

	// Sessions with no models keep the field out of the payload.
	bare, err := json.Marshal(sessionEntryMetaFromInfo(core.SessionInfo{Name: "s"}, "s"))
	if err != nil {
		t.Fatalf("marshal bare session entry: %v", err)
	}
	if strings.Contains(string(bare), `"models"`) {
		t.Errorf("empty model list must be omitted: %s", bare)
	}
}

// TestSessionMetaEqualComparesModels proves the sessions.changed emit gate sees
// a model-list change as a real change (it cannot use slices.Equal on a struct
// carrying a slice) and treats identical rows as unchanged.
func TestSessionMetaEqualComparesModels(t *testing.T) {
	t.Parallel()
	base := chat.SessionEntryMeta{
		Name:         "s1",
		DateMS:       1000,
		EventCount:   5,
		TokenTotal:   99,
		FirstMessage: "hello",
		Models:       []string{"a", "b"},
		HasModelTurn: true,
		Active:       true,
	}
	same := base
	same.Models = []string{"a", "b"}
	if !sessionMetaEqual(base, same) {
		t.Error("identical rows must compare equal")
	}

	diffModels := base
	diffModels.Models = []string{"a", "c"}
	if sessionMetaEqual(base, diffModels) {
		t.Error("a model list change must count as a change")
	}

	longer := base
	longer.Models = []string{"a", "b", "c"}
	if sessionMetaEqual(base, longer) {
		t.Error("an appended model must count as a change")
	}

	diffPreview := base
	diffPreview.FirstMessage = "other"
	if sessionMetaEqual(base, diffPreview) {
		t.Error("a preview change must count as a change")
	}

	noModels := chat.SessionEntryMeta{Name: "s2"}
	if !sessionMetaEqual(noModels, chat.SessionEntryMeta{Name: "s2"}) {
		t.Error("two model-less rows must compare equal")
	}
}
