// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"log"
	"runtime/debug"
	"strings"
	"time"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/tui"
)

var (
	// batchReplayEventChunk bounds raw events per command-loop slice; smaller
	// slices let priority input preempt within a few milliseconds.
	batchReplayEventChunk = 500
	// batchWarmSliceBudget bounds one incremental line-cache warm slice on the
	// command loop so input and snapshots interleave promptly.
	batchWarmSliceBudget = 5 * time.Millisecond
	// batchReplayEventDutyCycle paces background event replay slices to ~1.5%
	// command-loop duty (pausing off-loop): session restore stays a low-CPU
	// background task while keyboard input echoes without multi-frame stalls.
	batchReplayEventDutyCycle = 0.015
	// batchWarmDutyCycle paces line-cache warming on scrollback terminals
	// (~4% active duty): warm yields commandLoop in 5ms slices so input echoes
	// stay fast while restore CPU stays low.
	batchWarmDutyCycle      = 0.04
	batchReplayMaxPaceSleep = 600 * time.Millisecond
	// batchCommitFrameMaxWait bounds how long deferred warm waits for the commit
	// window frame to publish before starting its slices.
	batchCommitFrameMaxWait = 2 * time.Second
)

// batchPaceDuration computes the cooperative pause after a slice of measured
// work so active time stays near duty fraction of the cycle, bounded by maxSleep.
func batchPaceDuration(work time.Duration, duty float64, maxSleep time.Duration) time.Duration {
	if work <= 0 || duty <= 0 || maxSleep <= 0 {
		return 0
	}
	if duty >= 1 {
		return 0
	}
	d := time.Duration(float64(work) * (1.0 - duty) / duty)
	if d < 0 || d > maxSleep {
		return maxSleep
	}
	return d
}

// batchReplayPacer paces coordinator slices by sleeping off the command loop
// (commandLoop stays blocked on its select and serves priority input immediately)
// until either the pause elapses or the engine stops.
type batchReplayPacer struct {
	duty     float64
	maxSleep time.Duration
}

func (p batchReplayPacer) wait(eng *tui.TUI, work time.Duration) {
	d := batchPaceDuration(work, p.duty, p.maxSleep)
	if d <= 0 {
		return
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-eng.Stopped():
	}
}

func defaultBatchReplayPacer() batchReplayPacer {
	return batchReplayPacer{duty: batchReplayEventDutyCycle, maxSleep: batchReplayMaxPaceSleep}
}

func defaultBatchWarmPacer() batchReplayPacer {
	return batchReplayPacer{duty: batchWarmDutyCycle, maxSleep: batchReplayMaxPaceSleep}
}

// replaySessionTranscript renders a stored transcript as a cooperative
// multi-phase batch on the command loop, yielding between bounded event slices
// and incremental cache-warm slices so keyboard input echoes throughout replay.
// Non-scrolling preview frames paint during phases 2-3 without emitting scroll
// wipes; one StartBatchDrain switch after onDone state is ready commits the
// transcript into terminal scrollback in bounded slices.
// Invokes onDone on the command loop after the full transcript and idle status
// are applied and batch flags are restored.
func (a *App) replaySessionTranscript(events []agentic.OutputEvent, onDone func()) {
	if a.subs == nil || a.subs.tuiEngine == nil {
		return
	}
	eng := a.subs.tuiEngine
	if eng.OnCommandLoop() {
		// Fork runs synchronously on commandLoop: offload the coordinator so
		// ApplySync slices can actually yield the loop between slices.
		go a.runChunkedTranscriptReplay(eng, events, onDone)
		return
	}
	a.runChunkedTranscriptReplay(eng, events, onDone)
}

func (a *App) runChunkedTranscriptReplay(eng *tui.TUI, events []agentic.OutputEvent, onDone func()) {
	eng.ApplySync(func() { a.beginChunkedTranscriptBatch(len(events)) })
	completed := false
	defer func() {
		if !completed {
			eng.ApplySync(func() { a.abortChunkedTranscriptBatch() })
		}
	}()

	a.replayEventSlices(eng, events)
	eng.ApplySync(func() { a.finishTranscriptBatch() })
	deferWarm := eng.DefersTranscriptWarm()
	if !deferWarm {
		a.warmTranscriptCache(eng)
	}

	eng.ApplySync(func() {
		a.replayBatch = false
		setBatchOffscreenSuppression(a.subs.chat, false)
		eng.StartBatchDrain()
		if onDone != nil {
			onDone()
		}
		completed = true
	})
	if deferWarm {
		// Blocks-plane terminals render history from Scene blocks, never from
		// terminal line-cache rows: commit and run onDone (and its loaded-marker
		// flash) first, wait for the commit window frame to publish, then build
		// only a bounded tail window cache for scene geometry. Full-history line
		// warm would render tens of thousands of markdown rows nobody reads and
		// trigger mid-transcript canvas growth repaints on normal frames.
		eng.WaitBatchWindowCommit(batchCommitFrameMaxWait)
		eng.ApplySync(func() { eng.WarmTranscriptTailWindow() })
	}
}

