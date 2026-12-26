// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"os"
	"strings"
	"testing"
)

func writeTeamHealHomeWithDelegateRoles(t *testing.T, home, body, delegateRolesYAML string) string {
	t.Helper()
	needle := "  enabled:\n"
	repl := "  delegate_to:\n    roles:\n" + delegateRolesYAML + needle
	if !strings.Contains(teamHealCatalogYAML, needle) {
		t.Fatal("teamHealCatalogYAML missing tools.enabled anchor")
	}
	catalog := strings.Replace(teamHealCatalogYAML, needle, repl, 1)
	full := catalog + body
	if err := os.WriteFile(homeConfigPath(home), []byte(full), 0o644); err != nil {
		t.Fatalf("write home config: %v", err)
	}
	return full
}

func TestTeamRecoveryKeepsDelegateRolesBoundToSurvivingTeamMembers(t *testing.T) {
	home := isolatedHome(t)
	project := t.TempDir()

	orig := writeTeamHealHomeWithDelegateRoles(t, home, `teams:
  active: broken-two-mains
  definitions:
    good-team:
      members:
        lead: {model: model-one, role: main}
        workerbee: {model: model-two, role: worker}
      review: off
    bad-team:
      members:
        m1: {model: model-one, role: main}
        m2: {model: model-two, role: main}
      review: off
`, "      workerbee:\n        model: model-two\n        thinking_level: low\n")

	cfg, rep, stderr := loadTeamHealConfig(t, project)
	if rep.UsedDefaults || rep.FallbackErr != nil {
		t.Fatalf("team-only error with delegate_to role binding triggered defaults fallback: UsedDefaults=%v FallbackErr=%v", rep.UsedDefaults, rep.FallbackErr)
	}
	requireCustomCatalogKept(t, cfg)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("recovered config fails Validate: %v", err)
	}
	assertRecoveredDelegateTeamDefs(t, cfg)
	requireTeamHealReport(t, rep, stderr, "bad-team")

	after, err := os.ReadFile(homeConfigPath(home))
	if err != nil {
		t.Fatalf("read home config: %v", err)
	}
	if string(after) != orig {
		t.Error("recoverInvalidTeamsOnly must never write home YAML on disk")
	}
}

func assertRecoveredDelegateTeamDefs(t *testing.T, cfg *Config) {
	t.Helper()
	if _, ok := cfg.Teams.Definitions["bad-team"]; ok {
		t.Error("invalid bad-team definition must be dropped from memory")
	}
	good, ok := cfg.Teams.Definitions["good-team"]
	if !ok {
		t.Fatal("valid sibling good-team definition must be kept")
	}
	if len(good.Members) != 2 {
		t.Errorf("good-team members changed: %+v", good.Members)
	}
	if cfg.Teams.Active != "" {
		t.Errorf("dangling teams.active must be cleared after its team was dropped, got %q", cfg.Teams.Active)
	}
	rb, ok := cfg.Tools.DelegateTo.Roles["workerbee"]
	if !ok || rb.Model != "model-two" || rb.ThinkingLevel != "low" {
		t.Errorf("tools.delegate_to.roles.workerbee binding not preserved: ok=%v rb=%+v", ok, rb)
	}
}

func TestTeamRecoveryStillFallsBackWhenDroppedTeamSolelyDefinesDelegateRoleTarget(t *testing.T) {
	home := isolatedHome(t)
	project := t.TempDir()

	writeTeamHealHomeWithDelegateRoles(t, home, `teams:
  definitions:
    good-team:
      main: {model: model-one}
      review: off
    bad-team:
      members:
        lead: {model: model-one, role: main}
        onlybad: {model: model-two, role: main}
      review: off
`, "      onlybad:\n        model: model-two\n")

	cfg, rep, _ := loadTeamHealConfig(t, project)
	if !rep.UsedDefaults || rep.FallbackErr == nil {
		t.Fatalf("dangling tools.delegate_to.roles key left after team drop must fall back to defaults, got UsedDefaults=%v FallbackErr=%v", rep.UsedDefaults, rep.FallbackErr)
	}
	if _, ok := cfg.Teams.Definitions["good-team"]; ok {
		t.Errorf("defaults fallback config must not retain custom home team definitions: %+v", cfg.Teams.Definitions)
	}
}
