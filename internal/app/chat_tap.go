// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/internal/webui"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
)

const steeringNoticeCategory = "system-notification"

func isNoticeSteeringEntry(e agentic.SteeringEntry) bool {
	return e.Metadata != nil && e.Metadata["category"] == steeringNoticeCategory
}

// steeringItemsFromQueue projects non-notice steering entries with their RAW
// sq.pending index (never a compacted visible index).
func steeringItemsFromQueue(snap []agentic.SteeringEntry) []chat.SteeringItem {
	out := make([]chat.SteeringItem, 0, len(snap))
	for i, e := range snap {
		if isNoticeSteeringEntry(e) {
			continue
		}
		out = append(out, chat.SteeringItem{Index: i, Text: ansi.Strip(e.Text), Source: "steering"})
	}
	return out
}

// chatTap feeds semantic Projector ops from conversation/status mutations on
// commandLoop. Before seedFullOnLoop runs, active is false and it is inert.
type chatTap struct {
	app    *App
	runner chat.CommandLoopRunner
	proj   *chat.Projector
	clock  chat.Clock

	// All fields below are commandLoop-only (except atomic flags/channels).
	active              bool
	closed              atomic.Bool
	prevItems           map[string]chat.ChatItem
	prevOrder           []string
	itemTurnIDs         map[int]string
	firstSeenMS         map[int]int64
	itemIDToAttachments map[int][]chat.AttachmentRef
	toolFullOutputs     map[string]string
	toolLatched         map[string]bool

	activeTurnID        string
	turnCounter         int
	turnBusy            bool
	lastTurnCancelled   bool
	lastSessionID       string
	expectedRotateHint  string
	lastStatus          chat.StatusView
	lastSteerSig        string
	lastSteerTargetsSig string
	lastModel           chat.ModelView
	lastAvailableModels []chat.ModelOption
	lastMode            string
	lastAutonomy        string
	lastTools           []chat.ToolOption
	lastSpinner         *chat.SpinnerView
	activeGoal          *chat.GoalCard
	lastGen             int
	fallbackTotal       int

	tickerStop chan struct{}
	tickerDone chan struct{}
	tickerOnce sync.Once
}

func newChatTap(app *App, runner chat.CommandLoopRunner, proj *chat.Projector, clock chat.Clock) *chatTap {
	return &chatTap{
		app:                 app,
		runner:              runner,
		proj:                proj,
		clock:               clock,
		prevItems:           make(map[string]chat.ChatItem),
		itemTurnIDs:         make(map[int]string),
		firstSeenMS:         make(map[int]int64),
		itemIDToAttachments: make(map[int][]chat.AttachmentRef),
		toolFullOutputs:     make(map[string]string),
		toolLatched:         make(map[string]bool),
		tickerStop:          make(chan struct{}),
	}
}

