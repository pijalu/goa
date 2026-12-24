// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestBuildPersistPlanLayersAndValues(t *testing.T) {
	c := fieldEngineFixture(t)
	cases := []struct {
		key        string
		value      string
		wantLayer  string
		wantPath   []string
		wantScalar bool
	}{
		{"teams.active", "qa-pair", PersistLayerLocal, []string{"teams", "active"}, true},
		{"tools.enabled.agent", "true", PersistLayerProject, []string{"tools", "enabled", "agent"}, true},
		{"tools.enabled.ask_user_question", "false", PersistLayerProject, []string{"tools", "enabled", "clarify_disabled"}, true},
		{"tools.enabled.clarify_disabled", "true", PersistLayerProject, []string{"tools", "enabled", "clarify_disabled"}, true},
		{"tools.image_generation.output_dir", "out/img", PersistLayerProject, []string{"tools", "image_generation", "output_dir"}, true},
		{"tools.image_generation.enabled", "true", PersistLayerProject, []string{"tools", "image_generation", "enabled"}, true},
		{"execution.auto_heal_tool_calls", "true", PersistLayerProject, []string{"execution", "auto_heal_tool_calls"}, true},
		{"thinking_level", "high", PersistLayerHome, []string{"thinking_levels", "main_agent"}, true},
		{"thinking_levels.main_agent", "high", PersistLayerHome, []string{"thinking_levels", "main_agent"}, true},
		{"tools.agent.model", "m-two", PersistLayerHome, []string{"tools", "agent", "model"}, true},
		{"orchestrator.pool.max_agents_per_model.qwen2.5-coder", "4", PersistLayerHome, []string{"orchestrator", "pool", "max_agents_per_model", "qwen2.5-coder"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			checkPersistPlanCase(t, c, tc.key, tc.value, tc.wantLayer, tc.wantPath, tc.wantScalar)
		})
	}
	assertPersistSpecialShapes(t, c)
}

func checkPersistPlanCase(t *testing.T, base *Config, key, val, wantLayer string, wantPath []string, wantScalar bool) {
	t.Helper()
	cand := base.DeepCopy()
	if err := SetConfigField(cand, key, val); err != nil {
		t.Fatalf("set: %v", err)
	}
	p, err := BuildPersistPlan(cand, key, false)
	if err != nil {
		t.Fatalf("BuildPersistPlan: %v", err)
	}
	if p.Layer != wantLayer {
		t.Errorf("layer = %q, want %q", p.Layer, wantLayer)
	}
	if !reflect.DeepEqual(p.Path, wantPath) {
		t.Errorf("path = %v, want %v", p.Path, wantPath)
	}
	if p.Scalar != wantScalar {
		t.Errorf("Scalar = %v, want %v", p.Scalar, wantScalar)
	}
}

func assertPersistSpecialShapes(t *testing.T, base *Config) {
	t.Helper()
	assertToggleAndTeamEntryPlans(t, base)
	assertRoleAndPointerClearPlans(t, base)
}

func assertToggleAndTeamEntryPlans(t *testing.T, base *Config) {
	t.Helper()
	cand := base.DeepCopy()
	if err := SetConfigField(cand, "tools.enabled.ask_user_question", "false"); err != nil {
		t.Fatal(err)
	}
	p, err := BuildPersistPlan(cand, "tools.enabled.ask_user_question", false)
	if err != nil || p.Value != true {
		t.Errorf("ask_user_question=false persisted = %+v err=%v, want raw stored bool true", p, err)
	}
	if err := SetConfigField(cand, "teams.definitions.qa-pair.description", "Updated  description"); err != nil {
		t.Fatal(err)
	}
	p, err = BuildPersistPlan(cand, "teams.definitions.qa-pair.description", false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p.Path, []string{"teams", "definitions", "qa-pair"}) || p.Scalar {
		t.Errorf("whole team entry path = %v scalar=%v", p.Path, p.Scalar)
	}
	if _, ok := p.Value.(TeamDefinition); !ok {
		t.Errorf("whole team entry value type = %T, want TeamDefinition", p.Value)
	}
}

func assertRoleAndPointerClearPlans(t *testing.T, base *Config) {
	t.Helper()
	cand := base.DeepCopy()
	p, err := BuildPersistPlan(cand, "orchestrator.roles.coder.model", false)
	if err != nil || !reflect.DeepEqual(p.Path, []string{"orchestrator", "roles", "coder"}) {
		t.Errorf("whole role entry path = %v err=%v", p.Path, err)
	}
	if err := SetConfigField(cand, "orchestrator.defaults.idle_summarize_seconds", "null"); err != nil {
		t.Fatal(err)
	}
	p, err = BuildPersistPlan(cand, "orchestrator.defaults.idle_summarize_seconds", false)
	if err != nil || !p.Remove {
		t.Errorf("nil pointer clear should plan Remove=true, got %+v err=%v", p, err)
	}
}

