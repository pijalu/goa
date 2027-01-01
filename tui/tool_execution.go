// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"log"
	"runtime/debug"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pijalu/goa/internal/ansi"
)

// ToolViewPolicy is implemented by the ChatViewport to supply the global
// tool-view state (effective expand mode + preview line count + read visibility)
// to every tool widget. Keeping it an interface lets widgets be unit-tested
// without a real viewport and centralizes the config/runtime policy in one place.
type ToolViewPolicy interface {
	// EffectiveToolsExpanded reports whether tool blocks should render fully
	// expanded (Full view), either because the config default is "full" or the
	// user toggled all blocks on with Shift+Left.
	EffectiveToolsExpanded() bool
	// EffectivePreviewLines returns the configured Summary line count.
	EffectivePreviewLines() int
	// ShowReadContent reports whether the read tool's file output should be
	// rendered. When false, read output is hidden even in Expanded/Full view.
	ShowReadContent() bool
}

// ScrollbackGuard is an optional ToolViewPolicy extension implemented by the
// ChatViewport: it reports whether a widget's rendered rows are committed to
// terminal scrollback (and can therefore NEVER be repainted — the compositor
// clamps the repaint window at its scrollback watermark) and flashes a
// one-line notice in the chat. A user-initiated expand/collapse of such a
// widget would change its line count and shift every later entry's geometry,
// so the repaint diffs no longer match the terminal — the out-of-screen
// corruption in bugs.md. The guard makes that toggle a no-op + notice.
// Kept as a separate interface (ISP) so minimal test policies need not
// implement it; absence of the guard means "nothing is scrolled off".
type ScrollbackGuard interface {
	// IsScrolledOff reports whether c's rows lie entirely in scrollback.
	IsScrolledOff(c Component) bool
	// FlashNotice shows a transient one-line notice in the chat.
	FlashNotice(text string)
}

// defaultToolPreviewLines is the fallback Summary line count when no view
// policy is attached (e.g. in isolated component tests). Production widgets
// always receive the configured value (default 10) via ToolViewPolicy.

// ToolStatus represents the execution state of a tool call.
type ToolStatus int

const (
	ToolPending ToolStatus = iota
	ToolRunning
	ToolSuccess
	ToolError
)

// String names the status for protocol-free consumers (the web block plane);
// the values are part of the wire contract (specs/webui.md §22).
func (s ToolStatus) String() string {
	switch s {
	case ToolRunning:
		return "running"
	case ToolSuccess:
		return "success"
	case ToolError:
		return "error"
	}
	return "pending"
}

//── ToolExecutionComponent (Container: Box) ──
//
// Architecture: Box(1,1,bg) → renders [topPad, header, body..., bottomPad] with bg

