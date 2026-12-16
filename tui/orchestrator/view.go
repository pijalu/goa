// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"fmt"
	"strconv"
)

// AgentTabKind classifies a tab in the multi-agent view.
type AgentTabKind int

const (
	// TabConversation is the default chat-visible tab. Selecting it hides the
	// stats panel and lets the normal chat viewport render the orchestrator
	// conversation via agent-scoped streaming blocks.
	TabConversation AgentTabKind = iota
	// TabStats is the aggregate stats table tab (always present).
	TabStats
	// TabAgent is a per-agent filter tab. Selecting it keeps the chat visible
	// but filters it to that one agent's blocks (thinking/content/tool),
	// restoring the per-agent view without duplicating streaming widgets.
	TabAgent
)

// AgentTab is one selectable tab. Agent tabs are keyed by AgentID but labeled
// by Role (stable, human-readable). Stats/All use fixed keys ("stats"/"all").
type AgentTab struct {
	Key   string
	Label string
	Kind  AgentTabKind
}

// AgentEnhancedRow is one stats-table row carrying the full column set
// requested by the tabbed-run UI: provider/model/thinking plus cache-hit.
// Label is the display name (role, disambiguated when a role recurs).
type AgentEnhancedRow struct {
	AgentID          string
	Role             string
	Label            string
	Provider         string
	Model            string
	Thinking         string
	Status           string
	Turns            int
	TokensIn         int
	TokensOut        int
	CacheRead        int
	CacheCreation    int // Anthropic-style cache_creation_input_tokens (writes)
	ToolCalls        int
	ContextEstimate  int
	ContextProjected int
	ContextMax       int
	ContextAutoMax   bool
}

// AgentLogLineKind classifies a transcript line for faint-vs-normal styling.
type AgentLogLineKind int

const (
	// LogContent is normal streamed assistant text.
	LogContent AgentLogLineKind = iota
	// LogThinking is reasoning text (rendered faint).
	LogThinking
	// LogMarker is a non-content annotation ([steer]/[finished]).
	LogMarker
)

// AgentLogLine is one line of an agent's transcript.
type AgentLogLine struct {
	Kind AgentLogLineKind
	Text string
}

// AgentLog is the transcript buffer for a single agent.
type AgentLog struct {
	AgentID string
	Role    string
	lines   []AgentLogLine
}

// Lines returns a copy of the transcript lines.
func (l *AgentLog) Lines() []AgentLogLine {
	if l == nil {
		return nil
	}
	out := make([]AgentLogLine, len(l.lines))
	copy(out, l.lines)
	return out
}

// MultiAgentView is the mutable state for the persistent multi-agent run
// view. It is source-agnostic: any multi-agent source (orchestrator runtime,
// foreground orchestrator, pipeline, swarm) feeds it neutral AgentViewEvents.
//
// ALL mutators run on the TUI commandLoop (the R1 single-owner invariant): the
// forwarder goroutine translates source events into AgentViewEvents and applies
// them via App.apply, so the view is only ever touched by the loop. The two
// render-only components (AgentContent, AgentTabBar) hold a pointer and read
// via the accessor methods below — never mutating.
//
// Tabs are reduced to Conversation (default) and Stats. The conversation
// itself renders in the normal chat viewport via the agent stream registry;
// this view only owns the stats table.
type MultiAgentView struct {
	source   string
	meta     map[string]string
	finished bool
	failed   bool

	tabs   []AgentTab
	active int

	rows        []AgentEnhancedRow
	logs        map[string]*AgentLog
	order       []string // agentIDs in first-seen order (stable)
	roleCount   map[string]int
	steerTarget string // empty means "all"; otherwise an AgentID from order
}

// NewMultiAgentView returns an empty view tagged with the given source label
// (e.g. "orchestration"). The source label prefixes the tab bar so the same
// component reads correctly for pipeline/swarm sources later.
func NewMultiAgentView(source string) *MultiAgentView {
	return &MultiAgentView{source: source, logs: map[string]*AgentLog{}}
}

// Source returns the source label (e.g. "orchestration").
func (v *MultiAgentView) Source() string { return v.source }

