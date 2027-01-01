// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/background"
	"github.com/pijalu/goa/internal/diag"
	"github.com/pijalu/goa/internal/spinner"
	"github.com/pijalu/goa/tui"
	"github.com/pijalu/goa/tui/agentctx"
	bgpanel "github.com/pijalu/goa/tui/background"
	goaltui "github.com/pijalu/goa/tui/goal"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

// titleBrand is the brand prefix used for the terminal window title. It is a
// single source of truth so the running-command, project-dir, and stats titles
// stay consistent.
const titleBrand = "⬡"

func (a *App) buildTUI() (*tui.TUI, *tui.ChatViewport, *tui.Editor) {
	subs := a.subs

	engine, chat, agentContent, agentTabBar, agentCtxBar, statusBar, goalBubble, steeringChrome, inp, statusFooter, bgPanel := a.createTUIComponents()
	subs.goalBubble = goalBubble
	subs.steeringChrome = steeringChrome
	a.configureKeyLogging(engine)
	a.attachInputHandlers(inp, engine)
	a.assembleEngine(engine, headerFrom(subs.projectDir), chat, agentContent, agentTabBar, agentCtxBar, statusBar, goalBubble, steeringChrome, bgPanel, inp, statusFooter)
	a.configureInputEditor(inp, engine)
	a.startBackgroundHistoryLoad(inp, engine)
	a.applyThinkingLevelToUI(mainThinkingLevel(subs))

	// The submit path must exist BEFORE the engine starts. `engine.Start` flushes
	// the input bytes a client sent while the listener was already accepting but
	// the session was still wiring itself up (webui.VirtualTerminal replays them);
	// if SetOnSubmit is wired afterwards, a replayed Enter is consumed with no
	// handler attached and the typed text sits in the editor forever — the
	// reported "keystrokes typed while the session is still starting are not acted
	// on" (bugs.md B7). Wiring here makes every replayed key effective.
	inp.SetOnSubmit(a.makeSubmitHandler(engine, chat))
	inp.OnImagePaste = func(path string) {
		a.handlePastedImage(engine, chat, path)
	}

	// The TUI owns the terminal from here on: any diagnostic still writing to
	// stderr would paint over the screen. A session log file installed earlier
	// keeps the sink; otherwise diagnostics are dropped (bugs.md B4).
	diag.SetOutputUnlessSet(io.Discard)
	if err := engine.Start(); err != nil {
		// TUI startup failure is fatal — and must say so: exiting silently
		// left the user staring at an unchanged terminal with no diagnosis.
		fmt.Fprintf(os.Stderr, "goa: failed to start the terminal UI: %v\n", err)
		exitAfterFlush(1)
	}

	a.finalizeTUI(engine, chat, agentContent, agentTabBar, statusFooter, statusBar, bgPanel, inp)
	return engine, chat, inp
}

func headerFrom(projectDir string) *tui.Header {
	h := tui.NewHeader("goa", internal.Version)
	return h
}

