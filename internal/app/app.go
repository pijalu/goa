// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/acp"
	"github.com/pijalu/goa/internal/agentic/provider/models"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/internal/usage"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/plugins"
	"github.com/pijalu/goa/skills"
	"github.com/pijalu/goa/tui"
)

// App owns the application's runtime state and event routing.
// It wraps the initialized subsystems and holds the mutable session state
// (streaming context, token counters, etc.) that was previously stored in
// package-level variables in main.go.
type App struct {
	subs *subsystems

	// selectorCallbackTarget is the originating selector whose emit callback
	// is currently executing on commandLoop (set/restored around the call).
	// UpdateSelectorItems targets it instead of whatever picker is on top.
	selectorCallbackTarget *tui.Selector

	// streamCapture, when enabled via --capture-stream, records the exact
	// agent stream flow as JSONL (nil when disabled or open failed).
	streamCapture *streamCapture

	// streamCtx tracks the currently active streaming block (thinking or
	// assistant content). It is owned by the event-forwarder goroutine.
	stream streamState

	// statsMu protects the mutable session statistics below.
	statsMu sync.Mutex

	// sessionActive tracks whether the agent is currently processing a turn.
	sessionActive bool

	// summarizeStatusActive marks ownership of the global status spinner by a
	// local summarize pass, so compaction end clears only its own activity.
	summarizeStatusActive bool
	// summarizeStatusLabel remembers the exact status text the summarize
	// progress last claimed, so compaction end can tell its own label apart
	// from newer activity when handing the spinner back to the live turn.
	summarizeStatusLabel string

	// orchStopping tracks whether an orchestration stop episode is in progress
	// so repeated Esc presses flash the stop notice once per stop episode.
	// Set on Esc only when a run is live; cleared on run finish/cancel.
	orchStopping atomic.Bool

	// Orchestrator view chrome throttling (commandLoop-owned) + session persister.
	orchChromeNow       func() time.Time
	orchLastChromeBuild time.Time
	orchPersistMu       sync.Mutex
	orchPersister       *orchSessionPersister
	orchSessionWriter   orchSessionEventWriter // optional test override

	// Token tracking for conversation statistics in footer.
	tokenPromptTotal     int
	tokenPredictedTotal  int
	tokenCacheReadTotal  int
	tokenCacheWriteTotal int
	// Cache-miss tracking (CM footer part), split by failure mode:
	// unexpected misses are zero cache-reads while the prefix was still
	// valid (the entire prefix was recomputed — TTL expiry, provider
	// eviction; micro-compaction busts count here too), partial misses are
	// cache-read drops beyond the tolerance (a suffix of the prefix was
	// recomputed). Intentional context resets (fresh-context goal begin,
	// summarize/compaction) re-arm the detector instead — bugs.md
	// 2026-08-30 reclassified the old "full" category as "unexpected".
	// tokenCacheMissedTokens sums the exact token damage of every counted
	// miss: prevCacheRead for unexpected misses, prevCacheRead-cacheRead
	// for partial ones.
	tokenCacheUnexpectedMisses int
	tokenCachePartialMisses    int
	tokenCacheMissedTokens     int64
	// cacheReadEstablished tracks whether the CURRENT conversation has proven
	// a warm provider cache (any positive cache read). Unlike
	// tokenCacheReadTotal — a session total feeding the CH display that must
	// survive mid-session context resets — this flag re-arms on
	// EventContextReset (fresh-context goal begin) and on EventCompact with
	// the summarize strategy (a deliberate context gain) so an intentional
	// reset's cold start is not counted as a cache bust. All other
	// compaction strategies are costs and leave the detector armed.
	cacheReadEstablished  bool
	tokenSessionMax       int
	tokenSessionEstimate  int
	tokenSessionProjected int

	// Last-turn tracking.
	lastTurnPromptN    int
	lastTurnPredictedN int
	lastTurnCacheRead  int
	lastTurnCacheWrite int
	lastTurnSpeed      float64
	turnCount          int
	// lastStatsDedup fingerprints the most recently APPLIED TokenTimings
	// (prompt/predicted/cacheRead/cacheWrite + the turn it landed in).
	// emitTurnStats re-emits the unchanged providerUsage on consecutive round
	// ends without setting turnStatsEmitted, so the App receives identical
	// TokenTimings twice per turn; without this guard the session totals, the
	// cache-bust counter and the usage.db record were all double-counted
	// (2026-08-04 export: usage.db held 716 rows for 379 real calls).
	// A genuine new round reports different values; identical values in a NEW
	// turn (turnCount advanced) must count again.
	lastStatsDedup     turnStatsFingerprint
	lastStatsDedupSet  bool
	lastStatsDedupTurn int
	// turnStatsSeen records whether any EventTokenStats arrived since the
	// last turn end. Turns that never reached the LLM (latch errors,
	// connection failures) log a distinct "no LLM call" line instead of
	// re-logging the previous turn's byte-identical stale numbers
	// (runaway-loop identical-stats anomaly).
	turnStatsSeen bool

	// usageStore records per-turn token usage to the global SQLite DB for
	// /usage. Lazily opened on first recorded turn; nil until then.
	usageStore      *usage.Store
	usageStoreTried bool

	// pluginsLoaded signals completion of the async plugin load (nil when the
	// sync load path was used). Tests wait on it for deterministic assertions.
	pluginsLoaded chan struct{}
	// pluginLoadOnce guards the async load so it runs at most once.
	pluginLoadOnce sync.Once

	// historyLoadDone signals completion of the background input-history scan
	// (nil when history loading is disabled). Used by the title controller's
	// startup-done hook.
	historyLoadDone chan struct{}
	// titleCtl is the single writer for the terminal window title (boot brand,
	// startup transition, working animation). Nil outside the interactive TUI.
	titleCtl *titleController

	// Compression counters for the footer.
	microCompacts int
	compacts      int
	// compactions documents each completed compression round (per-round
	// session-stats record). Guarded by statsMu like the counters above.
	compactions []CompactionRound

	// Cache hit trend for the footer CH segment: the last completion's rate
	// (CH's 2nd value) plus the token-weighted session-wide level (CH's 1st
	// value). Each element is colored independently by its own evolution.
	lastCacheHit CacheHitTrend
	// Running accumulators for the token-weighted session level:
	// cacheHitGlobalWeight is the summed per-round cached-token weight W and
	// cacheHitGlobalLevel the current weighted level. Guarded by statsMu.
	cacheHitGlobalLevel  float64
	cacheHitGlobalWeight int64

	// Status tracking for granular footer/status messages.
	toolResultsSeen      int
	toolCallsTotal       int
	toolCallWarningLevel ToolCallLevel

	// pendingInput holds an active main-input request (a command or review
	// prompt reusing the main editor). It carries onSubmit AND onCancel so the
	// caller owns its own cancel/restore behavior — no separate
	// reviewOverlayRestore field is needed.
	pendingInput *inputRequest

	// commandBusy is true while an async (long-running) slash command is
	// executing in a background goroutine. It gates steering routing so that
	// free-text submitted during the command is enqueued and delivered as a
	// follow-up agent message when the command completes. All access is on the
	// TUI commandLoop: set true before launching the goroutine, set false
	// inside app.apply (which runs on the loop), and read from routeSteering
	// (also on the loop) — so no mutex is required.
	commandBusy bool

	// replayBatch is true while commandLoop applies a batch transcript restore. Command-loop only.
	replayBatch bool

	// commandCancel cancels the active async command's invocation context.
	// Like commandBusy, it is accessed only on the TUI commandLoop.
	commandCancel context.CancelFunc

	// goalCompletionHandoff stashes the terminal reason (completion evidence)
	// of the goal that just completed so the next auto-promoted queued goal
	// inherits it as its handover note (a queued goal's own stored handover
	// wins over this stash — explicit caller handover takes precedence).
	// Written by handleGoalUpdate on a completion change, consumed (and
	// cleared) by promoteNextQueuedGoal. Both run on the single
	// event-forwarder goroutine.
	goalCompletionHandoff *string

	// goalPauseOnComplete stashes the completed goal's PauseAfterComplete
	// one-shot (/goal:pause:next): the completion clear then promotes the
	// queued successor PAUSED instead of auto-starting it, so the user can
	// review the completion evidence before the queue drains on. Written by
	// handleGoalUpdate on a completion change, consumed (and cleared) when
	// the matching clear event arrives. Both run on the single
	// event-forwarder goroutine.
	goalPauseOnComplete bool

	approvalStateFields

	// prompter, when non-nil, routes host prompts (select/confirm/input/clarify)
	// through the interactive Prompter seam (chat broker + optional TUI twin).
	prompter           Prompter
	chatTap            *chatTap
	chatActions        *chatActions
	originClientID     string // commandLoop-only origin of the running command
	renderActiveFlag   atomic.Bool
	lastSelectorHandle SelectorHandle
}

