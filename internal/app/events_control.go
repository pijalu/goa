// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/tui"
)

func (a *App) handleControlEvent(ev event.ControlEvent) bool {
	switch {
	case ev.StopRequest:
		return a.handleStopRequest()
	case ev.NewSession:
		return a.handleNewSession()
	case ev.RunWizard:
		return a.handleRunWizard()
	case ev.GateApproval != nil:
		return a.handleGateApprovalControl(ev.GateApproval)
	case ev.SteeringInput != nil:
		return a.handleSteeringInputControl(ev.SteeringInput)
	}
	return false
}

func (a *App) handleStopRequest() bool {
	if a.subs.tuiEngine != nil {
		a.subs.tuiEngine.Stop()
	}
	return true
}

func (a *App) handleNewSession() bool {
	if a.subs.chat != nil {
		a.subs.chat.Clear()
	}
	a.clearStats()
	if a.subs.agentMgr != nil {
		a.subs.agentMgr.StopSession()
	}
	// Standalone Todos belong to the session, not the process or tool registry.
	// Reset their source of truth and synchronously clear the preserved footer
	// count so the first fresh frame cannot inherit the old session's markers.
	resetSessionTodos(a.subs)
	// Deliberate transcript reset: wipe the screen + terminal scrollback and
	// reset the compositor watermark so the fresh canvas renders as a first
	// frame. Without this the old scrollback watermark either flashes the old
	// header or pins the window on blanks (see Compositor.Clear).
	if a.subs.tuiEngine != nil {
		a.subs.tuiEngine.ClearTranscript()
	}
	// T3: /new wipes the scrollback an in-flight replay would be emitting into.
	// Cancel the runner and release the render-suppression so the fresh canvas
	// renders immediately; the (now-stale) replay's rows are gone with the wipe.
	if a.subs.replayRunner != nil {
		a.subs.replayRunner.Cancel()
		a.subs.tuiEngine.SetReplaySuppressed(false)
	}
	if a.subs.providerMgr != nil {
		startAgentSession(a.subs, a.subs.chat)
	}
	if a.subs.chatRT != nil {
		if a.chatActions != nil {
			a.chatActions.resetFollowupsOnLoop()
			a.chatActions.requestSessionsRefresh()
		}
		if srv := a.subs.chatRT.chatServer(); srv != nil {
			srv.BumpSessionGenOnLoop("new")
			if a.chatTap != nil {
				srv.Projector().UpdateFullToolOutputs(a.chatTap.toolFullOutputs)
			}
		}
	}
	if a.subs.tuiEngine != nil {
		a.subs.tuiEngine.RequestRender()
	}
	return true
}

func (a *App) handleRunWizard() bool {
	if a.subs.opts.Server {
		// Never stop the server engine or touch process stdin for the wizard.
		if a.subs.chatRT != nil && a.subs.chatRT.proj != nil {
			m := buildUIModalData("output", "Setup wizard", setupWizardTTYMessage, "plain")
			a.subs.chatRT.proj.Emit([]chat.Op{{
				Op:   chat.OpUIModal,
				Data: mustRawJSON(m),
			}})
		}
		return true
	}
	a.subs.runWizard = true
	if a.subs.tuiEngine != nil {
		a.subs.tuiEngine.Stop()
	}
	return true
}

func (a *App) handleGateApprovalControl(gate *event.GateApproval) bool {
	a.showGateApprovalSelector(gate)
	return true
}

func (a *App) handleSteeringInputControl(si *event.SteeringInput) bool {
	if a.subs.foregroundOrch == nil {
		return true
	}
	a.subs.foregroundOrch.InjectSteering(si.Text)
	if a.subs.steeringChrome != nil {
		a.subs.steeringChrome.Add(si.Text)
	}
	return true
}

const reviewPagerChatBanner = "Interactive hunk actions are available in Console view (?ui=blocks)\n\n"

func (a *App) showGateApprovalSelector(gate *event.GateApproval) {
	if gate == nil || a.subs.foregroundOrch == nil {
		return
	}
	items := []tui.SelectorItem{
		{Value: "approve", Label: "Approve", Description: "Continue to next stage"},
		{Value: "skip", Label: "Skip", Description: "Skip this stage"},
		{Value: "retry", Label: "Retry", Description: "Re-run this stage"},
	}
	if a.prompter != nil {
		p := a.prompterForOrigin(a.originClientID)
		p.Select(SelectOptions{
			Title:       gate.Prompt,
			Items:       items,
			AllowCancel: true,
			Variant:     "gate",
		}, func(selected string, _ bool) {
			submitGateChoice(a.subs.foregroundOrch, selected)
		})
		return
	}
	if a.subs.tuiEngine == nil {
		return
	}
	ch := a.subs.tuiEngine.ShowSelector(gate.Prompt, items, "")
	go func() {
		selected := <-ch
		submitGateChoice(a.subs.foregroundOrch, selected)
	}()
}

