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
	"github.com/pijalu/goa/tools"
)

// ToolToggleOutcome reports what applying a tool enable/disable did at runtime.
// Every surface (/config → Tools, /tools:<name>:on|off, /docs …:on|off) renders
// the SAME outcome wording, so the surfaces can never disagree.
type ToolToggleOutcome int

const (
	// ToolToggleUnchanged: the config flag already had the requested value.
	ToolToggleUnchanged ToolToggleOutcome = iota
	// ToolToggleApplied: the flag was flipped and the live registry + pushed
	// agent tool set were updated — no restart needed.
	ToolToggleApplied
	// ToolToggleRestartRequired: the flag was flipped but the tool could not be
	// built at runtime; the next process start will register it.
	ToolToggleRestartRequired
)

// ToolRestartMessage is the single wording for "this tool needs a restart".
// It is exported so the host (internal/app) can assert the contract in tests
// and so no surface can invent a different (or missing) message.
func ToolRestartMessage(name string) string {
	return fmt.Sprintf("Tool %s could not be instantiated at runtime. Restart Goa to apply the change.", name)
}

// ToolGateBlockedMessage is the wording for a tool whose flag is on but whose
// live gate is closed (generate_image without an image-capable provider). The
// gate belongs to the host, so the host answers through Context.ToolGateReason
// and the surfaces only render it: "restart to apply" would be a lie when the
// real blocker is a missing provider, and the reason is what tells the user what
// to configure.
//
// ok is false when no gate stands in the way (or the tool has no gate).
func ToolGateBlockedMessage(ctx core.Context, name string) (string, bool) {
	reason := ToolGateReasonText(ctx, name)
	if reason == "" {
		return "", false
	}
	return fmt.Sprintf("Tool %s is switched on but cannot be offered: %s", name, reason), true
}

// ToolGateReasonText is the host's reason text for a blocked tool, or "" when
// nothing stands in the way. Surfaces that only show the reason (the /tools
// completion label) use this instead of parsing the full message.
func ToolGateReasonText(ctx core.Context, name string) string {
	if ctx.ToolGateReason == nil {
		return ""
	}
	return ctx.ToolGateReason(name)
}

// ToolToggleMessage returns the user-facing outcome line for a toggle.
func ToolToggleMessage(name string, enabled bool, outcome ToolToggleOutcome) string {
	switch outcome {
	case ToolToggleUnchanged:
		return fmt.Sprintf("Tool %s is already %s.", name, onOffLabel(enabled))
	case ToolToggleRestartRequired:
		return ToolRestartMessage(name)
	default:
		return fmt.Sprintf("Tool %s %s. %s", name, onOffLabel(enabled), restartHint(enabled))
	}
}

// toolSaveError is a failed persistence of a tool's enabled flag. Its Error()
// text stays lowercase (ST1005); ToolToggleErrorText renders the user-facing
// wording, which is the long-standing config-surface one.
type toolSaveError struct{ err error }

func (e *toolSaveError) Error() string { return "failed to save config: " + e.err.Error() }
func (e *toolSaveError) Unwrap() error { return e.err }

// ToolToggleErrorText renders a toggle failure for the user, keeping the
// "Failed to save config: …" wording every config surface has always used.
func ToolToggleErrorText(err error) string {
	var se *toolSaveError
	if errors.As(err, &se) {
		return "Failed to save config: " + se.err.Error()
	}
	return err.Error()
}

// errToolToggleNoConfig is returned when a toggle is attempted without a loaded
// configuration; the caller surfaces it the way the command surface always has
// (as an error), while runtime failures are rendered as output.
var errToolToggleNoConfig = errors.New("configuration not available")

// ApplyToolToggle is THE enable/disable primitive: it flips the config flag,
// persists it, and applies the change to the live registry and the running
// agent's tool set. /config → Tools and /tools:<name>:on|off both call it, so
// they can never drift apart again (bugs.md "Enabling a tool during a session
// does not enable it").
//
// Enabling is idempotent and reconciling: if the flag already says "on" but the
// registry does not hold the tool (a session started without it, a failed
// earlier build), the tool is constructed and registered now instead of
// reporting a no-op. A tool that is already registered is never replaced by a
// second instance.
func ApplyToolToggle(ctx core.Context, name string, enabled bool) (ToolToggleOutcome, error) {
	if ctx.Config == nil {
		return ToolToggleUnchanged, errToolToggleNoConfig
	}
	if ctx.PublishLiveConfigFunc != nil && ctx.LiveConfigSnapshotFunc != nil {
		if snap := ctx.LiveConfigSnapshotFunc(); snap != nil {
			return applyToolTogglePublished(ctx, snap, name, enabled)
		}
	}
	return applyToolToggleBody(ctx, name, enabled)
}

