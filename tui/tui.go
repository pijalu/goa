// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// CURSOR_MARKER is a zero-width escape sequence emitted by focused components.
const CURSOR_MARKER = "\x1b_pi:c\x07"

// SEGMENT_RESET resets all SGR attributes and closes any open OSC 8 hyperlink.
const SEGMENT_RESET = "\x1b[0m\x1b]8;;\x07"

// recoverToLog recovers from panics in TUI loops and logs the stack to stderr
// so a single malformed component or callback cannot kill the whole session.
func recoverToLog(where string) {
	if r := recover(); r != nil {
		fmt.Fprintf(os.Stderr, "goa: panic recovered in %s: %v\n", where, r)
	}
}

// OverlayOptions define positioning and sizing for overlay components.
type OverlayOptions struct {
	Width        int  // overlay width (0 = auto)
	Height       int  // overlay height (0 = auto)
	Center       bool // center in terminal
	BottomOffset int  // offset from bottom (0 = at bottom)
	CaptureInput bool // if true, overlay receives keyboard input
}

// OverlayHandle controls a shown overlay.
type OverlayHandle struct {
	Hide func()
	// SetCaptureInput enables or disables input capture for this overlay.
	// When capture is disabled, input is routed to the previously-focused
	// component while the overlay remains visible.
	SetCaptureInput func(capture bool)
	// IsVisible reports whether the overlay is still on screen. Hosts should
	// consult this after invoking a callback that may have closed the overlay
	// (e.g. a confirm that submits and dismisses the review pager) before
	// restoring capture/title — otherwise input gets routed to a hidden
	// component and the app appears frozen.
	IsVisible func() bool
}

// TUI is the main terminal UI engine with component tree, differential rendering,
// input routing, and overlay system. The architecture: content is
// written sequentially into the terminal's scrollback via \r\n newlines,
// so the terminal's native scrollbar works for history navigation.
type TUI struct {
	children []Component
	terminal Terminal

	// compositor owns ALL terminal-protocol state and output. The TUI never
	// touches escape sequences, cursor math, or the diff baseline directly —
	// it assembles a protocol-free Scene (layers + cursor) and hands it to the
	// compositor owns terminal-protocol output; TUI never touches escapes directly.
	compositor *Compositor

	// termW/termH are an atomic size cache published at the end of each render
	// so cross-goroutine readers (e.g. Editor.pageScroll on the input
	// goroutine) observe the size without taking mu (which would self-deadlock
	// because TerminalRows is also called from inside render).
	termW     atomic.Int64
	termH     atomic.Int64
	stopped   atomic.Bool
	closeDone sync.Once
	stopOnce  sync.Once // guards the full synchronous shutdown sequence
	started   atomic.Bool

	// replaySuppressed pauses frame rendering while a scrollback ReplayRunner
	// owns the terminal (plan T3). Written by the command loop inside the
	// switch Apply, read by the render loop.
	replaySuppressed atomic.Bool

	// batchFrameMode selects how the render loop paints during a session
	// restore/fork batch: normal frames, non-scrolling preview frames while
	// chunks apply, or bounded scrollback drain slices once the batch lands.
	batchFrameMode atomic.Int32

	focus *FocusStack
	// overlayMu guards overlayStack: mutation happens on the commandLoop
	// (or inline via Apply pre-RunLoops), while buildOverlayLayers reads it
	// from the render path; the two can overlap when Apply runs inline.
	overlayMu    sync.RWMutex
	overlayStack []*overlayEntry

	// activeSelector is the selector overlay currently on screen (nil when
	// none), tracked so hosts can update its items in place — toggle menus
	// flip a value without rebuilding the overlay (B56). Guarded by
	// overlayMu; mutated only on the commandLoop.
	activeSelector *Selector

	// Actor model: the commandLoop is the SOLE owner
	// of mutable state; renderLoop is the SOLE terminal outputter; they
	// communicate via the immutable Scene snapshot on snapReq/`latest`. When the
	// loops are not running (tests, pre-RunLoops), Apply runs inline so tests
	// stay single-goroutine and need no locks.
	cmds          chan func()        // commandLoop inbox
	snapReq       chan chan<- *Scene // renderLoop requests a snapshot from commandLoop
	loopsRunning  atomic.Bool
	loopGoroutine atomic.Uint64 // commandLoop's goroutine ID; lets ApplySync detect re-entrancy

	// Priority input inbox: terminal input callbacks enqueue here instead of
	// the bounded command FIFO so a full t.cmds never blocks the terminal
	// reader, and commandLoop drains queued keys before non-input commands.
	inputMu    sync.Mutex
	inputQueue []func()
	inputWake  chan struct{}

	// renderDirty is set by mutations and consumed by the fixed frame ticker.
	// Keeping this as a flag (rather than rendering directly from each delta)
	// coalesces bursts into one frame while retaining bounded ticker latency.
	renderDirty atomic.Bool

	// Async render scheduling
	done chan struct{}

	// keyLog is the optional asynchronous keystroke tracer. It is nil unless
	// explicitly enabled via config (logging.trace_keys / GOA_LOGGING_TRACEKEYS)
	// or the --debug-keys flag.
	keyLog *keyLogger

	// OnDeleteLast is called when Ctrl+Backspace is pressed.
	// Used to delete the last completed chat message.
	OnDeleteLast func()

	// OnToggleGoalBubble is called by the shared Shift+Left collapse/expand key.
	OnToggleGoalBubble func()

	// OnEditSteering is called when the steering-edit key (Alt+E) is pressed.
	// The host moves any pending steering message back into the input line
	// for editing and empties the steering queue.
	OnEditSteering func()

	// OnCycleThinkingLevel is called when Alt+T is pressed (moved off
	// Shift+Tab, which now cycles multi-agent tabs).
	OnCycleThinkingLevel func()

	// OnChangeMode is called when the major-mode cycle key is pressed.
	OnChangeMode func()

	// OnOpenModeSelector is called when the mode-selector key is pressed.
	OnOpenModeSelector func()

	// OnCycleAutonomy is called when the autonomy-cycle key is pressed.
	OnCycleAutonomy func()

	// OnChangeModel is called when the model-change key is pressed.
	OnChangeModel func()

	// OnToggleThinkingBlocks is called when the thinking-blocks toggle key is pressed.
	OnToggleThinkingBlocks func()

	// OnOpenAgentTabs opens the tab picker overlay for the persistent multi-agent
	// run view (Ctrl+x). The picker lists tabs as a numbered menu supporting
	// number-jump, arrows, enter, esc. The key is a layout-independent control
	// char (safe under goa's raw terminal) and the callback name is source-
	// agnostic so pipeline/swarm reuse it later.
	OnOpenAgentTabs func()

	// OnAgentTabNext / OnAgentTabPrev cycle the multi-agent tab strip
	// forward/back (Alt+] / Alt+[). The names are deliberately source-
	// agnostic — they describe the TAB action, not any one agent-view
	// implementation — so other tabbed surfaces can bind the same mechanism.
	OnAgentTabNext func()
	OnAgentTabPrev func()

	// OnAgentTabDigit jumps to the zero-based tab index (Alt+1..Alt+9).
	OnAgentTabDigit func(index int)

	// OnCancelInputRequest is called when Ctrl+C is pressed while the editor
	// is empty and a main-input request is active. It lets the host cancel
	// the pending prompt instead of quitting. If it returns true, the quit is
	// suppressed.
	OnCancelInputRequest func() bool

	// OnStopRequest, when set, owns what the interactive quit key (Ctrl+C on
	// an empty editor) does. The interactive TUI leaves it nil and quit stays
	// quit; a host whose lifetime is not the terminal's — `goa server`,
	// stopped from its own console — installs a hook so the session's
	// interrupt key can never take the process down. Ctrl+D is not hooked:
	// EOF means "stop the session" everywhere, by the owner's request.
	OnStopRequest func()

	// pluginHotkeys holds JS-plugin-registered keyboard shortcuts, checked
	// after built-in appShortcuts. Guarded by pluginHotkeysMu because plugins
	// register from the plugin runner goroutine while the TUI reads on the
	// input loop.
	pluginHotkeys   []pluginHotkey
	pluginHotkeysMu sync.RWMutex
}

