// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func fieldEngineFixture(t *testing.T) *Config {
	t.Helper()
	t.Setenv("GOA_HOME", t.TempDir())
	base, err := NewCascadeLoader(t.TempDir(), "", nil).Load()
	if err != nil {
		t.Fatalf("load defaults: %v", err)
	}
	base.ActiveProvider = "p-one"
	base.ActiveModel = "m-one"
	base.Providers = []ProviderConfig{
		{ID: "p-one", Name: "p-one", Endpoint: "http://127.0.0.1:9/v1", Provider: "custom", API: "openai-completions"},
		{ID: "p-two", Name: "p-two", Endpoint: "http://127.0.0.1:8/v1", Provider: "custom", API: "openai-completions"},
	}
	base.Models = []ModelConfig{
		{ID: "m-one", ProviderID: "p-one", Model: "m-one"},
		{ID: "m-two", ProviderID: "p-two", Model: "m-two"},
		{ID: "qwen2.5-coder", ProviderID: "p-one", Model: "qwen2.5-coder"},
	}
	base.Orchestrator = OrchestratorConfig{
		Roles: map[string]OrchestratorRole{
			"orchestrator": {Model: "m-one", Provider: "p-one"},
			"coder":        {Model: "m-one", Provider: "p-one", AllowedTools: []string{"bash", "read"}, ThinkingLevel: "high"},
			"my.role":      {Model: "m-one"},
		},
		Templates: map[string]OrchestratorTemplate{
			"duo": {
				Topology:  OrchestratorTopologyFanout,
				EntryRole: "a",
				Roles: map[string]OrchestratorRole{
					"a": {Model: "m-one", Provider: "p-one"},
					"b": {Model: "m-two", Provider: "p-two"},
				},
			},
		},
		Defaults:  OrchestratorDefaultsConfig{Topology: OrchestratorTopologyHub, EntryRole: "orchestrator"},
		Pool:      OrchestratorPoolConfig{MaxTotalAgents: 4},
		Retention: OrchestratorRetentionConfig{Enabled: true, Days: 7},
	}
	base.Teams = TeamsConfig{
		Definitions: map[string]TeamDefinition{
			"qa-pair": {
				Description: "QA pair",
				Main:        &TeamMember{Model: "m-one", Provider: "p-one", Role: "main"},
				Companion:   &TeamMember{Model: "m-one", Provider: "p-one", Role: "reviewer"},
				Review:      "agent",
				Delegation:  "agent",
				Defaults:    TeamDefaults{Autonomy: "confirm", TurnBudget: 20},
			},
			"crew": {
				Members: map[string]TeamMember{
					"lead": {Model: "m-one", Role: "main"},
					"dev":  {Model: "m-two", Provider: "p-two", Role: "worker"},
					"rev":  {Model: "m-one", Role: "reviewer"},
				},
				Review: "agent",
			},
		},
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("fixture invalid at baseline: %v", err)
	}
	return base
}

type fieldSetCase struct {
	key   string
	value string
	want  string // expected FormatConfigValue(GetConfigField(c, getKey)) after set
	get   string // optional key to read back (defaults to key)
}

func (tc fieldSetCase) readKey() string {
	if tc.get != "" {
		return tc.get
	}
	return tc.key
}

func runFieldSetCase(t *testing.T, tc fieldSetCase) {
	t.Helper()
	c := fieldEngineFixture(t)
	if err := SetConfigField(c, tc.key, tc.value); err != nil {
		t.Fatalf("SetConfigField(%q, %q) error: %v", tc.key, tc.value, err)
	}
	v, ok := GetConfigField(c, tc.readKey())
	if !ok {
		t.Fatalf("GetConfigField(%q) reported ok=false after set", tc.readKey())
	}
	if got := FormatConfigValue(v); got != tc.want {
		t.Errorf("GetConfigField(%q) = %q, want %q (raw=%v)", tc.readKey(), got, tc.want, v)
	}
	if err := ValidateSetCandidate(c, tc.key); err != nil {
		t.Fatalf("ValidateSetCandidate(%q) rejected valid set: %v", tc.key, err)
	}
}