func (a *App) createTUIComponents() (*tui.TUI, *tui.ChatViewport, *orchpanel.AgentContent, *orchpanel.AgentTabBar, *agentctx.AgentTabBar, *tui.StatusMsg, *goaltui.Bubble, *tui.SteeringChrome, *tui.Editor, *tui.Footer, *bgpanel.Panel) {
	ft := a.createTerminal()
	engine := tui.NewTUI(ft)
	registerEmergencyTerminalRestore(engine.Stop)
	a.configureRenderTrace(engine)
	a.initTitleController(engine)
	// T1: construct the main agent as an AgentTranscript owned by the
	// per-agent view registry. chat is the main view's ChatViewport, mounted
	// into the engine exactly as before — a pure extraction with no behavior
	// change (the registry holds only this one, always-active view).
	reg := agentctx.NewAgentViewRegistry()
	mainTranscript := agentctx.NewAgentTranscript(agentctx.MainAgentID)
	reg.Add(agentctx.MainAgentID, &agentctx.AgentView{Transcript: mainTranscript, Compositor: mainTranscript.Compositor()})
	mainTranscript.Mount()
	a.subs.agentRegistry = reg
	chat := mainTranscript.View()
	a.configureChat(chat)
	// T3: when the scrollback-replay gate resolves ON, create the dedicated
	// ReplayRunner against the engine's compositor. It stays idle until a view
	// switch submits a backlog; when the gate is OFF the field stays nil and
	// switching keeps the T2 repaint-only behavior.
	if a.replayEnabled() {
		a.subs.replayRunner = agentctx.NewReplayRunner(engine.Compositor(), 0)
	}
	// T2: the per-delegation tab strip reads the registry (pull-based); with a
	// single view it renders nothing, so the single-agent layout is unchanged.
	agentCtxBar := agentctx.NewAgentTabBar(reg)
	return engine, chat, orchpanel.NewAgentContent(), orchpanel.NewAgentTabBar(), agentCtxBar, tui.NewStatusMsg(), goaltui.NewBubble(), tui.NewSteeringChrome(), tui.NewEditor(), a.newFooter(), bgpanel.NewPanel(nil)
}

func (a *App) createTerminal() tui.Terminal {
	terminal := a.subs.terminal
	if terminal == nil {
		terminal = tui.NewProcessTerminal()
	}
	logPath := a.subs.cfg.Logging.TerminalLog
	if logPath == "" {
		logPath = os.Getenv("GOA_DEBUG_TERMINAL")
	}
	if logPath == "" {
		return terminal
	}
	lt, err := tui.NewLogTerminal(terminal, logPath)
	if err != nil {
		if a.subs.logger != nil {
			a.subs.logger.Log(agentic.Error, "failed to enable terminal debug log %s: %v", logPath, err)
		}
		return terminal
	}
	if a.subs.logger != nil {
		a.subs.logger.Log(agentic.Info, "terminal debug log enabled: %s", logPath)
	}
	return lt
}

func (a *App) configureRenderTrace(engine *tui.TUI) {
	path := a.renderTracePath()
	if path == "" {
		return
	}
	if err := engine.SetRenderTrace(path); err != nil {
		if a.subs.logger != nil {
			a.subs.logger.Log(agentic.Error, "failed to enable render trace %s: %v", path, err)
		}
		return
	}
	if a.subs.logger != nil {
		a.subs.logger.Log(agentic.Info, "render trace enabled: %s", path)
	}
}

func (a *App) configureChat(chat *tui.ChatViewport) {
	if cfg := a.subs.cfg; cfg != nil {
		chat.SetToolsConfig(cfg.TUI.Tools.View == config.ToolViewFull, cfg.TUI.Tools.PreviewLines, cfg.TUI.Tools.ShowRead)
		chat.SetMaxScrollbackLines(cfg.TUI.EffectiveMaxScrollbackLines())
	}
}

func (a *App) newFooter() *tui.Footer {
	footer := tui.NewFooter()
	if cfg := a.subs.cfg; cfg != nil {
		configureFooterModeLine(footer, cfg.TUI.ModeLine)
	}
	footer.SetData(tui.FooterData{Workdir: a.subs.projectDir})
	footer.RefreshGit()
	return footer
}

// configureFooterModeLine keeps unchanged copies of the pre-renderer default
// segment lists on the legacy footer path. Those lists were inert when they
// shipped and were copied into generated user configs; activating them now
// would regress the standard two-row footer those users already had.
func configureFooterModeLine(footer *tui.Footer, cfg config.ModeLineSegmentConfig) {
	if isPreRendererModeLineDefault(cfg) {
		footer.SetModeLine(nil, nil)
		return
	}
	footer.SetModeLine(cfg.Left, cfg.Right)
}

func isPreRendererModeLineDefault(cfg config.ModeLineSegmentConfig) bool {
	return slices.Equal(cfg.Left, []string{"app-badge", "mode-badge", "current-file"}) &&
		slices.Equal(cfg.Right, []string{"token-bar", "activity", "help-hint"})
}

