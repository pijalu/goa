// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/pijalu/goa/internal/ansi"
)

// withSpacers wraps content with a leading and trailing spacer line.
// If bgHex is non-empty, the spacer lines are styled with that background color
// using padToWidthStyled (full-width background padding).
func withSpacers(lines []string, width int, bgHex string) []string {
	result := make([]string, 0, len(lines)+2)
	if bgHex != "" {
		bgAnsi := ansi.Bg(bgHex)
		result = append(result, padToWidthStyled("", width, bgAnsi))
	} else {
		result = append(result, "")
	}
	result = append(result, lines...)
	if bgHex != "" {
		bgAnsi := ansi.Bg(bgHex)
		result = append(result, padToWidthStyled("", width, bgAnsi))
	} else {
		result = append(result, "")
	}
	return result
}

// ChatMessage holds the data for a single chat message.
// Each message type gets rendered as a separate Component child of ChatViewport.
type ChatMessage struct {
	Type    ConsoleItemType
	Content string
	Meta    map[string]string
}

// ChatViewport is the View over a Conversation (the Model). It embeds the
// Conversation and exposes:
//   - generic, composable primitives (Append / UpdateLast / RemoveLast /
//     ForEach / Snapshot / LastView / LastWhere) — the Model API;
//   - thin typed factory helpers (AddUserMessage, AddAssistantMessage, …) that
//     compose a factory + Append, so new message kinds extend the system
//     without modifying this type (Open/Closed);
//   - Component rendering (Render / Invalidate / HandleInput).
//
// Model and View stay in sync by construction: every mutator writes a single
// MessageEntry (Data + View) through the Model.
//
// Render uses a per-entry cache so that only changed entries are re-rendered.
// The total frame cache is updated incrementally when the last entry is the
// only dirty one (the common streaming case), and rebuilt from the per-entry
// caches when entries elsewhere change.
type ChatViewport struct {
	*Conversation

	// suppressed hides the viewport during orchestration mode so the
	// persistent AgentContent region can take its place without double-rendering.
	// Set on the command loop via SetSuppressed.
	suppressed bool

	// renderCache holds the concatenated output of the last Render call.
	renderCache struct {
		width int
		lines []string
	}
	// sceneSnap is the bottom-aligned slice used by buildScene. Once published
	// it is immutable (never written in place; layer marker handling is
	// copy-on-write and transcript lines are marker-clean at entry render) and
	// is invalidated whenever renderCache or allocatedHeight changes, so
	// building scenes for unchanged frames does not re-copy the transcript.
	sceneSnap []string
	// agentFilter, when non-empty, hides every entry whose Meta["agent"]
	// differs, producing a per-agent view (TabAgent) without duplicating the
	// streaming widgets. Empty shows the whole conversation (Conversation tab).
	agentFilter string

	// lastRenderFilter is the filter used to build renderCache; a change forces
	// a full rebuild even when no entry is dirty (filter-only view switch).
	lastRenderFilter string

	// scrollWatermark is the compositor's scrollback watermark: the count of
	// canvas rows already committed to terminal scrollback. Those rows are
	// immutable (the window top is clamped to the watermark, so they are never
	// repainted), making it the exact ground truth for IsScrolledOff's
	// "completion would be invisible" check — replacing the former
	// viewportH−bottomChromeH band formula, which re-derived the band from
	// layout measurements that could be stale relative to the committed
	// frame (the spurious-echo class of bugs). Written from the render
	// goroutine after each committed frame; read on the command loop.
	scrollWatermark atomic.Int64

	// transcriptOrigin is the canvas row at which this viewport's rendered
	// content starts (the rows stacked above it — header/mascot — plus any
	// bottom-align padding), published by the layout pass on the command
	// loop. IsScrolledOff adds it to an entry's lineOffset to obtain canvas
	// rows comparable to scrollWatermark.
	transcriptOrigin int

	// maxScrollbackLines caps rendered transcript lines (0 = unlimited).
	maxScrollbackLines int
	// onTrimCommittedRows notifies the compositor that droppedRows canvas rows
	// already committed to terminal scrollback were removed from the front of
	// renderCache so it can re-base its watermark/baseline in lockstep.
	onTrimCommittedRows func(droppedRows int)

	// generation increments on every mutation (append, update, invalidate).
	// Render compares it to lastRenderGen: when they match and the cache is
	// valid, it skips the O(n) dirty-entry scan entirely. This avoids
	// scanning all entries on every frame when only the input editor changes
	// (the common typing scenario).
	generation    int
	lastRenderGen int

	// Block export cache (command loop only): ExportBlocks builds per-entry Meta
	// maps and is O(conversation). Reusing the immutable slice while generation,
	// width and live-tick state are unchanged avoids rebuilding thousands of maps
	// on preview/drain frames that only move editor or chrome cells.
	blocksSnap      []SceneBlock
	blocksSnapGen   int
	blocksSnapWidth int
	blocksSnapValid bool

	// allocatedHeight is the vertical budget the layout (buildScene) reserves
	// for this viewport (terminal height minus chrome). Render bottom-anchors
	// the content within it: when the content is shorter than the budget, blank
	// lines are PREPENDED so the content sits just above the status line and
	// the input/footer stay pinned at the screen bottom. When the content
	// exceeds the budget, it is rendered in full so the compositor can scroll
	// the oldest lines into terminal scrollback. Zero (tests / no layout) means
	// no anchoring — render the content at its natural height.
	allocatedHeight int
	lastRenderWidth int

	// Batch preview snapshot windowing (set only around buildScene on the
	// command loop): before the budgeted warm pass finishes, preview snapshots
	// expose only a tail window of the warm prefix instead of cold-rebuilding
	// the whole transcript synchronously on the command loop.
	batchSceneMode  bool
	batchSceneTermH int
	// bandOnlySceneMode is set for preview snapshots on deferred-blocks
	// terminals whose compositor frame paints only the chrome band; scene
	// lines then skip cold-rendering tail entries nobody paints.
	bandOnlySceneMode bool
	batchWarmDone     bool
	// tailWarmOnly keeps post-commit deferred warm slices exposing tail-window
	// scene lines instead of rebuilding the whole partial prefix on each frame.
	// warmBaseGen pins the generation a multi-slice warm pass started from.
	tailWarmOnly bool
	warmBaseGen  int

	// Tool view policy (Summary/Full + preview line count). toolsDefaultExpanded
	// comes from config (tui.tools.view == "full"); toolsExpandOverride is set
	// by Shift+Left to flip all blocks for the running session (nil = follow config).
	// toolsPreviewLines is the configured Summary line count (default 10).
	// showRead controls read tool output visibility (default false = silent).
	toolsDefaultExpanded bool
	toolsExpandOverride  *bool
	toolsPreviewLines    int
	showRead             bool

	// toolWidgetsDirty is set by the animation ticker to request an in-place
	// update of running tool widgets on the next Render call. It is an atomic
	// flag so the ticker (which may run on a different goroutine) can safely
	// request the patch without mutating shared render caches directly.
	toolWidgetsDirty atomic.Bool

	// runningToolCount tracks how many tool widgets are currently in
	// ToolRunning state. Updated by SetStatus (on the commandLoop) and read
	// by the renderLoop's live ticker via HasRunningToolWidgets. Atomic so
	// both goroutines can access it without a lock (B002).
	runningToolCount atomic.Int64

	// scrollbackResync, when set, requests the compositor's one-time
	// scrollback resync (wipe + re-emit from the canvas). Wired by TUI.Start
	// to Compositor.RequestScrollbackResync before the loops run; nil in
	// isolated tests disables the off-screen boundary resyncs.
	scrollbackResync func()
	// offscreenResynced guards the resync at once-per-episode per widget:
	// key = widget, value = true once its current off-screen episode has
	// requested a resync. The terminal-status transition re-arms the entry
	// (chat_viewport_offscreen.go). sync.Map because it is written from the
	// widget hooks on the command loop while remaining lock-free to read.
	offscreenResynced sync.Map
	// suppressOffscreenResync pauses off-screen resync requests during bulk
	// transcript replay batches (commandLoop-only); the episode guard is not
	// marked while suppressed so a later live change can still resync.
	suppressOffscreenResync bool
}