func (t *chatTap) nowMS() int64 {
	if t.clock != nil {
		return t.clock.Now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func (t *chatTap) post(fn func()) {
	if t.runner != nil {
		t.runner.Apply(fn)
		return
	}
	t.app.apply(fn)
}

// --- Lookup helpers used by chat_serialize.go (commandLoop only) ---

func (t *chatTap) refForImagePath(path string) (chat.AttachmentRef, bool) {
	if t.app != nil && t.app.subs != nil && t.app.subs.chatRT != nil {
		if srv := t.app.subs.chatRT.chatServer(); srv != nil {
			return srv.RefForStoredImagePath(path)
		}
	}
	return chat.AttachmentRef{}, false
}

func (t *chatTap) createdMSFor(msgID int, fallback int64) int64 {
	if ms, ok := t.firstSeenMS[msgID]; ok {
		return ms
	}
	t.firstSeenMS[msgID] = fallback
	return fallback
}

func (t *chatTap) turnIDForMsg(msgID int, currentTurnID string) string {
	if tid, ok := t.itemTurnIDs[msgID]; ok {
		return tid
	}
	if currentTurnID == "" {
		return ""
	}
	// Only messages created after the last projected baseline belong to the
	// live turn. Previously restored history has no persisted turn metadata
	// and must stay ungrouped instead of being absorbed into the next turn.
	if msgID <= t.projectedMaxMsgID() {
		return ""
	}
	t.itemTurnIDs[msgID] = currentTurnID
	return currentTurnID
}

// projectedMaxMsgID is the highest numeric conversation message ID already
// recorded in the last projection. Conversation IDs are monotonic, so an ID at
// or below this watermark predates the current turn.
func (t *chatTap) projectedMaxMsgID() int {
	maxID := 0
	for _, raw := range t.prevOrder {
		id, err := strconv.Atoi(raw)
		if err == nil && id > maxID {
			maxID = id
		}
	}
	return maxID
}

func (t *chatTap) wasToolTruncated(itemID string) bool {
	if prev, ok := t.prevItems[itemID]; ok && prev.Tool != nil {
		return prev.Tool.OutputTruncated
	}
	return t.toolLatched[itemID]
}

func (t *chatTap) setToolFullOutput(itemID, full string) {
	t.toolFullOutputs[itemID] = full
}

// --- Lifecycle ---

func (t *chatTap) seedFullOnLoop() error {
	if t == nil || t.closed.Load() || t.app == nil || t.app.subs == nil || t.proj == nil {
		return nil
	}
	t.resetSessionScopedMaps()
	if ca := t.app.chatActions; ca != nil {
		ca.refreshCompletionCatalogOnLoop()
	}
	items, fallbacks := projectConversationEntries(t.app, t)
	if fallbacks > 0 {
		t.fallbackTotal += fallbacks
		t.proj.IncFallbackItems(fallbacks)
	}
	t.lastSessionID = t.app.liveSessionID()
	if t.lastSessionID != "" {
		t.proj.SetSessionID(t.lastSessionID)
	}
	t.turnBusy = t.app.subs.agentMgr != nil && t.app.subs.agentMgr.IsBusy()
	if t.turnBusy && t.activeTurnID == "" {
		t.activeTurnID = t.mintTurnID()
	}

	t.proj.ResetHistoryWithOutputs(items, "restore", t.fullOutputsForTools(items))
	t.seedNonItemMirrorsOnLoop(items)
	t.recordProjectedState(items)
	t.active = true
	t.startTicker()
	return nil
}

func (t *chatTap) resetSessionScopedMaps() {
	t.itemTurnIDs = make(map[int]string)
	t.firstSeenMS = make(map[int]int64)
	t.itemIDToAttachments = make(map[int][]chat.AttachmentRef)
	t.toolFullOutputs = make(map[string]string)
	t.toolLatched = make(map[string]bool)
}

func (t *chatTap) mintTurnID() string {
	t.turnCounter++
	epoch := t.proj.CurrentEpoch()
	if len(epoch) > 8 {
		epoch = epoch[:8]
	}
	return "t_" + epoch + "_" + strconv.Itoa(t.turnCounter)
}

func (t *chatTap) fullOutputsForTools(items []chat.ChatItem) map[string]string {
	out := make(map[string]string)
	for _, it := range items {
		if it.Kind == "tool" {
			out[it.ID] = t.toolFullOutputs[it.ID]
		}
	}
	return out
}

func (t *chatTap) seedNonItemMirrorsOnLoop(_ []chat.ChatItem) {
	subs := t.app.subs
	st := buildStatusView(t.app)
	mv := modelViewForApp(subs)
	modeW, autoW := modeAndAutonomyForApp(subs)
	majors := majorsForApp(subs)

	avail := availableModelsForApp(subs)
	var ops []chat.Op
	sp := spinnerViewForApp(t.app)
	if spinnerChangedSince(t.lastSpinner, sp) {
		t.lastSpinner = sp
	}
	ops = append(ops, chat.Op{Op: chat.OpSpinnerChanged, Data: mustRawJSON(spinnerOpData(sp))})
	ops = append(ops, chat.Op{Op: chat.OpModelChanged, Data: mustRawJSON(modelChangedOpData(mv, avail))})
	ops = append(ops, chat.Op{Op: chat.OpModeChanged, Data: mustRawJSON(map[string]any{
		"mode": modeW, "autonomy": autoW,
		"major": st.Major, "autonomy_level": st.AutonomyLevel,
	})})
	ops = append(ops, chat.Op{Op: chat.OpStatusChanged, Data: mustRawJSON(statusViewToPatch(st))})
	seedSteer := steeringItemsForApp(t.app)
	ops = append(ops, chat.Op{Op: chat.OpSteeringChanged, Data: mustRawJSON(map[string]any{
		"items": seedSteer, "followups": followupsForApp(t.app),
	})})
	ops = append(ops, chat.Op{Op: chat.OpSessionsChanged, Data: mustRawJSON(map[string]any{
		"sessions": sessionsForApp(t.app),
	})})
	toolList := toolOptionsForApp(subs)
	ops = append(ops, chat.Op{Op: chat.OpToolsChanged, Data: mustRawJSON(map[string]any{
		"tools": toolList,
	})})
	steerTargets := steerTargetsForApp(t.app)
	ops = append(ops, chat.Op{Op: chat.OpSteerTargetsChanged, Data: mustRawJSON(map[string]any{
		"targets": steerTargets,
	})})
	t.proj.Emit(ops)
	t.proj.SetBranches(branchNodesForApp(subs))
	t.proj.SetPluginHotkeys(pluginHotkeysForApp(subs))
	t.proj.SetMajors(majors)

	t.lastStatus = st
	t.lastSteerSig = steeringItemsSig(seedSteer)
	t.lastSteerTargetsSig = steerTargetsSig(steerTargets)
	t.lastModel = mv
	t.lastAvailableModels = avail
	t.lastMode = modeW
	t.lastAutonomy = autoW
	t.lastTools = toolList
}

func (t *chatTap) recordProjectedState(items []chat.ChatItem) {
	next := make(map[string]chat.ChatItem, len(items))
	order := make([]string, 0, len(items))
	for _, it := range items {
		next[it.ID] = it
		order = append(order, it.ID)
	}
	t.prevItems = next
	t.prevOrder = order
	if t.app != nil && t.app.subs != nil && t.app.subs.chat != nil {
		t.lastGen = t.app.subs.chat.Generation()
	}
}

// rotationSeedOnLoop builds a RotationSeed on commandLoop (no projector lock held).
func (t *chatTap) rotationSeedOnLoop() chat.RotationSeed {
	if t == nil || t.app == nil || t.app.subs == nil {
		return chat.RotationSeed{
			Items: []chat.ChatItem{}, Steering: []chat.SteeringItem{}, Followups: []chat.SteeringItem{},
			SteerTargets: chat.DefaultSteerTargets(),
			Sessions:     []chat.SessionEntryMeta{}, Branches: []chat.BranchNode{}, ThinkingLevels: thinkingLevelsStrings(),
			AvailableModels: []chat.ModelOption{}, Tools: []chat.ToolOption{}, PluginHotkeys: []string{},
		}
	}
	t.resetSessionScopedMaps()
	if ca := t.app.chatActions; ca != nil {
		ca.resetFollowupsOnLoop()
	}
	items, fallbacks := projectConversationEntries(t.app, t)
	if fallbacks > 0 {
		t.fallbackTotal += fallbacks
	}
	t.recordProjectedState(items)
	t.lastSessionID = t.app.liveSessionID()

	subs := t.app.subs
	st := buildStatusView(t.app)
	mv := modelViewForApp(subs)
	avail := availableModelsForApp(subs)
	modeW, autoW := modeAndAutonomyForApp(subs)
	majors := majorsForApp(subs)
	t.lastStatus, t.lastModel = st, mv
	t.lastAvailableModels = avail
	t.lastMode, t.lastAutonomy = modeW, autoW
	t.turnBusy = subs.agentMgr != nil && subs.agentMgr.IsBusy()
	t.lastSpinner = spinnerViewForApp(t.app)

	theme := webui.ChatThemePayload(tui.TheTheme)
	toolList := toolOptionsForApp(subs)
	steerTargets := steerTargetsForApp(t.app)
	t.lastTools = toolList
	t.lastSteerTargetsSig = steerTargetsSig(steerTargets)
	return chat.RotationSeed{
		Items:           items,
		Status:          st,
		Model:           mv,
		AvailableModels: avail,
		Tools:           toolList,
		ThinkingLevels:  thinkingLevelsStrings(),
		Mode:            modeW,
		Autonomy:        autoW,
		Major:           st.Major,
		AutonomyLevel:   st.AutonomyLevel,
		Majors:          majors,
		ActiveGoal:      t.activeGoal,
		Steering:        steeringItemsForApp(t.app),
		Followups:       followupsForApp(t.app),
		SteerTargets:    steerTargets,
		Sessions:        sessionsForApp(t.app),
		Branches:        branchNodesForApp(subs),
		PluginHotkeys:   pluginHotkeysForApp(subs),
		PluginSegments:  pluginSegmentsForApp(subs),
		Theme:           theme,
		Spinner:         t.lastSpinner,
	}
}

// steerTargetsForApp projects the chat steering targets: "main" alone, plus the
// live orchestration run's real targets (broadcast "all", the orchestrator and
// each attached agent) while a steerable run is active. A finished run keeps its
// view attached but can no longer be steered, so its targets drop out.
func steerTargetsForApp(app *App) []chat.AgentInfo {
	targets := chat.DefaultSteerTargets()
	if app == nil || app.subs == nil {
		return targets
	}
	v := app.subs.agentView
	if v == nil || !v.Active() || v.Finished() || !orchRuntimeRunning(liveOrchRuntime(app.subs)) {
		return targets
	}
	for _, id := range v.SteerTargets() {
		if id == "" || id == "main" {
			continue
		}
		targets = append(targets, chat.AgentInfo{Name: id, Role: orchRoleLabel(v, id), Status: "running"})
	}
	return targets
}

// steerTargetsSig fingerprints a target list for change detection.
func steerTargetsSig(targets []chat.AgentInfo) string {
	sig := strconv.Itoa(len(targets)) + ":"
	for _, t := range targets {
		sig += t.Name + "|" + t.Role + "|" + t.Status + ";"
	}
	return sig
}

func steeringItemsForApp(app *App) []chat.SteeringItem {
	if app == nil || app.subs == nil || app.subs.agentMgr == nil {
		return []chat.SteeringItem{}
	}
	sq := app.subs.agentMgr.SteeringQueue()
	if sq == nil {
		return []chat.SteeringItem{}
	}
	return steeringItemsFromQueue(sq.Snapshot())
}

func followupsForApp(app *App) []chat.SteeringItem {
	if app == nil || app.chatActions == nil {
		return []chat.SteeringItem{}
	}
	return app.chatActions.followupItems()
}

func sessionsForApp(app *App) []chat.SessionEntryMeta {
	if app == nil || app.chatActions == nil {
		return []chat.SessionEntryMeta{}
	}
	return app.chatActions.sessionsSnapshot()
}
func pluginSegmentsForApp(subs *subsystems) []chat.PluginSegmentView {
	if subs == nil || subs.footer == nil {
		return []chat.PluginSegmentView{}
	}
	segments := subs.footer.Data().PluginSegments
	views := make([]chat.PluginSegmentView, 0, len(segments))
	for _, segment := range segments {
		views = append(views, chat.PluginSegmentView{ID: segment.ID, Text: segment.Text, Priority: segment.Priority})
	}
	return views
}

func pluginHotkeysForApp(subs *subsystems) []string {
	if subs == nil || subs.tuiEngine == nil {
		return []string{}
	}
	names := subs.tuiEngine.PluginHotkeyNames()
	if names == nil {
		return []string{}
	}
	return names
}

func (t *chatTap) startTicker() {
	t.tickerOnce.Do(func() {
		t.tickerDone = make(chan struct{})
		go func() {
			defer close(t.tickerDone)
			ticker := time.NewTicker(40 * time.Millisecond)
			defer ticker.Stop()
			var stopped <-chan struct{}
			if t.app.subs.tuiEngine != nil {
				stopped = t.app.subs.tuiEngine.Stopped()
			}
			for {
				select {
				case <-t.tickerStop:
					return
				case <-stopped:
					return
				case <-ticker.C:
					t.post(func() { t.flushTickOnLoop() })
				}
			}
		}()
	})
}

func (t *chatTap) close() {
	if t == nil {
		return
	}
	if t.closed.CompareAndSwap(false, true) {
		close(t.tickerStop)
	}
	if t.tickerDone != nil {
		<-t.tickerDone
	}
}

func (t *chatTap) flushTickOnLoop() {
	if t == nil || !t.active || t.closed.Load() || t.app == nil || t.app.subs == nil {
		return
	}
	if !t.isDirtyForTick() {
		return
	}
	t.flushOnLoop()
}

func (t *chatTap) isDirtyForTick() bool {
	subs := t.app.subs
	if subs.chat != nil && subs.chat.Generation() != t.lastGen {
		return true
	}
	busy := subs.agentMgr != nil && subs.agentMgr.IsBusy()
	if busy != t.turnBusy {
		return true
	}
	if spinnerChangedSince(t.lastSpinner, spinnerViewForApp(t.app)) {
		return true
	}
	if t.app.isCommandBusy() != t.lastStatus.CommandBusy {
		return true
	}
	return t.app.liveSessionID() != t.lastSessionID || steeringItemsSig(steeringItemsForApp(t.app)) != t.lastSteerSig ||
		steerTargetsSig(steerTargetsForApp(t.app)) != t.lastSteerTargetsSig
}

// --- Event boundary hooks (called on commandLoop via App.apply) ---

func (t *chatTap) afterAgentBatch(items []event.AgentEvent) {
	if t == nil || !t.active || t.closed.Load() || t.app == nil {
		return
	}
	for i := range items {
		u := items[i].GoalUpdate
		if u == nil {
			continue
		}
		if u.Snapshot != nil {
			t.activeGoal = goalCardFromSnapshot(*u.Snapshot, t.nowMS())
		} else {
			t.activeGoal = nil
		}
	}
	t.flushOnLoop()
}

func (t *chatTap) afterChatBatch() {
	if t == nil || !t.active || t.closed.Load() || t.app == nil {
		return
	}
	t.flushOnLoop()
}

func (t *chatTap) afterFooterBatch() {
	if t == nil || !t.active || t.closed.Load() || t.app == nil {
		return
	}
	t.flushOnLoop()
}

func (t *chatTap) afterControl() {
	if t == nil || !t.active || t.closed.Load() || t.app == nil {
		return
	}
	t.flushOnLoop()
}

func (t *chatTap) afterCommandBoundary() {
	if t == nil || !t.active || t.closed.Load() || t.app == nil {
		return
	}
	t.consumePendingRestoreRotateOnLoop()
	if t.proj != nil {
		t.proj.SetBranches(branchNodesForApp(t.app.subs))
		t.proj.SetPluginHotkeys(pluginHotkeysForApp(t.app.subs))
	}
	if ca := t.app.chatActions; ca != nil {
		ca.refreshCompletionCatalogIfChangedOnLoop()
	}
	t.flushOnLoop()
	if ca := t.app.chatActions; ca != nil {
		ca.maybeDrainFollowupsOnLoop()
	}
}

func (t *chatTap) markTurnCancelledOnLoop() {
	t.lastTurnCancelled = true
	if t.app != nil && t.app.chatActions != nil {
		// Stopping stays false in StatusView; StatusPatch keeps Busy until turn.finished.
	}
}

func (t *chatTap) consumeRotateHint() string {
	hint := t.expectedRotateHint
	t.expectedRotateHint = ""
	if hint == "" {
		hint = "external"
	}
	return hint
}

// --- Main flush on commandLoop ---

type flushViewSnapshot struct {
	items        []chat.ChatItem
	st           chat.StatusView
	mv           chat.ModelView
	avail        []chat.ModelOption
	modeW        string
	autoW        string
	tools        []chat.ToolOption
	turnOps      []chat.Op
	mirrorOps    []chat.Op
	turnFinished bool
	busy         bool
}

func (t *chatTap) canFlushOnLoop() bool {
	return t != nil && t.active && !t.closed.Load() &&
		t.app != nil && t.app.subs != nil && t.proj != nil
}

func (t *chatTap) beginTurnOpsOnLoop(busy bool) []chat.Op {
	if t.turnBusy || !busy {
		return nil
	}
	t.activeTurnID = t.mintTurnID()
	t.lastTurnCancelled = false
	return []chat.Op{{Op: chat.OpTurnStarted, Data: mustRawJSON(map[string]any{
		"turn_id": t.activeTurnID, "started_at_ms": t.nowMS(),
	})}}
}

func (t *chatTap) flushHistoryResetOnLoop(snap flushViewSnapshot) {
	reason := resetReasonForItems(t.prevOrder, snap.items)
	fullOuts := t.fullOutputsForTools(snap.items)
	t.proj.ResetHistoryWithOutputs(snap.items, reason, fullOuts)
	var tailOps []chat.Op
	tailOps = append(tailOps, snap.turnOps...)
	if snap.turnFinished {
		tailOps = append(tailOps, t.turnFinishedOp())
	}
	tailOps = append(tailOps, snap.mirrorOps...)
	if len(tailOps) > 0 {
		t.proj.Emit(tailOps)
	}
	t.recordProjectedState(snap.items)
	t.finishFlushCommon(snap.st, snap.mv, snap.avail, snap.modeW, snap.autoW, snap.tools, snap.turnFinished, snap.busy)
}

func (t *chatTap) flushIncrementalOnLoop(snap flushViewSnapshot) {
	diff := t.diffItems(snap.items)
	batch := make([]chat.Op, 0, len(snap.turnOps)+len(diff.ops)+len(snap.mirrorOps)+1)
	batch = append(batch, snap.turnOps...)
	batch = append(batch, diff.ops...)
	if snap.turnFinished {
		batch = append(batch, t.turnFinishedOp())
	}
	batch = append(batch, snap.mirrorOps...)
	if len(batch) > 0 {
		t.proj.EmitWithToolOutputs(batch, diff.fullOuts)
	}
	if len(diff.quietFull) > 0 {
		t.proj.UpdateFullToolOutputs(diff.quietFull)
	}
	t.recordProjectedState(snap.items)
	t.pruneSideMaps(snap.items)
	t.finishFlushCommon(snap.st, snap.mv, snap.avail, snap.modeW, snap.autoW, snap.tools, snap.turnFinished, snap.busy)
}

func (t *chatTap) flushOnLoop() {
	if !t.canFlushOnLoop() || t.checkSessionRotationOnLoop() {
		return
	}
	subs := t.app.subs
	busy := subs.agentMgr != nil && subs.agentMgr.IsBusy()
	turnOps := t.beginTurnOpsOnLoop(busy)
	turnFinished := t.turnBusy && !busy

	items, fallbacks := projectConversationEntries(t.app, t)
	if fallbacks > 0 {
		t.fallbackTotal += fallbacks
		t.proj.IncFallbackItems(fallbacks)
	}

	st := buildStatusView(t.app)
	mv := modelViewForApp(subs)
	avail := availableModelsForApp(subs)
	modeW, autoW := modeAndAutonomyForApp(subs)
	tools := toolOptionsForApp(subs)
	snap := flushViewSnapshot{
		items: items, st: st, mv: mv, avail: avail, modeW: modeW, autoW: autoW, tools: tools,
		turnOps: turnOps, mirrorOps: t.buildMirrorOps(st, mv, avail, modeW, autoW, tools),
		turnFinished: turnFinished, busy: busy,
	}
	if t.needsHistoryReset(items) {
		t.flushHistoryResetOnLoop(snap)
		return
	}
	t.flushIncrementalOnLoop(snap)
}

func (t *chatTap) finishFlushCommon(st chat.StatusView, mv chat.ModelView, avail []chat.ModelOption, modeW, autoW string, tools []chat.ToolOption, turnFinished, busy bool) {
	t.lastStatus = st
	t.lastModel = mv
	t.lastAvailableModels = avail
	t.lastMode, t.lastAutonomy = modeW, autoW
	t.lastTools = tools
	t.turnBusy = busy
	if turnFinished {
		t.activeTurnID = ""
		t.lastTurnCancelled = false
	}
	if turnFinished && t.app.chatActions != nil {
		// A prompt turn writes new conversation events into the active session
		// file without running a slash command; refresh the session catalog so
		// the sidebar lists this session once it has real content.
		t.app.chatActions.requestSessionsRefresh()
		t.app.chatActions.maybeDrainFollowupsOnLoop()
	}
}

func (t *chatTap) checkSessionRotationOnLoop() bool {
	liveSID := t.app.liveSessionID()
	if liveSID == t.lastSessionID {
		return false
	}
	if t.app.isCommandBusy() && t.expectedRotateHint == "restore" {
		// Restore command is mid-flight: defer rotation to command completion
		// so no half-replayed items are emitted into the outgoing epoch.
		t.lastSessionID = liveSID
		return true
	}
	if t.proj.LiveSessionID() == liveSID {
		t.lastSessionID = liveSID
		return false
	}
	hint := t.consumeRotateHint()
	if t.app.subs.chatRT != nil {
		if srv := t.app.subs.chatRT.chatServer(); srv != nil {
			srv.BumpSessionGenOnLoop(hint)
			t.lastSessionID = liveSID
			// Refresh side-map full outputs after rotation reset.
			t.proj.UpdateFullToolOutputs(t.toolFullOutputs)
			return true
		}
	}
	t.lastSessionID = liveSID
	return false
}

// consumePendingRestoreRotateOnLoop rotates once after a restore command
// finishes, including same-name restores where liveSID string never changes
// (spec §20: restore always produces a fresh epoch with reason "restore").
func (t *chatTap) consumePendingRestoreRotateOnLoop() {
	if t == nil || t.expectedRotateHint != "restore" || t.app == nil || t.app.isCommandBusy() {
		return
	}
	t.expectedRotateHint = ""
	if t.app.subs != nil && t.app.subs.chatRT != nil {
		if srv := t.app.subs.chatRT.chatServer(); srv != nil {
			srv.BumpSessionGenOnLoop("restore")
			t.lastSessionID = t.app.liveSessionID()
			t.proj.UpdateFullToolOutputs(t.toolFullOutputs)
			return
		}
	}
	// Fallback without chat.Server: rebuild history baseline on projector.
	items, _ := projectConversationEntries(t.app, t)
	t.resetSessionScopedMaps()
	if t.proj != nil {
		t.proj.ResetHistoryWithOutputs(items, "restore", t.fullOutputsForTools(items))
	}
	t.recordProjectedState(items)
	t.lastSessionID = t.app.liveSessionID()
}

func (t *chatTap) turnFinishedOp() chat.Op {
	status := "ok"
	if t.lastTurnCancelled {
		status = "cancelled"
	}
	return chat.Op{Op: chat.OpTurnFinished, Data: mustRawJSON(map[string]any{
		"turn_id": t.activeTurnID, "status": status, "finished_at_ms": t.nowMS(),
	})}
}

// spinnerChangedSince reports whether sp differs from the last projected
// spinner view (pointer-free compare on the wire-significant fields).
func spinnerChangedSince(last, sp *chat.SpinnerView) bool {
	if (last == nil) != (sp == nil) {
		return true
	}
	if last == nil {
		return false
	}
	if last.Active != sp.Active || last.Interval != sp.Interval || len(last.Frames) != len(sp.Frames) {
		return true
	}
	for i := range sp.Frames {
		if last.Frames[i] != sp.Frames[i] {
			return true
		}
	}
	return false
}

func (t *chatTap) buildMirrorOps(st chat.StatusView, mv chat.ModelView, avail []chat.ModelOption, modeW, autoW string, tools []chat.ToolOption) []chat.Op {
	var ops []chat.Op
	if sp := spinnerViewForApp(t.app); spinnerChangedSince(t.lastSpinner, sp) {
		t.lastSpinner = sp
		ops = append(ops, chat.Op{Op: chat.OpSpinnerChanged, Data: mustRawJSON(spinnerOpData(sp))})
	}
	if patch, changed := statusPatchDiff(t.lastStatus, st); changed {
		ops = append(ops, chat.Op{Op: chat.OpStatusChanged, Data: mustRawJSON(patch)})
	}
	if mv != t.lastModel || !modelOptionsEqual(avail, t.lastAvailableModels) {
		ops = append(ops, chat.Op{Op: chat.OpModelChanged, Data: mustRawJSON(modelChangedOpData(mv, avail))})
	}
	if modeW != t.lastMode || autoW != t.lastAutonomy {
		ops = append(ops, chat.Op{Op: chat.OpModeChanged, Data: mustRawJSON(map[string]any{
			"mode": modeW, "autonomy": autoW,
			"major": st.Major, "autonomy_level": st.AutonomyLevel,
		})})
	}
	curSteer := steeringItemsForApp(t.app)
	if sig := steeringItemsSig(curSteer); sig != t.lastSteerSig {
		t.lastSteerSig = sig
		ops = append(ops, chat.Op{Op: chat.OpSteeringChanged, Data: mustRawJSON(map[string]any{
			"items": curSteer, "followups": followupsForApp(t.app),
		})})
	}
	if curTargets := steerTargetsForApp(t.app); steerTargetsSig(curTargets) != t.lastSteerTargetsSig {
		t.lastSteerTargetsSig = steerTargetsSig(curTargets)
		ops = append(ops, chat.Op{Op: chat.OpSteerTargetsChanged, Data: mustRawJSON(map[string]any{
			"targets": curTargets,
		})})
	}
	// The catalogue is mirrored for changes that did not go through tool.set:
	// /tools, /config → Tools and a config reload all land here.
	if !slices.Equal(tools, t.lastTools) {
		ops = append(ops, chat.Op{Op: chat.OpToolsChanged, Data: mustRawJSON(map[string]any{
			"tools": tools,
		})})
	}
	return ops
}

func steeringItemsSig(items []chat.SteeringItem) string {
	sig := strconv.Itoa(len(items)) + ":"
	for _, it := range items {
		sig += strconv.Itoa(it.Index) + "|" + strconv.Itoa(len(it.Text)) + "|" + it.Text
	}
	return sig
}

func (t *chatTap) needsHistoryReset(items []chat.ChatItem) bool {
	if len(t.prevItems) == 0 {
		return false
	}
	if len(items) == 0 {
		return true
	}
	curSet := make(map[string]bool, len(items))
	for _, it := range items {
		curSet[it.ID] = true
	}
	prevOrder := t.prevOrder
	// Non-tail removal: a removed previous ID appears before some surviving ID.
	lastSurvivingPrevIdx := -1
	for i := len(prevOrder) - 1; i >= 0; i-- {
		if curSet[prevOrder[i]] {
			lastSurvivingPrevIdx = i
			break
		}
	}
	for i := 0; i < lastSurvivingPrevIdx; i++ {
		if !curSet[prevOrder[i]] {
			return true
		}
	}
	// Reorder of surviving IDs.
	prevCommon := make([]string, 0, len(items))
	for _, id := range prevOrder {
		if curSet[id] {
			prevCommon = append(prevCommon, id)
		}
	}
	curCommon := make([]string, 0, len(items))
	for _, it := range items {
		if _, wasPrev := t.prevItems[it.ID]; wasPrev {
			curCommon = append(curCommon, it.ID)
		}
	}
	return !reflect.DeepEqual(prevCommon, curCommon)
}

// resetReasonForItems classifies a same-epoch history reset (spec §9.9):
// "clear" when empty, "compact" when compaction replaced early entries with a
// new summary item (new ID absent from prevOrder while prevOrder[0] dropped),
// and "truncate" for a pure cut/reorder of previously projected IDs.
func resetReasonForItems(prevOrder []string, items []chat.ChatItem) string {
	if len(items) == 0 {
		return "clear"
	}
	prevSet := make(map[string]bool, len(prevOrder))
	for _, id := range prevOrder {
		prevSet[id] = true
	}
	firstID := ""
	if len(prevOrder) > 0 {
		firstID = prevOrder[0]
	}
	allPrev, firstSurvives := true, false
	for _, it := range items {
		if it.ID == firstID {
			firstSurvives = true
		}
		if !prevSet[it.ID] {
			allPrev = false
		}
	}
	if !allPrev && firstID != "" && !firstSurvives {
		return "compact"
	}
	return "truncate"
}

type itemDiffResult struct {
	ops       []chat.Op
	fullOuts  map[string]string
	quietFull map[string]string
}

func (t *chatTap) diffItems(items []chat.ChatItem) itemDiffResult {
	res := itemDiffResult{
		fullOuts:  make(map[string]string),
		quietFull: make(map[string]string),
	}
	curSet := make(map[string]bool, len(items))
	for idx, it := range items {
		curSet[it.ID] = true
		prev, exists := t.prevItems[it.ID]
		switch {
		case !exists:
			idxCopy := idx
			res.ops = append(res.ops, chat.Op{Op: chat.OpMessageUpsert, Data: mustRawJSON(map[string]any{
				"item": it, "index_hint": idxCopy,
			})})
			if it.Kind == "tool" {
				res.fullOuts[it.ID] = t.toolFullOutputs[it.ID]
			}
		case it.Kind == "tool" && prev.Kind == "tool" && it.Tool != nil && prev.Tool != nil:
			t.diffToolItem(prev, it, idx, &res)
		default:
			appendItemDiff(prev, it, idx, &res.ops)
		}
	}
	var removed []string
	for _, id := range t.prevOrder {
		if !curSet[id] {
			removed = append(removed, id)
		}
	}
	if len(removed) > 0 {
		res.ops = append(res.ops, chat.Op{Op: chat.OpMessageRemove, Data: mustRawJSON(map[string]any{
			"item_ids": removed,
		})})
	}
	return res
}

func (t *chatTap) diffToolItem(prev, next chat.ChatItem, idx int, res *itemDiffResult) {
	fullOut := t.toolFullOutputs[next.ID]
	alreadyLatched := t.toolLatched[next.ID] || prev.Tool.OutputTruncated
	nextInline, latched := capToolInlineOutput(*next.Tool, fullOut, alreadyLatched)
	next.Tool = &nextInline
	if latched {
		t.toolLatched[next.ID] = true
	}

	sameMeta := sameToolNonIOFields(*prev.Tool, nextInline)
	argsOK := strings.HasPrefix(nextInline.Args, prev.Tool.Args)
	prevTrunc := prev.Tool.OutputTruncated

	if !latched && !prevTrunc {
		if appendUnlatchedToolDiffOps(prev.Tool, nextInline, sameMeta, argsOK, res) {
			return
		}
	} else if latched && prevTrunc {
		if appendLatchedToolDiffOps(next.ID, prev.Tool, nextInline, fullOut, sameMeta, argsOK, res) {
			return
		}
	}
	idxCopy := idx
	res.ops = append(res.ops, chat.Op{Op: chat.OpMessageUpsert, Data: mustRawJSON(map[string]any{
		"item": next, "index_hint": idxCopy,
	})})
	res.fullOuts[next.ID] = fullOut
}

func appendUnlatchedToolDiffOps(prev *chat.ToolItem, next chat.ToolItem, sameMeta, argsOK bool, res *itemDiffResult) bool {
	if !sameMeta || !argsOK || !strings.HasPrefix(next.Output, prev.Output) {
		return false
	}
	if len(next.Args) > len(prev.Args) {
		res.ops = append(res.ops, toolAppendOp(next.ToolCallID, "args", prev.Args, next.Args))
	}
	if len(next.Output) > len(prev.Output) {
		res.ops = append(res.ops, toolAppendOp(next.ToolCallID, "output", prev.Output, next.Output))
	}
	return true
}

func appendLatchedToolDiffOps(itemID string, prev *chat.ToolItem, next chat.ToolItem, fullOut string, sameMeta, argsOK bool, res *itemDiffResult) bool {
	// Already latched: args may still append; output growth is side-map only.
	if !sameMeta || !argsOK {
		return false
	}
	if len(next.Args) > len(prev.Args) {
		res.ops = append(res.ops, toolAppendOp(next.ToolCallID, "args", prev.Args, next.Args))
	}
	if fullOut != prev.Output {
		res.quietFull[itemID] = fullOut
	}
	return true
}

func sameToolNonIOFields(a, b chat.ToolItem) bool {
	a.Output, b.Output = "", ""
	a.Args, b.Args = "", ""
	a.OutputTruncated, b.OutputTruncated = false, false
	a.OutputTotalBytes, b.OutputTotalBytes = 0, 0
	return reflect.DeepEqual(a, b)
}

func toolAppendOp(toolCallID, field, prev, next string) chat.Op {
	return chat.Op{Op: chat.OpToolAppend, Data: mustRawJSON(map[string]any{
		"tool_call_id": toolCallID,
		"field":        field,
		"from":         utf16LenStringLocal(prev),
		"text":         next[len(prev):],
	})}
}

func appendItemDiff(prev, next chat.ChatItem, idx int, ops *[]chat.Op) {
	a := prev
	b := next
	a.Markdown, b.Markdown = "", ""
	a.Thinking, b.Thinking = "", ""
	if !reflect.DeepEqual(a, b) ||
		!strings.HasPrefix(next.Markdown, prev.Markdown) ||
		!strings.HasPrefix(next.Thinking, prev.Thinking) {
		idxCopy := idx
		*ops = append(*ops, chat.Op{Op: chat.OpMessageUpsert, Data: mustRawJSON(map[string]any{
			"item": next, "index_hint": idxCopy,
		})})
		return
	}
	if len(next.Markdown) > len(prev.Markdown) {
		*ops = append(*ops, chat.Op{Op: chat.OpMessageAppend, Data: mustRawJSON(map[string]any{
			"item_id": next.ID, "field": "markdown",
			"from": utf16LenStringLocal(prev.Markdown), "text": next.Markdown[len(prev.Markdown):],
		})})
	}
	if len(next.Thinking) > len(prev.Thinking) {
		*ops = append(*ops, chat.Op{Op: chat.OpMessageAppend, Data: mustRawJSON(map[string]any{
			"item_id": next.ID, "field": "thinking",
			"from": utf16LenStringLocal(prev.Thinking), "text": next.Thinking[len(prev.Thinking):],
		})})
	}
}

func (t *chatTap) pruneSideMaps(items []chat.ChatItem) {
	liveMsg := make(map[int]bool, len(items))
	liveItem := make(map[string]bool, len(items))
	for _, it := range items {
		liveItem[it.ID] = true
		if id, err := strconv.Atoi(it.ID); err == nil {
			liveMsg[id] = true
		}
	}
	for id := range t.firstSeenMS {
		if !liveMsg[id] {
			delete(t.firstSeenMS, id)
			delete(t.itemTurnIDs, id)
			delete(t.itemIDToAttachments, id)
		}
	}
	for id := range t.toolFullOutputs {
		if !liveItem[id] {
			delete(t.toolFullOutputs, id)
			delete(t.toolLatched, id)
		}
	}
}
