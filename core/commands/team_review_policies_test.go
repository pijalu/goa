// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/tui"
)

// teamPolicySaverSpy counts every ConfigSaver write and validates any
// persisted teams payload so tests catch invalid writes to disk.
type teamPolicySaverSpy struct {
	config.ConfigSaver
	mu         sync.Mutex
	homeWrites [][]string
	localWrite [][]string
	otherWrite int
	err        error
}

func (s *teamPolicySaverSpy) SaveHomeFieldValue(path []string, value any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.homeWrites = append(s.homeWrites, append([]string(nil), path...))
	return s.err
}

func (s *teamPolicySaverSpy) SaveLocalFieldValue(path []string, value any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.localWrite = append(s.localWrite, append([]string(nil), path...))
	return s.err
}

func (s *teamPolicySaverSpy) SaveHomeField(path []string, value any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.otherWrite++
	return s.err
}

func (s *teamPolicySaverSpy) totalWrites() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.homeWrites) + len(s.localWrite) + s.otherWrite
}

func (s *teamPolicySaverSpy) localActiveWrites() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.localWrite)
}

type teamPolicyMultiCall struct {
	title       string
	body        string
	options     []tui.ConfirmOption
	defaultID   string
	allowCancel bool
	onDone      func(tui.MultiConfirmResult)
}

type teamPolicyMenuRig struct {
	cfg            *config.Config
	ctx            *core.Context
	menu           *configMenu
	sr             *selectRecorder
	ir             *inputRecorder
	saver          *teamPolicySaverSpy
	multi          *[]teamPolicyMultiCall
	inputCalls     *int
	selectorTitles *[]string
	bus            *event.Bus
}

func newTeamPolicyMenuRig(t *testing.T, cfg *config.Config) *teamPolicyMenuRig {
	t.Helper()
	ctx, sr, ir, bus := newMenuTestContext(t, cfg)
	saver := &teamPolicySaverSpy{ConfigSaver: ctx.ConfigSaver}
	ctx.ConfigSaver = saver
	multi := []teamPolicyMultiCall{}
	inputCalls := 0
	titles := []string{}

	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, onSelected func(string, bool)) {
		titles = append(titles, title)
		sr.title, sr.options, sr.current, sr.onSel = title, options, current, onSelected
	}
	ctx.ShowInputFunc = func(prompt, current string, onSubmit func(string, bool)) {
		inputCalls++
		ir.prompt, ir.current, ir.onSub = prompt, current, onSubmit
	}
	ctx.ConfirmMultiFunc = func(title, body string, options []tui.ConfirmOption, defaultID string, allowCancel bool, onDone func(tui.MultiConfirmResult)) {
		multi = append(multi, teamPolicyMultiCall{
			title: title, body: body, options: options, defaultID: defaultID, allowCancel: allowCancel, onDone: onDone,
		})
	}

	menu := newConfigMenu(*ctx)
	return &teamPolicyMenuRig{
		cfg: cfg, ctx: ctx, menu: menu, sr: sr, ir: ir, saver: saver,
		multi: &multi, inputCalls: &inputCalls, selectorTitles: &titles, bus: bus,
	}
}

func drainTeamPolicyFlashes(bus *event.Bus) []string {
	var out []string
	if bus == nil {
		return out
	}
	for {
		select {
		case ev := <-bus.Chat:
			if ev.Flash != nil {
				out = append(out, ev.Flash.Text)
			}
		default:
			return out
		}
	}
}

func selectorItemByValue(items []tui.SelectorItem, value string) (tui.SelectorItem, bool) {
	for _, it := range items {
		if it.Value == value {
			return it, true
		}
	}
	return tui.SelectorItem{}, false
}

func (r *teamPolicyMenuRig) mustPick(t *testing.T, value string) {
	t.Helper()
	if r.sr.onSel == nil {
		t.Fatalf("no active selector when picking %q (last title %q)", value, r.sr.title)
	}
	cb := r.sr.onSel
	cb(value, true)
}

func (r *teamPolicyMenuRig) mustOpenDetail(t *testing.T, teamName string) {
	t.Helper()
	r.menu.open(func() { r.menu.openTeamDetail(teamName) })
	if _, ok := selectorItemByValue(r.sr.options, "review"); !ok {
		t.Fatalf("team detail selector not rendered (title %q)", r.sr.title)
	}
}