// Active reports whether the view has an attached run with tabs (i.e. it should
// be rendered). Returns false when no source has started, so the content/tabbar
// components return nil and the chat viewport renders normally.
func (v *MultiAgentView) Active() bool { return len(v.tabs) > 0 }

// Meta returns the display-only source metadata (objective/topology/name).
func (v *MultiAgentView) Meta() map[string]string {
	out := make(map[string]string, len(v.meta))
	for k, val := range v.meta {
		out[k] = val
	}
	return out
}

// MetaValue returns a single metadata value (empty if unset).
func (v *MultiAgentView) MetaValue(key string) string { return v.meta[key] }

// Finished reports whether the source has completed.
func (v *MultiAgentView) Finished() bool { return v.finished }

// Failed reports whether the source completed with failure.
func (v *MultiAgentView) Failed() bool { return v.failed }

// ApplyEvent applies one neutral event, mutating view state. Must be called on
// the command loop. The switch delegates to small helpers so each stays well
// under the complexity budget.
func (v *MultiAgentView) ApplyEvent(ev AgentViewEvent) {
	switch ev.Kind {
	case EvSourceStarted:
		v.handleSourceStarted(ev)
	case EvSourceFinished:
		v.handleSourceFinished(ev)
	case EvAgentStarted:
		v.handleAgentStarted(ev)
	case EvAgentStats:
		v.handleAgentStats(ev)
	case EvAgentSteered:
		v.handleAgentSteered(ev)
	case EvAgentFinished:
		v.handleAgentFinished(ev)
	}
}

func (v *MultiAgentView) handleSourceStarted(ev AgentViewEvent) {
	if v.meta == nil {
		v.meta = map[string]string{}
	}
	for k, val := range ev.Meta {
		v.meta[k] = val
	}
	v.ensureBookendTabs()
}

func (v *MultiAgentView) handleSourceFinished(ev AgentViewEvent) {
	v.finished = true
	if ev.Status == "failed" {
		v.failed = true
	}
}

// keyOf resolves the stable per-agent identity the view keys tabs/logs/rows
// by: the minted DelegationID when the source provides one (delegation source,
// where concurrent same-role runs share an AgentID/Role), else the AgentID
// (orchestration source — pre-T0 behavior, DelegationID empty). This is what
// lets two concurrent same-role delegations occupy distinct tabs/logs without
// changing how any existing source is keyed.
func keyOf(ev AgentViewEvent) string {
	if ev.DelegationID != "" {
		return ev.DelegationID
	}
	return ev.AgentID
}

func (v *MultiAgentView) handleAgentStarted(ev AgentViewEvent) {
	v.ensureBookendTabs()
	v.upsertRow(ev)
	key := keyOf(ev)
	if key == "" {
		return
	}
	if v.logs[key] != nil {
		// Same agent identity starting a new turn (persistent hub orchestrator):
		// keep its existing tab/log and label — no "role·2" disambiguation.
		return
	}
	v.order = append(v.order, key)
	v.ensureLog(key, ev.Role)
	label := v.DisambiguateLabel(ev.Role)
	v.setRowLabel(key, label)
}

func (v *MultiAgentView) setRowLabel(key, label string) {
	for i := range v.rows {
		if v.rows[i].AgentID == key {
			v.rows[i].Label = label
			return
		}
	}
}

// disambiguateLabel returns a stable display label for a role, appending a
// ·N suffix when the same role recurs (e.g. hub delegating to "coder" twice
// yields "coder" then "coder·2") so tabs and rows stay distinguishable.
// It is exported so the agent stream registry can reuse the same rule.
func (v *MultiAgentView) DisambiguateLabel(role string) string {
	if v.roleCount == nil {
		v.roleCount = map[string]int{}
	}
	v.roleCount[role]++
	if v.roleCount[role] == 1 {
		return role
	}
	return fmt.Sprintf("%s·%d", role, v.roleCount[role])
}

func (v *MultiAgentView) handleAgentStats(ev AgentViewEvent) {
	if ev.Stats == nil {
		return
	}
	v.upsertRow(ev)
}

