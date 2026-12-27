// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/lsp"
	"github.com/pijalu/goa/tools"
	"github.com/pijalu/goa/tools/ask"
	"github.com/pijalu/goa/tools/imagegen"
	"github.com/pijalu/goa/tui"
)

// coreContextForCommand builds the core.Context passed to slash commands.
func coreContextForCommand(subs *subsystems, app *App) core.Context {
	return coreContextForCommandWithMode(subs, app, false)
}

func coreContextForCommandWithMode(subs *subsystems, app *App, nonInteractive bool) core.Context {
	liveCfg := subs.liveConfig()
	if liveCfg == nil {
		liveCfg = &config.Config{}
	}
	ctx := core.Context{
		Config:                        liveCfg,
		NonInteractive:                nonInteractive,
		ProjectDir:                    subs.projectDir,
		InitialActiveProvider:         liveCfg.ActiveProvider,
		InitialActiveModel:            liveCfg.ActiveModel,
		AgentManager:                  subs.agentMgr,
		ExecutionController:           subs.execCtrl,
		ToolRegistry:                  toolRegistryFor(subs),
		ToolFactory:                   makeToolFactory(subs),
		ToolTeardown:                  makeToolTeardown(subs),
		ToolGateReason:                makeToolGateReason(subs),
		LiveTools:                     liveToolSetProvider(subs),
		SkillRegistry:                 skillRegistryFor(subs),
		ProviderManager:               providerManagerFor(subs),
		ModelValidator:                modelValidatorFor(subs),
		MemoryStore:                   memoryStoreFor(subs),
		SessionStore:                  sessionStoreAPIFor(subs),
		ConfigSaver:                   configSaverFor(subs),
		DocsProvider:                  &DocsProvider{},
		EventBus:                      subs.events,
		ResetSessionTodosFunc:         func() { resetSessionTodos(subs) },
		WorktreeManager:               subs.worktreeMgr,
		PipelineRunner:                subs.pipelineRunner,
		ModeRegistry:                  subs.modeRegistry,
		AssistantText:                 lastAssistantText(subs),
		ForegroundOrchestrator:        subs.foregroundOrch,
		AgentPool:                     subs.agentPool,
		ReconcileAgentDrivenToolsFunc: subs.applyAgentDrivenToolExplicitToggle,
		ReconfigurePoolRolesFunc:      subs.runReconfigurePoolRoles,
		TeamManager:                   teamManagerAny(subs),
		SkillSubAgentRunner:           &skillSubAgentRunner{pool: subs.agentPool},
		WorkflowRegistry:              subs.workflowReg,
		GoalManager:                   subs.goalManager,
		GoalDriver:                    subs.goalDriver,
		MCP:                           subs.mcpManager,
		ReloadHandler:                 &ReloadHandler{subs: subs},
		PTYManager:                    ptyManagerFor(subs),
		LoopDetector:                  loopDetectorFrom(subs),
		Steering:                      steeringQueueFrom(subs),
	}
	wireLiveConfigCallbacks(&ctx, subs)

	if app != nil {
		wireInteractiveCallbacks(&ctx, subs, app)
		if subs.tuiEngine != nil {
			ctx.ReplayTranscriptFunc = app.replaySessionTranscript
		}
	}
	return ctx
}

// goaToolCommandContext builds the per-Execute command context for the goa
// tool. NonInteractive is set BEFORE wireLiveConfigCallbacks so the closures
// capturing &ctx never emit duplicate Flash/WriteSystem messages to the chat
// for model-driven tool calls. app is passed through when available (real App
// post-App construction) and nil for pre-App assembly.
func goaToolCommandContext(subs *subsystems, app *App) core.Context {
	return coreContextForCommandWithMode(subs, app, true)
}

// wireGoaToolContext binds subs.goaTool's context provider. The closure is
// invoked fresh on every Execute (GoaCommandTool guarantees this), so config
// snapshots, engine availability, and command-loop callbacks are never cached.
func wireGoaToolContext(subs *subsystems, app *App) {
	if subs == nil || subs.goaTool == nil {
		return
	}
	subs.goaTool.SetContextFn(func() core.Context {
		return goaToolCommandContext(subs, app)
	})
}

