// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/docs"
)

func TestSelfDocPromptAdvertisesConfigSelfServiceAndCleanReferences(t *testing.T) {
	section := buildSelfDocSection()
	assertSelfDocAdvertisesOfflineAndConfigPointer(t, section)
	assertSelfDocHidesNonReferenceTrackers(t, section)
	assertSelfDocListsReferenceDocs(t, section)

	subs := newTestSubsystems(t.TempDir())
	full := buildSystemPrompt(subs)
	idx := strings.Index(full, "<goa_documentation>")
	if idx < 0 {
		t.Fatal("system prompt missing <goa_documentation> block")
	}
	end := strings.Index(full[idx:], "</goa_documentation>")
	if end < 0 {
		t.Fatal("system prompt <goa_documentation> block not closed")
	}
	assertSelfDocAdvertisesOfflineAndConfigPointer(t, full[idx:idx+end])
}

func TestSelfDocPromptPointsToSelfServiceConfigAndHidesTrackers(t *testing.T) {
	section := buildSelfDocSection()
	for _, want := range []string{
		"read", "webfetch", "binary",
		"goa://CONFIGURATION", "Model self-service configuration",
		"orchestrator", "delegate_to", "agent", "agent_swarm", "teams",
		"provider", "model", "thinking_level",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("<goa_documentation> must mention %q, got:\n%s", want, section)
		}
	}
	assertSelfDocHidesNonReferenceTrackers(t, section)
}

func assertSelfDocAdvertisesOfflineAndConfigPointer(t *testing.T, section string) {
	t.Helper()
	if section == "" {
		t.Fatal("expected non-empty <goa_documentation> section")
	}
	for _, want := range []string{"goa://", "read", "webfetch", "goa://CONFIGURATION", "Model self-service configuration"} {
		if !strings.Contains(section, want) {
			t.Errorf("<goa_documentation> must contain %q:\n%s", want, section)
		}
	}
	if strings.Contains(section, "TUI-REWORK-PROGRESS") {
		t.Errorf("<goa_documentation> must not advertise progress tracker names:\n%s", section)
	}
}

func assertSelfDocHidesNonReferenceTrackers(t *testing.T, section string) {
	t.Helper()
	for _, name := range nonReferencePromptDocNames() {
		for _, token := range strings.Fields(section) {
			if strings.Trim(token, ".,;:\"'()") == name {
				t.Errorf("<goa_documentation> must not list non-reference doc %q:\n%s", name, section)
			}
		}
	}
}

func assertSelfDocListsReferenceDocs(t *testing.T, section string) {
	t.Helper()
	tokens := make(map[string]bool)
	for _, tok := range strings.Fields(section) {
		tokens[strings.Trim(tok, ".,;:\"'()")] = true
	}
	for _, name := range docs.ReferenceList() {
		if !tokens[name] {
			t.Errorf("<goa_documentation> missing reference doc name %q", name)
		}
	}
}

func nonReferencePromptDocNames() []string {
	return []string{
		"TEAMS-PLAN",
		"TUI-REWORK-PROGRESS",
		"ORCHESTRATION-DESIGN",
		"ORCHESTRATION-RESEARCH",
		"HANDOVER-SPEC",
	}
}
