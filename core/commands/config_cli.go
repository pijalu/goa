// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"errors"
	"fmt"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/ansi"
)

func handleConfigAdd(ctx core.Context, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: /config:add provider <id> <endpoint> [api-key]  or  /config:add model <id> <provider-id> <model-name>")
	}
	switch args[0] {
	case "provider":
		return addProvider(ctx, args[1:])
	case "model":
		return addModel(ctx, args[1:])
	default:
		return fmt.Errorf("unknown add target: %q (use 'provider' or 'model')", args[0])
	}
}

func addProvider(ctx core.Context, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: /config:add provider <id> <endpoint> [api-key]")
	}
	return doAddProvider(ctx.Config, ctx.ConfigSaver, ctx, args[0], args[1], strings.Join(args[2:], ""))
}

func doAddProvider(cfg *config.Config, saver config.ConfigSaver, out core.OutputWriter, id, endpoint, apiKey string) error {
	for i := range cfg.Providers {
		if cfg.Providers[i].ID != id {
			continue
		}
		cfg.Providers[i].Endpoint = endpoint
		cfg.Providers[i].APIKey = apiKey
		if cfg.Providers[i].Name == "" {
			cfg.Providers[i].Name = id
		}
		return saveAndReport(out, saver, cfg, "provider", id)
	}
	cfg.Providers = append(cfg.Providers, config.ProviderConfig{
		ID:       id,
		Name:     id,
		Endpoint: endpoint,
		APIKey:   apiKey,
	})
	return saveAndReport(out, saver, cfg, "provider", id)
}

func addModel(ctx core.Context, args []string) error {
	if len(args) < 3 {
		return fmt.Errorf("usage: /config:add model <id> <provider-id> <model-name>")
	}
	return doAddModel(ctx.Config, ctx.ConfigSaver, ctx, args[0], args[1], args[2])
}

// doAddModel adds or updates a model. Model identity is provider-scoped
// (Bug A, 2026-08-27): an explicit ID updates in place ONLY when the provider
// also matches (a genuine upsert). When the ID is already taken by a
// DIFFERENT provider, the add must not clobber that binding — a new entry is
// appended under a unique provider-qualified ID instead.
func doAddModel(cfg *config.Config, saver config.ConfigSaver, out core.OutputWriter, id, providerID, modelName string) error {
	for i := range cfg.Models {
		if cfg.Models[i].ID != id || cfg.Models[i].ProviderID != providerID {
			continue
		}
		cfg.Models[i].Model = modelName
		if cfg.Models[i].Name == "" {
			cfg.Models[i].Name = modelName
		}
		return saveAndReport(out, saver, cfg, "model", id)
	}
	modelID := uniqueModelID(cfg.Models, id, providerID)
	cfg.Models = append(cfg.Models, config.ModelConfig{
		ID:         modelID,
		Name:       modelName,
		ProviderID: providerID,
		Model:      modelName,
	})
	return saveAndReport(out, saver, cfg, "model", modelID)
}

func saveAndReport(out core.OutputWriter, saver config.ConfigSaver, cfg *config.Config, kind, id string) error {
	if saver == nil {
		writeFmt(out, "Added %s %s (in memory; no saver)\n", kind, id)
		return nil
	}
	if err := saver.Save(cfg); err != nil {
		writeFmt(out, "Added %s %s in memory, but failed to save: %v\n", kind, id, err)
		return nil
	}
	writeFmt(out, "Added %s %s\n", kind, id)
	return nil
}

// handleConfigRemove removes a provider or model from the configuration.
func handleConfigRemove(ctx core.Context, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: /config:remove provider <id>  or  /config:remove model <id>")
	}
	switch args[0] {
	case "provider":
		return removeProvider(ctx, args[1:])
	case "model":
		return removeModel(ctx, args[1:])
	default:
		return fmt.Errorf("unknown remove target: %q (use 'provider' or 'model')", args[0])
	}
}

