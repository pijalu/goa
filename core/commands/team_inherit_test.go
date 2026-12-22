// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/prompts"
	"github.com/pijalu/goa/tui"
)

// memberHintConfig builds a config with a model-less-level model (m-plain) and
// a model with an explicit thinking_level (m-think).
func memberHintConfig() *config.Config {
	cfg := &config.Config{}
	cfg.SetActiveMajor("coder")
	cfg.Models = []config.ModelConfig{
		{ID: "m-plain"},
		{ID: "m-think", ThinkingLevel: "xhigh"},
	}
	return cfg
}

// memberHintAgentManager builds a live AgentManager with session major mode and
// session thinking level that differ from config fallbacks.
func memberHintAgentManager(cfg *config.Config, major internal.MajorMode, thinking string) *core.AgentManager {
	ss := core.NewSessionState(internal.ModeState{Major: major})
	bus := event.MakeBus(10, 10, 10, 10)
	am := core.NewAgentManager(cfg, nil, nil, ss, bus, "")
	_ = am.RestoreThinkingLevel(thinking)
	return am
}

func memberDetailRows(t *testing.T, sr *selectRecorder) map[string]tui.SelectorItem {
	t.Helper()
	rows := make(map[string]tui.SelectorItem, len(sr.options))
	for _, it := range sr.options {
		rows[it.Value] = it
	}
	for _, key := range []string{"model", "mode", "thinking"} {
		if _, ok := rows[key]; !ok {
			t.Fatalf("member detail missing %q row: %+v", key, sr.options)
		}
	}
	return rows
}

type memberDetailHintCase struct {
	name         string
	def          config.TeamDefinition
	member       string
	mutateCfg    func(*config.Config)
	agentManager func(*config.Config) *core.AgentManager
	wantModel    string
	wantModeDesc string
	wantModeComp string
	wantThkDesc  string
	wantThkComp  string
}