// SetScrollWatermark records the compositor's scrollback watermark (the
// count of canvas rows committed to terminal scrollback). It is pushed after
// each committed frame — potentially from the render goroutine — hence the
// atomic store; IsScrolledOff reads it on the command loop.
func (cv *ChatViewport) SetScrollWatermark(wm int) {
	if wm < 0 {
		wm = 0
	}
	cv.scrollWatermark.Store(int64(wm))
}

// setTranscriptOrigin records the canvas row at which this viewport's
// rendered content starts (the header/mascot rows stacked above it plus any
// bottom-align padding). Called by the layout pass (buildBaseLayers) on the
// command loop — the same goroutine that reads it via IsScrolledOff, so a
// plain store suffices.
func (cv *ChatViewport) setTranscriptOrigin(y int) {
	if y < 0 {
		y = 0
	}
	cv.transcriptOrigin = y
}

// TotalHeight returns the total number of lines in the full frame cache, or 0
// when the cache has not been built yet. This lets the compositor place the
// visible tail at the correct absolute Y in the virtual buffer.
func (cv *ChatViewport) TotalHeight() int {
	return len(cv.renderCache.lines)
}

// sceneCanvasHeight reports the canvas height buildBaseLayers reserves for
// this viewport. During tailWarmOnly (non-scrollback terminals whose history
// arrives via blocks), sceneLines returns only a bottom tail window; reserving
// len(renderCache.lines) rows would make each growing warm slice look like tens
// of thousands of new rows above the window, triggering advanceScrollback and
// canvas allocations over the full prefix height on every frame.
func (cv *ChatViewport) sceneCanvasHeight(renderedLen int) int {
	if cv.tailWarmOnly && !cv.batchWarmDone {
		return renderedLen
	}
	if th := cv.TotalHeight(); th > renderedLen {
		return th
	}
	return renderedLen
}

