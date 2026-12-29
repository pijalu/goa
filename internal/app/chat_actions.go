// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/webui/chat"
)

const (
	errLoopBusyMessage    = "command loop busy"
	errEmptyPromptMessage = "Prompt text or at least one attachment is required"

	maxFollowups         = 20
	maxAttachments       = 10
	maxAttachmentBytes   = 32 << 20
	maxFollowupTextBytes = 64 << 10
)

const errFollowupPausedNotice = "Follow-up auto-send paused after a delivery error. Use Send now or Remove on queued items."

var errLoopClosurePanic = errors.New("command loop closure panic")

type followupEntry struct {
	DisplayText     string
	ExpandedText    string
	ImagePaths      []string
	Refs            []chat.AttachmentRef
	ClientRequestID string
	OriginClientID  string
	CreatedAtMS     int64
}

type chatActions struct {
	app         *App
	runner      chat.CommandLoopRunner
	broker      *chat.InteractionBroker
	attachments chat.AttachmentResolver
	pager       chat.HistoryPager
	proj        *chat.Projector
	srvRef      func() *chat.Server
	tap         *chatTap
	clock       chat.Clock
	workdir     string
	evalRoot    string

	followups       []followupEntry
	followupsPaused bool
	closing         atomic.Bool

	argSem      chan struct{}
	compCatalog atomic.Pointer[completionCatalog]

	sessionsReqCh       chan struct{}
	sessionsStopCh      chan struct{}
	sessionsDoneCh      chan struct{}
	sessionsOnce        sync.Once
	workerStarted       atomic.Bool
	sessionsMu          sync.RWMutex
	sessionsCache       []chat.SessionEntryMeta
	lastEmittedSessions []chat.SessionEntryMeta
	lastEmittedInit     bool
	closeOnce           sync.Once
	// onSessionsPublished is an optional test notification hook invoked by the
	// sessions worker after each list build (never nil in production).
	onSessionsPublished func([]chat.SessionEntryMeta)
}

func newChatActions(app *App, runner chat.CommandLoopRunner, broker *chat.InteractionBroker, proj *chat.Projector, clock chat.Clock, projectRoot string) *chatActions {
	wd, er := canonicalWorkspaceRoots(projectRoot)
	ca := &chatActions{
		app:            app,
		runner:         runner,
		broker:         broker,
		proj:           proj,
		tap:            nil,
		clock:          clock,
		workdir:        wd,
		evalRoot:       er,
		argSem:         make(chan struct{}, 4),
		sessionsReqCh:  make(chan struct{}, 1),
		sessionsStopCh: make(chan struct{}),
		sessionsDoneCh: make(chan struct{}),
		sessionsCache:  []chat.SessionEntryMeta{},
		followups:      []followupEntry{},
	}
	if proj != nil {
		ca.pager = proj
	}
	return ca
}

func canonicalWorkspaceRoots(root string) (string, string) {
	if root == "" {
		return "", ""
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = filepath.Clean(root)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return filepath.Clean(abs), filepath.Clean(abs)
	}
	return resolved, resolved
}

func (ca *chatActions) applyRunner(fn func()) {
	if ca.runner != nil {
		ca.runner.Apply(fn)
		return
	}
	if ca.app != nil {
		ca.app.apply(fn)
		return
	}
	fn()
}

func (ca *chatActions) server() *chat.Server {
	if ca == nil {
		return nil
	}
	if ca.srvRef != nil {
		return ca.srvRef()
	}
	return nil
}

func (ca *chatActions) attachmentResolver() chat.AttachmentResolver {
	if ca.attachments != nil {
		return ca.attachments
	}
	return ca.server()
}