// ToolExecutionComponent displays a single tool call with expand/collapse,
// status colors, and visual truncation.
type ToolExecutionComponent struct {
	Container
	box      *toolBox
	toolName string
	toolArgs string
	args     map[string]any
	// toolCallID identifies the logical provider tool call this widget
	// renders (set by tooltracker on registration / late-id adoption).
	toolCallID  string
	exitCode    int
	hasExitCode bool
	// lastArgsJSON records the last successfully parsed complete JSON passed to
	// SetArgsJSON so duplicate finalizations with identical input are no-ops.
	// Cleared by SetArgsPartial and SetArgs.
	lastArgsJSON string
	output       string
	fullOutput   string
	expanded     bool
	// expandedSet is true once the user has explicitly toggled this block
	// (Enter/Shift+Left on the focused widget). An explicit choice wins over the
	// global view policy (Shift+Left-all / config default) in BOTH directions — so
	// collapsing one block while the rest are expanded, or expanding one while
	// the rest are collapsed, sticks across streaming re-renders.
	expandedSet  bool
	status       ToolStatus
	duration     string
	isPartial    bool
	argsComplete bool
	// Incremental streaming-args parse state. Providers deliver tool args as a
	// growing accumulated JSON prefix, one delta per token. Re-scanning the
	// whole document per delta is O(n^2) (a regexp + strconv.Unquote over the
	// full text per token) and starves the command loop on large writes — the
	// "100% CPU stuck write" bug. We instead consume each completed field once
	// and only decode the single still-open tail field per delta.
	partialRaw   string // last raw args string seen by updatePartialArgs
	partialPos   int    // offset of the start of the not-yet-fully-parsed field
	partialKey   string // key of the currently-open (growing) field, once known
	partialVFrom int    // offset where the open field's raw value starts
	partialVDone int    // raw value bytes already decoded into partialValue
	partialValue string // decoded value accumulated for the open field so far
	renderer     ToolRenderer
	generic      genericRenderer
	// startTime is the EXECUTION start used for the live "elapsed" display.
	// It is set at widget creation and reset on the transition into
	// ToolRunning so the displayed elapsed measures execution only — matching
	// the tool timeout bound (widget showed "elapsed 213s" for a
	// "timeout 120s" call because streaming/approval time was counted).
	startTime time.Time
	// renderWidth is the last width the widget was rendered at. It feeds the
	// call-line width budget (ctx.Width) so a long command excerpt truncates
	// to the terminal row instead of overflowing past the right edge, and
	// marks the box dirty when it changes (terminal resize).
	renderWidth int
	// waitStart stamps args completion: the "waiting Ns…" display for a
	// queued (Pending + args-complete) call counts from here, so argument
	// streaming time is not misreported as queue wait (Bug W).
	waitStart time.Time

	// bodyVersion is bumped whenever a body-input changes (output, args,
	// status, isPartial, argsComplete, expanded, view policy). buildBody
	// memoizes its (expensive) result on (bodyVersion, effectiveExpanded,
	// previewLines) so that per-frame spinner patches and snapshot builds —
	// which rebuild the box without changing body inputs — do not re-split
	// and re-highlight large tool output on every tick. Without this a
	// running tool with large content (write/edit/bash) starves the command
	// loop, freezing the TUI and blocking the result event and Esc/Ctrl-C.
	bodyVersion uint64
	bodyCache   string
	bodyCacheAt bodyCacheKey

	// boxDirty defers expensive header/body/duration box assembly to the next
	// reader (Render, CompletionEcho, LiveStatusLine). During batch replay and
	// tool progress bursts a widget receives many setter calls before being
	// painted; coalescing them into one updateBox eliminates redundant
	// RenderResult/RenderCall passes over large tool output.
	boxDirty bool

	// onInvalidate is called when internal state changes (output, status,
	// duration) so the owning ChatViewport can invalidate its render cache.
	onInvalidate func()

	// onStatusChange is called when the tool's status transitions. The
	// viewport uses it to maintain the running-tool counter (B002).
	onStatusChange func(old, new ToolStatus)

	// agentLabel is the owning agent's display label (e.g. "coder"). When set,
	// it is rendered as a colored prefix on the tool header so multiple agents'
	// tool calls are distinguishable in the chat viewport.
	agentLabel string

	// outputBytes and outputLines track the size of the tool's output so far,
	// for the live-progress footer ("elapsed 12.3s · 1.2 KB · 84 lines").
	// Updated by SetOutput (which is called both for partial progress and for
	// the final result). Only shown while the tool is still running.
	outputBytes int
	outputLines int

	// viewPolicy supplies the global tool-view state (expand mode + preview
	// line count). When nil, the widget falls back to its own expanded flag and
	// a default preview count.
	viewPolicy ToolViewPolicy
}

// toolBox renders the tool header, body, and trailing blank with the
// appropriate background color.
type toolBox struct {
	header   string
	body     string
	duration string
	bgAnsi   string
	rendered []string
	// renderedWidth keys the memoized render: every line embeds its width
	// (background-painted padding), so a terminal resize MUST rebuild —
	// returning lines from the old width would stop the background at the
	// old column count.
	renderedWidth int
}