func (a *App) configureKeyLogging(engine *tui.TUI) {
	cfg := a.subs.cfg
	if !cfg.Logging.TraceKeys {
		return
	}
	logPath := a.keyLogPath()
	if err := engine.SetKeyLog(logPath); err != nil {
		a.subs.logger.Log(agentic.Error, "failed to enable key trace log: %v", err)
	}
}

func (a *App) keyLogPath() string {
	cfg := a.subs.cfg
	if cfg.Logging.File != "" {
		return cfg.Logging.File
	}
	if cd, err := os.UserCacheDir(); err == nil {
		return filepath.Join(cd, "goa", "keys.log")
	}
	return filepath.Join(a.subs.projectDir, ".goa", "keys.log")
}

// renderTracePath resolves the per-frame compositor trace destination from
// config, falling back to the GOA_DEBUG_RENDER convenience env var. Mirrors
// the terminal-log resolution above.
func (a *App) renderTracePath() string {
	if a.subs.cfg.Logging.RenderTrace != "" {
		return a.subs.cfg.Logging.RenderTrace
	}
	return os.Getenv("GOA_DEBUG_RENDER")
}

func (a *App) attachInputHandlers(inp *tui.Editor, engine *tui.TUI) {
	subs := a.subs
	inp.OnEscape = func() { a.handleEscape() }
	engine.OnDeleteLast = func() {
		if subs.chat != nil && subs.tuiEngine != nil {
			subs.chat.RemoveLastMessage()
			subs.tuiEngine.RequestRender()
		}
	}
	engine.OnToggleGoalBubble = func() {
		if subs.goalBubble != nil {
			subs.goalBubble.ToggleCollapse()
		}
	}
	engine.OnCycleThinkingLevel = func() { a.handleCycleThinkingLevel() }
	engine.OnChangeMode = func() { a.handleChangeMode() }
	engine.OnOpenModeSelector = func() { a.handleOpenModeSelector() }
	engine.OnCycleAutonomy = func() { a.handleCycleAutonomy() }
	engine.OnChangeModel = func() { a.handleChangeModel() }
	engine.OnToggleThinkingBlocks = func() { a.handleToggleThinkingBlocks() }
	engine.OnOpenAgentTabs = func() { a.openAgentTabSelector() }
	// T5: multi-agent tab strip navigation (Tab/Shift+Tab, Alt+]/[, digits).
	engine.OnAgentTabNext = func() { a.handleCycleAgentTab(1) }
	engine.OnAgentTabPrev = func() { a.handleCycleAgentTab(-1) }
	engine.OnAgentTabDigit = func(i int) { a.handleJumpAgentTab(i) }
	engine.OnEditSteering = func() { a.handleEditSteering(engine, subs.chat) }
	a.wireOrchCommandCallbacks()
	engine.OnCancelInputRequest = func() bool { return a.cancelPendingMainInput() }
	// A server's life is owned by the console that started it, not by a
	// keystroke: a browser Ctrl+C/Ctrl+D on an empty input flashes a hint
	// instead of stopping the session — and with it the process every
	// attached viewer is watching. webReady exists only in `goa server`
	// wiring, which is what scopes the hook to server mode (the interactive
	// TUI keeps quit-as-quit).
	if a.subs.webReady != nil {
		engine.OnStopRequest = func() {
			if a.subs.chat != nil {
				a.subs.chat.AddFlashMessage("⚡ served by `goa server` — stop it from the console it was started in (Ctrl+C there)")
			}
		}
	}
}

// handleEscape cancels an active main-input prompt ONLY (restoring prior draft
// and title) and returns without interrupting work. With no prompt pending it
// is a HARD STOP for running work — it never stops or exits goa (never calls
// TUI.Stop): it cancels main/orchestrator turns, drops queued orchestrator
// steering, restores main steering text, clears chrome, and cleans up
// PTYs/background processes.
func (a *App) handleEscape() {
	if a.cancelPendingMainInput() {
		return
	}
	a.interruptWork("Escape pressed", true)
}

