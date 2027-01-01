// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	commands "github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/core/sessiontree"
	"github.com/pijalu/goa/core/swarm"
	"github.com/pijalu/goa/core/tasks"
	"github.com/pijalu/goa/core/team"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/auth"
	"github.com/pijalu/goa/internal/background"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/internal/lsp"
	"github.com/pijalu/goa/internal/mcp"
	"github.com/pijalu/goa/internal/sshsession"
	"github.com/pijalu/goa/internal/tooltracker"
	"github.com/pijalu/goa/internal/trust"
	"github.com/pijalu/goa/memory"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/plugins"
	"github.com/pijalu/goa/prompts"
	"github.com/pijalu/goa/provider"
	"github.com/pijalu/goa/skills"
	"github.com/pijalu/goa/tools"
	"github.com/pijalu/goa/tools/ask"
	goaltools "github.com/pijalu/goa/tools/goal"
	"github.com/pijalu/goa/tools/imagegen"
	"github.com/pijalu/goa/tui"
	"github.com/pijalu/goa/tui/agentctx"
	bgpanel "github.com/pijalu/goa/tui/background"
	goaltui "github.com/pijalu/goa/tui/goal"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

// subsystems bundles all initialized subsystems for clean return from InitSubsystems.
type subsystems struct {
	cfg *config.Config
	// cfgStore holds the immutable published live config snapshot (never
	// mutated after Store). Readers load it via liveConfig.
	cfgStore atomic.Pointer[config.Config]
	// configApplyMu serializes live config apply/publish transactions; it is
	// acquired ONLY inside the command-loop (or inline) closure.
	configApplyMu     sync.Mutex
	loopRunnerMu      sync.RWMutex
	commandLoopRunner func(func() error) error
	loader            *config.CascadeLoader
	worktreeMgr       *internal.WorktreeManager
	memStore          *memory.MemoryStore
	sessionStore      *core.SessionStore
	skillRegistry     *skills.SkillRegistry
	promptReg         *prompts.Registry
	providerMgr       *provider.ProviderManager
	modelValidator    *provider.ModelValidator
	agentMgr          *core.AgentManager
	execCtrl          *core.ExecutionController
	cmdRouter         *core.CommandRouter
	docEngine         *core.DocEngine
	modeRegistry      *core.ModeRegistry
	toolRegistry      *tools.ToolRegistry
	// imageGenExhaustion is the lazy singleton of session quota-exhausted
	// provider marks shared by every generate_image Tool instance.
	imageGenExhaustionMu sync.Mutex
	imageGenExhaustion   *imagegen.ExhaustionTracker
	ptyMgr               *internal.PTYManager
	pipelineRunner       *multiagent.PipelineRunner
	foregroundOrch       *multiagent.ForegroundOrchestrator
	workflowReg          *multiagent.WorkflowRegistry
	agentPool            *multiagent.AgentPool
	// reconfigurePoolRoles re-applies live multi_agent and thinking_levels role
	// settings onto agentPool's managed roles. Rebuilt with the subsystems; nil-safe.
	reconfigurePoolRoles func(*config.Config)
	// agentDrivenEnsureMu guards lazy singleton/reconciler creation on subsystems.
	agentDrivenEnsureMu *sync.Mutex
	// agentDrivenRec reconciles request_review/delegate_to singletons and prompts.
	agentDrivenRec *agentDrivenToolReconciler
	teamManager    *team.Manager
	events         *event.Bus
	goaTool        *core.GoaCommandTool // retained so /tools:goa:on can re-register at runtime
	swarmState     *swarm.State         // retained so /tools:agent_swarm:on can rebuild the tool
	taskBus        *tasks.Bus           // retained so /tools:agent:on can rebuild the tool
	projectDir     string
	inputEditor    *tui.Editor // the input line, set after buildTUI
	// cmdCompleter backs the editor's /command completion. Retained so plugin
	// commands (e.g. /quota), registered by the async plugin load after the
	// TUI is built, can be pushed into the live completer.
	cmdCompleter      *tui.CommandCompleter
	commandStats      *CommandStats
	sessionTree       *sessiontree.Manager
	chatRT            *chatAppRuntime
	onRenderActive    func()
	stateStore        *core.StateStore
	goalManager       *core.GoalManager
	todoList          *tools.TodoListTool // app-owned standalone list; shared by startup/runtime lifecycle
	goalDriver        *core.GoalDriver
	orchAdapter       *OrchestratorAdapter
	orchActive        *orchestrator.ActiveRuntime
	orchCmd           *commands.OrchestrateCommand
	trustMgr          *trust.Manager
	authStore         *auth.Store
	lifecycleRegistry *plugins.LifecycleRegistry
	pluginMgr         *plugins.Manager
	// pluginRT holds loaded plugin bridges, set by loadEnabledPlugins. It is
	// written on the async plugin-load goroutine and read on the command loop,
	// so access is guarded by pluginRTMu.
	pluginRTMu sync.RWMutex
	pluginRT   *pluginRuntime
	// pluginHooks + pluginSched are created at boot (initAgentBundle) so the
	// hook sink handed to agents exists before the async plugin load; the
	// plugin runtime reuses them when it loads (M2 §3.5).
	pluginHooks *plugins.HookRegistry
	pluginSched *plugins.Scheduler
	noPlugins   bool // --no-plugins: skip plugin load entirely
	headless    bool // no TUI session: external plugin hooks fail closed (§7 step 5)
	// terminal is the injected tui.Terminal the TUI engine renders to. Nil in
	// every normal run, in which case createTerminal falls back to
	// tui.NewProcessTerminal (the TTY). `goa server` injects a
	// webui.VirtualTerminal here so the very same engine draws onto a virtual
	// cell grid instead of the process terminal — the web UI can therefore
	// never drift from the TUI.
	terminal tui.Terminal
	// opts is the startup RuntimeOptions, retained so runtime paths (e.g. the
	// /tools:goal:on factory) rebuild the same LIVE gates the startup
	// registration used — --goal must force-enable creation on both paths.
	opts RuntimeOptions
	// clarifyFn is the interactive clarify host callback attached to the
	// registered ask_user_question tool at startup. Retained so the runtime
	// tool factory can hand the SAME hook to a freshly built instance when the
	// user re-enables ask_user_question mid-session (/config → Tools,
	// /tools:ask_user_question:on) — a runtime instance without the hook could
	// never reach the user.
	clarifyFn ask.ClarifyFunc
	// goalConfirmFn is the user-authorization hook for dangerous goal mutations
	// (cancel, replace, verify disable/re-scope), retained so the runtime
	// /tools:goal:on factory hands the SAME hook to a freshly built goal tool.
	// Nil in headless runs: those mutations then fail closed.
	goalConfirmFn goaltools.MutationConfirmer
	// cfgReport carries the loader's self-healing report (heals, dropped
	// layers, defaults fallback) from startup LoadConfig into the TUI app,
	// which announces the issues and offers a confirmed repair
	// (bugs.md 2026-09-26: goa always aims to start, self-healing with user
	// guidance). Nil when nothing was reported.
	cfgReport *config.LoadReport
	// sessionUsageFn supplies cumulative token stats to plugins (goa.sessionUsage).
	// Wired in New() once the App (which owns the counters) exists.
	sessionUsageFn func() map[string]any
	runWizard      bool // set when /setup command requests wizard

	// TUI components (set after InitSubsystems)
	chat *tui.ChatViewport
	// agentRegistry owns the per-agent view contexts (AgentTranscript +
	// saved compositor state), keyed by agent id. In T1 it holds exactly the
	// main agent; chat above is agentRegistry's main view's ChatViewport, so
	// every existing chat.* call site is byte-for-byte unchanged. Multi-agent
	// switching (T2+) adds sub-agent views here.
	agentRegistry *agentctx.AgentViewRegistry
	// delegationStreams owns the per-delegation in-flight streaming buffers
	// (T4), keyed by delegation id. Lazily created on the command loop.
	delegationStreams *delegationStreamRegistry
	// delegationStatuses records each delegation's lifecycle status (T5:
	// "running" / "completed" / "failed"), keyed by delegation id. Command-
	// loop only (written by handleDelegationViewEvent); it drives active-tab
	// steering eligibility, the input prompt label, and the footer stats.
	delegationStatuses map[string]string
	goalBubble         *goaltui.Bubble
	steeringChrome     *tui.SteeringChrome
	footer             *tui.Footer
	orchQuota          orchQuotaStatusCache
	tuiEngine          *tui.TUI
	// replayRunner emits a switched-to agent's committed transcript rows into
	// the real terminal scrollback on a tab switch (plan T3). Nil unless the
	// features.multi_agent_scrollback_replay gate resolves ON; created against
	// the engine's compositor in buildTUI, drained in setupEventHandlers, and
	// closed on shutdown. When nil a switch keeps the T2 repaint-only behavior.
	replayRunner *agentctx.ReplayRunner
	bgPanel      *bgpanel.Panel

	// webReady is closed once the interactive session is fully wired, releasing
	// the web server's readiness gate so an early browser is served by a session
	// that can act on its input (bugs.md B7). Nil unless `goa server` is running;
	// webReadyOnce makes the close idempotent.
	webReady     chan struct{}
	webReadyOnce sync.Once

	// Logger for structured stats output
	logger    *agentic.Logger
	statusMsg *tui.StatusMsg
	flashLine *tui.FlashLine
	// summarizePanel pins the live summarize snapshot in bottom chrome directly
	// above the status line (or footer when spinnerLocation is "statusbar").
	// Renders zero rows while idle; never writes summary deltas into chat.
	summarizePanel *tui.SummarizeStreamPanel

	// Perf-load mode settings.
	perfLoad         bool
	perfLoadDuration time.Duration
	perfLoadGrow     bool

	// toolTracker owns the lifecycle of tool-call widgets for the foreground
	// conversation stream (the single source of truth — no per-call maps).
	toolTracker *tooltracker.Tracker

	// Context files (AGENTS.md) loaded at startup
	contextFiles []internal.ContextFile

	// MemoryEnabled controls whether long-term memory is injected into the
	// system prompt. It is set from runtime options and applies to both TUI
	// and headless modes.
	MemoryEnabled bool

	// MemoryBudget limits the tokens injected from memory summaries. 0 means
	// automatic (1024 tokens or 10% of context window, whichever is smaller).
	MemoryBudget int

	// ContextWindow overrides the active model's context window for budget
	// calculations. It is set from local provider detection when available.
	ContextWindow int

	// Agent-driven tool instances (kept so toggles can update Enabled)
	requestReviewTool *multiagent.RequestReviewTool
	delegateTool      *multiagent.DelegateTool

	// Persistent tabbed multi-agent run view (replaces the transient panel
	// overlay). agentView is the single state owner mutated only on the command
	// loop; agentContent and agentTabBar are render-only views over it. All
	// three are nil/unattached outside an active run.
	agentView    *orchpanel.MultiAgentView
	agentContent *orchpanel.AgentContent
	agentTabBar  *orchpanel.AgentTabBar

	// agentStreams tracks per-agent streaming state for orchestrator
	// conversation rendering in the main chat viewport.
	agentStreams *agentStreamRegistry

	// dreamScheduler triggers automatic memory consolidation after sessions.
	dreamScheduler *dreamScheduler

	// registry holds the explicitly-injected command registry used across the
	// app. Replaces the deprecated core.GlobalRegistry package variable.
	registry *core.CommandRegistry

	// Background task manager shared by the bg_exec tool and the status panel.
	bgMgr *background.Manager

	// sshMgr owns the live SSH sessions behind ssh_bash; closed on shutdown so no
	// session outlives the goa process.
	sshMgr *sshsession.Manager

	// scheduleStore persists schedule jobs; retained so /tools:schedule:on can
	// rebuild the schedule_create/delete/list family at runtime (B51) — the
	// store itself is always built at boot and schedules fire regardless of
	// the tool gate.
	scheduleStore tools.ScheduleStore

	// lspMgr runs gopls for Go diagnostics; closed on shutdown to avoid leaks.
	lspMgr *lsp.Manager
	// mcpManager owns MCP server connections and their registered tools;
	// closed on shutdown. Nil when no MCP servers are configured.
	mcpManager *mcp.Manager

	// configWatcher watches the writable config cascade layers and hot-applies
	// reloaded live config snapshots. Started for the interactive TUI session and
	// closed on shutdown (no goroutine leaks). configWatchWG tracks the change
	// consumer goroutine so stopConfigWatcher can wait for it to exit.
	configWatcher *config.ConfigWatcher
	configWatchWG sync.WaitGroup
}

