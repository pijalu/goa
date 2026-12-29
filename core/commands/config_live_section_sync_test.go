// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	internal "github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	agenticprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/multiagent"
	providermgr "github.com/pijalu/goa/provider"
	"github.com/pijalu/goa/tools"
)

type recordedConfigWrite struct {
	method string
	path   []string
	value  any
}

// countingLiveConfigSaver implements all of config.ConfigSaver explicitly and
// records every persistence call so tests can prove single-layer / no-double
// persistence with zero reliance on disk layout.
type countingLiveConfigSaver struct {
	mu     sync.Mutex
	writes []recordedConfigWrite
}

func (s *countingLiveConfigSaver) add(method string, path []string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes = append(s.writes, recordedConfigWrite{method: method, path: append([]string(nil), path...), value: value})
}

func (s *countingLiveConfigSaver) Save(cfg *config.Config) error {
	s.add("Save", nil, cfg)
	return nil
}

func (s *countingLiveConfigSaver) SaveProjectConfig(cfg *config.Config) error {
	s.add("SaveProjectConfig", nil, cfg)
	return nil
}

func (s *countingLiveConfigSaver) SaveHomeProvidersAndModels(cfg *config.Config) error {
	s.add("SaveHomeProvidersAndModels", nil, cfg)
	return nil
}

func (s *countingLiveConfigSaver) SaveProjectProvidersAndModels(cfg *config.Config) error {
	s.add("SaveProjectProvidersAndModels", nil, cfg)
	return nil
}

func (s *countingLiveConfigSaver) SaveProjectActiveModel(cfg *config.Config) error {
	s.add("SaveProjectActiveModel", nil, cfg)
	return nil
}

func (s *countingLiveConfigSaver) SaveHomeField(path []string, value any) error {
	s.add("SaveHomeField", path, value)
	return nil
}

func (s *countingLiveConfigSaver) SaveProjectField(path []string, value any) error {
	s.add("SaveProjectField", path, value)
	return nil
}

func (s *countingLiveConfigSaver) SaveProjectFieldValue(path []string, value any) error {
	s.add("SaveProjectFieldValue", path, value)
	return nil
}

func (s *countingLiveConfigSaver) SaveHomeFieldValue(path []string, value any) error {
	s.add("SaveHomeFieldValue", path, value)
	return nil
}

func (s *countingLiveConfigSaver) SaveLocalFieldValue(path []string, value any) error {
	s.add("SaveLocalFieldValue", path, value)
	return nil
}

func (s *countingLiveConfigSaver) DeleteProjectField(path []string) error {
	s.add("DeleteProjectField", path, nil)
	return nil
}

func (s *countingLiveConfigSaver) DeleteHomeField(path []string) error {
	s.add("DeleteHomeField", path, nil)
	return nil
}

func (s *countingLiveConfigSaver) Reload() (*config.Config, error) {
	s.add("Reload", nil, nil)
	return nil, errors.New("unexpected Reload call")
}

func (s *countingLiveConfigSaver) snapshot() []recordedConfigWrite {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recordedConfigWrite(nil), s.writes...)
}

func (s *countingLiveConfigSaver) countMethod(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, w := range s.writes {
		if w.method == method {
			n++
		}
	}
	return n
}

func assertSingleWriteSince(t *testing.T, saver *countingLiveConfigSaver, prevCount int, wantMethod string, wantPath []string, wantVal any) {
	t.Helper()
	w := saver.snapshot()[prevCount:]
	if len(w) != 1 {
		t.Fatalf("expected exactly 1 config write, got %d: %+v", len(w), w)
	}
	if w[0].method != wantMethod || !reflect.DeepEqual(w[0].path, wantPath) || !reflect.DeepEqual(w[0].value, wantVal) {
		t.Errorf("config write = %+v, want %s(%v, %v)", w[0], wantMethod, wantPath, wantVal)
	}
}

func assertSyncToolState(t *testing.T, reg *tools.ToolRegistry, am *core.AgentManager, name string, wantPresent bool) {
	t.Helper()
	_, inReg := reg.Get(name)
	if inReg != wantPresent {
		t.Errorf("registry membership of %q = %v, want %v", name, inReg, wantPresent)
	}
	if !containsName(syncAgentToolNames(am), name) && wantPresent {
		t.Errorf("running agent toolset missing %q after enable", name)
	}
	if containsName(syncAgentToolNames(am), name) && !wantPresent {
		t.Errorf("running agent toolset still has %q after disable", name)
	}
}