// NewChatViewport creates a ChatViewport backed by a fresh Conversation.
func NewChatViewport() *ChatViewport {
	return &ChatViewport{Conversation: NewConversation()}
}

// SetMaxScrollbackLines sets the maximum number of rendered transcript lines
// retained for on-screen/canvas rendering (0 = unlimited).
func (cv *ChatViewport) SetMaxScrollbackLines(n int) {
	if n < 0 {
		n = 0
	}
	cv.maxScrollbackLines = n
}

// MaxScrollbackLines returns the maximum number of retained transcript lines
// (0 = unlimited).
func (cv *ChatViewport) MaxScrollbackLines() int {
	return cv.maxScrollbackLines
}

// SetToolsConfig applies the configured tool display policy: the default
// expand mode, the Summary preview line count, and read tool visibility.
// Called once from the app layer after the config is loaded. Zero PreviewLines
// is normalized to the default (10).
func (cv *ChatViewport) SetToolsConfig(expanded bool, previewLines int, showRead bool) {
	if previewLines <= 0 {
		previewLines = defaultToolPreviewLines
	}
	changed := cv.toolsDefaultExpanded != expanded || cv.toolsPreviewLines != previewLines || cv.showRead != showRead
	cv.toolsDefaultExpanded = expanded
	cv.toolsPreviewLines = previewLines
	cv.showRead = showRead
	if changed {
		cv.invalidateAllToolWidgets()
	}
}

// ToggleAllToolsView flips every tool block between Summary and Full for the
// running session (Shift+Left). Subsequent widgets inherit the override too.
func (cv *ChatViewport) ToggleAllToolsView() {
	nowExpanded := !cv.EffectiveToolsExpanded()
	cv.toolsExpandOverride = &nowExpanded
	cv.invalidateAllToolWidgets()
}

// EffectiveToolsExpanded reports whether tool blocks render fully expanded,
// honouring a Shift+Left override over the config default.
func (cv *ChatViewport) EffectiveToolsExpanded() bool {
	if cv.toolsExpandOverride != nil {
		return *cv.toolsExpandOverride
	}
	return cv.toolsDefaultExpanded
}

// EffectivePreviewLines returns the configured Summary line count (default 10).
func (cv *ChatViewport) EffectivePreviewLines() int {
	if cv.toolsPreviewLines <= 0 {
		return defaultToolPreviewLines
	}
	return cv.toolsPreviewLines
}

// ShowReadContent reports whether the read tool's file output should be
// rendered in the chat viewport. When false (the default), read output is
// hidden even in Expanded/Full view.
func (cv *ChatViewport) ShowReadContent() bool {
	return cv.showRead
}

