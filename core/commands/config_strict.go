// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
)

func runConfigSubcommand(ctx core.Context, parsed configCommandArgs) error {
	switch parsed.sub {
	case "set":
		return runConfigSetArg(ctx, parsed)
	case "get":
		return runConfigGet(ctx, parsed.key)
	case "schema":
		return runConfigSchema(ctx, parsed.key)
	case "add":
		return handleConfigAdd(ctx, parsed.tokens)
	case "remove":
		return runConfigRemoveArg(ctx, parsed)
	case "reload":
		return handleConfigReload(ctx)
	case "temp":
		return handleConfigTemp(ctx, parsed.tokens)
	default:
		return reportConfigCommandError(ctx, fmt.Errorf("unknown config subcommand: %s (use 'get', 'set', 'schema', 'add', 'remove', 'temp' or 'reload')", parsed.sub))
	}
}

func runConfigSetArg(ctx core.Context, parsed configCommandArgs) error {
	if parsed.key == "" || !parsed.hasValue {
		return reportConfigCommandError(ctx, errors.New("usage: /config:set <key> <value>"))
	}
	if ctx.SetConfigKeyFunc != nil {
		return ctx.SetConfigKeyFunc(parsed.key, parsed.value)
	}
	return ApplyConfigSetStrict(ctx, parsed.key, parsed.value)
}

func runConfigRemoveArg(ctx core.Context, parsed configCommandArgs) error {
	if len(parsed.tokens) > 0 && (parsed.tokens[0] == "provider" || parsed.tokens[0] == "model") {
		if err := handleConfigRemove(ctx, parsed.tokens); err != nil {
			return reportConfigCommandError(ctx, err)
		}
		return nil
	}
	if parsed.key == "" {
		return reportConfigCommandError(ctx, errors.New("usage: /config:remove <key> | provider <id> | model <id>"))
	}
	return ApplyConfigRemoveStrict(ctx, parsed.key)
}

// strictConfigApplyMu serializes strict config transactions (set/remove/reload)
// for callers without a host apply lock. Host contexts may additionally hold
// s.configApplyMu via SetConfigKeyFunc / ApplyConfigSetFunc — lock order is
// always s.configApplyMu -> strictConfigApplyMu, never the reverse, and
// ApplyConfigSetStrict never calls ctx.SetConfigKeyFunc (no re-entry).
var strictConfigApplyMu sync.Mutex

// configPersistTargetInfo describes the default layer and canonical YAML path
// for a key before loader-aware highest-defining-layer adjustments.
type configPersistTargetInfo struct {
	layer         string
	canonicalPath []string
}

// configPersistTarget is the single key→layer mapping entry point in
// core/commands, delegating to config.PersistLayerForKey and canonical tool
// flag paths (teams.active → local, tool toggles / imagegen / auto-heal →
// project, everything else → home).
func configPersistTarget(key string) configPersistTargetInfo {
	ck := config.CanonicalConfigKey(key)
	t := configPersistTargetInfo{
		layer:         config.PersistLayerForKey(ck),
		canonicalPath: strings.Split(ck, "."),
	}
	if ct, ok := configurableToolForEnabledKey(ck); ok {
		t.canonicalPath = strings.Split(ct.FlagPath(), ".")
		t.layer = config.PersistLayerProject
	}
	if ck == "teams.active" {
		t.layer = config.PersistLayerLocal
		t.canonicalPath = []string{"teams", "active"}
	}
	return t
}

// ApplyConfigSetStrict validates, persists, and live-syncs key = rawValue as
// one atomic transaction, rolling back disk, runtime, and the live snapshot
// on any failure. Returns nil only when preview, persist, and runtime sync all
// succeeded and the candidate snapshot is published.
func ApplyConfigSetStrict(ctx core.Context, key, rawValue string) error {
	strictConfigApplyMu.Lock()
	defer strictConfigApplyMu.Unlock()
	return applyConfigSetStrictLocked(ctx, key, strings.TrimRight(rawValue, "\r\n"), false)
}

// ApplyConfigRemoveStrict removes key (field or local override) and applies
// the removal atomically with rollback on persist or live sync failure.
func ApplyConfigRemoveStrict(ctx core.Context, key string) error {
	strictConfigApplyMu.Lock()
	defer strictConfigApplyMu.Unlock()
	return applyConfigSetStrictLocked(ctx, strings.TrimSpace(key), "", true)
}