func syncAgentToolNames(am *core.AgentManager) []string {
	if am == nil || am.CurrentAgent() == nil {
		return nil
	}
	var out []string
	for _, t := range am.CurrentAgent().Tools() {
		out = append(out, t.Schema().Name)
	}
	return out
}

func mustApplyConfigSet(t *testing.T, ctx core.Context, key, value string) {
	t.Helper()
	if err := applyConfigSet(ctx, key, value); err != nil {
		t.Fatalf("applyConfigSet(%s, %s) returned error: %v", key, value, err)
	}
}

func newSyncLiveAgentManager(t *testing.T, cfg *config.Config, initialTools []agentic.Tool) (*core.AgentManager, *tools.ToolRegistry) {
	t.Helper()
	reg := tools.NewToolRegistry()
	for _, tl := range initialTools {
		reg.Register(tl)
	}
	am := core.NewAgentManager(cfg, nil, nil, core.NewSessionState(internal.ModeState{Major: internal.MajorCoder}), event.MakeBus(10, 10, 10, 10), "")
	mdl := agenticprovider.Model{ID: "wire-one", Api: agenticprovider.ApiOpenAICompletions}
	if _, err := am.StartSession(mdl, agenticprovider.StreamOptions{}, "sys", reg.All(), cfg); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	return am, reg
}

func TestSyncRuntimeConfigAppliesToolEnabledWithoutDoublePersist(t *testing.T) {
	t.Run("agent toggle persists once to project and applies live", func(t *testing.T) {
		cfg := &config.Config{}
		am, reg := newSyncLiveAgentManager(t, cfg, nil)
		saver := &countingLiveConfigSaver{}
		ctx := core.Context{
			Config:       cfg,
			AgentManager: am,
			ToolRegistry: reg,
			ConfigSaver:  saver,
			ToolFactory:  syncProbeToolFactory(),
		}

		before := len(saver.snapshot())
		mustApplyConfigSet(t, ctx, "tools.enabled.agent", "true")
		assertSyncToolState(t, reg, am, "agent", true)
		assertSingleWriteSince(t, saver, before, "SaveProjectField", []string{"tools", "enabled", "agent"}, true)

		before = len(saver.snapshot())
		mustApplyConfigSet(t, ctx, "tools.enabled.agent", "false")
		assertSyncToolState(t, reg, am, "agent", false)
		assertSingleWriteSince(t, saver, before, "SaveProjectField", []string{"tools", "enabled", "agent"}, false)
	})

	t.Run("ask_user_question alias persists clarify_disabled once and disables live", func(t *testing.T) {
		cfg := &config.Config{}
		am, reg := newSyncLiveAgentManager(t, cfg, []agentic.Tool{&probeTool{name: "ask_user_question"}})
		saver := &countingLiveConfigSaver{}
		ctx := core.Context{
			Config:       cfg,
			AgentManager: am,
			ToolRegistry: reg,
			ConfigSaver:  saver,
			ToolFactory:  syncProbeToolFactory(),
		}

		before := len(saver.snapshot())
		mustApplyConfigSet(t, ctx, "tools.enabled.ask_user_question", "false")
		assertSyncToolState(t, reg, am, "ask_user_question", false)
		assertSingleWriteSince(t, saver, before, "SaveProjectField", []string{"tools", "enabled", "clarify_disabled"}, true)
	})

	t.Run("clarify_disabled canonical key disables ask_user_question live once", func(t *testing.T) {
		cfg := &config.Config{}
		am, reg := newSyncLiveAgentManager(t, cfg, []agentic.Tool{&probeTool{name: "ask_user_question"}})
		saver := &countingLiveConfigSaver{}
		ctx := core.Context{
			Config:       cfg,
			AgentManager: am,
			ToolRegistry: reg,
			ConfigSaver:  saver,
			ToolFactory:  syncProbeToolFactory(),
		}

		before := len(saver.snapshot())
		mustApplyConfigSet(t, ctx, "tools.enabled.clarify_disabled", "true")
		assertSyncToolState(t, reg, am, "ask_user_question", false)
		assertSingleWriteSince(t, saver, before, "SaveProjectField", []string{"tools", "enabled", "clarify_disabled"}, true)
	})
}

