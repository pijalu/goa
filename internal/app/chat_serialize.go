// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/provider"
	"github.com/pijalu/goa/tui"
)

const maxUIModalContentBytes = 256 << 10

func utf16LenStringLocal(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func capUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func mustRawJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(b)
}

func ptrTo[T any](v T) *T { return &v }

// chatModalID is the stable 16-hex modal id over kind + title + capped content.
func chatModalID(kind, title, content string) string {
	capped := capUTF8Bytes(content, maxUIModalContentBytes)
	sum := sha256.Sum256([]byte(kind + "\x00" + title + "\x00" + capped))
	return hex.EncodeToString(sum[:8])
}

func buildUIModalData(kind, title, content, format string) chat.UIModalData {
	if format == "" {
		format = "plain"
	}
	cleanTitle := ansi.Strip(title)
	cleanContent := capUTF8Bytes(ansi.Strip(content), maxUIModalContentBytes)
	return chat.UIModalData{
		ModalID: chatModalID(kind, cleanTitle, cleanContent),
		Kind:    kind,
		Title:   cleanTitle,
		Content: cleanContent,
		Format:  format,
	}
}

// optionItemsFromSelectorItems converts TUI selector rows into wire options in
// the exact display order Selector uses (including PreserveOrder semantics).
func optionItemsFromSelectorItems(items []tui.SelectorItem, km tui.SelectorKeymap) []chat.OptionItem {
	sorted := tui.SortSelectorItems(items)
	out := make([]chat.OptionItem, 0, len(sorted))
	for _, it := range sorted {
		out = append(out, chat.OptionItem{
			Value:              it.Value,
			Label:              ansi.Strip(it.Label),
			Description:        ansi.Strip(it.Description),
			CompactDescription: ansi.Strip(it.CompactDescription),
			SearchLabel:        ansi.Strip(it.SearchLabel),
			PreserveOrder:      it.PreserveOrder,
			Editable:           it.Editable,
			CloseOnSelect:      it.CloseOnSelect,
			NonDeletable:       it.NonDeletable,
			Disabled:           it.Disabled,
			CanDelete:          tui.CanDeleteItem(it, km),
			CanEdit:            it.Editable,
		})
	}
	return out
}

func confirmOptionsToOptionItems(opts []tui.ConfirmOption) []chat.OptionItem {
	out := make([]chat.OptionItem, 0, len(opts))
	for _, o := range opts {
		out = append(out, chat.OptionItem{
			Value: o.ID,
			Label: ansi.Strip(o.Label),
		})
	}
	return out
}

func confirmOptionsToTogglesActions(opts []tui.ConfirmOption) (toggles, actions []chat.OptionItem) {
	toggles = make([]chat.OptionItem, 0)
	actions = make([]chat.OptionItem, 0)
	for _, o := range opts {
		item := chat.OptionItem{Value: o.ID, Label: ansi.Strip(o.Label), PreserveOrder: true}
		if o.Toggle {
			item.Checked = o.DefaultOn
			toggles = append(toggles, item)
		} else {
			actions = append(actions, item)
		}
	}
	return toggles, actions
}

// --- Model / thinking / mode views ---

func thinkingLevelsStrings() []string {
	levels := internal.AllThinkingLevels()
	out := make([]string, 0, len(levels))
	for _, l := range levels {
		out = append(out, string(l))
	}
	return out
}

// registryMajor returns the raw major when the mode registry knows it (empty
// string otherwise). Metadata majors from prompts/mode/*.md — e.g.
// coding-posture — are selectable personas in the WebUI, same set as the TUI.
func (ca *chatActions) registryMajor(raw string) string {
	if ca == nil || ca.app == nil || ca.app.subs == nil || ca.app.subs.modeRegistry == nil {
		return ""
	}
	major := internal.MajorMode(strings.TrimSpace(raw))
	if major == "" {
		return ""
	}
	if _, err := ca.app.subs.modeRegistry.Resolve(major); err != nil {
		return ""
	}
	return string(major)
}

// majorsForApp lists the mode-registry personas for the chat UI persona
// select, in registry order. The WebUI renders the same labels the TUI
// status bar shows, so the payload carries the raw major plus the spec's
// display name and one-line description.
func majorsForApp(subs *subsystems) []chat.MajorOption {
	out := make([]chat.MajorOption, 0)
	if subs == nil || subs.modeRegistry == nil {
		return out
	}
	for _, major := range subs.modeRegistry.Majors() {
		spec, err := subs.modeRegistry.Resolve(major)
		if err != nil {
			continue
		}
		out = append(out, chat.MajorOption{
			Major:           string(spec.Major),
			Name:            spec.Name,
			Description:     spec.Description,
			DefaultAutonomy: string(spec.DefaultAutonomy),
		})
	}
	return out
}

