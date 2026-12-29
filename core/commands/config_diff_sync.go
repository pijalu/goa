// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/tools"
	"gopkg.in/yaml.v3"
)

// SyncRuntimeConfigDiff live-syncs runtime subsystems from oldCfg to newCfg
// without persisting anything via ConfigSaver and without mutating oldCfg.
// It drives MG3's non-persisting section helpers (tools.enabled via
// ApplyToolToggleLive, active_provider/active_model via provider manager and
// model propagation, multi_agent.*, thinking_levels.*) and adds
// orchestrator.*, tool role bindings, and teams.* live updates. Callers pass
// ctx.Config = newCfg (a candidate-owned copy, never a shared snapshot).
func SyncRuntimeConfigDiff(ctx core.Context, oldCfg, newCfg *config.Config) error {
	return syncRuntimeConfigDiff(ctx, oldCfg, newCfg, "")
}

// syncRuntimeConfigDiff runs section syncs in dependency order: provider/model
// and multi-agent mode first (provider capability gates and agent-driven mode
// activation, which resets session explicit-off overrides, settle first), then
// explicit tools.enabled.* toggles last so a tool key set in the same transaction
// is never overwritten by mode reconciliation. explicitKey names the single key
// of a set/remove transaction ("" for reloads/diffs): an explicit tool key is
// always live-applied even when its config bool is unchanged (false → false),
// because explicitOff session overrides live outside the config struct.
func syncRuntimeConfigDiff(ctx core.Context, oldCfg, newCfg *config.Config, explicitKey string) error {
	if newCfg == nil {
		return errors.New("sync runtime config diff: nil new config")
	}
	if oldCfg == nil {
		oldCfg = &config.Config{}
	}
	rtCtx := ctx
	rtCtx.Config = newCfg
	if rtCtx.AgentPool != nil {
		rtCtx.AgentPool.SetGoaConfig(newCfg)
	}
	ansi.SetStripANSI(newCfg.Tools.StripANSIEnabled())

	if err := diffSyncProviderAndModel(rtCtx, oldCfg, newCfg, explicitKey); err != nil {
		return err
	}
	if err := diffSyncMultiAgentAndThinking(rtCtx, oldCfg, newCfg); err != nil {
		return err
	}
	if err := diffSyncToolsEnabled(rtCtx, oldCfg, newCfg, explicitKey); err != nil {
		return err
	}
	if err := diffSyncTeams(rtCtx, oldCfg, newCfg); err != nil {
		return err
	}
	return diffSyncSessionLeafSettings(rtCtx, oldCfg, newCfg)
}