// wireLiveConfigCallbacks wires strict config get/set/reload callbacks and the
// immutable live snapshot + command-loop barrier hooks onto ctx. Closures read
// subs.liveConfig() fresh at call time so stale command contexts never act on a
// boot-time struct. SetConfigKeyFunc/ApplyConfigSetFunc marshal onto the command
// loop and take s.configApplyMu INSIDE that closure (lock order stays
// s.configApplyMu -> strictConfigApplyMu, never inverted).
func wireLiveConfigCallbacks(ctx *core.Context, subs *subsystems) {
	setStrict := func(key, rawValue string) error {
		return subs.runOnCommandLoop(func() error {
			subs.configApplyMu.Lock()
			defer subs.configApplyMu.Unlock()
			runCtx := *ctx
			runCtx.Config = subs.liveConfig()
			return commands.ApplyConfigSetStrict(runCtx, key, rawValue)
		})
	}
	ctx.SetConfigKeyFunc = setStrict
	ctx.ApplyConfigSetFunc = setStrict
	ctx.GetConfigKeyFunc = func(key string) (string, error) {
		runCtx := *ctx
		runCtx.Config = subs.liveConfig()
		return commands.GetConfigValue(runCtx, key)
	}
	ctx.ListConfigKeysFunc = func() string {
		return commands.FormatConfigSchema(commands.ConfigSchemaList(), "")
	}
	ctx.ReloadConfigFunc = subs.reloadConfigFromDisk
	ctx.ApplyHostConfigFunc = subs.applyHostConfigOnly
	ctx.RunOnCommandLoopFunc = subs.runOnCommandLoop
	ctx.LiveConfigSnapshotFunc = subs.cfgStore.Load
	ctx.PublishLiveConfigFunc = func(c *config.Config) { subs.publishConfigSnapshot(c) }
}

func (a *App) prompterForOrigin(origin string) Prompter {
	if a.prompter == nil {
		return scopedPrompter{inner: newTUIPrompter(a)}
	}
	if cp, ok := a.prompter.(coordinatedPrompter); ok {
		return coordinatedPrompter{coord: cp.coord, originClientID: origin}
	}
	return scopedPrompter{inner: a.prompter, originClientID: origin}
}

func wireInteractiveCallbacks(ctx *core.Context, subs *subsystems, app *App) {
	// Capture origin by value into these closures so async command goroutines
	// inherit the originating chat client even after commandLoop moves on.
	p := app.prompterForOrigin(app.originClientID)
	wireSelectorCallbacks(ctx, subs, app, p)
	wirePromptCallbacks(ctx, p)
	ctx.ClarifyFunc = func(card *tui.ClarifyCard) (string, bool) {
		return app.clarify(card)
	}
	wireViewCallbacks(ctx, subs, app)
}

func wireSelectorCallbacks(ctx *core.Context, subs *subsystems, app *App, p Prompter) {
	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, onSelected func(string, bool)) {
		h := p.Select(SelectOptions{Title: title, Items: options, Current: current, AllowCancel: true}, onSelected)
		app.rememberSelectorHandle(h)
	}
	ctx.SelectOptionKeyedFunc = func(title string, options []tui.SelectorItem, current string, keys tui.SelectorKeymap, onSelected func(string, bool)) {
		h := p.Select(SelectOptions{Title: title, Items: options, Current: current, Keymap: keys, AllowCancel: true}, onSelected)
		app.rememberSelectorHandle(h)
	}
	// B56: sticky pickers for toggle menus — confirming a row keeps the
	// overlay open (unless the row opts out via CloseOnSelect) so the handler
	// can flip the value and UpdateItems in place.
	ctx.SelectOptionStickyFunc = func(title string, options []tui.SelectorItem, current string, onSelected func(string, bool)) {
		h := p.Select(SelectOptions{Title: title, Items: options, Current: current, Sticky: true, AllowCancel: true}, onSelected)
		app.rememberSelectorHandle(h)
	}
	ctx.UpdateSelectorItemsFunc = func(items []tui.SelectorItem) {
		app.apply(func() { app.updateSelectorItemsOnLoop(subs, items) })
	}
	ctx.SelectOptionAsyncFunc = func(title string, fetch func() []tui.SelectorItem, onSelected func(string, bool)) {
		placeholder := []tui.SelectorItem{{Value: "__loading__", Label: "Loading…", Description: "please wait", NonDeletable: true}}
		var answered atomic.Bool
		h := p.Select(SelectOptions{Title: title, Items: placeholder, Loading: true, AllowCancel: true}, func(val string, ok bool) {
			answered.Store(true)
			if onSelected != nil {
				onSelected(val, ok)
			}
		})
		app.rememberSelectorHandle(h)
		go func() {
			items := fetch()
			app.apply(func() { applyAsyncSelectItems(app, h, &answered, items) })
		}()
	}
}