func TestReflectiveSetCoversAllToolingLeafAndObjectKeys(t *testing.T) {
	cases := []fieldSetCase{
		{"orchestrator.roles.coder.model", "m-two", "m-two", ""},
		{"orchestrator.roles.coder.provider", "p-two", "p-two", ""},
		{"orchestrator.roles.coder.thinking_level", "xhigh", "xhigh", ""},
		{"orchestrator.roles.coder.allowed_tools", `["bash","edit","grep"]`, `["bash","edit","grep"]`, ""},
		{"orchestrator.roles.coder.allowed_tools", "bash, edit, read", `["bash","edit","read"]`, ""},
		{"orchestrator.roles.coder.context_window", "128000", "128000", ""},
		{"orchestrator.roles.coder.max_tokens", "8192", "8192", ""},
		{"orchestrator.roles.coder.prompt", "Review  carefully: check  all URLs http://x/y", "Review  carefully: check  all URLs http://x/y", ""},
		{"orchestrator.roles.tester", `{"model":"m-two","provider":"p-two","thinking_level":"high","allowed_tools":["bash","read"],"prompt":"Run  tests: go test"}`, "m-two", "orchestrator.roles.tester.model"},
		{"orchestrator.pool.max_total_agents", "16", "16", ""},
		{"orchestrator.pool.max_agents_per_model.qwen2.5-coder", "3", "3", ""},
		{"orchestrator.defaults.topology", "pipeline", "pipeline", ""},
		{"orchestrator.defaults.entry_role", "coder", "coder", ""},
		{"orchestrator.defaults.run_timeout", "45m", "45m", ""},
		{"orchestrator.defaults.activity_timeout", "3m", "3m", ""},
		{"orchestrator.defaults.idle_summarize_seconds", "0", "0", ""},
		{"orchestrator.retention.enabled", "false", "false", ""},
		{"orchestrator.retention.days", "0", "0", ""},
		{"teams.definitions.qa-pair.description", "Custom  QA pair: blue/green", "Custom  QA pair: blue/green", ""},
		{"teams.definitions.qa-pair.review", "framework", "framework", ""},
		{"teams.definitions.qa-pair.delegation", "off", "off", ""},
		{"teams.definitions.qa-pair.main.model", "m-two", "m-two", ""},
		{"teams.definitions.qa-pair.companion.thinking_level", "low", "low", ""},
		{"teams.definitions.crew.members.dev.provider", "p-one", "p-one", ""},
		{"teams.definitions.crew.members.dev.role", "worker", "worker", ""},
		{"teams.definitions.qa-pair.review_gates.triggers", "turn_end, goal_complete", `["turn_end","goal_complete"]`, ""},
		{"teams.definitions.qa-pair.review_gates.triggers", `["file_commit","run_complete"]`, `["file_commit","run_complete"]`, ""},
		{"teams.definitions.qa-pair.review_gates.quorum", "any", "any", ""},
		{"teams.definitions.qa-pair.defaults.autonomy", "yolo", "yolo", ""},
		{"teams.definitions.qa-pair.defaults.turn_budget", "35", "35", ""},
		{"teams.definitions.fresh-team", `{"description":"Fresh","members":{"lead":{"model":"m-one","role":"main"},"w":{"model":"m-two","role":"worker"}},"review":"off"}`, "off", "teams.definitions.fresh-team.review"},
		{"teams.active", "qa-pair", "qa-pair", ""},
		{"thinking_levels.explore", "low", "low", ""},
		{"thinking_levels.default", "medium", "medium", ""},
		{"multi_agent.planner_model", "m-two", "m-two", ""},
		{"multi_agent.coder_provider", "p-two", "p-two", ""},
		{"tools.agent.provider", "p-two", "p-two", ""},
		{"tools.agent.model", "m-two", "m-two", ""},
		{"tools.agent.thinking_level", "high", "high", ""},
		{"tools.agent.roles.plan.model", "m-two", "m-two", ""},
		{"tools.agent_swarm.roles.explore.thinking_level", "low", "low", ""},
		{"tools.delegate_to.roles.companion.provider", "p-two", "p-two", ""},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) { runFieldSetCase(t, tc) })
	}
}