type overlayEntry struct {
	comp    Component
	opts    OverlayOptions
	visible atomic.Bool
}

// NewTUI creates a TUI engine with a Compositor bound to the terminal.
func NewTUI(term Terminal) *TUI {
	return &TUI{
		terminal:   term,
		compositor: NewCompositor(term),
		done:       make(chan struct{}),
	}
}

// SetTitle sets the terminal window title via the Terminal interface.
func (t *TUI) SetTitle(title string) {
	t.terminal.SetTitle(title)
}

// AddChild adds a component to the tree.
func (t *TUI) AddChild(c Component) { t.children = append(t.children, c) }

// ReplaceChild swaps old for new at the SAME position in the component tree,
// keeping the stacked layout (header → transcript → … → input → footer)
// stable across a view switch. It returns false when old is not a child.
// Command-loop only: like AddChild, the children slice is owned by the
// commandLoop; callers route the swap through Apply.
func (t *TUI) ReplaceChild(old, new Component) bool {
	for i, ch := range t.children {
		if ch == old {
			t.children[i] = new
			return true
		}
	}
	return false
}

// SetFocus sets the focused component via the FocusStack, unfocusing every
// other component so at most one component reports Focused() == true.
func (t *TUI) SetFocus(c Component) {
	t.ApplySync(func() {
		if c == nil {
			return
		}
		if t.focus == nil {
			t.focus = NewFocusStack(c)
		} else {
			t.focus.Push(c)
		}
		t.syncFocus()
	})
}

// Focused returns the component that currently receives input (FocusStack top).
func (t *TUI) Focused() Component {
	if t.focus == nil {
		return nil
	}
	return t.focus.Top()
}

// TerminalRows returns the current terminal height in rows.
// Safe to call from any goroutine. Reads an atomic snapshot of the size
// published by the render loop; never takes mu to avoid self-deadlock.
func (t *TUI) TerminalRows() int {
	if h := t.termH.Load(); h > 0 {
		return int(h)
	}
	_, h := t.compositor.PrevSize()
	return h
}

// TerminalCols returns the current terminal width in columns.
func (t *TUI) TerminalCols() int {
	if w := t.termW.Load(); w > 0 {
		return int(w)
	}
	w, _ := t.compositor.PrevSize()
	return w
}

// publishSize caches the rendered size in the atomic fields so cross-goroutine
// readers (TerminalRows/TerminalCols) see a consistent value without taking
// mu. Caller must hold mu.
func (t *TUI) publishSize(w, h int) {
	t.termW.Store(int64(w))
	t.termH.Store(int64(h))
}

// Buffer returns a copy of the previous frame's composed canvas.
func (t *TUI) Buffer() []string {
	return t.compositor.Buffer()
}

// AgentFrame returns a structured, ANSI-free view of the current screen for
// AI tooling (AgentView). It is computed
// from the same Scene the Compositor renders, so agent and terminal agree.
//
// The scene is built on the commandLoop (via ApplySync) so component state is
// read by the sole owner — no locking, consistent with the Actor model.
// FullRedrawCount exposes the compositor's count of full-screen redraws,
// for diagnostics/tests asserting that streaming/edits do not trigger
// excessive full wipes (Bug 2).
func (t *TUI) FullRedrawCount() int {
	return t.compositor.FullRedrawCount()
}

// SetRenderTrace enables per-frame compositor tracing to path (JSONL). It is
// the entry point for config Logging.render_trace / --render-log /
// GOA_LOGGING_RENDER_TRACE, exposing byte-level rendering diagnosis from the
// CLI. The filmstrip/AgentFrame cannot see compositor-emission bugs by
// design; this trace can.
func (t *TUI) SetRenderTrace(path string) error {
	return t.compositor.EnableRenderTrace(path)
}

func (t *TUI) AgentFrame() AgentFrame {
	var frame AgentFrame
	t.ApplySync(func() {
		_, h := t.terminal.Size()
		// buildSnapshot (not buildScene) so the frame carries the same geometry
		// stamps a real frame does — notably the scrollback watermark, which the
		// paint path clamps the viewport top to. A fresh buildScene here would
		// label rows against a top the terminal never shows.
		frame = t.buildSnapshot().AgentFrame(h)
	})
	return frame
}

