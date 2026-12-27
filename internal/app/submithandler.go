// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/tui"
	"github.com/pijalu/goa/tui/agentctx"
)

func (a *App) makeSubmitHandler(engine *tui.TUI, chat *tui.ChatViewport) func(string) {
	return func(text string) {
		a.handleUserSubmitText(engine, chat, text)
	}
}

func (a *App) handleUserSubmitText(engine *tui.TUI, chat *tui.ChatViewport, text string) {
	text = strings.TrimSpace(text)
	// A pending main-input prompt owns Enter — including empty "" submits
	// (e.g. clearing a team description). Handle it before the empty-text
	// branch and before recording input history so "" is never recorded.
	if a.pendingInput != nil {
		a.handlePendingMainInput(text)
		if engine != nil {
			engine.RequestRender()
		}
		return
	}
	if text == "" {
		if engine != nil {
			engine.RequestRender()
		}
		return
	}

	// Record in per-session input history before routing
	a.recordInputHistory(text)

	if a.handlePendingMainInput(text) {
		return
	}
	if strings.HasPrefix(text, "!") {
		a.handleBangCommand(engine, chat, text)
		return
	}
	if a.routeSteering(engine, chat, text) {
		return
	}
	a.dispatchUserSubmit(engine, chat, text)
}

// routeSteering checks the command, active-delegation, workflow, orchestrator,
// and main-agent steering paths in order. It returns true if the input was
// consumed as steering.
func (a *App) routeSteering(engine *tui.TUI, chat *tui.ChatViewport, text string) bool {
	if strings.HasPrefix(text, "/") {
		return false
	}
	if a.maybeSteerCommand(engine, chat, text) {
		return true
	}
	// The ACTIVE tab owns the input first (T5): typing on a running
	// delegation's tab steers that delegation. Everything else falls through
	// to the workflow/orchestrator/main-agent paths ("all").
	if a.maybeSteerActiveDelegation(engine, chat, text) {
		return true
	}
	if a.maybeSteerWorkflow(engine, chat, text) {
		return true
	}
	if a.maybeSteerOrchestrator(engine, chat, text) {
		return true
	}
	if a.maybeSteerAgent(engine, chat, text) {
		return true
	}
	return false
}

// maybeSteerActiveDelegation routes user input to the ACTIVE multi-agent
// tab's delegation while it is running: the queue is drained by the delegated
// agent between stream rounds and woven into its current turn. Non-running or
// non-delegation tabs return false so the normal steering/dispatch paths run
// (the "fall back to all" behavior).
func (a *App) maybeSteerActiveDelegation(engine *tui.TUI, chat *tui.ChatViewport, text string) bool {
	subs := a.subs
	reg := subs.agentRegistry
	if reg == nil || subs.foregroundOrch == nil {
		return false
	}
	id, _ := reg.Active()
	if id == "" || id == agentctx.MainAgentID {
		return false
	}
	if a.delegationStatus(id) != multiagent.DelegationRunning {
		return false
	}
	if !subs.foregroundOrch.SteerDelegation(id, text) {
		return false
	}
	if subs.steeringChrome != nil {
		subs.steeringChrome.Add(text)
	}
	engine.RequestRender()
	return true
}

// maybeSteerCommand buffers user input as steering while an async (long-running)
// slash command is executing in the background. The enqueued text is delivered
// as a follow-up agent message when the command completes (see
// dispatchCommandSteering). It reuses the same steering queue and chrome as
// agent-turn steering so the UI is consistent. Returns true if the input was
// consumed as steering.
func (a *App) maybeSteerCommand(engine *tui.TUI, chat *tui.ChatViewport, text string) bool {
	subs := a.subs
	if !a.commandBusy || subs.agentMgr == nil {
		return false
	}
	if sq := subs.agentMgr.SteeringQueue(); sq != nil {
		sq.Append(text)
	}
	if subs.steeringChrome != nil {
		subs.steeringChrome.Add(text)
	}
	engine.RequestRender()
	return true
}

// handlePendingMainInput consumes a value for a command that is waiting on
// the main input line (including an empty "" submission). It returns true when
// the input was handled.
//
// A slash-prefixed string is NOT treated as cancellation, because the value
// (e.g. a goal objective) may legitimately start with "/" (file paths, etc.).
// Cancellation is exclusively Esc / Ctrl+C (onCancel). The pending request is
// consumed and editor state restored BEFORE onSubmit runs, so a re-entrant
// onSubmit that opens another prompt or selector is never clobbered.
func (a *App) handlePendingMainInput(text string) bool {
	if a.pendingInput == nil {
		return false
	}
	handled := false
	a.runOnLoopSync(func() {
		if a.pendingInput == nil {
			return
		}
		req := a.clearMainInputRequestOnLoop()
		handled = true
		if req.onSubmit != nil {
			req.onSubmit(text)
		}
	})
	return handled
}