func syncProbeToolFactory() func(string) (agentic.Tool, bool) {
	return func(name string) (agentic.Tool, bool) {
		return &probeTool{name: name, description: "probe tool"}, true
	}
}

func TestSyncRuntimeConfigReturnsErrorOnToolSyncFailure(t *testing.T) {
	cfg := &config.Config{}
	am, reg := newSyncLiveAgentManager(t, cfg, nil)
	saver := &countingLiveConfigSaver{}
	ctx := core.Context{
		Config:       cfg,
		AgentManager: am,
		ToolRegistry: reg,
		ConfigSaver:  saver,
		ToolFactory:  func(string) (agentic.Tool, bool) { return nil, false },
	}

	cfg.Tools.Enabled.Agent = true
	if err := syncRuntimeConfig(ctx, "tools.enabled.agent", "true"); err == nil {
		t.Error("syncRuntimeConfig returned nil error although tools.enabled.agent could not be applied live")
	}

	cfg.Tools.Enabled.Agent = false
	before := len(saver.snapshot())
	mustApplyConfigSet(t, ctx, "tools.enabled.agent", "true")
	if got := len(saver.snapshot()); got != before {
		t.Errorf("applyConfigSet persisted %d writes after failed live sync, want 0", got-before)
	}
}

func newSyncProviderTestContext(t *testing.T) (core.Context, *countingLiveConfigSaver, *providermgr.ProviderManager) {
	t.Helper()
	cfg := &config.Config{
		ActiveProvider: "prov-one",
		ActiveModel:    "model-one",
		Providers: []config.ProviderConfig{
			{ID: "prov-one", Provider: string(agenticprovider.ProviderCustom), API: string(agenticprovider.ApiOpenAICompletions), APIKey: "key-one"},
			{ID: "prov-two", Provider: string(agenticprovider.ProviderCustom), API: string(agenticprovider.ApiOpenAICompletions), APIKey: "key-two"},
		},
		Models: []config.ModelConfig{
			{ID: "model-one", Model: "wire-one", ProviderID: "prov-one"},
			{ID: "model-two", Model: "wire-two", ProviderID: "prov-two"},
		},
	}
	pm := providermgr.NewProviderManager(cfg)
	am, reg := newSyncLiveAgentManager(t, cfg, nil)
	if mdl, err := pm.ResolveActiveModel(); err == nil {
		am.SetModel(mdl)
		am.SetStreamOptions(pm.BuildStreamOptions())
	}
	saver := &countingLiveConfigSaver{}
	ctx := core.Context{
		Config:          cfg,
		AgentManager:    am,
		ToolRegistry:    reg,
		ConfigSaver:     saver,
		ProviderManager: pm,
	}
	return ctx, saver, pm
}

func assertActiveProviderPair(t *testing.T, ctx core.Context, pm *providermgr.ProviderManager, wantProvider, wantModelID, wantKey string) {
	t.Helper()
	pCfg, _ := pm.Active()
	if pCfg == nil || pCfg.ID != wantProvider {
		t.Errorf("pm.Active() provider = %+v, want %q", pCfg, wantProvider)
	}
	if ctx.Config.ActiveProvider != wantProvider || ctx.Config.ActiveModel != wantModelID {
		t.Errorf("ctx.Config pair = (%q, %q), want (%q, %q)", ctx.Config.ActiveProvider, ctx.Config.ActiveModel, wantProvider, wantModelID)
	}
	ag := ctx.AgentManager.CurrentAgent()
	if ag == nil {
		t.Fatal("no active agent")
	}
	if gotKey := ag.StreamOptions().APIKey; gotKey != wantKey {
		t.Errorf("agent StreamOptions.APIKey = %q, want %q", gotKey, wantKey)
	}
	wantMdl, err := pm.ResolveActiveModel()
	if err != nil {
		t.Fatalf("ResolveActiveModel: %v", err)
	}
	if gotID := ag.Model().ID; gotID != wantMdl.ID {
		t.Errorf("agent model ID = %q, want %q", gotID, wantMdl.ID)
	}
}