// applyToolTogglePublished applies a toggle against a published immutable
// snapshot without writing to that snapshot. Persistence runs before any live
// or snapshot mutation so a failed save leaves runtime and cfgStore untouched.
// Once persisted, the new immutable snapshot is published BEFORE ApplyToolToggleLive
// so ToolFactory, ToolGateReason and ReconcileAgentDrivenToolsFunc (which read
// liveConfig) observe the new flag; live sync runs on a separate working copy.
// RestartRequired outcomes still keep the flag flipped and saved.
func applyToolTogglePublished(ctx core.Context, snap *config.Config, name string, enabled bool) (ToolToggleOutcome, error) {
	if getToolEnabled(snap, name) == enabled {
		return applyToolToggleAlreadyAligned(ctx, name, enabled)
	}
	if err := persistToolToggle(ctx, name, enabled); err != nil {
		return ToolToggleUnchanged, err
	}
	cand := snap.DeepCopy()
	setToolEnabled(cand, name, enabled)
	pub := cand.DeepCopy()
	ctx.PublishLiveConfigFunc(pub)
	workCtx := ctx
	workCtx.Config = cand
	out, err := ApplyToolToggleLive(workCtx, name, enabled)
	if err != nil {
		ctx.PublishLiveConfigFunc(snap)
		return ToolToggleUnchanged, err
	}
	ctx.PublishLiveConfigFunc(pub)
	return out, nil
}

func applyToolToggleBody(ctx core.Context, name string, enabled bool) (ToolToggleOutcome, error) {
	if getToolEnabled(ctx.Config, name) == enabled {
		return applyToolToggleAlreadyAligned(ctx, name, enabled)
	}
	setToolEnabled(ctx.Config, name, enabled)
	if err := persistToolToggle(ctx, name, enabled); err != nil {
		return ToolToggleUnchanged, err
	}
	return ApplyToolToggleLive(ctx, name, enabled)
}

func applyToolToggleAlreadyAligned(ctx core.Context, name string, enabled bool) (ToolToggleOutcome, error) {
	if isAgentDrivenToggleName(name) && ctx.ReconcileAgentDrivenToolsFunc != nil {
		return ApplyToolToggleLive(ctx, name, enabled)
	}
	if !enabled {
		return ToolToggleUnchanged, nil
	}
	// Reconcile the enable direction only: "the config says on" must imply
	// "the registry holds it", which is exactly the broken invariant.
	return reconcileFamilyTools(ctx, name, true), nil
}

// ApplyToolToggleLive applies a tool enable/disable to the live tool registry
// and the running agent's pushed tool set WITHOUT writing to ConfigSaver (the
// caller persists once: persistToolToggle in ApplyToolToggle, persistConfigSet
// in applyConfigSet, or nothing in an atomic non-persisting sync pass). When
// ctx.Config is non-nil the in-memory enabled flag is aligned with enabled.
// For request_review/delegate_to with ReconcileAgentDrivenToolsFunc wired, live
// application routes through the singleton reconcile hook (respecting session
// agent-driven state and explicit-off overrides) rather than registering a
// divergent factory instance. Returns a non-nil error on invalid input so
// strict config wrappers can detect sync failure.
func ApplyToolToggleLive(ctx core.Context, name string, enabled bool) (ToolToggleOutcome, error) {
	if ctx.Config != nil {
		setToolEnabled(ctx.Config, name, enabled)
	}
	return applyLiveToolToggle(ctx, name, enabled), nil
}

func applyLiveToolToggle(ctx core.Context, name string, enabled bool) ToolToggleOutcome {
	if isAgentDrivenToggleName(name) && ctx.ReconcileAgentDrivenToolsFunc != nil {
		return applyLiveAgentDrivenToggle(ctx, name, enabled)
	}
	if enabled {
		return reconcileFamilyTools(ctx, name, true)
	}
	disableFamilyTools(ctx, name)
	return ToolToggleApplied
}

func isAgentDrivenToggleName(name string) bool {
	return name == "request_review" || name == "delegate_to"
}

func applyLiveAgentDrivenToggle(ctx core.Context, name string, enabled bool) ToolToggleOutcome {
	ctx.ReconcileAgentDrivenToolsFunc(name, enabled)
	if ctx.ToolRegistry == nil {
		return ToolToggleRestartRequired
	}
	cur, ok := ctx.ToolRegistry.Get(name)
	if enabled && (!ok || cur == nil) {
		return ToolToggleRestartRequired
	}
	if g, hasGate := cur.(interface{ IsEnabled() bool }); hasGate && g.IsEnabled() != enabled {
		return ToolToggleRestartRequired
	}
	return ToolToggleApplied
}

func syncToolEnabledGate(tool any, enabled bool) {
	if s, ok := tool.(interface{ SetEnabled(bool) }); ok {
		s.SetEnabled(enabled)
	}
}

