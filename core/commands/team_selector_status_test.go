// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/tui"
)

func teamSelectorTestConfig() *config.Config {
	cfg := workflowTeamConfig()
	cfg.ActiveProvider = "prov-main"
	cfg.Models = []config.ModelConfig{
		{ID: "m1", ProviderID: "prov-main", Model: "m1"},
		{ID: "m2", ProviderID: "prov-work", Model: "m2"},
		{ID: "m3", ProviderID: "prov-rev", Model: "m3"},
	}
	alpha := cfg.Teams.Definitions["alpha"]
	alpha.Workflow = []config.TeamWorkflowStage{
		{Member: "main"},
		{Member: "companion", LoopBackTo: "main", MaxIterations: 2},
	}
	// alpha is shorthand (main + companion) — workflow members must match
	// resolved member names ("main", "companion").
	cfg.Teams.Definitions["alpha"] = alpha
	return cfg
}

type selectorCapture struct {
	titles []string
	items  [][]tui.SelectorItem
	cbs    []func(string, bool)
}

func (s *selectorCapture) hook(ctx *core.Context) {
	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, _ string, cb func(string, bool)) {
		s.titles = append(s.titles, title)
		s.items = append(s.items, options)
		s.cbs = append(s.cbs, cb)
	}
}

func hasItemLabel(items []tui.SelectorItem, label string) bool {
	for _, it := range items {
		if it.Label == label {
			return true
		}
	}
	return false
}

func TestTeamSelectorShowsExplicitActionsAndGuidance(t *testing.T) {
	t.Run("workflow team action menu and activate guidance", checkWorkflowTeamActionsAndGuidance)
	t.Run("non-workflow team omits run workflow and details closes selector", checkNonWorkflowTeamActionsAndDetails)
	t.Run("non-interactive bare team prints help without selector or turn", checkBareTeamNonInteractiveHelp)
}

func itemValueForLabel(items []tui.SelectorItem, label string) string {
	for _, it := range items {
		if it.Label == label {
			return it.Value
		}
	}
	return ""
}