// modelViewForApp projects the session's active model. Tools is deliberately
// left nil: no trustworthy per-model tool capability exists (provider.ModelDetails
// carries none), so the chat must render "unknown", never "unsupported". The
// authoritative tool catalogue is Snapshot.Tools.
func modelViewForApp(subs *subsystems) chat.ModelView {
	mv := chat.ModelView{}
	if subs == nil {
		return mv
	}
	providerID, modelID := sessionModelSelection(subs)
	mv.Provider = providerID
	if mdl, ok := boundSessionModel(subs); ok {
		mv.Model = modelID
		mv.Label = mdl.Name
		if mv.Label == "" {
			mv.Label = modelID
		}
		mv.ContextWindow = mdl.ContextWindow
		mv.Vision = mdl.IsVisionModel || containsString(mdl.InputTypes, "image")
		return mv
	}
	mv.Model = modelID
	mv.Label = modelID
	if cfg := subs.liveConfig(); cfg != nil {
		if mc := cfg.GetModelByID(modelID); mc != nil {
			mv.Label = mc.Name
			if mv.Label == "" {
				mv.Label = mc.ID
			}
			mv.ContextWindow = mc.ContextWindow
			mv.Vision = containsString(mc.InputTypes, "image")
		}
		if mv.Provider == "" {
			mv.Provider = cfg.ActiveProvider
		}
	}
	applyCatalogModelDetails(subs, &mv)
	return mv
}

func applyCatalogModelDetails(subs *subsystems, mv *chat.ModelView) {
	if mv.Provider == "" {
		return
	}
	pd := catalogModelDetails(subs, mv.Provider, mv.Model)
	if pd == nil {
		return
	}
	if mv.ContextWindow == 0 {
		mv.ContextWindow = pd.ContextWindow
	}
	mv.Vision = mv.Vision || pd.Vision
}

func catalogModelDetails(subs *subsystems, providerID, modelID string) *provider.ModelDetails {
	if subs == nil {
		return nil
	}
	if subs.providerMgr != nil {
		return subs.providerMgr.ModelDetails(providerID, modelID)
	}
	cfg := subs.liveConfig()
	if cfg == nil {
		return nil
	}
	pCfg := cfg.GetProviderByID(providerID)
	if pCfg == nil {
		return nil
	}
	return provider.CatalogModelDetails(*pCfg, modelID)
}

func availableModelsForApp(subs *subsystems) []chat.ModelOption {
	out := make([]chat.ModelOption, 0)
	if subs == nil {
		return out
	}
	cfg := subs.liveConfig()
	if cfg == nil {
		return out
	}
	for _, mc := range cfg.Models {
		if mc.Ephemeral {
			continue
		}
		opt := chat.ModelOption{
			Provider:      mc.ProviderID,
			Model:         mc.ID,
			Label:         mc.Name,
			ContextWindow: mc.ContextWindow,
			Vision:        containsString(mc.InputTypes, "image"),
		}
		if opt.Model == "" {
			opt.Model = mc.Model
		}
		if opt.Label == "" {
			opt.Label = opt.Model
		}
		if pd := catalogModelDetails(subs, opt.Provider, opt.Model); pd != nil {
			if opt.ContextWindow == 0 {
				opt.ContextWindow = pd.ContextWindow
			}
			opt.Vision = opt.Vision || pd.Vision
		}
		out = append(out, opt)
	}
	return out
}

// modelChangedOpData builds the payload for a model.changed op. The full
// available_models catalogue rides on every op so a client can rebuild the
// Model select without waiting for a rotation seed or snapshot.
func modelChangedOpData(mv chat.ModelView, avail []chat.ModelOption) map[string]any {
	if avail == nil {
		avail = []chat.ModelOption{}
	}
	return map[string]any{
		"model":            mv,
		"thinking_levels":  thinkingLevelsStrings(),
		"available_models": avail,
	}
}

// modelOptionsEqual reports whether two model catalogues would render the same
// Model select options.
func modelOptionsEqual(a, b []chat.ModelOption) bool {
	return slices.EqualFunc(a, b, func(x, y chat.ModelOption) bool {
		return x.Provider == y.Provider && x.Model == y.Model && x.Label == y.Label &&
			x.ContextWindow == y.ContextWindow && x.Vision == y.Vision && boolPtrEqual(x.Tools, y.Tools)
	})
}