func (ca *chatActions) nowMS() int64 {
	if ca.clock != nil {
		return ca.clock.Now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func runLoopClosureGuarded(ctx context.Context, done chan<- error, fn func() error) {
	if ctx.Err() != nil {
		select {
		case done <- ctx.Err():
		default:
		}
		return
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[chat] command loop closure panic: %v\n%s", r, debug.Stack())
			select {
			case done <- errLoopClosurePanic:
			default:
			}
		}
	}()
	done <- fn()
}

func runOnLoopBudget(runner chat.CommandLoopRunner, ctx context.Context, budget time.Duration, fn func() error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	done := make(chan error, 1)
	run := func() { runLoopClosureGuarded(ctx, done, fn) }
	if runner != nil {
		runner.Apply(run)
	} else {
		run()
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return chat.NewActionError("command_loop_busy", errLoopBusyMessage)
	}
}

func (ca *chatActions) runOnLoop(ctx context.Context, budget time.Duration, fn func() error) error {
	return runOnLoopBudget(ca.runner, ctx, budget, fn)
}

func staleSessionError() *chat.ActionError {
	return chat.NewActionError("stale_session", "session changed since prompt was composed")
}

// --- Follow-up queue helpers (commandLoop only unless noted) ---

func (ca *chatActions) followupItems() []chat.SteeringItem {
	out := make([]chat.SteeringItem, 0, len(ca.followups))
	for i, fe := range ca.followups {
		out = append(out, chat.SteeringItem{Index: i, Text: fe.DisplayText, Source: "followup"})
	}
	return out
}

func (ca *chatActions) resetFollowupsOnLoop() {
	ca.followups = nil
	ca.followupsPaused = false
}

func (ca *chatActions) emitSteeringChanged() {
	if ca.proj == nil {
		return
	}
	ca.proj.Emit([]chat.Op{{
		Op: chat.OpSteeringChanged,
		Data: mustRawJSON(map[string]any{
			"items":     steeringItemsForApp(ca.app),
			"followups": ca.followupItems(),
		}),
	}})
}

func (ca *chatActions) emitFollowupsChanged() {
	if ca.proj == nil {
		return
	}
	ca.proj.Emit([]chat.Op{{
		Op:   chat.OpFollowupsChanged,
		Data: mustRawJSON(map[string]any{"items": ca.followupItems()}),
	}})
}

func (ca *chatActions) emitWarningNotice(text string) {
	if ca.proj == nil {
		return
	}
	ca.proj.Emit([]chat.Op{{
		Op:   chat.OpNotice,
		Data: mustRawJSON(map[string]any{"level": "warning", "text": text}),
	}})
}

func (ca *chatActions) emitPrefill(callerClientID, text, mode string) {
	if ca.proj == nil {
		return
	}
	ca.proj.Emit([]chat.Op{{
		Op:             chat.OpComposerPrefill,
		TargetClientID: callerClientID,
		Data:           mustRawJSON(map[string]any{"text": text, "mode": mode}),
	}})
}

func (ca *chatActions) insertFollowupAt(idx int, fe followupEntry) {
	if idx < 0 {
		idx = 0
	}
	if idx > len(ca.followups) {
		idx = len(ca.followups)
	}
	out := make([]followupEntry, 0, len(ca.followups)+1)
	out = append(out, ca.followups[:idx]...)
	out = append(out, fe)
	out = append(out, ca.followups[idx:]...)
	ca.followups = out
}

func (ca *chatActions) removeFollowupAt(idx int) followupEntry {
	fe := ca.followups[idx]
	ca.followups = append(ca.followups[:idx], ca.followups[idx+1:]...)
	return fe
}

// --- SubmitPrompt ---

type promptPrep struct {
	mode            string
	steerTarget     string
	displayText     string
	expandedAfterAt string
	expandedText    string
	agentSessionID  string
	imagePaths      []string
	refs            []chat.AttachmentRef
	unreadable      []string
	liveSID         string
}

func validatePromptTextFields(req chat.PromptRequest) error {
	if len(req.Text) > chat.MaxPromptTextBytes {
		return chat.NewActionError("text_too_large", "message exceeds 256 KiB limit")
	}
	if strings.IndexByte(req.Text, 0) >= 0 {
		return chat.NewActionError("validation_error", "text contains NUL")
	}
	if strings.TrimSpace(req.Text) == "" && len(req.AttachmentIDs) == 0 {
		return chat.NewActionError("validation_error", errEmptyPromptMessage)
	}
	if len(req.AttachmentIDs) > maxAttachments {
		return chat.NewActionError("invalid_attachment", "too many attachments (max 10)")
	}
	return nil
}

func (ca *chatActions) validatePromptRequest(req chat.PromptRequest) (mode, steerTarget string, err error) {
	mode = req.Mode
	if mode == "" {
		mode = "auto"
	}
	if mode != "auto" && mode != "steer" && mode != "queue" {
		return "", "", chat.NewActionError("validation_error", "mode must be auto, steer, or queue")
	}
	steerTarget = req.SteerTarget
	if steerTarget == "" {
		steerTarget = "main"
	}
	if err := validatePromptTextFields(req); err != nil {
		return "", "", err
	}
	liveSID := ca.app.liveSessionID()
	if req.ExpectedSessionID != "" && req.ExpectedSessionID != liveSID {
		return "", "", staleSessionError()
	}
	if steerTarget != "main" && len(req.AttachmentIDs) > 0 {
		return "", "", chat.NewActionError("invalid_attachment", "attachments can only be steered to main target")
	}
	return mode, steerTarget, nil
}

type promptAttachmentCollector struct {
	seenPath   map[string]bool
	seenRef    map[string]bool
	imagePaths []string
	refs       []chat.AttachmentRef
}

func newPromptAttachmentCollector(capHint int) *promptAttachmentCollector {
	return &promptAttachmentCollector{
		seenPath:   make(map[string]bool),
		seenRef:    make(map[string]bool),
		imagePaths: make([]string, 0, capHint),
		refs:       make([]chat.AttachmentRef, 0, capHint),
	}
}

func (c *promptAttachmentCollector) addImage(p string) {
	if p == "" {
		return
	}
	key := p
	if abs, err := filepath.Abs(p); err == nil {
		key = filepath.Clean(abs)
	}
	if c.seenPath[key] {
		return
	}
	c.seenPath[key] = true
	c.imagePaths = append(c.imagePaths, p)
}

func (c *promptAttachmentCollector) addRef(ref chat.AttachmentRef) {
	if ref.AttachmentID == "" || c.seenRef[ref.AttachmentID] {
		return
	}
	c.seenRef[ref.AttachmentID] = true
	c.refs = append(c.refs, ref)
}

func promptImageTotalBytes(paths []string) int64 {
	var totalBytes int64
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil {
			totalBytes += st.Size()
		}
	}
	return totalBytes
}