func (v *MultiAgentView) handleAgentSteered(ev AgentViewEvent) {
	key := keyOf(ev)
	v.ensureLog(key, ev.Role)
	text := ev.Text
	if text != "" {
		text = " " + text
	}
	v.appendLine(key, AgentLogLine{Kind: LogMarker, Text: "[steer]" + text})
}

func (v *MultiAgentView) handleAgentFinished(ev AgentViewEvent) {
	status := ev.Status
	if status == "" {
		status = "finished"
	}
	key := keyOf(ev)
	v.upsertRow(AgentViewEvent{
		Kind: EvAgentFinished, AgentID: ev.AgentID, DelegationID: ev.DelegationID, Role: ev.Role, Status: status,
	})
	v.ensureLog(key, ev.Role)
	v.appendLine(key, AgentLogLine{Kind: LogMarker, Text: "[finished]"})
}

// ensureBookendTabs guarantees the Conversation (index 0) and Stats (index 1)
// tabs exist. Conversation is selected by default so the chat is visible.
func (v *MultiAgentView) ensureBookendTabs() {
	if len(v.tabs) > 0 {
		return
	}
	// Tabs are ordered [Stats, Conversation, <agent>…] per. Stats
	// is the default active tab so the overview is visible first; the user
	// can switch to Conversation to see the transcript.
	v.tabs = []AgentTab{
		{Key: "stats", Label: "Stats", Kind: TabStats},
		{Key: "conversation", Label: "Conversation", Kind: TabConversation},
	}
	v.active = 0
}

// upsertRow merges a partial event into the row for the event's identity key
// (keyOf), creating it on first sight. Non-zero scalar fields overwrite; Stats
// counters are absolute. The row's AgentID holds the resolved key, so two
// concurrent same-role delegations (distinct DelegationIDs) get distinct rows.
func (v *MultiAgentView) upsertRow(ev AgentViewEvent) {
	key := keyOf(ev)
	for i := range v.rows {
		if v.rows[i].AgentID == key {
			v.applyRowEv(&v.rows[i], ev)
			return
		}
	}
	v.rows = append(v.rows, AgentEnhancedRow{AgentID: key})
	v.applyRowEv(&v.rows[len(v.rows)-1], ev)
}

// applyRowEv writes the non-zero/present fields of ev onto row.
func (v *MultiAgentView) applyRowEv(row *AgentEnhancedRow, ev AgentViewEvent) {
	if ev.Role != "" {
		row.Role = ev.Role
	}
	if ev.Provider != "" {
		row.Provider = ev.Provider
	}
	if ev.Model != "" {
		row.Model = ev.Model
	}
	if ev.Thinking != "" {
		row.Thinking = ev.Thinking
	}
	if ev.Status != "" {
		row.Status = ev.Status
	}
	if ev.Stats != nil {
		row.Turns = ev.Stats.Turns
		row.TokensIn = ev.Stats.TokensIn
		row.TokensOut = ev.Stats.TokensOut
		row.CacheRead = ev.Stats.CacheRead
		row.CacheCreation = ev.Stats.CacheCreation
		row.ToolCalls = ev.Stats.ToolCalls
		row.ContextEstimate = ev.Stats.ContextEstimate
		row.ContextProjected = ev.Stats.ContextProjected
		row.ContextMax = ev.Stats.ContextMax
		row.ContextAutoMax = ev.Stats.ContextAutoMax
	}
}

func (v *MultiAgentView) ensureLog(agentID, role string) {
	if v.logs[agentID] != nil {
		return
	}
	v.logs[agentID] = &AgentLog{AgentID: agentID, Role: role}
}

func (v *MultiAgentView) appendLine(agentID string, line AgentLogLine) {
	l := v.logs[agentID]
	if l == nil {
		return
	}
	l.lines = append(l.lines, line)
}

// --- read API for the render-only components (no mutation) ------------------

// Tabs returns a copy of the tab list.
func (v *MultiAgentView) Tabs() []AgentTab {
	out := make([]AgentTab, len(v.tabs))
	copy(out, v.tabs)
	return out
}

// ActiveIndex returns the active tab index (0-based), or 0 if there are none.
func (v *MultiAgentView) ActiveIndex() int {
	if v.active < 0 || v.active >= len(v.tabs) {
		return 0
	}
	return v.active
}

