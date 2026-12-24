// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// teamHealCatalogYAML defines two custom providers, three custom models and
// non-default tool flags that must survive any team-section recovery.
const teamHealCatalogYAML = `providers:
  - id: custom-alpha
    name: Custom Alpha
    provider: openai
    api: openai-completions
    base_url: http://127.0.0.1:18901/v1
  - id: custom-beta
    name: Custom Beta
    provider: openai
    api: openai-completions
    base_url: http://127.0.0.1:18902/v1
models:
  - id: model-one
    provider: custom-alpha
    model: alpha-1
    api: openai-completions
  - id: model-two
    provider: custom-alpha
    model: alpha-2
    api: openai-completions
  - id: model-three
    provider: custom-beta
    model: beta-1
    api: openai-completions
active_provider: custom-alpha
active_model: model-one
tools:
  strip_ansi: false
  enabled:
    request_review: false
    delegate_to: true
`

func writeTeamHealHome(t *testing.T, home, body string) string {
	t.Helper()
	full := teamHealCatalogYAML + body
	if err := os.WriteFile(homeConfigPath(home), []byte(full), 0o644); err != nil {
		t.Fatalf("write home config: %v", err)
	}
	return full
}

func requireCustomCatalogKept(t *testing.T, cfg *Config) {
	t.Helper()
	for _, id := range []string{"custom-alpha", "custom-beta"} {
		if !configHasProviderID(cfg, id) {
			t.Errorf("custom provider %q lost from loaded config", id)
		}
	}
	for _, id := range []string{"model-one", "model-two", "model-three"} {
		if cfg.GetModelByID(id) == nil {
			t.Errorf("custom model %q lost from loaded config", id)
		}
	}
	if cfg.ActiveProvider != "custom-alpha" || cfg.ActiveModel != "model-one" {
		t.Errorf("active provider/model replaced: got %q/%q, want custom-alpha/model-one", cfg.ActiveProvider, cfg.ActiveModel)
	}
	if cfg.Tools.StripANSI == nil || *cfg.Tools.StripANSI {
		t.Error("user tools.strip_ansi=false override lost")
	}
	if !cfg.Tools.Enabled.DelegateTo || cfg.Tools.Enabled.RequestReview {
		t.Errorf("user tools.enabled overrides lost: %+v", cfg.Tools.Enabled)
	}
}

func configHasProviderID(cfg *Config, id string) bool {
	for _, p := range cfg.Providers {
		if p.ID == id {
			return true
		}
	}
	return false
}

func loadTeamHealConfig(t *testing.T, projectDir string) (*Config, *LoadReport, string) {
	t.Helper()
	restore := captureStderr(t)
	cl := NewCascadeLoader(projectDir, "", nil)
	cfg, rep, err := cl.LoadWithReport()
	stderr := restore()
	if err != nil {
		t.Fatalf("LoadWithReport returned hard error: %v", err)
	}
	return cfg, rep, stderr
}

func requireTeamHealReport(t *testing.T, rep *LoadReport, stderr, keySubstr string) {
	t.Helper()
	var matched bool
	for _, h := range rep.Healed {
		if h.Bad == "" || h.Fixed == "" || h.Reason == "" {
			t.Errorf("heal record missing bad/fixed/reason fields: %+v", h)
		}
		if !strings.HasSuffix(h.Source, "config.yaml") {
			t.Errorf("heal Source = %q, want config.yaml path", h.Source)
		}
		if strings.Contains(h.Key, keySubstr) {
			matched = true
		}
	}
	if !matched {
		t.Errorf("no heal entry with key containing %q recorded; heals=%+v", keySubstr, rep.Healed)
	}
	if !strings.Contains(stderr, "Warning:") || !strings.Contains(stderr, keySubstr) {
		t.Errorf("stderr must warn about %q heal, got:\n%s", keySubstr, stderr)
	}
}