func TestWholeEntrySetPreservesExactObjectFields(t *testing.T) {
	c := fieldEngineFixture(t)
	assertTesterRoleSet(t, c)
	assertTeamWorkflowAndFreshSet(t, c)
}

func assertTesterRoleSet(t *testing.T, c *Config) {
	t.Helper()
	rawRole := `{"model":"m-two","provider":"p-two","thinking_level":"high","allowed_tools":["bash","read"],"prompt":"Run  tests: go test"}`
	if err := SetConfigField(c, "orchestrator.roles.tester", rawRole); err != nil {
		t.Fatal(err)
	}
	r := c.Orchestrator.Roles["tester"]
	if r.Model != "m-two" || r.Provider != "p-two" || r.ThinkingLevel != "high" || r.Prompt != "Run  tests: go test" {
		t.Fatalf("tester role = %+v", r)
	}
	if strings.Join(r.AllowedTools, ",") != "bash,read" {
		t.Fatalf("tester allowed_tools = %v", r.AllowedTools)
	}
}

func assertTeamWorkflowAndFreshSet(t *testing.T, c *Config) {
	t.Helper()
	rawWF := `[{"member":"main","prompt":"Plan  a:b"},{"member":"companion","prompt":"Review","loop_back_to":"main","max_iterations":2}]`
	if err := SetConfigField(c, "teams.definitions.qa-pair.workflow", rawWF); err != nil {
		t.Fatal(err)
	}
	wf := c.Teams.Definitions["qa-pair"].Workflow
	if len(wf) != 2 || wf[0].Prompt != "Plan  a:b" || wf[1].LoopBackTo != "main" || wf[1].MaxIterations != 2 {
		t.Fatalf("workflow = %+v", wf)
	}
	if err := SetConfigField(c, "teams.definitions.fresh-team", `{"description":"Fresh","members":{"lead":{"model":"m-one","role":"main"},"w":{"model":"m-two","role":"worker"}},"review":"off"}`); err != nil {
		t.Fatal(err)
	}
	fresh, ok := c.Teams.Definitions["fresh-team"]
	if !ok || fresh.Description != "Fresh" || fresh.Review != "off" || len(fresh.Members) != 2 {
		t.Fatalf("fresh-team = %+v (ok=%v)", fresh, ok)
	}
	if err := ValidateSetCandidate(c, "teams.definitions.fresh-team"); err != nil {
		t.Fatalf("ValidateSetCandidate(fresh-team): %v", err)
	}
}

func TestReflectiveSetTemplateNestedUpdates(t *testing.T) {
	c := fieldEngineFixture(t)
	rawTmpl := `{"topology":"fanout","entry_role":"rev1","roles":{"rev1":{"model":"m-one"},"rev2":{"model":"m-two"}}}`
	if err := SetConfigField(c, "orchestrator.templates.review", rawTmpl); err != nil {
		t.Fatalf("set whole template: %v", err)
	}
	tmpl := c.Orchestrator.Templates["review"]
	if tmpl.Topology != "fanout" || tmpl.EntryRole != "rev1" || len(tmpl.Roles) != 2 {
		t.Fatalf("template review = %+v", tmpl)
	}
	if err := SetConfigField(c, "orchestrator.templates.review.entry_role", "rev2"); err != nil {
		t.Fatalf("set template entry_role: %v", err)
	}
	if err := SetConfigField(c, "orchestrator.templates.review.roles.rev2.thinking_level", "low"); err != nil {
		t.Fatalf("set template role thinking: %v", err)
	}
	updated := c.Orchestrator.Templates["review"]
	if updated.EntryRole != "rev2" || updated.Roles["rev2"].ThinkingLevel != "low" {
		t.Errorf("template nested update lost: %+v", updated)
	}
	if err := ValidateSetCandidate(c, "orchestrator.templates.review.entry_role"); err != nil {
		t.Errorf("ValidateSetCandidate(template entry_role): %v", err)
	}
}