func applyConfigSetStrictLocked(ctx core.Context, key, value string, remove bool) error {
	if ctx.ConfigSaver == nil {
		return strictConfigFail(ctx, errors.New("config persistence unavailable: config saver not set"), key, value)
	}
	oldSnap := liveConfigSnapshot(ctx)
	if oldSnap == nil {
		return strictConfigFail(ctx, errors.New("config is not initialized"), key, value)
	}
	// Deep-copy the base so oldSnap never aliases ctx.Config (the fallback
	// publish path updates *ctx.Config in place on the command loop).
	baseSnap := oldSnap.DeepCopy()
	cand, err := previewStrictCandidate(baseSnap, key, value, remove)
	if err != nil {
		return strictConfigFail(ctx, err, key, value)
	}
	plans, err := strictPersistPlans(ctx.ConfigSaver, baseSnap, cand, key, value, remove)
	if err != nil {
		return strictConfigFail(ctx, err, key, value)
	}
	msg := strictSetConfirmMessage(ctx, key, cand, value, remove)
	return executeStrictTransaction(ctx, key, value, oldSnap, baseSnap, cand, plans, msg)
}

func previewStrictCandidate(oldSnap *config.Config, key, value string, remove bool) (*config.Config, error) {
	if !remove {
		cand, err := PreviewConfigField(oldSnap, key, value)
		if err != nil {
			return nil, err
		}
		if config.CanonicalConfigKey(key) == "active_provider" && cand.ActiveProvider != "" {
			// Keep active_model consistent with the new provider so the paired
			// home write and runtime switch never disagree.
			if mID := modelIDForProviderSwitch(cand, cand.ActiveProvider); mID != "" {
				cand.ActiveModel = mID
			}
		}
		return cand, nil
	}
	cand := oldSnap.DeepCopy()
	if err := config.RemoveConfigField(cand, key); err != nil {
		if errors.Is(err, config.ErrUnknownConfigKey) {
			return nil, fmt.Errorf("unknown config key: %s", key)
		}
		return nil, err
	}
	if err := config.ValidateSetCandidate(cand, key); err != nil {
		return nil, err
	}
	return cand, nil
}

// PreviewStrictConfigSet validates setting key to raw value on a DeepCopy of
// old without mutating old or persisting anything. It is the exact candidate
// builder used by /config:set (including active_provider/active_model pairing),
// shared with the goa config CLI so both entry points agree on validation.
func PreviewStrictConfigSet(old *config.Config, key, raw string) (*config.Config, error) {
	return previewStrictCandidate(old, key, raw, false)
}

func strictPersistPlans(saver config.ConfigSaver, oldSnap, cand *config.Config, key, value string, remove bool) ([]config.PersistPlan, error) {
	if !remove && isPerModelClearRequest(strings.Split(key, "."), value) {
		segs, ok := config.ResolveConfigSegments(oldSnap, key)
		if !ok || len(segs) == 0 {
			segs = strings.Split(key, ".")
		}
		return []config.PersistPlan{{Layer: config.PersistLayerHome, Path: segs, Remove: true}}, nil
	}
	if cl, ok := saver.(*config.CascadeLoader); ok {
		return cl.PlanPersistTransaction(oldSnap, cand, key, remove)
	}
	return config.BuildPersistPlans(oldSnap, cand, key, remove)
}

func strictSetConfirmMessage(ctx core.Context, key string, cand *config.Config, value string, remove bool) string {
	ck := config.CanonicalConfigKey(key)
	if remove {
		if ck == "teams.active" {
			return localTeamActiveClearedText(ctx)
		}
		return "Removed " + ck
	}
	msg := fmt.Sprintf("Set %s = %s", key, value)
	if ck == "teams.active" && cand.Teams.Active == "" {
		return msg + "\n" + localTeamActiveClearedText(ctx)
	}
	return msg
}

func localTeamActiveClearedText(ctx core.Context) string {
	base := "local override removed"
	if cl, ok := ctx.ConfigSaver.(*config.CascadeLoader); ok {
		if lower := cl.LowerLayerTeamActive(); lower != "" {
			return base + "; lower layer teams.active = " + lower + " remains"
		}
	}
	return base
}