// inputRequest tracks a command-requested value from the main input line.
// onCancel (optional) runs when the request is cancelled (Ctrl+C), letting the
// caller restore prior state (e.g. re-show the review overlay).
type inputRequest struct {
	prompt    string
	onSubmit  func(string)
	onCancel  func()
	prevDraft string
	prevTitle string
}

// New creates an App from initialized subsystems.
func New(subs *subsystems) *App {
	a := &App{subs: subs}
	wireGoaToolContext(subs, a)
	subs.sessionUsageFn = a.sessionUsageSnapshot
	wireSwarmTool(a)
	if path := subs.cfg.Logging.CaptureStream; path != "" {
		capture, err := newStreamCapture(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "goa: --capture-stream disabled: %v\n", err)
		} else {
			a.streamCapture = capture
			fmt.Fprintf(os.Stderr, "goa: capturing agent stream flow to %s\n", path)
		}
	}
	return a
}

// sessionUsageSnapshot returns cumulative session token stats for the plugin
// goa.sessionUsage bridge. Values are read under statsMu.
func (a *App) sessionUsageSnapshot() map[string]any {
	providerID, modelID := sessionModelSelection(a.subs)
	display := activeModelDisplay(a.subs)
	a.statsMu.Lock()
	defer a.statsMu.Unlock()
	return map[string]any{
		"input":        a.tokenPromptTotal,
		"output":       a.tokenPredictedTotal,
		"cacheRead":    a.tokenCacheReadTotal,
		"cacheWrite":   a.tokenCacheWriteTotal,
		"turns":        a.turnCount,
		"toolCalls":    a.toolCallsTotal,
		"provider":     providerID,
		"model":        modelID,
		"modelDisplay": display,
	}
}

// Run starts the TUI, agent session, and event loop. It returns true if the
// application should relaunch (e.g., after the setup wizard writes config).
func (a *App) Run() bool {
	return a.RunContext(context.Background())
}