// interruptWork is the shared hard-stop body for Escape and chat turn.cancel.
// When restoreToEditor is true (TUI Esc), restored steering text is merged into
// the main input editor; when false (chat Stop), the restored steering string is
// returned to the caller (delivered to the originating composer via op #21) and
// chrome is still always cleared.
func (a *App) interruptWork(detail string, restoreToEditor bool) string {
	subs := a.subs
	if a.commandCancel != nil {
		a.commandCancel()
	}
	if subs.agentMgr != nil {
		subs.agentMgr.CancelTurn("user_interrupt", detail)
	}
	restored := ""
	if restoreToEditor {
		// ESC is a hard stop (S1): main-agent queued text is restored to the input
		// line (never auto-sent), chrome is ALWAYS cleared.
		a.restoreSteeringToInput(subs.chat, false)
	} else {
		restored = a.takeMainSteeringText()
	}
	if subs.goalDriver != nil {
		subs.goalDriver.Stop()
	}
	a.cancelActiveOrchestrations()
	if subs.ptyMgr != nil {
		subs.ptyMgr.Cleanup()
	}
	if subs.toolRegistry != nil {
		a.stopBackgroundProcesses()
	}
	return restored
}

func (a *App) takeMainSteeringText() string {
	subs := a.subs
	defer func() {
		if subs.steeringChrome != nil {
			subs.steeringChrome.Clear()
		}
	}()
	if subs.agentMgr == nil {
		return ""
	}
	if sq := subs.agentMgr.SteeringQueue(); sq != nil {
		return strings.Join(sq.Flush(), "\n\n")
	}
	return ""
}

// orchRuntimeRunning reports whether an orchestrator runtime's Done channel
// is still open (running or still unwinding). Nil rt or closed Done() is false.
func orchRuntimeRunning(rt *orchestrator.Runtime) bool {
	if rt == nil {
		return false
	}
	select {
	case <-rt.Done():
		return false
	default:
		return true
	}
}

// cancelActiveOrchestrations cancels foreground and durable orchestrator runs
// (rt.Cancel is idempotent and safe after finish) and clears orchestrator
// steering queues. Sets/clears App.orchStopping based on liveness and flashes
// "⏹ orchestration stop requested (Esc)" at most once per stop episode.
func (a *App) cancelActiveOrchestrations() {
	subs := a.subs
	fgRunning := subs.foregroundOrch != nil && subs.foregroundOrch.Running()
	if subs.foregroundOrch != nil {
		subs.foregroundOrch.Cancel()
	}
	var rt *orchestrator.Runtime
	if subs.orchActive != nil {
		rt = subs.orchActive.Get()
	}
	rtWasRunning := orchRuntimeRunning(rt)
	if rt != nil {
		rt.Cancel()
		rt.ClearSteering()
	}
	teamWfRunning := false
	if subs.teamManager != nil {
		_, teamWfRunning = subs.teamManager.ActiveWorkflowRun()
		subs.teamManager.CancelWorkflowRun()
	}
	stopping := rtWasRunning || fgRunning || teamWfRunning
	alreadyStopping := a.orchStopping.Swap(stopping)
	if stopping && !alreadyStopping && subs.chat != nil {
		subs.chat.AddFlashMessage("⏹ orchestration stop requested (Esc)")
	}
}

func (a *App) stopBackgroundProcesses() {
	for _, name := range []string{"bg_exec", "ssh_bash"} {
		tool, ok := a.subs.toolRegistry.Get(name)
		if !ok {
			continue
		}
		if stopper, ok := tool.(interface{ StopAll() }); ok {
			stopper.StopAll()
		}
	}
	// A manager whose tool was toggled off is no longer in the registry; close
	// its sessions here so none can outlive the process.
	if a.subs.sshMgr != nil {
		a.subs.sshMgr.CloseAll()
	}
	// Shut down gopls so it does not leak across restarts/reloads.
	if a.subs.lspMgr != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = a.subs.lspMgr.Close(ctx)
		cancel()
	}
	// Shut down MCP server connections so child processes/remote clients do not leak.
	if a.subs.mcpManager != nil {
		a.subs.mcpManager.Close()
	}
}