func boolPtrEqual(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func modeWireFromMajor(major string) string {
	switch major {
	case "planner":
		return "plan"
	case "orchestrator":
		return "orchestrator"
	case "coder", "reviewer":
		return "normal"
	default:
		return "normal"
	}
}

func autonomyWireFromLevel(autonomy string) string {
	switch autonomy {
	case "confirm":
		return "manual"
	case "solo", "review":
		return "supervised"
	case "yolo":
		return "autonomous"
	default:
		return "manual"
	}
}

func modeAndAutonomyForApp(subs *subsystems) (string, string) {
	if subs == nil || subs.agentMgr == nil {
		return "normal", "manual"
	}
	ms := subs.agentMgr.CurrentMode()
	return modeWireFromMajor(string(ms.Major)), autonomyWireFromLevel(string(ms.Autonomy))
}

func buildStatusView(a *App) chat.StatusView {
	st := chat.StatusView{}
	if a == nil || a.subs == nil {
		return st
	}
	subs := a.subs
	if subs.agentMgr != nil {
		st.Busy = subs.agentMgr.IsBusy()
		st.ThinkingLevel = mainThinkingLevel(subs)
	}
	st.CommandBusy = a.isCommandBusy()
	if subs.statusMsg != nil {
		st.CommandBusyLabel = subs.statusMsg.Text()
	}
	st.ReadOnly = subs.opts.ServerReadOnly
	if st.ReadOnly {
		st.ReadOnlyReason = "server is read-only"
	}
	st.SessionID = a.liveSessionID()
	mv := modelViewForApp(subs)
	ms := subs.effectiveModeState()
	st.Major = string(ms.Major)
	st.AutonomyLevel = string(ms.Autonomy)
	a.statsMu.Lock()
	st.ContextTokens = a.tokenSessionProjected
	if st.ContextTokens == 0 {
		st.ContextTokens = a.tokenSessionEstimate
	}
	st.ContextMaxTokens = a.tokenSessionMax
	if st.ContextMaxTokens == 0 {
		st.ContextMaxTokens = mv.ContextWindow
	}
	st.TotalInputTokens = a.tokenPromptTotal
	st.TotalOutputTokens = a.tokenPredictedTotal
	st.CacheReadTokens = a.tokenCacheReadTotal
	st.Compactions = a.compacts
	usage := a.buildFooterStatsLocked()
	a.statsMu.Unlock()
	st.SpeedTokPerSec = usage.SpeedTokPerSec
	st.ToolCalls = usage.ToolCalls
	st.CacheHitSeen = usage.LastCacheHit.Seen
	st.CacheHitAvg = usage.LastCacheHit.GlobalPct
	st.CacheHitLast = usage.LastCacheHit.Pct
	st.MicroCompacts = usage.MicroCompacts
	st.CostUSD = usage.CostUSD
	st.ShowCost = usage.ShowCost
	if inp := subs.getInput(); inp != nil {
		st.InputHistory = len(inp.GetHistory())
	}
	return st
}

// spinnerViewForApp mirrors the TUI status spinner for the webui (issue 12):
// frames/interval come straight from the configured spinner definition and
// Active tracks the TUI StatusMsg visibility — the webui animates exactly
// what the TUI animates, with no client-side frame catalogue.
func spinnerViewForApp(a *App) *chat.SpinnerView {
	frames, intervalMS := tui.CurrentSpinnerDefinition()
	if len(frames) == 0 || intervalMS <= 0 {
		return &chat.SpinnerView{Active: false}
	}
	active := a != nil && a.subs != nil && a.subs.statusMsg != nil && a.subs.statusMsg.IsVisible()
	return (&chat.SpinnerView{Active: active, Interval: intervalMS, Frames: frames}).Normalize()
}

// spinnerOpData is the spinner.changed wire payload.
func spinnerOpData(sp *chat.SpinnerView) map[string]any {
	if sp == nil {
		sp = &chat.SpinnerView{}
	}
	return map[string]any{"active": sp.Active, "interval": sp.Interval, "frames": sp.Frames}
}

func statusViewToPatch(st chat.StatusView) chat.StatusPatch {
	return chat.StatusPatch{
		Busy:              ptrTo(st.Busy),
		Stopping:          ptrTo(st.Stopping),
		CommandBusy:       ptrTo(st.CommandBusy),
		CommandBusyLabel:  ptrTo(st.CommandBusyLabel),
		ReadOnly:          ptrTo(st.ReadOnly),
		ReadOnlyReason:    ptrTo(st.ReadOnlyReason),
		ThinkingLevel:     ptrTo(st.ThinkingLevel),
		SessionID:         ptrTo(st.SessionID),
		ContextTokens:     ptrTo(st.ContextTokens),
		ContextMaxTokens:  ptrTo(st.ContextMaxTokens),
		ContextAutoMax:    ptrTo(st.ContextAutoMax),
		TotalInputTokens:  ptrTo(st.TotalInputTokens),
		TotalOutputTokens: ptrTo(st.TotalOutputTokens),
		CacheReadTokens:   ptrTo(st.CacheReadTokens),
		Compactions:       ptrTo(st.Compactions),
		InputHistory:      ptrTo(st.InputHistory),
		Notice:            ptrTo(st.Notice),
		SpeedTokPerSec:    ptrTo(st.SpeedTokPerSec),
		ToolCalls:         ptrTo(st.ToolCalls),
		CacheHitAvg:       ptrTo(st.CacheHitAvg),
		CacheHitLast:      ptrTo(st.CacheHitLast),
		CacheHitSeen:      ptrTo(st.CacheHitSeen),
		MicroCompacts:     ptrTo(st.MicroCompacts),
		CostUSD:           ptrTo(st.CostUSD),
		ShowCost:          ptrTo(st.ShowCost),
		Major:             ptrTo(st.Major),
		AutonomyLevel:     ptrTo(st.AutonomyLevel),
	}
}

func statusPatchDiffFlags(old, new chat.StatusView, p *chat.StatusPatch) {
	if old.Busy != new.Busy {
		p.Busy = ptrTo(new.Busy)
	}
	if old.Stopping != new.Stopping {
		p.Stopping = ptrTo(new.Stopping)
	}
	if old.CommandBusy != new.CommandBusy {
		p.CommandBusy = ptrTo(new.CommandBusy)
	}
	if old.CommandBusyLabel != new.CommandBusyLabel {
		p.CommandBusyLabel = ptrTo(new.CommandBusyLabel)
	}
	if old.ReadOnly != new.ReadOnly {
		p.ReadOnly = ptrTo(new.ReadOnly)
	}
	if old.ReadOnlyReason != new.ReadOnlyReason {
		p.ReadOnlyReason = ptrTo(new.ReadOnlyReason)
	}
	if old.ThinkingLevel != new.ThinkingLevel {
		p.ThinkingLevel = ptrTo(new.ThinkingLevel)
	}
}

func statusPatchDiffTokens(old, new chat.StatusView, p *chat.StatusPatch) {
	if old.SessionID != new.SessionID {
		p.SessionID = ptrTo(new.SessionID)
	}
	if old.ContextTokens != new.ContextTokens {
		p.ContextTokens = ptrTo(new.ContextTokens)
	}
	if old.ContextMaxTokens != new.ContextMaxTokens {
		p.ContextMaxTokens = ptrTo(new.ContextMaxTokens)
	}
	if old.ContextAutoMax != new.ContextAutoMax {
		p.ContextAutoMax = ptrTo(new.ContextAutoMax)
	}
	if old.TotalInputTokens != new.TotalInputTokens {
		p.TotalInputTokens = ptrTo(new.TotalInputTokens)
	}
	if old.TotalOutputTokens != new.TotalOutputTokens {
		p.TotalOutputTokens = ptrTo(new.TotalOutputTokens)
	}
}

// statusPatchDiffUsage diffs the session-usage figures mirrored from the TUI
// footer (speed, cache-hit trend, tool calls, compacts, cost).
func statusPatchDiffUsage(old, new chat.StatusView, p *chat.StatusPatch) {
	if old.SpeedTokPerSec != new.SpeedTokPerSec {
		p.SpeedTokPerSec = ptrTo(new.SpeedTokPerSec)
	}
	if old.ToolCalls != new.ToolCalls {
		p.ToolCalls = ptrTo(new.ToolCalls)
	}
	if old.CacheHitAvg != new.CacheHitAvg {
		p.CacheHitAvg = ptrTo(new.CacheHitAvg)
	}
	if old.CacheHitLast != new.CacheHitLast {
		p.CacheHitLast = ptrTo(new.CacheHitLast)
	}
	if old.CacheHitSeen != new.CacheHitSeen {
		p.CacheHitSeen = ptrTo(new.CacheHitSeen)
	}
	if old.MicroCompacts != new.MicroCompacts {
		p.MicroCompacts = ptrTo(new.MicroCompacts)
	}
	if old.CostUSD != new.CostUSD {
		p.CostUSD = ptrTo(new.CostUSD)
	}
	if old.ShowCost != new.ShowCost {
		p.ShowCost = ptrTo(new.ShowCost)
	}
}

// statusPatchDiffPersona diffs the TUI modeline persona fields.
func statusPatchDiffPersona(old, new chat.StatusView, p *chat.StatusPatch) {
	if old.Major != new.Major {
		p.Major = ptrTo(new.Major)
	}
	if old.AutonomyLevel != new.AutonomyLevel {
		p.AutonomyLevel = ptrTo(new.AutonomyLevel)
	}
}

func statusPatchDiffMisc(old, new chat.StatusView, p *chat.StatusPatch) {
	if old.CacheReadTokens != new.CacheReadTokens {
		p.CacheReadTokens = ptrTo(new.CacheReadTokens)
	}
	if old.Compactions != new.Compactions {
		p.Compactions = ptrTo(new.Compactions)
	}
	if old.InputHistory != new.InputHistory {
		p.InputHistory = ptrTo(new.InputHistory)
	}
	if old.Notice != new.Notice {
		p.Notice = ptrTo(new.Notice)
	}
	statusPatchDiffUsage(old, new, p)
	statusPatchDiffPersona(old, new, p)
}

func statusPatchDiff(old, new chat.StatusView) (chat.StatusPatch, bool) {
	var p chat.StatusPatch
	statusPatchDiffFlags(old, new, &p)
	statusPatchDiffTokens(old, new, &p)
	statusPatchDiffMisc(old, new, &p)
	return p, !statusPatchDiffIsEmpty(p)
}

func statusPatchFlagsEmpty(p chat.StatusPatch) bool {
	return p.Busy == nil && p.Stopping == nil && p.CommandBusy == nil &&
		p.CommandBusyLabel == nil && p.ReadOnly == nil && p.ReadOnlyReason == nil &&
		p.ThinkingLevel == nil
}

func statusPatchTokensEmpty(p chat.StatusPatch) bool {
	return p.SessionID == nil && p.ContextTokens == nil &&
		p.ContextMaxTokens == nil && p.ContextAutoMax == nil &&
		p.TotalInputTokens == nil && p.TotalOutputTokens == nil
}

// statusPatchUsageEmpty reports whether the usage-figure patch slots are all
// unset.
func statusPatchUsageEmpty(p chat.StatusPatch) bool {
	return p.SpeedTokPerSec == nil && p.ToolCalls == nil &&
		p.CacheHitAvg == nil && p.CacheHitLast == nil && p.CacheHitSeen == nil &&
		p.MicroCompacts == nil && p.CostUSD == nil && p.ShowCost == nil
}

// statusPatchPersonaEmpty reports whether the persona patch slots are unset.
func statusPatchPersonaEmpty(p chat.StatusPatch) bool {
	return p.Major == nil && p.AutonomyLevel == nil
}

func statusPatchMiscEmpty(p chat.StatusPatch) bool {
	return p.CacheReadTokens == nil && p.Compactions == nil && p.InputHistory == nil &&
		p.Notice == nil &&
		statusPatchUsageEmpty(p) &&
		statusPatchPersonaEmpty(p)
}

func statusPatchDiffIsEmpty(p chat.StatusPatch) bool {
	return statusPatchFlagsEmpty(p) && statusPatchTokensEmpty(p) && statusPatchMiscEmpty(p)
}

func branchNodesForApp(subs *subsystems) []chat.BranchNode {
	out := make([]chat.BranchNode, 0)
	if subs == nil || subs.sessionTree == nil {
		return out
	}
	sid := ""
	if subs.sessionStore != nil {
		sid = subs.sessionStore.SessionID()
	}
	for _, n := range subs.sessionTree.SnapshotNodes() {
		label := n.Summary
		if label == "" {
			label = n.Message
		}
		if label == "" {
			label = n.ID
		}
		out = append(out, chat.BranchNode{
			ID:          n.ID,
			ParentID:    n.ParentID,
			SessionID:   sid,
			Label:       ansi.Strip(label),
			CreatedAtMS: n.CreatedAt.UnixMilli(),
			Active:      false,
		})
	}
	return out
}

func sessionEntryMetaFromInfo(info core.SessionInfo, activeName string) chat.SessionEntryMeta {
	return chat.SessionEntryMeta{
		Name:         info.Name,
		DateMS:       info.Date.UnixMilli(),
		EventCount:   info.EventCount,
		TokenTotal:   info.TokenTotal,
		FirstMessage: ansi.Strip(info.FirstMessage),
		Models:       append([]string(nil), info.Models...),
		HasModelTurn: info.HasModelTurn,
		Active:       info.Name == activeName,
	}
}

// sessionMetaEqual reports whether two published session rows are the same
// record (the sessions.changed emit gate; SessionEntryMeta carries a model
// slice, so it is compared field by field). Keep in sync with
// chat.SessionEntryMeta.
func sessionMetaEqual(a, b chat.SessionEntryMeta) bool {
	return a.Name == b.Name &&
		a.DateMS == b.DateMS &&
		a.EventCount == b.EventCount &&
		a.TokenTotal == b.TokenTotal &&
		a.FirstMessage == b.FirstMessage &&
		a.HasModelTurn == b.HasModelTurn &&
		a.Active == b.Active &&
		slices.Equal(a.Models, b.Models)
}

func goalCardFromSnapshot(snap goal.GoalSnapshot, nowMS int64) *chat.GoalCard {
	title := snap.Name
	if title == "" {
		title = firstLineTrimmed(snap.Objective, 80)
	}
	shortID := snap.Name
	if shortID == "" && len(snap.GoalID) > 8 {
		shortID = snap.GoalID[:8]
	}
	card := &chat.GoalCard{
		GoalID:      snap.GoalID,
		ShortID:     shortID,
		Title:       ansi.Strip(title),
		Objective:   ansi.Strip(snap.Objective),
		Status:      string(snap.Status),
		UpdatedAtMS: nowMS,
	}
	for _, t := range snap.Todos {
		card.Todos = append(card.Todos, chat.GoalTodoItem{
			Title: ansi.Strip(t.Title),
			Done:  t.Status == goal.TodoDone,
		})
	}
	card.Budget = GoalBudgetFromValues(snap)
	if snap.VerifyCommand != nil {
		card.VerifyCmd = ansi.Strip(*snap.VerifyCommand)
	}
	return card
}

func GoalBudgetFromValues(snap goal.GoalSnapshot) chat.GoalBudget {
	b := chat.GoalBudget{
		TurnsUsed:  snap.TurnsUsed,
		TokensUsed: snap.TokensUsed,
		WallMS:     snap.WallClockMs,
	}
	if snap.Budget.TurnBudget != nil {
		b.TurnsMax = *snap.Budget.TurnBudget
	}
	if snap.Budget.TokenBudget != nil {
		b.TokensMax = *snap.Budget.TokenBudget
	}
	if snap.Budget.WallClockBudgetMs != nil {
		b.MaxWallMS = *snap.Budget.WallClockBudgetMs
	}
	return b
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func firstLineTrimmed(s string, maxRunes int) string {
	s = ansi.Strip(strings.TrimSpace(s))
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = s[:idx]
	}
	runes := []rune(s)
	if maxRunes > 0 && len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "…"
	}
	return string(runes)
}

