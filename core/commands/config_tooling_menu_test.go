// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/tui"
)

func setupToolingMenuTest(t *testing.T, cfg *config.Config) (*core.Context, *selectRecorder, *configMenu, *[]string) {
	t.Helper()
	ctx, sr, _, _ := newMenuTestContext(t, cfg)
	t.Setenv("GOA_HOME", os.Getenv("HOME"))
	projectDir := t.TempDir()
	ctx.ConfigSaver = config.NewCascadeLoader(projectDir, "", nil)
	seedToolingMenuHomeSections(t, ctx.ConfigSaver, cfg)
	renders := []string{}
	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, onSelected func(string, bool)) {
		renders = append(renders, title)
		sr.title = title
		sr.options = options
		sr.current = current
		sr.onSel = onSelected
	}
	menu := newConfigMenu(*ctx)
	return ctx, sr, menu, &renders
}

func seedToolingMenuHomeSections(t *testing.T, saver config.ConfigSaver, cfg *config.Config) {
	t.Helper()
	if len(cfg.Providers) > 0 {
		if err := saver.SaveHomeFieldValue([]string{"providers"}, cfg.Providers); err != nil {
			t.Fatalf("seed home providers: %v", err)
		}
	}
	if len(cfg.Models) > 0 {
		if err := saver.SaveHomeFieldValue([]string{"models"}, cfg.Models); err != nil {
			t.Fatalf("seed home models: %v", err)
		}
	}
	if len(cfg.Teams.Definitions) > 0 {
		if err := saver.SaveHomeFieldValue([]string{"teams"}, cfg.Teams); err != nil {
			t.Fatalf("seed home teams: %v", err)
		}
	}
}

func reloadToolingMenuHomeConfig(t *testing.T) *config.Config {
	t.Helper()
	loader := config.NewCascadeLoader(t.TempDir(), "", nil)
	reloaded, rep, err := loader.LoadWithReport()
	if err != nil || rep.UsedDefaults {
		t.Fatalf("reload failed (UsedDefaults=%v): err=%v fallback=%v", rep.UsedDefaults, err, rep.FallbackErr)
	}
	return reloaded
}

func assertOptionValues(t *testing.T, items []tui.SelectorItem, want []string) {
	t.Helper()
	got := make([]string, 0, len(items))
	for _, it := range items {
		got = append(got, it.Value)
	}
	if len(got) != len(want) {
		t.Fatalf("option values = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("option values = %v, want %v", got, want)
		}
	}
}

func findSelectorItem(t *testing.T, items []tui.SelectorItem, value string) tui.SelectorItem {
	t.Helper()
	for _, it := range items {
		if it.Value == value {
			return it
		}
	}
	t.Fatalf("selector missing item %q (have %d items)", value, len(items))
	return tui.SelectorItem{}
}

func assertSingleNewRender(t *testing.T, stage string, renders *[]string, before int, wantTitle string) {
	t.Helper()
	got := (*renders)[before:]
	if len(got) != 1 {
		t.Fatalf("%s: selector renders = %v, want exactly 1 render", stage, got)
	}
	if got[0] != wantTitle {
		t.Fatalf("%s: rendered title = %q, want %q", stage, got[0], wantTitle)
	}
}

func multiAgentTestConfig() *config.Config {
	return &config.Config{
		ActiveProvider: "p1",
		ActiveModel:    "m1",
		Providers: []config.ProviderConfig{
			{ID: "p1", Name: "Provider One"},
			{ID: "p2", Name: "Provider Two"},
		},
		Models: []config.ModelConfig{
			{ID: "m1", ProviderID: "p1", Model: "m1-api"},
			{ID: "m2", ProviderID: "p2", Model: "m2-api"},
		},
	}
}

func checkMultiAgentRowsLayout(t *testing.T, sr *selectRecorder) {
	t.Helper()
	if sr.title != "Multi-agent settings:" {
		t.Fatalf("title = %q, want Multi-agent settings:", sr.title)
	}
	wantRows := []string{
		"enabled", "pattern", "max_companion_cycles",
		"companion_model", "companion_thinking",
		"planner_model", "planner_thinking",
		"coder_model", "coder_thinking",
		"explore_model", "explore_thinking",
		"tool_bindings",
	}
	assertOptionValues(t, sr.options, wantRows)
	assertAllPreserveOrder(t, sr.options)
	for _, it := range sr.options {
		if strings.HasSuffix(it.Value, "_provider") {
			t.Errorf("standalone provider row %q must not exist on multi-agent page", it.Value)
		}
	}
}

