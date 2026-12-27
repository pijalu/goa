// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"strings"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tools"
)

// --- Read side: authoritative catalogue projection ---

// toolCatalogContextForApp builds the minimal core.Context the catalog read
// needs: the live config (switches), the live tool registry (availability) and
// the host gate hook (generate_image). It deliberately does NOT build the full
// slash-command context: the tap projects this list on every flush, and the
// catalog read must stay a cheap, side-effect-free query.
func toolCatalogContextForApp(subs *subsystems) core.Context {
	cfg := &config.Config{}
	if live := subs.liveConfig(); live != nil {
		cfg = live
	}
	return core.Context{
		Config:         cfg,
		ToolRegistry:   toolRegistryFor(subs),
		ToolGateReason: makeToolGateReason(subs),
	}
}

// toolOptionsForApp projects the shared configurable-tool catalog into the chat
// DTO. Every surface (webui Tools palette, /config → Tools, /tools) reads the
// same core/commands.ConfigurableToolStates, so a rule can never drift between
// them. Must run on commandLoop.
func toolOptionsForApp(subs *subsystems) []chat.ToolOption {
	if subs == nil {
		return []chat.ToolOption{}
	}
	states := commands.ConfigurableToolStates(toolCatalogContextForApp(subs))
	out := make([]chat.ToolOption, 0, len(states))
	for _, st := range states {
		out = append(out, chat.ToolOption{
			Name:            st.Name,
			Label:           toolLabel(st.Name),
			Description:     st.Description,
			Enabled:         st.Enabled,
			Available:       st.Available,
			GateReason:      st.GateReason,
			RestartRequired: st.RestartRequired,
		})
	}
	return chat.NormalizeToolOptions(out)
}

// toolLabelAcronyms keeps product spelling (LSP, MCP, SSH, BG, Goa) intact when
// a tool name is humanized for display.
var toolLabelAcronyms = map[string]string{
	"bg":  "BG",
	"goa": "Goa",
	"lsp": "LSP",
	"mcp": "MCP",
	"ssh": "SSH",
}

// toolLabel humanizes a configurable tool name: "ask_user_question" becomes
// "Ask User Question".
func toolLabel(name string) string {
	words := strings.Split(name, "_")
	for i, w := range words {
		if w == "" {
			continue
		}
		if up, ok := toolLabelAcronyms[w]; ok {
			words[i] = up
			continue
		}
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// --- Write side: tool.set ---

// SetTool applies a tool enable/disable request on commandLoop through the
// shared core/commands.ApplyToolToggle primitive (never a raw /tools:<name>:on
// command string), then projects and emits the complete authoritative catalogue.
//
// Validation happens before the loop hop so a malformed request never schedules
// work: the name must be a configurable tool from the canonical catalog (an
// arbitrary registry name such as "read" or "bash" is rejected) and enabled must
// be present.
func (ca *chatActions) SetTool(ctx context.Context, req chat.ToolSetRequest) error {
	if ca == nil || ca.app == nil || ca.app.subs == nil {
		return chat.NewActionError("session_ended", "no active session")
	}
	if _, ok := tools.ConfigurableToolByName(req.Name); !ok {
		return chat.NewActionError("validation_error", "unknown tool")
	}
	if req.Enabled == nil {
		return chat.NewActionError("validation_error", "enabled is required")
	}
	enabled := *req.Enabled
	callerClientID := chat.BrokerCallerFromContext(ctx).ClientID
	return ca.runOnLoop(ctx, 5*time.Second, func() error {
		return ca.setToolOnLoop(ctx, req.Name, enabled, callerClientID)
	})
}

func (ca *chatActions) setToolOnLoop(ctx context.Context, name string, enabled bool, callerClientID string) error {
	subs := ca.app.subs
	var (
		cmdCtx    core.Context
		outcome   commands.ToolToggleOutcome
		toggleErr error
	)
	// Origin client id rides on the command context so anything the primitive
	// touches (config publish, prompts) is attributed to the requesting client.
	ca.app.withOriginClientID(callerClientID, func() {
		cmdCtx = coreContextForCommand(subs, ca.app)
		outcome, toggleErr = commands.ApplyToolToggle(cmdCtx, name, enabled)
	})
	if toggleErr != nil {
		return chat.NewActionError("internal_error", commands.ToolToggleErrorText(toggleErr))
	}
	opts := toolOptionsForApp(subs)
	ca.emitToolsChangedOnLoop(opts)
	chat.SetActionResult(ctx, toolSetResult(cmdCtx, name, enabled, outcome, opts))
	return nil
}

// emitToolsChangedOnLoop publishes the complete catalogue once. The tap's
// mirrored baseline is updated in the same critical section so the next flush
// does not repeat the same list.
func (ca *chatActions) emitToolsChangedOnLoop(opts []chat.ToolOption) {
	if ca.tap != nil {
		ca.tap.lastTools = opts
	}
	if ca.proj == nil {
		return
	}
	ca.proj.Emit([]chat.Op{{
		Op:   chat.OpToolsChanged,
		Data: mustRawJSON(map[string]any{"tools": opts}),
	}})
}

// toolSetResult builds the tool.set ack payload: the post-toggle row facts
// (enabled/available/gate_reason) plus a wire outcome and the same wording the
// TUI surfaces use, so a gate-blocked toggle is never described as a plain
// success nor sent looking for a restart that would not help.
func toolSetResult(ctx core.Context, name string, enabled bool, outcome commands.ToolToggleOutcome, opts []chat.ToolOption) map[string]any {
	res := map[string]any{
		"name":      name,
		"enabled":   enabled,
		"available": false,
		"outcome":   toolOutcomeWire(outcome),
		"message":   commands.ToolToggleMessage(name, enabled, outcome),
	}
	for _, opt := range opts {
		if opt.Name != name {
			continue
		}
		res["enabled"] = opt.Enabled
		res["available"] = opt.Available
		if opt.GateReason != "" {
			res["gate_reason"] = opt.GateReason
		}
		break
	}
	if enabled && outcome == commands.ToolToggleRestartRequired {
		if msg, blocked := commands.ToolGateBlockedMessage(ctx, name); blocked {
			// The switch landed; the gate — not a restart — is what keeps the
			// tool out of the model's toolset, so the change is applied.
			res["outcome"] = "applied"
			res["message"] = msg
		}
	}
	return res
}

// toolOutcomeWire maps the internal toggle outcome onto the three wire values
// tool.set reports (unchanged | applied | restart_required).
func toolOutcomeWire(outcome commands.ToolToggleOutcome) string {
	switch outcome {
	case commands.ToolToggleUnchanged:
		return "unchanged"
	case commands.ToolToggleRestartRequired:
		return "restart_required"
	default:
		return "applied"
	}
}