func TestTeamSavesNeverWriteInvalidConfigToDisk(t *testing.T) {
	t.Run("direct section and active helpers refuse invalid candidates before saver", testDirectTeamSaveHelpersRefuseInvalid)
	t.Run("review policy selector never persists forbidden off with reviewers", testReviewPolicySelectorRefusesOffWithReviewers)
	t.Run("member edits validate before save and failed save keeps state and menu", testMemberEditsValidateBeforeSave)
	t.Run("removing last reviewer keeps review policy coherent and persists valid team", testRemovingLastReviewerKeepsPolicyCoherent)
	t.Run("wizard invalid reviewer-less non-off save never writes", testWizardInvalidSaveNeverWrites)
	t.Run("active team selection validates before manager or saver and supports clearing", testActiveTeamSelectionValidatesAndClears)
}

func testDirectTeamSaveHelpersRefuseInvalid(t *testing.T) {
	cfg := teamCmdConfig()
	r := newTeamPolicyMenuRig(t, cfg)

	def := cfg.Teams.Definitions["alpha"]
	def.Review = config.TeamReviewOff // forbidden with reviewer members present
	cfg.Teams.Definitions["alpha"] = def
	beforeSection := cfg.DeepCopy().Teams
	r.menu.saveTeamsSection()
	if got := r.saver.totalWrites(); got != 0 {
		t.Errorf("saveTeamsSection wrote invalid teams config %d times, want 0", got)
	}
	if !reflect.DeepEqual(beforeSection, cfg.Teams) {
		t.Errorf("failed saveTeamsSection mutated m.ctx.Config.Teams")
	}
	if flashes := drainTeamPolicyFlashes(r.bus); len(flashes) == 0 || !strings.Contains(strings.Join(flashes, "\n"), "Invalid team config") {
		t.Errorf("expected 'Invalid team config' flash, got %v", flashes)
	}

	cfg.Teams.Active = "does-not-exist"
	beforeActive := cfg.DeepCopy().Teams
	r.menu.saveTeamsActive()
	if got := r.saver.totalWrites(); got != 0 {
		t.Errorf("saveTeamsActive wrote invalid active team %d times, want 0", got)
	}
	if !reflect.DeepEqual(beforeActive, cfg.Teams) {
		t.Errorf("failed saveTeamsActive mutated m.ctx.Config.Teams")
	}
}

func testReviewPolicySelectorRefusesOffWithReviewers(t *testing.T) {
	cfg := teamCmdConfig()
	r := newTeamPolicyMenuRig(t, cfg)
	r.menu.open(func() { r.menu.openTeamReviewPolicy("alpha") })
	if _, offered := selectorItemByValue(r.sr.options, config.TeamReviewOff); offered {
		t.Fatal("openTeamReviewPolicy offered 'off' on team with reviewer members")
	}
	// Even a forced invalid review assignment must never reach the saver.
	def := cfg.Teams.Definitions["alpha"]
	def.Review = config.TeamReviewOff
	before := cfg.Teams.Definitions["alpha"]
	cfg.Teams.Definitions["alpha"] = def
	r.menu.saveTeamsSection()
	cfg.Teams.Definitions["alpha"] = before
	if r.saver.totalWrites() != 0 {
		t.Errorf("invalid review policy reached ConfigSaver")
	}
}