// RunContext runs the interactive session and ends it when ctx is cancelled,
// performing the same shutdown `/quit` performs. `goa server` passes a context
// cancelled by the console's SIGINT/SIGTERM: the web UI session has no TTY to
// read Ctrl+C from (the process terminal is replaced by a VirtualTerminal), so
// without this the signal was consumed by the handler and the process could not
// be stopped from its own console at all.
//
// Returns true if the application should relaunch (e.g., after the setup wizard
// writes config).
func (a *App) RunContext(ctx context.Context) bool {
	subs := a.subs
	cfg := subs.cfg
	projectDir := subs.projectDir

	initTheme(cfg)
	initSpinner(cfg)

	// Reap expired pasted/uploaded images in the background. The store is a
	// cache of attachments referenced by path from conversation history, so
	// pruning must never block startup or fail the run.
	go internal.PruneImages()

	// Before building the TUI (terminal is in normal mode), prompt the user
	// about project-level skills if this is the first run. `goa server` never
	// reads stdin: trust is prompted through the broker after markWebReady.
	if !subs.opts.Server {
		a.promptProjectTrustIfNeeded(projectDir)
	}

	engine, chat, inp := a.buildTUI()
	// Start the command loop before startup session work and before
	// setupEventHandlers spawns bus-reader goroutines. Until loopsRunning is true,
	// engine.Apply runs callbacks inline on caller goroutines; draining startup
	// bus events then would run state mutations concurrently off commandLoop
	// (Footer.SetData races between agent/footer readers). RunLoops below is
	// idempotent and adds only the render loop + resize listener.
	engine.RunCommandLoop()
	if subs.opts.Server {
		a.attachChatRuntimeToApp(true)
	}
	a.initSessionCommon(engine, chat)
	engine.RenderNow()

	// Plugins (goja VM + fetcher requires + quota prime) are the startup
	// bottleneck (~0.5s). Load them in the background AFTER the first frame so
	// the app feels immediate; the UI activates via the command loop when the
	// load lands. Tests can wait on a.pluginsLoaded.
	a.startAsyncPluginLoad(engine)

	done := a.setupEventHandlers(engine, chat, inp)
	// The session is wired now — the engine is started, the input editor is
	// focused and its submit path is installed. Release the web server's readiness
	// gate so held browser requests are answered by a session that can act on
	// their input (bugs.md B7). No-op unless `goa server` is running.
	a.markWebReady()
	// External stop: `goa server` has no TTY for Ctrl+C, so the shutdown signal
	// arrives as a cancelled context. Installed AFTER setupEventHandlers (the
	// stop rides the control-event path, whose reader must exist) and before the
	// blocking wait on done below.
	a.watchStopContext(ctx, engine)
	// P22/DS6: hot-reload config edits from disk for the interactive session.
	// Started before the event loops so an edit made while the app runs
	// applies on the next request; stopped on shutdown (no goroutine leaks).
	a.subs.startConfigWatcher()
	engine.RunLoops() // launch the commandLoop (sole state owner) + renderLoop
	a.renderActiveFlag.Store(true)
	// Self-healing disclosure (bugs.md 2026-09-26): announce what the loader
	// healed/dropped and, when a layer could not be used, offer the confirmed
	// repair now — after the loops are live (the clarify card needs the
	// commandLoop) and before the title hook. Blocks until the user answers;
	// the session keeps running on the default/healed configuration either way.
	if subs.opts.Server && a.prompter != nil {
		go a.postStartPrompts(ctx, engine)
	} else {
		a.announceConfigIssues()
		a.offerConfigRepair()
	}
	// Startup-done hook: fires the title transition when the async loads
	// (plugins + history) complete, or at the 5s fallback — whichever first.
	a.startTitleStartupHook()
	<-done
	a.teardownSessionLoops()
	a.shutdownChatRuntime("session ended")
	engine.Stop()
	a.subs.stopConfigWatcher()

	if subs.runWizard {
		if subs.opts.Server {
			return false
		}
		fmt.Println("\n⟡  Launching setup wizard...")
		result, err := config.RunSetupWizard(projectDir, subs.loader)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Wizard error: %v\n", err)
			return false
		}
		if result.Cancelled {
			fmt.Println("Setup cancelled.")
			return false
		}
		if result.ConfigWritten {
			fmt.Println("Configuration saved. Restarting goa...")
		} else {
			fmt.Println("Setup complete. Restarting goa...")
		}
		return true
	}
	return false
}

// watchStopContext ties an external context to the session's own shutdown: when
// ctx is cancelled the session ends exactly as `/quit` ends it. Used by
// `goa server`, whose session has no TTY to read Ctrl+C from.
//
// The watcher exits with the session (engine.Stopped) so a normally-ended
// session leaves no goroutine behind; App.RunContext's blocking wait on `done`
// is what the stop must reach.
func (a *App) watchStopContext(ctx context.Context, engine *tui.TUI) {
	if ctx == nil || ctx.Done() == nil || engine == nil {
		return
	}
	go func() {
		select {
		case <-ctx.Done():
			a.requestStop()
		case <-engine.Stopped():
		}
	}()
}

// stopRequestBudget bounds how long requestStop waits for the control-event
// reader to accept the stop before falling back to stopping the engine
// directly. The bus is drained continuously, so the send succeeds on the first
// attempt in practice; the budget only covers a full buffer.
const (
	stopRequestBudget = 2 * time.Second
	stopRequestRetry  = 5 * time.Millisecond
)

// requestStop ends the running session through the same path `/quit` uses: a
// StopRequest control event, handled on the commandLoop, which calls TUI.Stop.
// That keeps TUI.Stop's documented restore ordering (compositor reset →
// Terminal.Stop → close(done)) on the single owning goroutine, so the process
// cannot exit mid-restore.
//
// Stop is stopOnce-guarded and documented as safe from any goroutine, which is
// what makes the direct fallback below safe: it can never double-restore.
func (a *App) requestStop() {
	bus := a.subs.events
	if bus != nil && bus.Control != nil {
		deadline := time.Now().Add(stopRequestBudget)
		for {
			select {
			case bus.Control <- event.ControlEvent{StopRequest: true}:
				return
			default:
			}
			if time.Now().After(deadline) {
				break
			}
			time.Sleep(stopRequestRetry)
		}
	}
	if engine := a.subs.tuiEngine; engine != nil {
		engine.Stop()
	}
}

