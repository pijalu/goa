// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/provider"
	"github.com/pijalu/goa/tools"
	"github.com/pijalu/goa/tui"
	"gopkg.in/yaml.v3"
)

func liveConfigTestBase() *config.Config {
	return &config.Config{
		ActiveProvider: "prov-a",
		ActiveModel:    "m-a1",
		Providers: []config.ProviderConfig{
			{ID: "prov-a", Endpoint: "https://example.com/a"},
			{ID: "prov-b", Endpoint: "https://example.com/b"},
		},
		Models: []config.ModelConfig{
			{ID: "m-a1", ProviderID: "prov-a", Model: "wire-a1"},
			{ID: "m-a2", ProviderID: "prov-a", Model: "wire-a2"},
			{ID: "m-b1", ProviderID: "prov-b", Model: "wire-b1"},
		},
		ThinkingLevels: config.ThinkingLevelConfig{MainAgent: "low"},
		Teams: config.TeamsConfig{
			Definitions: map[string]config.TeamDefinition{
				"qa-pair": {
					Main: &config.TeamMember{Model: "m-b1"},
				},
			},
		},
		Orchestrator: config.OrchestratorConfig{
			Roles: map[string]config.OrchestratorRole{
				"planner": {Model: "m-a1"},
			},
		},
	}
}

type liveConfigTestRig struct {
	t           *testing.T
	s           *subsystems
	cl          *config.CascadeLoader
	pm          *provider.ProviderManager
	am          *core.AgentManager
	reg         *tools.ToolRegistry
	pool        *multiagent.AgentPool
	homeDir     string
	projDir     string
	reconfCalls atomic.Int32
}

func newLiveConfigTestRig(t *testing.T) *liveConfigTestRig {
	t.Helper()
	root := t.TempDir()
	homeDir := filepath.Join(root, "home")
	projDir := filepath.Join(root, "proj")
	if err := os.MkdirAll(filepath.Join(projDir, ".goa"), 0o755); err != nil {
		t.Fatalf("mkdir project .goa: %v", err)
	}
	cl := config.NewCascadeLoader(projDir, "", nil)
	cl.SetHomeDir(homeDir)

	base := liveConfigTestBase()
	pm := provider.NewProviderManager(base.DeepCopy())
	mdl, err := pm.ResolveActiveModel()
	if err != nil {
		t.Fatalf("ResolveActiveModel: %v", err)
	}
	reg := tools.NewToolRegistry()
	am := core.NewAgentManager(base.DeepCopy(), nil, nil, core.NewSessionState(base.DefaultModeState()), event.MakeBus(64, 64, 64, 64), projDir)
	if _, err := am.StartSession(mdl, pm.BuildStreamOptions(), "sys", nil, base.DeepCopy()); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if err := am.SetSessionThinkingLevel(base.ThinkingLevels.MainAgent); err != nil {
		t.Fatalf("SetSessionThinkingLevel: %v", err)
	}
	pool := multiagent.NewAgentPool(mdl, pm.BuildStreamOptions(), nil)
	snap := base.DeepCopy()
	s := &subsystems{
		cfg:          base.DeepCopy(),
		loader:       cl,
		providerMgr:  pm,
		agentMgr:     am,
		toolRegistry: reg,
		agentPool:    pool,
		events:       event.MakeBus(64, 64, 64, 64),
		projectDir:   projDir,
		headless:     true,
	}
	s.cfgStore.Store(snap)
	s.teamManager = newTeamManager(snap, pm, am, pool, nil, nil, nil)
	s.orchAdapter = NewOrchestratorAdapter(pool, snap, projDir)
	r := &liveConfigTestRig{
		t: t, s: s, cl: cl, pm: pm, am: am, reg: reg, pool: pool,
		homeDir: homeDir, projDir: projDir,
	}
	s.reconfigurePoolRoles = func(*config.Config) { r.reconfCalls.Add(1) }
	s.wireLiveConfigProviders()
	return r
}

func (r *liveConfigTestRig) commandContext() core.Context {
	r.t.Helper()
	ctx := coreContextForCommand(r.s, nil)
	ctx.NonInteractive = true
	return ctx
}

func writeLiveTestYAML(t *testing.T, path string, doc map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	data, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal yaml: %v", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func liveBaseCascadeDoc(t *testing.T) map[string]any {
	t.Helper()
	return liveBaseCascadeDocWith(t, nil)
}