func removeProvider(ctx core.Context, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: /config:remove provider <id>")
	}
	id := args[0]
	cfg := ctx.Config
	for i, p := range cfg.Providers {
		if p.ID != id {
			continue
		}
		cfg.Providers = append(cfg.Providers[:i], cfg.Providers[i+1:]...)
		// Also remove models associated with this provider
		var remaining []config.ModelConfig
		for _, m := range cfg.Models {
			if m.ProviderID != id {
				remaining = append(remaining, m)
			}
		}
		cfg.Models = remaining
		if cfg.ActiveProvider == id {
			cfg.ActiveProvider = ""
			cfg.ActiveModel = ""
		}
		return saveAndReport(ctx, ctx.ConfigSaver, cfg, "provider", id)
	}
	return fmt.Errorf("provider %q not found", id)
}

func removeModel(ctx core.Context, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: /config:remove model <id>")
	}
	id := args[0]
	cfg := ctx.Config
	for i, m := range cfg.Models {
		if m.ID != id {
			continue
		}
		cfg.Models = append(cfg.Models[:i], cfg.Models[i+1:]...)
		if cfg.ActiveModel == id {
			cfg.ActiveModel = ""
		}
		return saveAndReport(ctx, ctx.ConfigSaver, cfg, "model", id)
	}
	return fmt.Errorf("model %q not found", id)
}

func handleConfigSet(ctx core.Context, args []string) error {
	if len(args) < 2 {
		return reportConfigCommandError(ctx, fmt.Errorf("usage: /config:set <key> <value>"))
	}
	key := args[0]
	value := args[1]
	if len(args) > 2 {
		value = strings.Join(args[1:], " ")
	}
	return ApplyConfigSetStrict(ctx, key, value)
}

// errStallPairRefused is returned by previewConfigSet when an explicitly typed
// activity_warn_after lead is not shorter than the event stall window.
// Aliased to config.ErrStallPairRefused so typed and reflective paths share it.
var errStallPairRefused = config.ErrStallPairRefused

// configSetFieldError marks a setConfigField rejection from previewConfigSet
// while keeping err.Error() equal to the bare setter reason.
type configSetFieldError struct{ err error }

func (e *configSetFieldError) Error() string { return e.err.Error() }
func (e *configSetFieldError) Unwrap() error { return e.err }

// previewConfigSet builds and validates a candidate config for setting key to
// value without mutating cfg, persisting, printing, or flashing. A nil error
// means the candidate is valid and would commit; a non-nil error carries the
// rejection reason for menu pickers/prompts to flash themselves.
func previewConfigSet(cfg *config.Config, key, value string) (*config.Config, error) {
	return PreviewConfigField(cfg, key, value)
}

// PreviewConfigField builds and validates a candidate config for setting key to
// value on a DeepCopy of cfg without mutating cfg, persisting, printing, or
// flashing. Typed setters run first and config.ValidateSetCandidate enforces
// cross-field rules (teams.active existence, Config.Validate, stall pair
// policy). Shared by /config:set, menu previews, and goa config CLI.
func PreviewConfigField(cfg *config.Config, key, value string) (*config.Config, error) {
	if cfg == nil {
		return nil, errors.New("config is not initialized")
	}
	candidate := cfg.DeepCopy()
	if err := setConfigField(candidate, strings.Split(key, "."), value); err != nil {
		return nil, &configSetFieldError{err: err}
	}
	// execution.mode needs the new-mode-system default updated before we sync
	// the runtime agent mode, otherwise the agent manager keeps the old autonomy.
	if key == "execution.mode" {
		updateModeDefault(candidate, value)
	}
	if err := config.ValidateSetCandidate(candidate, key); err != nil {
		return nil, err
	}
	return candidate, nil
}

func applyConfigSet(ctx core.Context, key, value string) error {
	if ctx.PublishLiveConfigFunc != nil && ctx.LiveConfigSnapshotFunc != nil {
		if snap := ctx.LiveConfigSnapshotFunc(); snap != nil {
			return applyConfigSetPublished(ctx, snap, key, value)
		}
	}
	return applyConfigSetBody(ctx, key, value)
}