// VisibleText returns the current visible screen as a single ANSI-free string
// in reading order (top-to-bottom), with the cursor marker shown as '▏'. This
// is the most convenient "screenshot to text" entry point for AI agent tooling
// that needs to see what the TUI currently shows without parsing escape codes.
func (t *TUI) VisibleText() string {
	frame := t.AgentFrame()
	var b strings.Builder
	for _, line := range frame.Visible {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// ShowOverlay shows a modal component on top of the content. When CaptureInput
// is set, the overlay is pushed onto the FocusStack so it receives input until
// hidden; hiding pops it and restores the previous focus exactly.
//
// The overlay registration runs on the commandLoop via ApplySync (the loop is
// the sole state owner). The returned OverlayHandle is valid once ShowOverlay
// returns. Its Hide/SetCaptureInput closures likewise route through Apply, so
// they are safe to call from any goroutine.
func (t *TUI) ShowOverlay(comp Component, opts OverlayOptions) *OverlayHandle {
	entry := &overlayEntry{comp: comp, opts: opts}
	t.ApplySync(func() { t.addOverlayLocked(entry, comp, opts) })
	return &OverlayHandle{
		Hide: func() {
			entry.visible.Store(false)
			t.Apply(func() { t.hideOverlay(entry) })
		},
		SetCaptureInput: func(capture bool) {
			if !entry.visible.Load() {
				return
			}
			t.Apply(func() { t.setOverlayCapture(entry, comp, capture) })
		},
		IsVisible: func() bool { return entry.visible.Load() },
	}
}

// addOverlayLocked appends an overlay entry and (optionally) pushes it onto
// the FocusStack. Runs on the commandLoop; the "Locked" suffix denotes
// loop-ownership, not a mutex.
func (t *TUI) addOverlayLocked(entry *overlayEntry, comp Component, opts OverlayOptions) {
	entry.visible.Store(true)
	t.overlayMu.Lock()
	t.overlayStack = append(t.overlayStack, entry)
	if sel, ok := comp.(*Selector); ok {
		t.activeSelector = sel
	}
	t.overlayMu.Unlock()
	if opts.CaptureInput {
		if t.focus == nil {
			t.focus = NewFocusStack(comp)
		} else {
			t.focus.Push(comp)
		}
	}
	t.syncFocus()
	t.RequestRender()
}

// hideOverlay removes an overlay entry (no-op if already removed) and restores
// focus coherently. Runs on the commandLoop (sole state owner).
func (t *TUI) hideOverlay(entry *overlayEntry) {
	t.overlayMu.Lock()
	idx := -1
	for i, e := range t.overlayStack {
		if e == entry {
			idx = i
			break
		}
	}
	if idx == -1 {
		t.overlayMu.Unlock()
		return
	}
	t.overlayStack = append(t.overlayStack[:idx], t.overlayStack[idx+1:]...)
	if sel, ok := entry.comp.(*Selector); ok && t.activeSelector == sel {
		t.activeSelector = topOpenSelector(t.overlayStack)
	}
	t.overlayMu.Unlock()

	entry.visible.Store(false)
	if f, ok := entry.comp.(Focusable); ok {
		f.SetFocused(false)
	}
	if t.focus != nil {
		t.focus.Pop(entry.comp)
	}
	if sel, ok := entry.comp.(*Selector); ok {
		sel.markClosed()
	}
	t.syncFocus()
	t.RequestRender()
}

// topOpenSelector returns the topmost selector still on the overlay stack.
// Caller must hold overlayMu (read or write).
func topOpenSelector(stack []*overlayEntry) *Selector {
	for i := len(stack) - 1; i >= 0; i-- {
		if s, ok := stack[i].comp.(*Selector); ok && !s.IsClosed() {
			return s
		}
	}
	return nil
}

// syncFocus applies the single-focused-component invariant from FocusStack.Top.
// Runs on the commandLoop; never calls component methods under overlayMu.
func (t *TUI) syncFocus() {
	var top Component
	comps := make([]Component, 0, 8)
	if t.focus != nil {
		top = t.focus.Top()
		comps = append(comps, t.focus.stack...)
	}
	t.overlayMu.RLock()
	for _, e := range t.overlayStack {
		comps = append(comps, e.comp)
	}
	t.overlayMu.RUnlock()
	if f, ok := top.(Focusable); ok && top != nil {
		f.SetFocused(true)
	}
	for _, c := range comps {
		if c == nil || c == top {
			continue
		}
		if f, ok := c.(Focusable); ok {
			f.SetFocused(false)
		}
	}
}

// setOverlayCapture toggles input capture for an overlay, pushing/popping it
// on the FocusStack accordingly. Runs on the commandLoop (sole state owner).
func (t *TUI) setOverlayCapture(entry *overlayEntry, comp Component, capture bool) {
	t.overlayMu.Lock()
	present := false
	for _, e := range t.overlayStack {
		if e == entry {
			present = true
			break
		}
	}
	if !present {
		t.overlayMu.Unlock()
		return
	}
	entry.opts.CaptureInput = capture
	t.overlayMu.Unlock()

	if capture {
		if t.focus == nil {
			t.focus = NewFocusStack(comp)
		} else {
			t.focus.Push(comp)
		}
	} else if t.focus != nil {
		t.focus.Pop(comp)
	}
	t.syncFocus()
	t.RequestRender()
}

// HideAllOverlaysSync hides every overlay on the stack and blocks until all
// hides (focus restoration, selector close latches) have run on commandLoop.
func (t *TUI) HideAllOverlaysSync() {
	t.ApplySync(func() { t.hideOverlaysMatching(func(OverlayOptions) bool { return true }) })
}

// HideCapturingOverlaysSync hides only input-capturing overlays, preserving
// non-capturing overlays such as a released review pager.
func (t *TUI) HideCapturingOverlaysSync() {
	t.ApplySync(func() {
		t.hideOverlaysMatching(func(o OverlayOptions) bool { return o.CaptureInput })
	})
}

func (t *TUI) hideOverlaysMatching(match func(OverlayOptions) bool) {
	t.overlayMu.RLock()
	snap := append([]*overlayEntry(nil), t.overlayStack...)
	t.overlayMu.RUnlock()
	for i := len(snap) - 1; i >= 0; i-- {
		t.overlayMu.RLock()
		opts := snap[i].opts
		t.overlayMu.RUnlock()
		if match(opts) {
			t.hideOverlay(snap[i])
		}
	}
	t.syncFocus()
}

// Start enters raw mode, sizes the terminal, and renders the first frame.
// It does NOT launch the command/render loops — call RunLoops() for that
// (production). Tests call Start() only, so they stay single-goroutine and
// can mutate components directly without locks (single-ownership via commandLoop).
func (t *TUI) Start() error {
	t.done = make(chan struct{})
	t.started.Store(true)

	t.terminal.Start(func(data string) { t.enqueueInput(func() { t.handleKey(data) }) }, func() { t.RequestRender() })
	t.terminal.HideCursor()

	w, h := t.terminal.Size()
	t.termW.Store(int64(w))
	t.termH.Store(int64(h))

	// Off-screen tool boundary resyncs (bugs.md §2): route the viewport's
	// requests to the compositor's one-time scrollback resync. Installed
	// before the loops run so the callback is never raced.
	if cv := t.findChatViewport(); cv != nil {
		cv.SetScrollbackResyncRequest(t.compositor.RequestScrollbackResync)
		cv.onTrimCommittedRows = t.compositor.DropCommittedRows
	}

	// Full screen clear then render first content (inline; loops not running).
	t.compositor.InitialClear()
	return nil
}

// RunLoops launches the commandLoop (sole state owner) and renderLoop (sole
// terminal outputter) — the Actor model. Production calls this after Start();
// tests do not, keeping them single-goroutine. After RunLoops, ALL state
// mutations must go through Apply.
//
// Channel initialization happens BEFORE loopsRunning is set to true. This
// ordering is critical: Apply checks loopsRunning to decide whether to send
// on t.cmds or run inline. If loopsRunning were set first (as a naive Swap
// would do), Apply could observe loopsRunning=true while t.cmds is still nil,
// sending on a nil channel and blocking forever. By creating the channels
// first and using CompareAndSwap, the happens-before chain guarantees Apply
// always sees a fully-initialized engine when it observes loopsRunning=true.
func (t *TUI) RunLoops() {
	if t.loopsRunning.Load() {
		return // already running
	}
	t.cmds = make(chan func(), 256)
	t.snapReq = make(chan chan<- *Scene)
	t.inputMu.Lock()
	if t.inputWake == nil {
		t.inputWake = make(chan struct{}, 1)
	}
	t.inputMu.Unlock()

	if !t.loopsRunning.CompareAndSwap(false, true) {
		return // another caller won the race
	}
	go t.commandLoop()
	go t.renderLoop()
	go t.listenResize()
}

// LoopsRunning reports whether the Actor-model command/render loops are active.
// Components that schedule asynchronous work on the commandLoop can use this
// to avoid creating goroutines that would run inline (and race) in the
// single-goroutine test mode.
func (t *TUI) LoopsRunning() bool { return t.loopsRunning.Load() }

// commandLoop is the SOLE goroutine that mutates component state. It processes
// Commands from cmds and builds Scene snapshots on demand for the renderLoop.
// Single ownership is what lets components drop their mutexes.
func (t *TUI) commandLoop() {
	t.loopGoroutine.Store(goroutineID())
	for {
		if t.runPriorityInputs() {
			continue
		}
		select {
		case <-t.inputWakeCh():
			continue
		case cmd := <-t.cmds:
			t.applyCommand(cmd)
		case reply := <-t.snapReq:
			func() {
				defer recoverToLog("snapshot")
				reply <- t.buildSnapshot()
			}()
		case <-t.done:
			return
		}
	}
}

// enqueueInput delivers terminal key input to commandLoop without blocking on
// the bounded t.cmds channel. Input queued here preempts non-input commands
// already waiting in t.cmds while preserving FIFO order among keys.
func (t *TUI) enqueueInput(cmd func()) {
	if !t.loopsRunning.Load() || t.loopGoroutine.Load() == goroutineID() {
		t.applyCommand(cmd)
		return
	}
	t.inputMu.Lock()
	if t.inputWake == nil {
		t.inputWake = make(chan struct{}, 1)
	}
	wake := t.inputWake
	t.inputQueue = append(t.inputQueue, cmd)
	t.inputMu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
	}
}

func (t *TUI) inputWakeCh() chan struct{} {
	t.inputMu.Lock()
	defer t.inputMu.Unlock()
	if t.inputWake == nil {
		t.inputWake = make(chan struct{}, 1)
	}
	return t.inputWake
}

// runPriorityInputs runs one batch of pending terminal input on commandLoop.
// Reports whether any input ran (caller re-checks input before t.cmds).
func (t *TUI) runPriorityInputs() bool {
	t.inputMu.Lock()
	if len(t.inputQueue) == 0 {
		t.inputMu.Unlock()
		return false
	}
	batch := t.inputQueue
	t.inputQueue = nil
	t.inputMu.Unlock()
	for _, cmd := range batch {
		t.applyCommand(cmd)
	}
	return true
}

// applyCommand runs one command on the commandLoop. It takes NO lock: the
// commandLoop is the sole owner of mutable TUI state, so command dispatch
// itself needs no synchronization (serialized by the commandLoop). Commands run
// to completion before the next command begins.
func (t *TUI) applyCommand(cmd func()) {
	defer recoverToLog("command")
	cmd()
	t.RequestRender()
}

// renderLoop is the SOLE terminal outputter. State changes set renderDirty;
// this fixed ticker is the only path that renders streaming deltas. At 30fps,
// several deltas arriving between ticks coalesce into one frame and each delta
// waits no longer than one frame interval in the normal case.
//
// When at least one tool widget is running, a 100ms periodic ticker fires
// alongside the frame ticker so elapsed-time displays update even without
// streaming events (B002).
func (t *TUI) renderLoop() {
	live := newLiveRenderTicker()
	frame := time.NewTicker(frameInterval)
	defer frame.Stop()
	defer live.stop()

	for {
		select {
		case <-frame.C:
			if t.stopped.Load() {
				return
			}
			if t.renderDirty.Swap(false) {
				t.renderOneFrame()
				live.sync(t.needsLiveTicks())
			}
		case <-live.tick:
			if t.handleLiveTick(live) {
				return
			}
		case <-t.done:
			return
		}
	}
}

// handleLiveTick refreshes running tool widgets on the 100ms live ticker.
// Returns true when the loop should exit (TUI stopped). Extracted from
// renderLoop to keep its complexity within budget.
func (t *TUI) handleLiveTick(live *liveRenderTicker) bool {
	if t.stopped.Load() {
		return true
	}
	if !t.needsLiveTicks() {
		live.stop()
		return false
	}
	t.invalidateLiveComponents()
	t.renderOneFrame()
	return false
}

// needsLiveTicks reports whether any consumer of the 100ms ticker is active:
// the chat viewport's running tool widgets, or a chrome child that animates on
// its own clock (see Animating).
func (t *TUI) needsLiveTicks() bool {
	if cv := t.findChatViewport(); cv != nil && cv.HasRunningToolWidgets() {
		return true
	}
	for _, c := range t.children {
		if a, ok := c.(Animating); ok && a.Animating() {
			return true
		}
	}
	return false
}

// invalidateLiveComponents drops the cached state of every live consumer before
// the frame, so their Render recomputes against the current time.
func (t *TUI) invalidateLiveComponents() {
	if cv := t.findChatViewport(); cv != nil {
		cv.InvalidateRunningToolWidgets()
	}
	for _, c := range t.children {
		if a, ok := c.(Animating); ok && a.Animating() {
			c.Invalidate()
		}
	}
}

// renderOneFrame requests a snapshot from the commandLoop and hands it to
// the compositor. Extracted from renderLoop to keep complexity in budget.
func (t *TUI) renderOneFrame() {
	if t.replaySuppressed.Load() {
		return // ReplayRunner owns the terminal; frames resume on replay end (T3)
	}
	switch t.batchFrameMode.Load() {
	case batchModeDrain:
		t.renderBatchDrainLoop()
		return
	case batchModePreview:
		t.renderBatchPreviewFrame()
		return
	}
	reply := make(chan *Scene, 1)
	t.snapReq <- reply
	scene := <-reply
	t.observeScene(scene)
	func() {
		defer recoverToLog("render")
		t.compositor.Render(scene)
		t.publishScrollWatermark()
		// A collapsed window (the canvas shrank below its scrollback watermark)
		// is painted as-is on its first frame and re-synced only once the same
		// canvas repeats. Frames are otherwise produced on mutation, so an app
		// that goes idle right after the shrink would never take that second
		// frame and the blank block below the content would survive until a
		// resize. Ask for it here (bounded: recovery ends the episode and
		// clears the flag).
		if t.compositor.RecoveryPending() {
			t.RequestRender()
		}
	}()
}

const frameInterval = 33 * time.Millisecond

// liveRenderTicker manages a 100ms periodic ticker that fires when running
// tool widgets need their elapsed-time display refreshed.
type liveRenderTicker struct {
	ticker *time.Ticker
	tick   <-chan time.Time
}

func newLiveRenderTicker() *liveRenderTicker { return &liveRenderTicker{} }

// sync starts the ticker while any live consumer needs periodic frames, stops
// it otherwise.
func (l *liveRenderTicker) sync(needed bool) {
	if needed {
		l.start()
	} else {
		l.stop()
	}
}

func (l *liveRenderTicker) start() {
	if l.ticker == nil {
		l.ticker = time.NewTicker(100 * time.Millisecond)
		l.tick = l.ticker.C
	}
}

func (l *liveRenderTicker) stop() {
	if l.ticker != nil {
		l.ticker.Stop()
		l.ticker = nil
		l.tick = nil
	}
}

// buildSnapshot builds a Scene from the current component state. Runs on the
// commandLoop (sole state owner), so it takes no lock — every mutation and
// every read of component state is serialized by the loop.
func (t *TUI) buildSnapshot() *Scene {
	w, h := t.terminal.Size()
	scene := t.buildScene(w, h)
	t.publishSize(scene.TerminalW, scene.TerminalH)
	// Stamp the clear generation so the compositor can drop this snapshot if a
	// Clear() (e.g. /new) lands before it is rendered (the stale-scene race).
	scene.ClearGen = t.compositor.ClearGen()
	// Stamp the scrollback watermark so compose clamps the window top exactly
	// like the paint path (Compositor.windowTop). Overlay placement (the
	// autocomplete popup) shares that geometry: without it the popup is placed
	// against the unclamped bottom-anchored top and lands on canvas rows the
	// painter renders as chrome when a shrink lifted the clamp.
	scene.ScrollTop = t.compositor.ScrollWatermark()
	// Extract the cursor AFTER ScrollTop is stamped so overlay cursor rows
	// use the same watermark-clamped viewportStart that compose will use.
	extractCursorMarker(scene)
	// Stamp the chat viewport's mutation generation so the compositor can
	// detect when the conversation has settled (no mutation since the last
	// frame) and re-sync a deferred scrollback exactly once.
	if cv := t.findChatViewport(); cv != nil {
		scene.MutationGen = uint64(cv.Generation())
	}
	return scene
}

// Apply submits a Command to the commandLoop. When the loops are not running
// (tests / pre-RunLoops) it runs inline, keeping tests single-goroutine. All
// production state mutations MUST go through Apply so the commandLoop stays
// the sole owner (commandLoop).
func (t *TUI) Apply(cmd func()) {
	if !t.loopsRunning.Load() {
		cmd()
		return
	}
	// Re-entrancy: running from commandLoop must execute inline — enqueuing
	// self-deadlocks on a full inbox and inverts FIFO order behind queued keys.
	if t.loopGoroutine.Load() == goroutineID() {
		cmd()
		return
	}
	t.cmds <- cmd
}

// ApplySync submits a Command to the commandLoop and blocks until the loop has
// run it. Use it for the rare host call that must observe the effect before
// returning (e.g. ShowOverlay, which hands back an OverlayHandle whose Hide
// closure is only valid once the overlay is registered on the loop).
//
// Re-entrancy: if ApplySync is invoked from the commandLoop itself (a Command
// that triggers an overlay, such as a shortcut callback calling ShowSelector),
// enqueuing would self-deadlock. The loopGoroutine guard detects this and runs
// the Command inline on the loop — preserving single-ownership without
// deadlock.
func (t *TUI) ApplySync(cmd func()) {
	if !t.loopsRunning.Load() {
		cmd()
		return
	}
	if t.loopGoroutine.Load() == goroutineID() {
		cmd()
		return
	}
	done := make(chan struct{})
	t.cmds <- func() {
		cmd()
		close(done)
	}
	<-done
}

// RequestRender marks the next fixed-ticker frame dirty. Safe from any
// goroutine; repeated requests before a tick are intentionally coalesced.
func (t *TUI) RequestRender() {
	t.renderDirty.Store(true)
}

// ClearTranscript resets the compositor for a deliberate transcript reset
// (/new, session switch): it wipes the screen and terminal scrollback and
// zeroes the scrollback watermark so the next frame renders the fresh canvas
// as a first frame. Call this when the conversation is intentionally cleared;
// transient mid-stream collapses are handled internally by the watermark clamp
// and must NOT call this.
func (t *TUI) ClearTranscript() {
	t.batchFrameMode.Store(batchModeNormal)
	t.compositor.Clear()
	if cv := t.findChatViewport(); cv != nil {
		cv.SetScrollWatermark(0)
	}
	t.Apply(func() { t.resetClearedViewportState() })
	t.RequestRender()
}

// resetClearedViewportState clears ChatViewport bookkeeping that Clear()
// leaves behind. It runs on the command loop via Apply so plain fields like
// transcriptOrigin never race the layout/trim readers on that loop.
func (t *TUI) resetClearedViewportState() {
	cv := t.findChatViewport()
	if cv == nil {
		return
	}
	cv.SetScrollWatermark(0)
	cv.setTranscriptOrigin(0)
	cv.offscreenResynced.Clear()
}

// observeScene hands a scene to a block-plane observer (WebUI) before the
// compositor mutates it or writes frame bytes. A panicking observer must not
// take the render loop down.
func (t *TUI) observeScene(scene *Scene) {
	if obs, ok := t.terminal.(SceneObserver); ok {
		func() {
			defer recoverToLog("observe")
			obs.ObserveScene(scene)
		}()
	}
}

const (
	batchModeNormal int32 = iota
	batchModePreview
	batchModeDrain
)

const (
	batchDrainMaxBytes = 48 * 1024
	batchDrainMaxRows  = 200
	batchDrainPause    = 2 * time.Millisecond
)

// SetBatchPreviewMode enables or disables non-scrolling preview frames while a
// chunked transcript batch is being applied. Preview frames repaint only the
// visible window and chrome (no wipe, no scrollback push), so live input echoes
// throughout replay while clearRequested stays pending for the drain phase.
func (t *TUI) SetBatchPreviewMode(on bool) {
	if on {
		t.batchFrameMode.Store(batchModePreview)
		t.RequestRender()
		return
	}
	if t.batchFrameMode.Load() == batchModePreview {
		t.batchFrameMode.Store(batchModeNormal)
		t.RequestRender()
	}
}

// StartBatchDrain enables chunked scrollback emission after a transcript
// batch has been applied. Each slice pushes a bounded run of canvas rows into
// terminal scrollback and repaints the live bottom window and chrome from a
// fresh snapshot, so keystrokes echo promptly and no single terminal write
// stalls on multi-megabyte replay output.
func (t *TUI) StartBatchDrain() {
	t.batchFrameMode.Store(batchModeDrain)
	t.RequestRender()
}

// renderBatchPreviewFrame paints one non-scrolling preview frame from a fresh
// snapshot. Runs on the render loop; does not set renderDirty itself so frames
// stay driven by batch slices and live input mutations.
func (t *TUI) renderBatchPreviewFrame() {
	scene := t.requestDrainScene()
	if scene == nil {
		return
	}
	t.observeScene(scene)
	func() {
		defer recoverToLog("render")
		t.compositor.renderBatchPreview(scene)
		t.publishScrollWatermark()
	}()
}

// renderBatchDrainLoop runs on the render loop. It interleaves fresh snapshots
// from the command loop between bounded scrollback push slices and exits as
// soon as the backlog reaches the natural window top (or a clear/new replay
// supersedes it). Once done it leaves normal incremental frames enabled.
func (t *TUI) renderBatchDrainLoop() {
	defer func() {
		if t.batchFrameMode.Load() == batchModeDrain {
			t.batchFrameMode.Store(batchModeNormal)
		}
		t.RequestRender()
	}()
	for t.canBatchDrain() {
		scene := t.requestDrainScene()
		if scene == nil {
			return
		}
		t.observeScene(scene)
		more, wrote := t.compositor.renderBatchDrainFrame(scene, batchDrainMaxBytes, batchDrainMaxRows)
		if wrote {
			t.publishScrollWatermark()
		}
		if !more || !t.drainPause() {
			return
		}
	}
}

func (t *TUI) canBatchDrain() bool {
	return t.batchFrameMode.Load() == batchModeDrain && !t.replaySuppressed.Load() && !t.stopped.Load()
}

// WarmTranscriptRange renders and caches chat entries [start, next) into the
// viewport's frame cache within budget, returning the next entry index. Must be
// called on the command loop (via ApplySync). Partial slices publish a valid
// prefix frame cache so concurrent preview snapshots hit the O(1) fast path of
// sceneLines instead of triggering a multi-hundred-ms cold fullRebuild.
func (t *TUI) WarmTranscriptRange(start int, budget time.Duration) (int, bool) {
	cv := t.findChatViewport()
	if cv == nil {
		return 0, true
	}
	width, _ := t.terminal.Size()
	n := len(cv.entries)
	if cv.suppressed || width <= 0 {
		return n, true
	}
	start = max(0, min(start, n))
	if start == 0 {
		beginTranscriptWarm(cv, width)
	}
	next := warmTranscriptEntries(cv, start, n, width, budget)
	cv.lastRenderGen = cv.generation
	cv.sceneSnap = nil
	return next, next >= n
}

func beginTranscriptWarm(cv *ChatViewport, width int) {
	cv.lastRenderWidth = width
	cv.renderCache.width = width
	cv.renderCache.lines = make([]string, 0, len(cv.entries))
	cv.sceneSnap = nil
	cv.lastRenderFilter = cv.agentFilter
}

func warmTranscriptEntries(cv *ChatViewport, start, n, width int, budget time.Duration) int {
	t0 := time.Now()
	offset := len(cv.renderCache.lines)
	for i := start; i < n; i++ {
		if i > start && time.Since(t0) >= budget {
			return i
		}
		offset += cv.appendEntry(&cv.entries[i], width, offset)
	}
	return n
}

// renderBatchPreview paints only the visible window and chrome rows without
// emitting 3J/2J wipes or pushing rows into scrollback. It leaves clearRequested
// and scrollTop untouched so the subsequent drain phase performs the single
// canonical clear and scrollback commit.
func (c *Compositor) renderBatchPreview(scene *Scene) {
	width, height := scene.TerminalW, scene.TerminalH
	if width < 1 {
		width = 80
	}
	if height < 1 {
		height = 24
	}
	scene.TerminalW = width
	scene.TerminalH = height

	c.mu.Lock()
	defer c.mu.Unlock()
	if scene.ClearGen != c.clearGen {
		return
	}
	c.classifyFrame(scene, width, height)
	scene.ScrollTop = c.scrollTop
	canvasLen := max(1, baseCanvasHeight(scene.Layers))
	m := newWindowMapping(canvasLen, height, c.chromeH, c.scrollTop)
	canvas := fillPreviewCanvas(scene, m, canvasLen, width)
	c.beginTrace(scene, canvas, width, height)
	defer c.emitTrace()
	c.writeBatchPreview(canvas, scene.Cursor, m, width, height)
	c.finishDrainBaseline(canvas, scene.MutationGen, c.scrollTop, m.top, width, height)
}

func fillPreviewCanvas(scene *Scene, m windowMapping, canvasLen, width int) []string {
	canvas := make([]string, canvasLen)
	for _, l := range scene.Layers {
		if l.Kind == LayerBase {
			placeLayer(canvas, l, width, m.top, canvasLen)
		}
	}
	if overlays := overlaysOf(scene.Layers); len(overlays) > 0 {
		canvas = placeOverlays(canvas, overlays, m, width)
	}
	applyLineResets(canvas, m.top, canvasLen)
	return canvas
}

func (c *Compositor) writeBatchPreview(canvas []string, cursor *CursorPos, m windowMapping, width, height int) {
	c.setTracePath("batch-preview")
	var buf strings.Builder
	buf.WriteString("\x1b[?2026h")
	c.resetScrollRegion(&buf)
	for screenRow := 1; screenRow <= height; screenRow++ {
		buf.WriteString(fmt.Sprintf("\x1b[%d;1H\x1b[2K", screenRow))
		if ci, ok := m.canvasRow(screenRow - 1); ok {
			writeRowText(&buf, canvas[ci], width)
		}
		c.traceWroteRow(screenRow)
	}
	c.appendCursorSeq(&buf, cursor, len(canvas), width, m.top, height)
	buf.WriteString("\x1b[?2026l")
	c.writeFrame(&buf)
}

// requestDrainScene fetches one fresh snapshot from the command loop, aborting
// if the TUI shuts down while waiting.
func (t *TUI) requestDrainScene() *Scene {
	reply := make(chan *Scene, 1)
	select {
	case t.snapReq <- reply:
	case <-t.done:
		return nil
	}
	select {
	case scene := <-reply:
		return scene
	case <-t.done:
		return nil
	}
}

func (t *TUI) drainPause() bool {
	timer := time.NewTimer(batchDrainPause)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-t.done:
		return false
	}
}