func (ca *chatActions) addInlineImageRefs(inlineImages []string, col *promptAttachmentCollector) {
	ar := ca.attachmentResolver()
	if ar == nil {
		return
	}
	for _, p := range inlineImages {
		if ref, ok := ar.RefForStoredImagePath(p); ok {
			col.addRef(ref)
		}
	}
}

func (ca *chatActions) resolveStoredAttachments(ids []string, liveSID string) ([]chat.ResolvedAttachment, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	ar := ca.attachmentResolver()
	if ar == nil {
		return nil, chat.NewActionError("attachment_not_found", "")
	}
	return ar.ResolveForPrompt(ids, liveSID)
}

func (ca *chatActions) resolvePromptAttachments(ctx context.Context, req chat.PromptRequest, prep *promptPrep) error {
	resolved, err := ca.resolveStoredAttachments(req.AttachmentIDs, prep.liveSID)
	if err != nil {
		return err
	}

	messageText, inlineImages, unreadable := splitUserInput(req.Text)
	prep.displayText = messageText
	prep.unreadable = unreadable

	col := newPromptAttachmentCollector(len(resolved) + len(inlineImages))
	for _, r := range resolved {
		col.addImage(r.Path)
		col.addRef(r.Ref)
	}
	for _, p := range inlineImages {
		col.addImage(p)
	}
	prep.imagePaths = col.imagePaths
	prep.refs = col.refs
	if len(prep.imagePaths) > maxAttachments {
		return chat.NewActionError("invalid_attachment", "too many attachments (max 10)")
	}
	if promptImageTotalBytes(prep.imagePaths) > maxAttachmentBytes {
		return chat.NewActionError("attachment_too_large", "attachments exceed 32 MiB total limit")
	}
	ca.addInlineImageRefs(inlineImages, col)
	return nil
}

func (ca *chatActions) runPromptExpansionOnLoop(ctx context.Context, prep *promptPrep) error {
	return ca.runOnLoop(ctx, 2*time.Second, func() error {
		a := ca.app
		if a == nil || a.subs == nil {
			return chat.NewActionError("session_ended", "no active session — start a new session")
		}
		prep.agentSessionID = prep.liveSID
		if prep.agentSessionID == "" && a.subs.agentMgr != nil {
			prep.agentSessionID = a.subs.agentMgr.SessionID()
		}
		s1 := a.expandSkillInput(prep.displayText)
		prep.expandedAfterAt = a.expandAtRefs(s1)
		a.markSessionActive()
		if len(prep.imagePaths) > 0 {
			a.warnIfImagesUnsupported(prep.imagePaths)
		}
		return nil
	})
}

func (ca *chatActions) SubmitPrompt(ctx context.Context, req chat.PromptRequest) error {
	if ca == nil || ca.app == nil {
		return chat.NewActionError("session_ended", "no active session — start a new session")
	}
	mode, steerTarget, err := ca.validatePromptRequest(req)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	prep := &promptPrep{mode: mode, steerTarget: steerTarget, liveSID: ca.app.liveSessionID()}
	if err := ca.resolvePromptAttachments(ctx, req, prep); err != nil {
		return err
	}
	if err := ca.runPromptExpansionOnLoop(ctx, prep); err != nil {
		return err
	}
	store := ca.app.subs.sessionStore
	expandedText, err := expandSessionReferencesWithStore(store, prep.agentSessionID, prep.expandedAfterAt)
	if err != nil {
		return chat.NewActionError("validation_error", "could not resolve session reference mention")
	}
	prep.expandedText = expandedText

	callerClientID := chat.BrokerCallerFromContext(ctx).ClientID
	crid := chat.ClientRequestIDFromContext(ctx)
	err = ca.runOnLoop(ctx, 2*time.Second, func() error {
		return ca.submitPromptPhaseBOnLoop(ctx, req, prep, crid, callerClientID)
	})
	if err == nil && len(prep.unreadable) > 0 {
		ca.emitWarningNotice(fmt.Sprintf("%d inline file reference(s) were skipped because they are not readable image files", len(prep.unreadable)))
	}
	return err
}

func (ca *chatActions) submitPromptGuardsOnLoop(expectedSessionID, callerClientID string) error {
	subs := ca.app.subs
	if subs.agentMgr == nil || subs.sessionStore == nil {
		return chat.NewActionError("session_ended", "no active session — start a new session")
	}
	if expectedSessionID != "" && expectedSessionID != ca.app.liveSessionID() {
		return staleSessionError()
	}
	if ca.hasActiveComposerPrompt(callerClientID) {
		return chat.NewActionError("input_required", "An interactive prompt is active — answer or cancel it first")
	}
	return nil
}