func (s *subsystems) getInput() *tui.Editor { return s.inputEditor }

// liveConfig returns the authoritative published live config snapshot.
// Immutability rule: snapshots in cfgStore are NEVER mutated after Store; every
// modification creates a DeepCopy, mutates the clone privately, and Stores it.
// subs.cfg is the static boot pointer and is never swapped or written by config
// transactions. When cfgStore is uninitialized (bare test subsystems), a config
// published directly through providerMgr is read without caching so direct
// pm.SetConfig calls stay visible; with no providerMgr (or nil manager config)
// the boot pointer is returned directly without caching into cfgStore.
func (s *subsystems) liveConfig() *config.Config {
	if s == nil {
		return nil
	}
	if c := s.cfgStore.Load(); c != nil {
		return c
	}
	if s.providerMgr != nil {
		if c := s.providerMgr.Config(); c != nil {
			return c
		}
	}
	return s.cfg
}

// startConfigWatcher begins watching the writable config cascade layers and
// hot-applies reloaded provider profiles. It is enabled only for the
// interactive TUI session, where the acceptance path lives; one-shot modes
// (headless, ACP, dream, export) run a single request and close before a
// hot reload could matter. Idempotent.
func (s *subsystems) startConfigWatcher() {
	if s == nil || s.configWatcher != nil || s.loader == nil || s.providerMgr == nil {
		return
	}
	w, err := config.NewConfigWatcher(s.loader, log.Printf)
	if err != nil {
		log.Printf("config hot-reload disabled: %v", err)
		return
	}
	w.Start()
	s.configWatcher = w
	s.configWatchWG.Add(1)
	go func() {
		defer s.configWatchWG.Done()
		for range w.Changes() {
			s.applyReloadedConfigFromDisk()
		}
	}()
}