func executeStrictTransaction(ctx core.Context, key, value string, origSnap, baseOld, cand *config.Config, plans []config.PersistPlan, confirmMsg string) error {
	cl, isCascade := ctx.ConfigSaver.(*config.CascadeLoader)
	var snaps []config.PersistFileSnapshot
	if isCascade {
		var err error
		snaps, err = snapshotPlanTargetFiles(cl, plans)
		if err != nil {
			return strictConfigFail(ctx, fmt.Errorf("snapshot config before set %s: %w", key, err), key, value)
		}
	}
	applied, perr := persistStrictPlans(ctx.ConfigSaver, plans)
	if perr != nil {
		rbErr := rollbackStrictDisk(ctx, cl, snaps, baseOld, applied)
		err := errors.Join(fmt.Errorf("set %s = %s: persist failed (rolled back): %w", key, value, perr), rbErr)
		return strictConfigFail(ctx, err, key, value)
	}
	if serr := runStrictLiveApply(ctx, origSnap, baseOld, cand, key); serr != nil {
		rbErr := rollbackStrictDisk(ctx, cl, snaps, baseOld, applied)
		err := errors.Join(fmt.Errorf("set %s = %s (live sync failed, rolled back): %w", key, value, serr), rbErr)
		return strictConfigFail(ctx, err, key, value)
	}
	emitConfigOutput(ctx, confirmMsg)
	ctx.FooterRefresh()
	return nil
}

func snapshotPlanTargetFiles(cl *config.CascadeLoader, plans []config.PersistPlan) ([]config.PersistFileSnapshot, error) {
	seen := map[string]bool{}
	var out []config.PersistFileSnapshot
	for _, plan := range plans {
		p := cl.PersistFilePath(plan.Layer)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		snap, err := cl.SnapshotPersistFile(plan.Layer)
		if err != nil {
			return nil, err
		}
		out = append(out, snap)
	}
	return out, nil
}

func persistStrictPlans(saver config.ConfigSaver, plans []config.PersistPlan) ([]config.PersistPlan, error) {
	applied := make([]config.PersistPlan, 0, len(plans))
	for _, plan := range plans {
		applied = append(applied, plan)
		if err := config.ApplyPersistPlan(saver, plan); err != nil {
			return applied, err
		}
	}
	return applied, nil
}

func rollbackStrictDisk(ctx core.Context, cl *config.CascadeLoader, snaps []config.PersistFileSnapshot, oldSnap *config.Config, applied []config.PersistPlan) error {
	if cl != nil {
		return restoreStrictSnapshots(cl, snaps)
	}
	return inversePersistPlans(ctx.ConfigSaver, oldSnap, applied)
}