func (b *toolBox) Render(width int) []string {
	if b.rendered == nil || b.renderedWidth != width {
		b.rendered = b.build(width)
		b.renderedWidth = width
	}
	return b.rendered
}
func (b *toolBox) HandleInput(string) {}
func (b *toolBox) Invalidate()        { b.rendered = nil }

func (b *toolBox) build(width int) []string {
	if width <= 0 {
		return nil
	}
	var lines []string

	// Top padding (like Box paddingY=1)
	lines = append(lines, b.bgLine("", width))

	// Header. Clamped to the row width: a renderer that ignores the width
	// budget (or an unknown tool's raw args) must not push the row past the
	// terminal edge — the terminal would clip mid-style and orphan the
	// background padding.
	lines = append(lines, b.bgLine(truncateToWidth(b.header, width-1, "…"), width))

	// Body
	if b.body != "" {
		for _, line := range strings.Split(b.body, "\n") {
			lines = append(lines, b.bgLine(line, width))
		}
	}

	// Duration (clamped like the header: the elapsed/timeout footer is one
	// row too).
	if b.duration != "" {
		lines = append(lines, b.bgLine(ansiMuted(truncateToWidth(b.duration, width-1, "…")), width))
	}

	// Bottom padding (like Box paddingY=1)
	lines = append(lines, b.bgLine("", width))

	return lines
}

func (b *toolBox) bgLine(s string, width int) string {
	return padToWidthStyled(" "+s, width, b.bgAnsi)
}

// ── Construction ──

// NewToolExecution creates a new tool execution component.
func NewToolExecution(toolName, toolArgs string) *ToolExecutionComponent {
	tc := &ToolExecutionComponent{
		toolName:  toolName,
		toolArgs:  toolArgs,
		status:    ToolPending,
		isPartial: true,
		boxDirty:  true,
		renderer:  GetToolRenderer(toolName),
		box:       &toolBox{},
		startTime: time.Now(),
	}
	tc.AddChild(tc.box)
	return tc
}

// markBoxDirty schedules a box rebuild for the next reader.
func (tc *ToolExecutionComponent) markBoxDirty() {
	tc.boxDirty = true
}

// callWidthBudget returns the display-column budget a renderer's call line
// (RenderCall result) should fit: the terminal width minus the chrome this
// widget paints around the call — status icon + space, the optional agent
// label prefix, the renderer's own short decoration (bash "$ " prompt) and
// a right-edge margin. Returns 0 when the width is unknown, which tells
// renderers to fall back to their legacy fixed budget.
func (tc *ToolExecutionComponent) callWidthBudget() int {
	if tc.renderWidth <= 0 {
		return 0
	}
	const chrome = 6 // icon + space + "$ " prompt + right-edge margin
	w := tc.renderWidth - chrome
	if tc.agentLabel != "" {
		w -= utf8.RuneCountInString(tc.agentLabel) + 2 // "[label] "
	}
	if w < minHeaderWidthBudget {
		return minHeaderWidthBudget
	}
	return w
}

// minHeaderWidthBudget floors the call-line budget on very narrow terminals:
// below it the row clips at the terminal edge, same as before width budgets.
const minHeaderWidthBudget = 24

// ensureBox runs updateBox at most once per dirty interval.
func (tc *ToolExecutionComponent) ensureBox() {
	if tc.boxDirty {
		tc.updateBox()
	}
}

