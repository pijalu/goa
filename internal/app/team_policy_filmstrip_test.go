// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/tui"
	"gopkg.in/yaml.v3"
)

const filmstripInheritValue = "__inherit__"

func filmstripSelectorValues(p *prodInputScenario) []string {
	p.t.Helper()
	var vals []string
	p.sc.engine.ApplySync(func() {
		sel := p.sc.engine.ActiveSelector()
		if sel == nil {
			return
		}
		for _, it := range sel.Items() {
			vals = append(vals, it.Value)
		}
	})
	return vals
}

func filmstripHasValue(vals []string, want string) bool {
	return slices.Contains(vals, want)
}

// Structural predicates over the ACTIVE selector's item values. These never
// confuse active overlay chrome with underlying canvas text in AgentFrame.
func isTeamDetailVals(vals []string) bool {
	return len(vals) >= 7 && filmstripHasValue(vals, "description") && filmstripHasValue(vals, "review") &&
		filmstripHasValue(vals, "delegation") && filmstripHasValue(vals, "defaults") && !filmstripHasValue(vals, "model")
}

func isGatesVals(vals []string) bool {
	return len(vals) == 2 && filmstripHasValue(vals, "triggers") && filmstripHasValue(vals, "quorum")
}

func isDefaultsVals(vals []string) bool {
	return len(vals) == 2 && filmstripHasValue(vals, "autonomy") && filmstripHasValue(vals, "turn_budget")
}

func isTeamsListVals(vals []string) bool {
	return filmstripHasValue(vals, "__add__") && filmstripHasValue(vals, "active") && filmstripHasValue(vals, "qa-pair")
}

func isMemberDetailVals(vals []string) bool {
	return filmstripHasValue(vals, "model") && filmstripHasValue(vals, "provider") && filmstripHasValue(vals, "role")
}

func isMembersListVals(vals []string) bool {
	return filmstripHasValue(vals, "__add__") && filmstripHasValue(vals, "main") && !isMemberDetailVals(vals)
}

func filmstripAssertSelectorValues(t *testing.T, p *prodInputScenario, wantContains []string, wantAbsent []string) {
	t.Helper()
	vals := filmstripSelectorValues(p)
	for _, w := range wantContains {
		if !filmstripHasValue(vals, w) {
			t.Fatalf("selector values %v missing %q", vals, w)
		}
	}
	for _, w := range wantAbsent {
		if filmstripHasValue(vals, w) {
			t.Fatalf("selector values %v must not contain %q", vals, w)
		}
	}
}

func readHomeTeamsYAML(t *testing.T) (config.TeamsConfig, []byte) {
	t.Helper()
	homePath := filepath.Join(os.Getenv("GOA_HOME"), ".goa", "config.yaml")
	raw, err := os.ReadFile(homePath)
	if err != nil {
		t.Fatalf("read home config %s: %v", homePath, err)
	}
	var parsed struct {
		Teams config.TeamsConfig `yaml:"teams"`
	}
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("parse home config YAML: %v", err)
	}
	return parsed.Teams, raw
}

func submitPromptValue(p *prodInputScenario, value string) {
	p.t.Helper()
	p.sc.engine.ApplySync(func() { p.sc.editor.SetText("") })
	p.typeText(value)
	p.key(tui.KeyEnter)
}

func filmstripChatContainsFlash(p *prodInputScenario, substr string) bool {
	p.t.Helper()
	found := false
	p.sc.engine.ApplySync(func() {
		cv := p.sc.app.subs.chat
		if cv == nil {
			return
		}
		_, ok := cv.Conversation.LastWhere(func(e tui.MessageEntry) bool {
			return strings.Contains(e.Data.Text, substr)
		})
		found = ok
	})
	return found
}