func (ca *chatActions) submitPromptPhaseBOnLoop(ctx context.Context, req chat.PromptRequest, prep *promptPrep, crid, callerClientID string) error {
	if err := ca.submitPromptGuardsOnLoop(req.ExpectedSessionID, callerClientID); err != nil {
		return err
	}
	subs := ca.app.subs
	if prep.mode == "queue" {
		return ca.queueFollowupOnLoop(ctx, prep, crid, callerClientID)
	}
	busy := subs.agentMgr.IsBusy()
	if busy && (prep.mode == "auto" || prep.mode == "steer") {
		return ca.steerBusyPromptOnLoop(ctx, prep, callerClientID)
	}
	if !busy && ca.app.isCommandBusy() && prep.mode != "queue" {
		return chat.NewActionError("command_busy", "Another command is still running")
	}
	if err := ca.dispatchNewTurnOnLoop(crid, prep.displayText, prep.expandedText, prep.imagePaths, prep.refs); err != nil {
		return err
	}
	res := map[string]any{"accepted": true, "delivered_as": "new_turn"}
	if ca.tap != nil && ca.tap.activeTurnID != "" {
		res["turn_id"] = ca.tap.activeTurnID
	}
	chat.SetActionResult(ctx, res)
	return nil
}

func (ca *chatActions) hasActiveComposerPrompt(callerClientID string) bool {
	if ca.broker == nil {
		return false
	}
	for _, iv := range ca.broker.Pending() {
		if iv.Kind != "composer_prompt" {
			continue
		}
		if iv.Scope == "session" || (iv.Scope == "client" && iv.OriginClientID == callerClientID) {
			return true
		}
	}
	return false
}

func (ca *chatActions) queueFollowupOnLoop(ctx context.Context, prep *promptPrep, crid, callerClientID string) error {
	if len(ca.followups) >= maxFollowups {
		return chat.NewActionError("queue_full", "follow-up queue is full (max 20)")
	}
	if len(prep.displayText) > maxFollowupTextBytes {
		return chat.NewActionError("text_too_large", "queued message exceeds 64 KiB limit")
	}
	ca.followups = append(ca.followups, followupEntry{
		DisplayText:     prep.displayText,
		ExpandedText:    prep.expandedText,
		ImagePaths:      append([]string(nil), prep.imagePaths...),
		Refs:            append([]chat.AttachmentRef(nil), prep.refs...),
		ClientRequestID: crid,
		OriginClientID:  callerClientID,
		CreatedAtMS:     ca.nowMS(),
	})
	ca.emitFollowupsChanged()
	chat.SetActionResult(ctx, map[string]any{"accepted": true, "delivered_as": "followup_queued"})
	return nil
}

func (ca *chatActions) steerBusyPromptOnLoop(ctx context.Context, prep *promptPrep, callerClientID string) error {
	if prep.steerTarget != "main" {
		if !ca.app.steerTextToTargetOnLoop(prep.steerTarget, prep.expandedText) {
			return chat.NewActionError("invalid_option", "steering target is not active")
		}
		chat.SetActionResult(ctx, map[string]any{"accepted": true, "delivered_as": "steer"})
		return nil
	}
	if len(prep.imagePaths) > 0 {
		return chat.NewActionError("turn_busy", "Cannot steer images into a running turn. Queue after turn or wait for the turn to finish.")
	}
	sq := ca.app.subs.agentMgr.SteeringQueue()
	if sq == nil {
		return chat.NewActionError("internal_error", "steering queue unavailable")
	}
	meta := map[string]string{"source": "web_chat"}
	if callerClientID != "" {
		meta["client_id"] = callerClientID
	}
	sq.AppendTagged(prep.expandedText, meta)
	if ca.app.subs.steeringChrome != nil {
		ca.app.subs.steeringChrome.Add(prep.expandedText)
	}
	if ca.app.subs.tuiEngine != nil {
		ca.app.subs.tuiEngine.RequestRender()
	}
	ca.emitSteeringChanged()
	chat.SetActionResult(ctx, map[string]any{"accepted": true, "delivered_as": "steer"})
	return nil
}

// dispatchNewTurnOnLoop adds the user bubble, sends to the agent, and ONLY on
// success flushes. On send error the bubble is removed before returning with no
// projector flush and no action result.
func (ca *chatActions) dispatchNewTurnOnLoop(crid, displayText, expandedText string, imagePaths []string, refs []chat.AttachmentRef) error {
	subs := ca.app.subs
	if subs.agentMgr == nil || subs.chat == nil {
		return chat.NewActionError("session_ended", "no active session — start a new session")
	}
	var meta map[string]string
	if crid != "" {
		meta = map[string]string{"goa_client_request_id": crid}
	}
	userMsgID := subs.chat.AddUserMessageMeta(displayText, meta)
	if ca.tap != nil {
		ca.tap.firstSeenMS[userMsgID] = ca.nowMS()
		if len(refs) > 0 {
			ca.tap.itemIDToAttachments[userMsgID] = append([]chat.AttachmentRef(nil), refs...)
		}
	}
	if strings.TrimSpace(displayText) != "" {
		ca.app.recordInputHistory(displayText)
	}
	err := subs.agentMgr.SendUserInputWithImages(expandedText, imagePaths)
	if err != nil {
		subs.chat.RemoveByID(userMsgID)
		if ca.tap != nil {
			delete(ca.tap.firstSeenMS, userMsgID)
			delete(ca.tap.itemIDToAttachments, userMsgID)
			delete(ca.tap.itemTurnIDs, userMsgID)
		}
		if strings.Contains(err.Error(), "no active session") {
			return chat.NewActionError("session_ended", "no active session — start a new session")
		}
		return chat.NewActionError("internal_error", "could not start prompt turn")
	}
	if ca.tap != nil && ca.tap.active {
		ca.tap.flushOnLoop()
	}
	return nil
}