// stopConfigWatcher shuts the watcher down and waits for the consumer
// goroutine to exit, so no goroutine leaks across restarts. Idempotent.
func (s *subsystems) stopConfigWatcher() {
	if s == nil || s.configWatcher == nil {
		return
	}
	s.configWatcher.Close()
	s.configWatchWG.Wait()
	s.configWatcher = nil
}

// applyReloadedConfig applies a freshly loaded external config through the shared
// live snapshot pipeline on the command loop (pools, pool roles, tools.enabled,
// thinking levels, teams, orchestrator getters, provider manager, ansi/imagegen
// host gates). Session /model selection and session-only thinking survive. The
// static boot subs.cfg is never swapped or mutated in place. If startup left an
// interactive session without an agent (e.g. defaults had no providers) and the
// new config resolves a model, a session is started.
//
// Only for configs already loaded in memory (tests, in-process callers). The
// watcher hot-reload path must use applyReloadedConfigFromDisk: a cfg loaded
// off the command loop can be stale by the time its apply task runs (a
// concurrent on-loop reload published a newer snapshot in between), and
// publishing it regresses the live snapshot — split brain until the next event.
func (s *subsystems) applyReloadedConfig(cfg *config.Config) {
	if s == nil || cfg == nil {
		return
	}
	if err := s.applyLiveConfigSnapshot(cfg, keepSessionSelection()); err != nil {
		log.Printf("config hot-reload apply failed, keeping last-good config: %v", err)
		return
	}
	log.Printf("config hot-reloaded: live snapshot updated from disk")
}