// dispatchUserSubmit routes a normal user submission to either a slash command
// or the agent.
func (a *App) dispatchUserSubmit(engine *tui.TUI, chat *tui.ChatViewport, text string) {
	messageText, images, unreadable := splitUserInput(text)
	isCmd := strings.HasPrefix(text, "/") && !(len(images) > 0 && hasLeadingImagePath(text))
	if isCmd {
		engine.RequestRender()
		a.handleSlashCommand(text)
		return
	}
	if len(images) > 0 {
		a.confirmImageAttachments(engine, chat, text, messageText, images, unreadable)
		return
	}
	a.deliverUserMessage(engine, chat, messageText, nil, unreadable)
}

// confirmImageAttachments holds the entire submission until the user makes an
// explicit choice. One batch card covers every unique image so a multi-image
// paste cannot launch a series of partially approved sends.
func (a *App) confirmImageAttachments(engine *tui.TUI, chat *tui.ChatViewport, original, messageText string, images, unreadable []string) {
	title := "Attach image?"
	attachLabel := "Attach image"
	if len(images) > 1 {
		title = fmt.Sprintf("Attach %d images?", len(images))
		attachLabel = fmt.Sprintf("Attach %d images", len(images))
	}
	body := "The following image(s) will be sent to the model:\n\n" + strings.Join(images, "\n")
	answers, _ := engine.ShowConfirm(title, body, []tui.ConfirmOption{
		{ID: "attach", Label: attachLabel, Style: "ok"},
		{ID: "text", Label: "Send as text without attaching"},
	}, "text", true)

	go func() {
		select {
		case choice := <-answers:
			a.apply(func() {
				switch choice {
				case "attach":
					a.deliverUserMessage(engine, chat, messageText, images, unreadable)
				case "text":
					a.deliverUserMessage(engine, chat, original, nil, unreadable)
				default:
					a.restoreCancelledImageSubmit(engine, original)
				}
			})
		case <-engine.Stopped():
		}
	}()
}

func (a *App) restoreCancelledImageSubmit(engine *tui.TUI, original string) {
	if inp := a.subs.getInput(); inp != nil {
		inp.SetText(original)
		engine.SetFocus(inp)
	}
	engine.RequestRender()
}

func (a *App) deliverUserMessage(engine *tui.TUI, chat *tui.ChatViewport, text string, images, unreadable []string) {
	a.displayUserMessage(chat, text, images)
	a.displayUnattachedImages(chat, unreadable)
	engine.RequestRender()
	a.sendToAgentWithImages(text, images)
}

func (a *App) flashError(msg string) {
	subs := a.subs
	if subs.events == nil {
		return
	}
	select {
	case subs.events.Chat <- event.ChatEvent{Flash: &event.Flash{Text: msg}}:
	default:
	}
}

func (a *App) handleSlashCommand(input string) {
	if a == nil || a.subs == nil || a.subs.cmdRouter == nil {
		return
	}
	trimmed := strings.TrimSpace(input)
	if trimmed == "/help" {
		a.handleHelpCommand()
		a.afterChatCommandOnLoop()
		return
	}
	result := a.subs.cmdRouter.Parse(input)
	if result == nil {
		return
	}
	a.executeParsedSlashCommand(result, input)
}

// executeParsedSlashCommand runs an already-parsed slash command using the
// exact TUI execution pipeline (session-store record, async handoff, sync
// Execute + bookkeeping + echo). Callers run on commandLoop. origin scoping
// (for chat callers) is applied by the caller via withOriginClientID.
func (a *App) executeParsedSlashCommand(result *core.RouteResult, input string) {
	if a == nil || a.subs == nil || result == nil || a.subs.cmdRouter == nil {
		return
	}
	subs := a.subs
	a.noteSessionRestoreCommandOnLoop(result)
	trimmed := strings.TrimSpace(input)
	if trimmed == "/help" {
		a.handleHelpCommand()
		a.afterChatCommandOnLoop()
		return
	}

	// Record non-internal slash commands in the session store so a session
	// that consists only of commands (e.g. /orchestrate) is not empty on reload.
	a.recordCommandInSessionStore(result, input)

	// Long-running commands (e.g. plugin bridge calls) opt into async
	// execution: Run in a background goroutine, keeping the UI responsive and
	// the input line live for steering. Commands may show a spinner or opt into
	// silent status handling. Doc suffixes (/cmd:?, /cmd:??) bypass this path.
	if result.DocLevel == core.DocSuffixNone && result.Command != nil {
		if label := core.AsyncHintOf(result.Command, result.Args); label != "" {
			a.runAsyncCommand(result, input, trimmed, label)
			a.afterChatCommandOnLoop()
			return
		}
	}

	// Immediate feedback for slow commands ("Session: slow commands
	// need an executing placeholder"): show the spinner line before the
	// synchronous Run so there is no silent gap between submit and output.
	showPlaceholder := a.beginCommandPlaceholder(result, trimmed)
	if showPlaceholder {
		// Panic guard: a panicking command must not leave the spinner stuck.
		defer subs.statusMsg.Clear()
	}

	ctx := coreContextForCommand(subs, a)
	output, err := subs.cmdRouter.Execute(ctx, result)

	if showPlaceholder {
		subs.statusMsg.Clear()
	}
	if err != nil {
		output = fmt.Sprintf("Error: %v", err)
	}

	a.postCommandBookkeeping(result, trimmed)
	a.echoCommandResult(result, input, output)
	a.afterChatCommandOnLoop()
}

