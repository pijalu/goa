// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/multiagent"
)

const setupWizardTTYMessage = "The terminal setup wizard requires an interactive TTY. Use /config or /provider commands here, or run 'goa config' / 'goa' interactively in a terminal."

const forbiddenChatCommandMessage = "quit and exit commands are not allowed from chat"

// --- RunCommand ---

func (ca *chatActions) RunCommand(ctx context.Context, req chat.CommandRequest) error {
	if ca == nil || ca.app == nil || ca.app.subs == nil {
		return chat.NewActionError("session_ended", "no active session")
	}
	callerClientID := chat.BrokerCallerFromContext(ctx).ClientID
	return ca.runOnLoop(ctx, 2*time.Second, func() error {
		return ca.runCommandOnLoop(ctx, req, callerClientID)
	})
}

func (ca *chatActions) runCommandOnLoop(ctx context.Context, req chat.CommandRequest, callerClientID string) error {
	full, msg := composeChatCommandInput(req)
	if msg != "" {
		return chat.NewActionError("invalid_command", msg)
	}
	subs := ca.app.subs
	if subs.cmdRouter == nil {
		return chat.NewActionError("invalid_command", "command router unavailable")
	}
	result := subs.cmdRouter.Parse(full)
	if result == nil || result.Command == nil {
		return chat.NewActionError("invalid_command", "unknown command")
	}
	if msg := forbiddenChatCommandName(result.Command.Name()); msg != "" {
		return chat.NewActionError("invalid_command", msg)
	}
	if ca.app.isCommandBusy() {
		return chat.NewActionError("command_busy", "Another command is already running")
	}
	ca.app.withOriginClientID(callerClientID, func() {
		ca.app.executeParsedSlashCommand(result, full)
	})
	chat.SetActionResult(ctx, map[string]any{"accepted": true})
	return nil
}

func composeChatCommandInput(req chat.CommandRequest) (string, string) {
	head := strings.TrimSpace(req.Command)
	if !strings.HasPrefix(head, "/") || len(head) <= 1 {
		return "", "command must start with /"
	}
	if msg := forbiddenChatCommandHead(head); msg != "" {
		return "", msg
	}
	full := head
	if args := strings.TrimSpace(req.Args); args != "" {
		full += " " + args
	}
	return full, ""
}

func forbiddenChatCommandHead(head string) string {
	body := strings.TrimPrefix(strings.TrimSpace(head), "/")
	// Isolate the command token (stop at first colon or whitespace).
	end := len(body)
	for i, r := range body {
		if r == ':' || r == ' ' || r == '\t' {
			end = i
			break
		}
	}
	return forbiddenChatCommandName(strings.ToLower(body[:end]))
}

func forbiddenChatCommandName(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "quit", "exit":
		return forbiddenChatCommandMessage
	case "setup":
		return setupWizardTTYMessage
	default:
		return ""
	}
}

// --- SelectModel ---

func (ca *chatActions) SelectModel(ctx context.Context, req chat.ModelSelectRequest) error {
	providerID := strings.TrimSpace(req.Provider)
	modelID := strings.TrimSpace(req.Model)
	if modelID == "" {
		return chat.NewActionError("invalid_option", "model is required")
	}
	if ca == nil || ca.app == nil || ca.app.subs == nil {
		return chat.NewActionError("session_ended", "no active session")
	}
	return ca.runOnLoop(ctx, 5*time.Second, func() error {
		return ca.selectModelOnLoop(ctx, providerID, modelID)
	})
}

func (ca *chatActions) selectModelOnLoop(ctx context.Context, providerID, modelID string) error {
	if ca.app.isCommandBusy() {
		return chat.NewActionError("command_busy", "Another command is already running")
	}
	subs := ca.app.subs
	cmdCtx := coreContextForCommand(subs, ca.app)
	err := commands.SwitchModel(cmdCtx, providerID, modelID)
	if err != nil {
		return mapModelSwitchError(err)
	}
	mv := modelViewForApp(subs)
	ca.emitModelChangedOnLoop(mv)
	ca.app.applyThinkingLevelToUI(thinkingLevelForApp(subs))
	chat.SetActionResult(ctx, map[string]any{"model": mv.Model, "provider": mv.Provider})
	return nil
}

func mapModelSwitchError(err error) error {
	if errors.Is(err, commands.ErrUnknownProvider) || errors.Is(err, commands.ErrUnknownModel) {
		return chat.NewActionError("invalid_option", "unknown provider or model")
	}
	return chat.NewActionError("model_switch_failed", "could not switch model")
}

