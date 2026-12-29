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

	// sceneBlocksSnap caches the last assembled semantic block list (built on
	// commandLoop in exportSceneBlocks). It is never mutated after publication;
	// sceneBlocksSnapParts retains the exporter slices it was built from (and
	// keeps their backing arrays alive for slice-identity comparison).
	sceneBlocksSnap      []SceneBlock
	sceneBlocksSnapHdr   []string
	sceneBlocksSnapParts [][]SceneBlock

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

	// Lazy actor/render loop startup bookkeeping. loopsMu serializes channel
	// init and commandLoop launch; renderMu serializes terminal/render-loop
	// start flags. renderStartOnce guarantees renderLoop/listenResize launch
	// at most once per engine lifetime.
	loopsMu           sync.Mutex
	loopsInited       bool
	cmdLoopStarted    bool
	renderMu          sync.Mutex
	renderStartOnce   sync.Once
	terminalStarted   bool
	renderLoopStarted bool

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
	if !t.loopsRunning.Load() {
		t.done = make(chan struct{})
	}
	t.started.Store(true)

	t.terminal.Start(func(data string) { t.enqueueInput(func() { t.handleKey(data) }) }, func() { t.RequestRender() })
	t.renderMu.Lock()
	t.terminalStarted = true
	t.renderMu.Unlock()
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
	t.ensureCommandLoop()
	t.startRenderLoops()
}

// initLoops initializes actor channels and publishes loopsRunning=true only
// after every channel is ready. Safe to call multiple times / concurrently.
func (t *TUI) initLoops() {
	t.loopsMu.Lock()
	defer t.loopsMu.Unlock()
	if t.loopsInited {
		return
	}
	t.cmds = make(chan func(), 256)
	t.snapReq = make(chan chan<- *Scene)
	t.inputMu.Lock()
	if t.inputWake == nil {
		t.inputWake = make(chan struct{}, 1)
	}
	t.inputMu.Unlock()
	t.loopsInited = true
	t.loopsRunning.Store(true)
}

func (t *TUI) ensureCommandLoop() {
	t.initLoops()
	t.loopsMu.Lock()
	if t.cmdLoopStarted {
		t.loopsMu.Unlock()
		return
	}
	t.cmdLoopStarted = true
	t.loopsMu.Unlock()
	go t.commandLoop()
}

// RunCommandLoop starts only the command-loop actor, without renderLoop or
// resize listening, for native chat surfaces that never render a CellGrid.
// Safe to call once or repeatedly; subsequent calls are no-ops.
func (t *TUI) RunCommandLoop() {
	t.ensureCommandLoop()
}

// startRenderLoops launches renderLoop and listenResize at most once.
func (t *TUI) startRenderLoops() {
	t.renderStartOnce.Do(func() {
		t.renderMu.Lock()
		t.renderLoopStarted = true
		t.renderMu.Unlock()
		go t.renderLoop()
		go t.listenResize()
	})
}

// EnsureRenderLoop starts terminal rendering (if Start was skipped),
// renderLoop, and listenResize on first call, and runs one initial frame on
// commandLoop before returning. Subsequent calls are no-ops beyond that
// initial frame sync. Safe to call from commandLoop or any other goroutine.
func (t *TUI) EnsureRenderLoop() {
	if t.stopped.Load() {
		return
	}
	if t.OnCommandLoop() {
		t.ensureRenderLoopOnLoop()
		return
	}
	if !t.loopsRunning.Load() {
		t.RunCommandLoop()
	}
	t.ApplySync(func() { t.ensureRenderLoopOnLoop() })
}

func (t *TUI) ensureRenderLoopOnLoop() {
	if t.stopped.Load() {
		return
	}
	t.ensureTerminalStartedOnLoop()
	t.startRenderLoops()
	// ApplySync runs inline when already on commandLoop (no self-deadlock).
	t.RenderNow()
}