func assertSetFailsNoBogusWrite(t *testing.T, c *Config, key, val string, wantKeyInErr bool) {
	t.Helper()
	err := SetConfigField(c, key, val)
	if err == nil {
		t.Errorf("expected error for %s=%s, got nil", key, val)
		return
	}
	if wantKeyInErr && !strings.Contains(err.Error(), key) {
		t.Errorf("error for %s should name key: %v", key, err)
	}
}

func TestReflectiveSetHandlesDottedMapKeysAndRawSpaces(t *testing.T) {
	c := fieldEngineFixture(t)
	assertDottedRoleAndPerModelPaths(t, c)
	assertPointerClearAndQuotedString(t, c)
}

func assertDottedRoleAndPerModelPaths(t *testing.T, c *Config) {
	t.Helper()
	if err := SetConfigField(c, "orchestrator.roles.my.role.model", "m-two"); err != nil {
		t.Fatalf("dotted existing role set: %v", err)
	}
	if got := c.Orchestrator.Roles["my.role"].Model; got != "m-two" {
		t.Fatalf("my.role model = %q", got)
	}
	if _, bad := c.Orchestrator.Roles["my"]; bad {
		t.Fatalf("created bogus role 'my': %v", c.Orchestrator.Roles)
	}

	rawObj := `{"model":"m-two", "provider":"p-two", "prompt":"Keep  double spaces: and colons"}`
	if err := SetConfigField(c, "orchestrator.roles.new.dotted.role", rawObj); err != nil {
		t.Fatalf("new dotted role object set: %v", err)
	}
	if err := SetConfigField(c, "orchestrator.roles.new.dotted.role.thinking_level", "xhigh"); err != nil {
		t.Fatalf("new dotted role subfield set: %v", err)
	}
	r, ok := c.Orchestrator.Roles["new.dotted.role"]
	if !ok || r.Prompt != "Keep  double spaces: and colons" || r.ThinkingLevel != "xhigh" || r.Model != "m-two" {
		t.Fatalf("new dotted role = %+v (ok=%v)", r, ok)
	}

	if err := SetConfigField(c, "context_compression.per_model.qwen2.5-coder.strategy", "hybrid"); err != nil {
		t.Fatalf("dotted per_model strategy set: %v", err)
	}
	if got := c.ContextCompression.PerModel["qwen2.5-coder"].Strategy; got != "hybrid" {
		t.Fatalf("per_model[qwen2.5-coder].Strategy = %q (map=%v)", got, c.ContextCompression.PerModel)
	}
}

func assertPointerClearAndQuotedString(t *testing.T, c *Config) {
	t.Helper()
	if err := SetConfigField(c, "orchestrator.defaults.idle_summarize_seconds", "120"); err != nil {
		t.Fatal(err)
	}
	if err := SetConfigField(c, "orchestrator.defaults.idle_summarize_seconds", "null"); err != nil {
		t.Fatalf("pointer clear null: %v", err)
	}
	if c.Orchestrator.Defaults.IdleSummarizeSeconds != nil {
		t.Fatalf("idle_summarize_seconds not nil after null")
	}
	if err := SetConfigField(c, "orchestrator.roles.coder.prompt", `"  padded  "`); err != nil {
		t.Fatalf("quoted string: %v", err)
	}
	if got := c.Orchestrator.Roles["coder"].Prompt; got != "  padded  " {
		t.Fatalf("quoted string prompt = %q, want %q", got, "  padded  ")
	}
}