func restoreStrictSnapshots(cl *config.CascadeLoader, snaps []config.PersistFileSnapshot) error {
	var firstErr error
	for i := len(snaps) - 1; i >= 0; i-- {
		if err := cl.RestorePersistFileSnapshot(snaps[i]); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func inversePersistPlans(saver config.ConfigSaver, oldSnap *config.Config, applied []config.PersistPlan) error {
	var firstErr error
	for i := len(applied) - 1; i >= 0; i-- {
		inv := config.InversePersistPlan(oldSnap, applied[i])
		if err := config.ApplyPersistPlan(saver, inv); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func runStrictLiveApply(ctx core.Context, origSnap, baseOld, cand *config.Config, explicitKey string) error {
	return ctx.RunOnCommandLoop(func() error {
		return runStrictLiveApplyOnLoop(ctx, origSnap, baseOld, cand, explicitKey)
	})
}

// liveObjectAfterPublish returns the actual live config object after publishing:
// the published snapshot pointer when the host stores immutable snapshots, or
// ctx.Config when publishStrictSnapshot copied values into ctx.Config in place.
// Runtime sync and pool.SetGoaConfig must target this object (never a discarded
// temporary candidate copy) so pool.GoaConfig() keeps pointing at the live config.
func liveObjectAfterPublish(ctx core.Context, published *config.Config) *config.Config {
	if ctx.PublishLiveConfigFunc != nil {
		return published
	}
	if ctx.Config != nil {
		return ctx.Config
	}
	return published
}

func runStrictLiveApplyOnLoop(ctx core.Context, origSnap, baseOld, cand *config.Config, explicitKey string) error {
	if ctx.PublishLiveConfigFunc != nil {
		return runStrictHostLiveApplyOnLoop(ctx, origSnap, baseOld, cand, explicitKey)
	}
	publishStrictSnapshot(ctx, cand)
	liveCfg := liveObjectAfterPublish(ctx, cand)
	rtCtx := ctx
	rtCtx.Config = liveCfg
	err := syncRuntimeConfigDiff(rtCtx, baseOld, liveCfg, explicitKey)
	if err == nil && ctx.ApplyHostConfigFunc != nil {
		err = ctx.ApplyHostConfigFunc(baseOld, liveCfg)
	}
	if err == nil {
		return nil
	}
	rbErr := rollbackStrictLiveOnLoop(ctx, origSnap, baseOld, cand, explicitKey)
	return errors.Join(err, rbErr)
}

// runStrictHostLiveApplyOnLoop runs diff sync against a private working copy so
// published snapshots in the host store are NEVER mutated after Store (even by
// setToolEnabled / switchActiveProviderCore field alignment). The published
// immutable snapshot pub is bound to pool/team manager on completion.
func runStrictHostLiveApplyOnLoop(ctx core.Context, origSnap, baseOld, cand *config.Config, explicitKey string) error {
	pub := cand.DeepCopy()
	ctx.PublishLiveConfigFunc(pub)
	workCfg := cand.DeepCopy()
	rtCtx := ctx
	rtCtx.Config = workCfg
	err := syncRuntimeConfigDiff(rtCtx, baseOld, workCfg, explicitKey)
	if err == nil && ctx.ApplyHostConfigFunc != nil {
		err = ctx.ApplyHostConfigFunc(baseOld, pub)
	}
	ctx.PublishLiveConfigFunc(pub)
	if err == nil {
		return nil
	}
	return errors.Join(err, rollbackStrictHostLiveOnLoop(ctx, origSnap, workCfg, explicitKey))
}

func rollbackStrictHostLiveOnLoop(ctx core.Context, origSnap, failedWork *config.Config, explicitKey string) error {
	ctx.PublishLiveConfigFunc(origSnap)
	rbWork := origSnap.DeepCopy()
	rbCtx := ctx
	rbCtx.Config = rbWork
	fromCfg := failedWork.DeepCopy()
	rbErr := syncRuntimeConfigDiff(rbCtx, fromCfg, rbWork, explicitKey)
	if ctx.ApplyHostConfigFunc != nil {
		rbErr = errors.Join(rbErr, ctx.ApplyHostConfigFunc(fromCfg, rbWork))
	}
	ctx.PublishLiveConfigFunc(origSnap)
	return rbErr
}

func rollbackStrictLiveOnLoop(ctx core.Context, origSnap, baseOld, cand *config.Config, explicitKey string) error {
	publishStrictRestore(ctx, origSnap, baseOld)
	liveCfg := liveObjectAfterPublish(ctx, origSnap)
	rbCtx := ctx
	rbCtx.Config = liveCfg
	// Diff from the attempted candidate (cand values) back to the restored live
	// config so reverted sections undo their live runtime side effects.
	fromCfg := cand.DeepCopy()
	rbErr := syncRuntimeConfigDiff(rbCtx, fromCfg, liveCfg, explicitKey)
	if ctx.ApplyHostConfigFunc != nil {
		rbErr = errors.Join(rbErr, ctx.ApplyHostConfigFunc(fromCfg, liveCfg))
	}
	publishStrictRestore(ctx, origSnap, baseOld)
	return rbErr
}

// publishStrictRestore restores the pre-transaction snapshot: exact orig
// pointer when the host publishes immutable snapshot pointers (cfgStore), or
// baseOld values when only a local ctx.Config struct is available.
func publishStrictRestore(ctx core.Context, origSnap, baseOld *config.Config) {
	if ctx.PublishLiveConfigFunc != nil {
		ctx.PublishLiveConfigFunc(origSnap)
		return
	}
	publishStrictSnapshot(ctx, baseOld)
}

func liveConfigSnapshot(ctx core.Context) *config.Config {
	if ctx.LiveConfigSnapshotFunc != nil {
		if s := ctx.LiveConfigSnapshotFunc(); s != nil {
			return s
		}
	}
	return ctx.Config
}

func publishStrictSnapshot(ctx core.Context, c *config.Config) {
	if c == nil {
		return
	}
	if ctx.PublishLiveConfigFunc != nil {
		ctx.PublishLiveConfigFunc(c)
		return
	}
	if ctx.Config != nil {
		*ctx.Config = *c.DeepCopy()
	}
}

// strictConfigFail reports an error on interactive feedback channels (Flash +
// durable WriteSystem; router/handler owns OutputBuffer on Run errors) and
// returns err unchanged so sentinel checks (errors.Is/As) keep working.
func strictConfigFail(ctx core.Context, err error, key, value string) error {
	msg := strictConfigErrorText(key, value, err)
	if ctx.EventBus != nil && !ctx.NonInteractive {
		ctx.Flash(msg)
	}
	return err
}

func strictConfigErrorText(key, value string, err error) string {
	var fieldErr *configSetFieldError
	if errors.As(err, &fieldErr) {
		return fmt.Sprintf("Invalid value for %s: %v", key, fieldErr.err)
	}
	if errors.Is(err, errStallPairRefused) {
		return fmt.Sprintf("Refusing to set %s = %s: %s (not applied, not saved)", key, value, err)
	}
	return err.Error()
}

// emitConfigOutput writes msg to the command OutputBuffer (when present) and
// to the chat viewport via WriteSystem for interactive TUI callers (internal
// commands are not echoed by handleSlashCommand).
func emitConfigOutput(ctx core.Context, msg string) {
	if ctx.OutputBuffer != nil {
		writeStr(ctx, strings.TrimRight(msg, "\n")+"\n")
	}
	if ctx.EventBus != nil && !ctx.NonInteractive {
		ctx.WriteSystem(strings.TrimRight(msg, "\n"), false)
	}
}

func reportConfigCommandError(ctx core.Context, err error) error {
	if ctx.EventBus != nil && !ctx.NonInteractive {
		ctx.Flash(err.Error())
	}
	return err
}

// GetConfigValue returns the formatted value of key from the current live
// snapshot. Unknown keys return a non-nil "unknown config key" error.
func GetConfigValue(ctx core.Context, key string) (string, error) {
	cfg := liveConfigSnapshot(ctx)
	if cfg == nil {
		return "", errors.New("config is not initialized")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", errors.New("config key is required")
	}
	v, ok := config.GetConfigField(cfg, key)
	if !ok {
		return "", fmt.Errorf("unknown config key: %s", key)
	}
	return config.FormatConfigValue(v), nil
}

func runConfigGet(ctx core.Context, key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		emitConfigOutput(ctx, ConfigGetBareSummary())
		return nil
	}
	val, err := GetConfigValue(ctx, key)
	if err != nil {
		return strictConfigFail(ctx, err, key, "")
	}
	cfg := liveConfigSnapshot(ctx)
	ck := config.CanonicalConfigKey(key)
	layer, file := configLayerSourceFor(ctx, cfg, key)
	line := fmt.Sprintf("%s = %s (layer: %s", ck, val, layer)
	if file != "" {
		line += ", file: " + file
	}
	line += ")"
	emitConfigOutput(ctx, line)
	return nil
}

func configLayerSourceFor(ctx core.Context, cfg *config.Config, key string) (layer, file string) {
	target := configPersistTarget(key)
	layer = target.layer
	segs := target.canonicalPath
	if s, ok := config.ResolveConfigSegments(cfg, key); ok && len(s) > 0 {
		segs = s
	}
	if cl, ok := ctx.ConfigSaver.(*config.CascadeLoader); ok {
		return cl.LayerSourceForPath(segs, target.layer)
	}
	return layer, ""
}

// ConfigSchemaList returns the catalog of settable key specifications.
func ConfigSchemaList() []config.ConfigKeySpec {
	specs := config.SettableKeySpecs()
	return append([]config.ConfigKeySpec(nil), specs...)
}

// FormatConfigSchema formats settable key specs (optionally filtered by a
// case-insensitive substring on pattern or summary) as pattern — summary lines
// with example key = value syntax.
func FormatConfigSchema(specs []config.ConfigKeySpec, filter string) string {
	filter = strings.ToLower(strings.TrimSpace(filter))
	lines := make([]string, 0, len(specs))
	for _, sp := range specs {
		if filter != "" && !strings.Contains(strings.ToLower(sp.Pattern), filter) &&
			!strings.Contains(strings.ToLower(sp.Summary), filter) {
			continue
		}
		line := fmt.Sprintf("%s — %s", sp.Pattern, sp.Summary)
		if sp.ExampleKey != "" {
			line += fmt.Sprintf(" (e.g. %s = %s)", sp.ExampleKey, sp.ExampleValue)
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func runConfigSchema(ctx core.Context, filter string) error {
	specs := ConfigSchemaList()
	out := FormatConfigSchema(specs, filter)
	if strings.TrimSpace(out) == "" {
		return reportConfigCommandError(ctx, fmt.Errorf("no settable config keys match filter %q", filter))
	}
	emitConfigOutput(ctx, out)
	return nil
}

// ConfigGetBareSummary returns a deterministic, non-interactive summary of
// settable key count and top-level configuration sections.
func ConfigGetBareSummary() string {
	specs := ConfigSchemaList()
	return fmt.Sprintf("%d settable config key patterns. Top-level sections: %s.\nUse /config:get <key> to read a value, /config:set <key> <value> to change it, or /config:schema to list all settable key patterns.",
		len(specs), strings.Join(configTopLevelSections(), ", "))
}

func configTopLevelSections() []string {
	seen := map[string]bool{}
	rt := reflect.TypeOf(config.Config{})
	for i := 0; i < rt.NumField(); i++ {
		tag := rt.Field(i).Tag.Get("yaml")
		name := strings.Split(tag, ",")[0]
		if name != "" && name != "-" {
			seen[name] = true
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// ApplyConfigReloadStrict reloads configuration without mutating any shared
// *config.Config struct in place (*ctx.Config = *fresh is forbidden). It
// delegates to ctx.ReloadConfigFunc when wired by the host, otherwise reloads
// through ConfigSaver, syncs the diff, and publishes a fresh snapshot.
func ApplyConfigReloadStrict(ctx core.Context) error {
	if ctx.ReloadConfigFunc != nil {
		// Host reload owns serialization on the command loop via s.configApplyMu;
		// never hold strictConfigApplyMu across a host callback (lock order must
		// stay s.configApplyMu -> strictConfigApplyMu, never the reverse).
		return applyConfigReloadViaHostFunc(ctx)
	}
	strictConfigApplyMu.Lock()
	defer strictConfigApplyMu.Unlock()
	return applyConfigReloadStrictLocked(ctx)
}

func applyConfigReloadViaHostFunc(ctx core.Context) error {
	if err := ctx.ReloadConfigFunc(); err != nil {
		return strictConfigReloadError(ctx, fmt.Errorf("config reload failed: %w", err))
	}
	emitConfigOutput(ctx, "Config reloaded from all cascade layers.")
	ctx.FooterRefresh()
	return nil
}

func applyConfigReloadStrictLocked(ctx core.Context) error {
	if ctx.ConfigSaver == nil {
		return strictConfigReloadError(ctx, errors.New("config reload unavailable: config saver not set"))
	}
	fresh, err := strictReloadConfigFromSaver(ctx.ConfigSaver)
	if err != nil {
		return strictConfigReloadError(ctx, fmt.Errorf("config reload failed: %w", err))
	}
	if fresh == nil {
		return strictConfigReloadError(ctx, errors.New("config reload returned nil config"))
	}
	oldSnap := liveConfigSnapshot(ctx)
	if oldSnap == nil {
		oldSnap = &config.Config{}
	}
	baseOld := oldSnap.DeepCopy()
	if err := runStrictReloadSync(ctx, oldSnap, baseOld, fresh); err != nil {
		return strictConfigReloadError(ctx, err)
	}
	emitConfigOutput(ctx, "Config reloaded from all cascade layers.")
	ctx.FooterRefresh()
	return nil
}

// strictReloadConfigFromSaver loads config for /config:reload, refusing
// fallback/dropped layers on a CascadeLoader so broken YAML never silently
// replaces the live config with defaults.
func strictReloadConfigFromSaver(saver config.ConfigSaver) (*config.Config, error) {
	if cl, ok := saver.(*config.CascadeLoader); ok {
		fresh, rep, err := cl.LoadWithReport()
		if err != nil {
			return nil, err
		}
		if rep == nil || rep.FallbackErr != nil || rep.UsedDefaults || len(rep.Dropped) > 0 {
			if rep == nil {
				return nil, errors.New("cascade load returned no report")
			}
			return nil, errors.New(config.FallbackProblemSummary(rep))
		}
		return fresh, nil
	}
	return saver.Reload()
}

func runStrictReloadSync(ctx core.Context, origSnap, baseOld, fresh *config.Config) error {
	return ctx.RunOnCommandLoop(func() error {
		return runStrictLiveApplyOnLoop(ctx, origSnap, baseOld, fresh, "")
	})
}

func strictConfigReloadError(ctx core.Context, err error) error {
	if ctx.EventBus != nil && !ctx.NonInteractive {
		ctx.Flash(err.Error())
	}
	return err
}
