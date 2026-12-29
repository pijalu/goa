// SPDX-License-Identifier: GPL-3.0-or-later
package commands

import (
	"fmt"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/tools"
	"github.com/pijalu/goa/tui"
)

func (c *configMenu) settingBash() {
	c.current = c.settingBash
	cfg := c.ctx.Config
	// B56: sticky picker — Enter toggles in place, Escape closes ("", false).
	c.ctx.SelectOptionSticky("Bash settings:", []tui.SelectorItem{{Value: "warn_file_edits", Label: "Warn on shell file edits", Description: boolLabel(warnFileEditsOn(cfg))}}, "", func(s string, ok bool) {
		if !ok || s != "warn_file_edits" {
			c.back()
			return
		}
		c.toggleWarnFileEdits()
	})
}
func (c *configMenu) toggleWarnFileEdits() {
	v := "true"
	if warnFileEditsOn(c.ctx.Config) {
		v = "false"
	}
	c.applySet("tools.bash.warn_file_edits", v)
	// B56: stay in the SAME picker — refresh the flipped row in place so the
	// screen does not rebuild and the selection never jumps.
	c.ctx.UpdateSelectorItems([]tui.SelectorItem{{Value: "warn_file_edits", Label: "Warn on shell file edits", Description: boolLabel(warnFileEditsOn(c.ctx.Config))}})
}
func (c *configMenu) settingToolsMenu() {
	c.current = c.settingToolsMenu
	cfg := c.ctx.Config
	items := []tui.SelectorItem{
		// B56: navigation row — picking it opens another picker, so it must
		// close this sticky one (sticky pickers stay open by default).
		{Value: "enabled_tools", Label: "Enabled/disabled tools", Description: toolsEnabledLabel(cfg), CloseOnSelect: true},
		{Value: "tool_call_fixing", Label: "Tool call fixing", Description: boolLabel(cfg.Execution.AutoHealToolCalls)},
		{Value: "strip_ansi", Label: "Strip ANSI from tool output", Description: boolLabel(cfg.Tools.StripANSIEnabled())},
	}
	// B56: sticky picker — the toggle row flips in place, the navigation row
	// opens the tools picker, Escape closes.
	c.ctx.SelectOptionSticky("Tools settings:", items, "", func(s string, ok bool) {
		if !ok {
			c.back()
			return
		}
		switch s {
		case "enabled_tools":
			c.open(c.settingTools)
		case "tool_call_fixing":
			v := "true"
			if cfg.Execution.AutoHealToolCalls {
				v = "false"
			}
			c.applySet("execution.auto_heal_tool_calls", v)
			refreshToolSettingsItems(c)
			return
		case "strip_ansi":
			v := "true"
			if cfg.Tools.StripANSIEnabled() {
				v = "false"
			}
			c.applySet("tools.strip_ansi", v)
			refreshToolSettingsItems(c)
			return
		}
	})
}

// refreshToolSettingsItems updates the sticky Tools picker in place so the
// toggled row shows its new value without rebuilding the overlay.
func refreshToolSettingsItems(c *configMenu) {
	cfg := c.ctx.Config
	c.ctx.UpdateSelectorItems([]tui.SelectorItem{
		{Value: "enabled_tools", Label: "Enabled/disabled tools", Description: toolsEnabledLabel(cfg), CloseOnSelect: true},
		{Value: "tool_call_fixing", Label: "Tool call fixing", Description: boolLabel(cfg.Execution.AutoHealToolCalls)},
		{Value: "strip_ansi", Label: "Strip ANSI from tool output", Description: boolLabel(cfg.Tools.StripANSIEnabled())},
	})
}

func (c *configMenu) settingTools() {
	c.current = c.settingTools
	// B56: sticky picker — Enter flips the highlighted tool and the handler
	// refreshes the same overlay in place; Escape closes (onSelected "").
	c.ctx.SelectOptionSticky("Toggle optional tools:", buildToolItems(liveMenuViewContext(c.ctx)), "", c.toolToggleHandler)
}

