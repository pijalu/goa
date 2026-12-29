// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/tui"
)

// live_config.go implements the unified live config snapshot store and the
// shared host reload pipeline (MG6 Step 5).
//
// Invariants:
//  1. Snapshots in cfgStore are immutable after Store — never write fields on a
//     pointer returned by liveConfig()/cfgStore.Load(). Every modification
//     DeepCopies, mutates a private clone, and Stores the published pointer.
//  2. s.configApplyMu is acquired ONLY inside the command-loop (or inline)
//     closure — never by an off-loop goroutine before ApplySync — so the command
//     loop never waits on a mutex held by a goroutine blocked on the loop.
//  3. Lock order: s.configApplyMu (on loop) -> commands.strictConfigApplyMu ->
//     subsystem leaf locks. ReloadConfigFunc never takes strictConfigApplyMu
//     around s.reloadConfigFromDisk, so the order never inverts.

type liveConfigApplyOptions struct {
	keepSessionSelection bool
}

type liveConfigOption func(*liveConfigApplyOptions)

// keepSessionSelection preserves the user's session /model (and active team
// switch session pick) across an external disk reload: provider.Manager.SetConfig
// re-applies sessionSel, and the published live snapshot's ActiveProvider /
// ActiveModel pair is aligned with that effective session pair so diff sync does
// not switch the model back to the file's startup default.
func keepSessionSelection() liveConfigOption {
	return func(o *liveConfigApplyOptions) { o.keepSessionSelection = true }
}

func resolveLiveConfigOptions(opts []liveConfigOption) liveConfigApplyOptions {
	var o liveConfigApplyOptions
	for _, fn := range opts {
		if fn != nil {
			fn(&o)
		}
	}
	return o
}

// setCommandLoopRunner installs the command-loop barrier used by all live config
// mutations. Wired to engine.ApplySync during TUI construction (tui.go) and
// overridable in tests. Nil-safe setter.
func (s *subsystems) setCommandLoopRunner(fn func(func() error) error) {
	if s == nil {
		return
	}
	s.loopRunnerMu.Lock()
	defer s.loopRunnerMu.Unlock()
	s.commandLoopRunner = fn
}

func (s *subsystems) commandLoopRunnerFn() func(func() error) error {
	if s == nil {
		return nil
	}
	s.loopRunnerMu.RLock()
	defer s.loopRunnerMu.RUnlock()
	return s.commandLoopRunner
}

// runOnCommandLoop runs fn on the command loop (inline when already on loop or
// when no loop runner/engine exists). Errors and panics from fn are returned as
// errors to the caller — a panic inside ApplySync is recovered on the loop
// goroutine so ApplySync's completion signal is never skipped.
func (s *subsystems) runOnCommandLoop(fn func() error) error {
	if fn == nil {
		return nil
	}
	if s == nil {
		return callLiveConfigProtected(fn)
	}
	if runner := s.commandLoopRunnerFn(); runner != nil {
		return callLiveConfigProtected(func() error {
			return runner(func() error { return callLiveConfigProtected(fn) })
		})
	}
	if s.tuiEngine != nil {
		return applyLiveConfigOnTUIEngine(s.tuiEngine, fn)
	}
	return callLiveConfigProtected(fn)
}

func applyLiveConfigOnTUIEngine(eng *tui.TUI, fn func() error) error {
	var runErr error
	eng.ApplySync(func() { runErr = callLiveConfigProtected(fn) })
	return runErr
}

func callLiveConfigProtected(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("config apply callback panic: %v", r)
		}
	}()
	return fn()
}

// publishConfigSnapshot publishes c as the authoritative live snapshot and
// rebinds pool and team-manager config pointers to that exact immutable pointer
// so pool.GoaConfig() == s.liveConfig() and TeamManager sees the same snapshot.
func (s *subsystems) publishConfigSnapshot(c *config.Config) {
	if s == nil || c == nil {
		return
	}
	s.cfgStore.Store(c)
	s.bindSnapshotConsumers(c)
}

func (s *subsystems) bindSnapshotConsumers(c *config.Config) {
	if s == nil || c == nil {
		return
	}
	if s.teamManager != nil {
		s.teamManager.UpdateConfig(c)
	}
	if s.agentPool != nil {
		s.agentPool.SetGoaConfig(c)
	}
}