// runAsyncCommand launches a long-running command in a background goroutine,
// keeping the input line live so the user can enqueue steering until completion.
// Regular async commands show a dedicated spinner; SilentAsyncCommand
// implementations leave existing status activity untouched. On completion the
// result is rendered and any enqueued steering is delivered as a follow-up agent
// message. Esc cancels the invocation context; commands must honor ctx.GoContext()
// for blocking work. Guards against concurrent async commands: a second invocation
// while one is running is rejected rather than racing on shared command state.
func notifyAsyncCommandBusyOnLoop(subs *subsystems, input string) {
	if subs.chat != nil {
		subs.chat.AddSystemMessage(fmt.Sprintf("> %s", input))
		subs.chat.AddSystemMessage("Another command is already running — press Esc to cancel it, or wait for it to finish.")
	}
	if subs.tuiEngine != nil {
		subs.tuiEngine.RequestRender()
	}
}

func showAsyncCommandSpinnerOnLoop(subs *subsystems, label string, silent bool) {
	if silent || subs.statusMsg == nil {
		return
	}
	subs.statusMsg.Reset()
	subs.statusMsg.Show(label)
	if subs.tuiEngine != nil {
		subs.tuiEngine.RequestRender()
	}
}

func executeAsyncCommandSafely(router *core.CommandRouter, ctx core.Context, result *core.RouteResult) (output string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("command panicked: %v", r)
		}
	}()
	return router.Execute(ctx, result)
}

func (a *App) runAsyncCommand(result *core.RouteResult, input, trimmed, label string) {
	subs := a.subs
	if a.commandBusy {
		notifyAsyncCommandBusyOnLoop(subs, input)
		return
	}

	a.commandBusy = true
	commandCtx, commandCancel := context.WithCancel(context.Background())
	a.commandCancel = commandCancel

	// Most async commands show a spinner immediately. Silent commands retain
	// the busy/steering gate without changing existing status-bar activity.
	_, silent := result.Command.(core.SilentAsyncCommand)
	showAsyncCommandSpinnerOnLoop(subs, label, silent)

	ctx := coreContextForCommand(subs, a)
	ctx.Context = commandCtx

	go func() {
		defer commandCancel()
		output, err := executeAsyncCommandSafely(subs.cmdRouter, ctx, result)
		a.apply(func() { a.finishAsyncCommandOnLoop(result, input, trimmed, output, err, silent) })
	}()
}

func (a *App) finishAsyncCommandOnLoop(result *core.RouteResult, input, trimmed, output string, err error, silent bool) {
	subs := a.subs
	a.commandCancel = nil
	a.commandBusy = false
	if !silent && subs.statusMsg != nil {
		subs.statusMsg.Clear()
	}
	if err != nil {
		output = fmt.Sprintf("Error: %v", err)
	}
	a.postCommandBookkeeping(result, trimmed)
	a.echoCommandResult(result, input, output)
	a.dispatchCommandSteering()
	if subs.tuiEngine != nil {
		subs.tuiEngine.RequestRender()
	}
	a.afterChatCommandOnLoop()
}

// dispatchCommandSteering delivers any free-text enqueued during an async
// command as a follow-up agent message. It clears the steering chrome and
// queue, then sends the joined text to the agent so the user's mid-command
// input is not lost. No-op when nothing was enqueued.
func (a *App) dispatchCommandSteering() {
	subs := a.subs
	if subs.agentMgr == nil {
		return
	}
	sq := subs.agentMgr.SteeringQueue()
	if sq == nil {
		return
	}
	pending := sq.Flush()
	if len(pending) == 0 {
		return
	}
	text := strings.Join(pending, "\n\n")
	if subs.steeringChrome != nil {
		subs.steeringChrome.Clear()
	}
	a.displayUserMessage(subs.chat, text, nil)
	a.sendToAgent(text)
}