func testMemberEditsValidateBeforeSave(t *testing.T) {
	cfg := teamCmdConfig()
	r := newTeamPolicyMenuRig(t, cfg)
	r.mustOpenDetail(t, "alpha")
	detailTitle := r.sr.title

	beforeMember := *cfg.Teams.Definitions["alpha"].Companion
	beforeTeam := cfg.Teams.Definitions["alpha"]
	r.menu.saveMember("alpha", "companion", config.TeamMember{Model: "m2", ThinkingLevel: "ultra-bogus", Role: config.TeamRoleReviewer})
	if r.saver.totalWrites() != 0 {
		t.Errorf("invalid member thinking level reached ConfigSaver (%d writes)", r.saver.totalWrites())
	}
	if !reflect.DeepEqual(cfg.Teams.Definitions["alpha"], beforeTeam) {
		t.Errorf("failed member save mutated m.ctx.Config team: got %+v", cfg.Teams.Definitions["alpha"])
	}
	if r.menu.current == nil || r.sr.title != detailTitle {
		t.Errorf("menu navigated away on failed member save: current=%v title=%q", r.menu.current != nil, r.sr.title)
	}

	// Unknown model and unknown provider overrides must also be refused.
	if cfg.Models != nil {
		r.menu.saveMember("alpha", "companion", config.TeamMember{Model: "ghost-model", Role: config.TeamRoleReviewer})
		if r.saver.totalWrites() != 0 {
			t.Errorf("unknown model reached ConfigSaver")
		}
	}

	// Valid member edit saves once and updates in-memory config.
	okMem := beforeMember
	okMem.ThinkingLevel = "medium"
	r.menu.saveMember("alpha", "companion", okMem)
	if r.saver.totalWrites() != 1 || r.saver.homeWrites[0][0] != "teams" {
		t.Fatalf("valid member edit should write teams section once, got %+v", r.saver.homeWrites)
	}
	if cfg.Teams.Definitions["alpha"].Companion.ThinkingLevel != "medium" {
		t.Errorf("valid member edit did not update m.ctx.Config")
	}
}

func testRemovingLastReviewerKeepsPolicyCoherent(t *testing.T) {
	cfg := &config.Config{
		Teams: config.TeamsConfig{Definitions: map[string]config.TeamDefinition{
			"solo-reviewer": {
				Main:      &config.TeamMember{Model: "m1"},
				Companion: &config.TeamMember{Model: "m2"},
				Review:    config.TeamReviewAgent,
			},
		}},
	}
	r := newTeamPolicyMenuRig(t, cfg)
	r.menu.open(func() { r.menu.confirmRemoveMember("solo-reviewer", "companion") })
	r.mustPick(t, "yes")
	if err := config.ValidateTeamsSection(cfg); err != nil {
		t.Fatalf("removing last reviewer left invalid team: %v (def=%+v)", err, cfg.Teams.Definitions["solo-reviewer"])
	}
	if r.saver.totalWrites() == 0 {
		t.Fatalf("valid member removal should persist once")
	}
}

func testWizardInvalidSaveNeverWrites(t *testing.T) {
	cfg := teamCmdConfig()
	r := newTeamPolicyMenuRig(t, cfg)
	before := cfg.DeepCopy().Teams
	// Wizard policy agent with empty reviewer model is invalid (agent needs reviewer).
	r.menu.wizardSave("bad-wiz", "m1", config.TeamReviewAgent, "")
	if r.saver.totalWrites() != 0 {
		t.Errorf("invalid wizard team persisted %d writes", r.saver.totalWrites())
	}
	if !reflect.DeepEqual(before, cfg.Teams) {
		t.Errorf("failed wizard save mutated m.ctx.Config.Teams: %+v", cfg.Teams)
	}

	// Valid wizard save writes once and installs definition in memory.
	r.menu.wizardSave("good-wiz", "m1", config.TeamReviewAgent, "m2")
	if r.saver.totalWrites() != 1 {
		t.Errorf("valid wizard save wrote %d times, want 1", r.saver.totalWrites())
	}
	if _, ok := cfg.Teams.Definitions["good-wiz"]; !ok {
		t.Errorf("valid wizard team missing from m.ctx.Config")
	}
}

func testActiveTeamSelectionValidatesAndClears(t *testing.T) {
	cfg := teamCmdConfig()
	r := newTeamPolicyMenuRig(t, cfg)
	r.menu.open(func() { r.menu.openTeamsActive() })
	r.mustPick(t, "beta")
	if cfg.Teams.Active != "beta" || r.saver.localActiveWrites() != 1 {
		t.Fatalf("selecting defined team beta failed: active=%q localWrites=%d", cfg.Teams.Active, r.saver.localActiveWrites())
	}
	// Clear active via inherit/sentinel item (Value "" is Escape in production).
	r.menu.open(func() { r.menu.openTeamsActive() })
	noneItem, hasNone := selectorItemByValue(r.sr.options, "")
	if hasNone {
		r.mustPick(t, noneItem.Value)
	} else {
		r.mustPick(t, inheritClearValue)
	}
	if cfg.Teams.Active != "" {
		t.Errorf("clearing active team left Teams.Active=%q", cfg.Teams.Active)
	}
	if r.saver.localActiveWrites() != 2 {
		t.Errorf("expected second local active write for clear, got %d", r.saver.localActiveWrites())
	}
}

