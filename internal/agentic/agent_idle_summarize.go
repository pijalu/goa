// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package agentic

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// IdleSummarizeConfig configures a single summarize attempt after a completed
// exchange has remained idle. A zero Delay disables the SDK feature.
type IdleSummarizeConfig struct {
	// TriggerPercent is the minimum projected context-window occupancy required
	// when the timer fires. Zero permits any non-empty history.
	TriggerPercent int
	// Delay is the inactivity period after a completed stop. Zero disables the
	// timer; negative values are treated as disabled for direct SDK callers.
	Delay time.Duration
}

type idleSummarizeResult struct {
	attempted bool
	duplicate bool
	cancelled bool
	err       error
}

type idleSummarizeAfterFunc func(time.Duration, func()) *time.Timer

// idleSummarizeScheduler owns timer lifetime independently from Agent.mu.
// Every activity/reset boundary advances generation, making already-queued
// timer callbacks harmless. A generation permits at most one callback attempt.
type idleSummarizeScheduler struct {
	mu         sync.Mutex
	runFn      func(context.Context) error
	afterFunc  idleSummarizeAfterFunc
	config     IdleSummarizeConfig
	timer      *time.Timer
	generation uint64
	attempted  bool
	idle       bool
	// toolWait marks that the armed timer belongs to an in-flight tool batch
	// (compress before the open tool call when Delay arrives) rather than a
	// post-stop idle exchange. Guarded by mu and only changed alongside a
	// generation bump so an in-flight run reads the matching mode.
	toolWait bool
	running  bool
	cancel   context.CancelFunc
	// done is closed when the most recently started run finishes unwinding.
	done   chan struct{}
	closed bool
}

func newIdleSummarizeScheduler(runFn func(context.Context) error) *idleSummarizeScheduler {
	return newIdleSummarizeSchedulerWithAfterFunc(runFn, time.AfterFunc)
}

func newIdleSummarizeSchedulerWithAfterFunc(runFn func(context.Context) error, afterFunc idleSummarizeAfterFunc) *idleSummarizeScheduler {
	return &idleSummarizeScheduler{runFn: runFn, afterFunc: afterFunc}
}

// Configure replaces the settings and invalidates pending work. When the agent
// is idle, the new delay is armed immediately; active agents arm at their next
// completed stop instead.
func (s *idleSummarizeScheduler) Configure(cfg IdleSummarizeConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.config = cfg
	s.invalidateLocked()
	if s.idle {
		s.armLocked()
	}
}

// Started marks a new exchange/reset boundary. It stops a pending timer and
// cancels an in-flight provider request. The activity lock in Agent provides
// the subsequent wait for that request to unwind.
func (s *idleSummarizeScheduler) Started() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateLocked()
	s.idle = false
	s.toolWait = false
}

// Stopped marks the processing owner's completed stop and arms exactly one
// timer. Queued Run calls never invoke this method.
func (s *idleSummarizeScheduler) Stopped() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateLocked()
	s.toolWait = false
	s.idle = true
	s.armLocked()
}

// ToolWaitStarted arms the auto-summarize timer while an in-flight tool batch
// is executing (results not yet in history). If a tool call — such as
// ask_user_question waiting for the user or a slow command — runs longer than
// the configured delay, auto-summarize compresses the conversation BEFORE the
// open tool call and keeps the tool call request/reply appended after it.
func (s *idleSummarizeScheduler) ToolWaitStarted() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateLocked()
	s.toolWait = true
	s.idle = true
	s.armLocked()
}

// ToolWaitEnded disarms the tool-wait timer and waits for any in-flight
// tool-wait summarize of this scheduler to fully unwind. Callers use it right
// after tool execution finishes, before tool results are appended or the next
// conversation stream opens, so results never land behind a late landing and
// next-round requests never overlap a still-draining summarize stream.
func (s *idleSummarizeScheduler) ToolWaitEnded() {
	s.mu.Lock()
	done := s.done
	running := s.running
	s.invalidateLocked()
	s.toolWait = false
	s.idle = false
	s.mu.Unlock()
	if running && done != nil {
		<-done
	}
}

// Close permanently disables the scheduler and cancels outstanding work.
func (s *idleSummarizeScheduler) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.invalidateLocked()
	s.toolWait = false
	s.idle = false
}

func (s *idleSummarizeScheduler) invalidateLocked() {
	s.generation++
	s.attempted = false
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if s.cancel != nil {
		s.cancel()
	}
}

func (s *idleSummarizeScheduler) armLocked() {
	if s.closed || !s.idle || s.config.Delay <= 0 {
		return
	}
	generation := s.generation
	s.timer = s.afterFunc(s.config.Delay, func() {
		s.runAtGeneration(context.Background(), generation)
	})
}