func liveBaseCascadeDocWith(t *testing.T, mutate func(*config.Config)) map[string]any {
	t.Helper()
	base := liveConfigTestBase()
	if mutate != nil {
		mutate(base)
	}
	var m map[string]any
	data, err := yaml.Marshal(base)
	if err != nil {
		t.Fatalf("marshal base: %v", err)
	}
	if err := yaml.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal base: %v", err)
	}
	return m
}

func assertLiveToolEnabled(t *testing.T, r *liveConfigTestRig, name string, want bool) {
	t.Helper()
	_, inReg := r.reg.Get(name)
	if inReg != want {
		t.Errorf("registry tool %q present = %v, want %v", name, inReg, want)
	}
	if got := agentPushedToolSet(r.am)[name]; got != want {
		t.Errorf("pushed agent tool %q present = %v, want %v", name, got, want)
	}
}

// ── 1. Role provider precedence ──

func TestResolveRoleProviderUsesModelProviderBeforeActiveProvider(t *testing.T) {
	cfg := liveConfigTestBase()
	cfg.ActiveProvider = "prov-a"
	cases := []struct {
		name string
		role config.OrchestratorRole
		cfg  *config.Config
		want string
	}{
		{"explicit role provider wins", config.OrchestratorRole{Provider: "prov-explicit", Model: "m-b1"}, cfg, "prov-explicit"},
		{"model id provider beats active", config.OrchestratorRole{Model: "m-b1"}, cfg, "prov-b"},
		{"model wire name provider beats active", config.OrchestratorRole{Model: "wire-b1"}, cfg, "prov-b"},
		{"main role falls back to active provider", config.OrchestratorRole{Model: config.ModelMain}, cfg, "prov-a"},
		{"unlisted model falls back to active provider", config.OrchestratorRole{Model: "unlisted-model"}, cfg, "prov-a"},
		{"empty role model falls back to active provider", config.OrchestratorRole{}, cfg, "prov-a"},
		{"nil cfg uses explicit provider", config.OrchestratorRole{Provider: "prov-explicit", Model: "m-b1"}, nil, "prov-explicit"},
		{"nil cfg without explicit provider is empty", config.OrchestratorRole{Model: "m-b1"}, nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveRoleProvider(tc.role, tc.cfg); got != tc.want {
				t.Errorf("resolveRoleProvider(%+v) = %q, want %q", tc.role, got, tc.want)
			}
		})
	}
}

// ── 2. cfgStore authority + CAS init + command context callbacks ──

func TestLiveConfigStoreAuthoritativeAndCASInit(t *testing.T) {
	t.Run("cfgStore snapshot wins over provider manager and boot cfg", func(t *testing.T) {
		boot := &config.Config{ActiveModel: "boot-model"}
		pmCfg := &config.Config{ActiveModel: "pm-model"}
		stored := &config.Config{ActiveModel: "stored-model"}
		s := &subsystems{cfg: boot, providerMgr: provider.NewProviderManager(pmCfg)}
		s.cfgStore.Store(stored)
		if got := s.liveConfig(); got != stored {
			t.Fatalf("liveConfig() = %p (%+v), want stored snapshot %p", got, got, stored)
		}
	})

	t.Run("nil cfgStore falls back to boot cfg without caching when provider manager nil", func(t *testing.T) {
		boot := &config.Config{ActiveModel: "boot-model"}
		s := &subsystems{cfg: boot}
		if got := s.liveConfig(); got != boot || s.cfgStore.Load() != nil {
			t.Fatalf("liveConfig = %p cfgStore = %p, want boot %p and nil cfgStore", got, s.cfgStore.Load(), boot)
		}
	})

	t.Run("nil cfgStore with provider manager reads provider manager without caching", func(t *testing.T) {
		boot := &config.Config{ActiveModel: "boot-model"}
		next := &config.Config{ActiveModel: "next-model"}
		pm := provider.NewProviderManager(boot)
		s := &subsystems{cfg: boot, providerMgr: pm}
		if got := s.liveConfig(); got != boot {
			t.Fatalf("initial liveConfig = %p, want boot %p", got, boot)
		}
		pm.SetConfig(next)
		if got := s.liveConfig(); got != next || s.cfgStore.Load() != nil {
			t.Fatalf("after direct pm.SetConfig liveConfig = %p (cfgStore %p), want next %p and nil cfgStore", got, s.cfgStore.Load(), next)
		}
	})
}