func TestTeamDefaultsTurnBudgetValidation(t *testing.T) {
	cases := []struct {
		name    string
		budget  int
		wantErr bool
	}{
		{name: "negative rejected", budget: -3, wantErr: true},
		{name: "zero inherit allowed", budget: 0, wantErr: false},
		{name: "positive budget allowed", budget: 15, wantErr: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &Config{
				Teams: TeamsConfig{Definitions: map[string]TeamDefinition{
					"alpha": {
						Main:     &TeamMember{Model: "m1"},
						Review:   TeamReviewOff,
						Defaults: TeamDefaults{TurnBudget: tc.budget},
					},
				}},
			}
			err := cfg.Validate()
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("turn_budget %d must validate, got: %v", tc.budget, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "defaults.turn_budget") || !strings.Contains(err.Error(), ">= 0") {
				t.Fatalf("turn_budget %d must fail with defaults.turn_budget >= 0 error, got: %v", tc.budget, err)
			}
		})
	}
}

type teamReviewRuleCase struct {
	review      string
	hasReviewer bool
	wantValid   bool
}

func TestTeamReviewValidationMatchesReviewerPresenceRules(t *testing.T) {
	cases := []teamReviewRuleCase{
		{review: "", hasReviewer: true, wantValid: true},
		{review: "", hasReviewer: false, wantValid: true},
		{review: TeamReviewOff, hasReviewer: true, wantValid: false},
		{review: TeamReviewOff, hasReviewer: false, wantValid: true},
		{review: TeamReviewAgent, hasReviewer: true, wantValid: true},
		{review: TeamReviewAgent, hasReviewer: false, wantValid: false},
		{review: TeamReviewFramework, hasReviewer: true, wantValid: true},
		{review: TeamReviewFramework, hasReviewer: false, wantValid: false},
		{review: TeamReviewGated, hasReviewer: true, wantValid: true},
		{review: TeamReviewGated, hasReviewer: false, wantValid: false},
		{review: "sometimes", hasReviewer: true, wantValid: false},
	}
	for _, tc := range cases {
		name := tc.review
		if name == "" {
			name = "empty"
		}
		tc := tc
		t.Run(name+map[bool]string{true: "_with_reviewer", false: "_without_reviewer"}[tc.hasReviewer], func(t *testing.T) {
			assertTeamReviewRuleCase(t, tc)
		})
	}
}

func assertTeamReviewRuleCase(t *testing.T, tc teamReviewRuleCase) {
	t.Helper()
	def := TeamDefinition{
		Main:   &TeamMember{Model: "m1"},
		Review: tc.review,
	}
	if tc.hasReviewer {
		def.Companion = &TeamMember{Model: "m2"}
	}
	if tc.review == TeamReviewGated && len(def.Reviewers()) > 0 {
		def.ReviewGates.Triggers = []string{TeamTriggerTurnEnd}
	}
	cfg := &Config{Teams: TeamsConfig{Definitions: map[string]TeamDefinition{"alpha": def}}}
	err := cfg.Validate()
	if tc.wantValid && err != nil {
		t.Fatalf("review=%q reviewers=%v must be valid, got: %v", tc.review, tc.hasReviewer, err)
	}
	if !tc.wantValid && err == nil {
		t.Fatalf("review=%q reviewers=%v must fail validation, got nil", tc.review, tc.hasReviewer)
	}
}

type teamHealCase struct {
	name     string
	teamsYML string
	keyWant  string
	check    func(t *testing.T, cfg *Config)
}