func thinkingLevelForApp(subs *subsystems) string {
	if subs == nil || subs.agentMgr == nil {
		return ""
	}
	return subs.agentMgr.GetThinkingLevel()
}

func (ca *chatActions) emitModelChangedOnLoop(mv chat.ModelView) {
	var subs *subsystems
	if ca.app != nil {
		subs = ca.app.subs
	}
	avail := availableModelsForApp(subs)
	if ca.tap != nil {
		ca.tap.lastModel = mv
		ca.tap.lastAvailableModels = avail
	}
	if ca.proj == nil {
		return
	}
	ca.proj.Emit([]chat.Op{{
		Op:   chat.OpModelChanged,
		Data: mustRawJSON(modelChangedOpData(mv, avail)),
	}})
}

// --- SetThinking ---

func (ca *chatActions) SetThinking(ctx context.Context, req chat.ThinkingRequest) error {
	level := strings.TrimSpace(req.Level)
	if !isValidChatThinkingLevel(level) {
		return chat.NewActionError("invalid_thinking_level", "unsupported thinking level")
	}
	if ca == nil || ca.app == nil || ca.app.subs == nil {
		return chat.NewActionError("session_ended", "no active session")
	}
	return ca.runOnLoop(ctx, 2*time.Second, func() error {
		return ca.setThinkingOnLoop(ctx, level)
	})
}

func isValidChatThinkingLevel(level string) bool {
	if !internal.IsValidThinkingLevel(level) {
		return false
	}
	return slices.Contains(thinkingLevelsStrings(), level)
}

func (ca *chatActions) setThinkingOnLoop(ctx context.Context, level string) error {
	subs := ca.app.subs
	if subs.agentMgr == nil {
		return chat.NewActionError("session_ended", "no active session")
	}
	cmdCtx := coreContextForCommand(subs, ca.app)
	if err := commands.ApplyThinkingLevel(cmdCtx, level); err != nil {
		return chat.NewActionError("internal_error", "could not save thinking level")
	}
	got := subs.agentMgr.GetThinkingLevel()
	if got == "" {
		got = level
	}
	if ca.tap != nil {
		ca.tap.lastStatus.ThinkingLevel = got
	}
	if ca.proj != nil {
		ca.proj.Emit([]chat.Op{{
			Op:   chat.OpStatusChanged,
			Data: mustRawJSON(chat.StatusPatch{ThinkingLevel: ptrTo(got)}),
		}})
	}
	chat.SetActionResult(ctx, map[string]any{"thinking_level": got})
	return nil
}

// --- SetMode ---

func (ca *chatActions) SetMode(ctx context.Context, req chat.ModeRequest) error {
	if ca == nil || ca.app == nil || ca.app.subs == nil {
		return chat.NewActionError("session_ended", "no active session")
	}
	wireReqMode := strings.TrimSpace(req.Mode)
	major, wireMode, ok := resolveChatMajorMode(wireReqMode)
	if !ok {
		// Metadata majors (prompts/mode/*.md, e.g. coding-posture) are valid
		// personas too: the WebUI persona select offers the same set the TUI
		// status bar renders. Wire mode stays "normal" — the wire's plan/
		// auto/orchestrator labels have no meaning for metadata majors.
		if ca.registryMajor(wireReqMode) != "" {
			major, wireMode, ok = internal.MajorMode(ca.registryMajor(wireReqMode)), "normal", true
		}
	}
	if !ok {
		return chat.NewActionError("invalid_mode", "unsupported mode")
	}
	autReq := strings.TrimSpace(req.Autonomy)
	var aut internal.AutonomyLevel
	if autReq != "" {
		var okAut bool
		aut, okAut = resolveChatAutonomy(autReq)
		if !okAut {
			return chat.NewActionError("invalid_mode", "unsupported autonomy")
		}
	}
	return ca.runOnLoop(ctx, 2*time.Second, func() error {
		return ca.setModeOnLoop(ctx, major, wireMode, aut, autReq != "")
	})
}

func resolveChatMajorMode(raw string) (internal.MajorMode, string, bool) {
	switch raw {
	case "normal", "coder":
		return internal.MajorCoder, "normal", true
	case "plan", "planner":
		return internal.MajorPlanner, "plan", true
	case "reviewer":
		return internal.MajorReviewer, "normal", true
	case "auto":
		return internal.MajorCoder, "auto", true
	case "orchestrator":
		return internal.MajorMode("orchestrator"), "orchestrator", true
	default:
		return "", "", false
	}
}