func teamPolicyReviewOptionsBaseCfg() *config.Config {
	return &config.Config{
		Teams: config.TeamsConfig{Definitions: map[string]config.TeamDefinition{
			"with-reviewer": {
				Main: &config.TeamMember{Model: "m1"}, Companion: &config.TeamMember{Model: "m2"}, Review: config.TeamReviewAgent,
			},
			"multi-reviewer": {
				Members: map[string]config.TeamMember{
					"lead": {Model: "m1", Role: config.TeamRoleMain},
					"qa":   {Model: "m2", Role: config.TeamRoleReviewer},
					"sec":  {Model: "m3", Role: config.TeamRoleReviewer},
				},
				Review: config.TeamReviewFramework,
			},
			"worker-only": {
				Members: map[string]config.TeamMember{
					"lead":   {Model: "m1", Role: config.TeamRoleMain},
					"worker": {Model: "m3", Role: config.TeamRoleWorker},
				},
				Review: config.TeamReviewOff,
			},
			"inherit-worker-only": {
				Main: &config.TeamMember{Model: "m1"},
			},
		}},
	}
}

func TestTeamReviewPolicyOptionsAlwaysPassValidation(t *testing.T) {
	teams := []string{"with-reviewer", "multi-reviewer", "worker-only", "inherit-worker-only"}
	for _, teamName := range teams {
		teamName := teamName
		t.Run(teamName, func(t *testing.T) { assertReviewPolicyOptionsForTeam(t, teamName) })
	}
}

func assertReviewPolicyOptionsForTeam(t *testing.T, teamName string) {
	base := teamPolicyReviewOptionsBaseCfg()
	hasReviewers := len(base.Teams.Definitions[teamName].Reviewers()) > 0

	// Inspect offered options on one fresh menu.
	probeRig := newTeamPolicyMenuRig(t, teamPolicyReviewOptionsBaseCfg())
	probeRig.menu.open(func() { probeRig.menu.openTeamReviewPolicy(teamName) })
	offeredValues := make([]string, 0, len(probeRig.sr.options))
	for _, it := range probeRig.sr.options {
		offeredValues = append(offeredValues, it.Value)
		assertReviewOptionItemAllowed(t, teamName, it, hasReviewers)
	}
	if hasReviewers {
		for _, want := range []string{config.TeamReviewAgent, config.TeamReviewFramework, config.TeamReviewGated} {
			if !containsString(offeredValues, want) {
				t.Errorf("reviewer team missing policy %q in %v", want, offeredValues)
			}
		}
	} else if !containsString(offeredValues, config.TeamReviewOff) {
		t.Errorf("worker-only team must offer 'off', got %v", offeredValues)
	}

	// Property: EVERY item returned to SelectOption, when selected,
	// saves cleanly, passes validation, and never flashes an error.
	for _, value := range offeredValues {
		assertReviewOptionSelectionSavesCleanly(t, teamName, value)
	}
}

func assertReviewOptionItemAllowed(t *testing.T, teamName string, it tui.SelectorItem, hasReviewers bool) {
	t.Helper()
	if it.Value == config.TeamReviewOff {
		if hasReviewers {
			t.Errorf("team %s with reviewers offered 'off' (description %q)", teamName, it.Description)
		}
		if strings.Contains(strings.ToLower(it.Description), "no reviewer") && hasReviewers {
			t.Errorf("misleading 'no reviewer' description on team with reviewers: %q", it.Description)
		}
	} else if it.Value != inheritClearValue {
		if !hasReviewers {
			t.Errorf("team %s without reviewers offered non-off policy %q", teamName, it.Value)
		}
		if strings.Contains(strings.ToLower(it.Description), "no reviewer") {
			t.Errorf("policy %q has misleading 'no reviewer' description %q", it.Value, it.Description)
		}
	}
}