// updateBox rebuilds the box header and body from current state.
func (tc *ToolExecutionComponent) updateBox() {
	tc.boxDirty = false
	defer func() {
		if r := recover(); r != nil {
			tc.boxDirty = false
			log.Printf("goa: ToolExecutionComponent.updateBox panic (tool=%s): %v\n%s", tc.toolName, r, debug.Stack())
			// Leave a minimal visible header so the widget does not vanish.
			tc.box.header = ansi.Fg(TheTheme.ColorHex("tool_running")) + "·" + " " + ansiBoldToolTitle(tc.toolName)
			tc.box.body = ""
			tc.box.duration = ""
			tc.box.bgAnsi = tc.bgANSI()
			tc.box.Invalidate()
		}
	}()

	renderer := tc.renderer
	if renderer == nil {
		renderer = tc.generic
	}

	expanded := tc.effectiveExpanded()
	previewLines := tc.effectivePreviewLines()

	ctx := RenderContext{
		Expanded:     expanded,
		IsPartial:    tc.isPartial,
		IsError:      tc.status == ToolError,
		ArgsComplete: tc.argsComplete,
		Args:         tc.args,
		PreviewLines: previewLines,
		Width:        tc.callWidthBudget(),
	}

	// Build header
	icon, iconColor := tc.statusIcon()
	call := renderer.RenderCall(tc.args, ctx)
	if call == "" {
		call = ansiBoldToolTitle(tc.toolName)
		if tc.toolArgs != "" {
			call += " " + ansiToolOutput(tc.toolArgs)
		}
	}
	if tc.agentLabel != "" {
		call = ansi.Fg(hashColor(tc.agentLabel)) + "[" + tc.agentLabel + "]" + ansi.Reset + " " + call
	}
	tc.box.header = ansi.Fg(iconColor) + icon + " " + ansi.FgReset + call

	// Build body
	tc.box.body = tc.buildBody(renderer, ctx)

	// Duration
	tc.renderDuration()

	// Background: bash/terminal renderers request the default background so
	// the output looks like raw shell output rather than a colored box.
	if dbr, ok := renderer.(interface{ DefaultBackground() bool }); ok && dbr.DefaultBackground() {
		tc.box.bgAnsi = ""
	} else {
		tc.box.bgAnsi = tc.bgANSI()
	}

	tc.box.Invalidate()
}

// bodyCacheKey captures every input buildBody's result depends on: the
// widget-state version plus the view-policy-derived expand/preview values
// (which can change globally, e.g. via Shift+Left, without a widget setter).
type bodyCacheKey struct {
	ver      uint64
	expanded bool
	preview  int
}

// invalidateBody marks the cached body stale. Called by every setter that
// changes a body input so the next buildBody recomputes.
func (tc *ToolExecutionComponent) invalidateBody() {
	tc.bodyVersion++
}

// buildBody chooses the right renderer path for the tool body, memoized on
// its inputs. When the tool has produced output, RenderResult is used. While
// arguments are still streaming, a StreamingRenderer gets its RenderPartial
// hook; otherwise the legacy RenderResult("", partial) path is used.
//
// The memoization is what lets a Running tool with large content coexist
// with the 60fps spinner/snapshot rebuilds: the body is recomputed only when
// its inputs change (new streamed content, status change, view toggle), not
// on every animation tick. Streaming content still reaches the user — each
// SetOutput/SetArgsPartial invalidates the cache, so the next build shows it.
func (tc *ToolExecutionComponent) buildBody(renderer ToolRenderer, ctx RenderContext) string {
	key := bodyCacheKey{ver: tc.bodyVersion, expanded: ctx.Expanded, preview: ctx.PreviewLines}
	if key == tc.bodyCacheAt && tc.bodyCache != "" {
		return tc.bodyCache
	}
	body := tc.computeBody(renderer, ctx)
	tc.bodyCache = body
	tc.bodyCacheAt = key
	return body
}

// computeBody is the uncached body-render path.
func (tc *ToolExecutionComponent) computeBody(renderer ToolRenderer, ctx RenderContext) string {
	if tc.output != "" {
		return renderer.RenderResult(tc.output, ctx)
	}
	if !tc.isPartial {
		return ""
	}
	if sr, ok := renderer.(StreamingRenderer); ok {
		return sr.RenderPartial(tc.args, ctx)
	}
	return renderer.RenderResult("", ctx)
}

