// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"errors"
	"fmt"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/tools"
)

// Tool-toggle persistence paths and project-layer scope are derived directly
// from tools.ConfigurableTools() by config.PersistLayerForKey and
// config.BuildPersistPlan (canonical ct.FlagPath() + raw stored bool on the
// project layer via SaveProjectField — identical to ApplyToolToggle's
// persistToolToggle layer and path, single source for /config:set and goa config).

// syncRuntimeConfigLive is the runtime-sync body behind syncRuntimeConfig.
// Pool config is always refreshed first so role resolution reads the committed
// config; section helpers handle tools.enabled.*, active_provider, multi_agent.*,
// and thinking_levels.* before falling back to the existing agent-session and
// without-agent key switches. Returns non-nil error on sync failure so MG6's
// strict wrapper can detect failure and roll back.
func syncRuntimeConfigLive(ctx core.Context, key, value string) error {
	if ctx.AgentPool != nil && ctx.Config != nil {
		ctx.AgentPool.SetGoaConfig(ctx.Config)
	}
	if handled, err := syncToolsEnabledConfigLive(ctx, key); handled {
		return err
	}
	if key == "active_provider" {
		return syncActiveProviderLive(ctx)
	}
	if strings.HasPrefix(key, "multi_agent.") {
		return syncMultiAgentSectionLive(ctx, key)
	}
	if strings.HasPrefix(key, "thinking_levels.") {
		return syncThinkingLevelsLive(ctx, key, ctx.Config)
	}
	if key == "thinking_level" {
		reconfigurePoolRolesLive(ctx)
	}
	return syncAgentSessionRuntimeConfig(ctx, key, value)
}

// syncToolsEnabledConfigLive applies a tools.enabled.<name> or
// tools.enabled.<flag> key (including inverted clarify_disabled) to the live
// registry and pushed agent tool set via ApplyToolToggleLive, never persisting
// (persistConfigSet persists once afterwards). handled is true for keys in the
// tools.enabled.* namespace. smartsearch is restart-only by contract so its flag
// is persisted without attempting a live build. Returns non-nil error when a
// runtime-applicable toggle fails to apply (ToolToggleRestartRequired).
func syncToolsEnabledConfigLive(ctx core.Context, key string) (handled bool, err error) {
	if !strings.HasPrefix(key, "tools.enabled.") {
		return false, nil
	}
	ct, ok := configurableToolForEnabledKey(key)
	if !ok {
		return true, fmt.Errorf("unknown configurable tool for key %q", key)
	}
	if ct.Name == "smartsearch" {
		return true, nil
	}
	return true, applyToolLiveToggleOutcome(ctx, ct, key)
}

// applyToolLiveToggleOutcome applies one tool's current ctx.Config enabled
// flag to the live registry/agent without persisting, converting restart-only
// outcomes into errors so strict transactions roll back. Shared by
// syncToolsEnabledConfigLive and SyncRuntimeConfigDiff.
func applyToolLiveToggleOutcome(ctx core.Context, ct tools.ConfigurableTool, keyLabel string) error {
	enabled := getToolEnabled(ctx.Config, ct.Name)
	outcome, err := ApplyToolToggleLive(ctx, ct.Name, enabled)
	if err != nil {
		return fmt.Errorf("set %s (in memory, but failed to sync tool live: %w)", keyLabel, err)
	}
	if outcome != ToolToggleRestartRequired {
		return nil
	}
	if ct.Name == "generate_image" && ToolGateReasonText(ctx, ct.Name) != "" {
		// Image gate blocked by provider capability, not a failed build.
		return nil
	}
	return errors.New(ToolRestartMessage(ct.Name))
}

func configurableToolForEnabledKey(key string) (tools.ConfigurableTool, bool) {
	if ct, found := configurableToolAtPath(key); found {
		return ct, true
	}
	if !strings.HasPrefix(key, "tools.enabled.") {
		return tools.ConfigurableTool{}, false
	}
	return tools.ConfigurableToolByName(strings.TrimPrefix(key, "tools.enabled."))
}

// syncActiveProviderLive switches the live provider manager to ctx.Config.ActiveProvider
// (already set by commitConfigSet), resolving a model belonging to that provider
// when the current ActiveModel belongs to another provider, then propagating
// model and stream options to the agent and pool. ProviderManager.SetActive runs
// BEFORE any further ctx.Config mutation and before any disk write: an unknown
// provider or failed SetActive returns a non-nil error with zero provider switch
// and zero ConfigSaver writes. Persistence writes: when ActiveModel changed,
// SaveHomeField(["active_model"], modelID) here (1 write), then persistConfigSet
// writes SaveHomeField(["active_provider"], providerID) once (2 non-overlapping
// home-layer writes total; 1 write when the model did not change).
func syncActiveProviderLive(ctx core.Context) error {
	return switchActiveProviderCore(ctx, true)
}