func TestSetConfigFieldRejectsBadTypesAndInvalidCandidates(t *testing.T) {
	c := fieldEngineFixture(t)
	for _, bad := range [][2]string{
		{"orchestrator.pool.max_total_agents", "abc"},
		{"orchestrator.pool.max_total_agents", "3.5"},
		{"orchestrator.retention.enabled", "not-a-bool"},
		{"orchestrator.bogus_section.x", "1"},
		{"nonexistent_top_key", "x"},
	} {
		assertSetFailsNoBogusWrite(t, c, bad[0], bad[1], bad[0] == "orchestrator.pool.max_total_agents" || bad[0] == "orchestrator.retention.enabled")
	}
	if err := SetConfigField(c, "orchestrator.retention.days", "-1"); err != nil {
		t.Fatalf("engine stores int -1 (Validate rejects): %v", err)
	}
	if err := ValidateSetCandidate(c, "orchestrator.retention.days"); err == nil {
		t.Fatalf("ValidateSetCandidate must reject negative retention days")
	}
	c.Orchestrator.Retention.Days = 7
	if err := ValidateSetCandidate(c, "teams.active"); err != nil {
		t.Fatalf("valid teams.active rejected: %v", err)
	}
	c.Teams.Active = "ghost-team"
	if err := ValidateSetCandidate(c, "teams.active"); err == nil || !strings.Contains(err.Error(), "ghost-team") {
		t.Fatalf("expected clear unknown team error, got %v", err)
	}
}

func TestRemoveConfigKeySupportsToolingPaths(t *testing.T) {
	c := fieldEngineFixture(t)
	assertRemovePointerAndRole(t, c)
	assertRemoveMemberAndWorkflow(t, c)
}

func assertRemovePointerAndRole(t *testing.T, c *Config) {
	t.Helper()
	if err := SetConfigField(c, "orchestrator.defaults.idle_summarize_seconds", "90"); err != nil {
		t.Fatal(err)
	}
	if err := RemoveConfigField(c, "orchestrator.defaults.idle_summarize_seconds"); err != nil {
		t.Fatalf("remove pointer leaf: %v", err)
	}
	if c.Orchestrator.Defaults.IdleSummarizeSeconds != nil {
		t.Fatalf("pointer leaf not nil after remove")
	}
	if err := RemoveConfigField(c, "orchestrator.roles.my.role"); err != nil {
		t.Fatalf("remove dotted role entry: %v", err)
	}
	if _, ok := c.Orchestrator.Roles["my.role"]; ok {
		t.Fatalf("dotted role entry still present after remove")
	}
	if err := RemoveConfigField(c, "orchestrator.roles.does.not.exist"); err == nil {
		t.Fatalf("removing nonexistent role should return error")
	}
}

func assertRemoveMemberAndWorkflow(t *testing.T, c *Config) {
	t.Helper()
	if err := RemoveConfigField(c, "teams.definitions.crew.members.rev"); err != nil {
		t.Fatalf("remove member entry: %v", err)
	}
	if _, ok := c.Teams.Definitions["crew"].Members["rev"]; ok {
		t.Fatalf("member rev still present after remove")
	}
	if err := SetConfigField(c, "teams.definitions.qa-pair.workflow", `[{"member":"main"}]`); err != nil {
		t.Fatal(err)
	}
	if err := RemoveConfigField(c, "teams.definitions.qa-pair.workflow"); err != nil {
		t.Fatalf("remove workflow: %v", err)
	}
	if c.Teams.Definitions["qa-pair"].Workflow != nil {
		t.Fatalf("workflow not nil after remove")
	}
	if err := RemoveConfigField(c, "bogus.unknown.path"); err == nil {
		t.Fatalf("removing unknown key should return error")
	}
}

