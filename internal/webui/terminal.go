// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pijalu/goa/tui"
)

// MaxFrameBytes bounds a single inbound client message. Input and control
// documents are tiny; anything larger is a bug or an attack, never a
// legitimate client.
const MaxFrameBytes = 1 << 20

// pendingInputLimit bounds the keystrokes a VirtualTerminal holds before the
// engine wires its input callback. A tty's own input buffer is finite too, and
// this one is fed by a socket: an unbounded buffer would be a memory-growth
// vector for a client that types into a session that never starts. Bytes past
// the limit are dropped (the overflow is the least valuable part of a burst
// nobody asked the session to interpret yet).
const pendingInputLimit = 4096

// FrameSink receives the frames a VirtualTerminal produces. The Hub is the
// production implementation; tests use a recorder.
type FrameSink interface {
	// Publish hands a frame of the given plane to the sink. It must never
	// block the caller for long: the render loop calls it synchronously.
	Publish(plane Plane, f *Frame)
	// HasClientsFor reports whether a frame of the given plane would reach
	// anyone. A screen nobody is watching still has to be tracked, but it does
	// not have to be diffed, run-collapsed and encoded 30 times a second — the
	// sink is the only thing that knows, so it is the only thing that can say.
	HasClientsFor(plane Plane) bool
}

// VirtualTerminal implements tui.Terminal on top of a CellGrid. The whole TUI
// engine runs against it unchanged: the same Compositor computes the same
// differential byte stream, the bytes land in a virtual screen instead of a
// TTY, and the resulting cell rows are published as frames.
//
// It deliberately never touches the process terminal: no raw mode, no screen
// ownership, no writes to stdout. A browser-reachable session must not fight
// the terminal it was launched from.
type VirtualTerminal struct {
	grid *CellGrid
	sink FrameSink

	// publishMu serializes engine writes + publishes with snapshot creation
	// and client registration. Holding it across frameNo increment, Patches/
	// TakeScrollback AND sink.Publish guarantees seq assignment, shared diff
	// baseline advancement and fan-out happen in one atomic order — a joining
	// client's snapshot cannot slip between a publish's grid diff and its
	// fan-out.
	publishMu sync.Mutex
	// resizePending marks that grid.Resize ran and owes clients ONE
	// authoritative full publish at the new geometry (after layout, never a
	// throwaway pre-layout snapshot). resizeTimer is the coalesced fallback
	// that publishes it only if neither a synchronous callback nor the
	// engine's render loop already did. Guarded by publishMu.
	resizePending bool
	resizeTimer   *time.Timer

	mu       sync.RWMutex
	onInput  func(string)
	onResize func()
	started  bool
	stopped  bool
	// pendingInput holds keystrokes delivered before Start wired onInput.
	// Guarded by mu.
	pendingInput strings.Builder

	frameNo atomic.Uint64
	codec   FrameCodec

	// plane is the DEFAULT plane for clients that attach without naming one
	// (browsers loaded from the page: the server-wide --server-cells choice).
	// A client that negotiates its own plane (a native `goa attach` asking for
	// cells) is served that plane instead. Set once via SetPlane before Start;
	// read without a lock on the render goroutine.
	plane Plane

	// blocksMu guards the block-plane state: the last observed Scene view and
	// the tracker diffing Scene snapshots into wire ops. ObserveScene and
	// publish run on the render goroutine, but AttachFrame (which needs the
	// current journal) runs on transport goroutines.
	blocksMu sync.Mutex
	observed SceneView
	tracker  *BlockTracker
	// overlayShown is the overlay flag of the last shipped blocks-plane
	// frame, and bandShipped the band height it carried: a scene whose band
	// geometry moved without any cell changing (a resize the engine answered
	// with an identical screen) must still ship a band frame, or the page
	// renders its footer one row off.
	overlayShown bool
	bandShipped  int
	// blocksSeq numbers PlaneBlocks frames contiguously: it advances only when
	// a blocks frame is actually shipped, so a suppressed no-op publish (or a
	// cells-only publish) never opens a sequence gap that a blocks client would
	// mistake for a dropped frame. hasSyncedBlocks records that tracker holds
	// the exact baseline at blocksSeq; publishedBlocks records that at least
	// one blocks frame has been broadcast. opLog retains recent frame ops so a
	// client that fell behind by a few frames is caught up with those deltas
	// instead of the whole conversation journal.
	blocksSeq       uint64
	hasSyncedBlocks bool
	publishedBlocks bool
	cursorShipped   Cursor
	titleShipped    string
	opLog           blocksOpLog
	// syncedBlocks records the last Scene.Blocks slice synced into tracker.
	// Scene.Blocks snapshots from tui are immutable after publication (built
	// into fresh backing arrays on rebuild), so an unchanged slice header is
	// an O(1) proof the tracker baseline is already current and skips an
	// O(history) BlockTracker.Sync pass on every band repaint between scene
	// observations. Guarded by blocksMu; reset when tracker is replaced.
	syncedBlocks      []tui.SceneBlock
	syncedBlocksValid bool
}