// --- CancelTurn ---

func (ca *chatActions) cancelRestoreToken(ctx context.Context) string {
	restoreToken := chat.ActionIDFromContext(ctx)
	if restoreToken == "" {
		restoreToken = chat.ClientRequestIDFromContext(ctx)
	}
	if restoreToken == "" {
		restoreToken = fmt.Sprintf("restore-%d", ca.nowMS())
	}
	return restoreToken
}

func (ca *chatActions) emitSteeringRestoreToCaller(callerClientID, restored, restoreToken string) {
	if callerClientID == "" || ca.proj == nil {
		return
	}
	ca.proj.Emit([]chat.Op{{
		Op:             chat.OpComposerRestoreSteer,
		TargetClientID: callerClientID,
		Data: mustRawJSON(map[string]any{
			"text": restored, "restore_token": restoreToken,
		}),
	}})
}

func (ca *chatActions) cancelTurnOnLoop(ctx context.Context, detail, callerClientID, restoreToken string) error {
	subs := ca.app.subs
	wasBusy := subs.agentMgr != nil && subs.agentMgr.IsBusy()
	hadPrompt := ca.app.cancelPendingMainInputOnLoop()
	ca.cancelBrokerPromptsOnStop()
	if hadPrompt {
		chat.SetActionResult(ctx, map[string]any{
			"was_busy": wasBusy, "stopping": false, "interrupted": "prompt",
		})
		return nil
	}
	restored := ca.app.interruptWork(detail, false)
	if wasBusy && ca.tap != nil {
		ca.tap.markTurnCancelledOnLoop()
	}
	res := map[string]any{"was_busy": wasBusy, "stopping": wasBusy}
	if restored != "" {
		res["restored_steering"] = restored
		res["restore_token"] = restoreToken
		ca.emitSteeringRestoreToCaller(callerClientID, restored, restoreToken)
	}
	chat.SetActionResult(ctx, res)
	return nil
}

func (ca *chatActions) CancelTurn(ctx context.Context, req chat.CancelRequest) error {
	if ca == nil || ca.app == nil {
		return chat.NewActionError("session_ended", "no active session")
	}
	callerClientID := chat.BrokerCallerFromContext(ctx).ClientID
	restoreToken := ca.cancelRestoreToken(ctx)
	detail := strings.TrimSpace(req.Reason)
	if detail == "" {
		detail = "user stop from chat"
	}
	return ca.runOnLoop(ctx, 2*time.Second, func() error {
		return ca.cancelTurnOnLoop(ctx, detail, callerClientID, restoreToken)
	})
}

func (ca *chatActions) cancelBrokerPromptsOnStop() {
	if ca.broker == nil {
		return
	}
	pending := ca.broker.Pending()
	ids := make([]string, 0)
	for _, iv := range pending {
		if iv.Kind == "prompt" || iv.Kind == "composer_prompt" {
			ids = append(ids, iv.RequestID)
		}
	}
	for _, id := range ids {
		ca.broker.CancelScope(id, "cancelled")
	}
}

// --- SteerAction ---

func (ca *chatActions) SteerAction(ctx context.Context, req chat.SteerRequest) error {
	if ca == nil || ca.app == nil {
		return chat.NewActionError("session_ended", "no active session")
	}
	callerClientID := chat.BrokerCallerFromContext(ctx).ClientID
	switch req.Op {
	case "remove", "send_now", "followup_remove", "followup_send_now":
	default:
		return chat.NewActionError("validation_error", "unknown steering op")
	}
	return ca.runOnLoop(ctx, 2*time.Second, func() error {
		return ca.steerActionOnLoop(ctx, req, callerClientID)
	})
}

func (ca *chatActions) steerActionOnLoop(ctx context.Context, req chat.SteerRequest, callerClientID string) error {
	switch req.Op {
	case "remove":
		return ca.steerRemoveOnLoop(ctx, req, callerClientID)
	case "send_now":
		return ca.steerSendNowOnLoop(ctx, req)
	case "followup_remove":
		return ca.steerFollowupRemoveOnLoop(ctx, req, callerClientID)
	default:
		return ca.steerFollowupSendNowOnLoop(ctx, req, callerClientID)
	}
}

func staleIndexSteeringError(ca *chatActions) error {
	ca.emitSteeringChanged()
	return chat.NewActionError("stale_index", "steering item no longer at that index")
}

func (ca *chatActions) steerRemoveOnLoop(ctx context.Context, req chat.SteerRequest, callerClientID string) error {
	sq := ca.app.subs.agentMgr.SteeringQueue()
	if sq == nil {
		return staleIndexSteeringError(ca)
	}
	snap := sq.Snapshot()
	if req.Index < 0 || req.Index >= len(snap) || isNoticeSteeringEntry(snap[req.Index]) {
		return staleIndexSteeringError(ca)
	}
	entry, ok := sq.RemoveAt(req.Index)
	if !ok {
		return staleIndexSteeringError(ca)
	}
	ca.afterSteeringRemovedChrome(entry.Text)
	ca.emitSteeringChanged()
	if req.ReturnToComposer {
		ca.emitPrefill(callerClientID, entry.Text, "append")
	}
	chat.SetActionResult(ctx, map[string]any{"removed": true, "index": req.Index})
	return nil
}