// switchActiveProviderCore switches the live provider manager and session to
// ctx.Config.ActiveProvider. When persistModelChange is true it preserves the
// legacy MG3 SaveHomeField(["active_model"]) write; when false it is strictly
// non-persisting for SyncRuntimeConfigDiff and reload.
func switchActiveProviderCore(ctx core.Context, persistModelChange bool) error {
	if ctx.Config == nil {
		return errToolToggleNoConfig
	}
	providerID := ctx.Config.ActiveProvider
	if providerID == "" {
		return errors.New("active_provider cannot be empty")
	}
	if ctx.ProviderManager == nil {
		return fmt.Errorf("set active_provider = %s: provider manager not available", providerID)
	}
	if ctx.Config.GetProviderByID(providerID) == nil {
		return fmt.Errorf("provider %q not found", providerID)
	}
	prevModel := ctx.Config.ActiveModel
	modelID := modelIDForProviderSwitch(ctx.Config, providerID)

	if err := ctx.ProviderManager.SetActive(providerID, modelID); err != nil {
		return fmt.Errorf("set active_provider = %s (provider switch failed: %v)", providerID, err)
	}
	ctx.Config.ActiveProvider = providerID
	if modelID != "" {
		ctx.Config.ActiveModel = modelID
	}

	// Reuse the canonical model + stream-option push used by active_model.
	propagateModelSwitch(ctx, ctx.Config)
	syncPoolForActiveProvider(ctx)

	if persistModelChange && ctx.ConfigSaver != nil && ctx.Config.ActiveModel != "" && ctx.Config.ActiveModel != prevModel {
		if err := ctx.ConfigSaver.SaveHomeField([]string{"active_model"}, ctx.Config.ActiveModel); err != nil {
			return fmt.Errorf("active_provider %s switched live, but failed to persist active_model %s: %v", providerID, ctx.Config.ActiveModel, err)
		}
	}
	return nil
}

func modelIDForProviderSwitch(cfg *config.Config, providerID string) string {
	if mc := cfg.GetModelByID(cfg.ActiveModel); mc != nil && mc.ProviderID == providerID {
		return mc.ID
	}
	if id := firstModelIDForProvider(cfg, providerID, true); id != "" {
		return id
	}
	if id := firstModelIDForProvider(cfg, providerID, false); id != "" {
		return id
	}
	return cfg.ActiveModel
}

func firstModelIDForProvider(cfg *config.Config, providerID string, skipEphemeral bool) string {
	for i := range cfg.Models {
		m := &cfg.Models[i]
		if m.ProviderID != providerID {
			continue
		}
		if skipEphemeral && m.Ephemeral {
			continue
		}
		return m.ID
	}
	return ""
}

func syncPoolForActiveProvider(ctx core.Context) {
	if ctx.AgentPool == nil || ctx.ProviderManager == nil {
		return
	}
	ctx.AgentPool.SetGoaConfig(ctx.Config)
	if mdl, err := ctx.ProviderManager.ResolveActiveModel(); err == nil {
		ctx.AgentPool.SetDefaultModel(mdl)
	}
	reconfigurePoolRolesLive(ctx)
}

// syncMultiAgentLive applies multi_agent role/model/cycle settings to the pool
// and foreground orchestrator WITHOUT touching session agent-driven state.
// MG6 SyncRuntimeConfigDiff calls this directly when any multi_agent.* field
// except enabled changes, and additionally calls syncMultiAgentEnabledLive only
// when MultiAgent.Enabled itself changed.
func syncMultiAgentLive(ctx core.Context, cfg *config.Config) error {
	if cfg == nil {
		return nil
	}
	if ctx.AgentPool != nil {
		ctx.AgentPool.SetGoaConfig(cfg)
	}
	if ctx.ReconfigurePoolRolesFunc != nil {
		ctx.ReconfigurePoolRolesFunc(cfg)
	}
	if ctx.ForegroundOrchestrator != nil {
		ctx.ForegroundOrchestrator.SetCompanionMaxMessages(cfg.MultiAgent.MaxCompanionCycles)
	}
	return nil
}