// spinnerLocation returns the configured busy-spinner placement: "chat"
// (default, in-chat status line) or "statusbar" (footer-only busy frame).
func spinnerLocation(cfg *config.Config) string {
	if cfg != nil && cfg.TUI.SpinnerLocation == "statusbar" {
		return "statusbar"
	}
	return "chat"
}

func (a *App) assembleEngine(engine *tui.TUI, header *tui.Header, chat *tui.ChatViewport, agentContent *orchpanel.AgentContent, agentTabBar *orchpanel.AgentTabBar, agentCtxBar *agentctx.AgentTabBar, statusBar *tui.StatusMsg, goalBubble *goaltui.Bubble, steeringChrome *tui.SteeringChrome, bgPanel *bgpanel.Panel, inp *tui.Editor, footer *tui.Footer) {
	_ = agentContent
	_ = agentTabBar
	engine.AddChild(header)
	engine.AddChild(chat)
	// Pinned live status for a running tool whose widget scrolled into
	// terminal scrollback (bugs.md §2): renders zero rows while none exists,
	// one ticking row while one does. Sits directly under the transcript.
	engine.AddChild(tui.NewToolLiveStrip(chat))
	// Live summarize snapshot sits directly above the status line (after
	// ToolLiveStrip, before statusBar) so streaming summary text stays pinned
	// out of the chat transcript. Renders zero rows while inactive.
	a.mountSummarizeStreamPanel(engine)
	// In "statusbar" spinner-location mode the busy spinner renders only next
	// to the model in the footer: the in-chat status line stays out of the
	// timeline/scrollback. The StatusMsg still runs (Show/Clear/tick drive the
	// shared spinner frame the footer busy indicator consumes).
	if spinnerLocation(a.subs.cfg) != "statusbar" {
		engine.AddChild(statusBar)
	}
	// Transient flash banner in pinned bottom chrome: outside overlays'
	// transcript-row clamp so an open Selector never hides it. Renders zero
	// rows while idle and is independent of spinnerLocation (never touches
	// statusMsg).
	flashLine := tui.NewFlashLine()
	flashLine.SetTUI(engine)
	a.subs.flashLine = flashLine
	engine.AddChild(flashLine)
	engine.AddChild(goalBubble)
	engine.AddChild(steeringChrome)
	engine.AddChild(bgPanel)
	// T2: the per-delegation tab strip sits immediately above the input editor
	// (same insertion point as the orchestration tabs — minimal redraw
	// surface). It renders zero rows while a single view is registered.
	engine.AddChild(agentCtxBar)
	engine.AddChild(inp)
	engine.AddChild(footer)
	engine.SetFocus(inp)
}

func (a *App) configureInputEditor(inp *tui.Editor, engine *tui.TUI) {
	subs := a.subs
	cmdCompleter := a.buildCommandCompleter()
	fileComp := tui.NewFileCompleter(subs.projectDir)
	inp.SetCompleter(tui.NewCombinedCompleter(cmdCompleter, fileComp))
	subs.inputEditor = inp
	subs.cmdCompleter = cmdCompleter
	inp.SetMaxLines(3)
	inp.SetTUI(engine)
}