// applyReloadedConfigFromDisk hot-applies the on-disk cascade through the shared
// live snapshot pipeline. The cascade is loaded ON the command loop so the load
// and the publish are one atomic loop task, the same as /config:reload
// (reloadConfigFromDisk) and strict config:set: every publish is therefore
// derived from a disk read at or after every previously published disk read, so
// the live snapshot can never regress to an older generation. Refuses
// fallback/dropped-layer loads and keeps the last-good snapshot on failure.
func (s *subsystems) applyReloadedConfigFromDisk() {
	if s == nil || s.loader == nil {
		return
	}
	if err := s.reloadConfigFromDisk(); err != nil {
		log.Printf("config hot-reload apply failed, keeping last-good config: %v", err)
		return
	}
	log.Printf("config hot-reloaded: live snapshot updated from disk")
}

// effectiveModeState returns the live session mode — the value restored from
// state.json on startup or changed at runtime via /mode — falling back to the
// configured default when no session is active. Every UI surface (footer,
// prompt, status) must read the live mode rather than the static config
// default, otherwise a mode change that was persisted to state.json is
// invisible after a restart (the footer would keep showing the config's
// mode.default.major instead of the restored runtime mode).
func (s *subsystems) effectiveModeState() internal.ModeState {
	if s != nil && s.agentMgr != nil {
		if m := s.agentMgr.CurrentMode(); !m.IsZero() {
			return m
		}
	}
	if s != nil && s.cfg != nil {
		return s.cfg.DefaultModeState()
	}
	return internal.ModeState{}
}