func (ca *chatActions) afterSteeringRemovedChrome(text string) {
	if ca.app.subs.steeringChrome != nil {
		ca.app.subs.steeringChrome.RemoveMatching(text)
	}
	if ca.app.subs.tuiEngine != nil {
		ca.app.subs.tuiEngine.RequestRender()
	}
}

func (ca *chatActions) returnSteeringToQueue(sq *core.SteeringQueue, text string, meta map[string]string) error {
	sq.PrependTagged(text, meta)
	ca.emitSteeringChanged()
	return chat.NewActionError("internal_error", "could not deliver steering item")
}

func (ca *chatActions) steerFallbackNewTurnOnLoop(sq *core.SteeringQueue, text string, meta map[string]string) error {
	subs := ca.app.subs
	if subs.chat == nil {
		return ca.returnSteeringToQueue(sq, text, meta)
	}
	umID := subs.chat.AddUserMessageMeta(text, nil)
	if ca.tap != nil {
		ca.tap.firstSeenMS[umID] = ca.nowMS()
	}
	if err := subs.agentMgr.SendUserInputWithImages(text, nil); err != nil {
		subs.chat.RemoveByID(umID)
		if ca.tap != nil {
			delete(ca.tap.firstSeenMS, umID)
		}
		return ca.returnSteeringToQueue(sq, text, meta)
	}
	return nil
}

func (ca *chatActions) steerSendNowOnLoop(ctx context.Context, req chat.SteerRequest) error {
	subs := ca.app.subs
	sq := subs.agentMgr.SteeringQueue()
	if sq == nil {
		return staleIndexSteeringError(ca)
	}
	snap := sq.Snapshot()
	if req.Index < 0 || req.Index >= len(snap) || isNoticeSteeringEntry(snap[req.Index]) {
		return staleIndexSteeringError(ca)
	}
	entry, ok := sq.RemoveAt(req.Index)
	if !ok {
		return staleIndexSteeringError(ca)
	}
	ca.afterSteeringRemovedChrome(entry.Text)
	if !subs.agentMgr.SteerNow(entry.Text, entry.Metadata) {
		if err := ca.steerFallbackNewTurnOnLoop(sq, entry.Text, entry.Metadata); err != nil {
			return err
		}
	}
	ca.emitSteeringChanged()
	if ca.tap != nil && ca.tap.active {
		ca.tap.flushOnLoop()
	}
	chat.SetActionResult(ctx, map[string]any{"sent_now": true})
	return nil
}

func (ca *chatActions) steerFollowupRemoveOnLoop(ctx context.Context, req chat.SteerRequest, callerClientID string) error {
	if req.Index < 0 || req.Index >= len(ca.followups) {
		return staleIndexSteeringError(ca)
	}
	fe := ca.removeFollowupAt(req.Index)
	ca.emitFollowupsChanged()
	if req.ReturnToComposer {
		ca.emitPrefill(callerClientID, fe.DisplayText, "append")
	}
	chat.SetActionResult(ctx, map[string]any{"removed": true, "index": req.Index})
	return nil
}

func (ca *chatActions) steerFollowupSendNowOnLoop(ctx context.Context, req chat.SteerRequest, callerClientID string) error {
	if req.Index < 0 || req.Index >= len(ca.followups) {
		ca.emitFollowupsChanged()
		return chat.NewActionError("stale_index", "follow-up item no longer at that index")
	}
	subs := ca.app.subs
	fe := ca.removeFollowupAt(req.Index)
	ca.followupsPaused = false
	ca.emitFollowupsChanged()

	if subs.agentMgr != nil && subs.agentMgr.IsBusy() {
		if len(fe.ImagePaths) > 0 {
			ca.insertFollowupAt(req.Index, fe)
			ca.emitFollowupsChanged()
			return chat.NewActionError("turn_busy", "Cannot send images while turn is running — item kept in queue")
		}
		meta := map[string]string{"source": "followup_now"}
		if callerClientID != "" {
			meta["client_id"] = callerClientID
		}
		if subs.agentMgr.SteerNow(fe.ExpandedText, meta) {
			ca.emitSteeringChanged()
			chat.SetActionResult(ctx, map[string]any{"sent_now": true})
			return nil
		}
	}

	err := ca.dispatchNewTurnOnLoop(fe.ClientRequestID, fe.DisplayText, fe.ExpandedText, fe.ImagePaths, fe.Refs)
	if err != nil {
		ca.insertFollowupAt(req.Index, fe)
		ca.followupsPaused = true
		ca.emitSteeringChanged()
		ca.emitWarningNotice(errFollowupPausedNotice)
		return err
	}
	chat.SetActionResult(ctx, map[string]any{"sent_now": true})
	return nil
}