type drainSlicePlan struct {
	from, to, target int
	canvasLen        int
	windowH          int
	contentEnd       int
	m                windowMapping
}

// renderBatchDrainFrame commits ONE bounded slice of off-screen backlog into
// terminal scrollback and repaints the full window + chrome from the same
// canvas geometry normal frames use. Returns (more, wrote): more=false means
// the backlog reached the natural window top and normal rendering can resume.
func (c *Compositor) renderBatchDrainFrame(scene *Scene, maxBytes, maxRows int) (bool, bool) {
	width, height := scene.TerminalW, scene.TerminalH
	if width < 1 {
		width = 80
	}
	if height < 1 {
		height = 24
	}
	scene.TerminalW = width
	scene.TerminalH = height

	c.mu.Lock()
	defer c.mu.Unlock()
	if scene.ClearGen != c.clearGen {
		return true, false
	}
	c.classifyFrame(scene, width, height)
	scene.ScrollTop = c.scrollTop
	plan, ok := c.planBatchDrainSlice(scene, height, maxBytes, maxRows)
	if !ok {
		return false, false
	}
	canvas := fillDrainCanvas(scene, plan, width)
	c.beginTrace(scene, canvas, width, height)
	defer c.emitTrace()
	clearPending := c.clearRequested
	c.clearRequested = false
	c.writeDrainSlice(canvas, scene.Cursor, plan, width, height, clearPending)
	c.finishDrainBaseline(canvas, scene.MutationGen, plan.to, plan.m.top, width, height)
	return plan.to < plan.target, true
}