// SceneView is the part of a Scene the block plane consumes, normalised for
// shipping: the block snapshot, the pinned chrome height, and the band
// extension the overlay window above chrome adds.
type SceneView struct {
	Blocks []tui.SceneBlock
	// Chrome is the pinned bottom-chrome row count.
	Chrome int
	// BandExtra is how many rows ABOVE the chrome band the page must render
	// as part of the band (the input-capturing overlay window, or the
	// autocomplete popup riding on top of the band).
	BandExtra int
	// Overlay is true while an input-capturing overlay (selector, confirm)
	// owns the bottom live window: the page marks overlay-mode so #grid flows
	// non-sticky after #blocks while keeping the --chrome band height.
	Overlay bool
	// Width is the width the header art was rendered at.
	Width int
}

var _ tui.SceneObserver = (*VirtualTerminal)(nil)

// ObserveScene implements tui.SceneObserver. It captures what the block
// plane needs from the Scene before the compositor consumes it. Cheap: the
// block slice is shared, the overlay math walks only the overlay layers.
//
// It runs unconditionally — whether any blocks client is attached right now
// is a hub question the render goroutine must not answer mid-frame: the
// observation must always describe the scene the compositor is about to
// consume, or a blocks client attaching later would receive a journal whose
// baseline does not match any shipped state.
func (v *VirtualTerminal) ObserveScene(scene *tui.Scene) {
	if scene == nil {
		return
	}
	view := SceneView{
		Blocks:  scene.Blocks,
		Chrome:  scene.ChromeHeight,
		Overlay: scene.OverlayCapturesInput,
		Width:   scene.BlockWidth,
	}
	view.BandExtra = scene.BlocksBandExtra()
	v.blocksMu.Lock()
	v.observed = view
	v.blocksMu.Unlock()
}

// SetPlane selects the DEFAULT plane for clients that attach without naming
// one. It must be called before the engine starts rendering.
func (v *VirtualTerminal) SetPlane(p Plane) {
	v.plane = p
	if p == PlaneBlocks && v.tracker == nil {
		v.tracker = NewBlockTracker()
		v.syncedBlocksValid = false
	}
}

// DefaultPlane reports the plane clients that do not negotiate are served.
func (v *VirtualTerminal) DefaultPlane() Plane { return v.plane }

var _ tui.ScrollbackConsumer = (*VirtualTerminal)(nil)

// WantsScrollbackReemit implements tui.ScrollbackReemitter. The browser
// transcript is a plain row list built from the shipped scrollback batches; it
// cannot reflow itself the way a real terminal does, and the grid wipes its
// retained history on every geometry change (CellGrid.Resize) expecting the
// compositor's full re-emit at the new width as the replacement batch. Same
// audience as ConsumesScrollback: with no cells client attached there is no
// transcript to rebuild, so the cheaper in-place resize repaint suffices.
func (v *VirtualTerminal) WantsScrollbackReemit() bool {
	return v.ConsumesScrollback()
}

// ConsumesScrollback implements tui.ScrollbackConsumer. The cells plane reads
// cell scrollback (TakeScrollback); blocks-plane clients render history from
// Scene blocks and ignore scrollback messages. While only blocks clients are
// attached (and cells is not the default plane), pushing tens of thousands of
// replay rows through ANSI into emulator scrollback has no reader.
func (v *VirtualTerminal) ConsumesScrollback() bool {
	if v.plane == PlaneCells {
		return true
	}
	v.mu.RLock()
	sink := v.sink
	v.mu.RUnlock()
	return sink != nil && sink.HasClientsFor(PlaneCells)
}

var _ tui.BatchPreviewBlocks = (*VirtualTerminal)(nil)