func (ca *chatActions) maybeDrainFollowupsOnLoop() {
	if len(ca.followups) == 0 || ca.followupsPaused || ca.closing.Load() {
		return
	}
	if ca.app == nil || ca.app.subs == nil {
		return
	}
	subs := ca.app.subs
	if subs.agentMgr == nil || subs.agentMgr.IsBusy() || ca.app.isCommandBusy() {
		return
	}
	fe := ca.removeFollowupAt(0)
	ca.emitFollowupsChanged()
	err := ca.dispatchNewTurnOnLoop(fe.ClientRequestID, fe.DisplayText, fe.ExpandedText, fe.ImagePaths, fe.Refs)
	if err != nil {
		ca.followups = append([]followupEntry{fe}, ca.followups...)
		ca.followupsPaused = true
		ca.emitFollowupsChanged()
		ca.emitWarningNotice(errFollowupPausedNotice)
	}
}

// --- Session actions ---

func (ca *chatActions) validateNewSessionReq(req chat.SessionNewRequest) error {
	if ca == nil || ca.app == nil {
		return chat.NewActionError("session_ended", "no active session")
	}
	if !req.Confirm {
		return chat.NewActionError("confirm_required", "")
	}
	liveSID := ca.app.liveSessionID()
	if req.ExpectedSessionID == "" || req.ExpectedSessionID != liveSID {
		return staleSessionError()
	}
	if ca.app.subs.agentMgr == nil || ca.app.subs.sessionStore == nil {
		return chat.NewActionError("session_ended", "no active session — start a new session")
	}
	return nil
}

func (ca *chatActions) newSessionOnLoop(ctx context.Context, req chat.SessionNewRequest) error {
	if req.ExpectedSessionID != ca.app.liveSessionID() {
		return chat.NewActionError("stale_session", "session changed before new session started")
	}
	if ca.tap != nil {
		ca.tap.expectedRotateHint = "new"
	}
	ca.app.handleNewSession()
	ca.resetFollowupsOnLoop()
	ca.requestSessionsRefresh()
	if ca.tap != nil {
		ca.tap.expectedRotateHint = ""
		if ca.tap.active {
			ca.tap.flushOnLoop()
		}
	}
	chat.SetActionResult(ctx, map[string]any{
		"session_id": ca.app.liveSessionID(), "rotated": true,
	})
	return nil
}

func (ca *chatActions) NewSession(ctx context.Context, req chat.SessionNewRequest) error {
	if err := ca.validateNewSessionReq(req); err != nil {
		return err
	}
	return ca.runOnLoop(ctx, 5*time.Second, func() error {
		return ca.newSessionOnLoop(ctx, req)
	})
}

func (ca *chatActions) validateLoadSessionReq(req chat.SessionLoadRequest) error {
	if ca == nil || ca.app == nil {
		return chat.NewActionError("session_ended", "no active session")
	}
	if !validSessionName(req.Name) {
		return chat.NewActionError("session_not_found", "")
	}
	if !req.Confirm {
		return chat.NewActionError("confirm_required", "")
	}
	liveSID := ca.app.liveSessionID()
	if req.ExpectedSessionID == "" || req.ExpectedSessionID != liveSID {
		return staleSessionError()
	}
	subs := ca.app.subs
	if subs.agentMgr == nil || subs.sessionStore == nil {
		return chat.NewActionError("session_ended", "no active session — start a new session")
	}
	return nil
}

func (ca *chatActions) loadSessionOnLoop(ctx context.Context, req chat.SessionLoadRequest, subs *subsystems, callerClientID string) error {
	if req.ExpectedSessionID != ca.app.liveSessionID() {
		return staleSessionError()
	}
	if ca.app.isCommandBusy() {
		return chat.NewActionError("command_busy", "Another command is still running")
	}
	if subs.cmdRouter == nil || subs.registry == nil {
		return chat.NewActionError("session_ended", "command router unavailable")
	}
	cmd, ok := subs.registry.Resolve("session")
	if !ok {
		return chat.NewActionError("session_not_found", "")
	}
	result := &core.RouteResult{Command: cmd, Args: []string{"restore", req.Name}, CmdName: "session"}
	ca.app.withOriginClientID(callerClientID, func() {
		ca.app.executeParsedSlashCommand(result, "/session:restore:"+req.Name)
	})
	ca.requestSessionsRefresh()
	chat.SetActionResult(ctx, map[string]any{"accepted": true, "restoring": req.Name})
	return nil
}

func (ca *chatActions) LoadSession(ctx context.Context, req chat.SessionLoadRequest) error {
	if err := ca.validateLoadSessionReq(req); err != nil {
		return err
	}
	subs := ca.app.subs
	// Read-only pre-flight OFF commandLoop so missing files fail cleanly as 404.
	if _, err := subs.sessionStore.LoadSession(req.Name); err != nil {
		return chat.NewActionError("session_not_found", "")
	}
	callerClientID := chat.BrokerCallerFromContext(ctx).ClientID
	return ca.runOnLoop(ctx, 2*time.Second, func() error {
		return ca.loadSessionOnLoop(ctx, req, subs, callerClientID)
	})
}