func diffSyncToolsEnabled(ctx core.Context, oldCfg, newCfg *config.Config, explicitKey string) error {
	var firstErr error
	for _, ct := range tools.ConfigurableTools() {
		if ct.Name == "smartsearch" {
			continue
		}
		changed := getToolEnabled(oldCfg, ct.Name) != getToolEnabled(newCfg, ct.Name)
		if !changed && !explicitToolKeyMatches(ct, explicitKey) {
			continue
		}
		if err := applyToolLiveToggleOutcome(ctx, ct, "tools.enabled."+ct.Name); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func explicitToolKeyMatches(ct tools.ConfigurableTool, explicitKey string) bool {
	explicitKey = strings.TrimSpace(explicitKey)
	if explicitKey == "" {
		return false
	}
	et, ok := configurableToolForEnabledKey(config.CanonicalConfigKey(explicitKey))
	return ok && et.Name == ct.Name
}

func diffSyncProviderAndModel(ctx core.Context, oldCfg, newCfg *config.Config, explicitKey string) error {
	if oldCfg == nil || newCfg == nil {
		return nil
	}
	pairChanged := oldCfg.ActiveProvider != newCfg.ActiveProvider || oldCfg.ActiveModel != newCfg.ActiveModel
	if !pairChanged && reflect.DeepEqual(oldCfg.Providers, newCfg.Providers) {
		return nil
	}
	ck := config.CanonicalConfigKey(explicitKey)
	if ck == "active_provider" && oldCfg.ActiveProvider != newCfg.ActiveProvider {
		return switchActiveProviderCore(ctx, false)
	}
	if explicitKey != "" && pairChanged {
		return setExplicitPairOnProviderManager(ctx, newCfg)
	}
	return syncActivePairFromSnapshot(ctx, newCfg, pairChanged)
}

// setExplicitPairOnProviderManager applies an explicit /config:set pair via
// SetActive so an explicit user model/provider set overrides session selection.
func setExplicitPairOnProviderManager(ctx core.Context, cfg *config.Config) error {
	if ctx.ProviderManager != nil {
		if err := ctx.ProviderManager.SetActive(cfg.ActiveProvider, cfg.ActiveModel); err != nil {
			return fmt.Errorf("switch active model to %s: %w", cfg.ActiveModel, err)
		}
		propagateModelSwitch(ctx, cfg)
	}
	syncPoolForActiveProvider(ctx)
	return nil
}

// configOnlyProviderManager is implemented by *provider.ProviderManager.
// ProviderManager test wrappers embedding core.ProviderManager do not satisfy
// it and fall back to SetActive so SetActive failure injection still applies.
type configOnlyProviderManager interface {
	SetConfig(*config.Config)
}

// syncActivePairFromSnapshot applies a snapshot's (ActiveProvider, ActiveModel)
// pair to the provider manager and running agent WITHOUT recording it into
// sessionSel (SetActive would record a session selection, making subsequent
// external disk reloads stick to this pair forever). pm.SetConfig re-applies any
// pre-existing sessionSel and otherwise adopts the snapshot pair, and works for
// both providers[]-backed profiles and minimal configs whose active_provider has
// no providers[] entry (validateActiveProvider skips empty providers).
func syncActivePairFromSnapshot(ctx core.Context, cfg *config.Config, pairChanged bool) error {
	if ctx.ProviderManager == nil {
		syncPoolForActiveProvider(ctx)
		return nil
	}
	if pm, ok := ctx.ProviderManager.(configOnlyProviderManager); ok {
		applyPairViaSetConfig(ctx, pm, cfg, pairChanged)
	} else if cfg.ActiveProvider == "" || cfg.GetProviderByID(cfg.ActiveProvider) != nil {
		if err := ctx.ProviderManager.SetActive(cfg.ActiveProvider, cfg.ActiveModel); err != nil {
			return fmt.Errorf("switch active model to %s: %w", cfg.ActiveModel, err)
		}
		propagateModelSwitch(ctx, cfg)
	}
	syncPoolForActiveProvider(ctx)
	return nil
}

func applyPairViaSetConfig(ctx core.Context, pm configOnlyProviderManager, cfg *config.Config, pairChanged bool) {
	pmCfg := cfg.DeepCopy()
	pm.SetConfig(pmCfg)
	if ctx.Config != nil {
		ctx.Config.ActiveProvider = pmCfg.ActiveProvider
		ctx.Config.ActiveModel = pmCfg.ActiveModel
	}
	if ctx.AgentManager == nil {
		return
	}
	// Keep am.cfg aligned with the effective pair before SetModel resolves the
	// config thinking level for a genuinely changed pair.
	ctx.AgentManager.SetConfig(pmCfg)
	if mdl, err := ctx.ProviderManager.ResolveActiveModel(); err == nil {
		if pairChanged {
			ctx.AgentManager.SetModel(mdl)
		} else {
			ctx.AgentManager.SetSessionModel(mdl)
		}
	}
	if pairChanged {
		ctx.AgentManager.SetStreamOptions(ctx.ProviderManager.BuildStreamOptions())
	} else {
		ctx.AgentManager.SetStreamOptionsPreservingThinking(ctx.ProviderManager.BuildStreamOptions())
	}
}

func diffSyncMultiAgentAndThinking(ctx core.Context, oldCfg, newCfg *config.Config) error {
	if !reflect.DeepEqual(oldCfg.MultiAgent, newCfg.MultiAgent) {
		if err := syncMultiAgentLive(ctx, newCfg); err != nil {
			return err
		}
		if oldCfg.MultiAgent.Enabled != newCfg.MultiAgent.Enabled {
			if err := syncMultiAgentEnabledLive(ctx, newCfg); err != nil {
				return err
			}
		}
	}
	if !reflect.DeepEqual(oldCfg.ThinkingLevels, newCfg.ThinkingLevels) {
		key := ""
		if oldCfg.ThinkingLevels.MainAgent != newCfg.ThinkingLevels.MainAgent {
			key = "thinking_levels.main_agent"
		}
		if err := syncThinkingLevelsLive(ctx, key, newCfg); err != nil {
			return err
		}
	}
	if !reflect.DeepEqual(oldCfg.Orchestrator, newCfg.Orchestrator) ||
		!reflect.DeepEqual(oldCfg.Tools.Agent, newCfg.Tools.Agent) ||
		!reflect.DeepEqual(oldCfg.Tools.AgentSwarm, newCfg.Tools.AgentSwarm) ||
		!reflect.DeepEqual(oldCfg.Tools.DelegateTo, newCfg.Tools.DelegateTo) {
		reconfigurePoolRolesLive(ctx)
	}
	return nil
}

type teamConfigSyncer interface {
	UpdateConfig(*config.Config)
}

type teamActivator interface {
	Activate(string) error
	Deactivate() error
}

type teamDriftMarker interface {
	MarkDrift()
}

func diffSyncTeams(ctx core.Context, oldCfg, newCfg *config.Config) error {
	activeChanged := oldCfg.Teams.Active != newCfg.Teams.Active
	defsChanged := !reflect.DeepEqual(oldCfg.Teams.Definitions, newCfg.Teams.Definitions)
	if !activeChanged && !defsChanged {
		return nil
	}
	if ctx.TeamManager == nil {
		return nil
	}
	if u, ok := ctx.TeamManager.(teamConfigSyncer); ok {
		u.UpdateConfig(newCfg)
	}
	if activeChanged {
		if newCfg.Teams.Active == "" && !shouldDeactivateOnEmptyTeamActive(ctx, oldCfg.Teams.Active) {
			return nil
		}
		return diffSyncTeamActivation(ctx, newCfg.Teams.Active)
	}
	if defsChanged && newCfg.Teams.Active != "" {
		if md, ok := ctx.TeamManager.(teamDriftMarker); ok {
			md.MarkDrift()
		}
	}
	return nil
}

// shouldDeactivateOnEmptyTeamActive reports whether an external/config clear of
// teams.active should also deactivate the live session team: yes when the session
// team is still the prior configured team (or when the manager does not expose
// Active()); a manually activated different session team is left alone.
func shouldDeactivateOnEmptyTeamActive(ctx core.Context, oldActive string) bool {
	if oldActive == "" || ctx.TeamManager == nil {
		return true
	}
	if ar, ok := ctx.TeamManager.(interface{ Active() string }); ok {
		return ar.Active() == oldActive
	}
	return true
}

func diffSyncTeamActivation(ctx core.Context, active string) error {
	tm, ok := ctx.TeamManager.(teamActivator)
	if !ok {
		return nil
	}
	if active == "" {
		if err := tm.Deactivate(); err != nil {
			return fmt.Errorf("deactivate team: %w", err)
		}
		return nil
	}
	if err := tm.Activate(active); err != nil {
		return fmt.Errorf("activate team %q: %w", active, err)
	}
	return nil
}

func diffSyncSessionLeafSettings(ctx core.Context, oldCfg, newCfg *config.Config) error {
	changed := changedConfigLeafValues(oldCfg, newCfg)
	keys := make([]string, 0, len(changed))
	for k := range changed {
		if isSessionDiffLeafKey(k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var firstErr error
	for _, k := range keys {
		if err := syncAgentSessionRuntimeConfig(ctx, k, changed[k]); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func isSessionDiffLeafKey(k string) bool {
	if k == "tools.strip_ansi" || strings.HasPrefix(k, "mode.") {
		return true
	}
	for _, p := range []string{"execution.", "context_compression.", "goals."} {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}

// changedConfigLeafValues flattens old/new YAML views to dotted leaf keys and
// returns the formatted new values for keys whose value changed (or appeared).
func changedConfigLeafValues(oldCfg, newCfg *config.Config) map[string]string {
	oldFlat := flattenYAMLConfigMap(oldCfg)
	newFlat := flattenYAMLConfigMap(newCfg)
	out := map[string]string{}
	for k, nv := range newFlat {
		ov, ok := oldFlat[k]
		if !ok || !reflect.DeepEqual(ov, nv) {
			out[k] = fmt.Sprint(nv)
		}
	}
	return out
}

func flattenYAMLConfigMap(cfg *config.Config) map[string]any {
	out := map[string]any{}
	if cfg == nil {
		return out
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return out
	}
	var root map[string]any
	if err := yaml.Unmarshal(data, &root); err != nil {
		return out
	}
	flattenYAMLMapInto(out, "", root)
	return out
}

func flattenYAMLMapInto(out map[string]any, prefix string, m map[string]any) {
	for k, v := range m {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		if child, ok := v.(map[string]any); ok {
			flattenYAMLMapInto(out, key, child)
			continue
		}
		out[key] = v
	}
}