func TestGetConfigFieldFormatsAndToolToggleInversion(t *testing.T) {
	c := fieldEngineFixture(t)
	cases := []struct {
		key         string
		value       string
		wantGet     string
		wantClarify bool
	}{
		{"tools.enabled.ask_user_question", "false", "false", true},
		{"tools.enabled.clarify_disabled", "true", "true", true},
		{"tools.enabled.ask_user_question", "true", "true", false},
		{"tools.enabled.agent", "true", "true", false},
	}
	for _, tc := range cases {
		if err := SetConfigField(c, tc.key, tc.value); err != nil {
			t.Fatalf("SetConfigField(%s, %s): %v", tc.key, tc.value, err)
		}
		v, ok := GetConfigField(c, tc.key)
		if !ok || FormatConfigValue(v) != tc.wantGet {
			t.Errorf("GetConfigField(%s) = %v (ok=%v), want %s", tc.key, v, ok, tc.wantGet)
		}
		if c.Tools.Enabled.ClarifyDisabled != tc.wantClarify {
			t.Errorf("after %s=%s ClarifyDisabled = %v, want %v", tc.key, tc.value, c.Tools.Enabled.ClarifyDisabled, tc.wantClarify)
		}
	}
	if err := SetConfigField(c, "tools.enabled.nonexistent_tool_xyz", "true"); err == nil {
		t.Errorf("unknown tool under tools.enabled must error")
	}
	if err := SetConfigField(c, "orchestrator.roles.coder.provider", ""); err != nil {
		t.Fatal(err)
	}
	v, ok := GetConfigField(c, "orchestrator.roles.coder.provider")
	if !ok || FormatConfigValue(v) != "" {
		t.Errorf("unset optional string get = %v ok=%v", v, ok)
	}
	if _, ok := GetConfigField(c, "orchestrator.roles.does_not_exist.model"); ok {
		t.Errorf("nonexistent map key get should report ok=false")
	}
	assertRoleJSONFormatAndPromptRoundTrip(t, c)
}

func assertRoleJSONFormatAndPromptRoundTrip(t *testing.T, c *Config) {
	t.Helper()
	v, ok := GetConfigField(c, "orchestrator.roles.coder")
	if !ok {
		t.Fatalf("get whole role failed")
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(FormatConfigValue(v)), &m); err != nil {
		t.Fatalf("struct format not valid JSON: %v", err)
	}
	if _, hasModel := m["model"]; !hasModel {
		t.Errorf("struct JSON missing yaml key 'model': %v", m)
	}
	if _, hasGoName := m["Model"]; hasGoName {
		t.Errorf("struct JSON leaked Go field name 'Model': %v", m)
	}
	if err := SetConfigField(c, "orchestrator.roles.coder.prompt", "line1: a\n  line2  b"); err != nil {
		t.Fatal(err)
	}
	got, ok := GetConfigField(c, "orchestrator.roles.coder.prompt")
	if !ok || got.(string) != "line1: a\n  line2  b" {
		t.Fatalf("round-trip prompt = %q (ok=%v)", got, ok)
	}
}

func TestSettableKeySpecsExamplesValidOnFixture(t *testing.T) {
	specs := SettableKeySpecs()
	if len(specs) < 100 {
		t.Fatalf("SettableKeySpecs has only %d entries, want >= 100 covering tooling keys", len(specs))
	}
	seenPattern := map[string]bool{}
	for _, sp := range specs {
		checkOneSpec(t, sp, seenPattern)
	}
	for _, rp := range requiredCatalogPatterns() {
		if !seenPattern[rp] {
			t.Errorf("catalog missing advertised key pattern %q", rp)
		}
	}
}