// planBatchDrainSlice computes the slice's scroll push range [from, to). Does
// not consume clearRequested — a frame that does not write must leave the
// pending wipe for the next real render.
func (c *Compositor) planBatchDrainSlice(scene *Scene, height, maxBytes, maxRows int) (drainSlicePlan, bool) {
	canvasLen := max(1, baseCanvasHeight(scene.Layers))
	m0 := newWindowMapping(canvasLen, height, c.chromeH, 0)
	from := max(0, c.scrollTop)
	if from >= m0.top || maxRows <= 0 {
		return drainSlicePlan{}, false
	}
	to := planDrainSliceEnd(scene, from, m0.top, maxBytes, maxRows)
	plan := drainSlicePlan{
		from:       from,
		to:         to,
		target:     m0.top,
		canvasLen:  canvasLen,
		windowH:    m0.windowH,
		contentEnd: max(0, canvasLen-c.chromeH),
		m:          newWindowMapping(canvasLen, height, c.chromeH, to),
	}
	return plan, true
}

func planDrainSliceEnd(scene *Scene, from, target, maxBytes, maxRows int) int {
	to, spent := from, 0
	for to < target && to-from < maxRows {
		cost := drainRowByteCost(scene, to) + 16
		if to > from && spent+cost > maxBytes {
			break
		}
		spent += cost
		to++
	}
	return to
}