func (a *App) finalizeTUI(engine *tui.TUI, chat *tui.ChatViewport, agentContent *orchpanel.AgentContent, agentTabBar *orchpanel.AgentTabBar, footer *tui.Footer, statusBar *tui.StatusMsg, bgPanel *bgpanel.Panel, inp *tui.Editor) {
	subs := a.subs
	statusBar.SetTUI(engine)
	statusBar.SetOnFrameChange(func() {
		if chat != nil {
			chat.InvalidateRunningToolWidgets()
		}
	})

	if subs.bgMgr != nil && bgPanel != nil {
		bgPanel.SetSnapshot(func() []bgpanel.Task {
			return taskSnapshotsFromManager(subs.bgMgr)
		})
	}

	// Route the contextual title through the controller (single title writer);
	// the boot brand keeps priority until the startup transition plays.
	if a.titleCtl != nil {
		a.titleCtl.setBase(titleBrand + " - " + filepath.Base(subs.projectDir))
	} else {
		engine.SetTitle(titleBrand + " - " + filepath.Base(subs.projectDir))
	}

	subs.chat = chat
	subs.footer = footer
	subs.tuiEngine = engine
	subs.setCommandLoopRunner(func(fn func() error) error {
		return applyLiveConfigOnTUIEngine(engine, fn)
	})
	subs.statusMsg = statusBar
	subs.agentContent = agentContent
	subs.agentTabBar = agentTabBar
	subs.bgPanel = bgPanel

	// Drive the animated title from the status spinner: working → animate,
	// idle → static contextual title (Animated title bar).
	if a.titleCtl != nil && statusBar != nil {
		statusBar.SetOnSpinStateChange(func(spinning bool) {
			a.titleCtl.setWorking(spinning)
		})
	}

	footer.SetData(a.initialFooterData())
	tui.SetToolProjectDir(subs.projectDir)

	// Restore the goal bubble + footer goal fields from the persisted goal
	// (replayed from the durable store before the TUI existed —
	// Issue 1: no live GoalUpdate event covers it, so seed it here).
	a.seedGoalUI()
}

func taskSnapshotsFromManager(mgr *background.Manager) []bgpanel.Task {
	tasks := mgr.List()
	out := make([]bgpanel.Task, len(tasks))
	for i, t := range tasks {
		out[i] = bgpanel.Task{
			ID:        t.ID,
			Command:   t.Command,
			Status:    string(t.Status),
			PID:       t.PID,
			StartTime: t.StartTime,
		}
	}
	return out
}

func (a *App) initialFooterData() tui.FooterData {
	subs := a.subs
	mode := subs.effectiveModeState()
	return tui.FooterData{
		Workdir:                subs.projectDir,
		Profile:                string(mode.Major),
		Mode:                   string(mode.Autonomy),
		Model:                  activeModelDisplay(subs),
		Provider:               sessionProviderID(subs),
		CompanionModel:         companionModelDisplay(subs),
		ThinkingLevel:          mainThinkingLevel(subs),
		CompanionThinkingLevel: companionThinkingLevel(subs),
	}
}

func (a *App) buildCommandCompleter() *tui.CommandCompleter {
	cmdNames, descriptions := collectCmdNames(a.subs.registry)
	addAliases(cmdNames, descriptions, a.subs.cfg.Aliases)

	cmdCompleter := tui.NewCommandCompleter(cmdNames, descriptions)
	cmdCompleter.SetArgCompleter(a.buildArgCompleter())

	if a.subs.commandStats != nil {
		cmdCompleter.SetFreqOrder(a.subs.commandStats.All())
	}
	cmdCompleter.SetMinThreshold(a.subs.cfg.Completion.MinUsageThreshold)
	cmdCompleter.SetMaxMostUsed(a.subs.cfg.Completion.MaxMostUsed)
	return cmdCompleter
}

// refreshCommandCompletion re-snapshots the command registry into the live
// completer. Commands registered after buildCommandCompleter ran — plugin
// commands like /quota, whose load is async — otherwise resolve on execute
// but never appear in completion. No-op if the completer was never built.
func (a *App) refreshCommandCompletion() {
	subs := a.subs
	if a.chatActions != nil {
		if subs.tuiEngine != nil && !subs.tuiEngine.OnCommandLoop() {
			ca := a.chatActions
			subs.tuiEngine.Apply(func() { ca.refreshCompletionCatalogOnLoop() })
		} else {
			a.chatActions.refreshCompletionCatalogOnLoop()
		}
	}
	if subs.cmdCompleter == nil {
		return
	}
	cmdNames, descriptions := collectCmdNames(subs.registry)
	addAliases(cmdNames, descriptions, subs.cfg.Aliases)
	subs.cmdCompleter.SetCommands(cmdNames, descriptions)
}