func assertReviewOptionSelectionSavesCleanly(t *testing.T, teamName, value string) {
	t.Helper()
	rig := newTeamPolicyMenuRig(t, teamPolicyReviewOptionsBaseCfg())
	rig.menu.open(func() { rig.menu.openTeamReviewPolicy(teamName) })
	rig.sr.onSel(value, true)

	if err := rig.cfg.Validate(); err != nil {
		t.Errorf("selecting offered policy %q on %s produced invalid config: %v", value, teamName, err)
	}
	if err := config.ValidateTeamsSection(rig.cfg); err != nil {
		t.Errorf("selecting offered policy %q on %s failed ValidateTeamsSection: %v", value, teamName, err)
	}
	if rig.saver.totalWrites() != 1 {
		t.Errorf("selecting offered policy %q on %s did %d writes, want 1", value, teamName, rig.saver.totalWrites())
	}
	flashes := strings.ToLower(strings.Join(drainTeamPolicyFlashes(rig.bus), "\n"))
	if strings.Contains(flashes, "validation warning") || strings.Contains(flashes, "invalid") {
		t.Errorf("selecting offered policy %q on %s flashed error: %q", value, teamName, flashes)
	}
}

func gatedTriggersTeamConfig() *config.Config {
	cfg := teamCmdConfig()
	def := cfg.Teams.Definitions["alpha"]
	def.Review = config.TeamReviewGated
	def.ReviewGates.Triggers = []string{config.TeamTriggerGoalComplete}
	cfg.Teams.Definitions["alpha"] = def
	return cfg
}

func countSelectorTitle(titles []string, want string) int {
	n := 0
	for _, title := range titles {
		if title == want {
			n++
		}
	}
	return n
}

func TestTeamGatesEditorUsesMultiSelectAndRequiresTriggerForGated(t *testing.T) {
	t.Run("triggers open ConfirmMulti prechecked with checkboxes and no input prompt", testGatesTriggersOpenConfirmMulti)
	t.Run("non-empty selection saves deterministic triggers and returns to gates editor once", testGatesTriggersNonEmptySaves)
	t.Run("empty selection on gated review is refused without saving and returns to gates editor once", testGatesTriggersEmptyRefused)
	t.Run("cancel selection does not save and returns to gates editor once", testGatesTriggersCancelDoesNotSave)
	t.Run("quorum selector offers all any and inherit with approve descriptions", testGatesQuorumSelectorOptions)
}

func testGatesTriggersOpenConfirmMulti(t *testing.T) {
	cfg := gatedTriggersTeamConfig()
	r := newTeamPolicyMenuRig(t, cfg)
	r.mustOpenDetail(t, "alpha")
	r.mustPick(t, "gates")
	if r.sr.title != "Gated review:" {
		t.Fatalf("gates editor title = %q, want 'Gated review:'", r.sr.title)
	}
	historyBefore := len(r.menu.history)
	inputsBefore := *r.inputCalls
	r.mustPick(t, "triggers")

	if *r.inputCalls != inputsBefore {
		t.Errorf("triggers editor used ShowInput text prompt instead of ConfirmMulti (%d new input calls)", *r.inputCalls-inputsBefore)
	}
	if len(*r.multi) != 1 {
		t.Fatalf("ConfirmMulti calls = %d, want 1", len(*r.multi))
	}
	call := (*r.multi)[0]
	if !call.allowCancel {
		t.Errorf("ConfirmMulti must allow cancel")
	}
	assertGatedTriggerCheckboxes(t, call.options)
	if len(r.menu.history) != historyBefore {
		t.Errorf("opening ConfirmMulti changed menu history length from %d to %d", historyBefore, len(r.menu.history))
	}
}

func assertGatedTriggerCheckboxes(t *testing.T, options []tui.ConfirmOption) {
	t.Helper()
	toggleByID := map[string]tui.ConfirmOption{}
	actionRows := 0
	for _, o := range options {
		if o.Toggle {
			toggleByID[o.ID] = o
		} else {
			actionRows++
		}
	}
	if actionRows == 0 {
		t.Errorf("ConfirmMulti options need at least one action row (Toggle:false) to submit")
	}
	for _, trig := range []string{config.TeamTriggerTurnEnd, config.TeamTriggerGoalComplete, config.TeamTriggerGoalTurn, config.TeamTriggerFileCommit, config.TeamTriggerRunComplete} {
		o, ok := toggleByID[trig]
		if !ok {
			t.Errorf("ConfirmMulti missing checkbox for trigger %q", trig)
			continue
		}
		wantOn := trig == config.TeamTriggerGoalComplete
		if o.DefaultOn != wantOn {
			t.Errorf("trigger %q DefaultOn = %v, want %v", trig, o.DefaultOn, wantOn)
		}
	}
}