func drainRowByteCost(scene *Scene, row int) int {
	cost := 0
	for _, l := range scene.Layers {
		if l.Kind != LayerBase {
			continue
		}
		if idx := row - l.Rect.Y; idx >= 0 && idx < len(l.Content) {
			cost += len(l.Content[idx])
		}
	}
	return cost
}

// fillDrainCanvas materializes ONLY the slice's push rows and the visible
// window+chrome rows into a canvas-indexed slice (so prevLines indexing matches
// normal Render) without scanning or reset-appending all 60k+ transcript rows.
func fillDrainCanvas(scene *Scene, plan drainSlicePlan, width int) []string {
	canvas := make([]string, plan.canvasLen)
	writeEnd := min(plan.to+plan.windowH, plan.contentEnd)
	ranges := mergedDrainRanges(plan.from, writeEnd, plan.m.top, plan.canvasLen)
	for _, r := range ranges {
		for _, l := range scene.Layers {
			if l.Kind == LayerBase {
				placeLayer(canvas, l, width, r[0], r[1])
			}
		}
	}
	if overlays := overlaysOf(scene.Layers); len(overlays) > 0 {
		canvas = placeOverlays(canvas, overlays, plan.m, width)
	}
	for _, r := range ranges {
		applyLineResets(canvas, r[0], r[1])
	}
	return canvas
}