func lastChatSystemText(p *prodInputScenario) string {
	p.t.Helper()
	txt := ""
	p.sc.engine.ApplySync(func() {
		cv := p.sc.app.subs.chat
		if cv == nil {
			return
		}
		e, ok := cv.Conversation.LastWhere(func(e tui.MessageEntry) bool {
			return e.Data.Type == tui.ConsoleSystemMessage
		})
		if ok {
			txt = e.Data.Text
		}
	})
	return txt
}

func TestTeamReviewPolicyDelegationBudgetConfirmMultiFilmstrip(t *testing.T) {
	p := newProductionInputScenario(t)
	// Add reviewer model, providers, and a worker-only team so review policy
	// filtering is exercised on both reviewer teams and worker-only teams with
	// clean baseline team validation (MG4 precedent: gemma-local in models).
	p.cfg.Models = append(p.cfg.Models, config.ModelConfig{ID: "gemma-local", ProviderID: "p1", Model: "gemma-local"})
	p.cfg.Providers = append(p.cfg.Providers, config.ProviderConfig{ID: "p1", Name: "Provider One"}, config.ProviderConfig{ID: "p2", Name: "Provider Two"})
	p.cfg.Teams.Definitions["solo-worker"] = config.TeamDefinition{
		Members: map[string]config.TeamMember{
			"main":   {Model: "initial-model", Role: config.TeamRoleMain},
			"helper": {Model: "qwen-local", Role: config.TeamRoleWorker},
		},
		Review: config.TeamReviewOff,
	}
	if err := config.ValidateTeamsSection(p.cfg); err != nil {
		t.Fatalf("seed teams must validate cleanly: %v", err)
	}

	filmStepReviewPolicyOptionsAndBackChain(t, p)
	filmStepGatedConfirmMultiTriggersAndQuorum(t, p)
	filmStepWorkerOnlyReviewOptionsAndProviderRow(t, p)
	filmStepDelegationAndDefaultsTurnBudget(t, p)
	filmStepWorkflowRowAndUnwindClean(t, p)
}

func filmStepReviewPolicyOptionsAndBackChain(t *testing.T, p *prodInputScenario) {
	t.Helper()
	p.walkToTeamDetail()
	waitTeamFilmCond(t, p, "qa-pair detail active selector", func(s modalSnap) bool {
		return s.activeSel != nil && isTeamDetailVals(filmstripSelectorValues(p))
	})

	// Reviewer team offers exactly agent, framework, gated (off excluded).
	p.pickFilter("review", "")
	waitTeamFilmCond(t, p, "review policy page (reviewers)", func(s modalSnap) bool {
		vals := filmstripSelectorValues(p)
		return s.activeSel != nil && filmstripHasValue(vals, "framework") && filmstripHasValue(vals, "agent") && len(vals) == 3
	})
	filmstripAssertSelectorValues(t, p, []string{"agent", "framework", "gated"}, []string{"off", filmstripInheritValue})
	assertFrameContains(t, captureTeamFilm(p, "teams/review-options-reviewers"), "Review policy")

	// Esc on Review policy returns to Edit team detail selector in one Esc.
	p.key(tui.KeyEscape)
	waitTeamFilmCond(t, p, "Esc from Review policy returns to team detail selector", func(s modalSnap) bool {
		return s.activeSel != nil && isTeamDetailVals(filmstripSelectorValues(p)) && filmstripHasValue(filmstripSelectorValues(p), "gates")
	})

	// Every review option on reviewer team saves cleanly with zero validation warning.
	for _, policy := range []string{"agent", "framework", "gated"} {
		lastBefore := lastChatSystemText(p)
		p.pickFilter("review", "")
		p.pickFilter(policy, "")
		waitTeamFilmCond(t, p, "review policy "+policy+" saved on detail selector", func(s modalSnap) bool {
			return s.activeSel != nil && isTeamDetailVals(filmstripSelectorValues(p)) &&
				p.cfg.Teams.Definitions["qa-pair"].Review == policy
		})
		if got := lastChatSystemText(p); got != lastBefore {
			t.Fatalf("review policy %q emitted chat/flash message %q (want none on clean save)", policy, got)
		}
		persisted, _ := readHomeTeamsYAML(t)
		if persisted.Definitions["qa-pair"].Review != policy {
			t.Fatalf("persisted home YAML review policy = %q, want %q", persisted.Definitions["qa-pair"].Review, policy)
		}
	}
	// qa-pair ends at review: gated, so Gated triggers row is visible.
	filmstripAssertSelectorValues(t, p, []string{"gates", "delegation", "defaults", "workflow", "members"}, nil)
	assertFrameContains(t, captureTeamFilm(p, "teams/review-gated-saved"), "Gated")
}