// activatePluginUI connects loaded plugin UI contributions (status-bar
// segments, hotkeys) to the now-built TUI, and starts draining segment
// refresh requests. Called from Run() (sync no-op before the async load) and
// again on the command loop once the async plugin load completes.
func (a *App) activatePluginUI(engine *tui.TUI) {
	rt := a.subs.getPluginRT()
	if rt == nil || engine == nil {
		return
	}
	// Hotkeys: register each plugin hotkey on the TUI by canonical key name.
	for _, hk := range rt.hotkeys.Registered() {
		engine.RegisterPluginHotkey(hk.KeyName(), hk.Handler)
	}
	// Completion: plugin commands (e.g. /quota) registered after the TUI was
	// built must be pushed into the completer's snapshot, or they resolve but
	// are never proposed. Runs on the command loop, same as Complete().
	a.refreshCommandCompletion()
	// Segments: push the initial render, then re-render on refresh requests.
	a.pushPluginSegments(engine)
	go a.drainSegmentRefreshes(engine, rt)
	// Confirms (plan §4): attach the bridge consumer to the FIFO presenter
	// loop. Idempotent-safe: activatePluginUI may run twice (sync + async
	// load), and a second drain would double-present — guard by only
	// starting when no drain is attached yet.
	if rt.confirmDrainActive.CompareAndSwap(false, true) {
		a.startConfirmDrain(engine, rt)
	}
}

// pushPluginSegments evaluates every registered plugin segment on the plugin
// VM and pushes the rendered, priority-ordered strings into the footer.
// Rendering happens here (app layer) so the footer never calls into JS.
//
// A render can be SKIPPED (ok=false) when the plugin VM is busy with another
// logical frame (parked command, timer callback). A skip carries no verdict
// about the segment, so the previously rendered text is kept for that segment
// ID — blanking here would race the real empty renders (a plugin hiding its
// segment) with transient VM busy-ness, dropping the quota status until the
// next refresh tick (the CI flake in TestQuotaPlugin_SegmentShowsCompactWhileExtendedAvailable).
func (a *App) pushPluginSegments(engine *tui.TUI) {
	rt := a.subs.getPluginRT()
	if rt == nil || a.subs.footer == nil {
		return
	}
	segs := renderPluginSegments(rt.ui.Segments(), a.subs.footer.Data().PluginSegments)
	// Preserve all other footer fields; only swap the segment slice.
	data := a.subs.footer.Data()
	data.PluginSegments = segs
	a.subs.footer.SetData(data)
	a.emitPluginSegmentsChanged(segs)
	// Plugin refresh ticks also refresh orchestration row quota segments so
	// quota changes appear even when no orchestration model event arrives.
	if a.shouldRefreshOrchQuotaAfterSegments() {
		a.updateOrchFooterStatsWithQuota(true)
	}
	engine.RequestRender()
}

// renderPluginSegments evaluates each registered segment definition and builds
// the footer segment list, keyed in definition order.
func renderPluginSegments(defs []plugins.UISegmentDef, prev []tui.PluginSegment) []tui.PluginSegment {
	// Previous texts, keyed by segment ID, for skipped renders.
	prevText := pluginSegmentTextByID(prev)
	segs := make([]tui.PluginSegment, 0, len(defs))
	for _, d := range defs {
		segs = append(segs, renderPluginSegment(d, prevText[d.ID]))
	}
	return segs
}

// pluginSegmentTextByID indexes previously rendered footer texts by segment ID.
func pluginSegmentTextByID(prev []tui.PluginSegment) map[string]string {
	texts := make(map[string]string, len(prev))
	for _, p := range prev {
		texts[p.ID] = p.Text
	}
	return texts
}

// renderPluginSegment renders one segment definition, falling back to
// fallbackText when the render is skipped (nil Render or ok == false) so a
// transient VM-busy skip keeps the last good render.
func renderPluginSegment(d plugins.UISegmentDef, fallbackText string) tui.PluginSegment {
	text := fallbackText
	if d.Render != nil {
		if rendered, ok := d.Render(); ok { // acquires the VM lock inside the bridge
			text = rendered
		}
	}
	return tui.PluginSegment{ID: d.ID, Priority: d.Priority, Text: text}
}

// emitPluginSegmentsChanged mirrors the pushed segments into the WebUI chat
// projector when a chat runtime with a projector is active.
func (a *App) emitPluginSegmentsChanged(segs []tui.PluginSegment) {
	if rtChat := a.subs.chatRT; rtChat != nil && rtChat.proj != nil {
		views := pluginSegmentViews(segs)
		rtChat.proj.Emit([]chat.Op{{Op: chat.OpPluginSegmentsChanged, Data: mustRawJSON(map[string]any{"segments": views})}})
	}
}

// pluginSegmentViews maps footer segments to their chat projector views.
func pluginSegmentViews(segs []tui.PluginSegment) []chat.PluginSegmentView {
	views := make([]chat.PluginSegmentView, 0, len(segs))
	for _, segment := range segs {
		views = append(views, chat.PluginSegmentView{ID: segment.ID, Text: segment.Text, Priority: segment.Priority})
	}
	return views
}

// shouldRefreshOrchQuotaAfterSegments reports whether an orchestration footer
// or active agent view wants quota stats refreshed with segment ticks.
func (a *App) shouldRefreshOrchQuotaAfterSegments() bool {
	return a.subs.footer.OrchestrationActive() || (a.subs.agentView != nil && a.subs.agentView.Active())
}

// drainSegmentRefreshes re-renders segments whenever a plugin signals a
// content change (carousel tick, quota refresh). Exits when the engine stops.
// Mutations are applied on the command loop (like every other footer writer:
// runFooterEventReader, agent/chat event readers) — a drain goroutine must
// never mutate component state off-loop. Routing through apply fixes the
// data race the quota plugin's setTimeout(0) refreshSegment exposed under
// -race; plugins_quota_filmstrip_test.go runs the real Actor loops so the
// regression stays covered under production serialization.
func (a *App) drainSegmentRefreshes(engine *tui.TUI, rt *pluginRuntime) {
	ch := rt.ui.RefreshRequests()
	for range ch {
		a.apply(func() { a.pushPluginSegments(engine) })
	}
}