type multiAgentModelPickCase struct {
	row        string
	pick       string
	wantTitle  string
	checkModel func(*config.Config) string
	checkProv  func(*config.Config) string
}

func multiAgentModelPickCases() []multiAgentModelPickCase {
	return []multiAgentModelPickCase{
		{"companion_model", "m2", "Select companion model:",
			func(c *config.Config) string { return c.MultiAgent.CompanionModel },
			func(c *config.Config) string { return c.MultiAgent.CompanionProvider }},
		{"planner_model", "m2", "Select planner model:",
			func(c *config.Config) string { return c.MultiAgent.PlannerModel },
			func(c *config.Config) string { return c.MultiAgent.PlannerProvider }},
		{"coder_model", "m1", "Select coder model:",
			func(c *config.Config) string { return c.MultiAgent.CoderModel },
			func(c *config.Config) string { return c.MultiAgent.CoderProvider }},
		{"explore_model", "m2", "Select explore model:",
			func(c *config.Config) string { return c.MultiAgent.ExploreModel },
			func(c *config.Config) string { return c.MultiAgent.ExploreProvider }},
	}
}

func checkMultiAgentModelBindingsUI(t *testing.T, sr *selectRecorder, cfg *config.Config, renders *[]string) {
	t.Helper()
	for _, tc := range multiAgentModelPickCases() {
		beforeOpen := len(*renders)
		sr.onSel(tc.row, true)
		assertSingleNewRender(t, tc.row+" open", renders, beforeOpen, tc.wantTitle)
		beforePick := len(*renders)
		sr.onSel(tc.pick, true)
		assertSingleNewRender(t, tc.row+" pick", renders, beforePick, "Multi-agent settings:")
		if got := tc.checkModel(cfg); got != tc.pick {
			t.Errorf("%s model = %q, want %q", tc.row, got, tc.pick)
		}
		if wantProv := providerIDForModel(cfg, tc.pick); tc.checkProv(cfg) != wantProv {
			t.Errorf("%s provider = %q, want %q", tc.row, tc.checkProv(cfg), wantProv)
		}
	}
}

type multiAgentThinkingCase struct {
	row       string
	wantTitle string
	get       func(*config.Config) string
}

func multiAgentThinkingCases() []multiAgentThinkingCase {
	return []multiAgentThinkingCase{
		{"companion_thinking", "Companion thinking level:", func(c *config.Config) string { return c.ThinkingLevels.Companion }},
		{"planner_thinking", "Planner thinking level:", func(c *config.Config) string { return c.ThinkingLevels.Planner }},
		{"coder_thinking", "Coder thinking level:", func(c *config.Config) string { return c.ThinkingLevels.Coder }},
		{"explore_thinking", "Explore thinking level:", func(c *config.Config) string { return c.ThinkingLevels.Explore }},
	}
}

func assertThinkingPickerOptions(t *testing.T, sr *selectRecorder) {
	t.Helper()
	assertAllPreserveOrder(t, sr.options)
	inherit := findSelectorItem(t, sr.options, inheritClearValue)
	if inherit.Label != "(inherit)" {
		t.Errorf("inherit label = %q, want (inherit)", inherit.Label)
	}
	for _, lvl := range []string{"off", "minimal", "low", "medium", "high", "xhigh"} {
		findSelectorItem(t, sr.options, lvl)
	}
}