func (a *App) beginChunkedTranscriptBatch(eventCount int) {
	eng := a.subs.tuiEngine
	eng.SetReplaySuppressed(false)
	a.replayBatch = true
	setBatchOffscreenSuppression(a.subs.chat, true)
	a.prepareTranscriptBatch()
	a.reserveTranscriptEntries(eventCount)
	eng.SetBatchPreviewMode(true)
}

func (a *App) abortChunkedTranscriptBatch() {
	eng := a.subs.tuiEngine
	eng.SetBatchPreviewMode(false)
	eng.SetReplaySuppressed(false)
	a.replayBatch = false
	setBatchOffscreenSuppression(a.subs.chat, false)
}

// applySyncWork runs fn on the command loop and returns the duration of fn's
// execution on that loop, excluding time spent queued behind other command-loop
// work (measuring outside ApplySync ratcheted pacer sleeps on unrelated latency).
func applySyncWork(eng *tui.TUI, fn func()) time.Duration {
	var work time.Duration
	eng.ApplySync(func() {
		t0 := time.Now()
		fn()
		work = time.Since(t0)
	})
	return work
}

func (a *App) replayEventSlices(eng *tui.TUI, events []agentic.OutputEvent) {
	pacer := defaultBatchReplayPacer()
	bounds := transcriptEventSliceBounds(events, batchReplayEventChunk)
	for i, b := range bounds {
		lo, hi := b[0], b[1]
		work := applySyncWork(eng, func() { a.replayTranscriptEvents(events[lo:hi]) })
		if i+1 < len(bounds) {
			pacer.wait(eng, work)
		}
	}
}

func (a *App) warmTranscriptCache(eng *tui.TUI) {
	pacer := defaultBatchWarmPacer()
	pos := 0
	done := false
	for !done {
		work := applySyncWork(eng, func() {
			pos, done = eng.WarmTranscriptRange(pos, batchWarmSliceBudget)
		})
		if !done {
			pacer.wait(eng, work)
		}
	}
	eng.RequestRender()
}

// transcriptEventSliceBounds partitions events into [lo, hi) slices of roughly
// chunkSize raw events, never splitting a coalescible assistant delta run across
// a slice boundary so each run still coalesces into one rendered entry.
func transcriptEventSliceBounds(events []agentic.OutputEvent, chunkSize int) [][2]int {
	if chunkSize <= 0 {
		chunkSize = batchReplayEventChunk
	}
	var bounds [][2]int
	for start := 0; start < len(events); {
		end := sliceRunEnd(events, start, chunkSize)
		bounds = append(bounds, [2]int{start, end})
		start = end
	}
	return bounds
}

func sliceRunEnd(events []agentic.OutputEvent, start, chunkSize int) int {
	end := start
	for end < len(events) && end-start < chunkSize {
		next := end + 1
		if coalescibleAssistantDelta(&events[end]) {
			next = assistantDeltaRunEnd(events, end)
		}
		end = next
	}
	return end
}

func (a *App) runTranscriptBatch(events []agentic.OutputEvent, onDone func()) {
	eng := a.subs.tuiEngine
	eng.SetReplaySuppressed(true)
	a.replayBatch = true
	setBatchOffscreenSuppression(a.subs.chat, true)

	restore := func() {
		eng.SetReplaySuppressed(false)
		a.replayBatch = false
		setBatchOffscreenSuppression(a.subs.chat, false)
	}
	defer restore()

	a.prepareTranscriptBatch()
	a.reserveTranscriptEntries(len(events))
	a.replayTranscriptEvents(events)
	a.finishTranscriptBatch()

	restore()
	eng.StartBatchDrain()
	if onDone != nil {
		onDone()
	}
}

func setBatchOffscreenSuppression(chat *tui.ChatViewport, suppress bool) {
	if chat != nil {
		chat.SetSuppressOffscreenResync(suppress)
	}
}

func (a *App) prepareTranscriptBatch() {
	a.clearChat()
	a.clearStats()
	a.stream = streamState{}
	a.subs.toolTracker = nil
	a.summarizeStatusActive = false
	if a.subs.statusMsg != nil {
		a.subs.statusMsg.Clear()
		a.subs.statusMsg.Reset()
	}
	if a.subs.summarizePanel != nil {
		a.subs.summarizePanel.Clear()
	}
}

const maxTranscriptEntryCapacityHint = 65536