func filmStepGatedConfirmMultiTriggersAndQuorum(t *testing.T, p *prodInputScenario) {
	t.Helper()
	filmStepGatedQuorumAnySaves(t, p)
	diskBefore := filmStepGatedTriggersMultiApply(t, p)
	filmStepGatedTriggersEmptyRefused(t, p, diskBefore)
	filmStepGatedTriggersEscAndBackChain(t, p, diskBefore)
}

func filmStepGatedQuorumAnySaves(t *testing.T, p *prodInputScenario) {
	t.Helper()
	p.pickFilter("gates", "")
	waitTeamFilmCond(t, p, "Gated review gates page", func(s modalSnap) bool {
		return s.activeSel != nil && isGatesVals(filmstripSelectorValues(p))
	})
	assertFrameContains(t, captureTeamFilm(p, "teams/gates-page"), "Triggers")

	p.pickFilter("quorum", "")
	waitTeamFilmCond(t, p, "Quorum page", func(s modalSnap) bool {
		return s.activeSel != nil && filmstripHasValue(filmstripSelectorValues(p), "any") && filmstripHasValue(filmstripSelectorValues(p), "all")
	})
	p.pickFilter("any", "")
	waitTeamFilmCond(t, p, "Quorum any saved and back on Gated review selector", func(s modalSnap) bool {
		return s.activeSel != nil && isGatesVals(filmstripSelectorValues(p)) &&
			p.cfg.Teams.Definitions["qa-pair"].ReviewGates.Quorum == "any"
	})
	persisted, _ := readHomeTeamsYAML(t)
	if persisted.Definitions["qa-pair"].ReviewGates.Quorum != "any" {
		t.Fatalf("persisted quorum = %q, want any", persisted.Definitions["qa-pair"].ReviewGates.Quorum)
	}
}

func filmStepGatedTriggersMultiApply(t *testing.T, p *prodInputScenario) []byte {
	t.Helper()
	openFilmstripTriggersMulti(t, p)
	assertFrameContains(t, captureTeamFilm(p, "teams/confirm-multi-open"), "Apply selected triggers")

	// Cursor starts on row 0 (turn_end): Space turns turn_end ON.
	p.key(" ")
	// Down x3 -> row 3 file_commit: Space turns file_commit OFF.
	p.key(tui.KeyDown)
	p.key(tui.KeyDown)
	p.key(tui.KeyDown)
	p.key(" ")
	// Down x2 -> row 5 apply ("Apply selected triggers", Toggle:false): Enter delivers.
	p.key(tui.KeyDown)
	p.key(tui.KeyDown)
	p.key(tui.KeyEnter)

	s := waitTeamFilmCond(t, p, "ConfirmMulti apply returns to Gated review page once", func(s modalSnap) bool {
		return s.activeSel != nil && s.overlayTotal == 1 && isGatesVals(filmstripSelectorValues(p)) &&
			!strings.Contains(s.frameText, "Gated review triggers")
	})
	if s.overlayTotal != 1 || s.pending {
		t.Fatalf("after ConfirmMulti apply: overlayTotal=%d pending=%v", s.overlayTotal, s.pending)
	}
	gotTrig := p.cfg.Teams.Definitions["qa-pair"].ReviewGates.Triggers
	if !slices.Equal(gotTrig, []string{"goal_complete", "turn_end"}) {
		t.Fatalf("saved triggers after Space/Enter = %v, want [goal_complete turn_end]", gotTrig)
	}
	persisted, diskBefore := readHomeTeamsYAML(t)
	if !slices.Equal(persisted.Definitions["qa-pair"].ReviewGates.Triggers, []string{"goal_complete", "turn_end"}) {
		t.Fatalf("home YAML triggers = %v, want [goal_complete turn_end]", persisted.Definitions["qa-pair"].ReviewGates.Triggers)
	}
	assertFrameContains(t, captureTeamFilm(p, "teams/confirm-multi-applied"), "turn_end")
	return diskBefore
}