func TestNormalizeHealsTeamReviewFieldsWithoutDiscardingUserLayers(t *testing.T) {
	cases := []teamHealCase{
		{
			name: "agent review without reviewers heals to off",
			teamsYML: `teams:
  active: alpha
  definitions:
    alpha:
      main: {model: model-one}
      review: agent
`,
			keyWant: "teams.definitions.alpha.review",
			check:   checkHealReviewOffActiveKept,
		},
		{
			name: "off review with reviewers keeps members and models",
			teamsYML: `teams:
  definitions:
    alpha:
      members:
        lead: {model: model-one, role: main}
        qa: {model: model-two, provider: custom-beta, role: reviewer}
        sec: {model: model-three, role: reviewer}
      review: off
`,
			keyWant: "teams.definitions.alpha.review",
			check:   checkHealReviewersKeptOnOff,
		},
		{
			name: "unknown review policy heals to valid policy",
			teamsYML: `teams:
  definitions:
    alpha:
      main: {model: model-one}
      review: sometimes
`,
			keyWant: "teams.definitions.alpha.review",
			check:   func(*testing.T, *Config) {},
		},
		{
			name: "gated with empty triggers defaults to turn_end",
			teamsYML: `teams:
  definitions:
    alpha:
      main: {model: model-one}
      companion: {model: model-two}
      review: gated
`,
			keyWant: "teams.definitions.alpha.review_gates.triggers",
			check:   checkHealTriggersDefaultTurnEnd,
		},
		{
			name: "gated with only unknown triggers defaults to turn_end",
			teamsYML: `teams:
  definitions:
    alpha:
      main: {model: model-one}
      companion: {model: model-two}
      review: gated
      review_gates:
        triggers: [on_commit, after_lunch]
`,
			keyWant: "teams.definitions.alpha.review_gates.triggers",
			check:   checkHealTriggersDefaultTurnEnd,
		},
		{
			name: "gated with mixed triggers drops only unknown trigger",
			teamsYML: `teams:
  definitions:
    alpha:
      main: {model: model-one}
      companion: {model: model-two}
      review: gated
      review_gates:
        triggers: [goal_complete, bogus_trigger, file_commit]
`,
			keyWant: "teams.definitions.alpha.review_gates.triggers",
			check:   checkHealMixedTriggersFiltered,
		},
		{
			name: "invalid quorum resets to default all",
			teamsYML: `teams:
  definitions:
    alpha:
      main: {model: model-one}
      companion: {model: model-two}
      review_gates:
        quorum: majority
`,
			keyWant: "teams.definitions.alpha.review_gates.quorum",
			check:   checkHealQuorumResetAll,
		},
		{
			name: "negative turn_budget clamps to zero",
			teamsYML: `teams:
  definitions:
    alpha:
      main: {model: model-one}
      defaults:
        turn_budget: -4
`,
			keyWant: "teams.definitions.alpha.defaults.turn_budget",
			check:   checkHealNegativeBudgetZero,
		},
		{
			name: "invalid delegation resets to default agent",
			teamsYML: `teams:
  definitions:
    alpha:
      main: {model: model-one}
      delegation: peers
`,
			keyWant: "teams.definitions.alpha.delegation",
			check:   checkHealDelegationAgent,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) { assertTeamHealCase(t, tc) })
	}
}

func assertTeamHealCase(t *testing.T, tc teamHealCase) {
	home := isolatedHome(t)
	project := t.TempDir()
	writeTeamHealHome(t, home, tc.teamsYML)
	baseline, err := os.ReadFile(homeConfigPath(home))
	if err != nil {
		t.Fatalf("read baseline: %v", err)
	}

	cfg, rep, stderr := loadTeamHealConfig(t, project)
	requireCustomCatalogKept(t, cfg)
	if rep.UsedDefaults {
		t.Fatalf("catastrophic defaults fallback on team field error: UsedDefaults=true FallbackErr=%v (custom user layers lost!)", rep.FallbackErr)
	}
	if rep.FallbackErr != nil {
		t.Fatalf("FallbackErr = %v, want nil for healed team load", rep.FallbackErr)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("healed in-memory config still fails Validate: %v", err)
	}
	if tc.check != nil {
		tc.check(t, cfg)
	}
	requireTeamHealReport(t, rep, stderr, tc.keyWant)

	after, err := os.ReadFile(homeConfigPath(home))
	if err != nil {
		t.Fatalf("re-read home config: %v", err)
	}
	if !bytes.Equal(baseline, after) {
		t.Error("loader heal rewrote user's YAML file on disk — heals must stay in memory until repair accepted")
	}
}

func checkHealReviewOffActiveKept(t *testing.T, cfg *Config) {
	if got := cfg.Teams.Definitions["alpha"].Review; got != TeamReviewOff {
		t.Errorf("healed Review = %q, want off", got)
	}
	if cfg.Teams.Active != "alpha" {
		t.Errorf("teams.active must survive heal, got %q", cfg.Teams.Active)
	}
}

func checkHealReviewersKeptOnOff(t *testing.T, cfg *Config) {
	def := cfg.Teams.Definitions["alpha"]
	if len(def.Reviewers()) != 2 {
		t.Fatalf("reviewers removed by heal: %+v", def.Members)
	}
	if def.Members["qa"].Model != "model-two" || def.Members["qa"].Provider != "custom-beta" || def.Members["sec"].Model != "model-three" {
		t.Errorf("member model/provider touched by review heal: %+v", def.Members)
	}
}