func TestCoreContextForCommandWiresLiveSnapshotAndCallbacks(t *testing.T) {
	r := newLiveConfigTestRig(t)
	s := r.s
	ctx := coreContextForCommand(s, nil)

	nilChecks := map[string]bool{
		"SetConfigKeyFunc":       ctx.SetConfigKeyFunc == nil,
		"ApplyConfigSetFunc":     ctx.ApplyConfigSetFunc == nil,
		"GetConfigKeyFunc":       ctx.GetConfigKeyFunc == nil,
		"ListConfigKeysFunc":     ctx.ListConfigKeysFunc == nil,
		"ReloadConfigFunc":       ctx.ReloadConfigFunc == nil,
		"ApplyHostConfigFunc":    ctx.ApplyHostConfigFunc == nil,
		"RunOnCommandLoopFunc":   ctx.RunOnCommandLoopFunc == nil,
		"LiveConfigSnapshotFunc": ctx.LiveConfigSnapshotFunc == nil,
		"PublishLiveConfigFunc":  ctx.PublishLiveConfigFunc == nil,
	}
	nilNames := make([]string, 0)
	for name, isNil := range nilChecks {
		if isNil {
			nilNames = append(nilNames, name)
		}
	}
	if len(nilNames) > 0 {
		t.Fatalf("coreContextForCommand nil callbacks: %v", nilNames)
	}
	if ctx.Config != s.liveConfig() {
		t.Errorf("ctx.Config (%p) != subs.liveConfig() (%p)", ctx.Config, s.liveConfig())
	}

	updated := liveConfigTestBase()
	updated.ActiveModel = "m-a2"
	ctx.PublishLiveConfigFunc(updated)
	if s.liveConfig() != updated || ctx.LiveConfigSnapshotFunc() != updated {
		t.Errorf("PublishLiveConfigFunc did not update live snapshot store")
	}
	gotModel, err := ctx.GetConfigKeyFunc("active_model")
	if err != nil || !strings.Contains(gotModel, "m-a2") {
		t.Errorf("GetConfigKeyFunc(active_model) = %q, %v; want m-a2", gotModel, err)
	}
	if _, err := ctx.GetConfigKeyFunc("no.such.config.key"); err == nil {
		t.Errorf("GetConfigKeyFunc unknown key returned nil error")
	}
	keysText := ctx.ListConfigKeysFunc()
	for _, want := range []string{"tools.enabled.agent", "orchestrator.roles"} {
		if !strings.Contains(keysText, want) {
			t.Errorf("ListConfigKeysFunc output missing %q", want)
		}
	}
}

// ── 3. applyLiveConfigSnapshot fan-out ──

func TestApplyLiveConfigSnapshotSyncsPoolsToolsThinkingAndOrchestrator(t *testing.T) {
	r := newLiveConfigTestRig(t)
	s := r.s
	bootBefore := s.cfg.DeepCopy()
	beforeLive := s.liveConfig()

	next := liveConfigTestBase()
	next.Tools.Enabled.Agent = true
	next.ThinkingLevels.MainAgent = "high"
	next.MultiAgent.MaxCompanionCycles = 9
	next.Orchestrator.Roles["planner"] = config.OrchestratorRole{Model: "m-b1", ThinkingLevel: "medium"}

	if err := s.applyLiveConfigSnapshot(next); err != nil {
		t.Fatalf("applyLiveConfigSnapshot: %v", err)
	}
	assertLiveSnapshotPublished(t, r, next, beforeLive, bootBefore)
	assertLiveSectionsAndAdapters(t, r, s.liveConfig(), "high", "m-b1")

	next2 := s.liveConfig().DeepCopy()
	next2.Tools.Enabled.Agent = false
	if err := s.applyLiveConfigSnapshot(next2); err != nil {
		t.Fatalf("second applyLiveConfigSnapshot: %v", err)
	}
	assertLiveToolEnabled(t, r, "agent", false)
}

