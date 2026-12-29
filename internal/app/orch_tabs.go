// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"time"

	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/tui"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

// liveOrchRuntime returns the currently attached orchestration runtime from
// the active-runtime holder (nil when subs or holder is unset). Callers check
// liveness via orchRuntimeRunning.
func liveOrchRuntime(subs *subsystems) *orchestrator.Runtime {
	if subs == nil || subs.orchActive == nil {
		return nil
	}
	return subs.orchActive.Get()
}

// updateOrchInputPrompt sets the input editor's title to reflect the current
// steering target: "steer <role>" for a selected agent, "steer all" for the
// broadcast target, and "" when no run is live (view nil, inactive or finished,
// or active runtime nil / Done() closed). The label is rendered inside
// the editor's bordered title (┨ steer <role> ┠), so it must not end with ":"
// — the colon would collide with the closing ┠ bracket (see
// Editor.SetTitle normalization). Must be called on the command loop (it
// mutates the editor + reads the view).
func (a *App) updateOrchInputPrompt() {
	inp := a.subs.getInput()
	if inp == nil {
		return
	}
	// A pending main-input request owns the editor title; do not clobber it
	// with the steer prompt on every orchestration event. The title is
	// restored by clearMainInputRequestOnLoop.
	if a.pendingInput != nil {
		return
	}
	v := a.subs.agentView
	if v == nil || !v.Active() || v.Finished() || !orchRuntimeRunning(liveOrchRuntime(a.subs)) {
		inp.SetTitle("")
		return
	}
	inp.SetTitle(orchSteerPrompt(v))
}

// orchNow returns the current time (injectable via App.orchChromeNow for tests).
func (a *App) orchNow() time.Time {
	if a.orchChromeNow != nil {
		return a.orchChromeNow()
	}
	return time.Now()
}

// orchChromeRefreshDue reports whether an orchestration event warrants rebuilding
// input prompt/footer chrome. Stats, lifecycle and discrete interaction events
// refresh immediately (token stats are already throttled upstream via
// liveStatsInterval). High-frequency stream chunks only refresh once per
// interval since their last rebuild.
func orchChromeRefreshDue(kind orchpanel.AgentEventKind, isDelta bool, now, last time.Time, interval time.Duration) bool {
	if last.IsZero() {
		return true
	}
	switch kind {
	case orchpanel.EvAgentThinking, orchpanel.EvAgentMessage:
		return now.Sub(last) >= interval
	case orchpanel.EvAgentToolCall:
		return !isDelta || now.Sub(last) >= interval
	default:
		return true
	}
}

// updateOrchChromeForEvent refreshes steer title and footer on stats/lifecycle/
// throttle interval, never on every token chunk. Must run on the command loop.
func (a *App) updateOrchChromeForEvent(ne orchpanel.AgentViewEvent) {
	now := a.orchNow()
	if !orchChromeRefreshDue(ne.Kind, ne.IsDelta, now, a.orchLastChromeBuild, liveStatsInterval) {
		return
	}
	a.orchLastChromeBuild = now
	a.updateOrchInputPrompt()
	a.updateOrchFooterStats()
}

// updateOrchFooterForEvent refreshes footer rows on stats/lifecycle/throttle
// interval (used post-run-finish where title must stay cleared).
func (a *App) updateOrchFooterForEvent(ne orchpanel.AgentViewEvent) {
	now := a.orchNow()
	if !orchChromeRefreshDue(ne.Kind, ne.IsDelta, now, a.orchLastChromeBuild, liveStatsInterval) {
		return
	}
	a.orchLastChromeBuild = now
	a.updateOrchFooterStats()
}

// updateOrchFooterStats writes structured role rows into the footer. Line 1
// keeps location/branch and mode badge; each role row has spinner+label+stats on
// the left and right-aligned (provider) model • level plus per-provider quota.
// Multiple handles for the same role are aggregated into a single row ("minimal
// agents"). At most the last 5 distinct roles are shown so the footer never
// grows unbounded. Clears rows explicitly when no run is active.
func (a *App) updateOrchFooterStats() {
	a.updateOrchFooterStatsWithQuota(false)
}