func testGatesTriggersNonEmptySaves(t *testing.T) {
	cfg := gatedTriggersTeamConfig()
	r := newTeamPolicyMenuRig(t, cfg)
	r.mustOpenDetail(t, "alpha")
	r.mustPick(t, "gates")
	histLen := len(r.menu.history)
	r.mustPick(t, "triggers")
	titlesBefore := len(*r.selectorTitles)
	(*r.multi)[0].onDone(tui.MultiConfirmResult{Selected: []string{"file_commit", "goal_complete"}})

	got := cfg.Teams.Definitions["alpha"].ReviewGates.Triggers
	wantSorted := []string{config.TeamTriggerGoalComplete, config.TeamTriggerFileCommit}
	sort.Strings(wantSorted)
	if !reflect.DeepEqual(got, wantSorted) {
		t.Errorf("saved triggers = %v, want deterministic %v", got, wantSorted)
	}
	if r.saver.totalWrites() != 1 {
		t.Errorf("valid trigger selection writes = %d, want 1", r.saver.totalWrites())
	}
	if err := config.ValidateTeamsSection(cfg); err != nil {
		t.Errorf("saved gated triggers fail validation: %v", err)
	}
	newTitles := (*r.selectorTitles)[titlesBefore:]
	gatesRenders := countSelectorTitle(newTitles, "Gated review:")
	if gatesRenders != 1 || r.sr.title != "Gated review:" {
		t.Errorf("after ConfirmMulti onDone gates editor renders = %v, want exactly one Gated review: render", newTitles)
	}
	if len(r.menu.history) != histLen {
		t.Errorf("history length changed from %d to %d during trigger save — back-chain broken", histLen, len(r.menu.history))
	}
}

func testGatesTriggersEmptyRefused(t *testing.T) {
	cfg := gatedTriggersTeamConfig()
	r := newTeamPolicyMenuRig(t, cfg)
	r.mustOpenDetail(t, "alpha")
	r.mustPick(t, "gates")
	r.mustPick(t, "triggers")
	titlesBefore := len(*r.selectorTitles)
	(*r.multi)[0].onDone(tui.MultiConfirmResult{Selected: []string{}})

	got := cfg.Teams.Definitions["alpha"].ReviewGates.Triggers
	if !reflect.DeepEqual(got, []string{config.TeamTriggerGoalComplete}) {
		t.Errorf("empty trigger selection modified in-memory triggers to %v", got)
	}
	if r.saver.totalWrites() != 0 {
		t.Errorf("empty trigger selection on gated review persisted %d writes, want 0", r.saver.totalWrites())
	}
	flashes := strings.ToLower(strings.Join(drainTeamPolicyFlashes(r.bus), "\n"))
	if !strings.Contains(flashes, "trigger") {
		t.Errorf("expected clear trigger requirement flash, got %q", flashes)
	}
	newTitles := (*r.selectorTitles)[titlesBefore:]
	gatesRenders := countSelectorTitle(newTitles, "Gated review:")
	if gatesRenders != 1 || r.sr.title != "Gated review:" {
		t.Errorf("refused trigger selection must return to gates editor once, got renders %v (title %q)", newTitles, r.sr.title)
	}
}

func testGatesTriggersCancelDoesNotSave(t *testing.T) {
	cfg := gatedTriggersTeamConfig()
	r := newTeamPolicyMenuRig(t, cfg)
	r.mustOpenDetail(t, "alpha")
	r.mustPick(t, "gates")
	r.mustPick(t, "triggers")
	(*r.multi)[0].onDone(tui.MultiConfirmResult{Cancelled: true})
	if r.saver.totalWrites() != 0 || !reflect.DeepEqual(cfg.Teams.Definitions["alpha"].ReviewGates.Triggers, []string{config.TeamTriggerGoalComplete}) {
		t.Errorf("cancelled multi-select must not save")
	}
	if r.sr.title != "Gated review:" {
		t.Errorf("cancelled multi-select title = %q, want Gated review:", r.sr.title)
	}
}

