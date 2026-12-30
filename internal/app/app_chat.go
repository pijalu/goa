// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/internal/sandbox"
	"github.com/pijalu/goa/internal/webui"
	"github.com/pijalu/goa/tui"
)

// --- Small App helpers shared by chat actions / tap / serializer ---

func (a *App) liveSessionID() string {
	if a == nil || a.subs == nil {
		return ""
	}
	if a.subs.sessionStore != nil {
		if sid := a.subs.sessionStore.SessionID(); sid != "" {
			return sid
		}
	}
	if a.subs.agentMgr != nil {
		return a.subs.agentMgr.SessionID()
	}
	return ""
}

// isCommandBusy reads commandBusy (commandLoop-confined field).
func (a *App) isCommandBusy() bool {
	return a != nil && a.commandBusy
}

func (a *App) clockNowMS() int64 {
	return time.Now().UnixMilli()
}

// withOriginClientID runs fn on commandLoop with originClientID set for the
// duration of fn, restoring the previous value afterwards.
func (a *App) withOriginClientID(origin string, fn func()) {
	prev := a.originClientID
	a.originClientID = origin
	defer func() { a.originClientID = prev }()
	fn()
}

// afterChatCommandOnLoop runs semantic projection/boundary bookkeeping after
// a slash command starts or finishes. Safe to call on commandLoop with chatTap
// inactive (refresh/queue notifications stay nil-safe).
func (a *App) afterChatCommandOnLoop() {
	if a == nil {
		return
	}
	if a.chatTap != nil && a.chatTap.active {
		a.chatTap.afterCommandBoundary()
	}
	if ca := a.chatActions; ca != nil {
		ca.requestSessionsRefresh()
	}
}

// noteSessionRestoreCommandOnLoop marks an explicit named session restore
// (from composer, RunCommand, or LoadSession) so chatTap rotates the session
// epoch once when the command completes — even when name == current SessionID.
func (a *App) noteSessionRestoreCommandOnLoop(result *core.RouteResult) {
	if a == nil || a.chatTap == nil || result == nil || result.Command == nil || result.DocLevel != core.DocSuffixNone {
		return
	}
	if result.Command.Name() == "session" && len(result.Args) >= 2 && result.Args[0] == "restore" && strings.TrimSpace(result.Args[1]) != "" {
		a.chatTap.expectedRotateHint = "restore"
	}
}

// steerTextToTargetOnLoop routes text to a non-main steering target on
// commandLoop: durable orchestrator agent ID / role via SteerRuntime, or
// running foreground workflow via InjectSteering. Returns true when delivered.
func (a *App) steerTextToTargetOnLoop(target, text string) bool {
	if a == nil || a.subs == nil {
		return false
	}
	msg := strings.TrimSpace(text)
	if msg == "" {
		return false
	}
	subs := a.subs
	if rt := liveOrchRuntime(subs); orchRuntimeRunning(rt) {
		if _, err := commands.SteerRuntime(rt, commands.OrchestrateInput{ID: target, Message: msg}); err == nil {
			rememberSteerChrome(subs, msg)
			return true
		}
	}
	if fg := subs.foregroundOrch; fg != nil && fg.Running() {
		fg.InjectSteering(msg)
		rememberSteerChrome(subs, msg)
		return true
	}
	return false
}

func rememberSteerChrome(subs *subsystems, msg string) {
	if subs.steeringChrome != nil {
		subs.steeringChrome.Add(msg)
	}
	if subs.tuiEngine != nil {
		subs.tuiEngine.RequestRender()
	}
}

// needsProjectTrustPrompt extracts the exact .agents/skills SKILL.md directory
// detection shared by stdin TUI trust and server broker trust prompts.
func (a *App) needsProjectTrustPrompt(projectDir string) (int, []string, bool) {
	if a == nil || a.subs == nil || a.subs.trustMgr == nil {
		return 0, nil, false
	}
	mgr := a.subs.trustMgr
	if !mgr.NeedProjectTrustPrompt() {
		return 0, nil, false
	}
	projectSkillsDir := filepath.Join(projectDir, ".agents", "skills")
	entries, err := os.ReadDir(projectSkillsDir)
	if err != nil || len(entries) == 0 {
		return 0, nil, false
	}
	paths := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		full := filepath.Join(projectSkillsDir, e.Name())
		if _, err := os.Stat(filepath.Join(full, "SKILL.md")); err == nil {
			paths = append(paths, full)
		}
	}
	if len(paths) == 0 {
		return 0, nil, false
	}
	return len(paths), paths, true
}

// --- Session lifecycle shared by RunContext and RunChatContext ---