// updateOrchFooterStatsWithQuota rebuilds footer rows; forceQuota bypasses the
// quota TTL cache (used by explicit plugin segment refresh ticks).
func (a *App) updateOrchFooterStatsWithQuota(forceQuota bool) {
	if a.subs.footer == nil || a.subs.agentView == nil {
		return
	}
	v := a.subs.agentView
	if !v.Active() {
		a.subs.footer.SetOrchestrationRows(nil)
		a.subs.footer.SetData(tui.FooterData{OrchestrationStats: ""})
		return
	}
	aggregated := aggregateByRole(v.Rows())
	if len(aggregated) > 5 {
		aggregated = aggregated[len(aggregated)-5:]
	}
	out := make([]tui.OrchestrationRow, 0, len(aggregated))
	for _, r := range aggregated {
		out = append(out, a.buildOrchFooterRowMode(r, forceQuota))
	}
	a.subs.footer.SetOrchestrationRows(out)
	a.subs.footer.SetData(tui.FooterData{OrchestrationStats: ""})
}

// aggregateByRole groups per-handle rows by role, summing token/cache/tool
// counters and keeping the most active status. The view still tracks rows
// per AgentID; the footer displays one minimal line per role.
func aggregateByRole(rows []orchpanel.AgentEnhancedRow) []orchpanel.AgentEnhancedRow {
	type acc struct {
		row       orchpanel.AgentEnhancedRow
		seenFirst int
	}
	byRole := map[string]*acc{}
	for i, r := range rows {
		a, ok := byRole[r.Role]
		if !ok {
			byRole[r.Role] = &acc{row: r, seenFirst: i}
			continue
		}
		a.row.TokensIn += r.TokensIn
		a.row.TokensOut += r.TokensOut
		a.row.CacheRead += r.CacheRead
		a.row.CacheCreation += r.CacheCreation
		a.row.ToolCalls += r.ToolCalls
		a.row.Turns += r.Turns
		// Upgrade status: running > idle > finished.
		if r.Status == "running" || (r.Status == "idle" && a.row.Status == "finished") {
			a.row.Status = r.Status
		}
		// Keep the latest context estimate when present.
		if r.ContextMax > 0 {
			a.row.ContextEstimate = r.ContextEstimate
			a.row.ContextProjected = r.ContextProjected
			a.row.ContextMax = r.ContextMax
			a.row.ContextAutoMax = r.ContextAutoMax
		}
	}
	out := make([]orchpanel.AgentEnhancedRow, 0, len(byRole))
	seen := map[string]bool{}
	for _, r := range rows {
		if seen[r.Role] {
			continue
		}
		seen[r.Role] = true
		out = append(out, byRole[r.Role].row)
	}
	return out
}

// buildOrchFooterRow converts one aggregated role row into a structured
// OrchestrationRow without any " - " separator or model-side spinner.
func (a *App) buildOrchFooterRow(r orchpanel.AgentEnhancedRow) tui.OrchestrationRow {
	return a.buildOrchFooterRowMode(r, false)
}

func (a *App) buildOrchFooterRowMode(r orchpanel.AgentEnhancedRow, forceQuota bool) tui.OrchestrationRow {
	active := r.Status == "running"
	quota := a.orchQuotaForProvider(r.Provider)
	if forceQuota {
		quota = a.orchQuotaForProviderFresh(r.Provider)
	}
	return tui.OrchestrationRow{
		Label:    roleLabel(r) + ":",
		Stats:    formatFooterStats(orchSessionStats(r)),
		Provider: r.Provider,
		Model:    r.Model,
		Thinking: r.Thinking,
		Quota:    quota,
		Busy:     active,
		Active:   active,
	}
}