// startAsyncPluginLoad kicks off the plugin load in the background so startup
// is not blocked by the goja VM spin-up, fetcher requires, and quota prime.
// The UI is activated on the command loop (via ApplySync) once the load
// completes, keeping TUI state single-owner. No-op when plugins are disabled
// or already loaded.
func (a *App) startAsyncPluginLoad(engine *tui.TUI) {
	subs := a.subs
	if subs.noPlugins || subs.pluginMgr == nil {
		return
	}
	a.pluginsLoaded = make(chan struct{})
	a.pluginLoadOnce.Do(func() {
		go func() {
			defer close(a.pluginsLoaded)
			// Load plugins (heavy: goja VM + requires + quota prime) off the
			// critical path. This sets subs.pluginRT when done.
			loadEnabledPlugins(subs)
			// Activate the freshly loaded plugin UI on the command loop so all
			// TUI mutations stay serialized with input/render handling.
			if subs.getPluginRT() != nil {
				engine.ApplySync(func() { a.activatePluginUI(engine) })
				// M6 §7 step 2: re-prompt for stale/missing hook grants
				// (version bump or changed fingerprint). Runs on its own
				// goroutine so the pluginsLoaded gate never waits on UI.
				go a.promptPendingHookApprovals(engine)
			}
		}()
	})
}

func runApp(serverMode bool) bool {
	projectDir := MustGetwd()
	cliFlags, runtimeOpts := ParseCLIFlags()
	runtimeOpts.Server = serverMode
	runtimeOpts.ResumeKeepModel = resumeKeepModel(cliFlags)
	// --home (or GOA_HOME) relocates every ~/.goa path (config, cache, logs,
	// usage, first-run detection). It must be applied before the cascade
	// loader and any subsystem resolves the home directory.
	if home := cliFlags["home"]; home != "" {
		internal.SetGoaHome(home)
	}
	if err := runtimeOpts.Validate(); err != nil {
		fatalExitf("Error: %v\n", err)
	}
	runtimeOpts = applyProfilingDefaults(runtimeOpts)
	prof, err := startProfiling(runtimeOpts)
	if err != nil {
		fatalExitf("Error: %v\n", err)
	}
	defer prof.stopProfiling()

	if maybeRunSupervisor(runtimeOpts) {
		return false
	}

	loader := config.NewCascadeLoader(projectDir, cliFlags["config"], cliFlags)
	cfg, cfgReport := LoadConfig(loader, projectDir)
	// Bug6: when no config layer provides an active model, fall back to the
	// most-used model from the persistent usage stats (project scope first).
	applyUsageBasedDefaultModel(cfg, projectDir)
	enableModelsDevCatalog()
	subs := InitSubsystems(cfg, loader, projectDir, runtimeOpts)
	loader.SetDiagnosticSink(func(diagnostic config.Diagnostic) {
		select {
		case subs.events.Chat <- event.ChatEvent{Diagnostic: &diagnostic}:
		default:
			log.Printf("Warning: dropping runtime diagnostic: %s", diagnostic.String())
		}
	})
	subs.cfgReport = cfgReport
	return runBuiltSession(subs, runtimeOpts)
}

// runBuiltSession dispatches the modes that need a full subsystem set. The
// web UI is the interactive session, not a headless one: it wins over
// --prompt-shaped flags so `goa server --prompt` still serves a
// browser-driven session.
func runBuiltSession(subs *subsystems, opts RuntimeOptions) bool {
	switch {
	case opts.DreamMode():
		runDream(subs, opts)
		return false
	case opts.ACP:
		runACP(subs)
		return false
	case opts.CheckUpdate:
		runUpdateCheck(subs, opts)
		return false
	case opts.ExportOutput != "" || opts.ExportSession != "" || opts.IncludeGlobalLog:
		runExport(subs, exportOptionsFromRuntime(opts))
		return false
	case opts.Server:
		runWebServer(subs, opts)
		return false
	case opts.Headless():
		runHeadless(subs, opts)
		return false
	default:
		return New(subs).Run()
	}
}

// enableModelsDevCatalog loads the cached models.dev catalog (~/.goa/cache/
// models.dev.json) and kicks off a background refresh when the cache is
// stale. Model pickers then prefer the fresh catalog, falling back to the
// embedded registry when models.dev is unreachable. Never blocks startup.
func enableModelsDevCatalog() {
	home, ok := internal.GoaHome()
	if !ok {
		return
	}
	models.EnableModelsDevCatalog(filepath.Join(home, ".goa", "cache"))
}

// applyProfilingDefaults fills in default profile file names when the user
// passes --with-profiling without explicit --cpuprofile / --memprofile / --trace.
func applyProfilingDefaults(opts RuntimeOptions) RuntimeOptions {
	if !opts.WithProfiling {
		return opts
	}
	if opts.CPUProfile == "" {
		opts.CPUProfile = "cpu.prof"
	}
	if opts.MemProfile == "" {
		opts.MemProfile = "mem.prof"
	}
	if opts.TraceFile == "" {
		opts.TraceFile = "trace.out"
	}
	return opts
}

func runACP(subs *subsystems) {
	factory := func(sessionID string) acp.AgentDriver {
		return newACPAgentDriver(subs, sessionID)
	}
	server := acp.NewACPServerWithDriver(os.Stdin, os.Stdout, factory)
	server.Start()
}

func runUpdateCheck(subs *subsystems, opts RuntimeOptions) {
	checkForUpdates(subs, opts.Telemetry)
}

const defaultMainPanicRestoreTimeout = 500 * time.Millisecond

var (
	emergencyRestoreMu sync.Mutex
	emergencyRestoreFn func()
	mainPanicExit      = os.Exit
)