func applyAsyncSelectItems(app *App, h SelectorHandle, answered *atomic.Bool, items []tui.SelectorItem) {
	if answered.Load() {
		return
	}
	if len(items) == 0 {
		items = []tui.SelectorItem{{Value: "", Label: "(no items)", Description: "fetch returned nothing", NonDeletable: true}}
	}
	h.UpdateItems(items, "set")
}

func wirePromptCallbacks(ctx *core.Context, p Prompter) {
	ctx.ConfirmMultiFunc = func(title, body string, options []tui.ConfirmOption, defaultID string, allowCancel bool, onDone func(tui.MultiConfirmResult)) {
		p.ConfirmMulti(ConfirmMultiOptions{
			Title: title, Body: body, Options: options, DefaultID: defaultID, AllowCancel: allowCancel,
		}, onDone)
	}
	ctx.ShowInputFunc = func(prompt, current string, onSubmit func(string, bool)) {
		p.Prompt(PromptOptions{Title: prompt, Prompt: prompt, Current: current, AllowCancel: true}, onSubmit)
	}
	ctx.RequestMainInput = func(prompt string, onSubmit func(string)) {
		p.MainInput(MainInputOptions{Prompt: prompt}, onSubmit, nil)
	}
	ctx.SetEditorTextFunc = func(text string) {
		p.SetEditorText(text)
	}
}

func wireViewCallbacks(ctx *core.Context, subs *subsystems, app *App) {
	ctx.SubmitToAgent = func(text string) {
		if subs.chat != nil {
			subs.chat.AddUserMessage(text)
		}
		if subs.tuiEngine != nil {
			subs.tuiEngine.RequestRender()
		}
		app.sendToAgent(text)
	}
	ctx.RenderChat = func(width int) string {
		if subs.opts.Server || app.prompter != nil || subs.tuiEngine == nil {
			if subs.chat == nil {
				return ""
			}
			return renderTranscriptMarkdown(subs.chat.EntriesSnapshot())
		}
		return dumpChat(subs, width)
	}
	ctx.ShowPTYOverlay = func(sessionID string) {
		showPTYOverlayForCommand(subs, sessionID)
	}
}

func showPTYOverlayForCommand(subs *subsystems, sessionID string) {
	if subs.chatRT != nil && subs.chatRT.showPTYOverlay(sessionID) {
		return
	}
	if subs.tuiEngine == nil || subs.ptyMgr == nil {
		return
	}
	pv := tui.NewPTYView(subs.ptyMgr, sessionID)
	pv.SetTUI(subs.tuiEngine)
	opts := tui.OverlayOptions{
		Width:        0,
		Height:       0,
		CaptureInput: true,
	}
	subs.tuiEngine.ShowOverlay(pv, opts)
}

func (a *App) rememberSelectorHandle(h SelectorHandle) {
	if h == nil {
		return
	}
	a.apply(func() { a.lastSelectorHandle = h })
}