func checkMultiAgentThinkingBindingsUI(t *testing.T, sr *selectRecorder, cfg *config.Config, renders *[]string) {
	t.Helper()
	for _, tc := range multiAgentThinkingCases() {
		beforeOpen := len(*renders)
		sr.onSel(tc.row, true)
		assertSingleNewRender(t, tc.row+" open", renders, beforeOpen, tc.wantTitle)
		assertThinkingPickerOptions(t, sr)
		beforePick := len(*renders)
		sr.onSel("high", true)
		assertSingleNewRender(t, tc.row+" pick", renders, beforePick, "Multi-agent settings:")
		if got := tc.get(cfg); got != "high" {
			t.Errorf("%s thinking = %q, want high", tc.row, got)
		}
		// Clear back to inherit via (inherit) row, never "" as selector value.
		sr.onSel(tc.row, true)
		sr.onSel(inheritClearValue, true)
		if got := tc.get(cfg); got != "" {
			t.Errorf("%s thinking after (inherit) = %q, want empty", tc.row, got)
		}
	}
}

func TestMultiAgentSettingsPageExposesPlannerCoderExploreBindings(t *testing.T) {
	cfg := multiAgentTestConfig()
	_, sr, menu, renders := setupToolingMenuTest(t, cfg)

	if err := menu.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	sr.onSel("multi_agent", true)
	checkMultiAgentRowsLayout(t, sr)
	checkMultiAgentModelBindingsUI(t, sr, cfg, renders)
	checkMultiAgentThinkingBindingsUI(t, sr, cfg, renders)

	// Enabled toggle stays on page with a single render.
	beforeToggle := len(*renders)
	sr.onSel("enabled", true)
	if !cfg.MultiAgent.Enabled {
		t.Errorf("multi-agent enabled toggle did not flip to true")
	}
	assertSingleNewRender(t, "enabled toggle", renders, beforeToggle, "Multi-agent settings:")
}

func memberBindingTestConfig() *config.Config {
	return &config.Config{
		ActiveProvider: "p1",
		ActiveModel:    "m1",
		Providers: []config.ProviderConfig{
			{ID: "p1", Name: "Provider One"},
			{ID: "p2", Name: "Provider Two"},
		},
		Models: []config.ModelConfig{
			{ID: "m1", ProviderID: "p1", Model: "m1-api"},
			{ID: "m2", ProviderID: "p2", Model: "m2-api"},
			{ID: "m3", ProviderID: "p1", Model: "m3-api"},
		},
		Teams: config.TeamsConfig{
			Definitions: map[string]config.TeamDefinition{
				"qa": {
					Review: "off",
					Members: map[string]config.TeamMember{
						"main":     {Model: "m1", Role: config.TeamRoleMain},
						"worker-a": {Model: "m1", Role: config.TeamRoleWorker},
					},
				},
			},
		},
	}
}

func memberMemberForTest(cfg *config.Config, team, member string) config.TeamMember {
	def := cfg.Teams.Definitions[team]
	if len(def.Members) > 0 {
		return def.Members[member]
	}
	m, _ := teamMemberByName(def, member)
	return m
}

func checkAgentToolBindingPageFlow(t *testing.T, sr *selectRecorder, cfg *config.Config, renders *[]string) {
	t.Helper()
	beforeRoot := len(*renders)
	sr.onSel("tool_bindings", true)
	assertSingleNewRender(t, "open tool bindings", renders, beforeRoot, "Tool model bindings:")
	assertOptionValues(t, sr.options, []string{"agent", "agent_swarm", "delegate_to"})
	assertAllPreserveOrder(t, sr.options)

	beforeAgent := len(*renders)
	sr.onSel("agent", true)
	assertSingleNewRender(t, "open agent binding", renders, beforeAgent, "Agent model binding:")
	assertOptionValues(t, sr.options, []string{"provider", "model", "thinking_level", "role:coder", "role:explore", "role:plan"})
	assertAllPreserveOrder(t, sr.options)

	beforeProvOpen := len(*renders)
	sr.onSel("provider", true)
	assertSingleNewRender(t, "provider picker open", renders, beforeProvOpen, "Tool binding provider:")
	assertAllPreserveOrder(t, sr.options)
	if provInherit := findSelectorItem(t, sr.options, inheritClearValue); provInherit.Label != "(inherit)" {
		t.Errorf("provider (inherit) label = %q", provInherit.Label)
	}
	beforeProvPick := len(*renders)
	sr.onSel("p1", true)
	assertSingleNewRender(t, "provider pick", renders, beforeProvPick, "Agent model binding:")
	if cfg.Tools.Agent.Provider != "p1" {
		t.Errorf("Tools.Agent.Provider = %q, want p1", cfg.Tools.Agent.Provider)
	}

	sr.onSel("model", true)
	if sr.title != "Tool binding model:" {
		t.Fatalf("model picker title = %q, want Tool binding model:", sr.title)
	}
	assertAllPreserveOrder(t, sr.options)
	findSelectorItem(t, sr.options, inheritClearValue)
	findSelectorItem(t, sr.options, config.ModelMain)
	sr.onSel("m2", true)
	if cfg.Tools.Agent.Model != "m2" {
		t.Errorf("Tools.Agent.Model = %q, want m2", cfg.Tools.Agent.Model)
	}
}