func filmStepGatedTriggersEmptyRefused(t *testing.T, p *prodInputScenario, diskBefore []byte) {
	t.Helper()
	openFilmstripTriggersMulti(t, p)
	p.key(" ")         // row 0 turn_end off
	p.key(tui.KeyDown) // row 1 goal_complete
	p.key(" ")         // row 1 goal_complete off
	p.key(tui.KeyDown) // row 2
	p.key(tui.KeyDown) // row 3
	p.key(tui.KeyDown) // row 4
	p.key(tui.KeyDown) // row 5 apply
	p.key(tui.KeyEnter)

	s := waitTeamFilmCond(t, p, "empty triggers refused with flash and gates selector visible", func(s modalSnap) bool {
		return s.activeSel != nil && s.overlayTotal == 1 && isGatesVals(filmstripSelectorValues(p)) &&
			filmstripChatContainsFlash(p, "Invalid team config: gated review requires at least one trigger") &&
			!strings.Contains(s.frameText, "Gated review triggers")
	})
	if s.overlayTotal != 1 || s.pending {
		t.Fatalf("empty trigger refusal left stacked overlays/prompt: total=%d pending=%v", s.overlayTotal, s.pending)
	}
	_, diskAfter := readHomeTeamsYAML(t)
	if string(diskAfter) != string(diskBefore) {
		t.Fatalf("empty triggers write changed home config on disk")
	}
	if !slices.Equal(p.cfg.Teams.Definitions["qa-pair"].ReviewGates.Triggers, []string{"goal_complete", "turn_end"}) {
		t.Fatalf("empty triggers mutated in-memory triggers: %v", p.cfg.Teams.Definitions["qa-pair"].ReviewGates.Triggers)
	}
	captureTeamFilm(p, "teams/confirm-multi-empty-refused")
}

func filmStepGatedTriggersEscAndBackChain(t *testing.T, p *prodInputScenario, diskBefore []byte) {
	t.Helper()
	openFilmstripTriggersMulti(t, p)
	p.key(" ") // toggle turn_end (would change selection if applied)
	p.key(tui.KeyEscape)
	waitTeamFilmCond(t, p, "ConfirmMulti Esc returns to Gated review", func(s modalSnap) bool {
		return s.activeSel != nil && s.overlayTotal == 1 && isGatesVals(filmstripSelectorValues(p)) &&
			!strings.Contains(s.frameText, "Gated review triggers")
	})
	_, diskAfterEsc := readHomeTeamsYAML(t)
	if string(diskAfterEsc) != string(diskBefore) || !slices.Equal(p.cfg.Teams.Definitions["qa-pair"].ReviewGates.Triggers, []string{"goal_complete", "turn_end"}) {
		t.Fatalf("Esc on ConfirmMulti persisted changes")
	}

	p.key(tui.KeyEscape)
	waitTeamFilmCond(t, p, "one Esc from Gated review reaches team detail selector", func(s modalSnap) bool {
		return s.activeSel != nil && isTeamDetailVals(filmstripSelectorValues(p))
	})
	p.key(tui.KeyEscape)
	waitTeamFilmCond(t, p, "one Esc from team detail reaches Teams list selector", func(s modalSnap) bool {
		return s.activeSel != nil && isTeamsListVals(filmstripSelectorValues(p))
	})
	assertFrameContains(t, captureTeamFilm(p, "teams/back-chain-clean"), "qa-pair")
}