// registerEmergencyTerminalRestore registers the callback used to restore the
// terminal if a main-goroutine panic reaches handleShutdown. App registers
// engine.Stop when it creates its TUI engine.
func registerEmergencyTerminalRestore(fn func()) {
	emergencyRestoreMu.Lock()
	emergencyRestoreFn = fn
	emergencyRestoreMu.Unlock()
}

func currentEmergencyRestore() func() {
	emergencyRestoreMu.Lock()
	defer emergencyRestoreMu.Unlock()
	return emergencyRestoreFn
}

// handleShutdown must be deferred DIRECTLY so recover() runs on the panicking
// (main) goroutine's deferred frame. Background-goroutine panics are contained
// by their own workers (orchestrator TurnPanicError / worker recovers); Go
// runtime fatal errors bypass recover entirely.
func handleShutdown() {
	if r := recover(); r != nil {
		handleMainPanic(r, currentEmergencyRestore(), mainPanicExit, defaultMainPanicRestoreTimeout)
	}
}

// handleMainPanic persists the panic and stack, restores the terminal via the
// emergency restore callback bounded by timeout (so a wedged TUI loop or
// panicking restore cannot hang crash exit), emits a last-resort cursor/mode
// reset if the screen is still owned, flushes the stderr tee, and exits.
func handleMainPanic(rec any, restore func(), exit func(int), timeout time.Duration) {
	if timeout <= 0 {
		timeout = defaultMainPanicRestoreTimeout
	}
	stack := debug.Stack()
	// Persist directly to the crash log file: writeCrashLog bypasses the tee's
	// asynchronous pipe drain, which os.Exit would cut short.
	writeCrashLog(rec, stack)
	fmt.Fprintf(os.Stderr, "Panic: %v\n\n%s\n", rec, stack)

	runBoundedPanicRestore(restore, timeout)
	writeEmergencyScreenFallback()

	// The terminal echo rides the stderr tee pipe drain — flush synchronously
	// after terminal restore so the panic message reaches both disk and shell.
	flushStderrTee()
	exit(1)
}

func runBoundedPanicRestore(restore func(), timeout time.Duration) {
	if restore == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = recover() }()
		restore()
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

// writeEmergencyScreenFallback is a defense-in-depth net for the case where
// TUI.Stop wedged before ProcessTerminal.Stop released the screen: Kitty pop,
// modifyOtherKeys/bracketed-paste disable, SGR reset and cursor show go straight
// to /dev/tty. When ProcessTerminal.Stop completed normally, OwnsScreen() is
// already false and nothing is written twice.
func writeEmergencyScreenFallback() {
	if !tui.OwnsScreen() {
		return
	}
	const seq = "\x1b[<u\x1b[>4;0m\x1b[?2004l\x1b[0m\x1b[?25h"
	if f, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0); err == nil {
		_, _ = f.WriteString(seq)
		_ = f.Sync()
		_ = f.Close()
		return
	}
	_, _ = os.Stdout.WriteString(seq)
}

// requestMainInput asks the user to type a value on the main input line.
// The next non-empty submit will invoke onSubmit with the typed text.
// The prompt is shown as the input editor's bordered title (the single cue).
func (a *App) requestMainInput(prompt string, onSubmit func(string)) {
	a.requestMainInputWithCancel(prompt, onSubmit, nil)
}

// requestMainInputWithCancel registers a main-input request with a cancel
// handler. onCancel runs if the user cancels (Ctrl+C), letting the caller
// restore prior UI state. This is the single mechanism — review overlay
// restore is expressed as an onCancel, not a separate field.
//
// The prompt is shown in exactly ONE place: the input editor's bordered title
// (┨ <prompt> ┠), right where the user types. It is NOT also emitted as a
// chat system message or a separate pending-input line — those duplicated the
// instruction up to three times (a boxed note, a plain line, and the title).
// The editor is always rendered (even on orchestrator tabs), so the title
// alone is a sufficient, persistent cue. `silent` is retained for callers but
// no longer adds a chat message.
func (a *App) requestMainInputWithCancel(prompt string, onSubmit func(string), onCancel func()) {
	a.runOnLoopSync(func() {
		a.requestMainInputOnLoop(prompt, onSubmit, onCancel)
	})
}

// runOnLoopSync runs fn synchronously on the TUI commandLoop (inline when loops
// are not running, already on the loop, or no engine is attached).
func (a *App) runOnLoopSync(fn func()) {
	if a.subs == nil || a.subs.tuiEngine == nil {
		fn()
		return
	}
	a.subs.tuiEngine.ApplySync(fn)
}

// requestMainInputOnLoop opens a main-input prompt exclusively on the editor:
// cancels any prior prompt once, hides capturing overlays (preserving a
// released non-capturing review pager), saves the pre-prompt draft and title
// for restoration, and focuses the editor. Must run on commandLoop.
func (a *App) requestMainInputOnLoop(prompt string, onSubmit func(string), onCancel func()) {
	if a.pendingInput != nil {
		a.cancelPendingMainInputOnLoop()
	}
	var inp *tui.Editor
	if a.subs != nil {
		inp = a.subs.getInput()
		if a.subs.tuiEngine != nil {
			a.subs.tuiEngine.HideCapturingOverlaysSync()
		}
	}
	req := &inputRequest{prompt: prompt, onSubmit: onSubmit, onCancel: onCancel}
	if inp != nil {
		req.prevDraft = inp.Text()
		req.prevTitle = inp.Title()
	}
	a.pendingInput = req
	// Single source of truth for the prompt: the input editor's bordered title.
	if inp != nil {
		inp.SetTitle(prompt)
		inp.SetPromptInputMode(true)
	}
	if a.subs != nil && a.subs.tuiEngine != nil {
		if inp != nil {
			a.subs.tuiEngine.SetFocus(inp)
		}
		a.subs.tuiEngine.RequestRender()
	}
}