func prettyJSONOrStripped(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var buf bytes.Buffer
	if json.Valid([]byte(trimmed)) && json.Indent(&buf, []byte(trimmed), "", "  ") == nil {
		return buf.String()
	}
	return ansi.Strip(raw)
}

// capToolInlineOutput returns the inline-capped copy of t plus whether it is latched.
func capToolInlineOutput(t chat.ToolItem, full string, prevTruncated bool) (chat.ToolItem, bool) {
	latched := prevTruncated || len(full) > chat.ToolInlineOutputBytes
	out := t
	out.Output = full
	out.OutputTruncated = false
	out.OutputTotalBytes = 0
	if latched {
		out.Output = capUTF8Bytes(full, chat.ToolInlineOutputBytes)
		out.OutputTruncated = true
		out.OutputTotalBytes = len(full)
	}
	return out, latched
}

// --- Conversation projection ---

type projectionCtx struct {
	app          *App
	tap          *chatTap
	nowMS        int64
	providerID   string
	modelID      string
	lastUserID   int
	fallbacks    int
	entries      []tui.EntrySnapshot
	activeTurnID string
}

func projectConversationEntries(app *App, tap *chatTap) ([]chat.ChatItem, int) {
	pctx := &projectionCtx{app: app, tap: tap, lastUserID: -1}
	if app != nil && app.subs != nil {
		if app.subs.chat != nil {
			pctx.entries = app.subs.chat.EntriesSnapshot()
		}
		pctx.providerID, pctx.modelID = sessionModelSelection(app.subs)
		pctx.nowMS = app.clockNowMS()
	}
	if tap != nil {
		pctx.activeTurnID = tap.activeTurnID
	}
	out := make([]chat.ChatItem, 0, len(pctx.entries))
	for _, es := range pctx.entries {
		if imgPath, isPlaceholder := imagePlaceholderPath(es); isPlaceholder {
			pctx.foldImagePlaceholder(imgPath)
			continue
		}
		it, ok := pctx.itemForEntry(es)
		if !ok {
			continue
		}
		if it.Kind != "user" {
			pctx.lastUserID = -1
		} else {
			pctx.lastUserID = es.Data.ID
		}
		out = append(out, it)
	}
	return out, pctx.fallbacks
}