func checkHealTriggersDefaultTurnEnd(t *testing.T, cfg *Config) {
	tr := cfg.Teams.Definitions["alpha"].ReviewGates.Triggers
	if len(tr) != 1 || tr[0] != TeamTriggerTurnEnd {
		t.Errorf("healed triggers = %v, want [turn_end]", tr)
	}
}

func checkHealMixedTriggersFiltered(t *testing.T, cfg *Config) {
	tr := cfg.Teams.Definitions["alpha"].ReviewGates.Triggers
	if strings.Join(tr, ",") != "goal_complete,file_commit" {
		t.Errorf("healed triggers = %v, want [goal_complete file_commit]", tr)
	}
}

func checkHealQuorumResetAll(t *testing.T, cfg *Config) {
	if q := cfg.Teams.Definitions["alpha"].EffectiveQuorum(); q != TeamQuorumAll {
		t.Errorf("effective quorum = %q, want all", q)
	}
}

func checkHealNegativeBudgetZero(t *testing.T, cfg *Config) {
	if b := cfg.Teams.Definitions["alpha"].Defaults.TurnBudget; b != 0 {
		t.Errorf("turn_budget = %d, want 0", b)
	}
}

func checkHealDelegationAgent(t *testing.T, cfg *Config) {
	if d := cfg.Teams.Definitions["alpha"].EffectiveDelegation(); d != TeamDelegationAgent {
		t.Errorf("effective delegation = %q, want agent", d)
	}
}

func TestLoadWithReportTeamErrorNeverDropsUserModelsProviders(t *testing.T) {
	t.Run("unhealable member role drops only offending team definition", testUnhealableRoleDropsOnlyOffendingTeam)
	t.Run("unhealable workflow loop target clears active for dropped team", testUnhealableWorkflowClearsActiveForDroppedTeam)
	t.Run("non-team validation error still uses existing fallback", testNonTeamValidationErrorStillUsesFallback)
}

func testUnhealableRoleDropsOnlyOffendingTeam(t *testing.T) {
	home := isolatedHome(t)
	project := t.TempDir()
	writeTeamHealHome(t, home, `teams:
  active: good-team
  definitions:
    good-team:
      main: {model: model-one}
      review: off
    bad-team:
      members:
        lead: {model: model-one, role: main}
        helper: {model: model-two, role: supervisor}
      review: off
`)
	cfg, rep, stderr := loadTeamHealConfig(t, project)
	if rep.UsedDefaults || rep.FallbackErr != nil {
		t.Fatalf("team-only error triggered defaults fallback: UsedDefaults=%v FallbackErr=%v", rep.UsedDefaults, rep.FallbackErr)
	}
	requireCustomCatalogKept(t, cfg)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("recovered config fails Validate: %v", err)
	}
	if _, ok := cfg.Teams.Definitions["bad-team"]; ok {
		t.Error("unhealable bad-team definition must be dropped from memory")
	}
	if _, ok := cfg.Teams.Definitions["good-team"]; !ok {
		t.Error("valid sibling team definition must be kept")
	}
	if cfg.Teams.Active != "good-team" {
		t.Errorf("teams.active for surviving team changed: %q", cfg.Teams.Active)
	}
	requireTeamHealReport(t, rep, stderr, "bad-team")
}

func testUnhealableWorkflowClearsActiveForDroppedTeam(t *testing.T) {
	home := isolatedHome(t)
	project := t.TempDir()
	writeTeamHealHome(t, home, `teams:
  active: bad-flow
  definitions:
    bad-flow:
      main: {model: model-one}
      review: off
      workflow:
        - {member: main, loop_back_to: missing-stage}
`)
	cfg, rep, stderr := loadTeamHealConfig(t, project)
	if rep.UsedDefaults || rep.FallbackErr != nil {
		t.Fatalf("workflow team error triggered defaults fallback: UsedDefaults=%v FallbackErr=%v", rep.UsedDefaults, rep.FallbackErr)
	}
	requireCustomCatalogKept(t, cfg)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("recovered config fails Validate: %v", err)
	}
	if _, ok := cfg.Teams.Definitions["bad-flow"]; ok {
		t.Error("bad-flow must be dropped from memory")
	}
	if cfg.Teams.Active != "" {
		t.Errorf("teams.active for dropped team must be cleared, got %q", cfg.Teams.Active)
	}
	requireTeamHealReport(t, rep, stderr, "bad-flow")
}