// DeferPreviewBlocks implements tui.BatchPreviewBlocks. While no cells client
// consumes terminal scrollback, blocks-plane history is rendered from blocks,
// so preview frames only need band geometry updates — exporting and diffing
// tens of thousands of partial blocks on every preview would be pure waste.
func (v *VirtualTerminal) DeferPreviewBlocks() bool {
	return !v.ConsumesScrollback()
}

// ObservePreviewScene implements tui.BatchPreviewBlocks. It refreshes chrome,
// overlay and band geometry (so band cell patches stay aligned during preview)
// while preserving the last published Blocks and tracker baseline untouched.
func (v *VirtualTerminal) ObservePreviewScene(scene *tui.Scene) {
	if scene == nil {
		return
	}
	v.blocksMu.Lock()
	defer v.blocksMu.Unlock()
	view := v.observed
	view.Chrome = scene.ChromeHeight
	view.Overlay = scene.OverlayCapturesInput
	view.Width = scene.BlockWidth
	view.BandExtra = scene.BlocksBandExtra()
	v.observed = view
}

var _ tui.Terminal = (*VirtualTerminal)(nil)

// NewVirtualTerminal creates a virtual screen of cols×rows with no sink
// attached (set one with SetSink before Start, or pass it to NewServer).
func NewVirtualTerminal(cols, rows int) *VirtualTerminal {
	if cols <= 0 {
		cols = DefaultCols
	}
	if rows <= 0 {
		rows = DefaultRows
	}
	vt := &VirtualTerminal{grid: NewCellGrid(cols, rows)}
	// Revision 1 is the initial screen. Starting at 1 rather than 0 keeps "the
	// client holds nothing" (since=0) distinguishable from "the client holds the
	// first screen it was ever sent" (since=1), which is what makes a resume
	// answerable.
	vt.frameNo.Store(1)
	vt.blocksSeq = 1
	return vt
}

// Grid exposes the authoritative cell grid (the /text mirror and tests read it
// directly).
func (v *VirtualTerminal) Grid() *CellGrid { return v.grid }

// SetSink attaches (or detaches, with nil) the frame sink.
func (v *VirtualTerminal) SetSink(s FrameSink) {
	v.mu.Lock()
	v.sink = s
	v.mu.Unlock()
}

// Start stores the engine's input and resize callbacks. Unlike
// ProcessTerminal it acquires no raw mode and claims no screen: there is no
// TTY behind it.
//
// Keystrokes that arrived first are replayed through the callback now, in
// order: a page can attach and type as soon as the listener is up, which is a
// few milliseconds before the session's terminal exists, and those bytes must
// not vanish (a tty holds typed bytes until a reader arrives; so does this).
func (v *VirtualTerminal) Start(onInput func(string), onResize func()) {
	v.mu.Lock()
	v.onInput, v.onResize = onInput, onResize
	v.started = true
	v.stopped = false
	pending := v.pendingInput.String()
	v.pendingInput.Reset()
	v.mu.Unlock()

	if pending != "" {
		v.dispatch(onInput, pending)
	}
}

// Stop detaches from the sink. The grid is left intact so a late reader can
// still inspect the final screen.
func (v *VirtualTerminal) Stop() {
	v.mu.Lock()
	if v.stopped {
		v.mu.Unlock()
		return
	}
	v.stopped = true
	v.onInput, v.onResize = nil, nil
	// The session is over: keystrokes typed into it now have no engine to
	// reach, and must not be replayed into a future session either.
	v.pendingInput.Reset()
	v.mu.Unlock()
	v.SetSink(nil)
	v.publishMu.Lock()
	if v.resizeTimer != nil {
		v.resizeTimer.Stop()
		v.resizeTimer = nil
	}
	v.resizePending = false
	v.publishMu.Unlock()
}

// Write feeds compositor output into the grid and publishes a frame when the
// screen actually moved.
func (v *VirtualTerminal) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	v.WriteString(string(p))
	return len(p), nil
}

// WriteString is Write for a string.
func (v *VirtualTerminal) WriteString(s string) {
	if s == "" {
		return
	}
	v.publishMu.Lock()
	defer v.publishMu.Unlock()
	if !v.grid.Process(s) && !v.resizePending {
		return
	}
	// publishLocked upgrades to a full frame and consumes resizePending, so
	// the engine's first post-layout render publishes the ONE authoritative
	// resize frame instead of an incremental diff against a blank baseline.
	v.publishLocked(false)
}

