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

const (
	batchReplayEventChunk = 800
	batchWarmSliceBudget  = 10 * time.Millisecond
)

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
	eng.ApplySync(func() { a.beginChunkedTranscriptBatch() })
	completed := false
	defer func() {
		if !completed {
			eng.ApplySync(func() { a.abortChunkedTranscriptBatch() })
		}
	}()

	a.replayEventSlices(eng, events)
	eng.ApplySync(func() { a.finishTranscriptBatch() })
	a.warmTranscriptCache(eng)

	eng.ApplySync(func() {
		a.replayBatch = false
		setBatchOffscreenSuppression(a.subs.chat, false)
		eng.StartBatchDrain()
		if onDone != nil {
			onDone()
		}
		completed = true
	})
}

func (a *App) beginChunkedTranscriptBatch() {
	eng := a.subs.tuiEngine
	eng.SetReplaySuppressed(false)
	a.replayBatch = true
	setBatchOffscreenSuppression(a.subs.chat, true)
	a.prepareTranscriptBatch()
	eng.SetBatchPreviewMode(true)
}

func (a *App) abortChunkedTranscriptBatch() {
	eng := a.subs.tuiEngine
	eng.SetBatchPreviewMode(false)
	eng.SetReplaySuppressed(false)
	a.replayBatch = false
	setBatchOffscreenSuppression(a.subs.chat, false)
}

func (a *App) replayEventSlices(eng *tui.TUI, events []agentic.OutputEvent) {
	for _, b := range transcriptEventSliceBounds(events, batchReplayEventChunk) {
		lo, hi := b[0], b[1]
		eng.ApplySync(func() { a.replayTranscriptEvents(events[lo:hi]) })
	}
}

func (a *App) warmTranscriptCache(eng *tui.TUI) {
	pos := 0
	done := false
	for !done {
		eng.ApplySync(func() {
			pos, done = eng.WarmTranscriptRange(pos, batchWarmSliceBudget)
		})
	}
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
		var b strings.Builder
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