// renderDuration computes the duration string based on current status and
// elapsed time. It keeps the mutable duration state out of updateBox so the
// latter stays within the complexity budget. The stored value is the full
// display line ("elapsed X.XXs" or "Took X.XXs"); the box builder uses it
// directly. Durations of 0.01s or less are hidden to avoid noisy flicker for
// instantaneous tools.
//
// Pending splits in two (Bug W): args still streaming shows the
// stream age ("elapsed"), but a finalized call QUEUED behind the scheduler
// shows "waiting Ns…" — the elapsed clock must measure execution only and
// starts at the Running transition (true execution start).
func (tc *ToolExecutionComponent) renderDuration() {
	const minDuration = 10 * time.Millisecond // 0.01s
	switch tc.status {
	case ToolSuccess, ToolError:
		elapsed := time.Since(tc.startTime)
		if elapsed <= minDuration {
			tc.box.duration = ""
			return
		}
		// Cache the final duration so repeated renders stay stable once the
		// tool has finished.
		if tc.duration == "" {
			tc.duration = formatDuration(elapsed)
		}
		tc.box.duration = "Took " + tc.duration
	case ToolRunning:
		elapsed := time.Since(tc.startTime)
		if elapsed <= minDuration {
			tc.box.duration = ""
			return
		}
		tc.box.duration = tc.timeoutPrefix() + "elapsed " + formatDuration(elapsed) + tc.progressSuffix()
	case ToolPending:
		if tc.argsComplete {
			// Queued: the waiting clock runs from args completion, not from
			// widget creation (streaming time is not queue wait).
			wait := time.Since(tc.waitStart)
			if tc.waitStart.IsZero() || wait <= minDuration {
				tc.box.duration = ""
				return
			}
			tc.box.duration = "waiting " + formatDuration(wait) + "…"
			return
		}
		elapsed := time.Since(tc.startTime)
		if elapsed <= minDuration {
			tc.box.duration = ""
			return
		}
		tc.box.duration = "elapsed " + formatDuration(elapsed) + tc.progressSuffix()
	default:
		tc.box.duration = tc.duration
	}
}

// progressSuffix returns the live-progress segment appended to the duration
// line while a tool is running: " · 1.2 KB · 84 lines". Returns "" when no
// output has been produced yet so the footer stays clean for fast tools.
func (tc *ToolExecutionComponent) progressSuffix() string {
	if tc.outputBytes == 0 {
		return ""
	}
	return " · " + formatByteSize(tc.outputBytes) + " · " + formatLineCount(tc.outputLines)
}

// timeoutPrefix renders the call's execution timeout for the live elapsed
// line: "timeout 60s - " (user-specified format, matching the "s" unit of
// elapsed). The timeout value comes from the renderer (CallTimer), which owns
// the tool-specific argument name and default; "" when the tool's renderer
// reports none.
func (tc *ToolExecutionComponent) timeoutPrefix() string {
	ct, ok := tc.renderer.(CallTimer)
	if !ok {
		return ""
	}
	if n := ct.CallTimeout(tc.args); n > 0 {
		return fmt.Sprintf("timeout %ds - ", n)
	}
	return ""
}

// CompletionEcho returns the compact ONE-LINE summary the app appends to the
// conversation when this widget finished while fully scrolled into terminal
// scrollback (its ✓/✗ transition would otherwise be invisible — the
// compositor never repaints committed rows).
//
// The echo must ATTRIBUTE the completion, not replay it: it mirrors the
// widget's own final header (status icon + agent label + call identity) plus
// the timing/output stats, and — when the renderer implements
// ResultSummarizer — its self-contained one-line outcome. It never contains
// raw output lines or "… N earlier lines (shift+← to expand)" hints: those
// duplicate content that may still be visible elsewhere on screen and read
// as rendering corruption (the reported "offscreen tool results rendered on
// screen" bug).
func (tc *ToolExecutionComponent) CompletionEcho() string {
	tc.ensureBox()
	parts := []string{ansi.Strip(tc.box.header)}
	if s := tc.resultSummaryLine(); s != "" {
		parts = append(parts, s)
	}
	// Final timing + output size ("Took 2.5s · 1.3 KB · 14 lines"): the
	// stats the running widget's duration line carried, kept on the echo so
	// the completion conveys the result's magnitude without its content.
	if d := ansi.Strip(tc.box.duration); d != "" {
		parts = append(parts, d+tc.progressSuffix())
	} else if suffix := tc.progressSuffix(); suffix != "" {
		// Sub-10ms tool with output: no "Took" line, but the size still
		// attributes the result. Drop the leading " · " separator.
		parts = append(parts, strings.TrimPrefix(suffix, " · "))
	}
	return strings.Join(parts, " — ")
}