// Size reports the virtual screen geometry.
func (v *VirtualTerminal) Size() (width, height int) { return v.grid.Size() }

// SetRaw is a no-op: there is no terminal to put in raw mode. The returned
// restore func is safe to call.
func (v *VirtualTerminal) SetRaw() (func(), error) { return func() {}, nil }

// HideCursor hides the caret carried by subsequent frames.
func (v *VirtualTerminal) HideCursor() {
	v.publishMu.Lock()
	defer v.publishMu.Unlock()
	if v.grid.Cursor().Visible {
		v.grid.SetCursorVisible(false)
		v.publishLocked(true)
	}
}

// ShowCursor shows the caret carried by subsequent frames.
func (v *VirtualTerminal) ShowCursor() {
	v.publishMu.Lock()
	defer v.publishMu.Unlock()
	if !v.grid.Cursor().Visible {
		v.grid.SetCursorVisible(true)
		v.publishLocked(true)
	}
}

// ClearScreen blanks the grid and publishes a full repaint.
func (v *VirtualTerminal) ClearScreen() {
	v.publishMu.Lock()
	defer v.publishMu.Unlock()
	v.grid.Clear()
	v.publishLocked(true)
}

// SetTitle records the window title; it rides the next frame so the browser
// can set document.title.
func (v *VirtualTerminal) SetTitle(title string) {
	v.publishMu.Lock()
	defer v.publishMu.Unlock()
	if v.grid.Title() == title {
		return
	}
	v.grid.SetTitle(title)
	v.publishLocked(false)
}

// resizePublishDelay is the fallback wait before publishing a pending
// resize snapshot when no render has done so. It sits past one engine frame
// interval (33ms) so the engine's post-layout render normally ships the one
// authoritative frame first, while a resize without an engine render still
// reaches attached clients promptly.
const resizePublishDelay = 50 * time.Millisecond

// Resize changes the virtual screen geometry and fires the engine's resize
// callback — the same signal SIGWINCH delivers for a real terminal, so the
// engine's geometry-reset full-repaint path is reused unchanged.
//
// The pre-layout full publish is deliberately gone: layout is applied on the
// engine's next render (cb only marks renderDirty on TUI), so publishing here
// before layout sent clients a throwaway snapshot immediately superseded by a
// second one. Instead resizePending marks that ONE full frame at the new
// geometry is owed: a synchronous cb render publishes it inside WriteString,
// the engine's async render publishes it on its next frame, and a coalesced
// fallback timer covers callbacks/render loops that publish nothing at all.
// Unchanged geometry is a strict no-op (no replacePending, no callback, no
// frame).
func (v *VirtualTerminal) Resize(cols, rows int) {
	cols, rows = clampSize(cols, rows)
	v.publishMu.Lock()
	if !v.resizeChanged(cols, rows) {
		v.publishMu.Unlock()
		return
	}
	v.grid.Resize(cols, rows)
	v.resizePending = true
	v.publishMu.Unlock()

	v.mu.RLock()
	cb := v.onResize
	v.mu.RUnlock()
	if cb != nil {
		cb()
	}

	v.publishMu.Lock()
	if v.resizePending {
		if v.resizeTimer != nil {
			v.resizeTimer.Stop()
		}
		v.resizeTimer = time.AfterFunc(resizePublishDelay, v.publishPendingResize)
	}
	v.publishMu.Unlock()
}

// publishPendingResize runs on the coalesced fallback timer and ships the
// owed resize frame only when nothing has shipped it yet.
func (v *VirtualTerminal) publishPendingResize() {
	v.publishMu.Lock()
	defer v.publishMu.Unlock()
	if !v.resizePending {
		return
	}
	// resizePending still upgrades the cells frame to a full snapshot inside
	// publishLocked; blocks follows its normal band/ops delta rules.
	v.publishLocked(false)
}

// resizeChanged reports whether the requested geometry differs from the
// current one. Out-of-range values are still "changed" — the grid clamps them
// and the first frame already carries the clamped size.
func (v *VirtualTerminal) resizeChanged(cols, rows int) bool {
	cc, cr := v.grid.Size()
	return cc != cols || cr != rows
}