func buildToolItems(ctx core.Context) []tui.SelectorItem {
	entries := tools.ConfigurableTools()
	out := make([]tui.SelectorItem, len(entries))
	for i, t := range entries {
		out[i] = tui.SelectorItem{Value: t.Name, Label: t.Name, Description: toolItemDescription(ctx, t)}
	}
	return out
}

// toolItemDescription renders one /config → Tools row: the on/off state, and — for
// a tool whose registration is gated by something other than its flag — why it is
// still not offered. Without the second half the row would claim a tool is on
// while the model cannot see it.
func toolItemDescription(ctx core.Context, t tools.ConfigurableTool) string {
	if !getToolEnabled(ctx.Config, t.Name) {
		return boolLabel(false)
	}
	if reason := ToolGateReasonText(ctx, t.Name); reason != "" {
		return boolLabel(true) + " · blocked: " + reason
	}
	return boolLabel(true)
}

// toolToggleHandler is the /config → Tools entry point of the shared
// enable/disable primitive: it delegates to ApplyToolToggle so this menu and
// /tools:<name>:on|off can never disagree (bugs.md "Enabling a tool during a
// session does not enable it"). A tool that cannot be built at runtime is
// reported explicitly — never a silent no-op.
func (c *configMenu) toolToggleHandler(s string, ok bool) {
	if !ok || !isConfigurableTool(s) {
		c.back()
		return
	}
	viewCtx := liveMenuViewContext(c.ctx)
	next := !getToolEnabled(viewCtx.Config, s)
	outcome, err := ApplyToolToggle(viewCtx, s, next)
	c.reportToolToggle(s, next, outcome, err)
	// B56: stay in the SAME picker — refresh the flipped row in place so the
	// screen does not rebuild and the selection never jumps.
	afterCtx := liveMenuViewContext(c.ctx)
	c.ctx.UpdateSelectorItems(buildToolItems(afterCtx))
}

// liveMenuViewContext returns ctx pointed at the current published snapshot
// when the host manages immutable snapshots, so an open menu never renders or
// toggles from a stale pre-transaction Config pointer.
func liveMenuViewContext(ctx core.Context) core.Context {
	if ctx.LiveConfigSnapshotFunc != nil {
		if snap := ctx.LiveConfigSnapshotFunc(); snap != nil {
			ctx.Config = snap
		}
	}
	return ctx
}

// reportToolToggle renders ApplyToolToggle's outcome with the ONE wording every
// surface uses. The config pages and /tools both call it, so a toggle can never
// be described two ways.
func (c *configMenu) reportToolToggle(name string, next bool, outcome ToolToggleOutcome, err error) {
	switch {
	case err != nil:
		c.flash(ToolToggleErrorText(err))
	case outcome == ToolToggleRestartRequired:
		// Durable as well as transient: a toast alone is easy to miss, and the
		// user must know the change only lands after a restart. When a live gate is
		// the real blocker, say that instead of sending them to restart.
		msg := ToolRestartMessage(name)
		if blocked, isBlocked := ToolGateBlockedMessage(c.ctx, name); isBlocked {
			msg = blocked
		}
		c.ctx.WriteSystem(msg+"\n", false)
		c.flash(msg)
	case outcome == ToolToggleUnchanged:
		c.flash(fmt.Sprintf("Tool %s is already %s", name, onOffLabel(next)))
	default:
		c.flash(fmt.Sprintf("Tool %s %s", name, onOffLabel(next)))
	}
}

// toggleNextLabel names the state a toggle lands on (used by the MCP row).
func toggleNextLabel(v bool) string {
	if v {
		return "off"
	}
	return "on"
}
func toolsEnabledLabel(c *config.Config) string {
	on := 0
	for _, n := range tools.ConfigurableToolNames() {
		if getToolEnabled(c, n) {
			on++
		}
	}
	return fmt.Sprintf("%d/%d enabled", on, len(tools.ConfigurableToolNames()))
}