func checkAgentCoderRoleBindingFlow(t *testing.T, sr *selectRecorder, cfg *config.Config, renders *[]string) {
	t.Helper()
	sr.onSel("role:coder", true)
	if sr.title != "Agent coder:" {
		t.Fatalf("role page title = %q, want Agent coder:", sr.title)
	}
	assertOptionValues(t, sr.options, []string{"provider", "model", "thinking_level"})
	sr.onSel("model", true)
	sr.onSel("m1", true)
	if sr.title != "Agent coder:" {
		t.Fatalf("after role model pick title = %q, want Agent coder:", sr.title)
	}
	sr.onSel("thinking_level", true)
	if sr.title != "Tool binding thinking level:" {
		t.Fatalf("role thinking picker title = %q, want Tool binding thinking level:", sr.title)
	}
	sr.onSel("low", true)
	if cfg.Tools.Agent.Roles["coder"].Model != "m1" || cfg.Tools.Agent.Roles["coder"].ThinkingLevel != "low" {
		t.Errorf("agent coder role binding = %+v", cfg.Tools.Agent.Roles["coder"])
	}

	// Clear role model via (inherit) and verify parent role survives.
	sr.onSel("model", true)
	sr.onSel(inheritClearValue, true)
	if got := cfg.Tools.Agent.Roles["coder"]; got.Model != "" || got.ThinkingLevel != "low" {
		t.Errorf("after clearing role model, binding = %+v, want model cleared and thinking low", got)
	}
	// Esc from role page returns to tool page with one render.
	beforeEsc := len(*renders)
	sr.onSel("", false)
	assertSingleNewRender(t, "role page Esc", renders, beforeEsc, "Agent model binding:")
}

func checkAgentSwarmAndDelegateToToolBindingFlows(t *testing.T, sr *selectRecorder, cfg *config.Config) {
	t.Helper()
	sr.onSel("", false) // back to Tool model bindings:
	sr.onSel("agent_swarm", true)
	if sr.title != "Agent swarm model binding:" {
		t.Fatalf("agent_swarm page title = %q, want Agent swarm model binding:", sr.title)
	}
	assertOptionValues(t, sr.options, []string{"provider", "model", "thinking_level", "role:coder", "role:explore", "role:plan"})
	sr.onSel("role:plan", true)
	sr.onSel("thinking_level", true)
	sr.onSel("medium", true)
	if cfg.Tools.AgentSwarm.Roles["plan"].ThinkingLevel != "medium" {
		t.Errorf("agent_swarm plan thinking = %q, want medium", cfg.Tools.AgentSwarm.Roles["plan"].ThinkingLevel)
	}

	// After agent_swarm plan thinking pick we are on the "Agent swarm plan:" role page.
	sr.onSel("", false) // back to Agent swarm model binding:
	sr.onSel("", false) // back to Tool model bindings:
	if sr.title != "Tool model bindings:" {
		t.Fatalf("expected Tool model bindings: before delegate_to, got %q", sr.title)
	}

	// Delegate to includes built-ins + defined team member names.
	sr.onSel("delegate_to", true)
	if sr.title != "Delegate to model bindings:" {
		t.Fatalf("delegate_to page title = %q, want Delegate to model bindings:", sr.title)
	}
	assertOptionValues(t, sr.options, []string{
		"provider", "model", "thinking_level",
		"role:companion", "role:planner", "role:coder", "role:main", "role:worker-a",
	})
	sr.onSel("role:worker-a", true)
	if sr.title != "Delegate to worker-a:" {
		t.Fatalf("worker-a role title = %q, want Delegate to worker-a:", sr.title)
	}
	sr.onSel("model", true)
	sr.onSel("m3", true)
	sr.onSel("provider", true)
	sr.onSel("p2", true)
	if got := cfg.Tools.DelegateTo.Roles["worker-a"]; got.Model != "m3" || got.Provider != "p2" {
		t.Errorf("delegate_to worker-a binding = %+v, want model m3 provider p2", got)
	}
}