// Input delivers raw terminal bytes from a transport to the engine, exactly as
// a real keyboard read would. Panics from the engine's handler are contained:
// one bad key must not kill the transport goroutine.
//
// Before the engine has started, the bytes are held (bounded) instead of
// dropped and replayed by Start: the listener accepts clients the moment it
// binds, a few milliseconds before the session wires its input callback, and a
// page that connects in that window must not lose what the user typed.
func (v *VirtualTerminal) Input(s string) {
	if s == "" {
		return
	}

	v.mu.Lock()
	cb := v.onInput
	if cb == nil {
		// Not started yet: hold the bytes for Start. A stopped terminal holds
		// nothing — there is no session left to type into.
		if !v.stopped && v.pendingInput.Len() < pendingInputLimit {
			room := pendingInputLimit - v.pendingInput.Len()
			if len(s) > room {
				s = s[:room]
			}
			v.pendingInput.WriteString(s)
		}
		v.mu.Unlock()
		return
	}
	v.mu.Unlock()

	v.dispatch(cb, s)
}

func (v *VirtualTerminal) dispatch(cb func(string), s string) {
	defer func() { _ = recover() }()
	cb(s)
}

// publish builds and ships a frame to every plane that has an audience. full
// forces every row into the patch set (used after a geometry change or a
// screen clear).
//
// With nobody attached on either plane the frame is not built at all: the
// dirty marks are dropped and the grid keeps tracking its screen, so the next
// client to attach gets an authoritative full snapshot (which is what an
// attach does anyway) instead of the server spending a diff, a run collapse
// and a JSON encode per engine frame on a screen no one can see.
//
// Each plane is served its own document for the same screen: the cells plane
// ships row patches plus the transcript batch; the blocks plane ships band
// cells plus block deltas. The row patches are taken from the grid EXACTLY
// once per publish (the dirty set is drained by whoever asks first) and
// shared by both planes — the blocks plane filters them down to the chrome
// band. Each plane numbers its own shipped frames (cells by grid revision,
// blocks contiguously over shipped blocks frames) so frames skipped on one
// plane never look like drops on the other.
//
// The blocks-plane tracker baseline still advances on every publish — shipped
// or not — so a later attach's journal and the ops that follow it always
// agree.
func (v *VirtualTerminal) publish(full bool) {
	v.publishMu.Lock()
	defer v.publishMu.Unlock()
	v.publishLocked(full)
}

// publishLocked runs one publish. Callers must hold publishMu.
func (v *VirtualTerminal) publishLocked(full bool) {
	v.mu.RLock()
	sink := v.sink
	v.mu.RUnlock()
	if sink == nil {
		v.resizePending = false
		return
	}
	cells := sink.HasClientsFor(PlaneCells)
	blocks := sink.HasClientsFor(PlaneBlocks)
	// Only a cells plane reads cell scrollback; blocks-plane clients get the
	// transcript from Scene blocks. Skipping scrollback retention while no cells
	// client watches avoids allocating and filling thousands of CellAttrs rows
	// that would only be evicted unread.
	v.grid.SetScrollbackStorage(v.plane == PlaneCells || cells)
	if !cells && !blocks {
		v.grid.DiscardChanges()
		v.resizePending = false
		return
	}
	// A pending geometry resize owes CELLS clients one full-grid frame at the
	// new size (blank rows omitted by a blank-baseline diff would leave stale
	// cells on screen). Blocks clients follow their own band/ops diff and
	// bandMoved checks — forcing Full on a band frame would reset cells a
	// blocks band frame never repaints.
	cellsFull := full || v.resizePending
	v.resizePending = false
	seq := v.frameNo.Add(1)
	var patches []RowPatch
	// taken records that the grid's dirty marks have been drained by a plane
	// already. It cannot be inferred from patches == nil: a STATE-ONLY frame
	// (nothing but the cursor moved) legitimately carries no row patches, and
	// the blocks plane below must reuse that empty set rather than ask the grid
	// again — a second Patches call finds nothing marked and falls back to
	// comparing the whole screen (bugs.md B20).
	taken := false
	if cells {
		if cellsFull {
			patches = v.grid.FullPatches()
		} else {
			patches = v.grid.Patches()
		}
		taken = true
		frame := NewFrame(seq, v.grid, patches, v.grid.Title(), cellsFull)
		// Rows that scrolled off since the last publish ride this frame: the
		// transport emits them as a separate "scrollback" message so the client
		// can keep a transcript without disturbing the live grid. A batch that
		// REPLACES the transcript — the scrollback was wiped before the whole
		// history was re-emitted at a new width — is marked as such, or the
		// browser would append a second copy of what it already holds (bugs.md
		// B2).
		batch := v.grid.TakeScrollback()
		frame.Scrollback = batch.Rows
		frame.ScrollbackReplace = batch.Replace
		sink.Publish(PlaneCells, frame)
	}
	if blocks {
		// The dirty set is drained by whoever asked first: when a cells frame
		// already took the grid's patches the blocks plane reuses that set and
		// filters it; otherwise it asks for chrome-band rows only.
		v.publishBlocksFrame(full, patches, !taken)
	}
}