// ensureTerminalStartedOnLoop performs the terminal/compositor half of
// Start() without resetting t.done (commandLoop may already select on it).
func (t *TUI) ensureTerminalStartedOnLoop() {
	t.renderMu.Lock()
	defer t.renderMu.Unlock()
	alreadyStarted := t.terminalStarted
	if !t.terminalStarted {
		t.terminal.Start(func(data string) { t.enqueueInput(func() { t.handleKey(data) }) }, func() { t.RequestRender() })
		t.terminalStarted = true
	}
	if !alreadyStarted {
		// Hide the hardware cursor ONCE, before the first frame: the compositor
		// starts with its own cursorVisible=false and emits \x1b[?25h on the
		// first frame that carries a cursor. Re-hiding an already-started
		// terminal (EnsureRenderLoop runs again every time a browser attaches
		// to the web console plane) desyncs that tracked state: the terminal
		// hides the cursor while the compositor believes it is shown and never
		// re-emits the show, so the caret stays invisible for the rest of the
		// session.
		t.terminal.HideCursor()
	}
	w, h := t.terminal.Size()
	t.termW.Store(int64(w))
	t.termH.Store(int64(h))
	if cv := t.findChatViewport(); cv != nil {
		cv.SetScrollbackResyncRequest(t.compositor.RequestScrollbackResync)
		cv.onTrimCommittedRows = t.compositor.DropCommittedRows
	}
	if !alreadyStarted {
		t.compositor.InitialClear()
	}
	t.started.Store(true)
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
	if t.blocksOnlyCells() {
		t.renderBandSceneFrame()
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
	scene := t.buildSnapshotScene(w, h)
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
	select {
	case t.cmds <- cmd:
	case <-t.done:
	}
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
	select {
	case t.cmds <- func() {
		cmd()
		close(done)
	}:
	case <-t.done:
		return
	}
	select {
	case <-done:
	case <-t.done:
	}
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

// renderLoopRunning reports whether the render loop goroutine is active.
func (t *TUI) renderLoopRunning() bool {
	if t.stopped.Load() {
		return false
	}
	t.renderMu.Lock()
	defer t.renderMu.Unlock()
	return t.renderLoopStarted
}

// DefersTranscriptWarm reports whether transcript line-cache warming may run
// after batch commit instead of before onDone. Scrollback-non-consuming terminals
// with an active render loop render transcript history from blocks, so warm is
// not needed for commit.
func (t *TUI) DefersTranscriptWarm() bool {
	return t.renderLoopRunning() && !t.scrollbackDrainNeeded()
}

// previewBlocksDeferred reports whether batch preview snapshots should omit
// scene.Blocks because the terminal is a BatchPreviewBlocks consumer that only
// needs block deltas on commit and geometry/chrome updates during preview.
func (t *TUI) previewBlocksDeferred() bool {
	if t.batchFrameMode.Load() != batchModePreview {
		return false
	}
	pb, ok := t.terminal.(BatchPreviewBlocks)
	return ok && pb.DeferPreviewBlocks()
}

// deliverBatchPreviewScene hands a preview scene to the terminal observer.
// Deferring BatchPreviewBlocks terminals receive geometry-only observation via
// ObservePreviewScene so prior published blocks (and their tracker baseline)
// stay intact during preview; all other observers get full ObserveScene.
func (t *TUI) deliverBatchPreviewScene(scene *Scene) {
	if t.previewBlocksDeferred() {
		pb := t.terminal.(BatchPreviewBlocks)
		func() {
			defer recoverToLog("observe")
			pb.ObservePreviewScene(scene)
		}()
		return
	}
	t.observeScene(scene)
}

const (
	batchModeNormal int32 = iota
	batchModePreview
	batchModeDrain
)

const (
	batchDrainMaxBytes = 20 * 1024
	batchDrainMaxRows  = 200
	batchDrainPause    = 2 * time.Millisecond

	// Token-bucket byte-rate pacing for the background scrollback commit:
	// every off-screen transcript row still reaches terminal scrollback, but at
	// a bounded rate so restore never floods the PTY with multi-MB bursts and
	// SGR-coalescing / row-materialization CPU stays a low background trickle.
	// Slice bytes fit inside the max pace sleep's byte budget so the token bucket
	// does not ratchet into debt and collapse into tiny back-to-back timer sleeps.
	batchDrainByteRate     = 500_000.0 // bytes per second
	batchDrainBurstBytes   = 48 * 1024
	batchDrainMaxPaceSleep = 35 * time.Millisecond
)

// SetBatchPreviewMode enables or disables non-scrolling preview frames while a
// chunked transcript batch is being applied. Preview frames repaint only the
// visible window and chrome (no wipe, no scrollback push), so live input echoes
// throughout replay while clearRequested stays pending for the drain phase.
func (t *TUI) SetBatchPreviewMode(on bool) {
	if on {
		if cv := t.findChatViewport(); cv != nil && !t.scrollbackDrainNeeded() {
			// Blocks-only terminals read history from blocks, not line caches:
			// keep sceneLines tail-windowed from the first preview frame through
			// deferred warm completion so no intermediate frame cold-rebuilds
			// the whole transcript into renderCache.lines.
			cv.tailWarmOnly = true
		}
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
	if !t.renderLoopRunning() {
		// Render-less host (e.g. native chat): no render loop exists to consume
		// batchModeDrain; leave the engine in normal frame mode immediately.
		t.batchFrameMode.Store(batchModeNormal)
		t.RequestRender()
		return
	}
	t.batchFrameMode.Store(batchModeDrain)
	t.RequestRender()
}

// WaitBatchWindowCommit blocks until an in-progress batch drain/window commit
// started by StartBatchDrain leaves batchModeDrain on the render loop (bounded
// by maxWait, aborted on engine stop). Deferred warm passes call it so warm
// slices on commandLoop do not preempt the commit snapshot and block publish
// carrying the completion flash to clients.
func (t *TUI) WaitBatchWindowCommit(maxWait time.Duration) {
	if !t.loopsRunning.Load() || t.batchFrameMode.Load() != batchModeDrain {
		return
	}
	deadline := time.Now().Add(maxWait)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for t.batchFrameMode.Load() == batchModeDrain {
		if time.Now().After(deadline) {
			return
		}
		select {
		case <-ticker.C:
		case <-t.Stopped():
			return
		}
	}
}

// batchPreviewFullInterval paces full-window preview repaints on plain PTY
// terminals (which re-emit the full transcript into scrollback at commit anyway).
// Intervening preview frames paint only the chrome band so keyboard echo stays
// immediate without full-window SGR/row diff storms on replayed history.
var batchPreviewFullInterval = 120 * time.Millisecond

// renderBatchPreviewFrame paints one non-scrolling preview frame from a fresh
// snapshot. Runs on the render loop; does not set renderDirty itself so frames
// stay driven by batch slices and live input mutations.
func (t *TUI) renderBatchPreviewFrame() {
	scene := t.requestDrainScene()
	if scene == nil {
		return
	}
	t.deliverBatchPreviewScene(scene)
	t.publishScrollWatermark()
	if t.previewBlocksDeferred() {
		// Blocks-plane terminal with no cells client: history ships as blocks
		// on commit (band geometry observed above), so paint only the bottom
		// band window (overlay + chrome rows when an overlay is up, chrome
		// rows otherwise) into the cell grid to keep live overlay and editor
		// echo responsive without rendering transcript rows nobody reads.
		t.renderDeferredBandPreviewFrame(scene)
		return
	}
	if t.previewFullPaintThrottled() {
		func() {
			defer recoverToLog("render")
			t.compositor.renderBatchBandPreview(scene)
		}()
		return
	}
	func() {
		defer recoverToLog("render")
		t.compositor.renderBatchPreview(scene)
	}()
}

// previewFullPaintThrottled reports whether a non-deferred preview frame on a
// plain PTY terminal (not a SceneObserver blocks client) should paint only the
// chrome band this tick rather than a full transcript window.
func (t *TUI) previewFullPaintThrottled() bool {
	if _, ok := t.terminal.(SceneObserver); ok {
		return false
	}
	c := t.compositor
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastFullBatchPreviewNanos == 0 {
		return false
	}
	elapsed := time.Duration(time.Now().UnixNano() - c.lastFullBatchPreviewNanos)
	return elapsed < batchPreviewFullInterval
}

// blocksOnlyCells reports whether the terminal renders transcript history from
// Scene blocks and consumes no cell scrollback, so normal frames only need to
// paint the bottom band window into the cell grid.
func (t *TUI) blocksOnlyCells() bool {
	if t.scrollbackDrainNeeded() {
		return false
	}
	pb, ok := t.terminal.(BatchPreviewBlocks)
	return ok && pb.DeferPreviewBlocks()
}

// renderDeferredBandPreviewFrame paints one preview frame for a terminal that
// defers preview blocks. Only the bottom band window is painted into the cell
// grid — the input-capturing overlay window above chrome when one is up,
// otherwise seated non-capturing overlays such as the slash completion popup,
// plus the chrome band. Transcript blocks stay in Scene blocks.
func (t *TUI) renderDeferredBandPreviewFrame(scene *Scene) {
	func() {
		defer recoverToLog("render")
		t.compositor.renderBlocksBandWindow(scene)
		t.publishBandScene()
	}()
}

// renderBandSceneFrame paints one normal-mode frame for a blocks-only terminal:
// it observes the scene (shipping full block deltas via ObserveScene) and paints
// only the bottom band window (overlay + chrome rows when an input-capturing
// overlay is up, chrome/popup rows otherwise) into the cell grid, flushing
// patches via BandScenePublisher even when no band cell moved.
func (t *TUI) renderBandSceneFrame() {
	scene := t.requestDrainScene()
	if scene == nil {
		return
	}
	t.observeScene(scene)
	func() {
		defer recoverToLog("render")
		t.compositor.renderBlocksBandWindow(scene)
		t.publishBandScene()
	}()
	t.publishScrollWatermark()
}

func (t *TUI) publishBandScene() {
	pb, ok := t.terminal.(BandScenePublisher)
	if !ok {
		return
	}
	pb.PublishBandScene()
}

// renderBatchDrainLoop runs on the render loop. It interleaves fresh snapshots
// from the command loop between bounded scrollback push slices and exits as
// soon as the backlog reaches the natural window top (or a clear/new replay
// supersedes it). Once done it leaves normal incremental frames enabled.
func (t *TUI) renderBatchDrainLoop() {
	defer func() {
		t.compositor.endBatchDrain()
		if t.batchFrameMode.Load() == batchModeDrain {
			t.batchFrameMode.Store(batchModeNormal)
		}
		t.RequestRender()
	}()
	if !t.scrollbackDrainNeeded() {
		t.commitBatchWindowFrame()
		return
	}
	// One reusable timer for every pacing sleep in the drain: allocating fresh
	// timers for each slice's pause and token-bucket refill chunks caused a
	// continuous stream of timer-heap inserts and netpoller wake syscalls.
	timer := time.NewTimer(batchDrainPause)
	defer timer.Stop()
	pacer := batchDrainPacer{allowance: batchDrainBurstBytes, last: time.Now()}
	for t.canBatchDrain() {
		scene := t.requestDrainScene()
		if scene == nil {
			return
		}
		t.observeScene(scene)
		more, wrote := t.compositor.renderBatchDrainFrame(scene, batchDrainMaxBytes, batchDrainMaxRows)
		if !wrote {
			return
		}
		t.publishScrollWatermark()
		n := t.compositor.drainWriteBytes()
		if !more {
			return
		}
		if !pacer.pace(t.done, timer, n) {
			return
		}
	}
}

// scrollbackDrainNeeded reports whether the terminal's audience consumes cell
// scrollback rows. Terminals without ScrollbackConsumer always drain (PTY
// scrollback is the history surface); a ScrollbackConsumer that reports false
// (e.g. blocks-only WebUI with no cells client attached) gets the transcript via
// SceneObserver blocks and skips pushing rows into unread emulator scrollback.
func (t *TUI) scrollbackDrainNeeded() bool {
	sc, ok := t.terminal.(ScrollbackConsumer)
	if !ok {
		return true
	}
	return sc.ConsumesScrollback()
}

// commitBatchWindowFrame finishes batch replay on a terminal that consumes no
// cell scrollback: it observes one fresh snapshot (updating the scene observer's
// block view to the full restored transcript), paints the natural bottom window
// + chrome in one frame, and installs that window's watermark and diff baseline
// so normal incremental frames resume immediately with no backlog push.
func (t *TUI) commitBatchWindowFrame() {
	scene := t.requestDrainScene()
	if scene == nil {
		return
	}
	t.observeScene(scene)
	func() {
		defer recoverToLog("render")
		t.compositor.renderBatchWindowCommit(scene)
		t.publishScrollWatermark()
	}()
}

func (c *Compositor) drainWriteBytes() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastDrainWriteBytes
}

type batchDrainPacer struct {
	allowance float64
	last      time.Time
}

// batchDrainPaceSleep converts remaining byte allowance (negative = deficit)
// into the interruptible pause before the next drain slice. allowance is in
// bytes and batchDrainByteRate is bytes per SECOND, so the ratio must be scaled
// by time.Second before converting to time.Duration.
func batchDrainPaceSleep(allowance float64) time.Duration {
	sleepFor := batchDrainPause
	if allowance < 0 {
		need := time.Duration((-allowance / batchDrainByteRate) * float64(time.Second))
		if need > sleepFor {
			sleepFor = need
		}
		if sleepFor > batchDrainMaxPaceSleep {
			sleepFor = batchDrainMaxPaceSleep
		}
	}
	return sleepFor
}

// pace deducts n emitted bytes from the token bucket and performs at most one
// interruptible timer sleep (between batchDrainPause and batchDrainMaxPaceSleep)
// before returning to the slice loop, so fresh input snapshots between drain
// slices are never starved and no second timer is allocated per slice. Negative
// debt is bounded after sleeping so large slices cannot ratchet allowance into
// an unbounded deficit. Returns false if done closes while pacing.
func (p *batchDrainPacer) pace(done <-chan struct{}, timer *time.Timer, n int) bool {
	p.refill()
	p.allowance -= float64(n)
	if !p.sleep(done, timer, batchDrainPaceSleep(p.allowance)) {
		return false
	}
	p.refill()
	minAllow := -batchDrainByteRate * float64(batchDrainMaxPaceSleep) / float64(time.Second)
	if p.allowance < minAllow {
		p.allowance = minAllow
	}
	return true
}

func (p *batchDrainPacer) sleep(done <-chan struct{}, timer *time.Timer, d time.Duration) bool {
	timer.Reset(d)
	select {
	case <-timer.C:
		return true
	case <-done:
		timer.Stop()
		return false
	}
}

func (p *batchDrainPacer) refill() {
	now := time.Now()
	elapsed := now.Sub(p.last).Seconds()
	p.last = now
	p.allowance += elapsed * batchDrainByteRate
	if p.allowance > float64(batchDrainBurstBytes) {
		p.allowance = float64(batchDrainBurstBytes)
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
	width, termH := t.terminal.Size()
	n := len(cv.entries)
	if cv.suppressed || width <= 0 {
		return n, true
	}
	if termH > 0 {
		cv.batchSceneTermH = termH
	}
	start = max(0, min(start, n))
	if start > 0 && cv.warmBaseGen != 0 && cv.generation != cv.warmBaseGen {
		// A mutation (append/clear/tool edit) invalidated the partial prefix
		// while warm was yielding: drop it and let normal sceneLines rebuild.
		cv.renderCache.lines = nil
		cv.sceneSnap = nil
		cv.tailWarmOnly = false
		cv.batchWarmDone = false
		return n, true
	}
	if start == 0 {
		beginTranscriptWarm(cv, width)
		cv.warmBaseGen = cv.generation
		cv.tailWarmOnly = !t.scrollbackDrainNeeded()
	}
	next := warmTranscriptEntries(cv, start, n, width, budget)
	cv.lastRenderGen = cv.generation
	cv.sceneSnap = nil
	cv.batchWarmDone = next >= n
	if cv.batchWarmDone {
		cv.tailWarmOnly = false
	}
	return next, next >= n
}

func beginTranscriptWarm(cv *ChatViewport, width int) {
	cv.batchWarmDone = false
	cv.lastRenderWidth = width
	cv.renderCache.width = width
	capHint := len(cv.entries) * 24
	if capHint > 250000 {
		capHint = 250000
	}
	cv.renderCache.lines = make([]string, 0, capHint)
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

// WarmTranscriptTailWindow populates the frame line cache with only the bottom
// tail entries needed to fill one terminal window (at most 64 entries) and keeps
// tail-windowed scene lines active. Blocks-only terminals render transcript
// history from Scene blocks, so rendering every historical entry's wrapped and
// markdown lines into renderCache.lines would burn hundreds of milliseconds of
// CPU and allocate tens of megabytes for rows the client never displays.
// Must be called on the command loop (via ApplySync).
func (t *TUI) WarmTranscriptTailWindow() {
	cv := t.findChatViewport()
	if cv == nil {
		return
	}
	width, termH := t.terminal.Size()
	if termH <= 0 {
		termH = 24
	}
	cv.batchSceneTermH = termH
	cv.batchWarmDone = false
	cv.tailWarmOnly = true
	cv.lastRenderWidth = width
	cv.renderCache.width = width
	cv.lastRenderFilter = cv.agentFilter
	cv.sceneSnap = nil
	cv.warmBaseGen = cv.generation
	cv.renderCache.lines = make([]string, 0, termH)
	if cv.suppressed || width <= 0 || len(cv.entries) == 0 {
		return
	}
	fillTailWarmLines(cv, width, termH)
}

// fillTailWarmLines renders at most the last 64 entries backwards until their
// lines fill termH, then writes them oldest-first into renderCache.lines.
// Entries' lineOffset is set to -1 (partial tail sentinel) so an accidental
// updateLastEntry falls back to fullRebuild instead of slicing a partial cache
// at a full-transcript offset.
func fillTailWarmLines(cv *ChatViewport, width, termH int) {
	const maxTailEntries = 64
	n := len(cv.entries)
	first := max(0, n-maxTailEntries)
	parts := make([][]string, 0, n-first)
	total := 0
	for i := n - 1; i >= first; i-- {
		rendered := renderTailWarmEntry(&cv.entries[i], cv.agentFilter, width)
		if rendered == nil {
			continue
		}
		parts = append(parts, rendered)
		total += len(rendered)
		if total >= termH {
			break
		}
	}
	for k := len(parts) - 1; k >= 0; k-- {
		cv.renderCache.lines = append(cv.renderCache.lines, parts[k]...)
	}
}

func renderTailWarmEntry(e *MessageEntry, filter string, width int) []string {
	if e.View == nil {
		return nil
	}
	if filter != "" {
		agent := ""
		if e.Data.Meta != nil {
			agent = e.Data.Meta["agent"]
		}
		if agent != filter {
			return nil
		}
	}
	rendered := sanitizeCursorMarkerLines(e.View.Render(width))
	e.renderedLines = rendered
	e.renderedWidth = width
	e.dirty = false
	e.lineOffset = -1
	return rendered
}

// renderBatchPreview paints only the visible window and chrome rows without
// emitting 3J/2J wipes or pushing rows into scrollback. It leaves clearRequested
// and scrollTop untouched so the subsequent drain phase performs the single
// canonical clear and scrollback commit. Only canvas rows mapped to a screen row
// are materialized and unchanged screen rows are skipped.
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
	c.lastFullBatchPreviewNanos = time.Now().UnixNano()
	c.bandPrevValid = false
	c.classifyFrame(scene, width, height)
	scene.ScrollTop = c.scrollTop
	canvasLen := max(1, baseCanvasHeight(scene.Layers))
	m := newWindowMapping(canvasLen, height, c.chromeH, c.scrollTop)
	ranges := viewIntervals(m)
	canvas := canvasScratch(c.batchCanvas, canvasLen)
	c.batchCanvas = canvas
	fillIntervals(canvas, scene, m, width, ranges)
	c.beginTrace(scene, canvas, width, height)
	defer c.emitTrace()
	c.writeBatchPreview(canvas, scene.Cursor, m, width, height)
	c.finishDrainBaseline(canvas, scene.MutationGen, c.scrollTop, m, width, height, ranges)
	c.prevPreviewValid = true
}

// renderBatchBandPreview paints only the bottom chrome band (status, editor,
// footer) during batch preview on terminals that defer preview blocks. Blocks
// clients render transcript history from Scene blocks shipped at commit, so
// painting transcript cells now burns SGR coalescing and grid emulation CPU for
// rows nobody reads — while skipping all grid writes freezes live editor echo.
// It never establishes a full-window preview baseline (prevPreviewValid stays
// false) and leaves clearRequested and scrollTop untouched for commit.
func (c *Compositor) renderBatchBandPreview(scene *Scene) {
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
	c.prevPreviewValid = false
	if scene.ClearGen != c.clearGen {
		return
	}
	c.classifyFrame(scene, width, height)
	canvasLen := max(1, baseCanvasHeight(scene.Layers))
	m := newWindowMapping(canvasLen, height, c.chromeH, c.scrollTop)
	canvas := canvasScratch(c.batchCanvas, canvasLen)
	c.batchCanvas = canvas
	fillChromeBand(canvas, scene, m, width)

	cRow, cCol, present := c.bandCursorPosition(scene, canvasLen, width, m.top, height)
	cursorMoved := bandCursorMoved(c, cRow, cCol, present)
	rowsChanged := bandRowsChanged(c.bandPrevRows, canvas, m, height, c.bandPreviewDiffable(width, height))
	if !rowsChanged && !cursorMoved {
		return
	}

	buf := &c.batchBuf
	buf.Reset()
	buf.WriteString("\x1b[?2026h")
	c.resetScrollRegion(buf)
	c.writeBandPreviewRows(buf, canvas, m, width, height)
	c.appendCursorSeq(buf, scene.Cursor, canvasLen, width, m.top, height)
	buf.WriteString("\x1b[?2026l")
	c.bandCursorScreenR, c.bandCursorCol = cRow, cCol
	_, _ = c.writeFrame(buf)
}

func (c *Compositor) bandPreviewDiffable(width, height int) bool {
	return c.bandPrevValid && c.bandPrevW == width && c.bandPrevH == height
}

func (c *Compositor) bandCursorPosition(scene *Scene, totalLines, width, vtop, height int) (screenRow, col int, present bool) {
	if scene.Cursor == nil || totalLines <= 0 {
		return 0, 0, false
	}
	targetRow := max(0, min(scene.Cursor.Row, totalLines-1))
	targetCol := max(0, scene.Cursor.Col)
	if width > 0 && targetCol >= width {
		targetCol = width - 1
	}
	return clampRow(c.cursorScreenRow(targetRow, totalLines, vtop, height), height), targetCol, true
}

func bandCursorMoved(c *Compositor, screenRow, col int, present bool) bool {
	if !present {
		return c.cursorVisible
	}
	return !c.cursorVisible || screenRow != c.bandCursorScreenR || col != c.bandCursorCol
}

func fillChromeBand(canvas []string, scene *Scene, m windowMapping, width int) {
	for _, l := range scene.Layers {
		if l.Kind == LayerBase {
			placeLayer(canvas, l, width, m.chromeStart, m.canvasLen)
		}
	}
	applyLineResets(canvas, m.chromeStart, m.canvasLen)
}

func bandCanvasRow(canvas []string, m windowMapping, sr int) string {
	ci, ok := m.canvasRow(sr)
	if !ok || ci < 0 || ci >= len(canvas) {
		return ""
	}
	return canvas[ci]
}

func bandRowDiff(rows []string, sr int, diffable bool) string {
	if !diffable || sr < 0 || sr >= len(rows) {
		return ""
	}
	return rows[sr]
}

func bandRowsChanged(rows []string, canvas []string, m windowMapping, height int, diffable bool) bool {
	if !diffable {
		return true
	}
	for sr := m.windowH; sr < height; sr++ {
		if bandCanvasRow(canvas, m, sr) != bandRowDiff(rows, sr, true) {
			return true
		}
	}
	return false
}

func (c *Compositor) writeBandPreviewRows(buf *strings.Builder, canvas []string, m windowMapping, width, height int) {
	rows := c.bandPrevRows
	if cap(rows) < height {
		rows = make([]string, height)
	} else {
		rows = rows[:height]
		clear(rows)
	}
	for sr := m.windowH; sr < height; sr++ {
		cur := bandCanvasRow(canvas, m, sr)
		buf.WriteString(fmt.Sprintf("\x1b[%d;1H\x1b[2K", sr+1))
		writeRowText(buf, cur, width)
		rows[sr] = cur
	}
	c.bandPrevRows = rows
	c.bandPrevW, c.bandPrevH = width, height
	c.bandPrevValid = true
}

// renderBatchWindowCommit paints one non-scrollback window frame anchored at
// the natural bottom window top (the exact target renderBatchDrainLoop slices
// converge to) and records it as the baseline. Any pending Clear wipe is folded
// into this single frame; setting scrollTop to target before drawWindow keeps
// appendOverflow from pushing off-screen rows into scrollback.
func (c *Compositor) renderBatchWindowCommit(scene *Scene) {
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
	c.prevPreviewValid = false
	c.bandPrevValid = false
	if scene.ClearGen != c.clearGen {
		return
	}
	c.classifyFrame(scene, width, height)
	canvasLen := max(1, baseCanvasHeight(scene.Layers))
	target := newWindowMapping(canvasLen, height, c.chromeH, 0).top
	m := newWindowMapping(canvasLen, height, c.chromeH, target)
	ranges := viewIntervals(m)
	canvas := canvasScratch(c.batchCanvas, canvasLen)
	c.batchCanvas = canvas
	fillIntervals(canvas, scene, m, width, ranges)
	c.beginTrace(scene, canvas, width, height)
	defer c.emitTrace()

	clearPending := c.clearRequested
	c.clearRequested = false
	c.scrollTop = target
	c.drawWindow(canvas, scene.Cursor, width, height, clearPending)
	c.finishDrainBaseline(canvas, scene.MutationGen, target, m, width, height, ranges)
}

// canvasScratch returns a cleared string slice of length n backed by buf when
// capacity allows, so per-frame scratch storage does not allocate.
func canvasScratch(buf []string, n int) []string {
	if n < 0 {
		n = 0
	}
	if cap(buf) >= n {
		b := buf[:n]
		clear(b)
		return b
	}
	// Grow geometrically (keeping capacity on the returned slice via full-slice
	// cap) so a growing transcript during batch warm does not allocate a fresh
	// full-canvas slice on every growth step.
	newCap := cap(buf) * 2
	if newCap < n {
		newCap = n
	}
	if newCap < 64 {
		newCap = 64
	}
	return make([]string, n, newCap)
}

// mergeSortedIntervals clamps intervals to [0, limit) and merges overlaps.
// Callers pass intervals in non-decreasing lo order.
func mergeSortedIntervals(in [][2]int, limit int) [][2]int {
	var out [][2]int
	for _, r := range in {
		lo, hi := max(0, r[0]), min(limit, r[1])
		if lo >= hi {
			continue
		}
		if len(out) > 0 && lo <= out[len(out)-1][1] {
			out[len(out)-1][1] = max(out[len(out)-1][1], hi)
			continue
		}
		out = append(out, [2]int{lo, hi})
	}
	return out
}

// viewIntervals lists the disjoint canvas ranges a windowMapping can paint.
func viewIntervals(m windowMapping) [][2]int {
	return mergeSortedIntervals([][2]int{{m.top, m.transcriptEnd}, {m.chromeStart, m.canvasLen}}, m.canvasLen)
}

// drainIntervals lists the canvas ranges a drain slice pushes or paints.
func drainIntervals(plan drainSlicePlan) [][2]int {
	return mergeSortedIntervals([][2]int{
		{plan.from, plan.to},
		{plan.m.top, plan.m.transcriptEnd},
		{plan.m.chromeStart, plan.canvasLen},
	}, plan.canvasLen)
}

// fillIntervals materializes base layers only on the given disjoint canvas
// ranges, composites overlays on the transcript phase (the only rows overlays
// can occupy), and closes SGR state on materialized rows.
func fillIntervals(canvas []string, scene *Scene, m windowMapping, width int, ranges [][2]int) {
	for _, r := range ranges {
		for _, l := range scene.Layers {
			if l.Kind == LayerBase {
				placeLayer(canvas, l, width, r[0], r[1])
			}
		}
	}
	if overlays := overlaysOf(scene.Layers); len(overlays) > 0 {
		for _, l := range overlays {
			placed := l
			placed.Rect = overlayCanvasRect(l.Rect, len(l.Content), m)
			placed.Content = l.Content[:placed.Rect.H]
			placeLayer(canvas, placed, width, m.top, m.top+m.windowH)
		}
	}
	for _, r := range ranges {
		applyLineResets(canvas, r[0], r[1])
	}
}

// prevMappedScreenRow returns the exact string a previous frame painted on the
// 1-indexed screenRow, given that frame's viewport top (prevTop), raw chrome
// height (prevChromeH) and terminal height (prevH). Materialized prevLines slots
// outside the previous window/chrome bands are "" and are never consulted.
func prevMappedScreenRow(prev []string, screenRow, prevTop, prevChromeH, prevH int) string {
	if prev == nil || screenRow < 1 || screenRow > prevH {
		return ""
	}
	prevVisibleChrome := visibleChromeHeight(prevChromeH, prevH)
	prevWindowH := max(1, prevH-prevVisibleChrome)
	prevContentEnd := max(0, len(prev)-prevChromeH)
	if sr := screenRow - 1; sr < prevWindowH {
		prevTranscriptEnd := min(prevTop+prevWindowH, prevContentEnd)
		ci := prevTop + sr
		if ci < 0 || ci >= prevTranscriptEnd || ci >= len(prev) {
			return ""
		}
		return prev[ci]
	}
	prevChromeStart := max(prevContentEnd, len(prev)-prevVisibleChrome)
	ci := prevChromeStart + (screenRow - prevWindowH - 1)
	if ci < 0 || ci >= len(prev) {
		return ""
	}
	return prev[ci]
}

func (c *Compositor) writeBatchPreview(canvas []string, cursor *CursorPos, m windowMapping, width, height int) {
	c.setTracePath("batch-preview")
	buf := &c.batchBuf
	buf.Reset()
	buf.Grow(8 * 1024)
	buf.WriteString("\x1b[?2026h")
	c.resetScrollRegion(buf)
	diffable := c.prevPreviewValid && c.prevW == width && c.prevH == height
	for screenRow := 1; screenRow <= height; screenRow++ {
		cur := ""
		if ci, ok := m.canvasRow(screenRow - 1); ok && ci >= 0 && ci < len(canvas) {
			cur = canvas[ci]
		}
		prev := ""
		if diffable {
			prev = prevMappedScreenRow(c.prevLines, screenRow, c.vt, c.prevChromeH, c.prevH)
			if prev == cur {
				continue
			}
			c.emitRowUpdate(buf, screenRow, prev, cur, width)
			c.traceWroteRow(screenRow)
			continue
		}
		buf.WriteString(fmt.Sprintf("\x1b[%d;1H\x1b[2K", screenRow))
		writeRowText(buf, cur, width)
		c.traceWroteRow(screenRow)
	}
	c.appendCursorSeq(buf, cursor, len(canvas), width, m.top, height)
	buf.WriteString("\x1b[?2026l")
	c.writeFrame(buf)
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
	c.prevPreviewValid = false
	c.bandPrevValid = false
	if scene.ClearGen != c.clearGen {
		return true, false
	}
	c.classifyFrame(scene, width, height)
	scene.ScrollTop = c.scrollTop
	plan, ok := c.planBatchDrainSlice(scene, height, maxBytes, maxRows)
	if !ok {
		return false, false
	}
	ranges := drainIntervals(plan)
	canvas := canvasScratch(c.batchCanvas, plan.canvasLen)
	c.batchCanvas = canvas
	fillIntervals(canvas, scene, plan.m, width, ranges)
	c.beginTrace(scene, canvas, width, height)
	defer c.emitTrace()
	clearPending := c.clearRequested
	c.clearRequested = false
	c.lastDrainWriteBytes = c.writeDrainSlice(canvas, scene.Cursor, plan, width, height, clearPending)
	c.finishDrainBaseline(canvas, scene.MutationGen, plan.to, plan.m, width, height, ranges)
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

// drainPushRegionH is the DECSTBM height of the top push band used by rolling
// drain slices. Height 2 is the smallest region xterm/VT accept (DECSTBM
// ignores top == bottom) and minimizes the flush tail written per slice.
const drainPushRegionH = 2

// writeDrainSlice pushes [from, to) into terminal scrollback and leaves screen
// rows matching plan.m. On the rolling path (windowH >= 2, no overlay) a short
// DECSTBM region [1, hR] at the window top streams K+hR feed rows starting at
// row 1: K region scrolls push canvas [from, to) into scrollback once, in
// order, while the last hR feed rows leave window rows [1, hR] holding canvas
// [m.top, m.top+hR). Only screen rows [hR+1, height] (window tail + chrome)
// are diffed against the baseline, so a slice writes O(K+hR) rows rather than
// repainting all windowH window rows on every slice. Overlays (and windowH=1)
// use the legacy top-down push + full window repaint.
// Returns the byte count written to the terminal.
func (c *Compositor) writeDrainSlice(canvas []string, cursor *CursorPos, plan drainSlicePlan, width, height int, clearPending bool) int {
	c.setTracePath("batch-drain")
	buf := &c.batchBuf
	buf.Reset()
	buf.Grow(64 * 1024)
	buf.WriteString("\x1b[?2026h")
	if clearPending {
		buf.WriteString("\x1b[2J\x1b[H\x1b[3J")
	}
	rolling := !c.curOverlay && !c.prevOverlay && plan.windowH >= drainPushRegionH
	more := plan.to < plan.target
	firstRow := c.writeDrainPushPart(buf, canvas, plan, width, rolling)
	if !rolling || !more {
		c.resetScrollRegion(buf)
	}
	c.writeDrainRowsFrom(buf, canvas, plan, width, height, clearPending, firstRow)
	c.appendCursorSeq(buf, cursor, len(canvas), width, plan.m.top, height)
	buf.WriteString("\x1b[?2026l")
	n, _ := c.writeFrame(buf)
	return n
}

// writeDrainPushPart emits the slice's scrollback push and returns the
// 1-indexed first screen row still needing a baseline diff (rows above it are
// already exact).
func (c *Compositor) writeDrainPushPart(buf *strings.Builder, canvas []string, plan drainSlicePlan, width int, rolling bool) int {
	if rolling {
		c.appendDrainRollingPush(buf, canvas, plan, width)
		return drainPushRegionH + 1
	}
	c.appendDrainTopDownPush(buf, canvas, plan, width)
	c.repaintDrainWindowRows(buf, canvas, plan, width)
	return plan.windowH + 1
}

func (c *Compositor) repaintDrainWindowRows(buf *strings.Builder, canvas []string, plan drainSlicePlan, width int) {
	for screenRow := 1; screenRow <= plan.windowH; screenRow++ {
		buf.WriteString(fmt.Sprintf("\x1b[%d;1H\x1b[2K", screenRow))
		if ci, ok := plan.m.canvasRow(screenRow - 1); ok && ci >= 0 && ci < len(canvas) {
			writeRowText(buf, canvas[ci], width)
		}
		c.traceWroteRow(screenRow)
	}
}

// endBatchDrain restores full-screen scrolling when a drain loop exits before
// its final slice (cancelled, superseded, or caught up via shrink).
func (c *Compositor) endBatchDrain() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.regionBot != 0 {
		var buf strings.Builder
		c.resetScrollRegion(&buf)
		_, _ = c.writeFrame(&buf)
	}
}

// writeDrainRowsFrom repaints only changed rows in [firstRow, height] against
// the baseline (chrome plus any window rows not set by the push), except after
// a full wipe where all of them are painted explicitly.
func (c *Compositor) writeDrainRowsFrom(buf *strings.Builder, canvas []string, plan drainSlicePlan, width, height int, clearPending bool, firstRow int) {
	diffable := !clearPending && c.prevW == width && c.prevH == height && c.prevLines != nil
	for screenRow := firstRow; screenRow <= height; screenRow++ {
		cur := ""
		if ci, ok := plan.m.canvasRow(screenRow - 1); ok && ci >= 0 && ci < len(canvas) {
			cur = canvas[ci]
		}
		if diffable {
			prev := prevMappedScreenRow(c.prevLines, screenRow, c.vt, c.prevChromeH, c.prevH)
			if prev == cur {
				continue
			}
			c.emitRowUpdate(buf, screenRow, prev, cur, width)
		} else {
			buf.WriteString(fmt.Sprintf("\x1b[%d;1H\x1b[2K", screenRow))
			writeRowText(buf, cur, width)
		}
		c.traceWroteRow(screenRow)
	}
}

// appendDrainRollingPush pushes exactly canvas [from, to) into terminal
// scrollback through DECSTBM region [1, hR] (hR = drainPushRegionH = 2) and
// leaves screen rows [1, hR] holding canvas [m.top, m.top+hR).
//
// Feed sequence g of length K+hR (K = to-from): g[0..K) = canvas[from..to)
// and g[K..K+hR) = canvas[m.top .. m.top+hR). Starting with cursor at row 1,
// the first hR-1 LFs advance cursor to row hR without scrolling; the next K
// LFs scroll the region K times. Each scroll pushes the region's top row
// (g[0], g[1], …, g[K-1]) into scrollback in order and shifts the window
// up by one, so after the last feed row screen rows [1, hR] hold the final
// hR feed rows = g[K..K+hR). Screen rows below hR are never scrolled.
func (c *Compositor) appendDrainRollingPush(buf *strings.Builder, canvas []string, plan drainSlicePlan, width int) {
	k := plan.to - plan.from
	if k <= 0 {
		return
	}
	c.setScrollRegion(buf, drainPushRegionH)
	buf.WriteString("\x1b[1H")
	for i := 0; i < k+drainPushRegionH; i++ {
		if i > 0 {
			buf.WriteString("\r\n")
		}
		ci := plan.from + i
		if i >= k {
			ci = plan.m.top + (i - k)
		}
		if ci < len(canvas) {
			writeRowText(buf, canvas[ci], width)
		}
	}
	c.traceWroteRow(1)
}

// appendDrainTopDownPush is the top-down region [1, windowH] push used when
// overlays float over the transcript window (overlay rows sit inside m.top's
// window, so a small top band could flush overlay cells or shifted rows) or
// when windowH < drainPushRegionH.
func (c *Compositor) appendDrainTopDownPush(buf *strings.Builder, canvas []string, plan drainSlicePlan, width int) {
	if plan.to <= plan.from {
		return
	}
	c.setScrollRegion(buf, plan.windowH)
	buf.WriteString("\x1b[1;1H")
	for i := plan.from; i < plan.to; i++ {
		if i > plan.from {
			buf.WriteByte('\n')
		}
		buf.WriteString("\r\x1b[2K")
		if i >= 0 && i < len(canvas) {
			writeRowText(buf, canvas[i], width)
		}
	}
	for k := 0; k < plan.windowH; k++ {
		buf.WriteByte('\n')
	}
	c.resetScrollRegion(buf)
}

// finishDrainBaseline updates the compositor diff baseline to the state
// physically committed by the preview/drain writer. prevLines is materialized
// only on ranges (the canvas rows mapped to the screen); all other slots are
// "", which every baseline reader treats as benign.
func (c *Compositor) finishDrainBaseline(canvas []string, mutationGen uint64, to int, m windowMapping, width, height int, ranges [][2]int) {
	c.scrollTop = to
	c.vt = m.top
	c.cursorRow = max(0, len(canvas)-1)
	c.hardwareCursorRow = max(0, len(canvas)-1)
	p := canvasScratch(c.prevLines, len(canvas))
	for _, r := range ranges {
		copy(p[r[0]:r[1]], canvas[r[0]:r[1]])
	}
	c.prevLines = p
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