// InitSubsystems wires together all of Goa's subsystems from a loaded config
// and runtime options.
func InitSubsystems(cfg *config.Config, loader *config.CascadeLoader, projectDir string, opts RuntimeOptions) *subsystems {
	subs := initBaseSubsystems(cfg, projectDir, opts.Headless())
	agentBundle := initAgentBundle(cfg, projectDir)
	initHookEngine(cfg, projectDir, agentBundle.agentMgr)

	// Scheduler delivery (P18/TL2): due jobs become user messages at the
	// start of the next turn (user turns and goal continuation turns alike).
	wireScheduleDelivery(agentBundle.agentMgr, subs.scheduleStore)

	// Background-process completions the agent asked about (bg_exec notify)
	// reach it as host notices — mid-turn at the next round boundary, or as
	// a system-originated turn when idle — instead of status polling.
	wireBackgroundNotifications(agentBundle.agentMgr, subs.bgMgr)

	// Steering queue: shared between AgentManager (consumes at turn end) and
	// TUI submit handler (appends while a turn is running).
	steeringQueue := core.NewSteeringQueue()
	agentBundle.agentMgr.SetSteeringQueue(steeringQueue)

	if cfg.MultiAgent.MessageTimeout != "" {
		if d, err := time.ParseDuration(cfg.MultiAgent.MessageTimeout); err == nil {
			agentBundle.agentMgr.SetCompanionTimeout(d)
		}
	}

	agentBundle.agentMgr.SetLifecycleRegistry(subs.lifecycleRegistry)
	agentBundle.agentMgr.SetContextWindowRefresher(func() int {
		if subs.providerMgr == nil {
			return 0
		}
		return subs.providerMgr.RefreshLocalContextWindow()
	})
	// Shared swarm state + task bus: created once so the /swarm command, the
	// agent_swarm tool, the agent (sub-agent) tool, and the system-prompt
	// reminder injector all observe the same state. Previously each was nil
	// in production, leaving swarm mode and background task tracking no-ops.
	swarmState := swarm.NewState()
	taskBus := tasks.NewBus(tasks.NopStore{}, agentBundle.eventBus)
	goalManager, goalDriver := initGoalSystem(cfg, projectDir, agentBundle.eventBus, agentBundle.agentMgr, swarmState, subs.providerMgr, goalCreateGate(cfg, opts))
	// Goal tools are always registered (stable tool array, S2). The
	// tools.enabled.goal flag gates only AUTONOMOUS creation at execution time:
	// `create` is allowed when the flag is on OR a goal is already active. The
	// gate is a LIVE closure over cfg (goalCreateGate), so an in-session toggle
	// takes effect without re-registration.
	// The confirmation hook for dangerous mutations is NOT available yet (the
	// TUI does not exist during InitSubsystems): it is attached by App.Run via
	// attachGoalMutator, and the runtime factory reads subs.goalConfirmFn.
	registerGoalTools(subs.toolRegistry, goalManager, goalCreateGate(cfg, opts), cfg.Goals.AutoUnblockEnabled, cfg.Goals.FreshContextEnabled,
		func() time.Duration { return cfg.Goals.VerifyTimeoutOr(defaultGoalVerifyTimeout) }, nil)
	// The standalone todo_list tool (available outside of goal). It is
	// linked to the goal's own todo list while a goal is active and falls back
	// to its session list otherwise; tools.enabled.todo gates registration.
	todoList := newTodoListTool(goalManager, agentBundle.eventBus)
	if cfg.Tools.Enabled.Todo {
		subs.toolRegistry.Register(todoList)
	}
	registerWebFetchTool(subs.toolRegistry, agentBundle.sessionStore, cfg, projectDir)
	registerSessionQueryTools(subs.toolRegistry, agentBundle.sessionStore, cfg)
	registry := core.NewCommandRegistry()
	skillBundle := initSkillAndCommandLayer(cfg, projectDir, subs.providerMgr, subs.toolRegistry, goalManager, goalDriver, agentBundle.agentMgr, subs.trustMgr, opts.Telemetry, swarmState, registry, !opts.NoPlugins)
	promptReg, workflowReg := initPromptAndWorkflowLayer(cfg, projectDir)
	modeRegistry := core.NewModeRegistry(promptReg)
	loadUserModes(modeRegistry, cfg.ConfigDir, projectDir)
	skillBundle.modeRegistry = modeRegistry
	agentBundle.agentMgr.SetModeRegistry(modeRegistry)
	populateModeDefaults(cfg, modeRegistry)

	// The bash tool's Jail flag is initialised from the config default during
	// tool registration (which runs before state.json is loaded). Re-apply it
	// from the restored runtime autonomy so a persisted SOLO session keeps the
	// jail enabled after a restart.
	makeJailSetter(subs.toolRegistry)(agentBundle.agentMgr.CurrentMode().Autonomy == internal.AutonomySolo)

	var agentPool *multiagent.AgentPool
	var foregroundOrch *multiagent.ForegroundOrchestrator
	var requestReviewTool *multiagent.RequestReviewTool
	var delegateTool *multiagent.DelegateTool
	var agentDrivenRec *agentDrivenToolReconciler
	if subs.providerMgr != nil {
		if mdl, err := subs.providerMgr.ResolveActiveModel(); err == nil {
			agentDrivenTools := multiagent.AgentDrivenTools(nil, nil)
			// Companion intent (restored companion minor mode / agent-driven flag)
			// must win over a persisted tools.enabled false: existing configs
			// serialized the old default as an explicit false, which otherwise
			// keeps request_review/delegate_to unregistered even when the user
			// explicitly enabled companion mode (e2e T2 bug).
			companionActive := agentBundle.stateSnapshot.AgentDrivenEnabled ||
				agentBundle.stateSnapshot.MinorMode == "companion"
			requestReviewTool, delegateTool = registerAgentDrivenTools(subs.toolRegistry, agentDrivenTools, cfg, companionActive)
			agentPool = createAgentPool(mdl, subs.providerMgr, subs.toolRegistry, promptReg, cfg, modeRegistry, swarmState, taskBus, agentBundle.agentMgr, agentBundle.eventBus)
			if agentBundle.pluginSink != nil {
				// Sub-agents inherit the same plugin hook sink as the main
				// agent (M2 §3.5): one adapter, one live registry.
				agentPool.SetPluginHookSink(agentBundle.pluginSink)
			}
			foregroundOrch = wireForegroundOrchestrator(agentPool, promptReg, agentBundle.agentMgr, cfg, workflowReg, agentBundle.sessionStore)
			agentPool.SetOrchestrator(foregroundOrch)
			wireCacheStatsIdentity(foregroundOrch, agentBundle.agentMgr, goalManager)
			wireCompanionCreation(agentPool, agentBundle.agentMgr, agentBundle.stateSnapshot)
			registerSkillRunner(subs.toolRegistry, skillBundle.skillRegistry, agentPool, promptReg, cfg)
			registerBuiltinWorkflows(workflowReg)
			attachAgentDrivenToolPools(agentDrivenTools, agentPool)
			wireAgentBus(agentBundle.agentMgr, agentPool, foregroundOrch, cfg.MultiAgent.MaxCompanionCycles)
			agentDrivenRec = restoreAgentDrivenSessionState(subs.toolRegistry, agentBundle.agentMgr, agentBundle.stateSnapshot, requestReviewTool, delegateTool, cfg)
			// Sticky knowledge skills (sticky: true frontmatter): always-on
			// instruction blocks persisted into every agent's history — main
			// agent and all pool-created sub-agents ("new context" agents).
			// They survive /new (fresh persist), session restore (history-scan
			// dedup), and context compression (re-persist via emitCompaction).
			sticky := &stickySkillProvider{}
			agentBundle.stickyProvider = sticky
			agentBundle.agentMgr.SetStickyProvider(sticky)
			agentPool.SetStickyProvider(sticky)
		}
	}

	pipelineRunner := multiagent.NewPipelineRunner()
	if agentPool != nil {
		pipelineRunner.SetAgentPool(agentPool)
		attachWebFetchSummarizer(subs.toolRegistry, &webFetchAgentPool{pool: agentPool})
	}

	assembled := assembleSubsystems(cfg, loader, projectDir, subs, agentBundle, skillBundle, promptReg, workflowReg, agentPool, foregroundOrch, requestReviewTool, delegateTool, pipelineRunner, goalManager, goalDriver, opts, registry, swarmState, taskBus)
	assembled.todoList = todoList
	assembled.reconfigurePoolRoles = newPoolRolesReconciler(assembled)
	finishAgentDrivenToolWiring(assembled, agentDrivenRec)
	// generate_image (specs/image-generation-plan.md §6.3): registered only when a
	// configured provider can serve images. The gate is a provider capability — not a
	// model list, and not the active chat model — so it is decided once here and
	// re-decided on config reload and at session start, never on a model switch.
	//
	// It runs at the end of assembly because the gate resolves credentials through the
	// provider manager: an OAuth-only provider (Codex) is invisible until
	// initSkillAndCommandLayer has attached the encrypted auth store, and a gate
	// evaluated before that would silently disable the tool for the one account that
	// can serve it for free.
	assembled.refreshImageGenTool()
	return assembled
}

// wireCacheStatsIdentity connects cache-stats identity: sub-agent turns flow
// into the session turn recorder (per-agent /stats:cache sections), and the
// main agent's turns are tagged with the active goal. The goal ID is
// resolved at emit/finalize time from the live goal mode.
func wireCacheStatsIdentity(orch *multiagent.ForegroundOrchestrator, agentMgr *core.AgentManager, goalManager *core.GoalManager) {
	activeGoalID := func() string {
		if g := goalManager.Mode.GetActiveGoal(); g != nil {
			return g.GoalID
		}
		return ""
	}
	orch.SetCacheStatsCallback(func(role, goalID string, u multiagent.SubAgentCacheUsage) {
		agentMgr.TurnRecorder().RecordSubAgentTurn(role, goalID, core.TurnTokenUsage{
			PromptN:    u.PromptN,
			PredictedN: u.PredictedN,
			CacheRead:  u.CacheRead,
			CacheWrite: u.CacheWrite,
		})
	}, activeGoalID)
	agentMgr.SetActiveGoalIDProvider(activeGoalID)
}