// ActiveTab returns the active tab. The bool is false when there are no tabs.
func (v *MultiAgentView) ActiveTab() (AgentTab, bool) {
	if v.active < 0 || v.active >= len(v.tabs) {
		return AgentTab{}, false
	}
	return v.tabs[v.active], true
}

// ActiveAgentID returns the AgentID steering should target, or "" when the
// current target is the broadcast "all".
func (v *MultiAgentView) ActiveAgentID() string {
	if v.SteerTarget() == "all" {
		return ""
	}
	return v.steerTarget
}

// SteerTarget returns the current steering target. The special value "all"
// means broadcast to every agent.
func (v *MultiAgentView) SteerTarget() string {
	if v.steerTarget == "" {
		return "all"
	}
	return v.steerTarget
}

// SetSteerTarget sets the steering target. The value "all" means broadcast to
// every agent; an empty value is normalised to "all".
func (v *MultiAgentView) SetSteerTarget(target string) {
	if target == "" {
		target = "all"
	}
	v.steerTarget = target
}

// SteerTargets returns the ordered list of steering targets: [all, orchestrator, ...agents].
func (v *MultiAgentView) SteerTargets() []string {
	targets := []string{"all"}
	var orchID string
	for _, id := range v.order {
		if v.roleFor(id) == "orchestrator" {
			orchID = id
			break
		}
	}
	if orchID != "" {
		targets = append(targets, orchID)
	}
	for _, id := range v.order {
		if id == orchID {
			continue
		}
		targets = append(targets, id)
	}
	return targets
}

// CycleSteerTarget moves the steering target by dir positions (wrapping).
func (v *MultiAgentView) CycleSteerTarget(dir int) {
	targets := v.SteerTargets()
	if len(targets) == 0 {
		return
	}
	cur := 0
	current := v.SteerTarget()
	for i, t := range targets {
		if t == current {
			cur = i
			break
		}
	}
	next := ((cur+dir)%len(targets) + len(targets)) % len(targets)
	v.steerTarget = targets[next]
}

func (v *MultiAgentView) roleFor(agentID string) string {
	if l := v.LogFor(agentID); l != nil {
		return l.Role
	}
	return ""
}

// SelectByKey selects the tab whose Key matches sel, or the 1-based numeric
// index in sel. Returns false (without changing selection) when not found.
func (v *MultiAgentView) SelectByKey(sel string) bool {
	if idx, err := strconv.Atoi(sel); err == nil {
		if idx >= 1 && idx <= len(v.tabs) {
			v.active = idx - 1
			return true
		}
		return false
	}
	for i, t := range v.tabs {
		if t.Key == sel {
			v.active = i
			return true
		}
	}
	return false
}

// Cycle moves the active tab by dir (negative wraps backward), modulo tab count.
func (v *MultiAgentView) Cycle(dir int) {
	n := len(v.tabs)
	if n == 0 {
		return
	}
	v.active = ((v.active+dir)%n + n) % n
}

// TabIndex returns the "[active/total]" indicator string (e.g. "2/5").
func (v *MultiAgentView) TabIndex() string {
	n := len(v.tabs)
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("%d/%d", v.ActiveIndex()+1, n)
}

// Rows returns a copy of the stats rows (in first-seen order).
func (v *MultiAgentView) Rows() []AgentEnhancedRow {
	out := make([]AgentEnhancedRow, len(v.rows))
	copy(out, v.rows)
	return out
}

// LogFor returns the transcript for one agent (nil if absent).
func (v *MultiAgentView) LogFor(agentID string) *AgentLog {
	return v.logs[agentID]
}

// AggregateTokens sums every row's token counters for the stats footer. It
// returns cacheRead and cacheCreation separately so callers can compute the
// aggregate cache-hit percentage via metrics.CacheHitPct.
func (v *MultiAgentView) AggregateTokens() (in, out, cacheRead, cacheCreation, turns int) {
	for _, r := range v.rows {
		in += r.TokensIn
		out += r.TokensOut
		cacheRead += r.CacheRead
		cacheCreation += r.CacheCreation
		turns += r.Turns
	}
	return
}