func (ca *chatActions) DeleteSession(ctx context.Context, req chat.SessionDeleteRequest) error {
	if ca == nil || ca.app == nil {
		return chat.NewActionError("session_ended", "no active session")
	}
	name := req.Name
	if !validSessionName(name) {
		return chat.NewActionError("invalid_action", "invalid session name")
	}
	store := ca.app.subs.sessionStore
	if store == nil {
		return chat.NewActionError("session_ended", "no session store")
	}
	return ca.runOnLoop(ctx, 2*time.Second, func() error {
		if name == store.SessionID() {
			return chat.NewActionError("cannot_delete_active", "Start a new session before deleting the active session file")
		}
		if _, ok := store.SessionMeta(name); !ok {
			return chat.NewActionError("session_not_found", "")
		}
		if err := store.DeleteSession(name); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return chat.NewActionError("session_not_found", "")
			}
			return chat.NewActionError("internal_error", "could not delete session")
		}
		ca.requestSessionsRefresh()
		chat.SetActionResult(ctx, map[string]any{"deleted": req.Name})
		return nil
	})
}

// --- Broker / history delegation ---

func (ca *chatActions) RespondInteraction(ctx context.Context, req chat.InteractionResponse) error {
	if ca == nil || ca.broker == nil {
		return chat.ErrInteractionNotFound
	}
	_, err := ca.broker.RespondFor(chat.BrokerCallerFromContext(ctx), chat.Response(req))
	if err != nil {
		return err
	}
	chat.SetActionResult(ctx, ca.broker.LastActionResult(req.RequestID))
	return nil
}

func (ca *chatActions) PageHistory(ctx context.Context, req chat.HistoryPageRequest) (chat.HistoryPageResult, error) {
	if ca == nil {
		return chat.HistoryPageResult{}, chat.NewActionError("internal_error", "history unavailable")
	}
	pager := ca.pager
	if pager == nil {
		pager = ca.proj
	}
	if pager == nil {
		return chat.HistoryPageResult{}, chat.NewActionError("internal_error", "history unavailable")
	}
	return pager.PageHistory(ctx, req)
}

// --- Off-loop sessions.changed single-flight worker ---

func (ca *chatActions) startSessionsWorker() {
	if ca == nil {
		return
	}
	ca.sessionsOnce.Do(func() {
		ca.workerStarted.Store(true)
		go ca.runSessionsWorker()
		ca.requestSessionsRefresh()
	})
}

func (ca *chatActions) requestSessionsRefresh() {
	if ca == nil || !ca.workerStarted.Load() {
		return
	}
	select {
	case ca.sessionsReqCh <- struct{}{}:
	default:
	}
}

func (ca *chatActions) runSessionsWorker() {
	defer close(ca.sessionsDoneCh)
	for {
		select {
		case <-ca.sessionsStopCh:
			return
		case <-ca.sessionsReqCh:
			// Coalesce queued requests that arrived before this run began.
			select {
			case <-ca.sessionsReqCh:
			default:
			}
			ca.loadAndPublishSessions()
		}
	}
}

func (ca *chatActions) loadAndPublishSessions() {
	list := ca.listSessionsNow()
	ca.sessionsMu.Lock()
	prev := ca.lastEmittedSessions
	initDone := ca.lastEmittedInit
	changed := !initDone || !slices.EqualFunc(prev, list, sessionMetaEqual)
	ca.sessionsCache = list
	if changed {
		ca.lastEmittedSessions = append([]chat.SessionEntryMeta(nil), list...)
		ca.lastEmittedInit = true
	}
	ca.sessionsMu.Unlock()

	if changed && !ca.closing.Load() && ca.proj != nil {
		ca.proj.Emit([]chat.Op{{
			Op:   chat.OpSessionsChanged,
			Data: mustRawJSON(map[string]any{"sessions": list}),
		}})
	}
	if ca.onSessionsPublished != nil {
		ca.onSessionsPublished(list)
	}
}

func (ca *chatActions) listSessionsNow() []chat.SessionEntryMeta {
	out := make([]chat.SessionEntryMeta, 0)
	if ca.app == nil || ca.app.subs == nil || ca.app.subs.sessionStore == nil {
		return out
	}
	store := ca.app.subs.sessionStore
	infos, err := store.ListSessions()
	if err != nil {
		return out
	}
	activeName := store.SessionID()
	for i, info := range infos {
		if i >= 200 {
			break
		}
		out = append(out, sessionEntryMetaFromInfo(info, activeName))
	}
	return out
}

func (ca *chatActions) sessionsSnapshot() []chat.SessionEntryMeta {
	if ca == nil {
		return []chat.SessionEntryMeta{}
	}
	ca.sessionsMu.RLock()
	defer ca.sessionsMu.RUnlock()
	if ca.sessionsCache == nil {
		return []chat.SessionEntryMeta{}
	}
	out := make([]chat.SessionEntryMeta, len(ca.sessionsCache))
	copy(out, ca.sessionsCache)
	return out
}

func (ca *chatActions) shutdown() {
	if ca == nil {
		return
	}
	ca.closeOnce.Do(func() {
		ca.closing.Store(true)
		if ca.workerStarted.Load() {
			close(ca.sessionsStopCh)
			<-ca.sessionsDoneCh
		}
	})
}