// publishBlocksFrame ships one blocks-plane frame: chrome band cells + block
// deltas. patches are this publish's row patches (already taken from the grid
// exactly once — see publish).
//
// A publish that changes nothing a blocks client renders (no block ops, no
// chrome-band patches, cursor, title, band or overlay unchanged) is not sent at
// all and does not advance blocksSeq. During a batch drain most engine frames
// move transcript cells only, which the blocks plane never paints; shipping
// them anyway filled the small socket queues with empty frames whose drops
// forced full-journal resyncs.
func (v *VirtualTerminal) publishBlocksFrame(full bool, patches []RowPatch, bandOnly bool) {
	cur := v.grid.Cursor()
	title := v.grid.Title()

	v.blocksMu.Lock()
	view := v.observed
	ops := v.syncTrackerLocked(view.Blocks)
	v.hasSyncedBlocks = true
	overlay := view.Overlay
	band := view.Chrome + view.BandExtra
	entering, leaving := overlay && !v.overlayShown, !overlay && v.overlayShown
	// A band-geometry change must ship even when no cell moved — otherwise a
	// resize answered by an identical screen leaves the page's footer window
	// one row off (the synchronous resize publish carries the PREVIOUS
	// frame's scene view; the corrected one arrives on the next engine frame,
	// which may be a no-op).
	bandMoved := band != v.bandShipped
	full = full || entering || leaving || bandMoved

	_, rows := v.grid.Size()
	if bandOnly {
		patchTop := 0
		if !overlay {
			patchTop = rows - band
		}
		patches = v.grid.BandPatches(patchTop, full)
	} else if !overlay {
		patches = filterRows(patches, rows-band)
	}
	if v.blocksFrameIsNoOpLocked(full, ops, patches, cur, title) {
		v.blocksMu.Unlock()
		return
	}

	v.overlayShown = overlay
	v.bandShipped = band
	v.cursorShipped = cur
	v.titleShipped = title
	v.publishedBlocks = true
	v.blocksSeq++
	seq := v.blocksSeq
	v.opLog.add(seq, ops)
	v.blocksMu.Unlock()

	frame := NewFrame(seq, v.grid, patches, title, full)
	frame.Cursor = cur
	frame.Chrome = band
	frame.Overlay = overlay
	frame.Blocks = ops
	v.mu.RLock()
	sink := v.sink
	v.mu.RUnlock()
	if sink != nil {
		sink.Publish(PlaneBlocks, frame)
	}
}

// blocksFrameIsNoOpLocked reports whether a publish carries nothing a blocks
// client has not already received. Callers hold blocksMu.
func (v *VirtualTerminal) blocksFrameIsNoOpLocked(full bool, ops []BlockOp, patches []RowPatch, cur Cursor, title string) bool {
	return v.publishedBlocks && !full && len(ops) == 0 && len(patches) == 0 &&
		cur == v.cursorShipped && title == v.titleShipped
}

// filterRows keeps only the patches at or below top (the chrome band). The
// transcript rows above it are represented by the block plane, never by cells.
func filterRows(patches []RowPatch, top int) []RowPatch {
	if top <= 0 {
		return patches
	}
	var out []RowPatch
	for _, p := range patches {
		if p.Row >= top {
			out = append(out, p)
		}
	}
	return out
}

// syncTrackerLocked advances the tracker to the snapshot and returns the ops
// a client still needs. Callers hold blocksMu.
func (v *VirtualTerminal) syncTrackerLocked(blocks []tui.SceneBlock) []BlockOp {
	if v.tracker == nil {
		v.tracker = NewBlockTracker()
		v.syncedBlocksValid = false
	}
	if v.syncedBlocksValid && sameObservedBlockSlice(v.syncedBlocks, blocks) {
		return nil
	}
	ops := v.tracker.Sync(blocks)
	v.syncedBlocks = blocks
	v.syncedBlocksValid = true
	return ops
}