func memberDetailHintCases() []memberDetailHintCase {
	liveAM := func(cfg *config.Config) *core.AgentManager {
		return memberHintAgentManager(cfg, internal.MajorPlanner, "low")
	}
	return []memberDetailHintCase{
		{
			name:         "shorthand main unset uses cfg ActiveMajor and GetThinkingLevel fallback",
			def:          config.TeamDefinition{Main: &config.TeamMember{Model: "m-plain"}},
			member:       "main",
			wantModel:    "m-plain",
			wantModeDesc: "coder (inherit)",
			wantModeComp: "coder",
			wantThkDesc:  "medium (inherit)",
			wantThkComp:  "medium",
		},
		{
			name: "canonical named main uses live session major over ActiveMajor and live session thinking over config",
			def: config.TeamDefinition{Members: map[string]config.TeamMember{
				"lead": {Model: "m-plain", Role: config.TeamRoleMain},
			}},
			member:       "lead",
			agentManager: liveAM,
			wantModel:    "m-plain",
			wantModeDesc: "planner (inherit)",
			wantModeComp: "planner",
			wantThkDesc:  "low (inherit)",
			wantThkComp:  "low",
		},
		{
			name: "main model thinking_level beats live session thinking",
			def: config.TeamDefinition{Main: &config.TeamMember{
				Model: "m-think", Mode: "coder",
			}},
			member:       "main",
			agentManager: liveAM,
			wantModel:    "m-think",
			wantModeDesc: "coder",
			wantModeComp: "",
			wantThkDesc:  "xhigh (inherit)",
			wantThkComp:  "xhigh",
		},
		{
			name:   "main ThinkingLevelForModel includes thinking_levels.default",
			def:    config.TeamDefinition{Main: &config.TeamMember{Model: "m-plain"}},
			member: "main",
			mutateCfg: func(c *config.Config) {
				c.ThinkingLevels.Default = "high"
			},
			agentManager: liveAM,
			wantModel:    "m-plain",
			wantModeDesc: "planner (inherit)",
			wantModeComp: "planner",
			wantThkDesc:  "high (inherit)",
			wantThkComp:  "high",
		},
		{
			name: "pool worker unset mode is all pool tools never session major",
			def: config.TeamDefinition{Members: map[string]config.TeamMember{
				"lead": {Model: "m-think", Role: config.TeamRoleMain},
				"w":    {Model: "m-plain", Role: config.TeamRoleWorker},
			}},
			member:       "w",
			agentManager: liveAM,
			wantModel:    "m-plain",
			wantModeDesc: "all pool tools (inherit)",
			wantModeComp: "all pool tools",
			wantThkDesc:  "medium (inherit)",
			wantThkComp:  "medium",
		},
		{
			name: "pool worker explicit overrides show own value without inherit or compact",
			def: config.TeamDefinition{Members: map[string]config.TeamMember{
				"lead": {Model: "m-think", Role: config.TeamRoleMain},
				"w":    {Model: "m-plain", Role: config.TeamRoleWorker, Mode: "reviewer", ThinkingLevel: "minimal"},
			}},
			member:       "w",
			agentManager: liveAM,
			wantModel:    "m-plain",
			wantModeDesc: "reviewer",
			wantModeComp: "",
			wantThkDesc:  "minimal",
			wantThkComp:  "",
		},
		{
			name: "shorthand first reviewer uses thinking_levels.companion for pool chain",
			def: config.TeamDefinition{
				Main:      &config.TeamMember{Model: "m-think"},
				Companion: &config.TeamMember{Model: "m-plain"},
			},
			member: "companion",
			mutateCfg: func(c *config.Config) {
				c.ThinkingLevels.Companion = "low"
			},
			agentManager: liveAM,
			wantModel:    "m-plain",
			wantModeDesc: "all pool tools (inherit)",
			wantModeComp: "all pool tools",
			wantThkDesc:  "low (inherit)",
			wantThkComp:  "low",
		},
		{
			name: "second reviewer skips companion level and uses pool fallback chain",
			def: config.TeamDefinition{Members: map[string]config.TeamMember{
				"lead":  {Model: "m-think", Role: config.TeamRoleMain},
				"a-rev": {Model: "m-plain", Role: config.TeamRoleReviewer},
				"b-rev": {Model: "m-plain", Role: config.TeamRoleReviewer},
			}},
			member: "b-rev",
			mutateCfg: func(c *config.Config) {
				c.ThinkingLevels.Companion = "low"
			},
			agentManager: liveAM,
			wantModel:    "m-plain",
			wantModeDesc: "all pool tools (inherit)",
			wantModeComp: "all pool tools",
			wantThkDesc:  "medium (inherit)",
			wantThkComp:  "medium",
		},
		{
			name: "pool member model thinking_level via TeamMemberEffectiveThinking",
			def: config.TeamDefinition{Members: map[string]config.TeamMember{
				"lead": {Model: "m-plain", Role: config.TeamRoleMain},
				"w":    {Model: "m-think", Role: config.TeamRoleWorker},
			}},
			member:       "w",
			agentManager: liveAM,
			wantModel:    "m-think",
			wantModeDesc: "all pool tools (inherit)",
			wantModeComp: "all pool tools",
			wantThkDesc:  "xhigh (inherit)",
			wantThkComp:  "xhigh",
		},
		{
			name: "empty Model on pool member says required (not set) never (none)",
			def: config.TeamDefinition{Members: map[string]config.TeamMember{
				"lead": {Model: "m-think", Role: config.TeamRoleMain},
				"w":    {Role: config.TeamRoleWorker},
			}},
			member:       "w",
			agentManager: liveAM,
			wantModel:    "required (not set)",
			wantModeDesc: "all pool tools (inherit)",
			wantModeComp: "all pool tools",
			wantThkDesc:  "medium (inherit)",
			wantThkComp:  "medium",
		},
		{
			name:         "empty Model on main says required (not set)",
			def:          config.TeamDefinition{Main: &config.TeamMember{}},
			member:       "main",
			agentManager: liveAM,
			wantModel:    "required (not set)",
			wantModeDesc: "planner (inherit)",
			wantModeComp: "planner",
			wantThkDesc:  "low (inherit)",
			wantThkComp:  "low",
		},
	}
}

func TestConfigMenu_MemberDetailHintsByRole(t *testing.T) {
	for _, tc := range memberDetailHintCases() {
		t.Run(tc.name, func(t *testing.T) {
			runMemberDetailHintCase(t, tc)
		})
	}
}

