// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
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
		return fmt.Errorf("usage: /config:set <key> <value>")
	}
	key := args[0]
	value := strings.Join(args[1:], " ")
	return applyConfigSet(ctx, key, value)
}

// configSavePaths maps user-facing dotted keys to the canonical YAML path used
// for persistence. Most keys map 1:1, but shortcuts like "thinking_level"
// expand to nested config fields.
var configSavePaths = map[string][]string{
	"thinking_level": {"thinking_levels", "main_agent"},
}

// projectScopedConfigKeys lists config keys that must be persisted to the
// project layer (.goa/config.yaml) instead of the home layer
// (~/.goa/config.yaml). These are tool/execution toggles that are typically
// project-specific and are expected to be committed alongside the repo.
var projectScopedConfigKeys = map[string]bool{
	"execution.auto_heal_tool_calls": true,
}

// projectScopedConfigPrefixes lists config SECTIONS that belong to the project
// layer, so a whole section lands in one file.
//
// tools.image_generation is one: its enable switch is written to .goa/config.yaml
// by the tool-toggle path (persistToolToggle → SaveProjectField), so its sibling
// knobs must land there too. Splitting one section across two files makes "what
// this project generates, with which models, into which directory" a question no
// single file answers — and the project file is the layer a team commits.
var projectScopedConfigPrefixes = []string{"tools.image_generation."}