func openFilmstripTriggersMulti(t *testing.T, p *prodInputScenario) {
	t.Helper()
	p.selectHighlightedValue("triggers")
	p.key(tui.KeyEnter)
	s := waitTeamFilmCond(t, p, "ConfirmMulti triggers card open", func(s modalSnap) bool {
		return strings.Contains(s.frameText, "Gated review triggers") && strings.Contains(s.frameText, "Apply selected triggers")
	})
	if s.overlayTotal != 1 || s.overlayCap != 1 || s.pending {
		t.Fatalf("ConfirmMulti modal shape: total=%d cap=%d pending=%v (want 1/1/false)\n%s", s.overlayTotal, s.overlayCap, s.pending, s.frameText)
	}
}

func filmStepWorkerOnlyReviewOptionsAndProviderRow(t *testing.T, p *prodInputScenario) {
	t.Helper()
	filmStepWorkerOnlyReviewOptions(t, p)
	filmStepWorkerOnlyReviewChoicesSave(t, p)
	filmStepMemberProviderRowSaves(t, p)
}

func filmStepWorkerOnlyReviewOptions(t *testing.T, p *prodInputScenario) {
	t.Helper()
	p.pickFilter("solo-worker", "")
	waitTeamFilmCond(t, p, "solo-worker detail selector", func(s modalSnap) bool {
		vals := filmstripSelectorValues(p)
		return s.activeSel != nil && isTeamDetailVals(vals) && !filmstripHasValue(vals, "gates")
	})
	p.pickFilter("review", "")
	waitTeamFilmCond(t, p, "solo-worker review policy selector", func(s modalSnap) bool {
		vals := filmstripSelectorValues(p)
		return s.activeSel != nil && len(vals) == 2 && filmstripHasValue(vals, "off") && filmstripHasValue(vals, filmstripInheritValue)
	})
	filmstripAssertSelectorValues(t, p, []string{filmstripInheritValue, "off"}, []string{"agent", "framework", "gated"})
	assertFrameContains(t, captureTeamFilm(p, "teams/review-options-worker-only"), "Review policy")

	p.key(tui.KeyEscape)
	waitTeamFilmCond(t, p, "back on solo-worker detail before options loop", func(s modalSnap) bool {
		return s.activeSel != nil && isTeamDetailVals(filmstripSelectorValues(p))
	})
}

func filmStepWorkerOnlyReviewChoicesSave(t *testing.T, p *prodInputScenario) {
	t.Helper()
	for _, val := range []string{"off", filmstripInheritValue} {
		assertWorkerOnlyReviewChoiceSaves(t, p, val)
	}
	p.pickFilter("review", "")
	p.pickFilter("off", "")
	waitTeamFilmCond(t, p, "solo-worker review off restored on detail selector", func(s modalSnap) bool {
		return s.activeSel != nil && p.cfg.Teams.Definitions["solo-worker"].Review == "off" &&
			isTeamDetailVals(filmstripSelectorValues(p))
	})
}

func assertWorkerOnlyReviewChoiceSaves(t *testing.T, p *prodInputScenario, val string) {
	t.Helper()
	lastBefore := lastChatSystemText(p)
	p.pickFilter("review", "")
	p.pickFilter(val, "")
	wantMem := val
	if val == filmstripInheritValue {
		wantMem = ""
	}
	waitTeamFilmCond(t, p, "solo-worker review choice "+val+" saved on detail selector", func(s modalSnap) bool {
		return s.activeSel != nil && isTeamDetailVals(filmstripSelectorValues(p)) &&
			p.cfg.Teams.Definitions["solo-worker"].Review == wantMem
	})
	if got := lastChatSystemText(p); got != lastBefore {
		t.Fatalf("solo-worker review %q emitted chat/flash message %q (want none on clean save)", val, got)
	}
}