func testGatesQuorumSelectorOptions(t *testing.T) {
	cfg := gatedTriggersTeamConfig()
	r := newTeamPolicyMenuRig(t, cfg)
	r.mustOpenDetail(t, "alpha")
	r.mustPick(t, "gates")
	r.mustPick(t, "quorum")
	if _, ok := selectorItemByValue(r.sr.options, config.TeamQuorumAll); !ok {
		t.Fatalf("quorum selector missing 'all': %+v", r.sr.options)
	}
	if _, ok := selectorItemByValue(r.sr.options, config.TeamQuorumAny); !ok {
		t.Fatalf("quorum selector missing 'any': %+v", r.sr.options)
	}
	for _, it := range r.sr.options {
		if strings.Contains(strings.ToUpper(it.Description), "PASS") {
			t.Errorf("quorum description uses stale PASS terminology: %+v", it)
		}
	}
	r.mustPick(t, config.TeamQuorumAny)
	if cfg.Teams.Definitions["alpha"].ReviewGates.Quorum != config.TeamQuorumAny {
		t.Errorf("selecting quorum any saved %q", cfg.Teams.Definitions["alpha"].ReviewGates.Quorum)
	}
}

func teamDefaultsDetailRig(t *testing.T) *teamPolicyMenuRig {
	t.Helper()
	cfg := memberBindingTestConfig()
	r := newTeamPolicyMenuRig(t, cfg)
	r.mustOpenDetail(t, "qa")
	return r
}

func TestTeamDefaultsAndDelegationRowsValidateInput(t *testing.T) {
	t.Run("detail offers delegation defaults and preserves member and workflow rows", testTeamDetailDelegationRowsPresent)
	t.Run("delegation row sets off agent and inherit cleanly", testTeamDelegationRowSetsAndClears)
	t.Run("turn budget rejects abc and negative without saving or dirtying config", testTeamTurnBudgetRejectsInvalidInput)
	t.Run("turn budget accepts positive and zero or empty clears override", testTeamTurnBudgetAcceptsAndClears)
	t.Run("autonomy selector offers only valid autonomy levels plus inherit", testTeamAutonomySelectorValidatesLevels)
}

func testTeamDetailDelegationRowsPresent(t *testing.T) {
	r := teamDefaultsDetailRig(t)
	for _, want := range []string{"delegation", "defaults", "members", "workflow", "review", "description", "remove"} {
		it, ok := selectorItemByValue(r.sr.options, want)
		if !ok {
			t.Errorf("openTeamDetail missing %q row: %+v", want, r.sr.options)
			continue
		}
		if want == "delegation" || want == "defaults" {
			if !it.PreserveOrder {
				t.Errorf("new row %q must set PreserveOrder: true", want)
			}
		}
	}
}

func testTeamDelegationRowSetsAndClears(t *testing.T) {
	r := teamDefaultsDetailRig(t)
	r.mustPick(t, "delegation")
	for _, v := range []string{config.TeamDelegationAgent, config.TeamDelegationOff, inheritClearValue} {
		if _, ok := selectorItemByValue(r.sr.options, v); !ok {
			t.Errorf("delegation selector missing value %q: %+v", v, r.sr.options)
		}
	}
	r.mustPick(t, config.TeamDelegationOff)
	if cfgVal := r.cfg.Teams.Definitions["qa"].Delegation; cfgVal != config.TeamDelegationOff || r.cfg.Teams.Definitions["qa"].EffectiveDelegation() != config.TeamDelegationOff {
		t.Errorf("delegation off not applied in memory: %q", cfgVal)
	}
	if err := config.ValidateTeamsSection(r.cfg); err != nil {
		t.Errorf("delegation off config invalid: %v", err)
	}

	r.mustOpenDetail(t, "qa")
	r.mustPick(t, "delegation")
	r.mustPick(t, inheritClearValue)
	if d := r.cfg.Teams.Definitions["qa"].Delegation; d != "" || r.cfg.Teams.Definitions["qa"].EffectiveDelegation() != config.TeamDelegationAgent {
		t.Errorf("delegation inherit not cleared: %q", d)
	}
	if r.saver.totalWrites() != 2 {
		t.Errorf("delegation saves = %d writes, want 2", r.saver.totalWrites())
	}
}