func runMemberDetailHintCase(t *testing.T, tc memberDetailHintCase) {
	t.Helper()
	cfg := memberHintConfig()
	cfg.Teams.Definitions = map[string]config.TeamDefinition{"t": tc.def}
	if tc.mutateCfg != nil {
		tc.mutateCfg(cfg)
	}
	ctx, sr, _, _ := newMenuTestContext(t, cfg)
	if tc.agentManager != nil {
		ctx.AgentManager = tc.agentManager(cfg)
	}
	menu := newConfigMenu(*ctx)
	menu.openMemberDetail("t", tc.member)
	rows := memberDetailRows(t, sr)

	if modelRow := rows["model"]; modelRow.Description != tc.wantModel {
		t.Errorf("Model Description = %q, want %q", modelRow.Description, tc.wantModel)
	}
	assertMemberHintPair(t, "Mode", rows["mode"], tc.wantModeDesc, tc.wantModeComp)
	assertMemberHintPair(t, "Thinking", rows["thinking"], tc.wantThkDesc, tc.wantThkComp)
	for _, key := range []string{"mode", "thinking"} {
		if d := rows[key].Description; d == "(none)" || d == "inherit" {
			t.Errorf("%s row has vague hint %q", key, d)
		}
	}
}

func assertMemberHintPair(t *testing.T, label string, row tui.SelectorItem, wantDesc, wantComp string) {
	t.Helper()
	if row.Description != wantDesc || row.CompactDescription != wantComp {
		t.Errorf("%s hints = (%q, %q), want (%q, %q)", label, row.Description, row.CompactDescription, wantDesc, wantComp)
	}
}

type memberInheritScenario struct {
	name         string
	def          config.TeamDefinition
	member       string
	wantModeInh  string
	wantThinkInh string
}

type memberInheritField struct {
	field       string
	title       string
	overrideVal string
	get         func(m config.TeamMember) string
	set         func(m *config.TeamMember, v string)
	otherGet    func(m config.TeamMember) string
	wantInh     func(sc memberInheritScenario) string
}

type memberInheritClearCase struct {
	scenario memberInheritScenario
	field    memberInheritField
	wantInh  string
}

func memberInheritFields() []memberInheritField {
	return []memberInheritField{
		{
			field:       "mode",
			title:       "Member mode:",
			overrideVal: "reviewer",
			get:         func(m config.TeamMember) string { return m.Mode },
			set:         func(m *config.TeamMember, v string) { m.Mode = v },
			otherGet:    func(m config.TeamMember) string { return m.ThinkingLevel },
			wantInh:     func(sc memberInheritScenario) string { return sc.wantModeInh },
		},
		{
			field:       "thinking",
			title:       "Member thinking level:",
			overrideVal: "high",
			get:         func(m config.TeamMember) string { return m.ThinkingLevel },
			set:         func(m *config.TeamMember, v string) { m.ThinkingLevel = v },
			otherGet:    func(m config.TeamMember) string { return m.Mode },
			wantInh:     func(sc memberInheritScenario) string { return sc.wantThinkInh },
		},
	}
}

func memberInheritClearCases() []memberInheritClearCase {
	scenarios := []memberInheritScenario{
		{
			name:         "shorthand main mode and thinking",
			def:          config.TeamDefinition{Main: &config.TeamMember{Model: "m-plain"}},
			member:       "main",
			wantModeInh:  "planner",
			wantThinkInh: "low",
		},
		{
			name: "canonical named main mode and thinking",
			def: config.TeamDefinition{Members: map[string]config.TeamMember{
				"lead": {Model: "m-plain", Role: config.TeamRoleMain},
			}},
			member:       "lead",
			wantModeInh:  "planner",
			wantThinkInh: "low",
		},
		{
			name: "pool worker mode and thinking",
			def: config.TeamDefinition{Members: map[string]config.TeamMember{
				"lead": {Model: "m-plain", Role: config.TeamRoleMain},
				"w":    {Model: "m-think", Role: config.TeamRoleWorker},
			}},
			member:       "w",
			wantModeInh:  "all pool tools",
			wantThinkInh: "xhigh",
		},
		{
			name: "first reviewer thinking inherits companion level",
			def: config.TeamDefinition{
				Main:      &config.TeamMember{Model: "m-think"},
				Companion: &config.TeamMember{Model: "m-plain"},
			},
			member:       "companion",
			wantModeInh:  "all pool tools",
			wantThinkInh: "minimal", // thinking_levels.companion set in runner
		},
	}
	fields := memberInheritFields()
	var out []memberInheritClearCase
	for _, sc := range scenarios {
		for _, f := range fields {
			out = append(out, memberInheritClearCase{scenario: sc, field: f, wantInh: f.wantInh(sc)})
		}
	}
	return out
}