// invalidateAllToolWidgets forces every tool widget to rebuild on the next
// render so a global view-mode change (config load or Shift+Left) takes effect
// immediately.
//
// Widgets whose rows are committed to terminal scrollback are SKIPPED: they
// can never be repainted, so rebuilding them with a different line count
// would shift later entries' geometry and corrupt the screen (bugs.md:
// "Out-of-screen tool call results corrupt the terminal UI"). When any widget
// is skipped the user gets one summary flash instead of a corrupted repaint.
func (cv *ChatViewport) invalidateAllToolWidgets() {
	skipped := 0
	for i := range cv.entries {
		tc, ok := cv.entries[i].View.(*ToolExecutionComponent)
		if !ok {
			continue
		}
		if cv.IsScrolledOff(tc) {
			skipped++
			continue
		}
		tc.ClearExplicitExpand() // global toggle-all overrides per-widget toggles
		tc.SetToolViewPolicy(cv)
	}
	if skipped > 0 {
		cv.AddFlashMessage(fmt.Sprintf("⚡ %d tool block(s) already scrolled off-screen — left unchanged (scroll up to view them).", skipped))
	}
	cv.generation++
}

// SetAgentFilter scopes the viewport to one agent's blocks (label as stamped
// in Meta["agent"]). An empty label shows the whole conversation. Invalidates
// the render cache. Used by the per-agent TabAgent to isolate a worker's
// output without duplicating widgets.
func (cv *ChatViewport) SetAgentFilter(label string) {
	if cv.agentFilter == label {
		return
	}
	cv.agentFilter = label
	cv.generation++
}

// AgentFilter returns the active per-agent filter label ("" = show all).
func (cv *ChatViewport) AgentFilter() string { return cv.agentFilter }

// SetSuppressed toggles whether the viewport hides itself. While suppressed,
// Render returns nil so the orchestration AgentContent region replaces it.
func (cv *ChatViewport) SetSuppressed(b bool) {
	cv.suppressed = b
	cv.generation++
}

// IsSuppressed reports whether the viewport is currently hidden.
func (cv *ChatViewport) IsSuppressed() bool { return cv.suppressed }

// Generation returns the mutation generation: it increments on every chat
// mutation (append, update, invalidate). The TUI stamps it into
// Scene.MutationGen so the compositor can detect when the conversation has
// settled (no mutation since the last frame).
func (cv *ChatViewport) Generation() int { return cv.generation }

// SetAllocatedHeight sets the vertical budget reserved by the layout pass
// (buildScene) for this viewport. See HeightAllocated.
func (cv *ChatViewport) SetAllocatedHeight(height int) {
	if cv.allocatedHeight != height {
		cv.allocatedHeight = height
		cv.sceneSnap = nil
	}
}

// Render draws the conversation. Per-entry caches avoid re-rendering
// unchanged entries; the total frame cache is updated incrementally when only
// the last entry changed. The rendered content is finally bottom-anchored to
// the allocated height so the input/footer stay pinned.
func (cv *ChatViewport) Render(width int) []string {
	lines := cv.sceneLines(width)
	if lines == nil {
		return nil
	}
	// Public Render contract (TestChatViewport_RenderReturnsOwnedSnapshot):
	// every returned slice is owned by the caller, never the live scene slice.
	out := make([]string, len(lines))
	copy(out, lines)
	return out
}

// sceneLines renders the viewport for TUI scene snapshots and returns a
// bottom-aligned slice shared with other scene snapshots of the same mutation
// generation. It is never mutated after publication (callers and layer helpers
// use copy-on-write), avoiding an O(transcript) slice copy on unchanged frames.
func (cv *ChatViewport) sceneLines(width int) []string {
	if cv.suppressed {
		return nil
	}
	if width <= 0 {
		return nil
	}
	if width != cv.lastRenderWidth {
		cv.lastRenderWidth = width
		cv.resetRenderCaches(width)
	}
	if (cv.batchSceneMode || cv.tailWarmOnly) && !cv.batchWarmDone {
		return cv.batchWarmPrefixTailLines()
	}
	// Fast path: when no mutations have occurred since the last render, the
	// frame cache is valid, and no tool animation is pending, return it
	// immediately without scanning all entries.
	if cv.generation == cv.lastRenderGen && cv.renderCache.lines != nil && !cv.toolWidgetsDirty.Load() {
		return cv.bottomAlignedLines(cv.renderCache.lines)
	}
	cv.lastRenderGen = cv.generation
	// Invalidate the published snapshot before any rebuild path can touch
	// renderCache.lines; the old slice stays untouched for prior readers.
	cv.sceneSnap = nil
	cv.rebuildFrame(width)
	// rebuildFrame's tool-widget patch (updateEntryInCache) invalidates the
	// frame cache (sets renderCache.lines = nil) when a running tool widget's
	// rendered height changes. Returning bottomAlignedLines(nil) here would
	// render the whole transcript as blank lines for one frame — collapsing
	// TotalHeight() and pulling the off-screen header back onto the visible
	// screen (the mascot flash during a running bash tool). Rebuild now so the
	// returned frame is always consistent.
	if cv.renderCache.lines == nil {
		cv.fullRebuild(width)
	}
	cv.trimScrollbackToCap()
	return cv.bottomAlignedLines(cv.renderCache.lines)
}