func filmStepMemberProviderRowSaves(t *testing.T, p *prodInputScenario) {
	t.Helper()
	p.pickFilter("members", "")
	p.pickFilter("main", "")
	waitTeamFilmCond(t, p, "solo-worker main member detail selector", func(s modalSnap) bool {
		return s.activeSel != nil && isMemberDetailVals(filmstripSelectorValues(p))
	})
	filmstripAssertSelectorValues(t, p, []string{"provider", "model", "role"}, nil)
	p.pickFilter("provider", "")
	waitTeamFilmCond(t, p, "Member provider picker", func(s modalSnap) bool {
		return s.activeSel != nil && filmstripHasValue(filmstripSelectorValues(p), "p2") &&
			filmstripHasValue(filmstripSelectorValues(p), filmstripInheritValue)
	})
	p.pickFilter("p2", "")
	waitTeamFilmCond(t, p, "member provider p2 saved on member detail selector", func(s modalSnap) bool {
		return s.activeSel != nil && isMemberDetailVals(filmstripSelectorValues(p)) &&
			p.cfg.Teams.Definitions["solo-worker"].Members["main"].Provider == "p2"
	})
	assertFrameContains(t, captureTeamFilm(p, "teams/member-provider-saved"), "Provider")
}

func filmStepDelegationAndDefaultsTurnBudget(t *testing.T, p *prodInputScenario) {
	t.Helper()
	filmStepDelegationSetsAndClears(t, p)
	filmStepNavigateToQaDefaults(t, p)
	filmStepTurnBudgetValidAndInvalid(t, p)
	filmStepTurnBudgetZeroAndAutonomy(t, p)
}

func filmStepDelegationSetsAndClears(t *testing.T, p *prodInputScenario) {
	t.Helper()
	p.key(tui.KeyEscape)
	waitTeamFilmCond(t, p, "one Esc from member detail reaches Members list selector", func(s modalSnap) bool {
		return s.activeSel != nil && isMembersListVals(filmstripSelectorValues(p))
	})
	p.key(tui.KeyEscape)
	waitTeamFilmCond(t, p, "second Esc reaches solo-worker detail selector", func(s modalSnap) bool {
		return s.activeSel != nil && isTeamDetailVals(filmstripSelectorValues(p))
	})

	p.pickFilter("delegation", "")
	waitTeamFilmCond(t, p, "Delegation page selector", func(s modalSnap) bool {
		vals := filmstripSelectorValues(p)
		return s.activeSel != nil && filmstripHasValue(vals, "off") && filmstripHasValue(vals, "agent") && strings.Contains(s.frameText, "Delegation:")
	})
	p.pickFilter("off", "")
	waitTeamFilmCond(t, p, "delegation off saved on solo-worker detail selector", func(s modalSnap) bool {
		return s.activeSel != nil && isTeamDetailVals(filmstripSelectorValues(p)) &&
			p.cfg.Teams.Definitions["solo-worker"].Delegation == "off"
	})
	persisted, _ := readHomeTeamsYAML(t)
	if persisted.Definitions["solo-worker"].Delegation != "off" {
		t.Fatalf("persisted delegation = %q, want off", persisted.Definitions["solo-worker"].Delegation)
	}

	p.pickFilter("delegation", "")
	p.pickFilter(filmstripInheritValue, "")
	waitTeamFilmCond(t, p, "delegation cleared to inherit on solo-worker detail selector", func(s modalSnap) bool {
		return s.activeSel != nil && isTeamDetailVals(filmstripSelectorValues(p)) &&
			p.cfg.Teams.Definitions["solo-worker"].Delegation == ""
	})
	persisted, _ = readHomeTeamsYAML(t)
	if persisted.Definitions["solo-worker"].Delegation != "" {
		t.Fatalf("persisted cleared delegation = %q, want empty", persisted.Definitions["solo-worker"].Delegation)
	}
}