func orchSessionStats(r orchpanel.AgentEnhancedRow) sessionStats {
	return sessionStats{
		PromptN:         r.TokensIn,
		PredictedN:      r.TokensOut,
		CacheReadTotal:  r.CacheRead,
		CacheWriteTotal: r.CacheCreation,
		// A role row only has aggregate counters (no per-completion rate),
		// so its cache-hit figure rides the LastCacheHit slot — the sole
		// CH display in the footer since the cumulative CH was removed.
		LastCacheHit:     cacheHitTrendFromTotals(r.CacheRead, r.CacheCreation, r.TokensIn),
		ToolCalls:        r.ToolCalls,
		ContextEstimate:  r.ContextEstimate,
		ContextProjected: r.ContextProjected,
		ContextMax:       r.ContextMax,
	}
}

// roleLabel returns a human-readable, title-cased label for the row's role.
func roleLabel(r orchpanel.AgentEnhancedRow) string {
	label := strings.TrimSpace(r.Role)
	if label == "" {
		label = strings.TrimSpace(r.Label)
	}
	if label == "" {
		label = r.AgentID
	}
	if label == "" {
		label = "?"
	}
	return titleFirst(label)
}

// titleFirst uppercases the first ASCII letter of s for readable role labels
// ("orchestrator" -> "Orchestrator"). Non-ASCII and already-uppercase inputs
// are returned unchanged.
func titleFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	if r[0] >= 'a' && r[0] <= 'z' {
		r[0] = r[0] - 'a' + 'A'
	}
	return string(r)
}

// orchSteerPrompt returns the prompt label for the current steering target.
// The label is used verbatim as the editor title and must not carry a trailing
// colon.
func orchSteerPrompt(v *orchpanel.MultiAgentView) string {
	if id := v.SteerTarget(); id != "" {
		return "steer " + orchRoleLabel(v, id)
	}
	return "steer all"
}

// orchRoleLabel returns the human-readable role for an agent id (falls back to
// the id when the role is unknown).
func orchRoleLabel(v *orchpanel.MultiAgentView, id string) string {
	if l := v.LogFor(id); l != nil && l.Role != "" {
		return l.Role
	}
	return id
}

// openSteerTargetSelector opens the steering target picker overlay. It lists
// the run's targets ("all", orchestrator, each agent) as a numbered menu and
// lets the user jump by number, navigate with arrows, and confirm with enter
// (esc cancels). No-op when no run is active. Invoked from ctrl+x.
func (a *App) openSteerTargetSelector() {
	v := a.subs.agentView
	if v == nil || !v.Active() {
		return
	}
	engine := a.subs.tuiEngine
	if engine == nil {
		return
	}
	picker := orchpanel.NewSteerTargetPicker(v)
	handle := engine.ShowOverlay(picker, tui.OverlayOptions{CaptureInput: true})
	picker.SetCloseFunc(func() { handle.Hide() })
	picker.SetPickFunc(func(target string) {
		if target != "" {
			v.SetSteerTarget(target)
			a.updateOrchInputPrompt()
		}
	})
}

// openAgentTabSelector is the legacy name for the picker overlay; ctrl+x now
// opens the steering target selector instead of a tab switcher.
func (a *App) openAgentTabSelector() {
	a.openSteerTargetSelector()
}

// selectAgentTab is a legacy no-op kept so the /orchestrate:tab command does
// not crash. Tab switching was removed; the chat is always visible.
func (a *App) selectAgentTab(sel string) bool {
	v := a.subs.agentView
	if v == nil || !v.Active() {
		return false
	}
	return v.SelectByKey(sel)
}

func (a *App) orchSelectTabLabel(key string) (string, bool) {
	if !a.selectAgentTab(key) {
		return "", false
	}
	if tab, ok := a.subs.agentView.ActiveTab(); ok {
		return tab.Label, true
	}
	return "", true
}

// wireOrchCommandCallbacks connects the /orchestrate command's host callbacks.
// Called once during TUI assembly; safe to call before any run is active (the
// callbacks no-op then).
func (a *App) wireOrchCommandCallbacks() {
	if cmd := a.subs.orchCmd; cmd != nil {
		cmd.SelectAgentTab = a.orchSelectTabLabel
	}
}