// bottomAlignedLines returns the cached bottom-aligned scene slice, building it
// once per mutation generation.
func (cv *ChatViewport) bottomAlignedLines(lines []string) []string {
	if cv.sceneSnap != nil {
		return cv.sceneSnap
	}
	if cv.allocatedHeight > 0 && len(lines) < cv.allocatedHeight {
		pad := cv.allocatedHeight - len(lines)
		out := make([]string, pad, cv.allocatedHeight)
		cv.sceneSnap = append(out, lines...)
		return cv.sceneSnap
	}
	out := make([]string, len(lines))
	copy(out, lines)
	cv.sceneSnap = out
	return out
}

// sanitizeCursorMarkerLines removes any literal CURSOR_MARKER from entry-render
// output once per entry render (copy-on-write so cached View slices are never
// mutated). Keeping renderCache free of CURSOR_MARKER lets scene snapshots skip
// rescanning the entire transcript for cursor markers on every frame.
func sanitizeCursorMarkerLines(lines []string) []string {
	var next []string
	for i, line := range lines {
		if strings.Contains(line, CURSOR_MARKER) {
			if next == nil {
				next = append([]string(nil), lines...)
			}
			next[i] = strings.ReplaceAll(line, CURSOR_MARKER, "")
		}
	}
	if next != nil {
		return next
	}
	return lines
}

// rebuildFrame chooses between full and incremental rebuilds and applies any
// pending tool-widget animation patches.
func (cv *ChatViewport) rebuildFrame(width int) {
	if cv.agentFilter != "" || cv.agentFilter != cv.lastRenderFilter || cv.renderCache.lines == nil {
		cv.fullRebuild(width)
		return
	}
	first := cv.firstDirtyIndex(width)
	if first < 0 && !cv.toolWidgetsDirty.Load() {
		return
	}
	if first >= 0 {
		cv.rebuildTail(width, first)
	}
	if cv.toolWidgetsDirty.CompareAndSwap(true, false) {
		cv.patchRunningToolWidgets(width)
	}
}

// firstDirtyIndex returns the index of the earliest entry needing re-render
// at width, or -1 when every entry's rendered cache is fresh. Allocation-free
// alternative to building a slice of all dirty indices.
func (cv *ChatViewport) firstDirtyIndex(width int) int {
	for i := range cv.entries {
		e := &cv.entries[i]
		if e.renderedWidth != width || e.dirty || e.renderedLines == nil {
			return i
		}
	}
	return -1
}

// rebuildTail re-appends only entries [first, len) after validating the clean
// prefix boundary at first. Clean entries keep their renderedLines slices and
// only have lineOffset recomputed (O(tail lines) string headers instead of
// re-concatenating the entire transcript on every batch preview frame).
func (cv *ChatViewport) rebuildTail(width, first int) {
	if first == len(cv.entries)-1 && cv.lastEntryAtBottom() {
		cv.updateLastEntry(width)
		return
	}
	start, ok := cv.tailPrefixEnd(first)
	if !ok {
		cv.fullRebuild(width)
		return
	}
	cv.renderCache.lines = cv.renderCache.lines[:start]
	cv.ensureRenderCapacity(start + cv.estimatedTailLines(first))
	offset := start
	for i := first; i < len(cv.entries); i++ {
		offset += cv.appendEntry(&cv.entries[i], width, offset)
	}
	cv.renderCache.width = width
}

// tailPrefixEnd returns the canvas offset at which entry first begins in the
// current frame cache, verifying the preceding entry's boundary agrees.
func (cv *ChatViewport) tailPrefixEnd(first int) (int, bool) {
	if first < 0 || first >= len(cv.entries) || cv.renderCache.lines == nil {
		return 0, false
	}
	if first == 0 {
		return 0, true
	}
	prev := &cv.entries[first-1]
	start := prev.lineOffset + len(prev.renderedLines)
	if prev.lineOffset < 0 || start > len(cv.renderCache.lines) {
		return 0, false
	}
	return start, cv.entries[first].lineOffset == start
}