func resolveChatAutonomy(raw string) (internal.AutonomyLevel, bool) {
	switch raw {
	case "manual", "confirm", "ask":
		return internal.AutonomyConfirm, true
	case "supervised", "solo":
		return internal.AutonomySolo, true
	case "review":
		return internal.AutonomyReview, true
	case "autonomous", "auto", "yolo":
		return internal.AutonomyYolo, true
	default:
		return "", false
	}
}

func (ca *chatActions) setModeOnLoop(ctx context.Context, major internal.MajorMode, wireMode string, aut internal.AutonomyLevel, hasAut bool) error {
	am := ca.app.subs.agentMgr
	if am == nil {
		return chat.NewActionError("session_ended", "no active session")
	}
	ms := am.CurrentMode()
	ms.Major = major
	if hasAut {
		ms.Autonomy = aut
	}
	if ms.Autonomy == "" {
		ms.Autonomy = config.DefaultAutonomyForMajor(major)
	}
	applied := am.SetSessionMode(ms)
	autoW := autonomyWireFromLevel(string(applied.Autonomy))
	ca.emitModeChangedOnLoop(wireMode, autoW)
	chat.SetActionResult(ctx, map[string]any{"mode": wireMode, "autonomy": autoW})
	return nil
}

func (ca *chatActions) emitModeChangedOnLoop(modeW, autoW string) {
	if ca.tap != nil {
		ca.tap.lastMode = modeW
		ca.tap.lastAutonomy = autoW
	}
	if ca.proj != nil {
		ca.proj.Emit([]chat.Op{
			{Op: chat.OpModeChanged, Data: mustRawJSON(map[string]any{"mode": modeW, "autonomy": autoW})},
			// status.changed carries major/autonomy_level (TUI wording) plus
			// the refreshed usage figures for the WebUI status block.
			{Op: chat.OpStatusChanged, Data: mustRawJSON(statusViewToPatch(buildStatusView(ca.app)))},
		})
	}
}

// --- CancelOrchestration ---

func (ca *chatActions) CancelOrchestration(ctx context.Context, req chat.OrchestrationCancelRequest) error {
	if ca == nil || ca.app == nil || ca.app.subs == nil {
		return chat.NewActionError("session_ended", "no active session")
	}
	runID := strings.TrimSpace(req.RunID)
	return ca.runOnLoop(ctx, 2*time.Second, func() error {
		cancelledID, ok := ca.cancelOrchestrationOnLoop(runID)
		if !ok {
			return chat.NewActionError("not_found", "orchestration run is not active")
		}
		chat.SetActionResult(ctx, map[string]any{"cancelled": true, "run_id": cancelledID})
		return nil
	})
}

func (ca *chatActions) cancelOrchestrationOnLoop(runID string) (string, bool) {
	subs := ca.app.subs
	if fg := subs.foregroundOrch; fg != nil && fg.Running() {
		if pipeID := foregroundPipelineID(fg.ActivePipeline()); matchesForegroundRun(runID, pipeID) {
			fg.Cancel()
			if runID != "" && runID != "foreground" {
				return runID, true
			}
			return "foreground", true
		}
	}
	if rt := liveOrchRuntime(subs); orchRuntimeRunning(rt) {
		rid := rt.RunID()
		if runID == rid || (runID == "foreground" && (subs.foregroundOrch == nil || !subs.foregroundOrch.Running())) {
			rt.Cancel()
			rt.ClearSteering()
			return rid, true
		}
	}
	return "", false
}

func foregroundPipelineID(p *multiagent.Pipeline) string {
	if p == nil {
		return ""
	}
	return p.ID
}

func matchesForegroundRun(runID, pipeID string) bool {
	if runID == "" || runID == "foreground" {
		return true
	}
	return pipeID != "" && runID == pipeID
}

// --- InvokePluginHotkey ---

func (ca *chatActions) InvokePluginHotkey(ctx context.Context, req chat.PluginHotkeyRequest) error {
	if ca == nil || ca.app == nil || ca.app.subs == nil {
		return chat.NewActionError("session_ended", "no active session")
	}
	key := req.KeyName
	return ca.runOnLoop(ctx, 2*time.Second, func() error {
		engine := ca.app.subs.tuiEngine
		if engine == nil || !slices.Contains(engine.PluginHotkeyNames(), key) {
			return chat.NewActionError("unknown_hotkey", "unknown plugin hotkey")
		}
		if !engine.InvokePluginHotkey(key) {
			return chat.NewActionError("unknown_hotkey", "unknown plugin hotkey")
		}
		if ca.proj != nil {
			ca.proj.SetPluginHotkeys(engine.PluginHotkeyNames())
		}
		chat.SetActionResult(ctx, map[string]any{"invoked": key})
		return nil
	})
}