func assertToolBindingsPersistedOnReload(t *testing.T) {
	t.Helper()
	reloaded := reloadToolingMenuHomeConfig(t)
	if reloaded.Tools.Agent.Provider != "p1" || reloaded.Tools.Agent.Model != "m2" {
		t.Errorf("reloaded agent default binding = %+v, want provider p1 model m2", reloaded.Tools.Agent)
	}
	if got := reloaded.Tools.Agent.Roles["coder"]; got.Model != "" || got.ThinkingLevel != "low" {
		t.Errorf("reloaded agent coder role = %+v", got)
	}
	if reloaded.Tools.AgentSwarm.Roles["plan"].ThinkingLevel != "medium" {
		t.Errorf("reloaded agent_swarm plan thinking = %q", reloaded.Tools.AgentSwarm.Roles["plan"].ThinkingLevel)
	}
	if got := reloaded.Tools.DelegateTo.Roles["worker-a"]; got.Model != "m3" || got.Provider != "p2" {
		t.Errorf("reloaded delegate_to worker-a binding = %+v", got)
	}
}

func TestToolBindingSettingsPagesSetValuesViaApplySet(t *testing.T) {
	cfg := memberBindingTestConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("fixture must be valid: %v", err)
	}
	_, sr, menu, renders := setupToolingMenuTest(t, cfg)

	if err := menu.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	sr.onSel("multi_agent", true)
	checkAgentToolBindingPageFlow(t, sr, cfg, renders)
	checkAgentCoderRoleBindingFlow(t, sr, cfg, renders)
	checkAgentSwarmAndDelegateToToolBindingFlows(t, sr, cfg)
	assertToolBindingsPersistedOnReload(t)
}

func assertPersistedMemberProvider(t *testing.T, want string) {
	t.Helper()
	reloaded := reloadToolingMenuHomeConfig(t)
	if got := memberMemberForTest(reloaded, "qa", "worker-a").Provider; got != want {
		t.Errorf("persisted member Provider on reload = %q, want %q", got, want)
	}
}

func checkMemberProviderSetAndModelContract(t *testing.T, sr *selectRecorder, cfg *config.Config, renders *[]string) {
	t.Helper()
	// Select p2: sets TeamMember.Provider on worker-a only, persists, returns once to detail.
	beforePick := len(*renders)
	sr.onSel("p2", true)
	assertSingleNewRender(t, "provider pick", renders, beforePick, "Edit qa.worker-a:")
	if got := memberMemberForTest(cfg, "qa", "worker-a"); got.Provider != "p2" || got.Model != "m1" {
		t.Errorf("worker-a after provider pick = %+v, want Provider p2 Model m1", got)
	}
	if got := memberMemberForTest(cfg, "qa", "main"); got.Provider != "" {
		t.Errorf("main member provider unexpectedly changed to %q", got.Provider)
	}
	assertPersistedMemberProvider(t, "p2")

	// Model row contract: picks model ID, keeps explicit member.Provider unchanged.
	sr.onSel("model", true)
	if sr.title != "Member model:" {
		t.Fatalf("model picker title = %q, want Member model:", sr.title)
	}
	beforeModelPick := len(*renders)
	sr.onSel("m3", true) // m3 is configured under p1 while override is p2
	assertSingleNewRender(t, "model pick", renders, beforeModelPick, "Edit qa.worker-a:")
	if got := memberMemberForTest(cfg, "qa", "worker-a"); got.Model != "m3" || got.Provider != "p2" {
		t.Errorf("after model pick with explicit provider override: member = %+v, want Model m3 Provider p2 preserved", got)
	}
	provRowAfter := findSelectorItem(t, sr.options, "provider")
	if !strings.Contains(provRowAfter.Description, "p2") {
		t.Errorf("overridden Provider row description = %q, want p2", provRowAfter.Description)
	}
}