func imagePlaceholderPath(es tui.EntrySnapshot) (string, bool) {
	if es.Data.Type != tui.ConsoleSystemMessage {
		return "", false
	}
	txt := strings.TrimSpace(ansi.Strip(es.Data.Text))
	if !strings.HasPrefix(txt, "[attached image: ") || !strings.HasSuffix(txt, "]") {
		return "", false
	}
	inner := strings.TrimSpace(txt[len("[attached image: ") : len(txt)-1])
	return inner, inner != ""
}

func (pctx *projectionCtx) foldImagePlaceholder(imgPath string) {
	if pctx.lastUserID < 0 || pctx.tap == nil {
		return
	}
	ref, ok := pctx.tap.refForImagePath(imgPath)
	if !ok {
		return
	}
	list := pctx.tap.itemIDToAttachments[pctx.lastUserID]
	exists := false
	for _, cur := range list {
		if cur.AttachmentID == ref.AttachmentID {
			exists = true
			break
		}
	}
	if !exists {
		list = append(list, ref)
	}
	pctx.tap.itemIDToAttachments[pctx.lastUserID] = list
}

func (pctx *projectionCtx) itemForEntry(es tui.EntrySnapshot) (chat.ChatItem, bool) {
	id := strconv.Itoa(es.Data.ID)
	it := chat.ChatItem{
		ID:          id,
		TurnID:      pctx.turnIDForEntry(es),
		CreatedAtMS: pctx.createdMS(es.Data.ID),
	}
	if crid := es.Data.Meta["goa_client_request_id"]; crid != "" {
		it.ClientRequestID = crid
	}
	it.Attachments = pctx.attachmentsFor(es.Data.ID)
	switch es.RawKind {
	case "tool":
		return pctx.toolItem(id, es)
	case "clarify":
		return pctx.clarifyItem(it, es), true
	}
	return pctx.typedItem(it, es)
}