func assertLiveSnapshotPublished(t *testing.T, r *liveConfigTestRig, next, beforeLive, bootBefore *config.Config) {
	t.Helper()
	live := r.s.liveConfig()
	if live == next || live == beforeLive {
		t.Errorf("liveConfig must publish its own new snapshot pointer (got %p next %p before %p)", live, next, beforeLive)
	}
	if !live.Tools.Enabled.Agent || live.MultiAgent.MaxCompanionCycles != 9 {
		t.Errorf("live snapshot fields not updated: agent=%v cycles=%d", live.Tools.Enabled.Agent, live.MultiAgent.MaxCompanionCycles)
	}
	if r.s.cfg.Tools.Enabled.Agent != bootBefore.Tools.Enabled.Agent || r.s.cfg.MultiAgent.MaxCompanionCycles != bootBefore.MultiAgent.MaxCompanionCycles {
		t.Errorf("boot s.cfg was mutated in place")
	}
}

func assertLiveSectionsAndAdapters(t *testing.T, r *liveConfigTestRig, live *config.Config, wantThinking, wantPlannerModel string) {
	t.Helper()
	if r.pool.GoaConfig() != live {
		t.Errorf("pool.GoaConfig() (%p) != s.liveConfig() (%p)", r.pool.GoaConfig(), live)
	}
	assertLiveToolEnabled(t, r, "agent", live.Tools.Enabled.Agent)
	if got := r.am.GetThinkingLevel(); got != wantThinking {
		t.Errorf("main agent thinking level = %q, want %s", got, wantThinking)
	}
	if r.s.orchAdapter.liveCfg() != live {
		t.Errorf("orchestrator adapter liveCfg() != s.liveConfig()")
	}
	role := r.s.orchAdapter.liveCfg().Orchestrator.Roles["planner"]
	if role.Model != wantPlannerModel {
		t.Errorf("orchestrator live planner model = %q, want %s", role.Model, wantPlannerModel)
	}
	if r.reconfCalls.Load() == 0 {
		t.Errorf("reconfigurePoolRoles hook was not invoked for multi_agent/orchestrator change")
	}
}

func TestApplyLiveConfigSnapshotRollsBackOnSyncFailure(t *testing.T) {
	r := newLiveConfigTestRig(t)
	s := r.s
	oldLive := s.liveConfig()
	beforeThinking := r.am.GetThinkingLevel()

	// goalManager is nil in this rig: enabling tools.enabled.goal passes preview
	// but fails live tool registration, forcing an atomic live rollback.
	bad := liveConfigTestBase()
	bad.Tools.Enabled.Agent = true
	bad.Tools.Enabled.Goal = true
	bad.ThinkingLevels.MainAgent = "xhigh"

	err := s.applyLiveConfigSnapshot(bad)
	assertLiveSnapshotRolledBack(t, r, oldLive, beforeThinking, err)
}

func assertLiveSnapshotRolledBack(t *testing.T, r *liveConfigTestRig, oldLive *config.Config, beforeThinking string, applyErr error) {
	t.Helper()
	if applyErr == nil {
		t.Fatal("applyLiveConfigSnapshot returned nil error despite failed goal tool build")
	}
	if got := r.s.liveConfig(); got != oldLive {
		t.Errorf("liveConfig() after rollback = %p, want exact prior snapshot %p", got, oldLive)
	}
	if r.pool.GoaConfig() != oldLive {
		t.Errorf("pool.GoaConfig() after rollback = %p, want %p", r.pool.GoaConfig(), oldLive)
	}
	if oldLive.Tools.Enabled.Agent || oldLive.Tools.Enabled.Goal || oldLive.ThinkingLevels.MainAgent != "low" {
		t.Errorf("prior snapshot struct mutated during failed apply: %+v", oldLive.Tools.Enabled)
	}
	if r.am.GetThinkingLevel() != beforeThinking {
		t.Errorf("thinking level not rolled back: got %q want %q", r.am.GetThinkingLevel(), beforeThinking)
	}
	assertLiveToolEnabled(t, r, "agent", false)
}

// ── 4. SetConfigKeyFunc strict set + /model + external reload ──