func (s *idleSummarizeScheduler) run(ctx context.Context, runFn func(context.Context) error) idleSummarizeResult {
	s.mu.Lock()
	generation := s.generation
	s.mu.Unlock()
	return s.runAtGenerationWith(ctx, generation, runFn)
}

func (s *idleSummarizeScheduler) runAtGeneration(ctx context.Context, generation uint64) idleSummarizeResult {
	return s.runAtGenerationWith(ctx, generation, s.runFn)
}

func (s *idleSummarizeScheduler) runAtGenerationWith(ctx context.Context, generation uint64, runFn func(context.Context) error) idleSummarizeResult {
	s.mu.Lock()
	if s.closed || !s.idle || generation != s.generation {
		cancelled := generation != s.generation || s.closed
		s.mu.Unlock()
		return idleSummarizeResult{cancelled: cancelled}
	}
	if s.attempted || s.running {
		s.mu.Unlock()
		return idleSummarizeResult{duplicate: true}
	}
	s.attempted = true
	s.running = true
	s.timer = nil
	toolWait := s.toolWait
	runCtx, cancel := context.WithCancel(ctx)
	runCtx = context.WithValue(runCtx, idleToolWaitContextKey{}, toolWait)
	runCtx = context.WithValue(runCtx, idleGenerationContextKey{}, generation)
	s.cancel = cancel
	done := make(chan struct{})
	s.done = done
	s.mu.Unlock()

	err := runFn(runCtx)
	cancelled := runCtx.Err() != nil || errors.Is(err, context.Canceled)

	s.mu.Lock()
	if generation != s.generation || s.closed {
		cancelled = true
	}
	s.running = false
	s.cancel = nil
	cancel()
	close(done)
	s.mu.Unlock()
	return idleSummarizeResult{attempted: true, cancelled: cancelled, err: err}
}

// runIdleSummarize executes the same explicit summarize path as
// /compact:summarize. TryLock makes an active turn or another exclusive history
// operation win without waiting; the consumed generation is not rearmed.
func (a *Agent) runIdleSummarize(ctx context.Context) error {
	if idleToolWaitFromContext(ctx) {
		return a.runToolWaitIdleSummarize(ctx)
	}
	if !a.activityMu.TryLock() {
		return nil
	}
	defer a.activityMu.Unlock()

	a.mu.Lock()
	if a.processing || !a.idleSummarizeGateOpenLocked(a.cfg.ContextCompression.IdleSummarize) {
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()

	if err := a.compressHistoryWith(ctx, CompressionSummarize, compressIntent{force: true}); err != nil {
		if ctx.Err() == nil {
			a.emitIdleSummarizeFailure(err)
		}
		return err
	}
	a.emitContextStats()
	return nil
}

func (a *Agent) emitIdleSummarizeFailure(err error) {
	msg := Message{
		Type:     Content,
		Role:     System,
		Content:  fmt.Sprintf("[goa-system] Idle summarize failed: %v", err),
		Metadata: map[string]string{"category": "system-notification"},
	}
	a.mu.Lock()
	a.history = append(a.history, msg)
	a.mu.Unlock()
	a.emitMessage(msg)
}

// idleSummarizeGateOpenLocked applies the shared occupancy/history gate.
// TriggerPercent == 0 means "any non-empty history" (documented on
// IdleSummarizeConfig): do not require a known context window, which an
// orchestration model may leave on auto (0). Percentage gating only applies
// when a positive threshold is configured. The caller must hold a.mu.
func (a *Agent) idleSummarizeGateOpenLocked(cfg IdleSummarizeConfig) bool {
	if len(a.history) == 0 {
		return false
	}
	if cfg.TriggerPercent <= 0 {
		return true
	}
	maxTokens := a.effectiveMaxTokens()
	if maxTokens <= 0 {
		return false
	}
	stats := a.computeContextStatsForMax(maxTokens)
	return stats.UsagePercent >= cfg.TriggerPercent
}

func (a *Agent) idleSummarizeStarted() {
	if a.idleSummarize != nil {
		a.idleSummarize.Started()
	}
}

func (a *Agent) idleSummarizeToolWaitStarted() {
	if a.idleSummarize != nil {
		a.idleSummarize.ToolWaitStarted()
	}
}

func (a *Agent) idleSummarizeToolWaitEnded() {
	if a.idleSummarize != nil {
		a.idleSummarize.ToolWaitEnded()
	}
}

func (a *Agent) idleSummarizeStopped() {
	if a.idleSummarize != nil {
		a.idleSummarize.Stopped()
	}
}

// lockHistoryActivity starts an exclusive history operation. Invalidation is
// repeated after acquiring the lock: a turn that was finishing while we waited
// may have armed its post-stop timer in the interim.
func (a *Agent) lockHistoryActivity() {
	a.idleSummarizeStarted()
	a.activityMu.Lock()
	a.idleSummarizeStarted()
}