// collectCmdNames returns all command names and descriptions from the given
// registry. Command aliases are intentionally NOT listed: they still resolve
// when typed (CommandRegistry.Resolve), but surfacing them as separate
// entries makes one command look like two (e.g. /plugin vs /plugins).
func collectCmdNames(registry *core.CommandRegistry) ([]string, map[string]string) {
	allCmds := registry.All()
	cmdNames := make([]string, 0, len(allCmds))
	descriptions := make(map[string]string, len(allCmds)*2)
	for _, c := range allCmds {
		name := "/" + c.Name()
		cmdNames = append(cmdNames, name)
		descriptions[name] = c.ShortHelp()
		for _, alias := range c.Aliases() {
			// Description-only entry: keeps the alias discoverable in help
			// text without a duplicate row in the completion popup.
			descriptions["/"+alias] = c.ShortHelp()
		}
	}
	return cmdNames, descriptions
}

// addAliases adds user-defined aliases to the command name/description maps.
func addAliases(cmdNames []string, descriptions map[string]string, aliases map[string]string) {
	for alias, target := range aliases {
		a := "/" + alias
		cmdNames = append(cmdNames, a)
		descriptions[a] = "alias for /" + target
	}
}

// buildArgCompleter creates the argument completer function.
func (a *App) buildArgCompleter() func(cmdName, argPrefix string) []tui.Completion {
	return func(cmdName, argPrefix string) []tui.Completion {
		name := strings.TrimPrefix(cmdName, "/")
		cmd, found := resolveCommandOrAlias(a.subs.registry, name, a.subs.cfg.Aliases)
		if !found {
			return nil
		}
		ac, ok := cmd.(core.ArgCompleter)
		if !ok {
			return nil
		}
		ctx := core.Context{
			ProjectDir:       a.subs.projectDir,
			SkillRegistry:    a.subs.skillRegistry,
			ToolRegistry:     a.subs.toolRegistry,
			DocsProvider:     &DocsProvider{},
			MemoryStore:      a.subs.memStore,
			ProviderManager:  a.subs.providerMgr,
			Config:           a.subs.cfg,
			ReloadHandler:    &ReloadHandler{subs: a.subs},
			PTYManager:       a.subs.ptyMgr,
			WorkflowRegistry: a.subs.workflowReg,
		}
		comps := ac.CompleteArgs(ctx, argPrefix)
		result := make([]tui.Completion, len(comps))
		for i, c := range comps {
			result[i] = tui.Completion{Value: c.Value, Description: c.Description}
		}
		return result
	}
}

// resolveCommandOrAlias looks up a command by name, resolving aliases if not found.
func resolveCommandOrAlias(registry *core.CommandRegistry, name string, aliases map[string]string) (core.Command, bool) {
	cmd, found := registry.Resolve(name)
	if found {
		return cmd, true
	}
	if aliases != nil {
		if target, ok := aliases[name]; ok && !strings.Contains(target, ":") {
			return registry.Resolve(target)
		}
	}
	return nil, false
}

// initTheme applies the configured TUI theme.
func initTheme(cfg *config.Config) {
	if cfg.TUI.Theme == "light" {
		tui.TheTheme = tui.LightTheme()
	} else {
		tui.TheTheme = tui.DarkTheme()
	}
	tui.SyncToolTheme()
	initFontStyles(cfg)
}

// initFontStyles applies the configured SGR font-style toggles (bold/italic/
// underline/strikethrough) to the process-global ansi gate used by the
// markdown and inline renderers.
func initFontStyles(cfg *config.Config) {
	fs := cfg.TUI.FontStyles
	ansi.SetFontStyles(ansi.FontStyles{
		Bold:          fs.BoldEnabled(),
		Italic:        fs.ItalicEnabled(),
		Underline:     fs.UnderlineEnabled(),
		Strikethrough: fs.StrikethroughEnabled(),
	})
}