func TestConfigMenu_MemberInheritClearPickers(t *testing.T) {
	for _, tc := range memberInheritClearCases() {
		t.Run(tc.scenario.name+"/"+tc.field.field, func(t *testing.T) {
			runMemberInheritClearCase(t, tc)
		})
	}
}

func loadPersistedTeamMember(t *testing.T, member string) config.TeamMember {
	t.Helper()
	persisted, err := config.NewCascadeLoader(t.TempDir(), "", nil).Load()
	if err != nil {
		t.Fatalf("Load persisted team config: %v", err)
	}
	m, ok := teamMemberByName(persisted.Teams.Definitions["t"], member)
	if !ok {
		t.Fatalf("persisted member %q missing", member)
	}
	return m
}

// seedMemberOverrideForPicker persists an explicit override on tc.field (leaving
// the other field empty as seeded) and verifies it landed on disk before clearing.
func seedMemberOverrideForPicker(t *testing.T, tc memberInheritClearCase) (*config.Config, *configMenu, *selectRecorder) {
	t.Helper()
	cfg := memberHintConfig()
	cfg.ThinkingLevels.Companion = "minimal"
	cfg.Teams.Definitions = map[string]config.TeamDefinition{"t": tc.scenario.def}
	ctx, sr, _, _ := newMenuTestContext(t, cfg)
	ctx.AgentManager = memberHintAgentManager(cfg, internal.MajorPlanner, "low")
	ctx.ModeRegistry = core.NewModeRegistry(prompts.NewRegistry(prompts.EmbeddedFS()))
	menu := newConfigMenu(*ctx)
	mem, ok := teamMemberByName(cfg.Teams.Definitions["t"], tc.scenario.member)
	if !ok {
		t.Fatalf("member %q not found", tc.scenario.member)
	}
	tc.field.set(&mem, tc.field.overrideVal)
	menu.saveMember("t", tc.scenario.member, mem)

	pb := loadPersistedTeamMember(t, tc.scenario.member)
	if got := tc.field.get(pb); got != tc.field.overrideVal {
		t.Fatalf("precondition: override not persisted: got mode=%q thinking=%q, want field %q=%q", pb.Mode, pb.ThinkingLevel, tc.field.field, tc.field.overrideVal)
	}
	return cfg, menu, sr
}

func findSingleInheritItem(t *testing.T, options []tui.SelectorItem) tui.SelectorItem {
	t.Helper()
	var inheritItem *tui.SelectorItem
	for i := range options {
		it := &options[i]
		if it.Label == "(inherit)" {
			if inheritItem != nil {
				t.Fatal("multiple (inherit) items")
			}
			inheritItem = it
		}
		if it.Value == "" {
			t.Errorf("item %q has empty Value (production treats empty as Escape)", it.Label)
		}
	}
	if inheritItem == nil {
		t.Fatalf("picker missing (inherit) item: %+v", options)
	}
	return *inheritItem
}

func assertInheritPickerHints(t *testing.T, item tui.SelectorItem, wantDesc string) {
	t.Helper()
	if item.Value != inheritClearValue {
		t.Errorf("(inherit) Value = %q, want inheritClearValue %q", item.Value, inheritClearValue)
	}
	if item.Description != wantDesc {
		t.Errorf("(inherit) Description = %q, want %q", item.Description, wantDesc)
	}
	if item.CompactDescription != wantDesc {
		t.Errorf("(inherit) CompactDescription = %q, want %q", item.CompactDescription, wantDesc)
	}
}