func testNonTeamValidationErrorStillUsesFallback(t *testing.T) {
	home := isolatedHome(t)
	project := t.TempDir()
	writeTeamHealHome(t, home, `execution:
  activity_timeout: "abc"
teams:
  definitions:
    bad-team:
      main: {model: model-one}
      review: agent
`)
	_, rep, _ := loadTeamHealConfig(t, project)
	if !rep.UsedDefaults || rep.FallbackErr == nil {
		t.Fatalf("non-team validation failure must keep existing defaults fallback, got UsedDefaults=%v FallbackErr=%v", rep.UsedDefaults, rep.FallbackErr)
	}
}

func TestRepairLayerFileConvergesTeamReviewHeals(t *testing.T) {
	home := isolatedHome(t)
	project := t.TempDir()
	path := homeConfigPath(home)
	writeTeamHealHome(t, home, `teams:
  definitions:
    mixed:
      main: {model: model-one}
      companion: {model: model-two}
      review: off
      review_gates:
        quorum: bogus
      defaults:
        turn_budget: -3
    gated-empty:
      main: {model: model-one}
      companion: {model: model-two}
      review: gated
    broken-role:
      members:
        lead: {model: model-one, role: main}
        helper: {model: model-two, role: chief}
      review: off
`)

	cl := NewCascadeLoader(project, "", nil)
	restore := captureStderr(t)
	backup, err := cl.RepairLayerFile(path)
	_ = restore()
	if err != nil {
		t.Fatalf("RepairLayerFile failed: %v", err)
	}
	if backup == "" {
		t.Fatal("RepairLayerFile returned empty backup — file was not repaired")
	}
	if _, err := os.Stat(backup); err != nil {
		t.Fatalf("backup file missing: %v", err)
	}

	cfg, rep, _ := loadTeamHealConfig(t, project)
	if rep.UsedDefaults || rep.FallbackErr != nil {
		t.Fatalf("repaired file still falls back to defaults: %+v", rep)
	}
	requireCustomCatalogKept(t, cfg)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("repaired file fails Validate: %v", err)
	}
	if len(rep.Healed) != 0 {
		t.Errorf("repaired file still produces heals on next load (non-convergent repair): %+v", rep.Healed)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read repaired file: %v", err)
	}
	for _, s := range []string{"custom-alpha", "custom-beta", "model-one", "model-two", "model-three"} {
		if !strings.Contains(string(data), s) {
			t.Errorf("repaired file dropped catalog entry %q:\n%s", s, string(data))
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".goa", "config.yaml")); err != nil {
		t.Fatalf("home config missing: %v", err)
	}
}

func TestMergeTeamsHigherLayerReplacesWholeDefinition(t *testing.T) {
	home := isolatedHome(t)
	project := t.TempDir()
	writeTeamHealHome(t, home, `teams:
  active: crew
  definitions:
    crew:
      description: home description
      delegation: off
      main: {model: model-one}
      companion: {model: model-two}
      review: framework
`)
	if err := os.MkdirAll(filepath.Join(project, ".goa"), 0o755); err != nil {
		t.Fatalf("mkdir project .goa: %v", err)
	}
	projYAML := `teams:
  definitions:
    crew:
      main: {model: model-three}
      review: off
`
	if err := os.WriteFile(filepath.Join(project, ".goa", "config.yaml"), []byte(projYAML), 0o644); err != nil {
		t.Fatalf("write project config: %v", err)
	}

	cl := NewCascadeLoader(project, "", nil)
	restore := captureStderr(t)
	cfg, err := cl.Load()
	_ = restore()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	def := cfg.Teams.Definitions["crew"]
	if def.Description != "" || def.Delegation != "" || def.Companion != nil {
		t.Errorf("expected whole-definition replacement from higher layer, got %+v", def)
	}
	if def.Main == nil || def.Main.Model != "model-three" || def.Review != TeamReviewOff {
		t.Errorf("project definition fields not applied: %+v", def)
	}
}