// sameObservedBlockSlice reports whether a and b are the same immutable
// snapshot slice backing. Holding syncedBlocks (and &a[0]) in v keeps the
// backing array alive so the address cannot be recycled by the GC.
func sameObservedBlockSlice(a, b []tui.SceneBlock) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	return &a[0] == &b[0]
}

// PublishFull ships a full-snapshot frame — what a newly attached client gets
// as its first frame.
func (v *VirtualTerminal) PublishFull() {
	v.publish(true)
}

// PublishBandScene publishes observed Scene block deltas and chrome band
// patches, suppressing no-op frames via the normal blocks diff checks.
// Band-only frames call it after painting so block or band-geometry updates
// ship even when no band cell needed rewriting. Implements
// tui.BandScenePublisher.
func (v *VirtualTerminal) PublishBandScene() {
	v.publish(false)
}

// FullFrame builds (without publishing or consuming anything) a frame
// carrying the whole current screen and retained scrollback — what a joining,
// reconnecting or resyncing cells-plane client receives.
//
// It is strictly non-mutating: g.prev, stateDirty, sentScrollback,
// replacePending and emulator dirty marks are all left untouched, so building
// a snapshot for one client never steals pending deltas or transcript rows
// from clients that are already attached.
//
// It reports the grid's *current* published revision (v.Seq()) rather than
// consuming a new one: only an actual publish advances the revision.
func (v *VirtualTerminal) FullFrame() *Frame {
	v.grid.SetScrollbackStorage(true)
	f := NewFrame(v.Seq(), v.grid, v.grid.SnapshotPatches(), v.grid.Title(), true)
	// A joining client gets the retained transcript as its replacement
	// baseline. ScrollbackReplace stays true even when 0 rows are retained so
	// the wire still carries sbr:true and clears stale client transcript rows.
	batch := v.grid.SnapshotScrollback()
	f.Scrollback = batch.Rows
	f.ScrollbackReplace = true
	return f
}

// attachClientSnapshot flushes any unpublished cells deltas to existing cells
// clients (so the shared diff baseline and scrollback mark match what this
// snapshot shows), then builds, enqueues and registers the joining client's
// snapshot atomically w.r.t. both concurrent publishes and hub fan-out. The
// client's first payload is therefore always its snapshot, and every hub
// delta after it is ordered and contiguous.
func (v *VirtualTerminal) attachClientSnapshot(client Client, hub *Hub, plane Plane) (detach func(), mode AttachMode, snap *Frame) {
	v.publishMu.Lock()
	defer v.publishMu.Unlock()
	if plane != PlaneBlocks {
		v.prepareCellsSnapshotLocked()
	}
	return hub.AttachWithSnapshot(client, plane, func() *Frame {
		return v.AttachFrame(plane)
	})
}

// prepareCellsSnapshotLocked aligns g.prev, sentScrollback and stateDirty with
// the current grid without losing anything any existing cells client is owed.
// Callers must hold publishMu (which also excludes concurrent WriteString
// grid mutations).
func (v *VirtualTerminal) prepareCellsSnapshotLocked() {
	if v.sink != nil && v.sink.HasClientsFor(PlaneCells) {
		if v.grid.hasUnshippedChanges() {
			v.publishLocked(false)
		}
		return
	}
	// Nobody on the cells plane is connected to hold g.prev: advance the
	// baseline and shipped scrollback mark directly so future deltas diff
	// against exactly what this snapshot carries.
	v.grid.FullPatches()
	v.grid.TakeScrollback()
	if v.sink == nil || !v.sink.HasClientsFor(PlaneBlocks) {
		// No attached client needs a resize fan-out at all: the joining client
		// receives its authoritative FullFrame snapshot right after this.
		v.resizePending = false
	}
}

// sendResyncTo answers a hello under the publish lock so a resync frame cannot
// interleave between a publish's grid diff and its fan-out. It returns the
// frame sent (if due) and whether one was due.
func (v *VirtualTerminal) sendResyncTo(client Client, plane Plane, since uint64) (*Frame, bool) {
	v.publishMu.Lock()
	defer v.publishMu.Unlock()
	if plane != PlaneBlocks {
		if since != 0 && since == v.Seq() {
			return nil, false
		}
		v.prepareCellsSnapshotLocked()
		f := v.FullFrame()
		sendFrame(client, f)
		return f, true
	}
	f, due := v.Resync(plane, since)
	if due {
		sendFrame(client, f)
	}
	return f, due
}