func checkWorkflowTeamActionsAndGuidance(t *testing.T) {
	t.Helper()
	cfg := teamSelectorTestConfig()
	ctx := teamCmdContext(t, cfg)
	var out strings.Builder
	ctx.OutputBuffer = &out
	sc := &selectorCapture{}
	sc.hook(&ctx)

	cmd := &TeamCommand{}
	if err := cmd.Run(ctx, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(sc.titles) != 1 || sc.titles[0] != "Select team:" {
		t.Fatalf("level-1 titles = %v, want [Select team:]", sc.titles)
	}
	for _, it := range sc.items[0] {
		if !it.PreserveOrder {
			t.Errorf("level-1 item %q missing PreserveOrder", it.Value)
		}
	}
	// Level 1 must NOT activate on selection alone.
	sc.cbs[0]("alpha", true)
	if m := teamManager(ctx); m.Active() != "" {
		t.Fatalf("selecting team in level-1 activated %q without choosing action", m.Active())
	}
	if len(sc.titles) != 2 || sc.titles[1] != "Team alpha:" {
		t.Fatalf("level-2 titles = %v, want [Select team: Team alpha:]", sc.titles)
	}
	level2 := sc.items[1]
	for _, label := range []string{"Activate team", "Activate & run workflow…", "Show team details"} {
		if !hasItemLabel(level2, label) {
			t.Errorf("level-2 actions missing %q: %+v", label, level2)
		}
	}
	activateAndAssertGuidance(t, ctx, sc, &out, level2)
}

func activateAndAssertGuidance(t *testing.T, ctx core.Context, sc *selectorCapture, out *strings.Builder, level2 []tui.SelectorItem) {
	t.Helper()
	activateVal := itemValueForLabel(level2, "Activate team")
	if activateVal == "" {
		t.Fatal("Activate team item not found")
	}
	beforeCbs := len(sc.cbs)
	sc.cbs[1](activateVal, true)
	if got := teamManager(ctx).Active(); got != "alpha" {
		t.Fatalf("Active() after Activate team = %q, want alpha", got)
	}
	if len(sc.cbs) != beforeCbs {
		t.Fatalf("Activate team reopened selector (callbacks %d -> %d)", beforeCbs, len(sc.cbs))
	}
	got := out.String()
	for _, want := range []string{"Team active: alpha", "main", "companion", "m1", "m2", "review", "delegation", "delegate_to", "/team:status", "/team run alpha"} {
		if !strings.Contains(got, want) {
			t.Errorf("guidance output missing %q:\n%s", want, got)
		}
	}
	if !strings.Contains(strings.ToLower(got), "does not start a turn") {
		t.Errorf("guidance must state activation does not start a turn:\n%s", got)
	}
}

func checkNonWorkflowTeamActionsAndDetails(t *testing.T) {
	t.Helper()
	cfg := teamSelectorTestConfig()
	ctx := teamCmdContext(t, cfg)
	var out strings.Builder
	ctx.OutputBuffer = &out
	sc := &selectorCapture{}
	sc.hook(&ctx)

	if err := (&TeamCommand{}).Run(ctx, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	sc.cbs[0]("beta", true)
	if len(sc.items) != 2 {
		t.Fatalf("expected level-2 selector for beta, got %d", len(sc.items))
	}
	for _, it := range sc.items[1] {
		if it.Label == "Activate & run workflow…" {
			t.Fatal("non-workflow team must not offer Activate & run workflow…")
		}
	}
	detailsVal := itemValueForLabel(sc.items[1], "Show team details")
	sc.cbs[1](detailsVal, true)
	if len(sc.cbs) != 2 {
		t.Fatalf("Show team details must not reopen selectors (callbacks=%d)", len(sc.cbs))
	}
	if !strings.Contains(out.String(), "beta") || !strings.Contains(out.String(), "m3") {
		t.Errorf("details output missing team details:\n%s", out.String())
	}
}

func checkBareTeamNonInteractiveHelp(t *testing.T) {
	t.Helper()
	cfg := teamSelectorTestConfig()
	ctx := teamCmdContext(t, cfg)
	var out strings.Builder
	ctx.OutputBuffer = &out
	// SelectOptionFunc intentionally nil (non-interactive / goa tool).
	if err := (&TeamCommand{}).Run(ctx, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "Usage:") || !strings.Contains(got, "alpha") {
		t.Errorf("non-interactive bare /team should print usage help + teams:\n%s", got)
	}
	if m := teamManager(ctx); m.Active() != "" {
		t.Fatalf("bare /team activated team %q", m.Active())
	}
}

func TestTeamStatusListsMembersPoliciesAndWorkflowStages(t *testing.T) {
	cfg := workflowTeamConfig()
	cfg.Teams.Active = "beta" // configured on disk differs from session active
	crew := cfg.Teams.Definitions["crew"]
	crew.Review = config.TeamReviewGated
	crew.ReviewGates = config.TeamReviewGates{Triggers: []string{"turn_end", "goal_complete"}, Quorum: "all"}
	crew.Delegation = "off"
	crew.Defaults = config.TeamDefaults{Autonomy: "solo", TurnBudget: 25}
	crewDesc := "Architecture, code, review crew"
	crew.Description = crewDesc
	cfg.Teams.Definitions["crew"] = crew
	alpha := cfg.Teams.Definitions["alpha"]
	alpha.ReviewGates = config.TeamReviewGates{}
	cfg.Teams.Definitions["alpha"] = alpha
	_ = alpha
	// Give members explicit thinking and provider to verify columns.
	members := crew.Members
	members["coder"] = config.TeamMember{Model: "m2", Provider: "prov-work", Role: "worker", ThinkingLevel: "high", Mode: "coder"}
	crew.Members = members
	cfg.Teams.Definitions["crew"] = crew
	cfg.Models = []config.ModelConfig{
		{ID: "m1", ProviderID: "prov-main", Model: "m1"},
		{ID: "m2", ProviderID: "prov-work", Model: "m2"},
		{ID: "m3", ProviderID: "prov-rev", Model: "m3"},
	}

	ctx := teamCmdContext(t, cfg)
	var out strings.Builder
	ctx.OutputBuffer = &out
	cmd := &TeamCommand{}
	// Session-only activation (like /team:run's run-scoped activation) leaves
	// configured teams.active="beta" distinct from session active "crew".
	if err := teamManager(ctx).Activate("crew"); err != nil {
		t.Fatalf("session activate crew: %v", err)
	}
	if err := cmd.Run(ctx, []string{"status"}); err != nil {
		t.Fatalf("status: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"Team: crew", "architect", "coder", "reviewer", "main", "worker", "reviewer",
		"m1", "m2", "m3", "prov-work", "high", "coder",
		"gated", "all", "turn_end", "goal_complete",
		"off", // delegation: off
		"solo", "25",
		"Loop", // or loop indicator checked below
	} {
		if want == "Loop" {
			continue
		}
		if !strings.Contains(got, want) {
			t.Errorf("status missing %q:\n%s", want, got)
		}
	}
	lower := strings.ToLower(got)
	for _, want := range []string{"session active", "teams.active", "beta", "loop_back_to", "max", "delegation", "defaults", "workflow"} {
		if !strings.Contains(lower, strings.ToLower(want)) {
			t.Errorf("status missing label %q (case-insensitive):\n%s", want, got)
		}
	}
	_ = crewDesc

	checkStatusNamedAndExplicitActivate(t, cmd, ctx, &out)
}

func checkStatusNamedAndExplicitActivate(t *testing.T, cmd *TeamCommand, ctx core.Context, out *strings.Builder) {
	t.Helper()
	// Named status for a non-active team.
	out.Reset()
	if err := cmd.Run(ctx, []string{"status", "beta"}); err != nil {
		t.Fatalf("status beta: %v", err)
	}
	if !strings.Contains(out.String(), "Team: beta") {
		t.Errorf("status beta missing Team: beta:\n%s", out.String())
	}

	// Explicit activation DOES update teams.active locally.
	if err := cmd.Run(ctx, []string{"activate:alpha"}); err != nil {
		t.Fatalf("activate alpha: %v", err)
	}
	if m := teamManager(ctx); m.ConfiguredActive() != "alpha" || m.Active() != "alpha" {
		t.Errorf("after explicit activate alpha: session=%q configured=%q, want both alpha", m.Active(), m.ConfiguredActive())
	}
}

func TestTeamCompleteArgsAndHelpMatchSupportedSyntax(t *testing.T) {
	cfg := teamSelectorTestConfig()
	ctx := core.Context{Config: cfg}
	cmd := &TeamCommand{}
	comps := cmd.CompleteArgs(ctx, "")
	vals := map[string]bool{}
	for _, c := range comps {
		vals[c.Value] = true
	}
	for _, want := range []string{"alpha", "beta", "crew", "activate", "run", "status", "off", "deactivate", "list", "activate:alpha", "run:alpha", "show:alpha"} {
		if !vals[want] {
			t.Errorf("CompleteArgs missing %q: %v", want, vals)
		}
	}
	if vals["run:beta"] {
		t.Errorf("CompleteArgs should not offer run:beta for a team without workflow")
	}

	long := cmd.LongHelp()
	for _, want := range []string{
		"/team activate <name>", "/team run <name> <task>", "/team:run:<name>",
		"/team:status", "/team off", "delegate_to", "Esc", "teams.active",
	} {
		if !strings.Contains(long, want) {
			t.Errorf("LongHelp missing %q:\n%s", want, long)
		}
	}
	if !strings.Contains(strings.ToLower(long+cmd.ShortHelp()), "no turn") && !strings.Contains(strings.ToLower(long), "does not start") {
		t.Errorf("help must explain team activation starts no turn:\n%s", long)
	}
}

func TestTeamSpaceAndColonSubcommands(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		check func(t *testing.T, m interface{ Active() string }, out string)
	}{
		{"space activate", []string{"activate", "alpha"}, func(t *testing.T, m interface{ Active() string }, out string) {
			if m.Active() != "alpha" {
				t.Errorf("Active = %q, want alpha", m.Active())
			}
		}},
		{"deactivate keyword", []string{"deactivate"}, func(t *testing.T, m interface{ Active() string }, out string) {
			if m.Active() != "" {
				t.Errorf("Active after deactivate = %q, want empty", m.Active())
			}
		}},
		{"none keyword", []string{"none"}, func(t *testing.T, m interface{ Active() string }, out string) {
			if m.Active() != "" {
				t.Errorf("Active after none = %q, want empty", m.Active())
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := teamCmdConfig()
			ctx := teamCmdContext(t, cfg)
			m := teamManager(ctx)
			_ = m.Activate("alpha")
			var out strings.Builder
			ctx.OutputBuffer = &out
			if err := (&TeamCommand{}).Run(ctx, tc.args); err != nil {
				t.Fatalf("Run(%v): %v", tc.args, err)
			}
			tc.check(t, m, out.String())
		})
	}
}
