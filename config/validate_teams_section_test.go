// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal"
)

func TestValidateTeamsSectionMatchesConfigValidateTeamRules(t *testing.T) {
	valid := &Config{
		Teams: TeamsConfig{Definitions: map[string]TeamDefinition{
			"alpha": {Main: &TeamMember{Model: "m1"}, Companion: &TeamMember{Model: "m2"}, Review: TeamReviewGated, ReviewGates: TeamReviewGates{Triggers: []string{TeamTriggerTurnEnd}}},
		}},
	}
	if err := ValidateTeamsSection(valid); err != nil {
		t.Fatalf("valid teams rejected by ValidateTeamsSection: %v", err)
	}

	invalid := &Config{
		// Non-team failure intentionally present: ValidateTeamsSection must
		// ignore non-team rules and report ONLY team-section errors.
		Execution: ExecutionConfig{ActivityTimeout: "abc"},
		Teams: TeamsConfig{Definitions: map[string]TeamDefinition{
			"alpha": {Main: &TeamMember{Model: "m1"}, Review: TeamReviewAgent},
		}},
	}
	teamErr := ValidateTeamsSection(invalid)
	if teamErr == nil || !strings.Contains(teamErr.Error(), "teams.definitions.alpha.review") {
		t.Fatalf("expected team review error from ValidateTeamsSection, got: %v", teamErr)
	}
	if strings.Contains(teamErr.Error(), "activity_timeout") {
		t.Errorf("ValidateTeamsSection leaked non-team validation error: %v", teamErr)
	}
	fullErr := invalid.Validate()
	var tve, fve *internal.ValidationError
	if !errors.As(teamErr, &tve) || !errors.As(fullErr, &fve) {
		t.Fatalf("expected *internal.ValidationError values, got team=%T full=%T", teamErr, fullErr)
	}
	fset := make(map[string]bool, len(fve.ErrList))
	for _, s := range fve.ErrList {
		fset[s] = true
	}
	for _, s := range tve.ErrList {
		if !fset[s] {
			t.Errorf("Config.Validate missing ValidateTeamsSection message %q: full=%v", s, fullErr)
		}
	}
}