// AttachFrame is the authoritative snapshot a NEW client receives, in the
// plane it attached with: in the cells plane that is FullFrame (whole grid +
// scrollback); in the blocks plane it is the chrome band plus the full block
// journal, because the conversation reaches the page as blocks, not as cells.
func (v *VirtualTerminal) AttachFrame(plane Plane) *Frame {
	if plane != PlaneBlocks {
		return v.FullFrame()
	}
	return v.blocksJournalFrame()
}

// blocksJournalFrame returns the full blocks journal at the current blocksSeq.
// It does not advance the tracker baseline past blocksSeq: doing so would hand
// this one client block changes that existing clients — still holding
// blocksSeq — would never receive on their next delta.
func (v *VirtualTerminal) blocksJournalFrame() *Frame {
	v.blocksMu.Lock()
	v.ensureBlocksBaselineLocked()
	seq := v.blocksSeq
	ops := v.tracker.Journal()
	chrome := v.observed.Chrome + v.observed.BandExtra
	overlay := v.observed.Overlay
	v.blocksMu.Unlock()
	return v.newBlocksSnapshotFrame(seq, ops, chrome, overlay)
}

// ensureBlocksBaselineLocked aligns the tracker baseline with blocksSeq once,
// before any publish has synced it (an attach can arrive before the first
// publish). Callers hold blocksMu.
func (v *VirtualTerminal) ensureBlocksBaselineLocked() {
	if !v.hasSyncedBlocks {
		v.syncTrackerLocked(v.observed.Blocks)
		v.hasSyncedBlocks = true
	}
}

// newBlocksSnapshotFrame builds a self-contained blocks frame from ops plus
// the current chrome band patches and cursor (Full=true: applying it brings
// the client's lastSeq to seq and its view to this snapshot without another
// gap-driven resync).
func (v *VirtualTerminal) newBlocksSnapshotFrame(seq uint64, ops []BlockOp, chrome int, overlay bool) *Frame {
	// Non-mutating snapshot: a blocks attach or resync must not overwrite the
	// shared cells diff baseline g.prev and hide pending deltas from cells clients.
	patches := v.grid.SnapshotPatches()
	_, rows := v.grid.Size()
	if !overlay {
		patches = filterRows(patches, rows-chrome)
	}
	f := NewFrame(seq, v.grid, patches, v.grid.Title(), true)
	f.Chrome = chrome
	f.Overlay = overlay
	f.Blocks = ops
	return f
}

// Resync decides what a client that announced the revision it holds must be
// sent, in the plane it watches. A client whose seq matches the plane's latest
// shipped revision is already showing the truth and is sent nothing. A blocks
// client only a few frames behind is sent just the ops it missed (plus current
// band patches); only a client too far behind for the recent-op log, holding
// nothing, or ahead of a reset grid receives the whole journal.
func (v *VirtualTerminal) Resync(plane Plane, since uint64) (*Frame, bool) {
	if plane == PlaneBlocks {
		return v.resyncBlocks(since)
	}
	if since != 0 && since == v.Seq() {
		return nil, false
	}
	return v.AttachFrame(plane), true
}

func (v *VirtualTerminal) resyncBlocks(since uint64) (*Frame, bool) {
	v.blocksMu.Lock()
	cur := v.blocksSeq
	if since != 0 && since == cur {
		v.blocksMu.Unlock()
		return nil, false
	}
	chrome := v.observed.Chrome + v.observed.BandExtra
	overlay := v.observed.Overlay
	ops, catchUp := v.opLog.opsSince(since, cur)
	if !catchUp {
		v.ensureBlocksBaselineLocked()
		ops = v.tracker.Journal()
	}
	v.blocksMu.Unlock()
	return v.newBlocksSnapshotFrame(cur, ops, chrome, overlay), true
}

// Seq reports the last frame number published.
func (v *VirtualTerminal) Seq() uint64 { return v.frameNo.Load() }

// EncodeFrame exposes the codec used for frames, so the transports share one
// wire format.
func (v *VirtualTerminal) EncodeFrame(f *Frame) ([]byte, error) { return v.codec.EncodeFrame(f) }