// mergedDrainRanges merges two half-open intervals into 1 or 2 disjoint ranges.
func mergedDrainRanges(lo1, hi1, lo2, hi2 int) [][2]int {
	lo1, hi1 = max(0, lo1), max(0, hi1)
	lo2, hi2 = max(0, lo2), max(0, hi2)
	if lo1 > hi1 {
		lo1, hi1 = hi1, lo1
	}
	if lo2 > hi2 {
		lo2, hi2 = hi2, lo2
	}
	if hi1 < lo2 {
		return [][2]int{{lo1, hi1}, {lo2, hi2}}
	}
	if hi2 < lo1 {
		return [][2]int{{lo2, hi2}, {lo1, hi1}}
	}
	return [][2]int{{min(lo1, lo2), max(hi1, hi2)}}
}

// writeDrainSlice pushes [from, to) into terminal scrollback through a
// DECSTBM scroll region, then repaints every screen row via absolute CUP so
// the window and chrome match windowMapping exactly.
func (c *Compositor) writeDrainSlice(canvas []string, cursor *CursorPos, plan drainSlicePlan, width, height int, clearPending bool) {
	c.setTracePath("batch-drain")
	var buf strings.Builder
	buf.WriteString("\x1b[?2026h")
	if clearPending {
		buf.WriteString("\x1b[2J\x1b[H\x1b[3J")
	}
	c.appendDrainPush(&buf, canvas, plan, width)
	for screenRow := 1; screenRow <= height; screenRow++ {
		buf.WriteString(fmt.Sprintf("\x1b[%d;1H\x1b[2K", screenRow))
		if ci, ok := plan.m.canvasRow(screenRow - 1); ok {
			writeRowText(&buf, canvas[ci], width)
		}
		c.traceWroteRow(screenRow)
	}
	c.appendCursorSeq(&buf, cursor, len(canvas), width, plan.m.top, height)
	buf.WriteString("\x1b[?2026l")
	c.writeFrame(&buf)
}

// appendDrainPush emits rows [from, writeEnd) from the top of the scroll
// region. Because to <= naturalTop <= contentEnd-windowH, exactly windowH
// extra trailing lines fill the region and the first (to-from) rows scroll
// into terminal scrollback once, in order, with no duplicates or gaps.
func (c *Compositor) appendDrainPush(buf *strings.Builder, canvas []string, plan drainSlicePlan, width int) {
	if plan.to <= plan.from {
		return
	}
	writeEnd := min(plan.to+plan.windowH, plan.contentEnd)
	c.setScrollRegion(buf, plan.windowH)
	buf.WriteString("\x1b[1;1H")
	for i := plan.from; i < writeEnd; i++ {
		if i > plan.from {
			buf.WriteString("\n")
		}
		buf.WriteString("\r\x1b[2K")
		writeRowText(buf, canvas[i], width)
	}
	c.resetScrollRegion(buf)
}

// finishDrainBaseline updates the compositor diff baseline to the state
// physically committed by writeDrainSlice, mirroring Render/drawWindow.
func (c *Compositor) finishDrainBaseline(canvas []string, mutationGen uint64, to, vt, width, height int) {
	c.scrollTop = to
	c.vt = vt
	c.cursorRow = max(0, len(canvas)-1)
	c.hardwareCursorRow = max(0, len(canvas)-1)
	c.prevLines = copySlice(canvas)
	c.prevW = width
	c.prevH = height
	c.prevMutationGen = mutationGen
	c.scrollbackDirty = false
	c.blackoutArmed = false
	c.blackoutPending = nil
	c.recoveryPending = false
	c.lastScrollCount = 0
}