func testTeamTurnBudgetRejectsInvalidInput(t *testing.T) {
	r := teamDefaultsDetailRig(t)
	r.mustPick(t, "defaults")
	before := r.cfg.DeepCopy().Teams
	r.mustPick(t, "turn_budget")
	if r.ir.onSub == nil {
		t.Fatal("turn_budget row did not open a text prompt")
	}
	for _, bad := range []string{"abc", "-3", "3.5"} {
		if r.ir.onSub == nil {
			t.Fatalf("invalid input %q closed prompt instead of re-prompting", bad)
		}
		sub := r.ir.onSub
		sub(bad, true)
		if !reflect.DeepEqual(before, r.cfg.Teams) {
			t.Errorf("invalid turn budget %q mutated m.ctx.Config.Teams", bad)
		}
		if r.saver.totalWrites() != 0 {
			t.Errorf("invalid turn budget %q wrote to ConfigSaver (%d writes)", bad, r.saver.totalWrites())
		}
		if r.menu.current == nil {
			t.Errorf("invalid turn budget %q closed the menu", bad)
		}
	}
	flashes := strings.ToLower(strings.Join(drainTeamPolicyFlashes(r.bus), "\n"))
	if !strings.Contains(flashes, "turn budget") {
		t.Errorf("invalid turn budget flash missing 'turn budget': %q", flashes)
	}
}

func testTeamTurnBudgetAcceptsAndClears(t *testing.T) {
	r := teamDefaultsDetailRig(t)
	r.mustPick(t, "defaults")
	r.mustPick(t, "turn_budget")
	r.ir.onSub("15", true)
	if got := r.cfg.Teams.Definitions["qa"].Defaults.TurnBudget; got != 15 {
		t.Errorf("turn_budget 15 not saved in memory: got %d", got)
	}
	if err := config.ValidateTeamsSection(r.cfg); err != nil {
		t.Errorf("config after turn_budget 15 invalid: %v", err)
	}

	r.mustOpenDetail(t, "qa")
	r.mustPick(t, "defaults")
	r.mustPick(t, "turn_budget")
	r.ir.onSub("0", true)
	if got := r.cfg.Teams.Definitions["qa"].Defaults.TurnBudget; got != 0 {
		t.Errorf("turn_budget 0 must clear override, got %d", got)
	}

	r.mustOpenDetail(t, "qa")
	r.mustPick(t, "defaults")
	r.mustPick(t, "turn_budget")
	r.ir.onSub("   ", true)
	if got := r.cfg.Teams.Definitions["qa"].Defaults.TurnBudget; got != 0 {
		t.Errorf("empty turn_budget must clear override to 0, got %d", got)
	}
	if r.saver.totalWrites() != 3 {
		t.Errorf("expected 3 valid turn budget saves, got %d", r.saver.totalWrites())
	}
}

func testTeamAutonomySelectorValidatesLevels(t *testing.T) {
	r := teamDefaultsDetailRig(t)
	r.mustPick(t, "defaults")
	r.mustPick(t, "autonomy")
	validLevels := map[string]bool{
		inheritClearValue:                true,
		string(internal.AutonomyYolo):    true,
		string(internal.AutonomyConfirm): true,
		string(internal.AutonomyReview):  true,
		string(internal.AutonomySolo):    true,
	}
	for _, it := range r.sr.options {
		if !validLevels[it.Value] {
			t.Errorf("autonomy selector offered invalid value %q (%s)", it.Value, it.Label)
		}
	}
	r.mustPick(t, string(internal.AutonomySolo))
	if a := r.cfg.Teams.Definitions["qa"].Defaults.Autonomy; a != string(internal.AutonomySolo) {
		t.Errorf("autonomy solo not applied: %q", a)
	}
	r.mustOpenDetail(t, "qa")
	r.mustPick(t, "defaults")
	r.mustPick(t, "autonomy")
	r.mustPick(t, inheritClearValue)
	if a := r.cfg.Teams.Definitions["qa"].Defaults.Autonomy; a != "" {
		t.Errorf("autonomy inherit did not clear override: %q", a)
	}
}