func (pctx *projectionCtx) createdMS(msgID int) int64 {
	if pctx.tap != nil {
		return pctx.tap.createdMSFor(msgID, pctx.nowMS)
	}
	return pctx.nowMS
}

func (pctx *projectionCtx) attachmentsFor(msgID int) []chat.AttachmentRef {
	if pctx.tap == nil {
		return nil
	}
	src := pctx.tap.itemIDToAttachments[msgID]
	if len(src) == 0 {
		return nil
	}
	out := make([]chat.AttachmentRef, len(src))
	copy(out, src)
	return out
}

func toolStatusString(snap tui.ToolSnapshot) string {
	if snap.IsError {
		return "error"
	}
	switch snap.Status {
	case "running":
		return "running"
	case "success", "ok":
		return "ok"
	case "error":
		return "error"
	case "denied":
		return "denied"
	case "cancelled":
		return "cancelled"
	default:
		return "pending"
	}
}

func (pctx *projectionCtx) toolItem(id string, es tui.EntrySnapshot) (chat.ChatItem, bool) {
	snap, ok := es.RawSummary.(tui.ToolSnapshot)
	if !ok {
		if sp, isPtr := es.RawSummary.(*tui.ToolSnapshot); isPtr && sp != nil {
			snap = *sp
		} else {
			return pctx.systemItem(chat.ChatItem{ID: id, CreatedAtMS: pctx.createdMS(es.Data.ID)}, es), true
		}
	}
	callID := snap.ToolCallID
	if callID == "" {
		callID = "entry-" + id
	}
	fullOut := ansi.Strip(snap.Output)
	if snap.FullOutput != "" {
		fullOut = ansi.Strip(snap.FullOutput)
	}
	args := prettyJSONOrStripped(snap.ArgsText)
	turnID := pctx.turnIDForEntry(es)
	startedMS := int64(0)
	if !snap.StartedAt.IsZero() {
		startedMS = snap.StartedAt.UnixMilli()
	}
	prevTrunc := false
	if pctx.tap != nil {
		prevTrunc = pctx.tap.wasToolTruncated(id)
	}
	tool, _ := capToolInlineOutput(chat.ToolItem{
		ToolCallID:  callID,
		Name:        ansi.Strip(snap.Name),
		Status:      toolStatusString(snap),
		Args:        args,
		Summary:     ansi.Strip(snap.Preview),
		TurnID:      turnID,
		StartedAtMS: startedMS,
		DurationMS:  snap.DurationMS,
	}, fullOut, prevTrunc)
	if pctx.tap != nil {
		pctx.tap.setToolFullOutput(id, fullOut)
	}
	return chat.ChatItem{
		ID:          id,
		Kind:        "tool",
		TurnID:      turnID,
		Tool:        &tool,
		CreatedAtMS: pctx.createdMS(es.Data.ID),
		Streaming:   snap.Status == "running" || snap.Status == "pending",
	}, true
}