func TestSetConfigKeyFuncStrictSetAndTeamsLocalLayer(t *testing.T) {
	r := newLiveConfigTestRig(t)
	ctx := r.commandContext()
	before := r.s.liveConfig()

	if ctx.SetConfigKeyFunc == nil {
		t.Fatal("SetConfigKeyFunc is nil")
	}
	if err := ctx.SetConfigKeyFunc("teams.active", "qa-pair"); err != nil {
		t.Fatalf("SetConfigKeyFunc(teams.active): %v", err)
	}
	assertStrictTeamActiveLocalLayer(t, r, before)

	if ctx.ApplyConfigSetFunc == nil {
		t.Fatal("ApplyConfigSetFunc is nil")
	}
	if err := ctx.ApplyConfigSetFunc("tools.enabled.agent", "true"); err != nil {
		t.Fatalf("ApplyConfigSetFunc(tools.enabled.agent): %v", err)
	}
	assertLiveToolEnabled(t, r, "agent", true)

	if err := ctx.SetConfigKeyFunc("active_model", "m-a2"); err != nil {
		t.Fatalf("SetConfigKeyFunc(active_model m-a2): %v", err)
	}
	assertLiveAndPoolActiveModel(t, r, "m-a2")
}

func assertStrictTeamActiveLocalLayer(t *testing.T, r *liveConfigTestRig, before *config.Config) {
	t.Helper()
	if r.s.teamManager.Active() != "qa-pair" || r.s.liveConfig().Teams.Active != "qa-pair" {
		t.Errorf("team active = %q live cfg = %q, want qa-pair", r.s.teamManager.Active(), r.s.liveConfig().Teams.Active)
	}
	localData, err := os.ReadFile(filepath.Join(r.projDir, ".goa", "config.local.yaml"))
	if err != nil || !strings.Contains(string(localData), "qa-pair") {
		t.Errorf("teams.active not persisted to project config.local.yaml: %q err=%v", localData, err)
	}
	if r.pool.GoaConfig() != r.s.liveConfig() {
		t.Errorf("pool.GoaConfig() != liveConfig() after strict set")
	}
	if before.Teams.Active != "" {
		t.Errorf("pre-set snapshot struct was mutated in place (Teams.Active=%q)", before.Teams.Active)
	}
}

func assertLiveAndPoolActiveModel(t *testing.T, r *liveConfigTestRig, want string) {
	t.Helper()
	if r.s.liveConfig().ActiveModel != want {
		t.Errorf("liveConfig().ActiveModel = %q, want %s", r.s.liveConfig().ActiveModel, want)
	}
	if r.pm.Config().ActiveModel != want {
		t.Errorf("providerMgr.Config().ActiveModel = %q, want %s", r.pm.Config().ActiveModel, want)
	}
	if r.pool.GoaConfig() != r.s.liveConfig() {
		t.Errorf("pool.GoaConfig() != liveConfig()")
	}
}

func TestModelCommandUpdatesLiveSnapshotAndSurvivesExternalReload(t *testing.T) {
	r := newLiveConfigTestRig(t)
	ctx := r.commandContext()

	if err := (&commands.ModelCommand{}).Run(ctx, []string{"m-a2"}); err != nil {
		t.Fatalf("/model m-a2: %v", err)
	}
	assertLiveAndPoolActiveModel(t, r, "m-a2")

	beforeReload := r.s.liveConfig()
	diskCfg := liveConfigTestBase()
	diskCfg.ActiveProvider = "prov-b"
	diskCfg.ActiveModel = "m-b1"
	diskCfg.Tools.Enabled.Agent = true
	diskCfg.ThinkingLevels.MainAgent = "medium"
	r.s.applyReloadedConfig(diskCfg)

	assertLiveAndPoolActiveModel(t, r, "m-a2")
	if r.s.liveConfig().ActiveProvider != "prov-a" {
		t.Errorf("external reload yanked session provider: got %s, want prov-a", r.s.liveConfig().ActiveProvider)
	}
	assertLiveToolEnabled(t, r, "agent", true)
	if got := r.am.GetThinkingLevel(); got != "medium" {
		t.Errorf("session thinking level = %q, want medium", got)
	}
	if beforeReload.Tools.Enabled.Agent || beforeReload.ThinkingLevels.MainAgent != "low" {
		t.Errorf("pre-reload snapshot mutated in place by applyReloadedConfig: %+v", beforeReload.Tools.Enabled)
	}
}