// applyConfigSetPublished runs the legacy menu setter on a private working copy
// derived from the published snapshot so an already-published snapshot pointer
// is never mutated. commitConfigSet publishes an immutable snapshot copy before
// runtime sync (and restores the prior snapshot on sync failure); afterwards we
// rebind consumers to the exact cfgStore pointer so pool.GoaConfig() matches.
func applyConfigSetPublished(ctx core.Context, snap *config.Config, key, value string) error {
	localCtx := ctx
	localCtx.Config = snap.DeepCopy()
	err := applyConfigSetBody(localCtx, key, value)
	if cur := ctx.LiveConfigSnapshotFunc(); cur != nil {
		ctx.PublishLiveConfigFunc(cur)
	}
	return err
}

func applyConfigSetBody(ctx core.Context, key, value string) error {
	path := strings.Split(key, ".")
	prevProvider := ctx.Config.ActiveProvider
	candidate, err := previewConfigSet(ctx.Config, key, value)
	if err != nil {
		reportConfigSetPreviewError(ctx, key, value, err)
		return nil
	}
	// previewConfigSet only clears ActivityWarnAfter when dropping a stranded
	// lead, and setStallDuration never writes an empty string.
	warnDropped := ctx.Config.Execution.ActivityWarnAfter != "" && candidate.Execution.ActivityWarnAfter == ""
	if !commitConfigSet(ctx, key, value, path, warnDropped) {
		return nil
	}
	// Persist the CANONICAL committed value, not the raw input: the stall
	// setters parse bare seconds ("60") into durations ("60s"), and writing
	// the raw string would save a value the next load rejects (bugs.md
	// 2026-09-26: goa must not save config it cannot load — even though the
	// writer guard now canonicalizes/refuses as a backstop, the UI must say
	// and save the same thing).
	if !persistConfigSet(ctx, key, persistedValueForKey(ctx.Config, key, value), path, warnDropped) {
		return nil
	}
	// Changing the active model may also change the provider: persist that
	// provider switch, and ALWAYS push the couple into the live agent — even
	// a same-provider switch must reach the session, or the next turn keeps
	// running on the previous model.
	if key == "active_model" {
		persistActiveModelProviderSwitch(ctx, prevProvider, value)
		propagateModelSwitch(ctx, ctx.Config)
	}
	writeFmt(ctx, "Set %s = %s\n", key, value)
	ctx.FooterRefresh()
	return nil
}

// refuseInvalidCandidate reports a candidate that failed Config.Validate.
// /config:set is an internal command: its router output is not echoed to the
// chat viewport (echoCommandResult drops internal output), so the rejection
// must also go through the flash channel — otherwise it would be silent in
// the TUI.
func refuseInvalidCandidate(ctx core.Context, key, value string, err error) {
	writeFmt(ctx, "Refusing to set %s = %s: the resulting configuration is invalid (not applied, not saved):\n%v\n", key, value, err)
	ctx.Flash(configSetRejectedFlash(key, value, err))
}

// reportConfigSetPreviewError reports a previewConfigSet rejection on the
// command channels and via ctx.Flash (internal-command router output is not
// echoed to the chat viewport). Soft rejections always return nil from
// applyConfigSet so their return contract stays unchanged.
func reportConfigSetPreviewError(ctx core.Context, key, value string, err error) {
	var fieldErr *configSetFieldError
	switch {
	case errors.As(err, &fieldErr):
		writeFmt(ctx, "Invalid value for %s: %v\n", key, fieldErr.err)
		ctx.Flash(configSetRejectedFlash(key, value, fieldErr.err))
	case errors.Is(err, errStallPairRefused):
		writeFmt(ctx, "Refusing to set %s = %s: %s (not applied, not saved)\n", key, value, err)
		ctx.Flash(fmt.Sprintf("Rejected %s = %s: %s", key, value, err))
	default:
		refuseInvalidCandidate(ctx, key, value, err)
	}
}