func checkMemberProviderClearAndEsc(t *testing.T, sr *selectRecorder, cfg *config.Config, renders *[]string) {
	t.Helper()
	// (inherit) clears Provider to "" without touching Model, one render.
	sr.onSel("provider", true)
	if sr.current != "p2" {
		t.Errorf("picker current with override = %q, want p2", sr.current)
	}
	beforeClear := len(*renders)
	sr.onSel(inheritClearValue, true)
	assertSingleNewRender(t, "provider inherit clear", renders, beforeClear, "Edit qa.worker-a:")
	if got := memberMemberForTest(cfg, "qa", "worker-a"); got.Provider != "" || got.Model != "m3" {
		t.Errorf("after (inherit) clear: member = %+v, want Provider empty and Model m3", got)
	}

	// Esc from provider picker returns to detail without mutating member.
	sr.onSel("provider", true)
	beforeEsc := len(*renders)
	sr.onSel("", false)
	assertSingleNewRender(t, "provider Esc", renders, beforeEsc, "Edit qa.worker-a:")
	if got := memberMemberForTest(cfg, "qa", "worker-a"); got.Provider != "" {
		t.Errorf("Esc on provider picker changed Provider to %q", got.Provider)
	}
}

func TestTeamMemberProviderRowSetsAndClearsOverride(t *testing.T) {
	cfg := memberBindingTestConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("fixture must be valid: %v", err)
	}
	_, sr, menu, renders := setupToolingMenuTest(t, cfg)

	if err := menu.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	menu.open(func() { menu.openMemberDetail("qa", "worker-a") })
	if sr.title != "Edit qa.worker-a:" {
		t.Fatalf("member detail title = %q", sr.title)
	}
	provRow := findSelectorItem(t, sr.options, "provider")
	if provRow.Label != "Provider" {
		t.Fatalf("Provider row label = %q, want Provider", provRow.Label)
	}
	if !strings.Contains(provRow.Description, "p1") || !strings.Contains(provRow.Description, "inherit") {
		t.Errorf("unset Provider row description = %q, want inherit hint naming resolved provider p1", provRow.Description)
	}

	beforeOpen := len(*renders)
	sr.onSel("provider", true)
	assertSingleNewRender(t, "provider picker open", renders, beforeOpen, "Member provider:")
	assertAllPreserveOrder(t, sr.options)
	if inheritItem := findSelectorItem(t, sr.options, inheritClearValue); inheritItem.Label != "(inherit)" {
		t.Errorf("(inherit) label = %q", inheritItem.Label)
	}
	findSelectorItem(t, sr.options, "p1")
	findSelectorItem(t, sr.options, "p2")
	if sr.current != inheritClearValue {
		t.Errorf("picker current = %q, want inheritClearValue", sr.current)
	}

	checkMemberProviderSetAndModelContract(t, sr, cfg, renders)
	checkMemberProviderClearAndEsc(t, sr, cfg, renders)
}

func TestSaveMemberValidatedRejectsInvalidCandidate(t *testing.T) {
	cfg := memberBindingTestConfig()
	_, _, menu, _ := setupToolingMenuTest(t, cfg)
	beforeMember := memberMemberForTest(cfg, "qa", "worker-a")
	if menu.saveMemberValidated("qa", "worker-a", config.TeamMember{Model: "m1", Provider: "ghost", Role: config.TeamRoleWorker}) {
		t.Error("saveMemberValidated accepted unknown provider")
	}
	if menu.saveMemberValidated("qa", "worker-a", config.TeamMember{Model: "ghost-model", Role: config.TeamRoleWorker}) {
		t.Error("saveMemberValidated accepted unknown model")
	}
	if after := memberMemberForTest(cfg, "qa", "worker-a"); !reflect.DeepEqual(after, beforeMember) {
		t.Errorf("failed pre-check mutated member: got %+v, want %+v", after, beforeMember)
	}
}