func TestExternalReloadTeamsActivationAndDefinitionDrift(t *testing.T) {
	r := newLiveConfigTestRig(t)
	s := r.s

	disk := liveConfigTestBase()
	disk.Teams.Active = "qa-pair"
	s.applyReloadedConfig(disk)
	if s.teamManager.Active() != "qa-pair" || s.teamManager.ConfiguredActive() != "qa-pair" {
		t.Fatalf("external reload teams.active = %q/%q, want active session team qa-pair", s.teamManager.Active(), s.teamManager.ConfiguredActive())
	}
	if r.pm.Config().ActiveModel != "m-b1" {
		t.Fatalf("team main model not applied on activation: pm ActiveModel = %q, want m-b1", r.pm.Config().ActiveModel)
	}
	if s.teamManager.Drifted() {
		t.Fatalf("freshly activated team unexpectedly marked drifted")
	}

	edited := liveConfigTestBase()
	edited.Teams.Active = "qa-pair"
	def := edited.Teams.Definitions["qa-pair"]
	def.Main = &config.TeamMember{Model: "m-a2"}
	edited.Teams.Definitions["qa-pair"] = def
	s.applyReloadedConfig(edited)

	resolved, ok := s.teamManager.Resolve("qa-pair")
	if !ok || resolved.Main == nil || resolved.Main.Model != "m-a2" {
		t.Errorf("team definitions not updated on external reload: %+v ok=%v", resolved, ok)
	}
	if !s.teamManager.Drifted() {
		t.Errorf("active team definition change did not MarkDrift on TeamManager")
	}
	if got := r.pm.Config().ActiveModel; got != "m-b1" {
		t.Errorf("definition-only edit yanked main model to %q (want m-b1 unchanged until reactivation)", got)
	}
}

// ── 5. ReloadConfigFunc / /config:reload shared pipeline ──

func TestReloadConfigFromDiskSharedPipelineAndLastGoodOnFallback(t *testing.T) {
	r := newLiveConfigTestRig(t)
	homePath := filepath.Join(r.homeDir, ".goa", "config.yaml")
	projPath := filepath.Join(r.projDir, ".goa", "config.yaml")
	writeLiveTestYAML(t, homePath, liveBaseCascadeDoc(t))

	ctx := r.commandContext()
	if ctx.ReloadConfigFunc == nil {
		t.Fatal("ReloadConfigFunc is nil")
	}
	if err := ctx.ReloadConfigFunc(); err != nil {
		t.Fatalf("initial ReloadConfigFunc: %v", err)
	}
	prevSnap := r.s.liveConfig()

	updated := liveBaseCascadeDocWith(t, func(c *config.Config) {
		c.Tools.Enabled.Agent = true
		c.ThinkingLevels.MainAgent = "high"
		c.Teams.Active = "qa-pair"
	})
	writeLiveTestYAML(t, homePath, updated)

	buf := strings.Builder{}
	ctx.OutputBuffer = &buf
	if err := commands.ApplyConfigReloadStrict(ctx); err != nil {
		t.Fatalf("ApplyConfigReloadStrict via ReloadConfigFunc: %v", err)
	}
	assertReloadAppliedSharedPipeline(t, r, prevSnap)
	lastGood := r.s.liveConfig()

	assertBrokenReloadKeepsLastGood(t, ctx, r.s, projPath, "tools:\n  enabled: [unclosed\n", lastGood)
	assertBrokenReloadKeepsLastGood(t, ctx, r.s, homePath, "providers: {{{not yaml\n", lastGood)
}

func assertReloadAppliedSharedPipeline(t *testing.T, r *liveConfigTestRig, prevSnap *config.Config) {
	t.Helper()
	live := r.s.liveConfig()
	if live == prevSnap {
		t.Errorf("reload did not publish a new snapshot pointer")
	}
	if !live.Tools.Enabled.Agent || live.ThinkingLevels.MainAgent != "high" {
		t.Errorf("reloaded live config values = agent:%v thinking:%q, want true/high", live.Tools.Enabled.Agent, live.ThinkingLevels.MainAgent)
	}
	assertLiveToolEnabled(t, r, "agent", true)
	if r.s.teamManager.Active() != "qa-pair" {
		t.Errorf("reload teams.active not applied to session team: %q", r.s.teamManager.Active())
	}
	if r.pool.GoaConfig() != live {
		t.Errorf("pool.GoaConfig() != liveConfig() after reload")
	}
	if prevSnap.Tools.Enabled.Agent || prevSnap.Teams.Active != "" {
		t.Errorf("pre-reload snapshot struct mutated in place by reload")
	}
}