func filmStepNavigateToQaDefaults(t *testing.T, p *prodInputScenario) {
	t.Helper()
	p.key(tui.KeyEscape)
	waitTeamFilmCond(t, p, "Esc to Teams list selector", func(s modalSnap) bool {
		return s.activeSel != nil && isTeamsListVals(filmstripSelectorValues(p))
	})
	p.pickFilter("qa-pair", "")
	waitTeamFilmCond(t, p, "back on qa-pair detail selector (with gates)", func(s modalSnap) bool {
		return s.activeSel != nil && isTeamDetailVals(filmstripSelectorValues(p)) && filmstripHasValue(filmstripSelectorValues(p), "gates")
	})
	p.pickFilter("defaults", "")
	waitTeamFilmCond(t, p, "Defaults page selector", func(s modalSnap) bool {
		return s.activeSel != nil && isDefaultsVals(filmstripSelectorValues(p))
	})
}

func filmStepTurnBudgetValidAndInvalid(t *testing.T, p *prodInputScenario) {
	t.Helper()
	openTurnBudgetPrompt(t, p)
	submitPromptValue(p, "15")
	waitTeamFilmCond(t, p, "turn_budget 15 saved on Defaults selector", func(s modalSnap) bool {
		return !s.pending && s.activeSel != nil && isDefaultsVals(filmstripSelectorValues(p)) &&
			p.cfg.Teams.Definitions["qa-pair"].Defaults.TurnBudget == 15
	})
	persisted, _ := readHomeTeamsYAML(t)
	if persisted.Definitions["qa-pair"].Defaults.TurnBudget != 15 {
		t.Fatalf("persisted turn_budget = %d, want 15", persisted.Definitions["qa-pair"].Defaults.TurnBudget)
	}
	assertFrameContains(t, captureTeamFilm(p, "teams/turn-budget-15-saved"), "15")

	for _, bad := range []string{"-3", "abc"} {
		assertInvalidTurnBudgetRefused(t, p, bad)
	}
}

func assertInvalidTurnBudgetRefused(t *testing.T, p *prodInputScenario, bad string) {
	t.Helper()
	openTurnBudgetPrompt(t, p)
	_, diskBefore := readHomeTeamsYAML(t)
	submitPromptValue(p, bad)
	waitTeamFilmCond(t, p, "invalid turn_budget "+bad+" flashes", func(s modalSnap) bool {
		return s.pending && s.editorText == "15" && filmstripChatContainsFlash(p, "Turn budget must be a non-negative integer")
	})
	if p.cfg.Teams.Definitions["qa-pair"].Defaults.TurnBudget != 15 {
		t.Fatalf("invalid turn_budget %q mutated in-memory value to %d", bad, p.cfg.Teams.Definitions["qa-pair"].Defaults.TurnBudget)
	}
	_, diskAfter := readHomeTeamsYAML(t)
	if string(diskAfter) != string(diskBefore) {
		t.Fatalf("invalid turn_budget %q wrote to home config on disk", bad)
	}
	p.key(tui.KeyEscape)
	waitTeamFilmCond(t, p, "Esc after invalid turn_budget returns to Defaults selector", func(s modalSnap) bool {
		return !s.pending && s.activeSel != nil && isDefaultsVals(filmstripSelectorValues(p))
	})
}

