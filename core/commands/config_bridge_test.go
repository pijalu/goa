// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
)

func bridgeFixtureConfig(t *testing.T) *config.Config {
	t.Helper()
	home := t.TempDir()
	t.Setenv("GOA_HOME", home)
	t.Setenv("HOME", home)
	base, err := config.NewCascadeLoader(t.TempDir(), "", nil).Load()
	if err != nil {
		t.Fatalf("load defaults: %v", err)
	}
	base.ActiveProvider = "p-one"
	base.ActiveModel = "m-one"
	base.Providers = []config.ProviderConfig{
		{ID: "p-one", Name: "p-one", Endpoint: "http://127.0.0.1:9/v1", Provider: "custom", API: "openai-completions"},
		{ID: "p-two", Name: "p-two", Endpoint: "http://127.0.0.1:8/v1", Provider: "custom", API: "openai-completions"},
	}
	base.Models = []config.ModelConfig{
		{ID: "m-one", ProviderID: "p-one", Model: "m-one"},
		{ID: "m-two", ProviderID: "p-two", Model: "m-two"},
		{ID: "qwen-local", ProviderID: "p-one", Model: "qwen-local"},
		{ID: "qwen2.5-coder", ProviderID: "p-one", Model: "qwen2.5-coder"},
	}
	base.Orchestrator = config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "m-one", Provider: "p-one"},
			"coder":        {Model: "m-one", Provider: "p-one", AllowedTools: []string{"bash", "read"}, ThinkingLevel: "high"},
			"my.role":      {Model: "m-one"},
		},
		Templates: map[string]config.OrchestratorTemplate{
			"duo": {
				Topology:  config.OrchestratorTopologyFanout,
				EntryRole: "a",
				Roles: map[string]config.OrchestratorRole{
					"a": {Model: "m-one", Provider: "p-one"},
					"b": {Model: "m-two", Provider: "p-two"},
				},
			},
		},
		Defaults:  config.OrchestratorDefaultsConfig{Topology: config.OrchestratorTopologyHub, EntryRole: "orchestrator"},
		Pool:      config.OrchestratorPoolConfig{MaxTotalAgents: 4},
		Retention: config.OrchestratorRetentionConfig{Enabled: true, Days: 7},
	}
	base.Teams = config.TeamsConfig{
		Definitions: map[string]config.TeamDefinition{
			"qa-pair": {
				Description: "QA pair",
				Main:        &config.TeamMember{Model: "m-one", Provider: "p-one", Role: "main"},
				Companion:   &config.TeamMember{Model: "m-one", Provider: "p-one", Role: "reviewer"},
				Review:      "agent",
				Delegation:  "agent",
				Defaults:    config.TeamDefaults{Autonomy: "confirm", TurnBudget: 20},
			},
			"crew": {
				Members: map[string]config.TeamMember{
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

func bridgeCatalogMaps() (map[string]config.ConfigKeySpec, map[string]config.ConfigKeySpec) {
	byExample := make(map[string]config.ConfigKeySpec)
	byPattern := make(map[string]config.ConfigKeySpec)
	for _, sp := range config.SettableKeySpecs() {
		if _, exists := byPattern[sp.Pattern]; !exists {
			byPattern[sp.Pattern] = sp
		}
		if _, exists := byExample[sp.ExampleKey]; !exists {
			byExample[sp.ExampleKey] = sp
		}
	}
	return byExample, byPattern
}

func bridgeSampleValue(key string) string {
	byExample, byPattern := bridgeCatalogMaps()
	if sp, ok := byExample[key]; ok {
		return sp.ExampleValue
	}
	if sp, ok := byPattern[key]; ok {
		return sp.ExampleValue
	}
	if strings.HasPrefix(key, "tools.enabled.") || key == "tools.smartsearch.enabled" {
		return "true"
	}
	return ""
}

func assertBridgePreviewOK(t *testing.T, cfg *config.Config, key, value string) {
	t.Helper()
	if _, err := previewConfigSet(cfg, key, value); err != nil {
		t.Errorf("previewConfigSet(%q, %q) failed: %v", key, value, err)
	}
}

func assertCompletionNoDuplicates(t *testing.T, comps []core.ArgCompletion) {
	t.Helper()
	seen := make(map[string]bool, len(comps))
	for _, c := range comps {
		if seen[c.Value] {
			t.Errorf("duplicate completion key %q", c.Value)
		}
		seen[c.Value] = true
	}
}

func extractPrefixedCompletionKeys(comps []core.ArgCompletion, prefix string) []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range comps {
		if !strings.HasPrefix(c.Value, prefix) {
			continue
		}
		key := strings.TrimPrefix(c.Value, prefix)
		if strings.ContainsAny(key, ":*") || key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func assertConcreteCompletionKeys(t *testing.T, cfg *config.Config, keys []string) {
	t.Helper()
	if len(keys) == 0 {
		t.Fatal("expected non-empty concrete completion keys")
	}
	for _, k := range keys {
		t.Run(k, func(t *testing.T) { runConcreteCompletionKey(t, cfg, k) })
	}
}

func runConcreteCompletionKey(t *testing.T, cfg *config.Config, key string) {
	t.Helper()
	val := bridgeSampleValue(key)
	if val == "" {
		t.Errorf("no sample value for advertised key %q (missing from catalog?)", key)
		return
	}
	assertBridgePreviewOK(t, cfg, key, val)
}

func concreteCompletionKeysFromSources(t *testing.T) ([]string, []string) {
	t.Helper()
	seen := map[string]bool{}
	var concrete, patterns []string
	add := func(v string) {
		if v == "" {
			return
		}
		if strings.Contains(v, "*") {
			patterns = append(patterns, v)
			return
		}
		if !seen[v] {
			seen[v] = true
			concrete = append(concrete, v)
		}
	}
	for _, c := range configKeyCompletions("") {
		add(c.Value)
	}
	for _, c := range toolEnabledKeyCompletions("") {
		add(c.Value)
	}
	cmd := &ConfigCommand{}
	ctx := core.Context{}
	for _, prefix := range []string{"set:", "set "} {
		for _, k := range extractPrefixedCompletionKeys(cmd.CompleteArgs(ctx, prefix), "set:") {
			add(k)
		}
	}
	sort.Strings(concrete)
	sort.Strings(patterns)
	return concrete, patterns
}

func assertCompletionPatternsInCatalog(t *testing.T, patterns []string, byPattern map[string]config.ConfigKeySpec) {
	t.Helper()
	seen := map[string]bool{}
	for _, p := range patterns {
		if seen[p] {
			continue
		}
		seen[p] = true
		if _, ok := byPattern[p]; !ok {
			t.Errorf("advertised pattern %q missing from config.SettableKeySpecs()", p)
		}
	}
}

var patternStarCandidates = []string{
	"qa-pair", "duo", "coder", "dev", "m-one", "p-one", "crew", "a",
	"my.role", "companion", "planner", "example", "plan", "explore", "qwen2.5-coder",
	"agent", "ask_user_question",
}

func solvePatternKey(cfg *config.Config, parts []string, idx int, cur []string, sample string, budget *int) string {
	if *budget <= 0 {
		return ""
	}
	if idx == len(parts) {
		*budget--
		key := strings.Join(cur, ".")
		if _, err := previewConfigSet(cfg, key, sample); err == nil {
			return key
		}
		return ""
	}
	if parts[idx] != "*" {
		return solvePatternKey(cfg, parts, idx+1, append(cur, parts[idx]), sample, budget)
	}
	for _, cand := range patternStarCandidates {
		if found := solvePatternKey(cfg, parts, idx+1, append(cur, cand), sample, budget); found != "" {
			return found
		}
	}
	return ""
}

func assertPatternInstantiable(t *testing.T, cfg *config.Config, sp config.ConfigKeySpec) {
	t.Helper()
	budget := 600
	found := solvePatternKey(cfg, strings.Split(sp.Pattern, "."), 0, nil, sp.ExampleValue, &budget)
	if found == "" {
		t.Errorf("pattern %q (value %q) has no working concrete instantiation", sp.Pattern, sp.ExampleValue)
	}
}

func TestEveryAdvertisedCompletionKeyIsSettable(t *testing.T) {
	cfg := bridgeFixtureConfig(t)
	t.Run("completion keys have no duplicates", func(t *testing.T) {
		assertCompletionNoDuplicates(t, configKeyCompletions(""))
	})
	t.Run("catalog examples pass previewConfigSet", func(t *testing.T) {
		specs := config.SettableKeySpecs()
		if len(specs) == 0 {
			t.Fatal("SettableKeySpecs returned no specs")
		}
		for _, sp := range specs {
			t.Run(sp.ExampleKey, func(t *testing.T) {
				assertBridgePreviewOK(t, cfg, sp.ExampleKey, sp.ExampleValue)
			})
		}
	})
	t.Run("concrete completion keys pass previewConfigSet", func(t *testing.T) {
		concrete, _ := concreteCompletionKeysFromSources(t)
		assertConcreteCompletionKeys(t, cfg, concrete)
	})
	t.Run("pattern completions covered and instantiable", func(t *testing.T) {
		_, byPattern := bridgeCatalogMaps()
		_, patterns := concreteCompletionKeysFromSources(t)
		assertCompletionPatternsInCatalog(t, patterns, byPattern)
		specs := config.SettableKeySpecs()
		for _, sp := range specs {
			if !strings.Contains(sp.Pattern, "*") {
				continue
			}
			t.Run("star/"+sp.Pattern, func(t *testing.T) { assertPatternInstantiable(t, cfg, sp) })
		}
	})
	t.Run("get subcommand completes settable keys", func(t *testing.T) {
		cmd := &ConfigCommand{}
		keys := extractPrefixedCompletionKeys(cmd.CompleteArgs(core.Context{}, "get:"), "get:")
		assertConcreteCompletionKeys(t, cfg, keys)
	})
}

type bridgeSetCase struct {
	name           string
	key            string
	value          string
	wantErr        string
	getKey         string
	wantGet        string
	wantOK         bool
	absentPerModel string
}

func runBridgeSetCase(t *testing.T, tc bridgeSetCase) {
	t.Helper()
	cfg := bridgeFixtureConfig(t)
	err := setConfigField(cfg, strings.Split(tc.key, "."), tc.value)
	if tc.wantErr != "" {
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("setConfigField(%q, %q) err = %v, want containing %q", tc.key, tc.value, err, tc.wantErr)
		}
		return
	}
	if err != nil {
		t.Fatalf("setConfigField(%q, %q) unexpected err: %v", tc.key, tc.value, err)
	}
	if tc.getKey != "" {
		v, ok := config.GetConfigField(cfg, tc.getKey)
		if ok != tc.wantOK || config.FormatConfigValue(v) != tc.wantGet {
			t.Errorf("GetConfigField(%q) = (%s, %v), want (%s, %v)", tc.getKey, config.FormatConfigValue(v), ok, tc.wantGet, tc.wantOK)
		}
	}
	if tc.absentPerModel != "" {
		if _, exists := cfg.ContextCompression.PerModel[tc.absentPerModel]; exists {
			t.Errorf("PerModel[%q] unexpectedly created; PerModel=%v", tc.absentPerModel, cfg.ContextCompression.PerModel)
		}
	}
}

func TestSetConfigFieldBridgeTypedFirstAndReflective(t *testing.T) {
	cases := []bridgeSetCase{
		{name: "canonical inverted raw true", key: "tools.enabled.clarify_disabled", value: "true", getKey: "tools.enabled.clarify_disabled", wantGet: "true", wantOK: true},
		{name: "alias ask_user_question false inverts", key: "tools.enabled.ask_user_question", value: "false", getKey: "tools.enabled.clarify_disabled", wantGet: "true", wantOK: true},
		{name: "alias ask_user_question true inverts", key: "tools.enabled.ask_user_question", value: "true", getKey: "tools.enabled.clarify_disabled", wantGet: "false", wantOK: true},
		{name: "agent toggle", key: "tools.enabled.agent", value: "true", getKey: "tools.enabled.agent", wantGet: "true", wantOK: true},
		{name: "unknown tool alias", key: "tools.enabled.bogus_xyz", value: "true", wantErr: "unknown configurable tool"},
		{name: "unknown tools.enabled deep path", key: "tools.enabled.bogus_xyz.sub", value: "true", wantErr: "unknown config key: tools.enabled.bogus_xyz.sub"},
		{name: "orchestrator role model leaf", key: "orchestrator.roles.coder.model", value: "m-two", getKey: "orchestrator.roles.coder.provider", wantGet: "p-one", wantOK: true},
		{name: "dotted role prompt raw spaces", key: "orchestrator.roles.my.role.prompt", value: "a  b: c", getKey: "orchestrator.roles.my.role.prompt", wantGet: "a  b: c", wantOK: true},
		{name: "dotted per_model strategy", key: "context_compression.per_model.qwen2.5-coder.strategy", value: "hybrid", getKey: "context_compression.per_model.qwen2.5-coder.strategy", wantGet: "hybrid", wantOK: true},
		{name: "dotted per_model does not split model id", key: "context_compression.per_model.qwen2.5-coder.strategy", value: "hybrid", absentPerModel: "qwen2"},
		{name: "per_model typed strategy validation", key: "context_compression.per_model.qwen2.5-coder.strategy", value: "bogus", wantErr: "strategy"},
		{name: "unknown key message", key: "nonexistent.key", value: "1", wantErr: "unknown config key: nonexistent.key"},
		{name: "tool binding role validation preserved", key: "tools.agent.roles.bogusrole.model", value: "m-one", wantErr: "role"},
		{name: "max_tool_repeat alias", key: "execution.max_tool_repeat", value: "8", getKey: "execution.max_tool_repeat_total", wantGet: "8", wantOK: true},
		{name: "model slice by dotted id field", key: "models.qwen2.5-coder.max_tokens", value: "16384", getKey: "models.qwen2.5-coder.max_tokens", wantGet: "16384", wantOK: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { runBridgeSetCase(t, tc) })
	}
}

func writeBridgeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

const bridgeHomeYAML = `active_provider: p-one
active_model: m-one
teams:
  active: home-team
  definitions:
    home-team:
      description: Home team
      main:
        model: m-one
        role: main
      companion:
        model: m-one
        role: reviewer
      review: agent
providers:
  - id: p-one
    name: p-one
    endpoint: http://127.0.0.1:9/v1
    provider: custom
    api: openai-completions
    timeout: "60s"
models:
  - id: m-one
    name: m-one
    provider: p-one
    model: m-one
  - id: m-two
    name: m-two
    provider: p-one
    model: m-two
  - id: qwen2.5-coder
    name: qwen2.5-coder
    provider: p-one
    model: qwen2.5-coder
    max_tokens: 4096
orchestrator:
  roles:
    coder:
      model: m-one
      provider: p-one
      thinking_level: high
      prompt: "Keep  prompt: spaces"
    my.role:
      model: m-one
      prompt: dotted role
`

const bridgeProjectYAML = `providers:
  - id: p-two
    name: p-two
    endpoint: http://127.0.0.1:8/v1
    provider: custom
    api: openai-completions
    timeout: "45s"
models:
  - id: m-proj
    name: m-proj
    provider: p-two
    model: m-proj
teams:
  definitions:
    proj-team:
      description: Project team
      review: agent
      members:
        lead:
          model: m-one
          role: main
        dev:
          model: m-one
          role: worker
          thinking_level: low
        rev:
          model: m-one
          role: reviewer
      defaults:
        autonomy: confirm
        turn_budget: 25
`

func setupBridgeCascade(t *testing.T) (string, string, *config.CascadeLoader, *config.Config) {
	t.Helper()
	home := t.TempDir()
	proj := t.TempDir()
	t.Setenv("GOA_HOME", home)
	t.Setenv("HOME", home)
	writeBridgeTestFile(t, filepath.Join(home, ".goa", "config.yaml"), bridgeHomeYAML)
	writeBridgeTestFile(t, filepath.Join(proj, ".goa", "config.yaml"), bridgeProjectYAML)
	cl := config.NewCascadeLoader(proj, "", nil)
	cfg, rep, err := cl.LoadWithReport()
	if err != nil || rep.FallbackErr != nil || rep.UsedDefaults || len(rep.Dropped) > 0 {
		t.Fatalf("clean cascade load required: err=%v rep=%+v", err, rep)
	}
	return home, proj, cl, cfg
}

func bridgePersistAndReload(t *testing.T, proj, key, value string) *config.Config {
	t.Helper()
	cl := config.NewCascadeLoader(proj, "", nil)
	base, rep, err := cl.LoadWithReport()
	if err != nil || rep.UsedDefaults || rep.FallbackErr != nil || len(rep.Dropped) > 0 {
		t.Fatalf("baseline reload failed before set %s: err=%v rep=%+v", key, err, rep)
	}
	cand, err := PreviewConfigField(base, key, value)
	if err != nil {
		t.Fatalf("PreviewConfigField(%s, %q): %v", key, value, err)
	}
	ctx := core.Context{Config: cand, ConfigSaver: cl}
	if err := persistConfigValue(ctx, key, strings.Split(key, "."), value); err != nil {
		t.Fatalf("persistConfigValue(%s): %v", key, err)
	}
	fresh := config.NewCascadeLoader(proj, "", nil)
	reloaded, rep2, err := fresh.LoadWithReport()
	if err != nil || rep2.FallbackErr != nil || rep2.UsedDefaults || len(rep2.Dropped) > 0 {
		t.Fatalf("clean reload after set %s failed: err=%v rep=%+v", key, err, rep2)
	}
	return reloaded
}

func findModelConfigByID(models []config.ModelConfig, id string) *config.ModelConfig {
	for i := range models {
		if models[i].ID == id {
			return &models[i]
		}
	}
	return nil
}

func findProviderConfigByID(provs []config.ProviderConfig, id string) *config.ProviderConfig {
	for i := range provs {
		if provs[i].ID == id {
			return &provs[i]
		}
	}
	return nil
}

func bridgePersistTeamLeafCase(t *testing.T) {
	home, proj, _, _ := setupBridgeCascade(t)
	got := bridgePersistAndReload(t, proj, "teams.definitions.proj-team.description", "Updated  description")
	tm := got.Teams.Definitions["proj-team"]
	if tm.Description != "Updated  description" || tm.Members["dev"].ThinkingLevel != "low" || tm.Defaults.TurnBudget != 25 {
		t.Fatalf("project team edit/siblings lost on reload: %+v", tm)
	}
	homeData, _ := os.ReadFile(filepath.Join(home, ".goa", "config.yaml"))
	if strings.Contains(string(homeData), "proj-team") {
		t.Errorf("project-defined team must not be written into home config:\n%s", homeData)
	}
}

func bridgePersistRoleLeafCase(t *testing.T) {
	_, proj, _, _ := setupBridgeCascade(t)
	got := bridgePersistAndReload(t, proj, "orchestrator.roles.coder.model", "m-two")
	r := got.Orchestrator.Roles["coder"]
	if r.Model != "m-two" || r.Provider != "p-one" || r.ThinkingLevel != "high" || r.Prompt != "Keep  prompt: spaces" {
		t.Fatalf("coder role siblings lost or edit missing: %+v", r)
	}
}

func bridgePersistDottedRoleCase(t *testing.T) {
	_, proj, _, _ := setupBridgeCascade(t)
	got := bridgePersistAndReload(t, proj, "orchestrator.roles.my.role.prompt", "New  prompt: v2")
	if got.Orchestrator.Roles["my.role"].Prompt != "New  prompt: v2" {
		t.Fatalf("dotted role key not preserved in YAML: roles=%+v", got.Orchestrator.Roles)
	}
}

func bridgePersistDottedModelCase(t *testing.T) {
	_, proj, _, _ := setupBridgeCascade(t)
	got := bridgePersistAndReload(t, proj, "models.qwen2.5-coder.max_tokens", "8192")
	m := findModelConfigByID(got.Models, "qwen2.5-coder")
	if m == nil || m.MaxTokens != 8192 || m.ProviderID != "p-one" || m.Model != "qwen2.5-coder" {
		t.Fatalf("model sequence element corrupted: %+v", m)
	}
	if findModelConfigByID(got.Models, "m-one") == nil {
		t.Fatal("m-one model lost after sequence edit")
	}
}

func bridgePersistProjectModelCase(t *testing.T) {
	home, proj, _, _ := setupBridgeCascade(t)
	got := bridgePersistAndReload(t, proj, "models.m-proj.context_window", "64000")
	m := findModelConfigByID(got.Models, "m-proj")
	if m == nil || m.ContextWindow != 64000 || m.ProviderID != "p-two" {
		t.Fatalf("project model edit corrupted: %+v", m)
	}
	homeData, _ := os.ReadFile(filepath.Join(home, ".goa", "config.yaml"))
	if strings.Contains(string(homeData), "m-proj") {
		t.Errorf("project-defined model id must not be added to home sequence:\n%s", homeData)
	}
}

func bridgePersistHomeProviderCase(t *testing.T) {
	_, proj, _, _ := setupBridgeCascade(t)
	got := bridgePersistAndReload(t, proj, "providers.p-one.max_retry_delay", "30s")
	p1 := findProviderConfigByID(got.Providers, "p-one")
	p2 := findProviderConfigByID(got.Providers, "p-two")
	if p1 == nil || p1.MaxRetryDelay != "30s" || p1.Timeout != "60s" {
		t.Fatalf("provider p-one edit/siblings wrong: %+v", p1)
	}
	if p2 == nil || p2.Timeout != "45s" {
		t.Fatalf("provider p-two from project disturbed: %+v", p2)
	}
}

func bridgePersistTeamActiveLifecycleCase(t *testing.T) {
	_, proj, _, _ := setupBridgeCascade(t)
	got := bridgePersistAndReload(t, proj, "teams.active", "proj-team")
	if got.Teams.Active != "proj-team" {
		t.Fatalf("teams.active after set = %q, want proj-team", got.Teams.Active)
	}
	localPath := filepath.Join(proj, ".goa", "config.local.yaml")
	if _, err := os.Stat(localPath); err != nil {
		t.Fatalf("local layer file missing at %s: %v", localPath, err)
	}
	cleared := bridgePersistAndReload(t, proj, "teams.active", "")
	if cleared.Teams.Active != "home-team" {
		t.Fatalf("teams.active after clearing local override = %q, want lower home-team", cleared.Teams.Active)
	}
}

func TestBridgePersistValueLayerRoundTrips(t *testing.T) {
	cases := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"project team leaf keeps siblings and edits project layer", bridgePersistTeamLeafCase},
		{"orchestrator role leaf preserves siblings", bridgePersistRoleLeafCase},
		{"dotted role map key round trips as one segment", bridgePersistDottedRoleCase},
		{"dotted model id in sequence in home layer", bridgePersistDottedModelCase},
		{"model id in project sequence edits project layer", bridgePersistProjectModelCase},
		{"provider id in home sequence edits home not project sequence", bridgePersistHomeProviderCase},
		{"teams.active local write and clear reveals home", bridgePersistTeamActiveLifecycleCase},
	}
	for _, tc := range cases {
		t.Run(tc.name, tc.fn)
	}
}

type bridgeMockCall struct {
	method string
	path   []string
	value  any
}

type bridgeMockSaver struct {
	calls []bridgeMockCall
}

func (s *bridgeMockSaver) record(method string, path []string, value any) error {
	s.calls = append(s.calls, bridgeMockCall{method: method, path: append([]string(nil), path...), value: value})
	return nil
}

func (s *bridgeMockSaver) Save(*config.Config) error {
	s.calls = append(s.calls, bridgeMockCall{method: "Save"})
	return nil
}
func (s *bridgeMockSaver) SaveProjectConfig(*config.Config) error { return s.Save(nil) }
func (s *bridgeMockSaver) SaveHomeProvidersAndModels(*config.Config) error {
	return s.Save(nil)
}
func (s *bridgeMockSaver) SaveProjectProvidersAndModels(*config.Config) error {
	return s.Save(nil)
}
func (s *bridgeMockSaver) SaveProjectActiveModel(*config.Config) error { return s.Save(nil) }
func (s *bridgeMockSaver) SaveHomeField(p []string, v any) error {
	return s.record("SaveHomeField", p, v)
}
func (s *bridgeMockSaver) SaveProjectField(p []string, v any) error {
	return s.record("SaveProjectField", p, v)
}
func (s *bridgeMockSaver) SaveHomeFieldValue(p []string, v any) error {
	return s.record("SaveHomeFieldValue", p, v)
}
func (s *bridgeMockSaver) SaveLocalFieldValue(p []string, v any) error {
	return s.record("SaveLocalFieldValue", p, v)
}
func (s *bridgeMockSaver) DeleteHomeField(p []string) error {
	return s.record("DeleteHomeField", p, nil)
}
func (s *bridgeMockSaver) DeleteProjectField(p []string) error {
	return s.record("DeleteProjectField", p, nil)
}
func (s *bridgeMockSaver) Reload() (*config.Config, error) { return &config.Config{}, nil }

func (s *bridgeMockSaver) SaveProjectFieldValue(p []string, v any) error {
	return s.record("SaveProjectFieldValue", p, v)
}

type bridgeMockCase struct {
	name      string
	key       string
	value     string
	wantCalls []bridgeMockCall
}

func runBridgeMockCase(t *testing.T, tc bridgeMockCase) {
	t.Helper()
	cfg := bridgeFixtureConfig(t)
	if _, err := setConfigFieldResolvedForTest(cfg, tc.key, tc.value); err != nil {
		t.Fatalf("setConfigField(%s): %v", tc.key, err)
	}
	saver := &bridgeMockSaver{}
	ctx := core.Context{Config: cfg, ConfigSaver: saver}
	if err := persistConfigValue(ctx, tc.key, strings.Split(tc.key, "."), tc.value); err != nil {
		t.Fatalf("persistConfigValue(%s): %v", tc.key, err)
	}
	if len(saver.calls) != len(tc.wantCalls) {
		t.Fatalf("call count = %d, want %d: %+v", len(saver.calls), len(tc.wantCalls), saver.calls)
	}
	for i, want := range tc.wantCalls {
		got := saver.calls[i]
		if got.method != want.method || !reflect.DeepEqual(got.path, want.path) {
			t.Errorf("call[%d] = %s(%v), want %s(%v)", i, got.method, got.path, want.method, want.path)
		}
		if want.value != nil && !reflect.DeepEqual(got.value, want.value) {
			t.Errorf("call[%d] value = %#v (%T), want %#v (%T)", i, got.value, got.value, want.value, want.value)
		}
	}
}

func setConfigFieldResolvedForTest(cfg *config.Config, key, value string) ([]string, error) {
	cand, err := PreviewConfigField(cfg, key, value)
	if err != nil {
		return nil, err
	}
	*cfg = *cand
	return strings.Split(key, "."), nil
}

func TestBridgePersistMockSaverCalls(t *testing.T) {
	roleWant := bridgeRoleExpectation(t)
	cases := []bridgeMockCase{
		{
			name: "ask_user_question false writes inverted project flag once",
			key:  "tools.enabled.ask_user_question", value: "false",
			wantCalls: []bridgeMockCall{{method: "SaveProjectField", path: []string{"tools", "enabled", "clarify_disabled"}, value: true}},
		},
		{
			name: "agent toggle project layer once",
			key:  "tools.enabled.agent", value: "true",
			wantCalls: []bridgeMockCall{{method: "SaveProjectField", path: []string{"tools", "enabled", "agent"}, value: true}},
		},
		{
			name: "teams.active local layer value",
			key:  "teams.active", value: "qa-pair",
			wantCalls: []bridgeMockCall{{method: "SaveLocalFieldValue", path: []string{"teams", "active"}, value: "qa-pair"}},
		},
		{
			name: "whole role entry uses structured writer",
			key:  "orchestrator.roles.coder.model", value: "m-two",
			wantCalls: []bridgeMockCall{{method: "SaveHomeFieldValue", path: []string{"orchestrator", "roles", "coder"}, value: roleWant}},
		},
		{
			name: "per_model dotted clear removes exact leaf from home",
			key:  "context_compression.per_model.qwen2.5-coder.strategy", value: "",
			wantCalls: []bridgeMockCall{{method: "DeleteHomeField", path: []string{"context_compression", "per_model", "qwen2.5-coder", "strategy"}}},
		},
		{
			name: "idle summarize numeric zero stays int scalar",
			key:  "context_compression.idle_summarize.delay_seconds", value: "0",
			wantCalls: []bridgeMockCall{{method: "SaveHomeField", path: []string{"context_compression", "idle_summarize", "delay_seconds"}, value: 0}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { runBridgeMockCase(t, tc) })
	}
}

func bridgeRoleExpectation(t *testing.T) config.OrchestratorRole {
	t.Helper()
	cfg := bridgeFixtureConfig(t)
	cand, err := PreviewConfigField(cfg, "orchestrator.roles.coder.model", "m-two")
	if err != nil {
		t.Fatalf("preview role: %v", err)
	}
	r := cand.Orchestrator.Roles["coder"]
	if r.Model != "m-two" {
		t.Fatal(fmt.Errorf("unexpected preview role model %q", r.Model))
	}
	return r
}