func assertBrokenReloadKeepsLastGood(t *testing.T, ctx core.Context, s *subsystems, path, content string, lastGood *config.Config) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write broken config %s: %v", path, err)
	}
	if err := ctx.ReloadConfigFunc(); err == nil {
		t.Errorf("reload with broken config at %s returned nil error", path)
	}
	if s.liveConfig() != lastGood {
		t.Errorf("reload with broken config at %s replaced last-good snapshot", path)
	}
}

// ── 6. Command-loop marshaling, error & panic propagation ──

type loopProbeOutcome struct {
	onLoop   bool
	nested   error
	err      error
	panicked bool
	panicVal any
}

func runLoopProbeWorker(engine *tui.TUI, s *subsystems, ctx core.Context, sentinel error, resCh chan<- loopProbeOutcome) {
	res := loopProbeOutcome{}
	defer func() {
		if rec := recover(); rec != nil {
			res.panicked = true
			res.panicVal = rec
		}
		resCh <- res
	}()
	res.err = ctx.RunOnCommandLoop(func() error {
		res.onLoop = engine.OnCommandLoop()
		res.nested = s.runOnCommandLoop(func() error { return nil })
		return sentinel
	})
}

func assertLoopProbeResult(t *testing.T, res loopProbeOutcome, sentinel error) {
	t.Helper()
	if res.panicked {
		t.Fatalf("RunOnCommandLoop panicked: %v", res.panicVal)
	}
	if !res.onLoop {
		t.Errorf("closure executed off the command loop")
	}
	if res.nested != nil {
		t.Errorf("nested runOnCommandLoop failed: %v", res.nested)
	}
	if !errors.Is(res.err, sentinel) {
		t.Errorf("RunOnCommandLoop error = %v, want sentinel", res.err)
	}
}

func runPanicProbeWorker(s *subsystems, panicDone chan<- error) {
	defer func() {
		if rec := recover(); rec != nil {
			panicDone <- fmt.Errorf("unrecovered panic escaped runOnCommandLoop: %v", rec)
		}
	}()
	panicDone <- s.runOnCommandLoop(func() error { panic("boom-config") })
}

func TestRunOnCommandLoopMarshalsOffLoopErrorsAndPanics(t *testing.T) {
	term := &testTerminal{w: 100, h: 30}
	engine := tui.NewTUI(term)
	if err := engine.Start(); err != nil {
		t.Fatalf("engine Start: %v", err)
	}
	defer engine.Stop()
	engine.RunLoops()

	s := &subsystems{cfg: &config.Config{}, tuiEngine: engine}
	ctx := coreContextForCommand(s, nil)
	if ctx.RunOnCommandLoopFunc == nil {
		t.Fatal("ctx.RunOnCommandLoopFunc is nil")
	}

	sentinel := errors.New("sentinel loop fn failure")
	resCh := make(chan loopProbeOutcome, 1)
	go runLoopProbeWorker(engine, s, ctx, sentinel, resCh)
	select {
	case res := <-resCh:
		assertLoopProbeResult(t, res, sentinel)
	case <-time.After(2 * time.Second):
		t.Fatal("RunOnCommandLoop timed out (deadlock)")
	}

	panicDone := make(chan error, 1)
	go runPanicProbeWorker(s, panicDone)
	select {
	case err := <-panicDone:
		if err == nil || !strings.Contains(err.Error(), "boom-config") {
			t.Errorf("panic runOnCommandLoop returned error = %v, want non-nil mentioning boom-config", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("panicking runOnCommandLoop hung instead of returning error")
	}

	assertLoopRunnerOverridesAndRecovery(t, s, engine)
}

func assertLoopRunnerOverridesAndRecovery(t *testing.T, s *subsystems, engine *tui.TUI) {
	t.Helper()
	if err := s.runOnCommandLoop(func() error {
		if !engine.OnCommandLoop() {
			return errors.New("not on loop after panic")
		}
		return nil
	}); err != nil {
		t.Errorf("post-panic loop execution failed: %v", err)
	}

	var customCalled atomic.Bool
	s.setCommandLoopRunner(func(fn func() error) error {
		customCalled.Store(true)
		return fn()
	})
	if err := s.runOnCommandLoop(func() error { return nil }); err != nil {
		t.Errorf("runOnCommandLoop with custom runner: %v", err)
	}
	if !customCalled.Load() {
		t.Errorf("setCommandLoopRunner override was ignored")
	}
}