// syncMultiAgentEnabledLive syncs the workflow/companion mode for multi_agent.enabled
// consistent with /companion:on (WorkflowAgentDriven + agent-driven gate on) and
// /companion:off (WorkflowInactive + agent-driven gate off). Companion-review
// prompt/history injection (InjectCompanionReview) is owned by MG4 and is NOT
// called here; tool availability prompts refresh through the agent-driven
// change callback reconcile hook.
func syncMultiAgentEnabledLive(ctx core.Context, cfg *config.Config) error {
	if cfg == nil {
		return nil
	}
	enabled := cfg.MultiAgent.Enabled
	if ctx.ForegroundOrchestrator != nil {
		ctx.ForegroundOrchestrator.SetMode(companionWorkflowMode(enabled))
	}
	if ctx.AgentManager != nil {
		if err := ctx.AgentManager.SetAgentDrivenEnabled(enabled); err != nil {
			return fmt.Errorf("set multi_agent.enabled = %v (agent-driven sync failed: %w)", enabled, err)
		}
	}
	return nil
}

func companionWorkflowMode(enabled bool) multiagent.WorkflowMode {
	if enabled {
		return multiagent.WorkflowAgentDriven
	}
	return multiagent.WorkflowInactive
}

func syncMultiAgentSectionLive(ctx core.Context, key string) error {
	if err := syncMultiAgentLive(ctx, ctx.Config); err != nil {
		return err
	}
	if key == "multi_agent.enabled" {
		return syncMultiAgentEnabledLive(ctx, ctx.Config)
	}
	return nil
}

// syncThinkingLevelsLive refreshes the pool's live config and re-applies managed
// role thinking levels (evicting cached agents for changed roles), and for
// thinking_levels.main_agent updates main session thinking via session-only
// RestoreThinkingLevel (which never calls saveModelThinkingLevel — so no extra
// SaveHomeProvidersAndModels / SaveProjectActiveModel writes). The legacy
// thinking_level alias keeps SetThinkingLevel (handled by the legacy switch).
func syncThinkingLevelsLive(ctx core.Context, key string, cfg *config.Config) error {
	if cfg == nil {
		cfg = ctx.Config
	}
	if cfg == nil {
		return nil
	}
	if ctx.AgentPool != nil {
		ctx.AgentPool.SetGoaConfig(cfg)
	}
	if ctx.ReconfigurePoolRolesFunc != nil {
		ctx.ReconfigurePoolRolesFunc(cfg)
	}
	if key == "thinking_levels.main_agent" && ctx.AgentManager != nil {
		level := cfg.ThinkingLevels.MainAgent
		if level == "" {
			level = string(cfg.GetThinkingLevel("main_agent"))
		}
		if err := ctx.AgentManager.RestoreThinkingLevel(level); err != nil {
			return fmt.Errorf("set %s (in memory, but failed to sync session thinking: %v)", key, err)
		}
	}
	return nil
}

func reconfigurePoolRolesLive(ctx core.Context) {
	if ctx.AgentPool != nil && ctx.Config != nil {
		ctx.AgentPool.SetGoaConfig(ctx.Config)
	}
	if ctx.ReconfigurePoolRolesFunc != nil && ctx.Config != nil {
		ctx.ReconfigurePoolRolesFunc(ctx.Config)
	}
}

// syncAgentSessionRuntimeConfig holds the pre-existing syncRuntimeConfig agent
// switch unchanged for all keys outside MG3's sections.
func syncAgentSessionRuntimeConfig(ctx core.Context, key, value string) error {
	if syncRuntimeConfigWithoutAgent(ctx, key) {
		return nil
	}
	if ctx.AgentManager == nil {
		return nil
	}
	switch key {
	case "thinking_level":
		if err := ctx.AgentManager.SetThinkingLevel(value); err != nil {
			return fmt.Errorf("set %s = %s (in memory, but failed to sync runtime: %v)", key, value, err)
		}
	case "mode.default.major", "execution.mode":
		ctx.AgentManager.SetMode(ctx.Config.DefaultModeState())
	case "execution.auto_heal_tool_calls":
		// Tool-call fixing is snapshotted into the agent at session start;
		// push the fresh value so an ongoing session uses it immediately
		// (bugs-20260826-config-tool-live-sync).
		ctx.AgentManager.RefreshAutoHeal()
	case "execution.activity_timeout", "execution.activity_warn_after":
		// Stream options are sampled once at session start; rebuild and push so
		// the running session warns/retries on the new schedule (SetStreamOptions
		// preserves the session's cache identity).
		syncStreamOptions(ctx)
	default:
		if strings.HasPrefix(key, "context_compression.") {
			ctx.AgentManager.RefreshContextCompression()
		}
	}
	return nil
}