// initTitleController creates and starts the single window-title writer. It
// shows the boot brand "g⬡a" immediately ("Title bar startup
// sequence"); the startup-done hook (fired after async plugin/history load,
// or the 5s fallback) plays the transition, then the controller animates the
// title with the spinner while the agent works ("Animated title bar").
func (a *App) initTitleController(engine *tui.TUI) {
	animatedTitle := true
	if a.subs.cfg != nil {
		animatedTitle = a.subs.cfg.TUI.AnimatedTitleEnabled()
	}
	a.titleCtl = newTitleController(engine.SetTitle, titleSpinnerDefFor(a.subs.cfg), animatedTitle)
	a.titleCtl.run()
}

// titleSpinnerDefFor resolves the spinner definition used to animate the
// window title. The default is hexagon-black (⬢⬣, slow) per "Create a
// hexagon-black sequence — use it as default for terminal title"; an explicit
// tui.spinner value (other than the default hexagon) overrides it; "none"
// disables the animation.
func titleSpinnerDefFor(cfg *config.Config) spinner.Definition {
	if cfg != nil {
		switch cfg.TUI.Spinner {
		case "none":
			return spinner.Definition{}
		case "", "hexagon":
			// Unset or the default status spinner: the title animates with
			// hexagon-black instead.
			if def, ok := spinner.Get("hexagon-black"); ok {
				return def
			}
		default:
			if def, ok := spinner.Get(cfg.TUI.Spinner); ok {
				return def
			}
		}
	}
	if def, ok := spinner.Get("hexagon-black"); ok {
		return def
	}
	_, def := spinner.Default()
	return def
}

// spinnerDefFor resolves the spinner definition for the title/status
// animation from config: empty = default (hexagon), "none" = no animation,
// a name = that spinner (falling back to the default when unknown).
func spinnerDefFor(cfg *config.Config) spinner.Definition {
	if cfg == nil {
		_, def := spinner.Default()
		return def
	}
	name := cfg.TUI.Spinner
	if name == "none" {
		return spinner.Definition{}
	}
	if name == "" {
		_, def := spinner.Default()
		return def
	}
	if def, ok := spinner.Get(name); ok {
		return def
	}
	_, def := spinner.Default()
	return def
}

// initSpinner sets the active spinner from config. An empty or unset spinner
// name uses the default spinner (hexagon); "none" explicitly disables
// animation.
func initSpinner(cfg *config.Config) {
	name := cfg.TUI.Spinner
	if name == "none" {
		tui.SetSpinner(spinner.Definition{})
		return
	}
	tui.SetSpinner(spinnerDefFor(cfg))
}

// startBackgroundHistoryLoad scans all session input history files in the
// background and sets the editor's history when complete. The editor starts
// empty; history appears when the scan completes (typically sub-millisecond).
// This avoids blocking startup on filesystem I/O and works correctly when
// multiple Goa instances share a project directory.
func (a *App) startBackgroundHistoryLoad(inp *tui.Editor, engine *tui.TUI) {
	subs := a.subs
	if subs.sessionStore == nil {
		return
	}
	maxLoaded := 100
	if subs.cfg != nil && subs.cfg.TUI.History.MaxLoaded != nil {
		maxLoaded = *subs.cfg.TUI.History.MaxLoaded
	}
	if maxLoaded <= 0 {
		return // disabled
	}
	a.historyLoadDone = make(chan struct{})
	go func() {
		defer close(a.historyLoadDone)
		history := subs.sessionStore.LoadAllInputHistory(maxLoaded, "")
		if len(history) == 0 {
			return
		}
		engine.Apply(func() { inp.SetHistory(history) })
	}()
}

// applyThinkingLevelToUI propagates the thinking level to components that
// color their separator lines based on it.
func (a *App) applyThinkingLevelToUI(level string) {
	subs := a.subs
	color := tui.ThinkingLevelSeparatorColor(level)
	if subs.goalBubble != nil {
		subs.goalBubble.SetSeparatorColor(color)
	}
	if subs.inputEditor != nil {
		subs.inputEditor.SetThinkingLevel(level)
	}
}