func (a *App) updateSelectorItemsOnLoop(subs *subsystems, items []tui.SelectorItem) {
	if dh, ok := a.lastSelectorHandle.(*dualSelectorHandle); ok {
		dh.UpdateItems(items, "update")
		return
	}
	if subs != nil && subs.tuiEngine != nil {
		sel := a.selectorCallbackTarget
		if sel == nil || sel.IsClosed() {
			sel = subs.tuiEngine.ActiveSelector()
		}
		if sel != nil && !sel.IsClosed() {
			sel.UpdateItems(items)
		}
	}
	if a.lastSelectorHandle != nil {
		a.lastSelectorHandle.UpdateItems(items, "update")
	}
}

func runShowInputPrompt(subs *subsystems, app *App, prompt, current string, onSubmit func(string, bool)) {
	if subs.tuiEngine != nil {
		subs.tuiEngine.HideAllOverlaysSync()
	}
	// requestMainInputWithCancel saves the pre-prompt draft/title and cancels
	// any prior prompt; prefill `current` AFTER it so prefill is never
	// mistaken for the user's pre-prompt draft.
	app.requestMainInputWithCancel(prompt,
		func(text string) { emitShowInputResult(onSubmit, text, true) },
		func() { emitShowInputResult(onSubmit, "", false) })
	if subs.tuiEngine != nil {
		subs.tuiEngine.HideAllOverlaysSync()
	}
	if inp := subs.getInput(); inp != nil {
		inp.SetText(current)
		inp.SetPromptInputMode(true)
	}
	if subs.tuiEngine != nil {
		subs.tuiEngine.RequestRender()
	}
}

func emitShowInputResult(onSubmit func(string, bool), text string, ok bool) {
	if onSubmit != nil {
		onSubmit(text, ok)
	}
}

// deliverSelectorEmits delivers a selector's emits to onSelected on the
// commandLoop. For a live TUI selector it installs a synchronous commandLoop
// emit hook (no pump goroutine to leak, overlay already detached before the
// callback runs, no trailing ("", false) after a CloseOnSelect row and no
// spurious cancel callback on programmatic hide). For plain channels without
// a Selector instance it pumps ch on a goroutine until closed or a plain
// selector's single emit.
func deliverSelectorEmits(app *App, ch <-chan string, onSelected func(string, bool), sticky bool) {
	var sel *tui.Selector
	if app != nil && app.subs != nil && app.subs.tuiEngine != nil {
		sel = app.subs.tuiEngine.SelectorForChannel(ch)
	}
	deliver := makeSelectorDeliverer(app, sel, onSelected)
	if sel != nil {
		sel.SetEmitHook(func(value string, _ bool) { deliver(value) })
		return
	}
	go pumpSelectorChannel(ch, deliver, sticky)
}

func makeSelectorDeliverer(app *App, sel *tui.Selector, onSelected func(string, bool)) func(string) {
	return func(value string) {
		if onSelected == nil {
			return
		}
		if app == nil {
			invokeSelectorCallback(nil, nil, onSelected, value)
			return
		}
		app.apply(func() { invokeSelectorCallback(app, sel, onSelected, value) })
	}
}

func invokeSelectorCallback(app *App, sel *tui.Selector, onSelected func(string, bool), value string) {
	if app == nil {
		onSelected(value, value != "")
		return
	}
	prev := app.selectorCallbackTarget
	app.selectorCallbackTarget = sel
	defer func() { app.selectorCallbackTarget = prev }()
	onSelected(value, value != "")
}

func pumpSelectorChannel(ch <-chan string, deliver func(string), sticky bool) {
	for {
		selected, ok := <-ch
		if !ok {
			return
		}
		deliver(selected)
		if !sticky || selected == "" {
			return
		}
	}
}

// steeringQueueFrom returns the session steering queue from the agent manager.
func steeringQueueFrom(subs *subsystems) *core.SteeringQueue {
	if subs.agentMgr == nil {
		return nil
	}
	return subs.agentMgr.SteeringQueue()
}

// lastAssistantText returns the last assistant message text when the chat
// viewport is available, otherwise an empty string.
func lastAssistantText(subs *subsystems) string {
	if subs.chat == nil {
		return ""
	}
	return subs.chat.LastAssistantText()
}