// persistToolToggle writes the tool's enabled flag to the project config layer.
// ask_user_question is stored on the inverted clarify_disabled flag, so the
// path/value pair comes from toolSaveKeyValue.
func persistToolToggle(ctx core.Context, name string, enabled bool) error {
	if ctx.ConfigSaver == nil {
		return nil
	}
	path, value := toolSaveKeyValue(name, enabled)
	if err := ctx.ConfigSaver.SaveProjectField(path, value); err != nil {
		return &toolSaveError{err: err}
	}
	return nil
}

// enableRuntimeTool constructs the tool through ctx.ToolFactory, registers it
// and pushes the session-shaped tool set to the running agent. It reports
// ToolToggleRestartRequired when no live instance can exist (no registry, no
// factory, or a factory that cannot build the tool) so the caller can tell the
// user instead of silently reporting a success that the model cannot use.
func enableRuntimeTool(ctx core.Context, name string) ToolToggleOutcome {
	if ctx.ToolRegistry == nil {
		return ToolToggleRestartRequired
	}
	if existing, ok := ctx.ToolRegistry.Get(name); ok {
		// Already live: never build a duplicate instance, just reconcile the
		// pushed set (a toggle must not re-partition the tool set).
		syncToolEnabledGate(existing, true)
		refreshToolRegistry(ctx)
		return ToolToggleApplied
	}
	if ctx.ToolFactory == nil {
		return ToolToggleRestartRequired
	}
	tool, ok := ctx.ToolFactory(name)
	if !ok || tool == nil {
		return ToolToggleRestartRequired
	}
	ctx.ToolRegistry.Register(tool)
	syncToolEnabledGate(tool, true)
	// The model is notified by AgentManager.SetTools (batched toolset-change
	// notice) — no separate injection here.
	refreshToolRegistry(ctx)
	return ToolToggleApplied
}

// familyToolWorst returns the worst of two toggle outcomes so a family enable
// reports restart-required when ANY member could not be built — a partial
// family enabled silently would leave the model calling a member whose
// siblings are missing (bugs.md B51).
func familyToolWorst(a, b ToolToggleOutcome) ToolToggleOutcome {
	if a == ToolToggleRestartRequired || b == ToolToggleRestartRequired {
		return ToolToggleRestartRequired
	}
	return ToolToggleApplied
}

// reconcileFamilyTools enables every member of the configurable tool `name`
// (single tools are their own single-member family). Each member is built
// through the factory and registered unless already live; the pushed agent
// set is refreshed once after the whole family.
func reconcileFamilyTools(ctx core.Context, name string, enabled bool) ToolToggleOutcome {
	members, ok := tools.FamilyMembers(name)
	if !ok {
		// Not configurable: report honestly rather than pretend success.
		return ToolToggleRestartRequired
	}
	outcome := ToolToggleApplied
	for _, member := range members {
		outcome = familyToolWorst(outcome, enableRuntimeTool(ctx, member))
	}
	if enabled {
		refreshToolRegistry(ctx)
	}
	return outcome
}

// disableFamilyTools unregisters every member of the configurable tool
// `name` and pushes the reduced set once. ToolTeardown fires per member so
// host teardown hooks see every removed tool.
func disableFamilyTools(ctx core.Context, name string) {
	members, ok := tools.FamilyMembers(name)
	if !ok {
		return
	}
	for _, member := range members {
		disableRuntimeTool(ctx, member)
	}
}

// disableRuntimeTool unregisters the tool, pushes the new set to the running
// agent and runs the host teardown hook (integrations bound to the tool).
func disableRuntimeTool(ctx core.Context, name string) {
	if ctx.ToolRegistry != nil {
		if t, ok := ctx.ToolRegistry.Get(name); ok {
			syncToolEnabledGate(t, false)
		}
		ctx.ToolRegistry.Unregister(name)
	}
	refreshToolRegistry(ctx)
	if ctx.ToolTeardown != nil {
		ctx.ToolTeardown(name)
	}
}

// refreshToolRegistry pushes the tool set a session would START with to the
// running agent: the host-wired mode-filtered view (core.Context.LiveTools),
// falling back to the raw registry. Pushing the mode-filtered set keeps a
// toggle from advertising tools the active mode disallows.
func refreshToolRegistry(ctx core.Context) {
	if ctx.AgentManager == nil {
		return
	}
	_ = ctx.AgentManager.SetTools(ctx.LiveToolSet())
}

func onOffLabel(enabled bool) string {
	if enabled {
		return "enabled"
	}
	return "disabled"
}

func restartHint(enabled bool) string {
	if enabled {
		return "The tool is now available to the model."
	}
	return "The tool is no longer available to the model."
}

// parseToolOnOff maps an on/off argument to the requested state.
func parseToolOnOff(onOff string) bool {
	return strings.ToLower(onOff) == "on"
}