func TestSyncRuntimeConfigSwitchesActiveProviderLive(t *testing.T) {
	t.Run("applyConfigSet active_provider switches provider model agent and stream options", func(t *testing.T) {
		ctx, saver, pm := newSyncProviderTestContext(t)
		mustApplyConfigSet(t, ctx, "active_provider", "prov-two")
		assertActiveProviderPair(t, ctx, pm, "prov-two", "model-two", "key-two")

		w := saver.snapshot()
		assertHasFieldWrite(t, w, "SaveHomeField", []string{"active_provider"}, "prov-two")
		assertHasFieldWrite(t, w, "SaveHomeField", []string{"active_model"}, "model-two")
		if n := saver.countMethod("SaveHomeProvidersAndModels"); n != 0 {
			t.Errorf("active_provider switch wrote SaveHomeProvidersAndModels %d times, want 0", n)
		}
	})

	t.Run("syncRuntimeConfig with unknown provider returns error and leaves state untouched", runUnknownProviderSyncFailureCase)
}

func assertHasFieldWrite(t *testing.T, writes []recordedConfigWrite, method string, path []string, value any) {
	t.Helper()
	for _, w := range writes {
		if w.method == method && reflect.DeepEqual(w.path, path) && reflect.DeepEqual(w.value, value) {
			return
		}
	}
	t.Errorf("missing expected config write %s(%v, %v) in %+v", method, path, value, writes)
}

type syncPoolRoleFixture struct {
	ctx        core.Context
	saver      *countingLiveConfigSaver
	pool       *multiagent.AgentPool
	am         *core.AgentManager
	reconfCall *int
}

func newSyncPoolRoleFixture(t *testing.T) *syncPoolRoleFixture {
	t.Helper()
	cfg := &config.Config{
		ActiveProvider: "prov-one",
		ActiveModel:    "model-main",
		Providers: []config.ProviderConfig{
			{ID: "prov-one", Provider: string(agenticprovider.ProviderCustom), API: string(agenticprovider.ApiOpenAICompletions)},
			{ID: "prov-two", Provider: string(agenticprovider.ProviderCustom), API: string(agenticprovider.ApiOpenAICompletions)},
		},
		Models: []config.ModelConfig{
			{ID: "model-main", Model: "wire-main", ProviderID: "prov-one"},
			{ID: "model-coder-a", Model: "wire-coder-a", ProviderID: "prov-one"},
			{ID: "model-coder-b", Model: "wire-coder-b", ProviderID: "prov-two"},
		},
		MultiAgent: config.MultiAgentConfig{
			CoderModel:    "model-coder-a",
			CoderProvider: "prov-one",
		},
		ThinkingLevels: config.ThinkingLevelConfig{Coder: "low", MainAgent: "low"},
	}
	pool := multiagent.NewAgentPool(agenticprovider.Model{ID: "wire-main", Api: agenticprovider.ApiOpenAICompletions}, agenticprovider.StreamOptions{}, nil)
	pool.ModelFactory = func(modelName string) (agenticprovider.Model, error) {
		return agenticprovider.Model{ID: modelName, Api: agenticprovider.ApiOpenAICompletions}, nil
	}
	pool.ProviderModelFactory = func(providerID, modelName string) (agenticprovider.Model, error) {
		return agenticprovider.Model{ID: modelName, Api: agenticprovider.ApiOpenAICompletions}, nil
	}
	pool.SetGoaConfig(cfg)
	applySyncTestPoolCoderRole(pool, cfg)

	am, _ := newSyncLiveAgentManager(t, cfg, nil)
	saver := &countingLiveConfigSaver{}
	am.SetConfigSaver(saver)
	reconfCalls := new(int)
	ctx := core.Context{
		Config:       cfg,
		AgentManager: am,
		AgentPool:    pool,
		ConfigSaver:  saver,
		ReconfigurePoolRolesFunc: func(c *config.Config) {
			*reconfCalls++
			applySyncTestPoolCoderRole(pool, c)
		},
	}
	return &syncPoolRoleFixture{ctx: ctx, saver: saver, pool: pool, am: am, reconfCall: reconfCalls}
}

func applySyncTestPoolCoderRole(pool *multiagent.AgentPool, cfg *config.Config) {
	prov := cfg.MultiAgent.CoderProvider
	if prov == "" && cfg.MultiAgent.CoderModel != "" {
		prov = cfg.ProviderForModel(cfg.MultiAgent.CoderModel)
	}
	pool.ConfigureRole("coder", multiagent.AgentConfig{
		ModelName:       cfg.MultiAgent.CoderModel,
		ProviderID:      prov,
		ReasoningEffort: agentic.ReasoningEffort(cfg.RoleThinkingLevel("coder")),
	})
}

type spySetActiveProviderManager struct {
	core.ProviderManager
	setActiveCalls int
}