func submitGateChoice(orch *multiagent.ForegroundOrchestrator, selected string) {
	if orch == nil {
		return
	}
	if selected != "" {
		orch.SubmitGateDecision(multiagent.GateDecision{Action: selected})
		return
	}
	// Default to skip on cancel
	orch.SubmitGateDecision(multiagent.GateDecision{Action: "skip"})
}

func (a *App) handleFooterEvent(ev event.FooterEvent) {
	switch {
	case ev.ModeChange != nil:
		a.handleModeChangeEvent(ev.ModeChange)
	case ev.ThinkingLevel != nil:
		a.handleThinkingLevelChange(ev.ThinkingLevel)
	case ev.FooterRefresh:
		a.refreshFooterFromConfig()
	case ev.CompanionCycle != nil:
		a.handleCompanionCycleChange(ev.CompanionCycle)
	case ev.WorkflowStatus != nil:
		a.handleWorkflowStatusEvent(ev.WorkflowStatus)
	case ev.WorkflowProgress != nil:
		a.handleWorkflowProgressEvent(ev.WorkflowProgress)
	case ev.SessionTodoChange != nil:
		a.handleSessionTodoChange(ev.SessionTodoChange)
	case ev.MinorMode != nil:
		if a.subs.footer != nil {
			a.subs.footer.SetMinorMode(ev.MinorMode.Mode)
			a.subs.tuiEngine.RequestRender()
		}
	}
}

// refreshFooterFromConfig rebuilds the status bar from the current in-memory
// config. Used when /config changes settings that affect the footer.
func (a *App) refreshFooterFromConfig() {
	if a.subs.footer == nil {
		return
	}
	subs := a.subs
	// Provider/model may have changed: re-evaluate plugin segments (e.g. the
	// quota segment) so the footer does not keep showing the previous
	// provider's cached data. pushPluginSegments preserves the other fields.
	if subs.tuiEngine != nil {
		a.pushPluginSegments(subs.tuiEngine)
	}
	data := tui.FooterData{
		Workdir:                subs.projectDir,
		Model:                  activeModelDisplay(subs),
		Profile:                string(subs.effectiveModeState().Major),
		Mode:                   string(subs.effectiveModeState().Autonomy),
		CompanionModel:         companionModelDisplay(subs),
		Provider:               sessionProviderID(subs),
		ThinkingLevel:          mainThinkingLevel(subs),
		CompanionThinkingLevel: companionThinkingLevel(subs),
	}
	subs.footer.SetData(data)
	// Team badge: SetTeam is the sole writer (preserveFooterTeam keeps it
	// across stats rebuilds) — push the manager's effective state on every
	// full refresh so /team switches and overlays show immediately.
	name, drifted := teamFooterInfo(subs)
	subs.footer.SetTeam(name, drifted)
	// Queue an async render for the updated footer. The render loop (60fps)
	// picks it up within ~16ms, which is fast enough for model label changes.
	subs.tuiEngine.RequestRender()
}

// handleChatEvent dispatches a chat-plane event to its viewport/overlay
// handler. ChatEvent is a union (producers set exactly one field); the two
// halves below keep the field declaration order, so a multi-field event still
// resolves to the earliest matching field, exactly like one flat switch.
func (a *App) handleChatEvent(ev event.ChatEvent) {
	if a.handleChatMessageEvent(ev) {
		return
	}
	a.handleChatOverlayEvent(ev)
}

// handleChatMessageEvent handles the message/transcript half of ChatEvent and
// reports whether ev carried one of its fields.
func (a *App) handleChatMessageEvent(ev event.ChatEvent) bool {
	switch {
	case ev.ClearChat:
		a.clearChat()
	case ev.InterAgent != nil:
		a.handleInterAgentEvent(ev.InterAgent)
	case ev.Flash != nil:
		a.showFlash(ev.Flash)
	case ev.SystemMessage != nil:
		a.showSystemMessage(ev.SystemMessage)
	case ev.Diagnostic != nil:
		a.showDiagnostic(ev.Diagnostic)
	case ev.ShowOutputModal != nil:
		a.showOutputModal(ev.ShowOutputModal)
	default:
		return false
	}
	return true
}

// handleChatOverlayEvent handles the overlay/progress half of ChatEvent.
func (a *App) handleChatOverlayEvent(ev event.ChatEvent) {
	switch {
	case ev.ShowReviewPager != nil:
		a.showReviewPager(ev.ShowReviewPager)
	case ev.ShowFileReviewPager != nil:
		a.showFileReviewPager(ev.ShowFileReviewPager)
	case ev.ShowPlanPager != nil:
		a.showPlanPager(ev.ShowPlanPager)
	case ev.ShowPlanStatus != nil:
		a.showPlanStatus(ev.ShowPlanStatus)
	case ev.PipelineProgress != nil:
		a.showPipelineProgress(ev.PipelineProgress)
	case ev.SteeringInjected != nil:
		a.handleSteeringInjected(ev.SteeringInjected)
	}
}