func (cv *ChatViewport) ensureRenderCapacity(n int) {
	if n <= cap(cv.renderCache.lines) {
		return
	}
	grown := make([]string, len(cv.renderCache.lines), n)
	copy(grown, cv.renderCache.lines)
	cv.renderCache.lines = grown
}

func (cv *ChatViewport) estimatedTailLines(first int) int {
	total := 0
	for i := first; i < len(cv.entries); i++ {
		total += len(cv.entries[i].renderedLines) + 2
	}
	return total
}

// lastEntryAtBottom reports whether the last entry renders at the bottom of
// the frame. With chronological ordering (no active-zone sort), the last entry
// is always at the bottom.
func (cv *ChatViewport) lastEntryAtBottom() bool {
	return true
}

// Invalidate propagates to every entry's view and clears the render caches.
func (cv *ChatViewport) Invalidate() {
	cv.renderCache.width = 0
	cv.renderCache.lines = nil
	cv.sceneSnap = nil
	cv.batchWarmDone = false
	cv.tailWarmOnly = false
	cv.warmBaseGen = 0
	cv.generation++
	for i := range cv.entries {
		cv.entries[i].View.Invalidate()
		cv.entries[i].renderedWidth = 0
		cv.entries[i].renderedLines = nil
		cv.entries[i].lineOffset = 0
		cv.entries[i].dirty = true
	}
}

// HandleInput is a no-op: the chat viewport is never focused (input goes to the
// editor / overlays). Implementing it satisfies the Component interface.
func (cv *ChatViewport) HandleInput(string) {}

// Clear removes all entries and invalidates the render cache.
func (cv *ChatViewport) Clear() {
	cv.Conversation.Clear()
	cv.renderCache.width = 0
	cv.renderCache.lines = nil
	cv.sceneSnap = nil
	cv.batchWarmDone = false
	cv.tailWarmOnly = false
	cv.warmBaseGen = 0
	cv.generation++
}

// ── Generic Model delegates (composable primitives) ──

// Append adds an entry to the conversation and marks the new entry dirty.
// The transcript is strictly append-only: once an entry is appended it is
// never re-ordered or re-appended, which is what keeps the compositor's
// scrollback watermark consistent (exactly-once emission). Transient UI such
// as the pending steering bubble is rendered as bottom chrome (SteeringChrome),
// not as a transcript entry, so it never perturbs this invariant.
func (cv *ChatViewport) Append(e MessageEntry) int {
	e.dirty = true
	e.renderedWidth = 0
	e.renderedLines = nil
	// Compute lineOffset in O(1) from the preceding entry. The old fallback
	// summed every entry's renderedLines when renderCache was nil, which made
	// session appends O(n²) on long conversations.
	if n := len(cv.entries); n > 0 {
		last := &cv.entries[n-1]
		e.lineOffset = last.lineOffset + len(last.renderedLines)
	} else {
		e.lineOffset = 0
	}
	cv.generation++
	return cv.Conversation.Append(e)
}

// MarkEntryDirty flags the entry with the given conversation ID for
// re-render on the next frame. Used by self-mutating components (e.g.
// CompanionSectionComponent) whose owner is the viewport's render cache.
// Unknown IDs are ignored (the entry may have been trimmed).
func (cv *ChatViewport) MarkEntryDirty(id int) {
	for i := range cv.entries {
		if cv.entries[i].Data.ID == id {
			cv.entries[i].dirty = true
			cv.generation++
			return
		}
	}
}

// UpdateLast applies fn to the most recent entry matching types and marks
// that entry dirty so the next Render only re-renders the changed entry.
func (cv *ChatViewport) UpdateLast(types []ConsoleItemType, fn func(*MessageEntry)) bool {
	wrapped := func(e *MessageEntry) {
		fn(e)
		e.dirty = true
	}
	if cv.Conversation.UpdateLast(types, wrapped) {
		cv.generation++
		return true
	}
	return false
}

// RemoveLast removes the most recent entry matching types and clears the
// frame cache so the next Render rebuilds it.
func (cv *ChatViewport) RemoveLast(types []ConsoleItemType) (MessageEntry, bool) {
	if e, ok := cv.Conversation.RemoveLast(types); ok {
		cv.renderCache.width = 0
		cv.renderCache.lines = nil
		cv.sceneSnap = nil
		cv.generation++
		return e, true
	}
	return MessageEntry{}, false
}