// postCommandBookkeeping applies post-execution side effects: pending input
// history (e.g. after /session:restore) and command-usage stats.
func (a *App) postCommandBookkeeping(result *core.RouteResult, trimmed string) {
	subs := a.subs
	// After command execution (e.g. /session:restore), apply any pending
	// input history to the editor.
	if subs.agentMgr != nil {
		if h := subs.agentMgr.GetAndClearPendingInputHistory(); len(h) > 0 {
			if inp := subs.getInput(); inp != nil {
				inp.SetHistory(h)
			}
		}
	}

	// Record command usage (even if error — user attempted it)
	if subs.commandStats != nil {
		subs.commandStats.Record(trimmed)
		subs.commandStats.Save()
		if inp := subs.getInput(); inp != nil {
			inp.UpdateCommandFreqs(subs.commandStats.All())
		}
	}
}

// echoCommandResult renders the command's output into the chat viewport.
// Internal commands (e.g. /config) and commands that opened an interactive
// main-input prompt (e.g. /goal) handle their own feedback and are not echoed.
func (a *App) echoCommandResult(result *core.RouteResult, input, output string) {
	subs := a.subs
	if subs == nil {
		return
	}
	// Internal commands are not echoed into the chat viewport and never
	// forwarded to the LLM. They are purely in-process (e.g., /config opens
	// the wizard). The command itself is responsible for user feedback via
	// status messages, flash notifications, or the TUI event channel.
	if result.Command != nil && core.IsInternal(result.Command) {
		if subs.tuiEngine != nil {
			subs.tuiEngine.RequestRender()
		}
		return
	}

	// A command that opened an interactive main-input prompt (e.g. /goal)
	// must not be echoed as "> /goal ... completed"; the prompt itself is
	// the user-facing feedback.
	if a.pendingInput != nil {
		if subs.tuiEngine != nil {
			subs.tuiEngine.RequestRender()
		}
		return
	}

	if output != "" && subs.chat != nil {
		// Finalize any in-progress streaming block before the command result
		// lands, so the result is appended AFTER a complete block and the
		// next streamed content starts a fresh block after it.
		a.endCurrentStream()
		subs.chat.AddSystemMessage(fmt.Sprintf("> %s", input))
		subs.chat.AddSystemMessage(output)
		if subs.tuiEngine != nil {
			subs.tuiEngine.RequestRender()
		}
	}
}

// beginCommandPlaceholder shows a command's synchronous activity before Run
// so there is no silent gap between submit and first feedback. ActivityCommand
// supplies a specific label; other commands use "executing /cmd ...". It
// returns true when the placeholder was shown and the
// caller must Clear it after Execute. Doc-suffix lookups (/cmd:?, /cmd:??)
// and not-found parses are instant; only actual execution gets the
// placeholder.
func (a *App) beginCommandPlaceholder(result *core.RouteResult, trimmed string) bool {
	subs := a.subs
	if result.Command == nil || result.DocLevel != core.DocSuffixNone || subs.statusMsg == nil {
		return false
	}
	if subs.tuiEngine == nil {
		return false
	}
	label := core.ActivityHintOf(result.Command, result.Args)
	if label == "" {
		label = fmt.Sprintf("executing %s ...", trimmed)
	}
	subs.statusMsg.Reset()
	subs.statusMsg.Show(label)
	subs.tuiEngine.RequestRender()
	return true
}

// recordCommandInSessionStore writes a synthetic user content event for
// non-internal slash commands so sessions that consist only of commands (e.g.
func (a *App) recordCommandInSessionStore(result *core.RouteResult, input string) {
	if result == nil || result.Command == nil || core.IsInternal(result.Command) {
		return
	}
	subs := a.subs
	if subs == nil || subs.sessionStore == nil {
		return
	}
	subs.sessionStore.WriteEvent(agentic.OutputEvent{
		Type: agentic.EventContent,
		Role: agentic.User,
		Text: input,
	})
}

func (a *App) handleHelpCommand() {
	subs := a.subs
	if subs == nil || subs.chat == nil || subs.registry == nil {
		return
	}
	var b strings.Builder
	b.WriteString("# Goa Commands\n\n")
	for _, cmd := range subs.registry.All() {
		name := cmd.Name()
		desc := cmd.ShortHelp()
		if desc == "" {
			desc = "no description"
		}
		b.WriteString(fmt.Sprintf("- **/%s** — %s\n", name, desc))
	}
	b.WriteString("\nType `/command:?` for short help, `/command:??` for long help.")
	subs.chat.AddSystemMessage(b.String())
	if subs.tuiEngine != nil {
		subs.tuiEngine.RequestRender()
	}
}