func (pctx *projectionCtx) clarifyItem(it chat.ChatItem, es tui.EntrySnapshot) chat.ChatItem {
	snap, ok := es.RawSummary.(tui.ClarifyCardSnapshot)
	if !ok {
		return pctx.systemItem(it, es)
	}
	it.Kind = "clarify"
	it.Markdown = ansi.Strip(snap.Question)
	it.Meta = map[string]string{}
	if snap.Closed {
		it.Meta["clarify_status"] = "closed"
	} else {
		it.Meta["clarify_status"] = "open"
	}
	return it
}

func (pctx *projectionCtx) turnIDForEntry(es tui.EntrySnapshot) string {
	if pctx.tap != nil {
		return pctx.tap.turnIDForMsg(es.Data.ID, pctx.activeTurnID)
	}
	return pctx.activeTurnID
}

func (pctx *projectionCtx) typedItem(it chat.ChatItem, es tui.EntrySnapshot) (chat.ChatItem, bool) {
	switch es.Data.Type {
	case tui.ConsoleUserMessage:
		it.Kind = "user"
		it.Markdown = ansi.Strip(es.Data.Text)
		return it, true
	case tui.ConsoleAssistantMessage:
		it.Kind = "assistant"
		it.Markdown = ansi.Strip(es.Data.Text)
		it.Provider = pctx.providerID
		it.Model = pctx.modelID
		it.Streaming = pctx.entryStreaming(es)
		return it, true
	case tui.ConsoleThinkingBlock, tui.ConsoleCompanionThinkingBlock:
		it.Kind = "thinking"
		it.Thinking = ansi.Strip(es.Data.Text)
		it.Streaming = pctx.entryStreaming(es)
		return it, true
	case tui.ConsoleAgentMessage, tui.ConsoleCompanionMessage:
		return pctx.agentItem(it, es)
	case tui.ConsoleSystemMessage, tui.ConsoleInfoMessage:
		return pctx.systemItem(it, es), true
	default:
		pctx.fallbacks++
		return pctx.fallbackItem(it, es), true
	}
}