// dumpChat renders the current chat viewport for the /dump command. When the
// TUI engine is not running (e.g. headless export), it returns an empty string.
func dumpChat(subs *subsystems, width int) string {
	if subs.tuiEngine == nil {
		return ""
	}
	if width <= 0 {
		width = 80
	}
	lines := subs.tuiEngine.RenderNow()
	var b strings.Builder
	for _, line := range lines {
		b.WriteString(ansi.Strip(line))
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

// loopDetectorFrom returns the session loop detector from the agent manager.
func loopDetectorFrom(subs *subsystems) *core.LoopDetector {
	if subs.agentMgr == nil {
		return nil
	}
	return subs.agentMgr.LoopDetector()
}

// makeToolFactory returns a factory that creates configurable tool instances
// on demand when the user enables them at runtime via /tools:name:on.
func makeToolFactory(subs *subsystems) func(name string) (agentic.Tool, bool) {
	builders := runtimeToolBuilders(subs)
	return func(name string) (agentic.Tool, bool) {
		build, ok := builders[name]
		if !ok {
			return nil, false
		}
		return build()
	}
}

// runtimeToolBuilders maps every runtime-constructible configurable tool to its
// constructor. A table (not a switch) keeps the factory open for extension: a
// new re-enablable tool is one entry plus its constructor, and the enable path
// (/config → Tools, /tools:<name>:on, /docs …:on) picks it up unchanged.
func runtimeToolBuilders(subs *subsystems) map[string]func() (agentic.Tool, bool) {
	always := func(build func() agentic.Tool) func() (agentic.Tool, bool) {
		return func() (agentic.Tool, bool) { return build(), true }
	}
	return map[string]func() (agentic.Tool, bool){
		"bg_exec":           always(func() agentic.Tool { return makeBGExecTool(subs) }),
		"memento":           always(func() agentic.Tool { return makeMementoTool(subs) }),
		"python":            always(func() agentic.Tool { return makePythonTool(subs) }),
		"ssh_bash":          always(func() agentic.Tool { return makeSSHBashTool(subs) }),
		"verify":            always(func() agentic.Tool { return makeVerifyTool(subs.projectDir) }),
		"ask_user_question": always(func() agentic.Tool { return newAskUserQuestionTool(subs) }),
		"run_code": always(func() agentic.Tool {
			return makeRunCodeTool(subs.toolRegistry, subs.projectDir, liveToolBuildConfig(subs))
		}),
		"agent": always(func() agentic.Tool {
			return newAgentTool(subs.agentPool, subs.modeRegistry, subs.taskBus, subs.agentMgr)
		}),
		"agent_swarm": always(func() agentic.Tool {
			return newAgentSwarmTool(subs.agentPool, subs.modeRegistry, subs.swarmState, subs.taskBus, subs.agentMgr, subs.events)
		}),
		"goa": func() (agentic.Tool, bool) {
			if subs.goaTool == nil {
				return nil, false
			}
			return subs.goaTool, true
		},
		"terminals": func() (agentic.Tool, bool) { return makeTerminalsTool(subs) },
		"webfetch":  func() (agentic.Tool, bool) { return makeWebFetchToolWithSummarizer(subs) },
		"goal":      func() (agentic.Tool, bool) { return makeGoalToolRuntime(subs) },
		"lsp":       func() (agentic.Tool, bool) { return makeLSPToolRuntime(subs) },
		"mcp":       always(func() agentic.Tool { return &tools.AgentMCPTool{} }),
		// schedule/session family members (B51): one flag gates them, the
		// family lifecycle builds/unregisters them member by member.
		"schedule_create": always(func() agentic.Tool {
			return &tools.ScheduleCreateTool{Store: subs.scheduleStore}
		}),
		"schedule_delete": always(func() agentic.Tool {
			return &tools.ScheduleDeleteTool{Store: subs.scheduleStore}
		}),
		"schedule_list": always(func() agentic.Tool {
			return &tools.ScheduleListTool{Store: subs.scheduleStore}
		}),
		"session_search": always(func() agentic.Tool {
			return &tools.SessionSearchTool{Store: subs.sessionStore}
		}),
		"session_event_read": always(func() agentic.Tool {
			return &tools.SessionEventReadTool{Store: subs.sessionStore}
		}),
		"request_review": func() (agentic.Tool, bool) { return makeAgentDrivenTool(subs, "request_review") },
		// generate_image is built through its gate (see makeImageGenTool): the
		// enable flag alone is not enough to offer it.
		imagegen.ToolImageGen: func() (agentic.Tool, bool) { return makeImageGenTool(subs) },
		"delegate_to":         func() (agentic.Tool, bool) { return makeAgentDrivenTool(subs, "delegate_to") },
		"todo_list": func() (agentic.Tool, bool) {
			if subs.goalManager == nil {
				return nil, false
			}
			return sessionTodoTool(subs), true
		},
	}
}

// makeWebFetchToolWithSummarizer builds webfetch for the runtime factory and
// wires the sub-agent summarizer pool the startup path attaches separately
// (the pool may not exist yet when the tool is first registered).
func liveToolBuildConfig(subs *subsystems) *config.Config {
	if c := subs.liveConfig(); c != nil {
		return c
	}
	return &config.Config{}
}

func makeWebFetchToolWithSummarizer(subs *subsystems) (agentic.Tool, bool) {
	tool, ok := makeWebFetchTool(subs.sessionStore, liveToolBuildConfig(subs), subs.projectDir)
	if !ok {
		return nil, false
	}
	if subs.agentPool != nil {
		attachWebFetchSummarizerTo(tool, &webFetchAgentPool{pool: subs.agentPool})
	}
	return tool, true
}

// newAskUserQuestionTool builds ask_user_question with the SAME interactive
// clarify hook the startup registration receives: without it a runtime-built
// instance could never reach the user.
func newAskUserQuestionTool(subs *subsystems) agentic.Tool {
	tool := &ask.AskUserQuestionTool{}
	if subs.clarifyFn != nil {
		tool.SetClarify(subs.clarifyFn)
	}
	return tool
}

// liveToolSetProvider returns the core.Context.LiveTools hook: the mode-
// filtered view of the live registry — literally the call startSession makes
// (filterToolsForCurrentMode, prompt.go is the single source of that filter).
// Runtime tool toggles push this set, so they can never advertise a tool the
// active mode disallows.
func liveToolSetProvider(subs *subsystems) func() []agentic.Tool {
	return func() []agentic.Tool {
		if subs.toolRegistry == nil {
			return nil
		}
		return filterToolsForCurrentMode(subs, subs.toolRegistry.All())
	}
}

// toolRegistryFor exposes the registry to commands without ever handing out a
// typed-nil pointer dressed as a live registry (a nil interface and a nil
// *tools.ToolRegistry must both read as "no registry").
func toolRegistryFor(subs *subsystems) core.ToolRegistry {
	if subs.toolRegistry == nil {
		return nil
	}
	return subs.toolRegistry
}

// skillRegistryFor is the same guard for the skill registry: commands (the
// /config root page reads the skills summary) nil-check the interface, which a
// typed-nil *skills.SkillRegistry would defeat and then panic on.
func skillRegistryFor(subs *subsystems) core.SkillRegistry {
	if subs.skillRegistry == nil {
		return nil
	}
	return subs.skillRegistry
}

// providerManagerFor / modelValidatorFor / memoryStoreFor / sessionStoreAPIFor /
// configSaverFor / teamManagerAny / ptyManagerFor apply the same typed-nil guard
// as toolRegistryFor: commands nil-check these interface fields, which a typed
// nil concrete pointer would defeat and then panic on method calls.
func providerManagerFor(subs *subsystems) core.ProviderManager {
	if subs == nil || subs.providerMgr == nil {
		return nil
	}
	return subs.providerMgr
}

func modelValidatorFor(subs *subsystems) core.ModelValidator {
	if subs == nil || subs.modelValidator == nil {
		return nil
	}
	return subs.modelValidator
}

func memoryStoreFor(subs *subsystems) core.MemoryStore {
	if subs == nil || subs.memStore == nil {
		return nil
	}
	return subs.memStore
}

func sessionStoreAPIFor(subs *subsystems) core.SessionStoreAPI {
	if subs == nil || subs.sessionStore == nil {
		return nil
	}
	return subs.sessionStore
}

func configSaverFor(subs *subsystems) config.ConfigSaver {
	if subs == nil || subs.loader == nil {
		return nil
	}
	return subs.loader
}

func teamManagerAny(subs *subsystems) any {
	if subs == nil || subs.teamManager == nil {
		return nil
	}
	return subs.teamManager
}

func ptyManagerFor(subs *subsystems) core.PTYManager {
	if subs == nil || subs.ptyMgr == nil {
		return nil
	}
	return subs.ptyMgr
}

// makeToolGateReason answers "why can this tool not be offered although its flag
// is on?" for the tools whose registration is decided by a live gate rather than
// by the config flag alone.
//
// generate_image is one: the switch says the user wants it, but the tool exists
// only when a configured provider can serve images and its credential resolves
// (§6.1 of specs/image-generation-plan.md). Without this answer the /config row
// and the /tools toggle would report a tool as available that the model cannot
// see, which is exactly the confusion this hook removes.
func makeToolGateReason(subs *subsystems) func(name string) string {
	return func(name string) string {
		if name != imagegen.ToolImageGen {
			return ""
		}
		return imagegen.ImageGenAvailability(subs.liveConfig(), subs.imageGenCredentials())
	}
}

// makeImageGenTool builds the image tool for the runtime factory. It asks the gate
// first, so "enable" can only report success for a tool that would actually be
// registered: a provider that cannot serve images has to surface as the gate's
// reason, never as a registered tool that fails on the first call.
func makeImageGenTool(subs *subsystems) (agentic.Tool, bool) {
	env := subs.imageGenEnvironment()
	if available, _ := imagegen.ImageGenAvailable(env.Config(), env.Credentials); !available {
		return nil, false
	}
	return imagegen.NewTool(env), true
}

// makeToolTeardown returns the /tools:name:off hook tearing integrations
// bound to a tool. For "lsp" it fully disables the integration: detaches the
// manager from read/edit/write and closes every running server
// Issue LSP — off must mean off, including background spawns).
func makeToolTeardown(subs *subsystems) func(name string) {
	return func(name string) {
		if name == "todo_list" {
			resetSessionTodos(subs)
			return
		}
		if name != "lsp" {
			return
		}
		unwireLSPFromFileTools(subs.toolRegistry)
		if subs.lspMgr != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = subs.lspMgr.Close(ctx)
			subs.lspMgr = nil
		}
	}
}

// makeLSPToolRuntime builds the lsp tool for the /tools:lsp:on runtime path.
// When LSP was fully off at bootstrap (tools.enabled.lsp: false → no manager,
// per Issue LSP), the manager is created now and wired into the
// already-registered read/edit/write tools so the whole integration comes up
// without a restart. Returns false only when the manager cannot exist (global
// lsp: false in config).
func makeLSPToolRuntime(subs *subsystems) (agentic.Tool, bool) {
	mgr := subs.lspMgr
	if mgr == nil {
		mgr = newLSPManager(subs.projectDir, liveToolBuildConfig(subs))
		if mgr == nil {
			return nil, false
		}
		subs.lspMgr = mgr
		wireLSPIntoFileTools(subs.toolRegistry, mgr)
	}
	if !mgr.Started() {
		return nil, false
	}
	return &tools.LSPTool{
		WorktreeMgr: subs.worktreeMgr,
		ProjectDir:  subs.projectDir,
		Manager:     mgr,
	}, true
}

// wireLSPIntoFileTools attaches the LSP manager to the registered
// read/edit/write tools (used when the manager is created after bootstrap via
// /tools:lsp:on). unwireLSPFromFileTools detaches it (/tools:lsp:off).
func wireLSPIntoFileTools(reg *tools.ToolRegistry, mgr *lsp.Manager) {
	setLSPOnFileTools(reg, mgr)
}

// unwireLSPFromFileTools detaches the LSP manager from read/edit/write tools.
func unwireLSPFromFileTools(reg *tools.ToolRegistry) {
	setLSPOnFileTools(reg, nil)
}

// setLSPOnFileTools assigns the LSP manager (or nil) on every registered file
// tool that supports LSP linking.
func setLSPOnFileTools(reg *tools.ToolRegistry, mgr tools.LSPDocumentManager) {
	if reg == nil {
		return
	}
	if t, ok := reg.Get("read"); ok {
		if rt, ok := t.(*tools.ReadFileTool); ok {
			rt.LSPManager = mgr
		}
	}
	if t, ok := reg.Get("write"); ok {
		if wt, ok := t.(*tools.WriteFileTool); ok {
			wt.LSPManager = mgr
		}
	}
	if t, ok := reg.Get("edit"); ok {
		if et, ok := t.(*tools.EditFileTool); ok {
			et.LSPManager = mgr
		}
	}
}

// makeGoalToolRuntime builds the goal tool for the /tools:goal:on runtime
// path. The create gate is the same LIVE closure used at startup
// (goalCreateGate: cfg.Tools.Enabled.Goal OR --goal), read at every call — so
// a tool built while the flag was off still allows `create` once the flag is
// flipped (/tools:goal:on, /config → Tools, /config:set) with no restart.
func makeGoalToolRuntime(subs *subsystems) (agentic.Tool, bool) {
	if subs.goalManager == nil {
		return nil, false
	}
	cfg := liveToolBuildConfig(subs)
	return newGoalTool(subs.goalManager, goalCreateGate(cfg, subs.opts), cfg.Goals.AutoUnblockEnabled, cfg.Goals.FreshContextEnabled,
		func() time.Duration { return liveToolBuildConfig(subs).Goals.VerifyTimeoutOr(defaultGoalVerifyTimeout) }, subs.goalConfirmFn), true
}

func makeBGExecTool(subs *subsystems) agentic.Tool {
	if subs.bgMgr != nil {
		return tools.NewBGExecToolWithManager(subs.bgMgr)
	}
	return tools.NewBGExecTool()
}

func makeMementoTool(subs *subsystems) agentic.Tool {
	return &tools.MementoTool{ProjectDir: subs.projectDir, GlobalDir: liveToolBuildConfig(subs).ConfigDir}
}

// makeSSHBashTool rebuilds the tool around the app's session manager, so a
// runtime toggle keeps the live SSH connections instead of dropping them.
func makeSSHBashTool(subs *subsystems) agentic.Tool {
	if subs.sshMgr != nil {
		subs.sshMgr.SetSpecs(sshHostSpecs(liveToolBuildConfig(subs)))
	}
	return &tools.SSHBashTool{Manager: subs.sshMgr}
}

func makePythonTool(subs *subsystems) agentic.Tool {
	cfg := liveToolBuildConfig(subs)
	return &tools.PythonTool{
		TimeoutSeconds: cfg.Tools.Python.TimeoutSeconds,
		ProjectDir:     subs.projectDir,
		Jail:           cfg.Tools.Python.Jail || cfg.DefaultModeState().Autonomy == internal.AutonomySolo,
	}
}

func makeTerminalsTool(subs *subsystems) (agentic.Tool, bool) {
	if subs.ptyMgr == nil {
		return nil, false
	}
	cfg := liveToolBuildConfig(subs)
	return &tools.TerminalsTool{
		Mgr:        subs.ptyMgr,
		Blocked:    cfg.Tools.Terminal.Sandbox.BlockedCommands,
		Allowed:    cfg.Tools.Terminal.Sandbox.AllowedCommands,
		Bypass:     !cfg.Tools.Terminal.Sandbox.Enabled,
		ProjectDir: subs.projectDir,
	}, true
}

func makeAgentDrivenTool(subs *subsystems, name string) (agentic.Tool, bool) {
	if subs == nil || subs.agentPool == nil {
		return nil, false
	}
	ensureAgentDrivenSingletons(subs)
	switch name {
	case "request_review":
		if subs.requestReviewTool != nil {
			return subs.requestReviewTool, true
		}
	case "delegate_to":
		if subs.delegateTool != nil {
			return subs.delegateTool, true
		}
	}
	return nil, false
}