func filmStepTurnBudgetZeroAndAutonomy(t *testing.T, p *prodInputScenario) {
	t.Helper()
	openTurnBudgetPrompt(t, p)
	submitPromptValue(p, "0")
	waitTeamFilmCond(t, p, "turn_budget 0 saved on Defaults selector", func(s modalSnap) bool {
		return !s.pending && s.activeSel != nil && isDefaultsVals(filmstripSelectorValues(p)) &&
			p.cfg.Teams.Definitions["qa-pair"].Defaults.TurnBudget == 0
	})

	p.pickFilter("autonomy", "")
	waitTeamFilmCond(t, p, "Team autonomy selector", func(s modalSnap) bool {
		return s.activeSel != nil && filmstripHasValue(filmstripSelectorValues(p), "confirm") && filmstripHasValue(filmstripSelectorValues(p), "yolo")
	})
	p.pickFilter("confirm", "")
	waitTeamFilmCond(t, p, "autonomy confirm saved on Defaults selector", func(s modalSnap) bool {
		return !s.pending && s.activeSel != nil && isDefaultsVals(filmstripSelectorValues(p)) &&
			p.cfg.Teams.Definitions["qa-pair"].Defaults.Autonomy == "confirm"
	})
}

func openTurnBudgetPrompt(t *testing.T, p *prodInputScenario) {
	t.Helper()
	p.selectHighlightedValue("turn_budget")
	p.key(tui.KeyEnter)
	s := waitTeamFilmCond(t, p, "turn budget ShowInput prompt open", func(s modalSnap) bool {
		return s.pending && strings.Contains(s.editorTitle, "Default turn budget")
	})
	if s.overlayTotal != 0 || s.overlayCap != 0 || !s.focusedIsEditor {
		t.Fatalf("turn budget prompt not clean modal input: total=%d cap=%d focused=%v\n%s", s.overlayTotal, s.overlayCap, s.focusedIsEditor, s.frameText)
	}
}

func filmStepWorkflowRowAndUnwindClean(t *testing.T, p *prodInputScenario) {
	t.Helper()
	filmStepWorkflowRowOpensAndCloses(t, p)
	filmStepUnwindToCleanEditor(t, p)
}

func filmStepWorkflowRowOpensAndCloses(t *testing.T, p *prodInputScenario) {
	t.Helper()
	p.key(tui.KeyEscape)
	waitTeamFilmCond(t, p, "Esc from Defaults reaches team detail selector", func(s modalSnap) bool {
		return s.activeSel != nil && isTeamDetailVals(filmstripSelectorValues(p))
	})

	p.pickFilter("workflow", "")
	waitTeamFilmCond(t, p, "Workflow list selector", func(s modalSnap) bool {
		vals := filmstripSelectorValues(p)
		return s.activeSel != nil && strings.Contains(s.frameText, "Workflow for qa-pair") && (filmstripHasValue(vals, "__add_stage__") || filmstripHasValue(vals, "__back__"))
	})
	assertFrameContains(t, captureTeamFilm(p, "teams/workflow-row-intact"), "Workflow")
	p.key(tui.KeyEscape)
	waitTeamFilmCond(t, p, "Esc from Workflow returns to team detail selector", func(s modalSnap) bool {
		return s.activeSel != nil && isTeamDetailVals(filmstripSelectorValues(p)) && !strings.Contains(s.frameText, "Workflow for qa-pair")
	})
}

func filmStepUnwindToCleanEditor(t *testing.T, p *prodInputScenario) {
	t.Helper()
	for i := 0; i < 8; i++ {
		s := p.assertInvariants("final unwind check")
		if isCleanEditorModalSnap(s) {
			captureTeamFilm(p, "teams/unwound-clean-editor")
			return
		}
		p.key(tui.KeyEscape)
	}
	s := p.assertInvariants("after final unwind")
	if s.overlayTotal != 0 || s.pending || !s.focusedIsEditor {
		t.Fatalf("failed to unwind cleanly to editor: total=%d pending=%v focused=%v\n%s", s.overlayTotal, s.pending, s.focusedIsEditor, s.frameText)
	}
}

func isCleanEditorModalSnap(s modalSnap) bool {
	return s.overlayTotal == 0 && !s.pending && s.focusedIsEditor && !strings.Contains(s.editorTitle, "┨")
}