func (pctx *projectionCtx) entryStreaming(es tui.EntrySnapshot) bool {
	return es.Data.Meta["streaming"] == "true"
}

func (pctx *projectionCtx) agentItem(it chat.ChatItem, es tui.EntrySnapshot) (chat.ChatItem, bool) {
	it.Kind = "agent"
	name := ansi.Strip(es.Data.Meta["agent"])
	if name == "" {
		name = ansi.Strip(es.Data.Meta["label"])
	}
	if name == "" {
		name = "agent"
	}
	it.Agent = &chat.AgentInfo{Name: name, Status: "idle"}
	it.Markdown = ansi.Strip(es.Data.Text)
	return it, true
}

func (pctx *projectionCtx) systemItem(it chat.ChatItem, es tui.EntrySnapshot) chat.ChatItem {
	it.Kind = "system"
	body := ansi.Strip(es.Data.Text)
	if es.Data.Type == tui.ConsoleInfoMessage {
		it.Kind = "command"
	}
	level := "info"
	if strings.HasPrefix(strings.TrimSpace(body), "⚡") || strings.HasPrefix(strings.TrimSpace(body), "Error:") {
		level = "warning"
	}
	it.Meta = map[string]string{"level": level}
	if isPreformattedEntry(es) {
		it.Meta["preformatted"] = "true"
		body = "```text\n" + body + "\n```"
	}
	it.Markdown = body
	return it
}

func isPreformattedEntry(es tui.EntrySnapshot) bool {
	if m, ok := es.View.(tui.PreformattedMarker); ok && m != nil {
		return m.IsPreformatted()
	}
	return false
}

func (pctx *projectionCtx) fallbackItem(it chat.ChatItem, es tui.EntrySnapshot) chat.ChatItem {
	it.Kind = "notice"
	body := es.Data.Text
	if body == "" && es.View != nil {
		body = strings.Join(es.View.Render(80), "\n")
	}
	it.Markdown = ansi.Strip(body)
	it.Meta = map[string]string{"fallback": "true"}
	return it
}

// renderTranscriptMarkdown builds a pure Markdown transcript without touching
// RenderNow or the cell grid (works on render-less chat servers and blocks).
func renderTranscriptMarkdown(entries []tui.EntrySnapshot) string {
	var b strings.Builder
	for _, es := range entries {
		if imgPath, isPlaceholder := imagePlaceholderPath(es); isPlaceholder {
			_ = imgPath
			continue
		}
		text := ansi.Strip(es.Data.Text)
		switch {
		case es.RawKind == "tool":
			writeToolMarkdown(&b, es)
			continue
		case es.RawKind == "clarify":
			if snap, ok := es.RawSummary.(tui.ClarifyCardSnapshot); ok {
				text = snap.Question
			}
			b.WriteString("### Clarification\n\n" + text + "\n\n")
			continue
		}
		heading := transcriptHeadingForType(es.Data.Type)
		if heading == "" || text == "" {
			continue
		}
		b.WriteString(heading + "\n\n")
		if isPreformattedEntry(es) {
			b.WriteString("```text\n" + text + "\n```\n\n")
		} else {
			b.WriteString(text + "\n\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func writeToolMarkdown(b *strings.Builder, es tui.EntrySnapshot) {
	snap, ok := es.RawSummary.(tui.ToolSnapshot)
	if !ok {
		return
	}
	b.WriteString("### Tool: " + ansi.Strip(snap.Name) + "\n\n```text\n")
	b.WriteString(ansi.Strip(snap.ArgsText))
	b.WriteString("\n```\n\n```text\n" + ansi.Strip(snap.Output) + "\n```\n\n")
}

func transcriptHeadingForType(t tui.ConsoleItemType) string {
	switch t {
	case tui.ConsoleUserMessage:
		return "## You"
	case tui.ConsoleAssistantMessage:
		return "## Assistant"
	case tui.ConsoleThinkingBlock, tui.ConsoleCompanionThinkingBlock:
		return "### Thinking"
	case tui.ConsoleAgentMessage, tui.ConsoleCompanionMessage:
		return "### Agent"
	case tui.ConsoleSystemMessage, tui.ConsoleInfoMessage:
		return "### System"
	default:
		return "### Notice"
	}
}