func configSetRejectedFlash(key, value string, err error) string {
	flash := err.Error()
	var ve *internal.ValidationError
	if errors.As(err, &ve) {
		flash = strings.Join(ve.ErrList, "; ")
	}
	return fmt.Sprintf("Rejected %s = %s: %s (not applied, not saved)", key, value, flash)
}

// commitConfigSet applies the validated candidate to the live config and
// pushes the runtime-syncable parts into running subsystems. Returns false
// when the caller must stop (sync error already reported).
func commitConfigSet(ctx core.Context, key, value string, path []string, warnDropped bool) bool {
	// The setters are deterministic functions of (cfg, value), so this
	// cannot fail after the candidate applied cleanly.
	_ = setConfigField(ctx.Config, path, value)
	if key == "execution.mode" {
		updateModeDefault(ctx.Config, value)
	}
	if warnDropped {
		ctx.Config.Execution.ActivityWarnAfter = ""
	}
	prevSnap := publishManagedConfigForSync(ctx)
	if err := syncRuntimeConfig(ctx, key, value); err != nil {
		restoreManagedConfigAfterSyncError(ctx, prevSnap)
		writeFmt(ctx, "%v\n", err)
		return false
	}
	return true
}

// publishManagedConfigForSync publishes an immutable copy of ctx.Config into a
// host snapshot store (only when one is already active) so liveConfig-reading
// hooks during syncRuntimeConfig observe the new field. Returns prior snapshot.
func publishManagedConfigForSync(ctx core.Context) *config.Config {
	if ctx.LiveConfigSnapshotFunc == nil || ctx.PublishLiveConfigFunc == nil {
		return nil
	}
	prev := ctx.LiveConfigSnapshotFunc()
	if prev == nil {
		return nil
	}
	ctx.PublishLiveConfigFunc(ctx.Config.DeepCopy())
	return prev
}

func restoreManagedConfigAfterSyncError(ctx core.Context, prevSnap *config.Config) {
	if prevSnap == nil || ctx.PublishLiveConfigFunc == nil {
		return
	}
	ctx.PublishLiveConfigFunc(prevSnap)
}

// persistConfigSet writes the committed change through the config saver.
// Returns false when the caller must stop (no saver, or persist error
// already reported).
func persistConfigSet(ctx core.Context, key, value string, path []string, warnDropped bool) bool {
	if ctx.ConfigSaver == nil {
		writeFmt(ctx, "Set %s = %s (in memory; no saver)\n", key, value)
		return false
	}
	if warnDropped {
		// Clear the stale lead from the home file BEFORE writing the new
		// window value: every intermediate on-disk state must pass the
		// writer's validation (which would refuse the window write while
		// the contradictory lead is still in the file).
		if err := deleteStaleWarnLead(ctx, value); err != nil {
			writeFmt(ctx, "%v\n", err)
		}
	}
	if err := persistConfigValue(ctx, key, path, value); err != nil {
		writeFmt(ctx, "%v\n", err)
		return false
	}
	if warnDropped {
		announceStallLeadDrop(ctx, value)
	}
	return true
}

// persistedValueForKey returns the value to WRITE TO DISK for a committed
// change: the canonical form the loader accepts. The stall-timing keys parse
// bare seconds into durations in the live config, so the committed value is
// what belongs in the file. Every other key is stored verbatim by its setter,
// so the raw input is already canonical.
func persistedValueForKey(cfg *config.Config, key, raw string) string {
	switch key {
	case "execution.activity_timeout":
		return canonicalStallValue(cfg.Execution.ActivityTimeout, raw)
	case "execution.activity_warn_after":
		return canonicalStallValue(cfg.Execution.ActivityWarnAfter, raw)
	}
	return raw
}

// canonicalStallValue prefers the committed (parsed) value and falls back to
// the raw input when the commit left nothing parseable behind (e.g. the key
// was cleared) — the writer guard has the final say either way.
func canonicalStallValue(committed, raw string) string {
	if committed != "" {
		return committed
	}
	return raw
}