func seedCascadeLayerFiles(t *testing.T, home, proj string) {
	t.Helper()
	homeYAML := `
active_provider: p-one
active_model: m-one
teams:
  active: proj-team
providers:
  - id: p-one
    name: p-one
    endpoint: http://127.0.0.1:9/v1
    provider: custom
    api: openai-completions
    timeout: "60s"
  - id: p-two
    name: p-two
    endpoint: http://127.0.0.1:8/v1
    provider: custom
    api: openai-completions
    timeout: "45s"
models:
  - id: m-one
    provider_id: p-one
    model: m-one
  - id: m-two
    provider_id: p-two
    model: m-two
orchestrator:
  roles:
    coder:
      model: m-one
      provider: p-one
      thinking_level: high
      allowed_tools: [bash, read]
      prompt: "Keep  prompt: spaces"
`
	projYAML := `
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
	if err := os.MkdirAll(filepath.Join(home, ".goa"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".goa", "config.yaml"), []byte(homeYAML), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(proj, ".goa"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, ".goa", "config.yaml"), []byte(projYAML), 0644); err != nil {
		t.Fatal(err)
	}
}

func loadCleanCascade(t *testing.T, cl *CascadeLoader) *Config {
	t.Helper()
	cfg, rep, err := cl.LoadWithReport()
	if err != nil || rep.FallbackErr != nil || rep.UsedDefaults || len(rep.Dropped) > 0 {
		t.Fatalf("cascade load not clean: err=%v rep=%+v", err, rep)
	}
	return cfg
}

func applyKeyPlan(t *testing.T, cl *CascadeLoader, cfg *Config, key, val string) PersistPlan {
	t.Helper()
	if err := SetConfigField(cfg, key, val); err != nil {
		t.Fatalf("SetConfigField(%s): %v", key, err)
	}
	plan, err := cl.PlanPersist(cfg, key, false)
	if err != nil {
		t.Fatalf("PlanPersist(%s): %v", key, err)
	}
	if err := ApplyPersistPlan(cl, plan); err != nil {
		t.Fatalf("ApplyPersistPlan(%s): %v", key, err)
	}
	return plan
}

func TestCascadePersistRoundTripsMultiLayerWholeEntries(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	t.Setenv("GOA_HOME", home)
	t.Setenv("HOME", home)
	cl := NewCascadeLoader(proj, "", nil)
	seedCascadeLayerFiles(t, home, proj)
	cfg := loadCleanCascade(t, cl)

	plan := applyKeyPlan(t, cl, cfg, "teams.definitions.proj-team.members.dev.thinking_level", "xhigh")
	if plan.Layer != PersistLayerProject {
		t.Errorf("project-defined team plan layer = %q, want project", plan.Layer)
	}
	reloaded := loadCleanCascade(t, cl)
	dev := reloaded.Teams.Definitions["proj-team"].Members["dev"]
	tm := reloaded.Teams.Definitions["proj-team"]
	if dev.ThinkingLevel != "xhigh" || dev.Model != "m-one" || dev.Role != "worker" || tm.Defaults.TurnBudget != 25 || tm.Defaults.Autonomy != "confirm" {
		t.Errorf("reloaded team lost sibling fields or edit: %+v dev=%+v", tm, dev)
	}
	assertHomeRolesAndLocalActiveRoundTrip(t, cl, reloaded, proj)
}

func assertFinalRoundTripState(t *testing.T, finalCfg *Config) {
	t.Helper()
	coder := finalCfg.Orchestrator.Roles["coder"]
	if coder.Model != "m-two" || coder.Provider != "p-one" || coder.ThinkingLevel != "high" || coder.Prompt != "Keep  prompt: spaces" || len(coder.AllowedTools) != 2 {
		t.Errorf("reloaded coder role = %+v (lost sibling fields or edit)", coder)
	}
	if _, ok := finalCfg.Orchestrator.Roles["my.dotted"]; !ok {
		t.Errorf("dotted role key 'my.dotted' not round-tripped: roles=%v", finalCfg.Orchestrator.Roles)
	}
	if finalCfg.Teams.Active != "proj-team" {
		t.Errorf("reloaded teams.active = %q, want proj-team", finalCfg.Teams.Active)
	}
}

func assertHomeRolesAndLocalActiveRoundTrip(t *testing.T, cl *CascadeLoader, reloaded *Config, proj string) {
	t.Helper()
	cand := reloaded.DeepCopy()
	if err := SetConfigField(cand, "orchestrator.roles.coder.model", "m-two"); err != nil {
		t.Fatal(err)
	}
	plan, err := cl.PlanPersist(cand, "orchestrator.roles.coder.model", false)
	if err != nil || plan.Layer != PersistLayerHome {
		t.Fatalf("home role plan layer = %q (err=%v), want home", plan.Layer, err)
	}
	if err := ApplyPersistPlan(cl, plan); err != nil {
		t.Fatal(err)
	}
	if err := SetConfigField(cand, "orchestrator.roles.my.dotted.model", "m-one"); err != nil {
		t.Fatal(err)
	}
	plan, err = cl.PlanPersist(cand, "orchestrator.roles.my.dotted.model", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyPersistPlan(cl, plan); err != nil {
		t.Fatal(err)
	}
	fresh := loadCleanCascade(t, cl)
	plan = applyKeyPlan(t, cl, fresh, "teams.active", "proj-team")
	if plan.Layer != PersistLayerLocal {
		t.Fatalf("teams.active plan layer = %q, want local", plan.Layer)
	}
	localFile := filepath.Join(proj, ".goa", "config.local.yaml")
	if _, err := os.Stat(localFile); err != nil {
		t.Fatalf("local file not created at %s: %v", localFile, err)
	}
	assertFinalRoundTripState(t, loadCleanCascade(t, cl))
}

func TestCascadePersistLowerActiveSequenceAndExplicitConfig(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	t.Setenv("GOA_HOME", home)
	cl := NewCascadeLoader(proj, "", nil)
	cl.SetHomeDir(home)
	seedCascadeLayerFiles(t, home, proj)
	assertLowerTeamActiveLifecycle(t, cl)
	assertProviderSequenceEdit(t, cl)
}

func assertLowerTeamActiveLifecycle(t *testing.T, cl *CascadeLoader) {
	t.Helper()
	if got := cl.LowerLayerTeamActive(); got != "proj-team" {
		t.Errorf("LowerLayerTeamActive = %q, want proj-team", got)
	}
	cfg := loadCleanCascade(t, cl)
	pSet := mustPlanSet(t, cl, cfg, "teams.active", "proj-team")
	if pSet.Layer != PersistLayerLocal {
		t.Fatalf("local active layer = %q", pSet.Layer)
	}
	if got := loadCleanCascade(t, cl).Teams.Active; got != "proj-team" {
		t.Fatalf("after local set active = %q", got)
	}
	pDel, err := cl.PlanPersist(cfg, "teams.active", true)
	if err != nil || !pDel.Remove || pDel.Layer != PersistLayerLocal {
		t.Fatalf("teams.active remove plan = %+v err=%v", pDel, err)
	}
	if err := ApplyPersistPlan(cl, pDel); err != nil {
		t.Fatal(err)
	}
	// Local override gone → lower home value reveals through.
	if got := loadCleanCascade(t, cl).Teams.Active; got != "proj-team" {
		t.Fatalf("after local remove active = %q, want lower proj-team", got)
	}
	if got := cl.LowerLayerTeamActive(); got != "proj-team" {
		t.Errorf("LowerLayerTeamActive after local ops = %q", got)
	}
}

func mustPlanSet(t *testing.T, cl *CascadeLoader, cfg *Config, key, val string) PersistPlan {
	t.Helper()
	if err := SetConfigField(cfg, key, val); err != nil {
		t.Fatal(err)
	}
	p, err := cl.PlanPersist(cfg, key, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyPersistPlan(cl, p); err != nil {
		t.Fatal(err)
	}
	return p
}

func assertProviderSequenceEdit(t *testing.T, cl *CascadeLoader) {
	t.Helper()
	cfg := loadCleanCascade(t, cl)
	applyKeyPlan(t, cl, cfg, "providers.p-one.max_retry_delay", "30s")
	reloaded := loadCleanCascade(t, cl)
	byID := map[string]ProviderConfig{}
	for _, p := range reloaded.Providers {
		byID[p.ID] = p
	}
	p1 := byID["p-one"]
	p2 := byID["p-two"]
	if p1.MaxRetryDelay != "30s" || p1.Timeout != "60s" {
		t.Errorf("provider p-one corrupted after sequence field edit: %+v", p1)
	}
	if p2.ID != "p-two" || p2.Timeout != "45s" {
		t.Errorf("provider p-two disturbed: %+v", p2)
	}
}

func TestExplicitConfigPersistRoundTrip(t *testing.T) {
	dir := t.TempDir()
	explicit := filepath.Join(dir, "custom.yaml")
	cl := NewCascadeLoader(dir, explicit, nil)
	seed := "active_provider: \"\"\nthinking_levels:\n  main_agent: low\n"
	if err := os.WriteFile(explicit, []byte(seed), 0644); err != nil {
		t.Fatal(err)
	}
	cfg := loadCleanCascade(t, cl)
	plan := applyKeyPlan(t, cl, cfg, "thinking_levels.main_agent", "high")
	if cl.PersistFilePath(plan.Layer) != explicit {
		t.Errorf("PersistFilePath should report explicit file %s, got %s", explicit, cl.PersistFilePath(plan.Layer))
	}
	reloaded := loadCleanCascade(t, cl)
	if reloaded.ThinkingLevels.MainAgent != "high" {
		t.Errorf("explicit config reload main_agent = %q, want high", reloaded.ThinkingLevels.MainAgent)
	}
}

func writePersistLayerFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPlanPersistGeneralLeafFollowsHighestDefiningLayer(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	cl := NewCascadeLoader(proj, "", nil)
	cl.SetHomeDir(home)
	writePersistLayerFixture(t, filepath.Join(home, ".goa", "config.yaml"),
		"tools:\n  agent:\n    model: m-one\nactive_model: m-one\n")
	writePersistLayerFixture(t, filepath.Join(proj, ".goa", "config.yaml"),
		"tools:\n  agent:\n    model: m-one\n")

	cfg := loadCleanCascade(t, cl)
	plan := mustPlanSet(t, cl, cfg, "tools.agent.model", "m-two")
	if plan.Layer != PersistLayerProject {
		t.Errorf("project-shadowed tools.agent.model plan layer = %q, want project (plan=%+v)", plan.Layer, plan)
	}
	reloaded := loadCleanCascade(t, cl)
	if reloaded.Tools.Agent.Model != "m-two" {
		t.Errorf("reloaded tools.agent.model = %q, want m-two (project value must not shadow set)", reloaded.Tools.Agent.Model)
	}
	homeOnly := NewCascadeLoader(t.TempDir(), "", nil)
	homeOnly.SetHomeDir(home)
	homeCfg := loadCleanCascade(t, homeOnly)
	if homeCfg.Tools.Agent.Model != "m-one" {
		t.Errorf("home layer tools.agent.model modified unexpectedly: %q", homeCfg.Tools.Agent.Model)
	}
}

func TestPlanPersistNewGeneralLeafUsesDefaultLayerAndTeamsActiveStaysLocal(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	cl := NewCascadeLoader(proj, "", nil)
	cl.SetHomeDir(home)
	writePersistLayerFixture(t, filepath.Join(home, ".goa", "config.yaml"),
		"teams:\n  active: qa-pair\n  definitions:\n    qa-pair:\n      main:\n        model: m-one\n        role: main\n    dev-team:\n      main:\n        model: m-one\n        role: main\n")
	cfg := loadCleanCascade(t, cl)

	newPlan := mustPlanSet(t, cl, cfg, "multi_agent.coder_model", "m-two")
	if newPlan.Layer != PersistLayerHome {
		t.Errorf("new general key plan layer = %q, want home default", newPlan.Layer)
	}
	if got := loadCleanCascade(t, cl).MultiAgent.CoderModel; got != "m-two" {
		t.Errorf("reloaded multi_agent.coder_model = %q, want m-two", got)
	}

	pSet := mustPlanSet(t, cl, loadCleanCascade(t, cl), "teams.active", "dev-team")
	if pSet.Layer != PersistLayerLocal {
		t.Errorf("teams.active plan must target local even when home defines it, got %q", pSet.Layer)
	}
	localPath := filepath.Join(proj, ".goa", "config.local.yaml")
	if _, err := os.Stat(localPath); err != nil {
		t.Fatalf("local config.local.yaml not created for teams.active under project: %v", err)
	}
	if got := loadCleanCascade(t, cl).Teams.Active; got != "dev-team" {
		t.Errorf("reloaded teams.active = %q, want dev-team", got)
	}
	pDel, err := cl.PlanPersist(loadCleanCascade(t, cl), "teams.active", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyPersistPlan(cl, pDel); err != nil {
		t.Fatal(err)
	}
	if got := loadCleanCascade(t, cl).Teams.Active; got != "qa-pair" {
		t.Errorf("after clearing local teams.active, lower home teams.active = %q, want qa-pair", got)
	}
}

func TestBuildPersistPlansOrdersStaleWarnDeleteBeforeWindow(t *testing.T) {
	old := fieldEngineFixture(t)
	old.Execution.ActivityTimeout = "2m"
	old.Execution.ActivityWarnAfter = "1m20s"
	cand := old.DeepCopy()
	cand.Execution.ActivityTimeout = "30s"
	if err := ValidateSetCandidate(cand, "execution.activity_timeout"); err != nil {
		t.Fatalf("candidate should clear stale warn and pass: %v", err)
	}
	plans, err := BuildPersistPlans(old, cand, "execution.activity_timeout", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) < 2 || !plans[0].Remove || plans[0].Path[1] != "activity_warn_after" {
		t.Fatalf("expected stale warn delete first, got %+v", plans)
	}
	if plans[1].Remove || !reflect.DeepEqual(plans[1].Path, []string{"execution", "activity_timeout"}) {
		t.Fatalf("expected window write second, got %+v", plans[1])
	}
}