func (a *App) initSessionCommon(engine *tui.TUI, chatVP *tui.ChatViewport) {
	subs := a.subs
	a.activatePluginUI(engine)
	subs.clarifyFn = func(title, summary, question string, options []string, step, total int) (string, bool) {
		card := tui.NewClarifyCard(title, summary, question, options)
		card.SetProgress(step, total)
		return a.clarify(card)
	}
	if subs.toolRegistry != nil {
		attachClarifyTool(subs.toolRegistry, subs.clarifyFn)
		attachEscalationApprover(subs.toolRegistry, func(ctx context.Context, req sandbox.EscalationRequest) (bool, error) {
			return a.approveSandboxEscalation(ctx, engine, req)
		})
	}
	a.wireToolConfirmation(engine)
	subs.goalConfirmFn = a.goalMutationConfirmer(engine)
	attachGoalMutator(subs.toolRegistry, subs.goalConfirmFn)
	a.loadPersistedPathApprovals()

	if chatVP != nil {
		if subs.skillRegistry != nil {
			showStartupBanner(subs, chatVP)
		}
		showStartupDiagnostics(subs.cfgReport, chatVP)
	}
	if subs.perfLoad {
		a.startPerfLoad()
		return
	}
	a.startInitialAgentSessionIfReady(chatVP)
}

// startInitialAgentSessionIfReady starts the boot session once every required
// surface exists, then applies startup --resume onto that live session. Startup
// --resume restores synchronously before webReady (server modes) and before the
// first interactive prompt, so user input can never race ahead of restoration.
func (a *App) startInitialAgentSessionIfReady(chatVP *tui.ChatViewport) {
	subs := a.subs
	if subs.providerMgr == nil || subs.agentMgr == nil || subs.toolRegistry == nil ||
		subs.footer == nil || subs.tuiEngine == nil || chatVP == nil {
		return
	}
	startAgentSession(subs, chatVP)
	if subs.opts.Resume && subs.agentMgr.CurrentAgent() != nil {
		a.resumeLastSessionInteractive(chatVP)
	}
}

func (a *App) teardownSessionLoops() {
	if a == nil || a.subs == nil {
		return
	}
	subs := a.subs
	if a.titleCtl != nil {
		a.titleCtl.stop()
	}
	if subs.dreamScheduler != nil {
		subs.dreamScheduler.writeSchedulerState()
		subs.dreamScheduler.Stop()
	}
	if a.usageStore != nil {
		_ = a.usageStore.Close()
		a.usageStore = nil
	}
	if subs.replayRunner != nil {
		subs.replayRunner.Close()
		subs.replayRunner = nil
	}
}

// attachChatRuntimeToApp binds the session's chat runtime to this App, wires
// prompter/actions/tap/sessions worker, and marks render loop activity.
func (a *App) attachChatRuntimeToApp(renderActive bool) {
	if a == nil || a.subs == nil {
		return
	}
	subs := a.subs
	rt := subs.chatRT
	if rt == nil {
		built, err := buildChatRuntime(subs, subs.opts, serverAddr(subs.opts), authConfigOrZero(subs.opts), nil)
		if err != nil {
			return
		}
		subs.chatRT = built
		rt = built
	}
	rt.rebindApp(a)
	if rt.actions != nil {
		rt.actions.startSessionsWorker()
	}
	if renderActive {
		a.renderActiveFlag.Store(true)
	}
	subs.onRenderActive = func() { a.ensureRenderLoopStarted() }
}

func authConfigOrZero(opts RuntimeOptions) webui.AuthConfig {
	cfg, err := webuiAuthConfig(opts)
	if err != nil {
		return webui.AuthConfig{}
	}
	return cfg
}

// ensureRenderLoopStarted lazily starts terminal/renderLoop for console/cells
// tabs and activates dual-surface prompting + semantic chat tap.
func (a *App) ensureRenderLoopStarted() {
	if a == nil || a.subs == nil || a.subs.tuiEngine == nil {
		return
	}
	engine := a.subs.tuiEngine
	engine.EnsureRenderLoop()
	engine.ApplySync(func() {
		a.renderActiveFlag.Store(true)
		if a.chatTap != nil && !a.chatTap.active {
			_ = a.chatTap.seedFullOnLoop()
		}
	})
}

func (a *App) shutdownChatRuntime(reason string) {
	if a == nil || a.subs == nil || a.subs.chatRT == nil {
		return
	}
	a.subs.chatRT.close(reason)
}

// buildChatTUI builds and wires TUI components without starting terminal raw
// mode, renderLoop, or calling RenderNow (render-less native chat).
func (a *App) buildChatTUI() (*tui.TUI, *tui.ChatViewport, *tui.Editor) {
	subs := a.subs
	engine, chatVP, agentContent, agentTabBar, agentCtxBar, statusBar, goalBubble, steeringChrome, inp, statusFooter, bgPanel := a.createTUIComponents()
	subs.goalBubble = goalBubble
	subs.steeringChrome = steeringChrome
	a.configureKeyLogging(engine)
	a.attachInputHandlers(inp, engine)
	a.assembleEngine(engine, headerFrom(subs.projectDir), chatVP, agentContent, agentTabBar, agentCtxBar, statusBar, goalBubble, steeringChrome, bgPanel, inp, statusFooter)
	a.configureInputEditor(inp, engine)
	a.applyThinkingLevelToUI(mainThinkingLevel(subs))
	inp.SetOnSubmit(a.makeSubmitHandler(engine, chatVP))
	inp.OnImagePaste = func(path string) {
		a.handlePastedImage(engine, chatVP, path)
	}
	a.finalizeTUI(engine, chatVP, agentContent, agentTabBar, statusFooter, statusBar, bgPanel, inp)
	return engine, chatVP, inp
}

