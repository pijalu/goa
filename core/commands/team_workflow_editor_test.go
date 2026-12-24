// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/event"
	"gopkg.in/yaml.v3"
)

type workflowHomeSaverSpy struct {
	config.ConfigSaver
	mu        sync.Mutex
	homePaths [][]string
}

func (s *workflowHomeSaverSpy) SaveHomeFieldValue(path []string, value any) error {
	s.mu.Lock()
	s.homePaths = append(s.homePaths, append([]string(nil), path...))
	s.mu.Unlock()
	return s.ConfigSaver.SaveHomeFieldValue(path, value)
}

func (s *workflowHomeSaverSpy) teamSaveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, p := range s.homePaths {
		if len(p) == 1 && p[0] == "teams" {
			n++
		}
	}
	return n
}

type workflowEditorRig struct {
	cfg     *config.Config
	menu    *configMenu
	sr      *selectRecorder
	ir      *inputRecorder
	bus     *event.Bus
	loader  *config.CascadeLoader
	spy     *workflowHomeSaverSpy
	homeDir string
}

func newWorkflowEditorRig(t *testing.T) *workflowEditorRig {
	t.Helper()
	cfg := &config.Config{}
	cfg.Teams.Definitions = map[string]config.TeamDefinition{
		"qa-pair": {
			Members: map[string]config.TeamMember{
				"lead":  {Role: config.TeamRoleMain, Model: "m1"},
				"coder": {Role: config.TeamRoleWorker, Model: "m2"},
				"qa":    {Role: config.TeamRoleReviewer, Model: "m3"},
			},
			Review: config.TeamReviewFramework,
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("base test config must validate cleanly: %v", err)
	}
	ctx, sr, ir, bus := newMenuTestContext(t, cfg)
	goaHome := t.TempDir()
	t.Setenv("GOA_HOME", goaHome)
	loader := config.NewCascadeLoader(t.TempDir(), "", nil)
	spy := &workflowHomeSaverSpy{ConfigSaver: loader}
	ctx.ConfigSaver = spy
	menu := newConfigMenu(*ctx)
	return &workflowEditorRig{
		cfg: cfg, menu: menu, sr: sr, ir: ir, bus: bus,
		loader: loader, spy: spy, homeDir: goaHome,
	}
}

func (r *workflowEditorRig) pickByLabel(t *testing.T, label string) {
	t.Helper()
	for _, it := range r.sr.options {
		if it.Label == label {
			if r.sr.onSel == nil {
				t.Fatalf("selector %q has nil callback", r.sr.title)
			}
			r.sr.onSel(it.Value, true)
			return
		}
	}
	t.Fatalf("label %q not found in selector %q (options: %v)", label, r.sr.title, r.optionValues())
}

func (r *workflowEditorRig) optionValues() []string {
	out := make([]string, 0, len(r.sr.options))
	for _, it := range r.sr.options {
		out = append(out, it.Value)
	}
	return out
}

func (r *workflowEditorRig) optionLabels() []string {
	out := make([]string, 0, len(r.sr.options))
	for _, it := range r.sr.options {
		out = append(out, it.Label)
	}
	return out
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func (r *workflowEditorRig) drainFlashes() []string {
	var out []string
	for {
		select {
		case ev := <-r.bus.Chat:
			if ev.Flash != nil {
				out = append(out, ev.Flash.Text)
			}
		default:
			return out
		}
	}
}

func (r *workflowEditorRig) workflow() []config.TeamWorkflowStage {
	return r.cfg.Teams.Definitions["qa-pair"].Workflow
}

func TestTeamWorkflowEditorBuildsValidStagesAndRefusesInvalidLoopBack(t *testing.T) {
	t.Run("team detail row opens editor and builds valid stages with YAML round-trip", testWorkflowEditorBuildsAndRoundTrips)
	t.Run("candidate save refuses invalid loops and members before ConfigSaver", testWorkflowEditorCandidateRefusesInvalidBeforeSave)
	t.Run("loop selector lists none and earlier stages only", testWorkflowEditorLoopSelectorOnlyEarlier)
	t.Run("move and remove refuse breaking loop_back_to and allow valid ones", testWorkflowEditorMoveRemoveLoopSafety)
}

func testWorkflowEditorBuildsAndRoundTrips(t *testing.T) {
	r := newWorkflowEditorRig(t)
	wfEditorCheckDetailWorkflowRow(t, r)
	wfEditorAddFirstStageMember(t, r)
	wfEditorCheckFirstStagePrompts(t, r)
	wfEditorAddSecondStageAndCheckMaxIterations(t, r)
	wfEditorAddThirdStageAndCheckBuiltDef(t, r)
	wfEditorCheckDetailLabelAndYAMLRoundTrip(t, r)
}

func wfEditorCheckDetailWorkflowRow(t *testing.T, r *workflowEditorRig) {
	t.Helper()
	r.menu.open(func() { r.menu.openTeamDetail("qa-pair") })
	if r.sr.title != "Edit team qa-pair:" {
		t.Fatalf("detail title = %q, want Edit team qa-pair:", r.sr.title)
	}
	wfRowCount := 0
	for _, it := range r.sr.options {
		if it.Value == "workflow" {
			wfRowCount++
			if it.Label != "Workflow (0 stages)" || !it.PreserveOrder {
				t.Errorf("workflow row = %+v, want Label 'Workflow (0 stages)' and PreserveOrder", it)
			}
		}
	}
	if wfRowCount != 1 {
		t.Fatalf("workflow rows = %d, want exactly 1", wfRowCount)
	}
	for _, want := range []string{"description", "review", "members", "remove"} {
		if !containsString(r.optionValues(), want) {
			t.Errorf("existing row %q missing from openTeamDetail", want)
		}
	}
}

func wfEditorAddFirstStageMember(t *testing.T, r *workflowEditorRig) {
	t.Helper()
	// Open workflow editor from detail row (pushed on history so Esc returns to detail).
	r.sr.onSel("workflow", true)
	if !containsString(r.optionLabels(), "Add stage") {
		t.Fatalf("workflow editor missing Add stage row: %v", r.optionLabels())
	}
	r.pickByLabel(t, "Add stage")
	for _, want := range []string{"lead", "coder", "qa"} {
		if !containsString(r.optionValues(), want) {
			t.Fatalf("member selector missing %q: %v", want, r.optionValues())
		}
	}
	if len(r.sr.options) != 3 {
		t.Fatalf("member selector options = %v, want exactly resolved member names", r.optionValues())
	}
	r.sr.onSel("lead", true)
}

func wfEditorCheckFirstStagePrompts(t *testing.T, r *workflowEditorRig) {
	t.Helper()
	// Stage editor opened for stage 0.
	if !containsString(r.optionValues(), "prompt") || !containsString(r.optionValues(), "loop") {
		t.Fatalf("stage editor rows missing prompt/loop: %v", r.optionValues())
	}
	r.sr.onSel("prompt", true)
	if !strings.Contains(r.ir.prompt, "Esc") || strings.Contains(strings.ToLower(r.ir.prompt), "empty to cancel") {
		t.Fatalf("prompt text %q must mention Esc to cancel, never 'empty to cancel'", r.ir.prompt)
	}
	r.ir.onSub("Plan: {{.UserInput}}", true)
	if got := r.workflow()[0].Prompt; got != "Plan: {{.UserInput}}" {
		t.Fatalf("stage 0 prompt = %q", got)
	}
	// Empty submit clears prompt to default (not cancel!).
	r.sr.onSel("prompt", true)
	r.ir.onSub("", true)
	if got := r.workflow()[0].Prompt; got != "" {
		t.Fatalf("empty prompt submit should clear to default '', got %q", got)
	}
	// Esc cancel leaves prior prompt untouched.
	r.sr.onSel("prompt", true)
	r.ir.onSub("SHOULD-NOT-SAVE", true) // set again then test Esc separately below
	r.sr.onSel("prompt", true)
	r.ir.onSub("CANCELLED-TEXT", false)
	if got := r.workflow()[0].Prompt; got != "SHOULD-NOT-SAVE" {
		t.Fatalf("Esc prompt cancel modified prompt: %q", got)
	}
}

func wfEditorAddSecondStageAndCheckMaxIterations(t *testing.T, r *workflowEditorRig) {
	t.Helper()
	// Back to workflow list via Esc, then add stage 1 (coder only + qa, lead excluded).
	r.sr.onSel("", false)
	if !containsString(r.optionLabels(), "Add stage") {
		t.Fatalf("Esc from stage editor did not return to workflow list: title=%q options=%v", r.sr.title, r.optionLabels())
	}
	r.pickByLabel(t, "Add stage")
	if containsString(r.optionValues(), "lead") {
		t.Fatalf("member selector offered already-used member lead: %v", r.optionValues())
	}
	r.sr.onSel("coder", true)

	// Invalid max_iterations inputs flash and never corrupt or save.
	beforeSaves := r.spy.teamSaveCount()
	r.sr.onSel("max_iterations", true)
	r.ir.onSub("abc", true)
	if r.workflow()[1].MaxIterations != 0 {
		t.Fatalf("non-numeric max iterations mutated value: %d", r.workflow()[1].MaxIterations)
	}
	r.ir.onSub("-2", true)
	if r.workflow()[1].MaxIterations != 0 {
		t.Fatalf("negative max iterations mutated value: %d", r.workflow()[1].MaxIterations)
	}
	if r.spy.teamSaveCount() != beforeSaves {
		t.Fatalf("invalid max iterations persisted to disk (%d -> %d saves)", beforeSaves, r.spy.teamSaveCount())
	}
	if len(r.drainFlashes()) == 0 {
		t.Error("invalid max iterations did not flash an error")
	}
	r.ir.onSub("3", true)
	if r.workflow()[1].MaxIterations != 3 {
		t.Fatalf("valid max iterations = %d, want 3", r.workflow()[1].MaxIterations)
	}
}

func wfEditorAddThirdStageAndCheckBuiltDef(t *testing.T, r *workflowEditorRig) {
	t.Helper()
	// Back to workflow list, add stage 2 (qa).
	r.sr.onSel("", false)
	r.pickByLabel(t, "Add stage")
	r.sr.onSel("qa", true)
	r.sr.onSel("loop", true)
	r.sr.onSel("coder", true)
	r.sr.onSel("", false) // back to workflow list

	// Final in-memory validity.
	def := r.cfg.Teams.Definitions["qa-pair"]
	if !def.HasWorkflow() || len(def.Workflow) != 3 {
		t.Fatalf("workflow = %+v, want 3 stages", def.Workflow)
	}
	if def.Workflow[0].Member != "lead" || def.Workflow[1].Member != "coder" || def.Workflow[2].Member != "qa" {
		t.Fatalf("stage order wrong: %+v", def.Workflow)
	}
	if def.Workflow[2].LoopBackTo != "coder" || def.Workflow[2].MaxIterations != 0 {
		t.Fatalf("stage 2 loop config = %+v, want LoopBackTo=coder", def.Workflow[2])
	}
	if def.Workflow[1].MaxIterations != 3 {
		t.Fatalf("stage 1 MaxIterations = %d, want 3", def.Workflow[1].MaxIterations)
	}
	if err := def.ValidateWorkflow(); err != nil {
		t.Fatalf("ValidateWorkflow failed on built workflow: %v", err)
	}
	if err := r.cfg.DeepCopy().Validate(); err != nil {
		t.Fatalf("Config.Validate failed on built config: %v", err)
	}
}

func wfEditorCheckDetailLabelAndYAMLRoundTrip(t *testing.T, r *workflowEditorRig) {
	t.Helper()
	def := r.cfg.Teams.Definitions["qa-pair"]
	// Detail row now reflects stage count.
	r.sr.onSel("", false)
	if r.sr.title != "Edit team qa-pair:" {
		t.Fatalf("Esc from workflow editor did not return to team detail (got %q, options=%v)", r.sr.title, r.optionLabels())
	}
	foundLabel := false
	for _, it := range r.sr.options {
		if it.Value == "workflow" && it.Label == "Workflow (3 stages)" {
			foundLabel = true
		}
	}
	if !foundLabel {
		t.Errorf("detail workflow row label not updated to 3 stages: %v", r.optionLabels())
	}

	// YAML round-trip from real home config file AND CascadeLoader.Reload().
	raw, err := os.ReadFile(filepath.Join(r.homeDir, ".goa", "config.yaml"))
	if err != nil {
		t.Fatalf("read home config.yaml: %v", err)
	}
	var parsed struct {
		Teams config.TeamsConfig `yaml:"teams"`
	}
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal home config yaml: %v", err)
	}
	if !reflect.DeepEqual(parsed.Teams.Definitions["qa-pair"].Workflow, def.Workflow) {
		t.Fatalf("YAML round-trip workflow mismatch:\n got %+v\nwant %+v", parsed.Teams.Definitions["qa-pair"].Workflow, def.Workflow)
	}
	reloaded, err := r.loader.Reload()
	if err != nil {
		t.Fatalf("CascadeLoader.Reload: %v", err)
	}
	if !reflect.DeepEqual(reloaded.Teams.Definitions["qa-pair"].Workflow, def.Workflow) {
		t.Fatalf("CascadeLoader.Reload workflow mismatch:\n got %+v\nwant %+v", reloaded.Teams.Definitions["qa-pair"].Workflow, def.Workflow)
	}
}

func testWorkflowEditorCandidateRefusesInvalidBeforeSave(t *testing.T) {
	r := newWorkflowEditorRig(t)
	if ok := r.menu.saveTeamWorkflowCandidate("qa-pair", []config.TeamWorkflowStage{
		{Member: "lead"}, {Member: "coder"},
	}); !ok {
		t.Fatal("valid candidate refused")
	}
	baseWorkflow := append([]config.TeamWorkflowStage(nil), r.workflow()...)
	baseSaves := r.spy.teamSaveCount()

	cases := []struct {
		name   string
		stages []config.TeamWorkflowStage
	}{
		{"forward loop_back_to", []config.TeamWorkflowStage{{Member: "lead", LoopBackTo: "coder"}, {Member: "coder"}}},
		{"self loop_back_to", []config.TeamWorkflowStage{{Member: "lead", LoopBackTo: "lead"}}},
		{"unknown member", []config.TeamWorkflowStage{{Member: "ghost"}}},
		{"duplicate member", []config.TeamWorkflowStage{{Member: "lead"}, {Member: "lead"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ok := r.menu.saveTeamWorkflowCandidate("qa-pair", tc.stages)
			if ok {
				t.Fatalf("saveTeamWorkflowCandidate(%s) returned true, want false", tc.name)
			}
			if r.spy.teamSaveCount() != baseSaves {
				t.Fatalf("invalid candidate called ConfigSaver (%d -> %d)", baseSaves, r.spy.teamSaveCount())
			}
			if !reflect.DeepEqual(r.workflow(), baseWorkflow) {
				t.Fatalf("invalid candidate mutated live in-memory workflow: %+v", r.workflow())
			}
		})
	}
	r.drainFlashes() // clear non-blocking flash queue
}

func testWorkflowEditorLoopSelectorOnlyEarlier(t *testing.T) {
	r := newWorkflowEditorRig(t)
	r.menu.saveTeamWorkflowCandidate("qa-pair", []config.TeamWorkflowStage{
		{Member: "lead"}, {Member: "coder"}, {Member: "qa"},
	})
	// Stage 0: Loop back to must offer ONLY none (no forward/self targets).
	r.menu.openWorkflowStage("qa-pair", 0)
	r.sr.onSel("loop", true)
	if containsString(r.optionValues(), "lead") || containsString(r.optionValues(), "coder") || containsString(r.optionValues(), "qa") {
		t.Fatalf("stage 0 loop selector offered non-earlier targets: %v", r.optionValues())
	}
	if len(r.sr.options) != 1 {
		t.Fatalf("stage 0 loop selector options = %v, want only none", r.optionValues())
	}

	// Stage 2: options must be none + lead + coder (no qa).
	r.menu.openWorkflowStage("qa-pair", 2)
	r.sr.onSel("loop", true)
	for _, want := range []string{"lead", "coder"} {
		if !containsString(r.optionValues(), want) {
			t.Errorf("stage 2 loop selector missing earlier stage %q: %v", want, r.optionValues())
		}
	}
	if containsString(r.optionValues(), "qa") {
		t.Fatalf("stage 2 loop selector offered self target qa: %v", r.optionValues())
	}
	// Pick none → clears LoopBackTo.
	for _, it := range r.sr.options {
		if strings.EqualFold(it.Label, "none") || it.Value == "__none__" {
			r.sr.onSel(it.Value, true)
			break
		}
	}
	if got := r.workflow()[2].LoopBackTo; got != "" {
		t.Fatalf("selecting none left LoopBackTo = %q", got)
	}
}

func testWorkflowEditorMoveRemoveLoopSafety(t *testing.T) {
	r := newWorkflowEditorRig(t)
	// [lead, coder, qa(->coder)] — qa at 2 loops to coder at 1.
	r.menu.saveTeamWorkflowCandidate("qa-pair", []config.TeamWorkflowStage{
		{Member: "lead"}, {Member: "coder"}, {Member: "qa", LoopBackTo: "coder", MaxIterations: 2},
	})
	wfEditorRefuseLoopBreakingOps(t, r)
	wfEditorAllowValidMoveAndRemove(t, r)
}

func wfEditorRefuseLoopBreakingOps(t *testing.T, r *workflowEditorRig) {
	t.Helper()
	// 1. Move up on qa (idx 2) would put coder (its loop target) after qa → refuse.
	r.menu.openWorkflowStage("qa-pair", 2)
	baseSaves := r.spy.teamSaveCount()
	r.pickByLabel(t, "Move up")
	if r.workflow()[0].Member != "lead" || r.workflow()[1].Member != "coder" || r.workflow()[2].Member != "qa" {
		t.Fatalf("loop-breaking Move up changed order: %+v", r.workflow())
	}
	if r.spy.teamSaveCount() != baseSaves {
		t.Fatal("loop-breaking Move up persisted to disk")
	}
	if len(r.drainFlashes()) == 0 {
		t.Error("loop-breaking Move up did not flash")
	}
	r.drainFlashes()

	// 2. Remove coder (idx 1) breaks qa's LoopBackTo → refuse.
	r.menu.openWorkflowStage("qa-pair", 1)
	r.pickByLabel(t, "Remove stage")
	if len(r.workflow()) != 3 {
		t.Fatalf("referenced-stage Remove deleted stage: %+v", r.workflow())
	}
	if r.spy.teamSaveCount() != baseSaves {
		t.Fatal("referenced-stage Remove persisted to disk")
	}
	if len(r.drainFlashes()) == 0 {
		t.Error("referenced-stage Remove did not flash")
	}
	r.drainFlashes()
}

func wfEditorAllowValidMoveAndRemove(t *testing.T, r *workflowEditorRig) {
	t.Helper()
	// 3. Move coder up to 0 is VALID (qa at 2 still loops back to coder at 0).
	r.menu.openWorkflowStage("qa-pair", 1)
	r.pickByLabel(t, "Move up")
	if r.workflow()[0].Member != "coder" || r.workflow()[1].Member != "lead" || r.workflow()[2].Member != "qa" {
		t.Fatalf("valid Move up order = %+v, want [coder lead qa]", r.workflow())
	}
	if err := r.cfg.Teams.Definitions["qa-pair"].ValidateWorkflow(); err != nil {
		t.Fatalf("workflow after valid Move up invalid: %v", err)
	}

	// 4. Remove lead (now idx 1, nothing loops to lead) is VALID → [coder, qa].
	r.menu.openWorkflowStage("qa-pair", 1)
	r.pickByLabel(t, "Remove stage")
	if len(r.workflow()) != 2 || r.workflow()[0].Member != "coder" || r.workflow()[1].Member != "qa" {
		t.Fatalf("valid Remove stage result = %+v, want [coder qa]", r.workflow())
	}
	if r.workflow()[1].LoopBackTo != "coder" {
		t.Fatalf("remaining LoopBackTo clobbered: %q", r.workflow()[1].LoopBackTo)
	}
}

func TestTeamWorkflowWizardOffersWorkflowEditorAfterSave(t *testing.T) {
	t.Run("declining workflow keeps saved team and clean Esc chain", testWizardWorkflowDecline)
	t.Run("accepting workflow builds stages making HasWorkflow true", testWizardWorkflowAcceptBuildsStages)
}

func driveTeamWizardToOffer(t *testing.T, r *workflowEditorRig, teamName, policy string) {
	t.Helper()
	r.menu.open(func() { r.menu.openTeams() })
	r.menu.addTeamWizard()
	r.ir.onSub(teamName, true)
	r.sr.onSel("m1", true) // main model
	r.sr.onSel(policy, true)
	if policy != config.TeamReviewOff {
		r.sr.onSel("m2", true) // reviewer model
	}
}

func testWizardWorkflowDecline(t *testing.T) {
	r := newWorkflowEditorRig(t)
	driveTeamWizardToOffer(t, r, "flow-team", "agent")

	def, ok := r.cfg.Teams.Definitions["flow-team"]
	if !ok || def.Main == nil || def.Main.Model != "m1" {
		t.Fatalf("team not saved before workflow offer: %+v", def)
	}
	if def.HasWorkflow() {
		t.Fatalf("team has workflow before user chose workflow stages: %+v", def.Workflow)
	}
	if !strings.Contains(strings.ToLower(r.sr.title), "workflow") {
		t.Fatalf("after wizard save selector title = %q, want workflow confirm selector", r.sr.title)
	}
	r.sr.onSel("no", true)
	if r.sr.title != "Edit team flow-team:" {
		t.Fatalf("after choosing no: title = %q, want Edit team flow-team:", r.sr.title)
	}
	r.sr.onSel("", false) // Esc from detail
	if r.sr.title != "Teams:" {
		t.Fatalf("Esc from detail after wizard-no = %q, want Teams: (no stuck wizard prompt in history)", r.sr.title)
	}
}

func testWizardWorkflowAcceptBuildsStages(t *testing.T) {
	r := newWorkflowEditorRig(t)
	driveTeamWizardToOffer(t, r, "flow-team2", "agent")
	r.sr.onSel("yes", true)
	if !strings.Contains(strings.ToLower(r.sr.title), "workflow") {
		t.Fatalf("after choosing yes title = %q, want workflow editor selector", r.sr.title)
	}
	r.pickByLabel(t, "Add stage")
	// Shorthand team resolved member names are "main" and "companion".
	if !containsString(r.optionValues(), "main") || !containsString(r.optionValues(), "companion") {
		t.Fatalf("member selector for shorthand team = %v, want [main companion]", r.optionValues())
	}
	r.sr.onSel("main", true)
	r.sr.onSel("prompt", true)
	r.ir.onSub("Implement: {{.UserInput}}", true)
	r.sr.onSel("", false) // back to workflow list

	r.pickByLabel(t, "Add stage")
	if containsString(r.optionValues(), "main") || !containsString(r.optionValues(), "companion") {
		t.Fatalf("second Add stage member options = %v, want only unused companion", r.optionValues())
	}
	r.sr.onSel("companion", true)
	r.sr.onSel("loop", true)
	r.sr.onSel("main", true)

	def := r.cfg.Teams.Definitions["flow-team2"]
	if !def.HasWorkflow() || len(def.Workflow) != 2 {
		t.Fatalf("wizard-built team HasWorkflow=%v workflow=%+v, want 2 stages", def.HasWorkflow(), def.Workflow)
	}
	if def.Workflow[0].Member != "main" || def.Workflow[1].Member != "companion" || def.Workflow[1].LoopBackTo != "main" {
		t.Fatalf("wizard workflow stages = %+v", def.Workflow)
	}
	if err := def.ValidateWorkflow(); err != nil {
		t.Fatalf("wizard workflow invalid: %v", err)
	}
}