// isProjectScopedKey reports whether a key persists to the project layer.
func isProjectScopedKey(key string) bool {
	if projectScopedConfigKeys[key] {
		return true
	}
	for _, prefix := range projectScopedConfigPrefixes {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// modeDefaultsPath returns the YAML path for persisting the autonomy level of
// the current major mode. This makes /config:set execution.mode yolo survive a
// restart even when the previous session had a non-yolo default.
func modeDefaultsPath(cfg *config.Config) []string {
	major := cfg.DefaultModeState().Major
	if major == "" {
		major = internal.MajorCoder
	}
	return []string{"mode", "defaults", string(major)}
}

// errStallPairRefused is returned by previewConfigSet when an explicitly typed
// activity_warn_after lead is not shorter than the event stall window.
var errStallPairRefused = errors.New("the stall warning must be shorter than the auto-retry stall window")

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
	if cfg == nil {
		return nil, errors.New("config is not initialized")
	}
	// Per-key setters only check their own range; cross-field invariants (e.g.
	// compression thresholds soft ≤ trigger ≤ hard) need Config.Validate.
	candidate := cfg.DeepCopy()
	if err := setConfigField(candidate, strings.Split(key, "."), value); err != nil {
		return nil, &configSetFieldError{err: err}
	}
	// execution.mode needs the new-mode-system default updated before we sync
	// the runtime agent mode, otherwise the agent manager keeps the old autonomy.
	if key == "execution.mode" {
		updateModeDefault(candidate, value)
	}
	if err := candidate.Validate(); err != nil {
		return nil, err
	}
	// Stall-timing policy on the candidate only: an explicitly typed warn lead
	// at or beyond the event stall window is refused, while a window change
	// that strands the existing lead drops the stale lead on the candidate.
	if _, bad := config.ActivityPairViolation(candidate.Execution); bad {
		if key == "execution.activity_warn_after" {
			return nil, errStallPairRefused
		}
		candidate.Execution.ActivityWarnAfter = ""
	}
	return candidate, nil
}

func applyConfigSet(ctx core.Context, key, value string) error {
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
	if err := syncRuntimeConfig(ctx, key, value); err != nil {
		writeFmt(ctx, "%v\n", err)
		return false
	}
	return true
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
		// Stream options are sampled once at session start
		// (internal/app/prompt.go BuildStreamOptions → StartSession), so a stall
		// timing change would otherwise only apply after a restart. Rebuild and
		// push them so the running session warns/retries on the new schedule
		// (SetStreamOptions preserves the session's cache identity).
		syncStreamOptions(ctx)
	default:
		// context_compression.* changes apply to the live agent immediately
		// (thresholds, strategy, max_tokens, on_context_error).
		if strings.HasPrefix(key, "context_compression.") {
			ctx.AgentManager.RefreshContextCompression()
		}
	}
	return nil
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

func persistConfigValue(ctx core.Context, key string, path []string, value string) error {
	savePath := path
	if override, ok := configSavePaths[key]; ok {
		savePath = override
	}
	if handled, err := persistPerModelClear(ctx, path, savePath, key, value); handled {
		return err
	}
	// Project-scoped keys (e.g. execution.auto_heal_tool_calls) must survive
	// restarts even when the project config already pins the key: writing to
	// the home layer would be shadowed by the project file on next load.
	projectScoped := isProjectScopedKey(key)
	committedValue, stated := configValueAtPathOK(ctx.Config, savePath)
	if !stated {
		// The key now holds "not stated in this layer" — a tri-state knob the user
		// cleared (tools.image_generation.jail = inherit). Such a value has no
		// scalar form: writing the raw word would store a string in a *bool and the
		// next load would reject the file. Persist the clear as a KEY REMOVAL in the
		// same layer the value would otherwise have been written to.
		return clearConfigKey(ctx, key, savePath, projectScoped)
	}
	if err := saveConfigField(ctx, key, value, savePath, committedValue, projectScoped); err != nil {
		return err
	}
	return persistConfigSideEffects(ctx, key, value)
}

// persistPerModelClear handles a cleared per-model compression override by
// removing the key, so the entry stays clean (and disappears entirely once its
// last field is cleared). handled reports that nothing more must be persisted.
func persistPerModelClear(ctx core.Context, path, savePath []string, key, value string) (handled bool, err error) {
	if _, _, isPerModel := parsePerModelCompressionKey(path); !isPerModel || value != "" {
		return false, nil
	}
	if err := ctx.ConfigSaver.DeleteHomeField(savePath); err != nil {
		return true, fmt.Errorf("cleared %s in memory, but failed to persist the clear: %v", key, err)
	}
	return true, nil
}

// saveConfigField writes the committed value to the layer the key belongs to.
func saveConfigField(ctx core.Context, key, value string, savePath []string, committedValue any, projectScoped bool) error {
	if projectScoped {
		if err := ctx.ConfigSaver.SaveProjectField(savePath, committedValue); err != nil {
			return fmt.Errorf("set %s = %s (in memory, but failed to persist to project config: %v)", key, value, err)
		}
		return nil
	}
	if err := ctx.ConfigSaver.SaveHomeField(savePath, committedValue); err != nil {
		return fmt.Errorf("set %s = %s (in memory, but failed to persist: %v)", key, value, err)
	}
	return nil
}

// persistConfigSideEffects applies the extra writes a few keys need: the
// deprecated legacy alias they replace, or a per-mode default derived from them.
func persistConfigSideEffects(ctx core.Context, key, value string) error {
	// Setting the tiered trigger_percent clears the deprecated legacy
	// threshold_percent alias (see setTriggerPercentClearLegacy); remove the
	// legacy key from the home config too so it cannot re-shadow the tiered
	// value after a reload (Issue 2).
	if key == "context_compression.thresholds.trigger_percent" {
		if err := ctx.ConfigSaver.DeleteHomeField([]string{"context_compression", "threshold_percent"}); err != nil {
			return fmt.Errorf("set %s = %s (in memory, but failed to clear legacy threshold_percent: %v)", key, value, err)
		}
	}
	if key == "execution.mode" {
		if err := persistModeDefault(ctx, value); err != nil {
			return fmt.Errorf("set %s = %s (mode default not persisted: %v)", key, value, err)
		}
	}
	return nil
}

// clearConfigKey persists "this key is not stated in this layer" as a key
// removal, in the layer the value would otherwise have been written to.
func clearConfigKey(ctx core.Context, key string, savePath []string, projectScoped bool) error {
	var err error
	if projectScoped {
		err = ctx.ConfigSaver.DeleteProjectField(savePath)
	} else {
		err = ctx.ConfigSaver.DeleteHomeField(savePath)
	}
	if err != nil {
		return fmt.Errorf("cleared %s in memory, but failed to persist the clear: %v", key, err)
	}
	return nil
}

func updateModeDefault(cfg *config.Config, value string) {
	if cfg.Mode.Defaults == nil {
		cfg.Mode.Defaults = make(map[internal.MajorMode]internal.AutonomyLevel)
	}
	major := cfg.DefaultModeState().Major
	cfg.Mode.Defaults[major] = internal.AutonomyLevel(value)
}

func persistModeDefault(ctx core.Context, value string) error {
	return ctx.ConfigSaver.SaveHomeField(modeDefaultsPath(ctx.Config), scalarValue(value))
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
	label := "thinking-loop detection"
	if kind == "tool" {
		label = "tool-call loop detection"
	}
	if kind == "stream" {
		label = "stream-text loop detection"
	}
	ctx.Flash(fmt.Sprintf("Temporary: %s %s (current session only). To persist across sessions: /config set execution.disable_%s_loop_detection %v",
		label, state, tempKindToConfigInfix(kind), !enabled))
	return nil
}

// tempKindToConfigInfix maps the temp override kind to the infix used in the
// persisted config key execution.disable_<infix>_loop_detection.
func tempKindToConfigInfix(kind string) string {
	if kind == "think" {
		return "thinking"
	}
	if kind == "stream" {
		return "stream"
	}
	return "tool"
}

// configValueAtPathOK resolves the committed field's actual value so persistence
// preserves its YAML type.
//
// stated is false when the path ends on a nil pointer: "not stated in this layer"
// has no scalar form, and the caller must persist a removal rather than invent a
// value (see persistConfigValue). A path the config does not own is also not
// stated: it has no type to preserve.
func configValueAtPathOK(cfg *config.Config, path []string) (value any, stated bool) {
	if cfg == nil {
		return nil, false
	}
	field := reflect.ValueOf(cfg)
	for _, segment := range path {
		child, ok := configPathChild(field, segment)
		if !ok {
			return nil, false
		}
		field = child
	}
	field, ok := indirectConfigValue(field)
	if !ok || !field.IsValid() || !field.CanInterface() {
		return nil, false
	}
	return field.Interface(), true
}

func configPathChild(value reflect.Value, segment string) (reflect.Value, bool) {
	value, ok := indirectConfigValue(value)
	if !ok {
		return reflect.Value{}, false
	}
	switch value.Kind() {
	case reflect.Struct:
		return configStructField(value, segment)
	case reflect.Map:
		if value.Type().Key().Kind() != reflect.String {
			return reflect.Value{}, false
		}
		key := reflect.ValueOf(segment).Convert(value.Type().Key())
		child := value.MapIndex(key)
		return child, child.IsValid()
	case reflect.Slice, reflect.Array:
		return configSliceElement(value, segment)
	default:
		return reflect.Value{}, false
	}
}

func indirectConfigValue(value reflect.Value) (reflect.Value, bool) {
	for value.IsValid() && (value.Kind() == reflect.Pointer || value.Kind() == reflect.Interface) {
		if value.IsNil() {
			return reflect.Value{}, false
		}
		value = value.Elem()
	}
	return value, value.IsValid()
}

func configStructField(value reflect.Value, name string) (reflect.Value, bool) {
	typeInfo := value.Type()
	for i := 0; i < value.NumField(); i++ {
		fieldInfo := typeInfo.Field(i)
		yamlName := strings.Split(fieldInfo.Tag.Get("yaml"), ",")[0]
		if yamlName == "" {
			yamlName = strings.ToLower(fieldInfo.Name)
		}
		if yamlName == name {
			return value.Field(i), true
		}
	}
	return reflect.Value{}, false
}

func configSliceElement(value reflect.Value, id string) (reflect.Value, bool) {
	for i := 0; i < value.Len(); i++ {
		element := value.Index(i)
		idField, ok := configStructField(element, "id")
		if !ok {
			continue
		}
		idField, ok = indirectConfigValue(idField)
		if ok && idField.Kind() == reflect.String && idField.String() == id {
			return element, true
		}
	}
	return reflect.Value{}, false
}

// scalarValue converts common UI values to scalars suitable for YAML.
func scalarValue(value string) any {
	if v, err := strconv.ParseBool(value); err == nil {
		return v
	}
	if v, err := strconv.Atoi(value); err == nil {
		return v
	}
	return value
}

func handleConfigReload(ctx core.Context) error {
	if ctx.ConfigSaver == nil {
		writeStr(ctx, "Config saver not available. Cannot reload.\n")
		return nil
	}
	fresh, err := ctx.ConfigSaver.Reload()
	if err != nil {
		writeFmt(ctx, "Error reloading config: %v\n", err)
		return nil
	}
	*ctx.Config = *fresh
	ansi.SetStripANSI(ctx.Config.Tools.StripANSIEnabled())
	writeStr(ctx, "Config reloaded from all cascade layers.\n")
	return nil
}