// ExportFrame captures the compositor's live per-view baseline (previous
// frame rows, scrollback watermark, viewport top) so the currently-mounted
// view can be detached on a view switch. See Compositor.ExportFrame.
func (t *TUI) ExportFrame() FrameState { return t.compositor.ExportFrame() }

// RestoreFrame installs a detached view's saved baseline and requests a full
// visible-window repaint of it (the T2 view-switch behavior: in-place window
// repaint, no scrollback replay). See Compositor.RestoreFrame.
func (t *TUI) RestoreFrame(s FrameState) {
	t.compositor.RestoreFrame(s)
	t.RequestRender()
}

// Compositor exposes the engine's compositor so the app layer can hand it to
// the scrollback ReplayRunner (plan T3). The compositor serializes all its
// own writes; callers must not invoke Render directly.
func (t *TUI) Compositor() *Compositor { return t.compositor }

// SetReplaySuppressed pauses frame rendering while a scrollback replay runs
// (plan T3). While suppressed, renderOneFrame drops the render request: the
// ReplayRunner owns the terminal's scroll region and the two must never write
// concurrently. The replay's completion handler (on the command loop) clears
// the suppression and requests the resume frame. Without suppression a frame
// between switch and replay-end would emit the same backlog rows the runner
// is emitting — the duplicate-scroll bug this prevents.
func (t *TUI) SetReplaySuppressed(s bool) { t.replaySuppressed.Store(s) }

// ReplaySuppressed reports whether frame rendering is paused for a replay.
func (t *TUI) ReplaySuppressed() bool { return t.replaySuppressed.Load() }

// ReplaySnapshot captures the CURRENTLY-mounted view's full canvas and window
// geometry for a scrollback replay. Must be called on the command loop
// (inside Apply): it composes the component tree's scene in full (cullFloor
// 0). Returns the canvas, the canvas row the visible window starts at
// (naturalVt — replay emits [savedWatermark, naturalVt)), the content end
// (canvas rows minus the chrome band), and the compose geometry.
func (t *TUI) ReplaySnapshot() (canvas []string, naturalVt, contentEnd, width, height int) {
	scene := t.buildSnapshot()
	canvas, _ = scene.compose(0)
	w, h := scene.TerminalW, scene.TerminalH
	contentEnd = len(canvas) - scene.ChromeHeight
	if contentEnd < 0 {
		contentEnd = 0
	}
	naturalVt = 0
	if contentEnd > h-scene.ChromeHeight {
		naturalVt = contentEnd - (h - scene.ChromeHeight)
	}
	return canvas, naturalVt, contentEnd, w, h
}

// listenResize reacts to terminal size changes by requesting a re-render.
// The source lives in resize_common.go + platform files: SIGWINCH watcher on
// Unix; console input events (WaitForSingleObject + WINDOW_BUFFER_SIZE_EVENT)
// on Windows, with the legacy 250ms poller as automatic fallback.
func (t *TUI) listenResize() {
	// One watcher for the whole session: resizeEvents spawns a goroutine per
	// call, so evaluating it per select iteration would leak a watcher (and on
	// Windows a console-input-queue reader) per resize event.
	events := resizeEvents(t.done)
	for {
		select {
		case <-events:
			t.RequestRender()
		case <-t.done:
			return
		}
	}
}

// Stop restores terminal and stops goroutines.
// Does NOT clear screen, preserving scrollback.
// Stop restores the terminal and signals goroutines to exit.
//
// The ENTIRE restore (TUI reset sequences + Terminal.Stop, which drains input
// and re-enables cooked mode / auto-wrap / soft-reset) runs synchronously and
// completes BEFORE the done channel is closed. This is critical: Stop is often
// invoked from the control-event-reader goroutine (via /quit), and the main
// goroutine blocks on Stopped()/done in App.Run. If done were closed before
// Terminal.Stop finished, main would return and the process would exit while
// the terminal was still in raw/protocol mode — leaving the parent shell
// corrupted (missing DECAWM/soft-reset). See tui/terminal.go Stop() for the
// sequence ordering within the terminal itself.
//
// Stop may be called from multiple goroutines (Ctrl+C handler, /quit, App.Run);
// stopOnce guarantees the restore runs exactly once.
func (t *TUI) Stop() {
	t.stopOnce.Do(func() {
		t.stopped.Store(true)
		// Restore runs on the commandLoop. The renderLoop cannot interleave a
		// frame: it is blocked on snapReq, which only the commandLoop reads, and
		// the commandLoop is busy here until `done` is closed. Compositor.mu
		// serializes the terminal-output sequences with any in-flight Render.

		// The Compositor owns terminal protocol; it emits the shutdown
		// sequences (end synchronized output, reset SGR, cursor below content)
		// and shows the cursor. CSI 2026 must be turned off first; otherwise
		// the terminal stays locked and subsequent shell output is buffered.
		t.compositor.Restore()

		// Fully restore terminal state (cooked mode, auto-wrap, soft reset).
		// Must complete before we signal done so the process cannot exit
		// mid-restore.
		t.terminal.Stop()

		if t.keyLog != nil {
			// Best-effort flush/close of the optional keystroke trace log.
			_ = t.keyLog.close()
			t.keyLog = nil
		}

		t.started.Store(false)
		// Signal exit LAST, only after the terminal is fully restored.
		t.closeDone.Do(func() { close(t.done) })
	})
}

// HandleKeys returns false when the TUI has been stopped (Ctrl+C).
// Use Stopped() instead of polling this — it returns a channel you can block on.
func (t *TUI) HandleKeys() bool { return !t.stopped.Load() }

// Stopped returns a channel that is closed when the TUI engine stops
// (via Stop). Goroutines should block on this instead of polling HandleKeys().
func (t *TUI) Stopped() <-chan struct{} { return t.done }

// stopRequested routes an input-driven stop: to the host's own handler when
// it installed one (a server process is stopped from its console, not by a
// keystroke), otherwise to the TUI's own shutdown.
func (t *TUI) stopRequested() {
	if t.OnStopRequest != nil {
		t.OnStopRequest()
		return
	}
	t.Stop()
}

// OnCommandLoop reports whether the CALLER is running on the commandLoop
// goroutine. Hosts inject this into plugin bridges as the "must never block"
// detector: a blocking plugin call made from the loop would freeze input and
// rendering — and any modal it waits on can only be served by that same loop.
func (t *TUI) OnCommandLoop() bool {
	return t.loopsRunning.Load() && t.loopGoroutine.Load() == goroutineID()
}

// ── Key handling ──
// The TUI engine routes ALL input to the focused component. There are no global TUI-level scroll handlers for raw input events.
// key interceptors (handleScrollKey) or mouse event handlers. Scrolling is
// done via the terminal's native scrollbar.

// SetKeyLog enables asynchronous keystroke tracing to the given file path.
// The file is created with 0600 permissions and writes are buffered through a
// dedicated goroutine so the input hot path never blocks on disk I/O.