func (a *App) prepareChatHostSubs() {
	subs := a.subs
	if subs.cfg == nil {
		subs.cfg = &config.Config{}
	}
	if subs.terminal == nil {
		subs.terminal = webui.NewVirtualTerminal(webui.DefaultCols, webui.DefaultRows)
	}
	if subs.events == nil {
		subs.events = event.MakeBus(1024, 32, 32, 32)
	}
	if subs.registry == nil {
		subs.registry = core.NewCommandRegistry()
	}
	if subs.cmdRouter == nil {
		subs.cmdRouter = core.NewCommandRouter(subs.registry, nil)
	}
}

// RunChatContext runs the session actor (commandLoop) + chat backend without
// cell-grid rendering. Never reads stdin for trust or wizard; project trust is
// prompted via broker after markWebReady. Returns false on session end.
func (a *App) RunChatContext(ctx context.Context) bool {
	if a == nil || a.subs == nil {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	subs := a.subs
	a.prepareChatHostSubs()
	initTheme(subs.cfg)
	initSpinner(subs.cfg)
	go internal.PruneImages()

	engine, chatVP, inp := a.buildChatTUI()
	engine.RunCommandLoop()
	a.attachChatRuntimeToApp(false)
	a.startBackgroundHistoryLoad(inp, engine)
	a.initSessionCommon(engine, chatVP)
	a.startAsyncPluginLoad(engine)

	done := a.setupEventHandlers(engine, chatVP, inp)
	engine.ApplySync(func() {
		if a.chatTap != nil && !a.chatTap.active {
			_ = a.chatTap.seedFullOnLoop()
		}
	})
	a.markWebReady()
	a.watchStopContext(ctx, engine)
	subs.startConfigWatcher()
	go a.postStartPrompts(ctx, engine)
	a.startTitleStartupHook()

	select {
	case <-done:
	case <-engine.Stopped():
	}
	a.teardownSessionLoops()
	a.shutdownChatRuntime("session ended")
	engine.Stop()
	a.renderActiveFlag.Store(false)
	subs.stopConfigWatcher()
	return false
}

func (a *App) postStartPrompts(ctx context.Context, engine *tui.TUI) {
	p := a.prompter
	if p != nil {
		a.promptProjectTrustForServer(ctx, p, engine)
	}
	if ctx != nil && ctx.Err() != nil {
		return
	}
	a.announceConfigIssues()
	if ctx != nil && ctx.Err() != nil {
		return
	}
	a.offerConfigRepair()
}

// promptProjectTrustForServer asks project skill trust via broker Confirm
// (never stdin). Only explicit trust/deny persists SetProjectTrustPrompted;
// cancel, timeout, close or session end leaves trust unprompted and untrusted.
func (a *App) promptProjectTrustForServer(ctx context.Context, p Prompter, engine *tui.TUI) {
	if ctx == nil {
		ctx = context.Background()
	}
	skillCount, paths, ok := a.needsProjectTrustPrompt(a.subs.projectDir)
	if !ok || p == nil {
		return
	}
	mgr := a.subs.trustMgr
	ch := make(chan string, 1)
	opts := ConfirmOptions{
		Title:       "Trust skills in .agents/skills/?",
		Body:        projectTrustPromptBody(skillCount, paths),
		BodyFormat:  "markdown",
		Items:       projectTrustOptions(),
		DefaultID:   "deny",
		AllowCancel: true,
	}
	p.Confirm(opts, func(val string) {
		select {
		case ch <- val:
		default:
		}
	})

	var stopped <-chan struct{}
	if engine != nil {
		stopped = engine.Stopped()
	}
	var choice string
	select {
	case choice = <-ch:
	case <-ctx.Done():
		return
	case <-stopped:
		return
	}

	switch choice {
	case "trust":
		if err := mgr.SetProjectTrustPrompted(true); err != nil {
			return
		}
		a.apply(func() { a.reloadSkills() })
	case "deny":
		_ = mgr.SetProjectTrustPrompted(false)
	default:
		// Cancel / timeout / close: do not persist SetProjectTrustPrompted.
	}
}

func projectTrustOptions() []tui.SelectorItem {
	return []tui.SelectorItem{
		{Value: "trust", Label: "Trust all project skills", Description: "Load and enable skills from .agents/skills/"},
		{Value: "deny", Label: "Do not trust project skills", Description: "Keep project skills disabled (individual skills can be trusted with /trust allow)"},
	}
}

func projectTrustPromptBody(count int, paths []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "This project has **%d** skill(s) in `.agents/skills/`:\n\n", count)
	for _, p := range paths {
		fmt.Fprintf(&b, "- `%s`\n", p)
	}
	b.WriteString("\nTrust these project skills?")
	return b.String()
}