// deleteStaleWarnLead removes the stranded warning lead from the home config
// BEFORE the new window value is written: every intermediate on-disk state
// must pass the writer's validation (which would refuse the window write
// while the contradictory lead is still in the file).
func deleteStaleWarnLead(ctx core.Context, value string) error {
	if err := ctx.ConfigSaver.DeleteHomeField([]string{"execution", "activity_warn_after"}); err != nil {
		return fmt.Errorf("set execution.activity_timeout = %s (stale warn lead not cleared on disk: %w)", value, err)
	}
	return nil
}

// announceStallLeadDrop tells the user the persisted warning lead no longer
// fits the new window and what the runtime does instead (Flash, not just the
// internal-command output buffer, so the note is visible in the TUI).
func announceStallLeadDrop(ctx core.Context, value string) {
	writeFmt(ctx, "Stall warning lead dropped (no longer inside the new %s window); the runtime derives 2/3 of the window\n", value)
	ctx.Flash(fmt.Sprintf("Stall warning lead dropped: no longer inside the new %s window (runtime derives 2/3)", value))
}

// persistActiveModelProviderSwitch persists the provider that followed a
// /config set active_model switch (no-op when the model stayed on its
// provider).
func persistActiveModelProviderSwitch(ctx core.Context, prevProvider, value string) {
	if ctx.Config.ActiveProvider == prevProvider || ctx.ConfigSaver == nil {
		return
	}
	if err := ctx.ConfigSaver.SaveHomeField([]string{"active_provider"}, ctx.Config.ActiveProvider); err != nil {
		writeFmt(ctx, "set active_model = %s (provider switch to %s not persisted: %v)\n", value, ctx.Config.ActiveProvider, err)
		return
	}
	writeFmt(ctx, "Set active_provider = %s\n", ctx.Config.ActiveProvider)
}

// syncLoopDetectorConfig applies loop-detector config keys straight to the
// live detector; they do not require a running agent. It reports whether key
// was a loop-detector key (handled, even when the detector is absent).
func syncLoopDetectorConfig(ctx core.Context, key string) bool {
	exec := ctx.Config.Execution
	switch key {
	case "execution.disable_thinking_loop_detection":
		if ctx.LoopDetector != nil {
			ctx.LoopDetector.SetPersistOverride("think", boolPtrValue(exec.DisableThinkingLoopDetection))
		}
	case "execution.disable_tool_loop_detection":
		if ctx.LoopDetector != nil {
			ctx.LoopDetector.SetPersistOverride("tool", boolPtrValue(exec.DisableToolLoopDetection))
		}
	case "execution.disable_stream_loop_detection":
		if ctx.LoopDetector != nil {
			ctx.LoopDetector.SetPersistOverride("stream", boolPtrValue(exec.DisableStreamLoopDetection))
		}
	case "execution.disable_thinking_stall_detection":
		if ctx.LoopDetector != nil {
			ctx.LoopDetector.SetPersistOverride("stall", boolPtrValue(exec.DisableThinkingStallDetection))
		}
	case "execution.loop_warning", "execution.loop_interrupt":
		if ctx.LoopDetector != nil {
			ctx.LoopDetector.SetLoopThresholds(exec.LoopWarning, exec.LoopInterrupt)
		}
	case "execution.stream_loop_max_repeats", "execution.stream_loop_min_period":
		syncStreamLoopThresholds(ctx.LoopDetector, exec)
	default:
		return false
	}
	return true
}

func syncRuntimeConfig(ctx core.Context, key, value string) error {
	return syncRuntimeConfigLive(ctx, key, value)
}