// transcriptEntryCapacityHint estimates ChatViewport entry count for a replay
// of nEvents (many events coalesce or update existing widgets) bounded so huge
// histories never reserve outsized slices up front.
func transcriptEntryCapacityHint(nEvents int) int {
	if nEvents <= 0 {
		return 0
	}
	return min(nEvents/2, maxTranscriptEntryCapacityHint)
}

func (a *App) reserveTranscriptEntries(nEvents int) {
	if a.subs.chat != nil {
		a.subs.chat.ReserveEntries(transcriptEntryCapacityHint(nEvents))
	}
}

func (a *App) replayTranscriptEvents(events []agentic.OutputEvent) {
	for i := 0; i < len(events); {
		end := i + 1
		if coalescibleAssistantDelta(&events[i]) {
			end = assistantDeltaRunEnd(events, i)
		}
		cp := coalescedBatchEvent(events[i:end])
		a.dispatchBatchEvent(&cp)
		i = end
	}
}

func isAssistantDeltaRole(ev *agentic.OutputEvent) bool {
	if ev == nil {
		return false
	}
	return ev.Role != agentic.User && ev.Role != agentic.System
}

func coalescibleAssistantDelta(ev *agentic.OutputEvent) bool {
	return isAssistantDeltaRole(ev) && ev.Type == agentic.EventContent && ev.Text != ""
}

func sameThinkingDelta(ev *agentic.OutputEvent, thinking bool) bool {
	if !coalescibleAssistantDelta(ev) {
		return false
	}
	return (ev.State == agentic.StateThinking) == thinking
}

func assistantDeltaRunEnd(events []agentic.OutputEvent, start int) int {
	thinking := events[start].State == agentic.StateThinking
	end := start + 1
	for end < len(events) && sameThinkingDelta(&events[end], thinking) {
		end++
	}
	return end
}

func coalescedBatchEvent(run []agentic.OutputEvent) agentic.OutputEvent {
	cp := run[0]
	if len(run) > 1 {
		total := 0
		for k := range run {
			total += len(run[k].Text)
		}
		var b strings.Builder
		b.Grow(total)
		for k := range run {
			b.WriteString(run[k].Text)
		}
		cp.Text = b.String()
	}
	cp.Metadata = replayMetadata(cp.Metadata)
	return cp
}

func replayMetadata(src map[string]string) map[string]string {
	m := make(map[string]string, len(src)+1)
	for k, v := range src {
		m[k] = v
	}
	m["replay"] = "true"
	return m
}

func (a *App) dispatchBatchEvent(ev *agentic.OutputEvent) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[replay] batch event handler panicked: %v\n%s", r, debug.Stack())
		}
	}()
	a.handleAgentOutputEvent(ev)
}

func (a *App) finishTranscriptBatch() {
	a.endCurrentStream()
	a.stream = streamState{}
	a.failPendingTools()
	subs := a.subs
	if subs.footer != nil && subs.cfg != nil {
		a.statsMu.Lock()
		a.lastStatsDedupSet = false
		stats := a.buildFooterStatsLocked()
		a.statsMu.Unlock()
		subs.footer.SetData(tui.FooterData{
			Workdir:                subs.projectDir,
			Model:                  activeModelDisplay(subs),
			Profile:                string(subs.effectiveModeState().Major),
			Mode:                   string(subs.effectiveModeState().Autonomy),
			Stats:                  formatFooterStats(stats),
			StatsSegments:          buildFooterStatSegments(stats),
			Activity:               "",
			MainActivity:           "",
			CompanionModel:         companionModelDisplay(subs),
			Provider:               sessionProviderID(subs),
			ThinkingLevel:          mainThinkingLevel(subs),
			CompanionThinkingLevel: companionThinkingLevel(subs),
		})
		subs.footer.SetModelBusy(false)
	}
	if subs.statusMsg != nil {
		subs.statusMsg.Clear()
		subs.statusMsg.Reset()
	}
	if subs.summarizePanel != nil {
		subs.summarizePanel.Clear()
	}
	a.summarizeStatusActive = false
}

func (a *App) handleSessionEndBatch(ev *agentic.OutputEvent) {
	inflight := a.stream.kinds()
	a.endCurrentStream()
	a.stream = streamState{}
	a.failPendingTools()

	a.statsMu.Lock()
	a.sessionActive = false
	a.toolResultsSeen = 0
	a.turnCount++
	a.toolCallWarningLevel = ToolCallNormal
	a.lastStatsDedupSet = false
	a.statsMu.Unlock()

	a.subs.toolTracker = nil
	appendTurnEndNotice(a.subs, ev, inflight)
}

func (a *App) handleToolResultBatch(ev *agentic.OutputEvent) {
	if tc := a.toolTracker().OnResult(ev); tc == nil {
		a.subs.chat.AddToolResult(ev.Text)
	}
}