// handleSteeringInjected is called when buffered steering input is consumed
// and injected into the conversation as a follow-up user message.
func (a *App) handleSteeringInjected(injected *event.SteeringInput) {
	if injected == nil {
		return
	}
	subs := a.subs
	if subs.steeringChrome != nil {
		subs.steeringChrome.Clear()
	}
	// The consumed steering lands in the transcript as a user message — as if
	// the user had typed and sent it — per the steering-bubble redesign: the
	// pending bubble is bottom chrome (never in scrollback); only the sent
	// text becomes durable history.
	if subs.chat != nil {
		subs.chat.AddUserMessage(injected.Text)
	}
	if subs.tuiEngine != nil {
		subs.tuiEngine.RequestRender()
	}
}

// clearChat empties the conversation for a session restore or a fork. Like
// handleNewSession it MUST reset the compositor transcript: clearing the
// viewport collapses the canvas to a handful of rows while the scrollback
// watermark survives (measured: 5 canvas rows against scrollTop 115), and a
// window clamped to a watermark its canvas no longer reaches paints an empty
// transcript region. Resetting here makes the fresh canvas render as a first
// frame instead of relying on the compositor to recover from the collapse.
func (a *App) clearChat() {
	if a.subs.chat != nil {
		a.subs.chat.Clear()
	}
	if a.subs.tuiEngine != nil {
		a.subs.tuiEngine.ClearTranscript()
	}
}

func (a *App) showFlash(f *event.Flash) {
	if f == nil {
		return
	}
	text := "⚡ " + f.Text
	if a.subs.chat != nil {
		a.subs.chat.AddFlashMessage(text)
	}
	if a.subs.flashLine != nil {
		a.subs.flashLine.Show(text)
	}
	if a.subs.tuiEngine != nil {
		a.subs.tuiEngine.RequestRender()
	}
}

// showSystemMessage appends a durable system message posted from a background
// goroutine (e.g. the async OAuth flow surfacing its auth URL / device code).
func (a *App) showDiagnostic(d *config.Diagnostic) {
	if a.subs.statusMsg == nil || d == nil || d.Message == "" {
		return
	}
	a.subs.statusMsg.Show(d.Severity.String() + ": " + d.Message)
	if a.subs.tuiEngine != nil {
		a.subs.tuiEngine.RequestRender()
	}
}

func (a *App) showSystemMessage(m *event.SystemMessage) {
	if a.subs.chat == nil || m == nil || m.Text == "" {
		return
	}
	if m.Preformatted {
		a.subs.chat.AddSystemMessagePreformatted(m.Text)
	} else {
		a.subs.chat.AddSystemMessage(m.Text)
	}
	if a.subs.tuiEngine != nil {
		a.subs.tuiEngine.RequestRender()
	}
}

func (a *App) showOutputModal(m *event.ShowOutputModal) {
	if m == nil || m.Content == "" || a.subs == nil {
		return
	}
	if a.subs.chatRT != nil && a.subs.chatRT.shouldRouteViewToChat() {
		if proj := a.subs.chatRT.proj; proj != nil {
			md := buildUIModalData("output", m.Title, m.Content, "markdown")
			proj.Emit([]chat.Op{{
				Op:   chat.OpUIModal,
				Data: mustRawJSON(md),
			}})
			return
		}
	}
	if a.subs.chat == nil {
		return
	}
	a.subs.chat.AddSystemMessage(m.Title + ":\n" + m.Content)
}

func (a *App) showReviewPager(m *event.ShowReviewPager) {
	if m == nil || m.Pager == nil {
		return
	}
	pager, ok := m.Pager.(*tui.ReviewPager)
	if !ok {
		return
	}
	if a.subs.chatRT != nil && a.subs.chatRT.shouldRouteViewToChat() {
		plain := pager.PlainTextSnapshot(100000)
		if a.subs.chatRT.openPagerView("Review", reviewPagerChatBanner, plain, nil) {
			return
		}
	}
	if a.subs.tuiEngine == nil {
		return
	}
	opts := a.setupReviewPager(pager)
	// Wire callbacks before showing the overlay so that input events that
	// arrive immediately (e.g. the user already pressing 'q') are handled.
	var handle *tui.OverlayHandle
	a.wireReviewPagerCallbacks(pager, &handle, opts)
	a.showReviewOverlay(pager, &handle, opts)
}
