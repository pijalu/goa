// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/tools"
)

// ToolState is one row of the authoritative configurable-tool read model: what
// the user configured (Enabled), what the live session actually offers
// (Available), and — when those disagree — why.
//
// It exists so every surface that shows a tool inventory (the webui Tools
// palette, /config → Tools, /tools) renders the SAME state. The rules live
// here once: getToolEnabled resolves the flag (inverted clarify_disabled,
// section switches like tools.image_generation.enabled, catalog Defaults), the
// registry answers whether the family is registered, and the host answers the
// live gate through Context.ToolGateReason.
type ToolState struct {
	Name        string
	Description string
	// Enabled is the configured on/off switch, never the live registry state.
	Enabled bool
	// Available reports whether the live registry currently holds every member
	// of the tool (or family). It is false with no registry at all.
	Available bool
	// GateReason is the host's reason text when an enabled tool cannot be
	// offered for a reason a restart cannot fix (generate_image without an
	// image-capable provider). Empty when nothing stands in the way.
	GateReason string
	// RestartRequired marks an enabled tool the live runtime cannot build and
	// no gate explains: the flag is on, the tool is absent, and only a restart
	// will register it. A gated tool is never "restart required" — the gate
	// reason tells the user what to configure instead.
	RestartRequired bool
}

// ConfigurableToolStates returns the catalog in canonical catalog order
// (tools.ConfigurableTools), one row per configurable tool. It is a pure read:
// nothing is persisted, no tool is constructed, and no registry is mutated.
func ConfigurableToolStates(ctx core.Context) []ToolState {
	entries := tools.ConfigurableTools()
	out := make([]ToolState, 0, len(entries))
	for _, ct := range entries {
		out = append(out, configurableToolState(ctx, ct))
	}
	return out
}

// configurableToolState resolves one catalog entry against ctx: the configured
// switch, the live gate (consulted only while the switch is on — a disabled tool
// has no gate to explain), and live registry availability.
func configurableToolState(ctx core.Context, ct tools.ConfigurableTool) ToolState {
	enabled := getToolEnabled(ctx.Config, ct.Name)
	gate := ""
	if enabled {
		gate = ToolGateReasonText(ctx, ct.Name)
	}
	available := toolFamilyRegistered(ctx.ToolRegistry, ct.MembersOrSelf())
	return ToolState{
		Name:            ct.Name,
		Description:     ct.Description,
		Enabled:         enabled,
		Available:       available,
		GateReason:      gate,
		RestartRequired: enabled && !available && gate == "",
	}
}

// toolFamilyRegistered reports whether every member of a configurable tool is
// registered right now. A family is all-or-nothing (one flag gates every
// member), so a partial family is reported unavailable instead of advertising a
// half-working tool.
func toolFamilyRegistered(reg core.ToolRegistry, members []string) bool {
	if reg == nil || len(members) == 0 {
		return false
	}
	for _, name := range members {
		tool, ok := reg.Get(name)
		if !ok || tool == nil {
			return false
		}
	}
	return true
}