func (s *spySetActiveProviderManager) SetActive(providerID, model string) error {
	s.setActiveCalls++
	return s.ProviderManager.SetActive(providerID, model)
}

func runUnknownProviderSyncFailureCase(t *testing.T) {
	t.Helper()
	ctx, saver, pm := newSyncProviderTestContext(t)
	spy := &spySetActiveProviderManager{ProviderManager: pm}
	ctx.ProviderManager = spy
	prevModel := ctx.AgentManager.CurrentAgent().Model().ID
	prevWrites := len(saver.snapshot())
	ctx.Config.ActiveProvider = "does-not-exist"

	if err := syncRuntimeConfig(ctx, "active_provider", "does-not-exist"); err == nil {
		t.Error("syncRuntimeConfig(active_provider = does-not-exist) returned nil error")
	}
	if spy.setActiveCalls != 0 {
		t.Errorf("unknown provider attempted SetActive %d times, want 0", spy.setActiveCalls)
	}
	if got := ctx.AgentManager.CurrentAgent().Model().ID; got != prevModel {
		t.Errorf("agent model changed on failed provider switch: %q -> %q", prevModel, got)
	}
	if got := len(saver.snapshot()); got != prevWrites {
		t.Errorf("failed provider switch wrote %d config entries, want 0", got-prevWrites)
	}

	// Also through applyConfigSet: preview validation rejects unknown provider softly.
	ctx.Config.ActiveProvider = "prov-one"
	mustApplyConfigSet(t, ctx, "active_provider", "does-not-exist")
	if pCfg, _ := pm.Active(); pCfg == nil || pCfg.ID != "prov-one" {
		t.Errorf("pm.Active() provider after rejected applyConfigSet = %+v, want prov-one", pCfg)
	}
	if got := len(saver.snapshot()); got != prevWrites {
		t.Errorf("rejected applyConfigSet(active_provider) wrote %d entries, want 0", got-prevWrites)
	}
}

func TestSyncRuntimeConfigReconfiguresPoolRolesOnMultiAgentAndThinkingChange(t *testing.T) {
	t.Run("multi_agent coder model/provider reconfigures role and evicts cached agent", testMultiAgentCoderRoleReconfigureCase)
	t.Run("thinking_levels.coder updates pool roles even without AgentManager", testThinkingCoderWithoutAgentManagerCase)
	t.Run("thinking_levels.main_agent applies session thinking without model-level persistence", testThinkingMainAgentSessionOnlyCase)
	t.Run("legacy thinking_level keeps SetThinkingLevel model-level save and updates pool", testLegacyThinkingLevelAliasCase)
	t.Run("multi_agent.enabled syncs orchestrator mode and agent-driven gate", testMultiAgentEnabledWorkflowSyncCase)
	t.Run("multi_agent.max_companion_cycles reconfigures without orchestrator and nil-safe", testMultiAgentMaxCyclesNilSafeCase)
}

func testMultiAgentCoderRoleReconfigureCase(t *testing.T) {
	f := newSyncPoolRoleFixture(t)
	coder1, err := f.pool.GetOrCreate("coder")
	if err != nil || coder1 == nil {
		t.Fatalf("prime coder agent: %v", err)
	}

	mustApplyConfigSet(t, f.ctx, "multi_agent.coder_model", "model-coder-b")
	mustApplyConfigSet(t, f.ctx, "multi_agent.coder_provider", "prov-two")

	if f.pool.GoaConfig() != f.ctx.Config {
		t.Error("pool.GoaConfig() does not point at live config")
	}
	rc := f.pool.RoleConfig("coder")
	if rc.ModelName != "model-coder-b" || rc.ProviderID != "prov-two" {
		t.Errorf("coder RoleConfig model/provider = (%q, %q), want (model-coder-b, prov-two)", rc.ModelName, rc.ProviderID)
	}
	if *f.reconfCall < 2 {
		t.Errorf("ReconfigurePoolRolesFunc called %d times, want >= 2", *f.reconfCall)
	}
	if cached := f.pool.Get("coder"); cached != nil {
		t.Error("cached coder agent not evicted after role config change")
	}
}