// resultSummaryLine returns the renderer's one-line outcome summary when the
// tool's renderer implements ResultSummarizer (e.g. goal's "Cancelled
// minty.puma: G05 — …"); "" otherwise. ANSI-stripped and single-line by
// construction (the interface contract).
func (tc *ToolExecutionComponent) resultSummaryLine() string {
	rs, ok := tc.renderer.(ResultSummarizer)
	if !ok || tc.output == "" {
		return ""
	}
	ctx := RenderContext{
		IsError:      tc.status == ToolError,
		ArgsComplete: tc.argsComplete,
		Args:         tc.args,
	}
	line, _, _ := strings.Cut(rs.SummarizeResult(tc.output, ctx), "\n")
	return strings.TrimSpace(ansi.Strip(line))
}

// formatByteSize returns a human-readable byte count (e.g. "1.2 KB").
func formatByteSize(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

// formatLineCount returns a human-readable line count (e.g. "84 lines").
func formatLineCount(n int) string {
	if n == 1 {
		return "1 line"
	}
	return fmt.Sprintf("%d lines", n)
}

// ── Setters ──

// SetExpanded toggles between preview and full output.
func (tc *ToolExecutionComponent) SetExpanded(expanded bool) {
	tc.expanded = expanded
	tc.invalidateBody()
	tc.markBoxDirty()
	tc.Invalidate()
}

// setExpandedExplicit records a user-initiated toggle (Enter/Shift+Left on the
// focused block): the choice becomes an explicit override that wins over the
// global view policy until ClearExplicitExpand is called (e.g. by the global
// Shift+Left toggle-all).
//
// A widget whose rows are committed to terminal scrollback can never be
// repainted, so expanding/collapsing it would silently corrupt the layout
// (its new line count shifts every later entry's repaint geometry). When the
// view policy's ScrollbackGuard reports the widget scrolled off, the toggle
// is a no-op and the user gets a one-line notice instead.
func (tc *ToolExecutionComponent) setExpandedExplicit(expanded bool) {
	if g, ok := tc.viewPolicy.(ScrollbackGuard); ok && g.IsScrolledOff(tc) {
		g.FlashNotice("⚡ That tool block has scrolled off-screen and can’t be expanded — scroll up to view it.")
		return
	}
	tc.expandedSet = true
	tc.SetExpanded(expanded)
}

// ClearExplicitExpand drops the per-widget override so the widget follows the
// global view policy again. Called by the global toggle-all so a fresh Shift+Left
// flips every block uniformly regardless of earlier per-widget toggles.
func (tc *ToolExecutionComponent) ClearExplicitExpand() {
	tc.expandedSet = false
}

// SetToolArgs sets the formatted arguments string.
func (tc *ToolExecutionComponent) SetToolArgs(args string) {
	if tc.toolArgs == args {
		return
	}
	tc.toolArgs = args
	tc.markBoxDirty()
	tc.Invalidate()
}

// SetArgsComplete marks the tool call arguments as fully received.
// This triggers the renderer to show the final header (no longer streaming)
// and starts the "waiting" clock shown while the call queues behind the
// scheduler (Bug W).
func (tc *ToolExecutionComponent) SetArgsComplete() {
	if tc.argsComplete {
		return
	}
	tc.markArgsComplete()
	tc.invalidateBody()
	tc.markBoxDirty()
	tc.Invalidate()
}

// markArgsComplete centralizes the args-complete transition: it stamps the
// waiting clock exactly once. All paths that conclude args are complete must
// go through it (SetArgsComplete, SetArgsJSON, AddToolExecution) — a direct
// field assignment would leave waitStart zero and the "waiting Ns…" display
// would count argument-streaming time as queue wait.