// syncRuntimeConfigWithoutAgent applies config keys whose runtime effect does
// not depend on a running agent. It reports whether key was handled.
func syncRuntimeConfigWithoutAgent(ctx core.Context, key string) bool {
	// ANSI cleanup is a process-wide gate used by every untrusted-output
	// producer, so it can be applied without a running agent.
	if key == "tools.strip_ansi" {
		ansi.SetStripANSI(ctx.Config.Tools.StripANSIEnabled())
		return true
	}
	// Loop-detector overrides sync straight to the detector; they do not
	// require a running agent, so handle them before the AgentManager guard.
	if syncLoopDetectorConfig(ctx, key) {
		return true
	}
	// Goal-limit keys sync straight to the goal subsystem; they also do not
	// require a running agent.
	if key == "goals.default_turn_budget" || key == "goals.stall_turns" || key == "goals.verify_timeout" {
		syncGoalLimits(ctx)
		return true
	}
	return false
}

// persistConfigValue persists the already-committed value at key through the
// shared layer-aware persist planner. Scalar values use the typed field writer,
// structured/whole-entry values use the value writer, nil pointers and clears
// become key removals, and side effects (legacy threshold_percent cleanup,
// execution.mode per-mode default) run after the primary write.
func persistConfigValue(ctx core.Context, key string, path []string, value string) error {
	if ctx.ConfigSaver == nil {
		return fmt.Errorf("set %s = %s: config persistence unavailable", key, value)
	}
	if isPerModelClearRequest(path, value) {
		return persistPerModelClearValue(ctx, key, path)
	}
	plans, err := committedPersistPlans(ctx.Config, ctx.ConfigSaver, key)
	if err != nil {
		return err
	}
	for i, plan := range plans {
		if err := config.ApplyPersistPlan(ctx.ConfigSaver, plan); err != nil {
			return wrapCommittedPersistError(key, value, plan, i == 0, err)
		}
	}
	return nil
}

func isPerModelClearRequest(path []string, value string) bool {
	return len(path) >= 4 && path[0] == "context_compression" && path[1] == "per_model" && value == ""
}

func persistPerModelClearValue(ctx core.Context, key string, path []string) error {
	segs, ok := config.ResolveConfigSegments(ctx.Config, key)
	if !ok || len(segs) == 0 {
		segs = path
	}
	plan := config.PersistPlan{Layer: config.PersistLayerHome, Path: segs, Remove: true}
	if err := config.ApplyPersistPlan(ctx.ConfigSaver, plan); err != nil {
		return fmt.Errorf("cleared %s in memory, but failed to persist the clear: %v", key, err)
	}
	return nil
}

// committedPersistPlans plans writes for an already-committed candidate value.
// active_model/active_provider pairing from syncActiveProviderLive and
// persistActiveModelProviderSwitch is not duplicated here.
func committedPersistPlans(c *config.Config, saver config.ConfigSaver, key string) ([]config.PersistPlan, error) {
	var (
		plans []config.PersistPlan
		err   error
	)
	if cl, ok := saver.(*config.CascadeLoader); ok {
		plans, err = cl.PlanPersistTransaction(nil, c, key, false)
	} else {
		plans, err = config.BuildPersistPlans(nil, c, key, false)
	}
	if err != nil {
		return nil, err
	}
	return dropRedundantModelPairPlan(plans, key), nil
}

func dropRedundantModelPairPlan(plans []config.PersistPlan, key string) []config.PersistPlan {
	if key != "active_provider" {
		return plans
	}
	out := make([]config.PersistPlan, 0, len(plans))
	for _, p := range plans {
		if len(p.Path) == 1 && p.Path[0] == "active_model" {
			continue
		}
		out = append(out, p)
	}
	return out
}

func wrapCommittedPersistError(key, value string, plan config.PersistPlan, primary bool, err error) error {
	if !primary {
		return fmt.Errorf("set %s = %s (side-effect persist failed: %v)", key, value, err)
	}
	if plan.Layer == config.PersistLayerProject {
		return fmt.Errorf("set %s = %s (in memory, but failed to persist to project config: %v)", key, value, err)
	}
	return fmt.Errorf("set %s = %s (in memory, but failed to persist: %v)", key, value, err)
}