// clarifyResult is the outcome of a clarify round: the user's answer text and
// whether they confirmed (false = cancelled).
type clarifyResult struct {
	text string
	ok   bool
}

// clarify renders a ClarifyCard in the conversation and blocks until the user
// answers. It is the host backend for the ask_user_question tool
// (core.Context.ClarifyFunc). Because tool execution happens off the
// commandLoop, ALL state mutations (card append, pendingInput registration,
// title set) are routed through app.apply so the commandLoop remains the sole
// mutator. The blocking happens here on the tool goroutine.
//
// Answer discipline mirrors Pi's login dialog: a card WITH options is answered
// by picking from a navigable option list (selector overlay — arrow keys +
// enter, esc cancels); a card without options keeps the free-text main input
// line. Every option list also carries an explicit "type your own answer"
// entry that opens the free-text input — a clarification must always leave
// room for an answer the option list did not offer (bugs.md BUG-6). The card
// bubble stays in the conversation as context either way.
func (a *App) clarify(card *tui.ClarifyCard) (string, bool) {
	if a.prompter != nil {
		return a.prompter.Clarify(context.Background(), card)
	}
	return a.clarifyTUI(card)
}

func (a *App) clarifyTUI(card *tui.ClarifyCard) (string, bool) {
	if a.subs == nil || a.subs.tuiEngine == nil || card == nil {
		return "", false
	}
	resCh := make(chan clarifyResult, 1)

	a.apply(func() {
		if a.subs.chat != nil {
			a.subs.chat.AddClarifyCard(card)
		}
		if len(card.Options()) > 0 {
			a.clarifyWithOptionList(card, resCh)
			return
		}
		// The question and options live in the card bubble; the input-line title
		// is only a compact cue. For a multi-question batch, show progress
		// ("Clarification 2 of 5"); otherwise fall back to the card title.
		// Stuffing the full question text here ballooned the editor title for a
		// long series of questions and gave no sense of progress.
		if inp := a.subs.getInput(); inp != nil {
			inp.SetText("")
		}
		a.requestMainInputWithCancel(clarifyInputPrompt(card), func(text string) {
			resCh <- clarifyResult{text, true}
		}, func() {
			resCh <- clarifyResult{"", false}
		})
		if a.subs.tuiEngine != nil {
			a.subs.tuiEngine.RequestRender()
		}
	})

	r := <-resCh
	return r.text, r.ok
}

// clarifyInputPrompt builds the main-input prompt for a free-text clarify
// answer: the card title plus the compact batch-progress cue ("Clarification
// 2 of 5"), falling back to the question text. The full question stays in
// the card bubble — a long question in the editor title gave no sense of
// progress and crowded the input line.
func clarifyInputPrompt(card *tui.ClarifyCard) string {
	prompt := card.Title()
	if label := card.ProgressLabel(); label != "" {
		prompt = strings.TrimSpace(prompt + " — " + label)
	}
	if prompt == "" {
		prompt = card.Question()
	}
	return prompt
}

// clarifyWithOptionList answers an option-carrying ClarifyCard through a
// navigable selector overlay (Pi showAuthSelect style) instead of the
// free-text main input. The selector header carries the card title, compact
// batch-progress cue, and question; including the question is essential because
// the overlay covers the transcript card's body. The highlighted row is the one
// whose label or number the user confirms with Enter; Esc/Ctrl+C cancels
// (ok==false).
// An OPEN card also carries a trailing "type your own answer" entry that
// routes to the free-text main input, so an option list never boxes the user in
// (bugs.md BUG-6); Esc there still cancels the whole clarification. A CLOSED
// card (host-owned question with a known answer set, e.g. the config repair
// offer) has no such entry: its options are exhaustive, so the free-text
// escape hatch is removed.
// Runs on the commandLoop (via clarify's apply). Falls back to cancellation when
// no engine is wired.
func (a *App) clarifyWithOptionList(card *tui.ClarifyCard, resCh chan<- clarifyResult) {
	engine := a.subs.tuiEngine
	if engine == nil {
		resCh <- clarifyResult{"", false}
		return
	}
	title := card.Title()
	if label := card.ProgressLabel(); label != "" {
		title = strings.TrimSpace(title + " — " + label)
	}
	question := card.Question()
	if title == "" {
		title = question
	} else if question != "" && question != title {
		// The overlay covers the transcript card's body. Repeat the question in
		// the selector header so it remains visible while the options are active.
		title += "\n" + question
	}
	options := card.Options()
	items := make([]tui.SelectorItem, 0, len(options)+1)
	for _, opt := range options {
		items = append(items, tui.SelectorItem{
			Value:         opt,
			Label:         opt,
			PreserveOrder: true,
		})
	}
	if card.Closed() {
		// Closed question: the options are the whole answer set — no free-text row.
		selCh := engine.ShowSelector(title, items, "")
		go func() {
			sel := <-selCh
			a.apply(func() { resCh <- clarifyResult{sel, sel != ""} })
		}()
		return
	}
	// The custom-answer affix: always the last row, always available.
	items = append(items, tui.SelectorItem{
		Value:         clarifyCustomAnswer,
		Label:         clarifyCustomLabel,
		PreserveOrder: true,
	})
	selCh := engine.ShowSelector(title, items, "")
	go func() {
		sel := <-selCh
		if sel != clarifyCustomAnswer {
			// Deliver on the commandLoop so the wake-up is serialized with the
			// rest of the UI state, mirroring how SelectOptionFunc callbacks are
			// marshalled in commandcontext.go.
			a.apply(func() { resCh <- clarifyResult{sel, sel != ""} })
			return
		}
		// The user rejected every listed option: open the free-text main
		// input line. Esc (or Ctrl+C) cancels the clarification entirely.
		a.apply(func() {
			if inp := a.subs.getInput(); inp != nil {
				inp.SetText("")
			}
			a.requestMainInputWithCancel(clarifyInputPrompt(card), func(text string) {
				resCh <- clarifyResult{text, true}
			}, func() {
				resCh <- clarifyResult{"", false}
			})
			if a.subs.tuiEngine != nil {
				a.subs.tuiEngine.RequestRender()
			}
		})
	}()
}