func openMemberInheritPickerAssert(t *testing.T, menu *configMenu, sr *selectRecorder, tc memberInheritClearCase) {
	t.Helper()
	menu.openMemberDetail("t", tc.scenario.member)
	rows := memberDetailRows(t, sr)
	sr.onSel(rows[tc.field.field].Value, true)
	if sr.title != tc.field.title {
		t.Fatalf("picker title = %q, want %q", sr.title, tc.field.title)
	}
	if sr.current != tc.field.overrideVal {
		t.Errorf("picker current with override = %q, want %q", sr.current, tc.field.overrideVal)
	}
	item := findSingleInheritItem(t, sr.options)
	assertInheritPickerHints(t, item, "inherit: "+tc.wantInh)
}

func assertClearedMemberField(t *testing.T, stage string, got, before config.TeamMember, f memberInheritField) {
	t.Helper()
	if v := f.get(got); v != "" {
		t.Errorf("%s: mem.%s after (inherit) select = %q, want empty", stage, f.field, v)
	}
	if other, wantOther := f.otherGet(got), f.otherGet(before); other != wantOther {
		t.Errorf("%s: clearing %s changed other field to %q, want preserved %q", stage, f.field, other, wantOther)
	}
}

func assertInheritClearedMemberDetail(t *testing.T, menu *configMenu, sr *selectRecorder, tc memberInheritClearCase) config.TeamMember {
	t.Helper()
	if sr.title != "Edit t."+tc.scenario.member+":" {
		t.Errorf("after clear title = %q, want member detail", sr.title)
	}
	afterRows := memberDetailRows(t, sr)
	rowAfter := afterRows[tc.field.field]
	if rowAfter.Description != tc.wantInh+" (inherit)" || rowAfter.CompactDescription != tc.wantInh {
		t.Errorf("after clear row hints = (%q, %q), want (%q, %q)", rowAfter.Description, rowAfter.CompactDescription, tc.wantInh+" (inherit)", tc.wantInh)
	}
	// Reopen picker with unset field: current = inheritClearValue so ✓ marks (inherit).
	sr.onSel(rowAfter.Value, true)
	if sr.current != inheritClearValue {
		t.Errorf("unset picker current = %q, want inheritClearValue %q", sr.current, inheritClearValue)
	}
	return config.TeamMember{}
}

func assertInheritPickerEscape(t *testing.T, menu *configMenu, sr *selectRecorder, member string, afterMem config.TeamMember, cfg *config.Config) {
	t.Helper()
	// Escape (ok=false) does not mutate and backs out (empty history -> m.current = nil).
	menu.history = nil
	menu.current = func() {}
	sr.onSel("", false)
	if menu.current != nil {
		t.Errorf("Escape (!ok) did not call m.back(): m.current still non-nil")
	}
	escMem, _ := teamMemberByName(cfg.Teams.Definitions["t"], member)
	if escMem.Mode != afterMem.Mode || escMem.ThinkingLevel != afterMem.ThinkingLevel {
		t.Errorf("Escape mutated member: %+v (want %+v)", escMem, afterMem)
	}
}

func runMemberInheritClearCase(t *testing.T, tc memberInheritClearCase) {
	cfg, menu, sr := seedMemberOverrideForPicker(t, tc)
	openMemberInheritPickerAssert(t, menu, sr, tc)

	// Clear via the sentinel value (production delivers non-empty Value with ok=true).
	seededMem, _ := teamMemberByName(cfg.Teams.Definitions["t"], tc.scenario.member)
	sr.onSel(inheritClearValue, true)

	afterMem, ok := teamMemberByName(cfg.Teams.Definitions["t"], tc.scenario.member)
	if !ok {
		t.Fatalf("member %q vanished after clear", tc.scenario.member)
	}
	assertClearedMemberField(t, "memory", afterMem, seededMem, tc.field)
	pa := loadPersistedTeamMember(t, tc.scenario.member)
	assertClearedMemberField(t, "persisted", pa, seededMem, tc.field)

	assertInheritClearedMemberDetail(t, menu, sr, tc)
	assertInheritPickerEscape(t, menu, sr, tc.scenario.member, afterMem, cfg)
}