// wireLiveConfigProviders binds TeamManager adapters and OrchestratorAdapter
// config getters to s.liveConfig so adapters never read stale boot config.
func (s *subsystems) wireLiveConfigProviders() {
	if s == nil {
		return
	}
	if s.teamManager != nil {
		s.teamManager.SetConfigProvider(s.liveConfig)
	}
	if s.orchAdapter != nil {
		s.orchAdapter.SetConfigProvider(s.liveConfig)
	}
}

// applyLiveConfigSnapshot publishes newCfg and live-syncs every section through
// the shared diff-sync + host-hook pipeline on the command loop, rolling back
// snapshot and runtime to the prior snapshot on any sync failure. Callers off the
// command loop (watcher goroutine, goa tool goroutine) marshal via runOnCommandLoop.
func (s *subsystems) applyLiveConfigSnapshot(newCfg *config.Config, opts ...liveConfigOption) error {
	if s == nil {
		return errors.New("apply live config snapshot: subsystems not initialized")
	}
	if newCfg == nil {
		return errors.New("apply live config snapshot: nil config")
	}
	o := resolveLiveConfigOptions(opts)
	return s.runOnCommandLoop(func() error {
		s.configApplyMu.Lock()
		defer s.configApplyMu.Unlock()
		if err := s.applyLiveConfigSnapshotLocked(newCfg, o); err != nil {
			return err
		}
		s.maybeStartSessionAfterConfigApply()
		return nil
	})
}

// applyLiveConfigSnapshotLocked runs the shared live apply transaction. Caller
// must be on the command loop (or loop-less inline context) holding s.configApplyMu.
func (s *subsystems) applyLiveConfigSnapshotLocked(newCfg *config.Config, o liveConfigApplyOptions) error {
	oldLive := s.liveConfig()
	if oldLive == nil {
		oldLive = &config.Config{}
	}
	baseOld := oldLive.DeepCopy()
	pub := newCfg.DeepCopy()
	if o.keepSessionSelection && s.providerMgr != nil {
		s.alignSnapshotToSessionSelection(pub)
		selProvider, selModel := s.providerMgr.SessionSelection()
		alignBaselineToSessionSelection(baseOld, selProvider, selModel)
	}
	// Publish first so liveConfig()/cfgFn getters observe the new snapshot during
	// section sync hooks. pub itself is never passed to diff sync as ctx.Config.
	s.publishConfigSnapshot(pub)

	err := s.runLiveDiffAndHostSync(baseOld, pub)
	if err == nil {
		s.bindSnapshotConsumers(pub)
		return nil
	}
	s.bindSnapshotConsumers(pub)
	rbErr := s.rollbackLiveSnapshotOnLoop(oldLive, pub)
	return errors.Join(err, rbErr)
}

// alignBaselineToSessionSelection aligns baseOld's pair with the same session
// selection overrides applied to pub so session overrides (including an active
// team's model) do not show up as a phantom pair change on every disk reload.
// Genuine external active_model edits on a session without overrides still differ.
func alignBaselineToSessionSelection(baseOld *config.Config, selProvider, selModel string) {
	if baseOld == nil {
		return
	}
	if selProvider != "" {
		baseOld.ActiveProvider = selProvider
	}
	if selModel != "" {
		baseOld.ActiveModel = selModel
	}
}

func (s *subsystems) alignSnapshotToSessionSelection(pub *config.Config) {
	if s.providerMgr == nil || pub == nil {
		return
	}
	pmCopy := pub.DeepCopy()
	s.providerMgr.SetConfig(pmCopy)
	pub.ActiveProvider = pmCopy.ActiveProvider
	pub.ActiveModel = pmCopy.ActiveModel
}

func (s *subsystems) liveSyncCommandContext(cfg *config.Config) core.Context {
	cmdCtx := coreContextForCommand(s, nil)
	cmdCtx.Config = cfg
	cmdCtx.NonInteractive = true
	cmdCtx.OutputBuffer = &strings.Builder{}
	cmdCtx.LiveConfigSnapshotFunc = s.cfgStore.Load
	cmdCtx.PublishLiveConfigFunc = s.publishConfigSnapshot
	cmdCtx.ApplyHostConfigFunc = s.applyHostConfigOnly
	cmdCtx.RunOnCommandLoopFunc = s.runOnCommandLoop
	return cmdCtx
}

