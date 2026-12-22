// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/prompts"
	"github.com/pijalu/goa/tui"
)

func TestTeamCommand_SelectorItems(t *testing.T) {
	cfg := teamCmdConfig()
	ctx := teamCmdContext(t, cfg)
	var selTitle string
	var selItems []tui.SelectorItem
	var selCurrent string
	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, onSelected func(string, bool)) {
		selTitle, selItems, selCurrent = title, options, current
	}
	if err := (&TeamCommand{}).Run(ctx, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if selTitle != "Select team:" {
		t.Errorf("title = %q", selTitle)
	}
	// 2 teams + — add team — + — none — entries.
	if len(selItems) != 4 {
		t.Fatalf("items = %v, want 2 teams + add + none", selItems)
	}
	if selItems[len(selItems)-2].Value != "__add__" {
		t.Errorf("second-to-last item = %v, want — add team —", selItems[len(selItems)-2])
	}
	if selItems[len(selItems)-1].Value != "__none__" {
		t.Errorf("last item = %v, want — none —", selItems[len(selItems)-1])
	}
	if selCurrent != "" {
		t.Errorf("current = %q, want empty (no active team)", selCurrent)
	}
}

func TestTeamCommand_PickerDeleteConfirmsAndRemoves(t *testing.T) {
	cfg := teamCmdConfig()
	ctx := teamCmdContext(t, cfg)
	var callbacks []func(string, bool)
	ctx.SelectOptionFunc = func(_ string, _ []tui.SelectorItem, _ string, cb func(string, bool)) {
		callbacks = append(callbacks, cb)
	}
	if err := (&TeamCommand{}).Run(ctx, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	callbacks[0]("__delete__beta", true)
	if len(callbacks) != 2 {
		t.Fatalf("callbacks = %d, want selector plus confirmation", len(callbacks))
	}
	callbacks[1]("yes", true)
	if _, ok := cfg.Teams.Definitions["beta"]; ok {
		t.Fatal("beta should be removed after picker confirmation")
	}
}

func TestTeamCommand_RemoveConfirmed(t *testing.T) {
	cfg := teamCmdConfig()
	ctx := teamCmdContext(t, cfg)
	var onSelected func(string, bool)
	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, sel func(string, bool)) {
		onSelected = sel
	}
	if err := (&TeamCommand{}).Run(ctx, []string{"remove:beta"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if onSelected == nil {
		t.Fatal("expected remove confirmation selector")
	}
	onSelected("yes", true)
	if _, ok := cfg.Teams.Definitions["beta"]; ok {
		t.Errorf("beta should be removed after confirmation")
	}
	if _, ok := cfg.Teams.Definitions["alpha"]; !ok {
		t.Errorf("alpha must remain")
	}
}

func TestTeamCommand_RemoveActiveRefused(t *testing.T) {
	cfg := teamCmdConfig()
	cfg.Teams.Active = "alpha"
	ctx := teamCmdContext(t, cfg)
	var out strings.Builder
	ctx.OutputBuffer = &out
	if err := (&TeamCommand{}).Run(ctx, []string{"remove:alpha"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, ok := cfg.Teams.Definitions["alpha"]; !ok {
		t.Errorf("active team must not be removed")
	}
	if !strings.Contains(out.String(), "active team") {
		t.Errorf("out = %q, want an active-team refusal", out.String())
	}
}

func TestTeamCommand_RemoveUnknown(t *testing.T) {
	cfg := teamCmdConfig()
	ctx := teamCmdContext(t, cfg)
	var out strings.Builder
	ctx.OutputBuffer = &out
	if err := (&TeamCommand{}).Run(ctx, []string{"remove:ghost"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out.String(), "not defined") {
		t.Errorf("out = %q, want a not-defined message", out.String())
	}
}

// splitTeamArg must separate a leading sub-command keyword from the team
// name, leaving an unrecognized argument whole (it is a team name). The
// command router splits on ':' only, never whitespace, so a multi-word team
// name arrives as a single trailing token.
func TestSplitTeamArg(t *testing.T) {
	cases := []struct {
		arg  string
		sub  string
		rest string
	}{
		{"", "", ""},
		{"add", "add", ""},
		{"list", "list", ""},
		{"off", "off", ""},
		{"remove:beta", "remove", "beta"},
		{"show:alpha", "show", "alpha"},
		{"use:beta", "use", "beta"},
		{"remove:My Team", "remove", "My Team"},
		{"show:My Team", "show", "My Team"},
		{"alpha", "", "alpha"},         // plain team name → default activation
		{"My Team", "", "My Team"},     // multi-word team name whole
		{"beta-2", "", "beta-2"},       // hyphenated non-keyword is a name
		{"statusquo", "", "statusquo"}, // keyword prefix but not keyword
	}
	for _, tc := range cases {
		sub, rest := splitTeamArg(tc.arg)
		if sub != tc.sub || rest != tc.rest {
			t.Errorf("splitTeamArg(%q) = (%q,%q), want (%q,%q)", tc.arg, sub, rest, tc.sub, tc.rest)
		}
	}
}

// Regression: the production command router splits "/team:remove:beta" into
// args ["remove","beta"] (it splits on every ':'). The command must
// reassemble them so /team:remove:<name>, /team:show:<name> and /team:use:<name>
// reach their handlers — previously only args[0] was read, so these silently
// mis-dispatched. Team names with spaces must also survive.
func TestTeamCommand_RouterSplitArgs(t *testing.T) {
	// remove via router-shaped args ["remove","beta"]
	t.Run("remove", func(t *testing.T) {
		cfg := teamCmdConfig()
		ctx := teamCmdContext(t, cfg)
		var onSelected func(string, bool)
		ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, sel func(string, bool)) {
			onSelected = sel
		}
		if err := (&TeamCommand{}).Run(ctx, []string{"remove", "beta"}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if onSelected == nil {
			t.Fatal("remove via split args did not open the confirmation selector")
		}
		onSelected("yes", true)
		if _, ok := cfg.Teams.Definitions["beta"]; ok {
			t.Errorf("beta should be removed after router-shaped remove")
		}
	})

	// show via router-shaped args ["show","alpha"]
	t.Run("show", func(t *testing.T) {
		cfg := teamCmdConfig()
		ctx := teamCmdContext(t, cfg)
		var out strings.Builder
		ctx.OutputBuffer = &out
		if err := (&TeamCommand{}).Run(ctx, []string{"show", "alpha"}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if !strings.Contains(out.String(), "Team alpha") {
			t.Errorf("show via split args out = %q, want the alpha definition", out.String())
		}
	})

	// activate a multi-word team name via router-shaped args ["My Team"]
	t.Run("activate multi-word", func(t *testing.T) {
		cfg := teamCmdConfig()
		cfg.Teams.Definitions["My Team"] = config.TeamDefinition{Main: &config.TeamMember{Model: "m9"}, Review: "off"}
		ctx := teamCmdContext(t, cfg)
		var out strings.Builder
		ctx.OutputBuffer = &out
		if err := (&TeamCommand{}).Run(ctx, []string{"My Team"}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if !strings.Contains(out.String(), "My Team") {
			t.Errorf("activate multi-word out = %q, want the team activated", out.String())
		}
	})
}

func TestTeamCommand_CompleteArgs(t *testing.T) {
	cfg := teamCmdConfig()
	ctx := core.Context{Config: cfg}
	comps := (&TeamCommand{}).CompleteArgs(ctx, "")
	var values []string
	for _, c := range comps {
		values = append(values, c.Value)
	}
	for _, want := range []string{"alpha", "beta", "off", "status", "list", "sync", "show:alpha", "use:beta", "add", "remove:alpha"} {
		found := false
		for _, v := range values {
			if v == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("completion missing %q (got %v)", want, values)
		}
	}
	// Prefix filtering.
	comps = (&TeamCommand{}).CompleteArgs(ctx, "al")
	if len(comps) != 1 || comps[0].Value != "alpha" {
		t.Errorf("prefix al = %v", comps)
	}
}

func TestConfigMenu_RootIncludesTeams(t *testing.T) {
	cfg := &config.Config{}
	ctx, sr, _, _ := newMenuTestContext(t, cfg)
	menu := newConfigMenu(*ctx)
	_ = menu.showRoot()
	found := false
	for _, it := range sr.options {
		if it.Value == "teams" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("root items missing teams: %v", sr.options)
	}
}

// Regression (bug: Teams nav never built a history stack): drilling
// root → Teams → team detail → description must push each page so ESC
// (back) walks UP one level instead of exiting the whole menu to the TUI.
// Every other submenu wraps with m.open; Teams (and its sub-pages) bypassed
// it, leaving len(history)==0 so any back() closed the menu.
func TestConfigMenu_TeamsNavigationHistory(t *testing.T) {
	cfg := teamCmdConfig()
	ctx, sr, _, _ := newMenuTestContext(t, cfg)
	menu := newConfigMenu(*ctx)

	// Enter via the real root path.
	menu.open(func() { _ = menu.showRoot() })
	menu.showSubMenu("teams")
	if sr.title != "Teams:" {
		t.Fatalf("after teams: title=%q, want Teams:", sr.title)
	}
	// Root must have been pushed so ESC from Teams returns to Settings root.
	if len(menu.history) == 0 {
		t.Fatalf("entering Teams pushed nothing onto history (len=0); ESC would exit the menu")
	}

	// ESC from the Teams list returns to the Settings root, not out of the menu.
	sr.onSel("", false)
	if menu.current == nil {
		t.Fatal("ESC from Teams list closed the menu (current=nil); want Settings root")
	}
	if sr.title != "Settings:" {
		t.Errorf("ESC from Teams list: title=%q, want Settings:", sr.title)
	}
}

// ESC from a team detail must return to the Teams list (one level up), not
// exit the menu.
func TestConfigMenu_TeamDetailEscReturnsToList(t *testing.T) {
	cfg := teamCmdConfig()
	ctx, sr, _, _ := newMenuTestContext(t, cfg)
	menu := newConfigMenu(*ctx)

	menu.open(func() { _ = menu.showRoot() })
	menu.showSubMenu("teams")
	sr.onSel("alpha", true) // team detail
	if sr.title != "Edit team alpha:" {
		t.Fatalf("detail title=%q, want 'Edit team alpha:'", sr.title)
	}

	sr.onSel("", false) // ESC from detail
	if menu.current == nil {
		t.Fatal("ESC from team detail closed the menu (current=nil); want Teams list")
	}
	if sr.title != "Teams:" {
		t.Errorf("ESC from team detail: title=%q, want Teams:", sr.title)
	}
}

// ESC from the description input must return to the team detail (one level
// up); submitting a description then ESC must also land back on the detail.
func TestConfigMenu_TeamDescriptionEscReturnsToDetail(t *testing.T) {
	cfg := teamCmdConfig()
	ctx, sr, ir, _ := newMenuTestContext(t, cfg)
	menu := newConfigMenu(*ctx)

	menu.open(func() { _ = menu.showRoot() })
	menu.showSubMenu("teams")
	sr.onSel("alpha", true)       // team detail
	sr.onSel("description", true) // description input shown
	if ir.prompt == "" {
		t.Fatal("expected the description input prompt")
	}

	// ESC on the input -> back to the team detail.
	ir.onSub("", false)
	if menu.current == nil {
		t.Fatal("ESC from description closed the menu (current=nil); want team detail")
	}
	if sr.title != "Edit team alpha:" {
		t.Errorf("ESC from description: title=%q, want 'Edit team alpha:'", sr.title)
	}

	// Submit a description, then ESC from the detail returns to the Teams list.
	sr.onSel("description", true)
	ir.onSub("my desc", true)
	if sr.title != "Edit team alpha:" {
		t.Fatalf("after submit: title=%q, want 'Edit team alpha:'", sr.title)
	}
	if cfg.Teams.Definitions["alpha"].Description != "my desc" {
		t.Errorf("description not persisted: %q", cfg.Teams.Definitions["alpha"].Description)
	}
}

// /config → Teams is wizard-forward (mirrors /config → Models): — add team —
// first, then each defined team (select to edit), then the active-team row.

func TestConfigMenu_TeamsRootIsWizardForward(t *testing.T) {
	cfg := teamCmdConfig()
	cfg.Teams.Active = "alpha"
	ctx, sr, _, _ := newMenuTestContext(t, cfg)
	menu := newConfigMenu(*ctx)

	menu.openTeams()
	if sr.title != "Teams:" {
		t.Fatalf("title = %q, want Teams:", sr.title)
	}
	if len(sr.options) != 4 {
		t.Fatalf("options = %v, want add + 2 teams + active row", sr.options)
	}
	if sr.options[0].Value != "__add__" {
		t.Errorf("first option = %q, want — add team — (wizard-forward)", sr.options[0].Value)
	}
	// Selecting a team name opens its detail; the active team is annotated.
	var sawActiveAnnotation bool
	for _, it := range sr.options {
		if it.Value == "alpha" && strings.Contains(it.Description, "active") {
			sawActiveAnnotation = true
		}
	}
	if !sawActiveAnnotation {
		t.Errorf("active team alpha should be annotated in the list: %v", sr.options)
	}
	if sr.options[len(sr.options)-1].Value != "active" {
		t.Errorf("last option = %q, want the Active team row", sr.options[len(sr.options)-1].Value)
	}

	// — add team — opens the wizard.
	sr.onSel("__add__", true)
	// The wizard's first step is the team-name input.
	// (inputRecorder.prompt is checked via the inputRecorder, not sr.)
}

// Regression: deleting a team from the Teams selector emits __delete__<name>.
// The encoded value must be dispatched to the confirmation flow, not treated as
// a literal team name and opened for editing.
func TestConfigMenu_TeamDeleteHotkeyRemovesTeam(t *testing.T) {
	cfg := teamCmdConfig()
	cfg.Teams.Active = "beta"
	ctx, sr, _, _ := newMenuTestContext(t, cfg)
	menu := newConfigMenu(*ctx)

	menu.openTeams()
	sr.onSel("__delete__beta", true)
	if sr.title != "Remove team beta?" {
		t.Fatalf("delete title = %q, want Remove team beta?", sr.title)
	}
	sr.onSel("yes", true)
	if _, exists := cfg.Teams.Definitions["beta"]; exists {
		t.Fatal("beta still exists after delete confirmation")
	}
	if cfg.Teams.Active != "" {
		t.Fatalf("active team = %q, want cleared", cfg.Teams.Active)
	}
	if _, exists := cfg.Teams.Definitions["alpha"]; !exists {
		t.Fatal("alpha was unexpectedly deleted")
	}
}

func TestConfigMenu_MemberThinkingEdit(t *testing.T) {
	cfg := teamCmdConfig()
	ctx, sr, _, _ := newMenuTestContext(t, cfg)
	menu := newConfigMenu(*ctx)

	menu.openMemberDetail("alpha", "companion")
	// Find the thinking item.
	var found bool
	for _, it := range sr.options {
		if it.Value == "thinking" {
			found = true
		}
	}
	if !found {
		t.Fatalf("member detail missing thinking item: %v", sr.options)
	}
	// Drive the thinking selector.
	for _, it := range sr.options {
		if it.Value == "thinking" {
			sr.onSel(it.Value, true)
			break
		}
	}
	if sr.onSel == nil {
		t.Fatal("expected thinking-level selector")
	}
	sr.onSel("minimal", true)
	def := cfg.Teams.Definitions["alpha"]
	if def.Companion.ThinkingLevel != "minimal" {
		t.Errorf("thinking = %q, want minimal", def.Companion.ThinkingLevel)
	}
}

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

func TestConfigMenu_MemberDetailHintsByRole(t *testing.T) {
	liveAM := func(cfg *config.Config) *core.AgentManager {
		return memberHintAgentManager(cfg, internal.MajorPlanner, "low")
	}
	tests := []struct {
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
	}{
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
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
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

			modelRow := rows["model"]
			if modelRow.Description != tc.wantModel {
				t.Errorf("Model Description = %q, want %q", modelRow.Description, tc.wantModel)
			}
			modeRow := rows["mode"]
			if modeRow.Description != tc.wantModeDesc || modeRow.CompactDescription != tc.wantModeComp {
				t.Errorf("Mode hints = (%q, %q), want (%q, %q)", modeRow.Description, modeRow.CompactDescription, tc.wantModeDesc, tc.wantModeComp)
			}
			thkRow := rows["thinking"]
			if thkRow.Description != tc.wantThkDesc || thkRow.CompactDescription != tc.wantThkComp {
				t.Errorf("Thinking hints = (%q, %q), want (%q, %q)", thkRow.Description, thkRow.CompactDescription, tc.wantThkDesc, tc.wantThkComp)
			}
			for _, key := range []string{"mode", "thinking"} {
				d := rows[key].Description
				if d == "(none)" || d == "inherit" {
					t.Errorf("%s row has vague hint %q", key, d)
				}
			}
		})
	}
}

func TestConfigMenu_MemberInheritClearPickers(t *testing.T) {
	scenarios := []struct {
		name         string
		def          config.TeamDefinition
		member       string
		wantModeInh  string
		wantThinkInh string
	}{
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
			wantThinkInh: "minimal", // thinking_levels.companion set below
		},
	}
	fields := []struct {
		field string
		title string
	}{
		{"mode", "Member mode:"},
		{"thinking", "Member thinking level:"},
	}
	for _, sc := range scenarios {
		for _, f := range fields {
			t.Run(sc.name+"/"+f.field, func(t *testing.T) {
				cfg := memberHintConfig()
				cfg.ThinkingLevels.Companion = "minimal"
				cfg.Teams.Definitions = map[string]config.TeamDefinition{"t": sc.def}
				wantInh := sc.wantModeInh
				if f.field == "thinking" {
					wantInh = sc.wantThinkInh
				}
				overrideVal := "reviewer"
				if f.field == "thinking" {
					overrideVal = "high"
				}

				// Seed explicit override and persist it first, so reload proves saveMember persisted the clear.
				ctx, sr, _, _ := newMenuTestContext(t, cfg)
				ctx.AgentManager = memberHintAgentManager(cfg, internal.MajorPlanner, "low")
				ctx.ModeRegistry = core.NewModeRegistry(prompts.NewRegistry(prompts.EmbeddedFS()))
				menu := newConfigMenu(*ctx)
				mem, ok := teamMemberByName(cfg.Teams.Definitions["t"], sc.member)
				if !ok {
					t.Fatalf("member %q not found", sc.member)
				}
				if f.field == "mode" {
					mem.Mode = overrideVal
				} else {
					mem.ThinkingLevel = overrideVal
				}
				menu.saveMember("t", sc.member, mem)

				persistedBefore, err := config.NewCascadeLoader(t.TempDir(), "", nil).Load()
				if err != nil {
					t.Fatalf("Load before clear: %v", err)
				}
				pb, ok := teamMemberByName(persistedBefore.Teams.Definitions["t"], sc.member)
				if !ok || (f.field == "mode" && pb.Mode != overrideVal) || (f.field == "thinking" && pb.ThinkingLevel != overrideVal) {
					t.Fatalf("precondition: override not persisted: got mode=%q thinking=%q, want field %q=%q", pb.Mode, pb.ThinkingLevel, f.field, overrideVal)
				}

				// Open member detail and click the row through the recorded callback.
				menu.openMemberDetail("t", sc.member)
				rows := memberDetailRows(t, sr)
				sr.onSel(rows[f.field].Value, true)
				if sr.title != f.title {
					t.Fatalf("picker title = %q, want %q", sr.title, f.title)
				}
				if sr.current != overrideVal {
					t.Errorf("picker current with override = %q, want %q", sr.current, overrideVal)
				}

				var inheritItem *tui.SelectorItem
				for i := range sr.options {
					it := &sr.options[i]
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
					t.Fatalf("picker missing (inherit) item: %+v", sr.options)
				}
				if inheritItem.Value != inheritClearValue {
					t.Errorf("(inherit) Value = %q, want inheritClearValue %q", inheritItem.Value, inheritClearValue)
				}
				wantPickerDesc := "inherit: " + wantInh
				if inheritItem.Description != wantPickerDesc {
					t.Errorf("(inherit) Description = %q, want %q", inheritItem.Description, wantPickerDesc)
				}
				if inheritItem.CompactDescription != wantPickerDesc {
					t.Errorf("(inherit) CompactDescription = %q, want %q", inheritItem.CompactDescription, wantPickerDesc)
				}

				// Clear via the sentinel value (production delivers non-empty Value with ok=true).
				cb := sr.onSel
				cb(inheritClearValue, true)

				afterMem, ok := teamMemberByName(cfg.Teams.Definitions["t"], sc.member)
				if !ok {
					t.Fatalf("member %q vanished after clear", sc.member)
				}
				if f.field == "mode" && afterMem.Mode != "" {
					t.Errorf("mem.Mode after (inherit) select = %q, want empty", afterMem.Mode)
				}
				if f.field == "thinking" && afterMem.ThinkingLevel != "" {
					t.Errorf("mem.ThinkingLevel after (inherit) select = %q, want empty", afterMem.ThinkingLevel)
				}
				// Clearing one override preserves the other.
				if f.field == "mode" && afterMem.ThinkingLevel != mem.ThinkingLevel {
					t.Errorf("clearing mode changed ThinkingLevel to %q, want %q", afterMem.ThinkingLevel, mem.ThinkingLevel)
				}
				if f.field == "thinking" && afterMem.Mode != mem.Mode {
					t.Errorf("clearing thinking changed Mode to %q, want %q", afterMem.Mode, mem.Mode)
				}

				// Persisted through saveMember.
				persistedAfter, err := config.NewCascadeLoader(t.TempDir(), "", nil).Load()
				if err != nil {
					t.Fatalf("Load after clear: %v", err)
				}
				pa, ok := teamMemberByName(persistedAfter.Teams.Definitions["t"], sc.member)
				if !ok {
					t.Fatalf("persisted member %q missing after clear", sc.member)
				}
				if f.field == "mode" && pa.Mode != "" {
					t.Errorf("persisted mem.Mode = %q, want cleared", pa.Mode)
				}
				if f.field == "thinking" && pa.ThinkingLevel != "" {
					t.Errorf("persisted mem.ThinkingLevel = %q, want cleared", pa.ThinkingLevel)
				}

				// saveMember returns to member detail showing the inherited value + (inherit).
				if sr.title != "Edit t."+sc.member+":" {
					t.Errorf("after clear title = %q, want member detail", sr.title)
				}
				afterRows := memberDetailRows(t, sr)
				rowAfter := afterRows[f.field]
				if rowAfter.Description != wantInh+" (inherit)" || rowAfter.CompactDescription != wantInh {
					t.Errorf("after clear row hints = (%q, %q), want (%q, %q)", rowAfter.Description, rowAfter.CompactDescription, wantInh+" (inherit)", wantInh)
				}

				// Reopen picker with unset field: current = inheritClearValue so ✓ marks (inherit).
				sr.onSel(rowAfter.Value, true)
				if sr.current != inheritClearValue {
					t.Errorf("unset picker current = %q, want inheritClearValue %q", sr.current, inheritClearValue)
				}

				// Escape (ok=false) does not mutate and backs out (empty history -> m.current = nil).
				menu.history = nil
				menu.current = func() {}
				sr.onSel("", false)
				if menu.current != nil {
					t.Errorf("Escape (!ok) did not call m.back(): m.current still non-nil")
				}
				escMem, _ := teamMemberByName(cfg.Teams.Definitions["t"], sc.member)
				if escMem.Mode != afterMem.Mode || escMem.ThinkingLevel != afterMem.ThinkingLevel {
					t.Errorf("Escape mutated member: %+v (want %+v)", escMem, afterMem)
				}
			})
		}
	}
}

func TestResolvedMemberForEdit(t *testing.T) {
	tests := []struct {
		name      string
		def       config.TeamDefinition
		member    string
		mem       config.TeamMember
		wantRole  string
		wantModel string
	}{
		{
			name:      "canonical named main role from ResolvedMembers",
			def:       config.TeamDefinition{Members: map[string]config.TeamMember{"lead": {Model: "m1", Role: config.TeamRoleMain}}},
			member:    "lead",
			mem:       config.TeamMember{Model: "m1", Role: config.TeamRoleMain},
			wantRole:  config.TeamRoleMain,
			wantModel: "m1",
		},
		{
			name:      "shorthand main normalized to main role even when raw mem.Role empty",
			def:       config.TeamDefinition{Main: &config.TeamMember{Model: "m1"}},
			member:    "main",
			mem:       config.TeamMember{Model: "m1"},
			wantRole:  config.TeamRoleMain,
			wantModel: "m1",
		},
		{
			name:      "shorthand companion normalized to reviewer role",
			def:       config.TeamDefinition{Companion: &config.TeamMember{Model: "m2"}},
			member:    "companion",
			mem:       config.TeamMember{Model: "m2"},
			wantRole:  config.TeamRoleReviewer,
			wantModel: "m2",
		},
		{
			name:      "member absent from definition defaults empty role to worker",
			def:       config.TeamDefinition{Main: &config.TeamMember{Model: "m1"}},
			member:    "ghost",
			mem:       config.TeamMember{Model: "m9"},
			wantRole:  config.TeamRoleWorker,
			wantModel: "m9",
		},
		{
			name:      "member absent from definition preserves explicit role",
			def:       config.TeamDefinition{},
			member:    "rev",
			mem:       config.TeamMember{Model: "m3", Role: config.TeamRoleReviewer},
			wantRole:  config.TeamRoleReviewer,
			wantModel: "m3",
		},
		{
			name: "mixed shorthand and map error still resolves shorthand main role",
			def: config.TeamDefinition{
				Main:    &config.TeamMember{Model: "m1"},
				Members: map[string]config.TeamMember{"w": {Model: "m2", Role: config.TeamRoleWorker}},
			},
			member:    "main",
			mem:       config.TeamMember{Model: "m1"},
			wantRole:  config.TeamRoleMain,
			wantModel: "m1",
		},
		{
			name: "mixed shorthand and map error for non-main defaults empty role to worker",
			def: config.TeamDefinition{
				Main:    &config.TeamMember{Model: "m1"},
				Members: map[string]config.TeamMember{"w": {Model: "m2", Role: config.TeamRoleWorker}},
			},
			member:    "companion",
			mem:       config.TeamMember{Model: "m2"},
			wantRole:  config.TeamRoleWorker,
			wantModel: "m2",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rm := resolvedMemberForEdit(tc.def, tc.member, tc.mem)
			if rm.Name != tc.member || rm.Member.Role != tc.wantRole || rm.Member.Model != tc.wantModel {
				t.Errorf("resolvedMemberForEdit = {Name:%q Role:%q Model:%q}, want {%q %q %q}", rm.Name, rm.Member.Role, rm.Member.Model, tc.member, tc.wantRole, tc.wantModel)
			}
		})
	}
}