// RemoveByID removes the entry with the given ID (if present), invalidates
// the render cache so the next frame rebuilds cleanly, and keeps nextID
// monotonic so removed IDs are never reused.
func (cv *ChatViewport) RemoveByID(id int) bool {
	if !cv.Conversation.RemoveByID(id) {
		return false
	}
	cv.resetRenderCaches(0)
	return true
}

// resetRenderCaches invalidates every entry's cache and clears the frame cache.
func (cv *ChatViewport) resetRenderCaches(width int) {
	cv.renderCache.width = width
	cv.renderCache.lines = nil
	cv.sceneSnap = nil
	cv.batchWarmDone = false
	cv.generation++
	for i := range cv.entries {
		cv.entries[i].renderedWidth = 0
		cv.entries[i].renderedLines = nil
		cv.entries[i].lineOffset = 0
		cv.entries[i].dirty = true
	}
}

// fullRebuild re-renders all dirty entries and concatenates the per-entry
// caches into the frame cache. Also recomputes lineOffsets for all entries so
// that updateLastEntry can find the replacement range in O(1).
//
// All entries render in chronological order. Previously running/pending tools
// were sorted to a separate "active" zone at the bottom; that caused open tool
// calls to stay pinned to the bottom while newer messages/thinking accumulated
// above them. The FIFO layout requested in keeps every entry in the
// order it occurred, so a running tool moves up as newer content is appended.
func (cv *ChatViewport) fullRebuild(width int) {
	cv.renderCache.width = width
	cv.lastRenderFilter = cv.agentFilter
	cv.ensureRenderCapacity(cv.estimatedTailLines(0))
	cv.renderCache.lines = cv.renderCache.lines[:0]
	offset := 0
	for i := range cv.entries {
		offset += cv.appendEntry(&cv.entries[i], width, offset)
	}
}

// appendEntry renders entry e (re-rendering only when stale) into the frame
// cache at the given offset, recording its lineOffset. It returns the number
// of lines appended (0 when the agent filter excludes e). Extracted from
// fullRebuild to keep both under the complexity budget.
func (cv *ChatViewport) appendEntry(e *MessageEntry, width, offset int) int {
	if cv.agentFilter != "" {
		agent := ""
		if e.Data.Meta != nil {
			agent = e.Data.Meta["agent"]
		}
		if agent != cv.agentFilter {
			return 0
		}
	}
	if e.renderedWidth != width || e.dirty || e.renderedLines == nil {
		e.renderedLines = sanitizeCursorMarkerLines(e.View.Render(width))
		e.renderedWidth = width
		e.dirty = false
	}
	e.lineOffset = offset
	cv.renderCache.lines = append(cv.renderCache.lines, e.renderedLines...)
	return len(e.renderedLines)
}

// updateLastEntry re-renders the last entry and replaces its block in the
// frame cache. This is the fast path for streaming appends and updates.
//
// It trusts e.lineOffset to locate the entry's block: the cache is truncated
// to [0, lineOffset) and the freshly rendered lines appended. That trust is
// only valid when lineOffset still points at the end of the preceding
// content. If it is stale — larger than the live cache, because entries above
// were removed or shrank without a full rebuild (e.g. a thinking block
// finalized into fewer lines via a separate update path) — truncating to it
// would either panic (slice out of range) or silently drop the tail of the
// transcript for one frame, collapsing TotalHeight() and pulling the
// scrollback watermark's off-screen header back onto the visible screen (the
// mascot-redraw bug). Guard the offset and fall back to a full rebuild when it
// does not line up with the cache.
func (cv *ChatViewport) updateLastEntry(width int) {
	idx := len(cv.entries) - 1
	e := &cv.entries[idx]

	start := e.lineOffset
	if start < 0 || start > len(cv.renderCache.lines) {
		// Stale offset: the incremental assumption is violated. Rebuild the
		// whole frame so every entry's offset is recomputed from truth.
		cv.fullRebuild(width)
		return
	}

	newLines := sanitizeCursorMarkerLines(e.View.Render(width))
	cv.renderCache.lines = cv.renderCache.lines[:start]
	cv.renderCache.lines = append(cv.renderCache.lines, newLines...)

	e.renderedLines = newLines
	e.renderedWidth = width
	e.dirty = false
	cv.renderCache.width = width
}

// Snapshot returns the pure-data view of the conversation for agents/controllers.