// runLiveDiffAndHostSync is the single shared section-sync pipeline used by host
// live apply and reload. SyncRuntimeConfigDiff handles all runtime sections
// (provider/model, multi_agent/thinking, tools.enabled, teams, session leaves)
// against a private working copy; applyHostConfigOnly applies host-only pieces
// (providerMgr config swap, stream options, ansi, imagegen) reading targetPub.
func (s *subsystems) runLiveDiffAndHostSync(baseOld, targetPub *config.Config) error {
	workCfg := targetPub.DeepCopy()
	cmdCtx := s.liveSyncCommandContext(workCfg)
	err := commands.SyncRuntimeConfigDiff(cmdCtx, baseOld, workCfg)
	if err == nil {
		err = s.applyHostConfigOnly(baseOld, targetPub)
	}
	return err
}

func (s *subsystems) rollbackLiveSnapshotOnLoop(oldLive, failedPub *config.Config) error {
	s.publishConfigSnapshot(oldLive)
	fromCfg := failedPub.DeepCopy()
	rbWork := oldLive.DeepCopy()
	cmdCtx := s.liveSyncCommandContext(rbWork)
	rbErr := commands.SyncRuntimeConfigDiff(cmdCtx, fromCfg, rbWork)
	if rbHost := s.applyHostConfigOnly(fromCfg, rbWork); rbHost != nil {
		rbErr = errors.Join(rbErr, rbHost)
	}
	s.publishConfigSnapshot(oldLive)
	return rbErr
}

// applyHostConfigOnly applies host-only config pieces not owned by
// SyncRuntimeConfigDiff. Never mutates oldCfg or newCfg and never persists.
func (s *subsystems) applyHostConfigOnly(oldCfg, newCfg *config.Config) error {
	if s == nil || newCfg == nil {
		return nil
	}
	if oldCfg == nil {
		oldCfg = &config.Config{}
	}
	if s.providerMgr != nil {
		s.providerMgr.SetConfig(newCfg.DeepCopy())
		if s.agentMgr != nil {
			s.agentMgr.SetConfig(s.providerMgr.Config())
			if liveProviderOrModelChanged(oldCfg, newCfg) {
				s.agentMgr.SetStreamOptionsPreservingThinking(s.providerMgr.BuildStreamOptions())
			}
		}
	}
	applyANSIOutputConfig(newCfg)
	if liveImageGenGateChanged(oldCfg, newCfg) && s.toolRegistry != nil {
		s.refreshImageGenTool()
		if s.agentMgr != nil {
			_ = s.agentMgr.SetTools(liveToolSetProvider(s)())
		}
	}
	if s.teamManager != nil {
		s.teamManager.UpdateConfig(newCfg)
	}
	return nil
}

func liveProviderOrModelChanged(oldCfg, newCfg *config.Config) bool {
	return oldCfg.ActiveProvider != newCfg.ActiveProvider ||
		oldCfg.ActiveModel != newCfg.ActiveModel ||
		!reflect.DeepEqual(oldCfg.Providers, newCfg.Providers)
}

func liveImageGenGateChanged(oldCfg, newCfg *config.Config) bool {
	return liveProviderOrModelChanged(oldCfg, newCfg) ||
		!reflect.DeepEqual(oldCfg.Tools.ImageGeneration, newCfg.Tools.ImageGeneration)
}

// reloadConfigFromDisk is the host ReloadConfigFunc implementation shared by
// /config:reload and the goa tool /config:reload. It loads the full cascade with
// LoadWithReport, refuses fallback/dropped-layer loads (keeping last-good live
// config), and applies through the same live snapshot pipeline. Returns a raw
// error (ApplyConfigReloadStrict adds the single "config reload failed:" wrapper).
func (s *subsystems) reloadConfigFromDisk() error {
	if s == nil || s.loader == nil {
		return errors.New("config reload unavailable: cascade loader not set")
	}
	return s.runOnCommandLoop(func() error {
		s.configApplyMu.Lock()
		defer s.configApplyMu.Unlock()
		fresh, err := s.loadStrictCascadeForReload()
		if err != nil {
			return err
		}
		return s.applyLiveConfigSnapshotLocked(fresh, liveConfigApplyOptions{keepSessionSelection: true})
	})
}

func (s *subsystems) loadStrictCascadeForReload() (*config.Config, error) {
	fresh, rep, err := s.loader.LoadWithReport()
	if err != nil {
		return nil, err
	}
	if rep == nil || rep.FallbackErr != nil || rep.UsedDefaults || len(rep.Dropped) > 0 {
		return nil, errors.New(config.FallbackProblemSummary(rep))
	}
	if fresh == nil {
		return nil, errors.New("config reload returned nil config")
	}
	return fresh, nil
}