func updateModeDefault(cfg *config.Config, value string) {
	if cfg.Mode.Defaults == nil {
		cfg.Mode.Defaults = make(map[internal.MajorMode]internal.AutonomyLevel)
	}
	major := cfg.DefaultModeState().Major
	cfg.Mode.Defaults[major] = internal.AutonomyLevel(value)
}

// handleConfigTemp handles /config:temp subcommands for session-level
// temporary overrides. These are not persisted — they only affect the
// current session and are cleared on restart/session end.
//
// Supported overrides:
//
//	/config:temp:think_loop_detection:off   — disable thinking-loop detection
//	/config:temp:think_loop_detection:on    — enable thinking-loop detection
//	/config:temp:tool_loop_detection:off    — disable tool-call loop detection
//	/config:temp:tool_loop_detection:on     — enable tool-call loop detection
//	/config:temp:stream_loop_detection:off  — disable stream-text loop detection
//	/config:temp:stream_loop_detection:on   — enable stream-text loop detection
//	/config:temp:thinking_stall_detection:off — disable the thinking-stall watchdog
//	/config:temp:thinking_stall_detection:on  — enable the thinking-stall watchdog
func handleConfigTemp(ctx core.Context, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: /config:temp <setting> <on|off>")
	}
	setting := args[0]
	value := args[1]

	enabled := true
	switch strings.ToLower(value) {
	case "on", "true", "1", "yes":
		enabled = true
	case "off", "false", "0", "no":
		enabled = false
	default:
		return fmt.Errorf("value must be 'on' or 'off', got %q", value)
	}

	switch setting {
	case "think_loop_detection":
		return applyTempOverride(ctx, "think", enabled)
	case "tool_loop_detection":
		return applyTempOverride(ctx, "tool", enabled)
	case "stream_loop_detection":
		return applyTempOverride(ctx, "stream", enabled)
	case "thinking_stall_detection":
		return applyTempOverride(ctx, "stall", enabled)
	default:
		return fmt.Errorf("unknown temp setting: %q (use 'think_loop_detection', 'tool_loop_detection', 'stream_loop_detection' or 'thinking_stall_detection')", setting)
	}
}

// applyTempOverride applies a session-level temp override to the loop detector.
// Uses ctx.Flash (not writeFmt) so the confirmation is visible even when the
// command is internal and its output buffer is discarded by the short-circuit
// in handleSlashCommand.
func applyTempOverride(ctx core.Context, kind string, enabled bool) error {
	ld := ctx.LoopDetector
	if ld == nil {
		ctx.Flash("Loop detector not available (headless mode). Override not applied.")
		return nil
	}
	ld.SetTempOverride(kind, !enabled) // disabled=true means detection is OFF
	state := "enabled"
	if !enabled {
		state = "disabled"
	}
	persistKey := tempPersistConfigKey(kind)
	if persistKey == "" {
		ctx.Flash(fmt.Sprintf("Temporary: %s %s (current session only).", tempKindLabel(kind), state))
		return nil
	}
	ctx.Flash(fmt.Sprintf("Temporary: %s %s (current session only). To persist across sessions: /config:set %s %v",
		tempKindLabel(kind), state, persistKey, !enabled))
	return nil
}

func tempKindLabel(kind string) string {
	switch kind {
	case "think":
		return "thinking-loop detection"
	case "tool":
		return "tool-call loop detection"
	case "stream":
		return "stream-text loop detection"
	case "stall":
		return "thinking-stall detection"
	}
	return kind
}

// tempPersistConfigKey maps the temp override kind to its exact persistent
// execution.disable_* config key (the four keys do not share one suffix).
func tempPersistConfigKey(kind string) string {
	switch kind {
	case "think":
		return "execution.disable_thinking_loop_detection"
	case "tool":
		return "execution.disable_tool_loop_detection"
	case "stream":
		return "execution.disable_stream_loop_detection"
	case "stall":
		return "execution.disable_thinking_stall_detection"
	}
	return ""
}

func handleConfigReload(ctx core.Context) error {
	return ApplyConfigReloadStrict(ctx)
}