func testThinkingCoderWithoutAgentManagerCase(t *testing.T) {
	f := newSyncPoolRoleFixture(t)
	f.ctx.AgentManager = nil
	mustApplyConfigSet(t, f.ctx, "thinking_levels.coder", "high")
	if got := f.pool.RoleConfig("coder").ReasoningEffort; got != agentic.ReasoningEffort("high") {
		t.Errorf("coder ReasoningEffort = %q, want high", got)
	}
	if *f.reconfCall < 1 {
		t.Error("ReconfigurePoolRolesFunc not called for thinking_levels.coder with nil AgentManager")
	}
}

func testThinkingMainAgentSessionOnlyCase(t *testing.T) {
	f := newSyncPoolRoleFixture(t)
	before := len(f.saver.snapshot())
	pmBefore := f.saver.countMethod("SaveHomeProvidersAndModels")
	paBefore := f.saver.countMethod("SaveProjectActiveModel")

	mustApplyConfigSet(t, f.ctx, "thinking_levels.main_agent", "high")

	if got := f.am.GetThinkingLevel(); got != "high" {
		t.Errorf("session thinking level = %q, want high", got)
	}
	if n := f.saver.countMethod("SaveHomeProvidersAndModels"); n != pmBefore {
		t.Errorf("thinking_levels.main_agent triggered %d extra SaveHomeProvidersAndModels writes, want 0", n-pmBefore)
	}
	if n := f.saver.countMethod("SaveProjectActiveModel"); n != paBefore {
		t.Errorf("thinking_levels.main_agent triggered %d extra SaveProjectActiveModel writes, want 0", n-paBefore)
	}
	assertSingleWriteSince(t, f.saver, before, "SaveHomeField", []string{"thinking_levels", "main_agent"}, "high")
	if *f.reconfCall < 1 {
		t.Error("ReconfigurePoolRolesFunc not called for thinking_levels.main_agent")
	}
}

func testLegacyThinkingLevelAliasCase(t *testing.T) {
	f := newSyncPoolRoleFixture(t)
	mustApplyConfigSet(t, f.ctx, "thinking_level", "medium")
	if got := f.am.GetThinkingLevel(); got != "medium" {
		t.Errorf("legacy thinking_level session level = %q, want medium", got)
	}
	if mc := f.ctx.Config.GetModelByID("model-main"); mc == nil || mc.ThinkingLevel != "medium" {
		t.Errorf("legacy thinking_level did not update model thinking_level: %+v", mc)
	}
	if n := f.saver.countMethod("SaveHomeProvidersAndModels"); n < 1 {
		t.Errorf("legacy thinking_level must keep model-level save, got SaveHomeProvidersAndModels = %d", n)
	}
	if *f.reconfCall < 1 {
		t.Error("legacy thinking_level did not reconfigure pool roles")
	}
}

func testMultiAgentEnabledWorkflowSyncCase(t *testing.T) {
	f := newSyncPoolRoleFixture(t)
	orch := multiagent.NewForegroundOrchestrator(f.pool)
	f.ctx.ForegroundOrchestrator = orch
	f.am.SetForegroundOrchestrator(orch)

	mustApplyConfigSet(t, f.ctx, "multi_agent.enabled", "true")
	assertMultiAgentEnabledState(t, orch, f.am, multiagent.WorkflowAgentDriven, true)

	mustApplyConfigSet(t, f.ctx, "multi_agent.enabled", "false")
	assertMultiAgentEnabledState(t, orch, f.am, multiagent.WorkflowInactive, false)
}

func testMultiAgentMaxCyclesNilSafeCase(t *testing.T) {
	f := newSyncPoolRoleFixture(t)
	mustApplyConfigSet(t, f.ctx, "multi_agent.max_companion_cycles", "9")
	if f.ctx.Config.MultiAgent.MaxCompanionCycles != 9 {
		t.Errorf("MaxCompanionCycles = %d, want 9", f.ctx.Config.MultiAgent.MaxCompanionCycles)
	}
	if *f.reconfCall < 1 {
		t.Error("ReconfigurePoolRolesFunc not called for multi_agent.max_companion_cycles")
	}
}

func assertMultiAgentEnabledState(t *testing.T, orch *multiagent.ForegroundOrchestrator, am *core.AgentManager, wantMode multiagent.WorkflowMode, wantAD bool) {
	t.Helper()
	if got := orch.Mode(); got != wantMode {
		t.Errorf("orchestrator mode = %v, want %v", got, wantMode)
	}
	if got := am.AgentDrivenEnabled(); got != wantAD {
		t.Errorf("AgentDrivenEnabled = %v, want %v", got, wantAD)
	}
}