// The "type your own answer" sentinel appended to every clarify selector.
// The __-prefix follows the selector sentinel convention ("__add__",
// "__delete__X") so it can never collide with a real option.
const (
	clarifyCustomAnswer = "__clarify_custom__"
	clarifyCustomLabel  = "✎ Type your own answer"
)

// clearMainInputRequestOnLoop consumes the pending main-input request (if any),
// restoring prompt flag, pre-prompt draft, title and editor focus BEFORE the
// caller invokes the request's callback. Returns the consumed request (nil
// when none was pending). Callers run it inside runOnLoopSync.
func (a *App) clearMainInputRequestOnLoop() *inputRequest {
	req := a.pendingInput
	a.pendingInput = nil
	if req == nil {
		return nil
	}
	if a.subs != nil {
		inp := a.subs.getInput()
		if inp != nil {
			inp.SetPromptInputMode(false)
			// Clear() before SetText: SetText deliberately keeps the editor's
			// reserved height, so restoring the draft over a multiline prompt
			// (a long review comment) left the box at the grown height — the
			// stale chrome band kept the review overlay clamped above rows the
			// multiline input no longer occupied. Clear resets the reserved
			// height; SetText then re-grows it if the draft itself is multiline.
			inp.Clear()
			inp.SetText(req.prevDraft)
			inp.SetTitle(req.prevTitle)
		}
		if a.subs.tuiEngine != nil {
			if inp != nil {
				a.subs.tuiEngine.SetFocus(inp)
			}
			a.subs.tuiEngine.RequestRender()
		}
	}
	return req
}

// cancelPendingMainInput cancels an active main-input request (e.g. a /goal
// objective prompt or /config field prompt). Returns true when a request was
// cancelled so the caller (Esc/Ctrl+C handler) suppresses hard-stop/quit.
// All prompt/editor state is restored BEFORE onCancel runs; nothing is mutated
// afterwards so a re-entrant callback (m.back(), new prompt, selector) wins.
func (a *App) cancelPendingMainInput() bool {
	cancelled := false
	a.runOnLoopSync(func() {
		cancelled = a.cancelPendingMainInputOnLoop()
	})
	return cancelled
}

func (a *App) cancelPendingMainInputOnLoop() bool {
	if a.pendingInput == nil {
		return false
	}
	req := a.clearMainInputRequestOnLoop()
	if req.onCancel != nil {
		req.onCancel()
		return true
	}
	if a.subs != nil && a.subs.chat != nil {
		a.subs.chat.AddFlashMessage("⚡ Input cancelled.")
	}
	return true
}

// promptProjectTrustIfNeeded checks whether the user should be asked about
// trusting this project's skills. It scans .agents/skills/ for skill
// directories and, if any exist and the trust manager has never prompted,
// asks the user whether to trust all project skills. The result is persisted
// so the prompt is shown at most once.
//
// This is called before the TUI starts, while the terminal is still in
// normal (cooked) mode, so fmt.Print / bufio.Scanner work directly.
func (a *App) promptProjectTrustIfNeeded(projectDir string) {
	skillCount, _, ok := a.needsProjectTrustPrompt(projectDir)
	if !ok {
		return
	}
	mgr := a.subs.trustMgr

	fmt.Printf("\n⟡  This project has %d skill(s) in .agents/skills/.\n", skillCount)
	fmt.Print("   Trust them? [y/N] ")

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Scan()
	answer := strings.TrimSpace(strings.ToLower(scanner.Text()))
	trusted := answer == "y" || answer == "yes"

	if err := mgr.SetProjectTrustPrompted(trusted); err != nil {
		log.Printf("Warning: failed to persist trust decision: %v\n", err)
	}

	if trusted {
		fmt.Println("   ✓ Project skills trusted. Loading...")
		// Reload the skill registry so project skills are picked up now that
		// the default trust decision is set to trusted.
		a.reloadSkills()
	} else {
		fmt.Println("   Skills not trusted. Use /trust allow <name> to trust individual skills.")
	}
	fmt.Println()
}

// reloadSkills rebuilds the skill registry so that newly trusted project
// skills are discovered. This is called after the user grants trust.
func (a *App) reloadSkills() {
	projectDir := a.subs.projectDir
	cfg := a.subs.cfg
	trustMgr := a.subs.trustMgr

	skillDirs := append(config.DefaultSkillDirs(projectDir), cfg.Skills.Dirs...)
	reg := skills.NewSkillRegistry(skillDirs)
	reg.SetEmbeddedFS(skills.EmbeddedSkillsFS)
	reg.SetTrustChecker(newSkillTrustChecker(trustMgr))
	reg.SetDisabled(cfg.Skills.Disabled)
	reg.SetEmbeddedDefaultDisabled(skills.DefaultEmbeddedOffNames(skills.EmbeddedSkillsFS))
	allow, embeddedScoped := cfg.Skills.SkillGateLists()
	reg.SetEnabled(allow)
	reg.SetEmbeddedEnabled(embeddedScoped)
	if err := reg.LoadAll(); err != nil {
		log.Printf("Warning: failed to reload skills after trust: %v\n", err)
		return
	}
	a.subs.skillRegistry = reg

	// Register /<skillname> shortcuts for the newly loaded project skills.
	if warnings := commands.RegisterSkillShortcuts(a.subs.registry, reg); len(warnings) > 0 {
		for _, w := range warnings {
			log.Printf("Warning: %s\n", w)
		}
	}
	log.Printf("Reloaded %d skills after project trust decision\n", len(reg.List()))
}