func checkOneSpec(t *testing.T, sp ConfigKeySpec, seen map[string]bool) {
	t.Helper()
	if sp.Pattern == "" || sp.ExampleKey == "" || sp.Summary == "" {
		t.Errorf("incomplete spec: %+v", sp)
		return
	}
	if seen[sp.Pattern] {
		t.Errorf("duplicate pattern %q", sp.Pattern)
	}
	seen[sp.Pattern] = true
	c := fieldEngineFixture(t)
	if err := SetConfigField(c, sp.ExampleKey, sp.ExampleValue); err != nil {
		t.Errorf("spec %s example %s=%q failed SetConfigField: %v", sp.Pattern, sp.ExampleKey, sp.ExampleValue, err)
		return
	}
	if err := ValidateSetCandidate(c, sp.ExampleKey); err != nil {
		t.Errorf("spec %s example %s=%q failed ValidateSetCandidate: %v", sp.Pattern, sp.ExampleKey, sp.ExampleValue, err)
	}
}

func requiredCatalogPatterns() []string {
	return []string{
		"active_model", "active_provider", "thinking_level", "thinking_levels.default",
		"thinking_levels.main_agent", "thinking_levels.companion", "thinking_levels.planner",
		"thinking_levels.coder", "thinking_levels.explore",
		"orchestrator.roles.*", "orchestrator.roles.*.model", "orchestrator.roles.*.provider",
		"orchestrator.roles.*.thinking_level", "orchestrator.roles.*.allowed_tools",
		"orchestrator.pool.max_total_agents", "orchestrator.pool.max_agents_per_model.*",
		"orchestrator.defaults.topology", "orchestrator.defaults.entry_role",
		"orchestrator.defaults.run_timeout", "orchestrator.defaults.activity_timeout",
		"orchestrator.defaults.idle_summarize_seconds", "orchestrator.default_template",
		"orchestrator.retention.enabled", "orchestrator.retention.days",
		"teams.active", "teams.definitions.*", "teams.definitions.*.description",
		"teams.definitions.*.review", "teams.definitions.*.delegation",
		"teams.definitions.*.main.model", "teams.definitions.*.companion.model",
		"teams.definitions.*.members.*.model", "teams.definitions.*.members.*.provider",
		"teams.definitions.*.members.*.role", "teams.definitions.*.members.*.thinking_level",
		"teams.definitions.*.review_gates.triggers", "teams.definitions.*.review_gates.quorum",
		"teams.definitions.*.defaults.autonomy", "teams.definitions.*.defaults.turn_budget",
		"teams.definitions.*.workflow",
		"tools.agent.model", "tools.agent.provider", "tools.agent.thinking_level",
		"tools.agent.roles.*.model", "tools.agent_swarm.model", "tools.agent_swarm.roles.*.model",
		"tools.delegate_to.model", "tools.delegate_to.roles.*.model",
		"multi_agent.enabled", "multi_agent.planner_model", "multi_agent.coder_model", "multi_agent.explore_model",
		"tools.image_generation.enabled", "tools.image_generation.models", "tools.image_generation.jail",
		"tools.image_generation.image_cost_usd", "tools.image_generation.default_aspect",
	}
}

func TestValidateSetCandidateStallPairRule(t *testing.T) {
	c := fieldEngineFixture(t)
	c.Execution.ActivityTimeout = "2m"
	if err := SetConfigField(c, "execution.activity_warn_after", "1m"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateSetCandidate(c, "execution.activity_warn_after"); err != nil {
		t.Fatalf("1m warn under 1m30s stall should be valid: %v", err)
	}
	if err := SetConfigField(c, "execution.activity_warn_after", "5m"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateSetCandidate(c, "execution.activity_warn_after"); err == nil || !strings.Contains(err.Error(), ErrStallPairRefused.Error()) {
		t.Fatalf("oversized warn should refuse with ErrStallPairRefused, got %v", err)
	}
	if err := SetConfigField(c, "execution.activity_timeout", "30s"); err != nil {
		t.Fatal(err)
	}
	if err := SetConfigField(c, "execution.activity_warn_after", "20s"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateSetCandidate(c, "execution.activity_timeout"); err != nil {
		t.Fatalf("20s warn under 22.5s stall of 30s window should pass: %v", err)
	}
}
