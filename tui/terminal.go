// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/term"
)

// Terminal defines the interface for terminal I/O.
type Terminal interface {
	Start(onInput func(string), onResize func())
	Stop()
	Write(p []byte) (n int, err error)
	WriteString(s string)
	Size() (width, height int)
	SetRaw() (restore func(), err error)
	HideCursor()
	ShowCursor()
	ClearScreen()
	SetTitle(title string)
	io.Writer
}

// SceneObserver is an optional Terminal extension: a terminal that wants the
// protocol-free Scene each frame is built from (the web block plane consumes
// it to ship semantic blocks instead of re-parsing compositor bytes). The TUI
// notifies it from renderOneFrame, before the compositor takes the scene.
type SceneObserver interface {
	ObserveScene(scene *Scene)
}

// ScrollbackConsumer is an optional Terminal extension for terminals that serve
// different planes (such as WebUI's cell and blocks planes). It reports whether
// any attached audience consumes terminal scrollback rows. When it reports
// false, session-restore batch drain skips pushing the off-screen backlog into
// emulator scrollback and commits one final window frame instead; the semantic
// transcript still reaches blocks clients via SceneObserver.
type ScrollbackConsumer interface {
	ConsumesScrollback() bool
}

// BatchPreviewBlocks is an optional Terminal extension for block-plane
// terminals. When DeferPreviewBlocks reports true during batch preview, the TUI
// skips exporting transient conversation blocks on preview snapshots and calls
// ObservePreviewScene instead of ObserveScene so chrome/band geometry updates
// without shipping partial block histories. The complete block set is delivered
// once via ObserveScene when batch commit runs.
type BatchPreviewBlocks interface {
	DeferPreviewBlocks() bool
	ObservePreviewScene(scene *Scene)
}

// BandScenePublisher is an optional Terminal extension for block-plane
// terminals that ship transcript blocks via SceneObserver and paint only the
// bottom chrome band into the cell grid. PublishBandScene flushes observed block
// deltas and band patches even when a frame wrote no cell bytes.
type BandScenePublisher interface {
	PublishBandScene()
}

// screenOwnerCount tracks live ProcessTerminal sessions holding raw mode —
// i.e. a full-screen TUI currently owns the display. While it is non-zero,
// stray process-level writes to stdout/stderr (macOS libmalloc warnings such
// as "MallocStackLogging: can't turn off ...", C libraries, child processes
// inheriting fd 2) must NOT reach the TTY: they bypass Go entirely and
// corrupt the differential frame. The internal/app crash-log tee consults
// OwnsScreen to decide whether to forward captured stderr to the terminal
// or only to the log file.
var screenOwnerCount atomic.Int64

// OwnsScreen reports whether a full-screen terminal session currently owns
// the display (raw mode acquired by a ProcessTerminal).
func OwnsScreen() bool { return screenOwnerCount.Load() > 0 }

// claimScreen/releaseScreen bracket raw-mode ownership. Counter-based so
// overlapping sessions (e.g. a restarted TUI before the old one fully
// stops) resolve correctly.
func claimScreen()   { screenOwnerCount.Add(1) }
func releaseScreen() { screenOwnerCount.Add(-1) }

// ProcessTerminal implements Terminal with raw mode and Kitty keyboard protocol.
type ProcessTerminal struct {
	fd        int
	onInput   func(string)
	onResize  func()
	restore   func()
	restoreCP func() // restores the console output code page (Windows only)
	running   bool
	done      chan struct{}
	stopOnce  sync.Once // makes Stop idempotent and race-free across concurrent callers

	// screenClaimed records that Start acquired raw mode and claimed screen
	// ownership, so Stop releases it exactly once (even on partial paths).
	screenClaimed bool

	// lastGoodSize caches the most recent plausible terminal size. The
	// TIOCGWINSZ ioctl can transiently fail (or return a degenerate size) on
	// a real terminal — e.g. during a SIGWINCH race or an emulator resize
	// burst — and Size() would otherwise fall back to 80x24 for a single
	// frame. That one-frame blip makes the compositor take its
	// resize/full-repaint path and repaint the header (the "Mascot
	// redraw" regression: the logo flashing mid-session during a tool call).
	// A transient misread is indistinguishable from a real resize at the
	// compositor, so Size() filters it at the source.
	lastGoodW int
	lastGoodH int
	sizeMu    sync.Mutex

	// Persistent input buffer — accumulates partial sequences across reads
	stdinBuffer *StdinBuffer

	// Kitty keyboard protocol
	mu           sync.Mutex
	kittyActive  bool
	protoPending atomic.Bool
	protoBuf     string // buffer for split protocol responses
	protoTimer   *time.Timer

	// escapeDebounce handles the classic Escape-vs-CSI-start ambiguity.
	// When a single 0x1b byte arrives, we wait briefly for more bytes
	// before treating it as an Escape key press. If completing bytes
	// arrive in time, the sequence is merged and forwarded as one.
	escapePending atomic.Bool
	escapeTimer   *time.Timer
	escapeMu      sync.Mutex
}

// NewProcessTerminal creates a ProcessTerminal.
func NewProcessTerminal() *ProcessTerminal {
	return &ProcessTerminal{
		fd:          int(os.Stdin.Fd()),
		stdinBuffer: NewStdinBuffer(),
	}
}

// Start enters raw mode, enables bracketed paste, queries Kitty protocol.
// If raw mode setup fails (e.g., not a terminal), the read loop still starts
// so the application can process keyboard input from pipes or other sources.
func (t *ProcessTerminal) Start(onInput func(string), onResize func()) {
	t.stopOnce = sync.Once{}
	t.onInput = onInput
	t.onResize = onResize
	t.done = make(chan struct{})

	restore, err := t.SetRaw()
	if err == nil {
		t.restore = restore
		t.running = true
		// Raw mode acquired: a full-screen session owns the display from
		// here until Stop. Stray fd-level writes must be kept off the TTY
		// (see OwnsScreen).
		t.screenClaimed = true
		claimScreen()
		t.stdinBuffer = NewStdinBuffer()

		// Enable Windows VT input (no-op on other platforms)
		enableWindowsVTInput()

		// Enable Windows VT output processing so the console interprets our
		// ANSI/VT byte stream (no-op on other platforms; silently degrades on
		// pre-1903 conhost where VT output is unavailable).
		enableWindowsVTOutput()

		// Switch the console output code page to UTF-8 so the mascot/header
		// art renders correctly on consoles with a legacy OEM code page.
		// The returned restore runs in Stop (no-op seam on other platforms).
		t.restoreCP = setWindowsUTF8OutputCP()

		// Disable auto-wrap (DECAWM) for the session. The compositor positions
		// every row by absolute CUP and truncates content to the terminal width,
		// so auto-wrap provides nothing — and it is actively harmful: a row
		// exactly `width` columns fills the last column and leaves the terminal
		// in a pending-wrap state, so the next line-feed or write wraps onto an
		// extra row and every subsequent compositor row index is off by one
		// (the scrollback line-duplication in). Stop re-enables it
		// (\x1b[?7h) so the parent shell wraps normally.
		os.Stdout.WriteString("\x1b[?7l")

		// Enable bracketed paste mode
		os.Stdout.WriteString("\x1b[?2004h")

		// Query Kitty keyboard protocol
		t.queryKitty()
	}

	// Always start the read loop — even without raw mode, this allows
	// processing commands from pipes and non-terminal stdin.
	go t.readLoop()
}

// queryKitty sends the Kitty keyboard protocol query and starts negotiation.
// Query: ESC [ > flags u  ESC [ ? u  ESC [ c
// flags = 1 (disambiguate) — keeps Ctrl+Enter (\x1b[13;5u) distinct
// queryKitty sends the Kitty keyboard protocol query and starts negotiation.
// Query: ESC [ > flags u  ESC [ ? u  ESC [ c
// flags = 7 (1|2|4 = disambiguate + event types + alternate keys).
func (t *ProcessTerminal) queryKitty() {
	t.mu.Lock()
	t.protoPending.Store(true)
	t.protoBuf = ""
	t.mu.Unlock()
	os.Stdout.WriteString("\x1b[>7u\x1b[?u\x1b[c")

	// Fallback timer: if no response within 150ms, assume no Kitty support.
	t.protoTimer = time.AfterFunc(150*time.Millisecond, func() {
		if !t.protoPending.Load() {
			return
		}
		t.protoPending.Store(false)
		t.enableModifyOtherKeys()
	})
}

func (t *ProcessTerminal) enableModifyOtherKeys() {
	if !t.running || t.kittyActive {
		return
	}
	os.Stdout.WriteString("\x1b[>4;2m") // Enable modifyOtherKeys mode 2
}

const escapeDebounceTimeout = 20 * time.Millisecond

// readLoop reads from stdin and dispatches input events.
// It handles the Escape-vs-CSI-start ambiguity: a bare 0x1b byte
// is debounced for escapeDebounceTimeout before emitting as Escape.
func (t *ProcessTerminal) readLoop() {
	buf := make([]byte, 256)
	for {
		select {
		case <-t.done:
			return
		default:
		}

		// If an escape debounce is pending, check for more bytes with a timeout.
		if t.escapePending.Load() {
			t.pollEscapeDebounce()
			continue
		}

		n, err := os.Stdin.Read(buf)
		if err != nil {
			return
		}
		if n == 0 {
			continue
		}

		data := string(buf[:n])

		// Bare 0x1b byte: could be Escape key or start of a CSI/SS3 sequence
		// that arrived in a separate TCP segment. Debounce before dispatching.
		if n == 1 && buf[0] == 0x1b && !t.protoPending.Load() {
			t.startEscapeDebounce()
			continue
		}

		if t.protoPending.Load() {
			t.handleProtocolBytes(data)
		} else {
			t.forwardToInput(data)
		}
	}
}

// pollEscapeDebounce waits for more bytes after a bare 0x1b with a
// brief timeout. If bytes arrive while the debounce is still pending,
// they are merged with the pending escape and forwarded as a complete
// sequence. If the timeout fires (or the fallback timer already
// dispatched the Escape), the escape is forwarded as a standalone
// Escape key press and any late bytes are forwarded unmodified.
func (t *ProcessTerminal) pollEscapeDebounce() {
	t.escapeMu.Lock()
	if !t.escapePending.Load() {
		t.escapeMu.Unlock()
		return
	}
	t.escapeMu.Unlock()

	// On Windows consoles SetReadDeadline is unsupported
	// (os.ErrNoDeadline), so the read below would block until the NEXT
	// keypress — stealing it and re-merging it with a stale escape after
	// the fallback timer already dispatched Escape. Windows VT input
	// delivers whole escape sequences per Read, and incomplete sequences
	// are buffered by StdinBuffer, so no continuation poll is needed;
	// the fallback timer dispatches the pending Escape.
	if escapeDebounceNoPoll {
		return
	}

	// Set a brief read deadline so we don't block forever.
	_ = setStdinReadDeadline(time.Now().Add(escapeDebounceTimeout))

	buf := make([]byte, 256)
	n, err := stdinRead(buf)

	// Clear the read deadline so subsequent reads block normally.
	_ = setStdinReadDeadline(time.Time{})

	if err != nil || n == 0 {
		// No more data arrived — this is a real Escape key press,
		// unless the fallback timer already dispatched it.
		t.cancelEscapeDebounce("\x1b", "")
		return
	}

	// More data arrived. Merge with the pending escape only if the
	// debounce is still pending; if the fallback timer already dispatched
	// the Escape, forward the data unmodified so the next keypress is
	// never corrupted into a stale "\x1b"+data merge.
	t.cancelEscapeDebounce("\x1b"+string(buf[:n]), string(buf[:n]))
}

// cancelEscapeDebounce clears the pending escape debounce atomically and
// forwards merged when the escape was still pending; otherwise (the
// fallback timer already dispatched Escape) it forwards late instead
// when non-empty, so the next keypress is never re-merged with a stale
// escape.
func (t *ProcessTerminal) cancelEscapeDebounce(merged, late string) {
	t.escapeMu.Lock()
	pending := t.escapePending.Load()
	t.escapePending.Store(false)
	if t.escapeTimer != nil {
		t.escapeTimer.Stop()
		t.escapeTimer = nil
	}
	t.escapeMu.Unlock()

	if pending {
		t.forwardToInput(merged)
	} else if late != "" {
		t.forwardToInput(late)
	}
}

// escapeDebounceNoPoll disables the block-read continuation poll in
// pollEscapeDebounce. True on Windows (console handles do not support
// read deadlines); overridable in tests.
var escapeDebounceNoPoll = runtime.GOOS == "windows"

// startEscapeDebounce starts (or resets) the escape debounce timer.
func (t *ProcessTerminal) startEscapeDebounce() {
	t.escapeMu.Lock()
	defer t.escapeMu.Unlock()

	t.escapePending.Store(true)
	if t.escapeTimer != nil {
		t.escapeTimer.Stop()
	}
	// Fallback timer: if pollEscapeDebounce doesn't run (e.g., readLoop is
	// stuck in a stalled read), this timer ensures we don't lose the Escape.
	t.escapeTimer = time.AfterFunc(escapeDebounceTimeout*2, func() {
		if !t.escapePending.Load() {
			return
		}
		t.escapeMu.Lock()
		t.escapePending.Store(false)
		t.escapeTimer = nil
		t.escapeMu.Unlock()
		t.forwardToInput("\x1b")
	})
}

// setStdinReadDeadline sets the read deadline on stdin (Unix only).
// A zero time.Time clears the deadline.
func setStdinReadDeadline(t time.Time) error {
	return os.Stdin.SetReadDeadline(t)
}

// handleProtocolBytes processes raw bytes during protocol negotiation.
// Accumulates data in protoBuf, scans for complete protocol responses,
// and forwards any remaining non-protocol data as input.
func (t *ProcessTerminal) handleProtocolBytes(data string) {
	t.protoBuf += data
	t.scanProtoBuf()
}

// scanProtoBuf scans protoBuf for complete protocol responses.
// All sequences before a protocol response are forwarded as input.
// After a protocol response is found, any remaining data is forwarded.
func (t *ProcessTerminal) scanProtoBuf() {
	buf := t.protoBuf
	if len(buf) == 0 {
		return
	}

	pos := 0
	foundResponse := false
	nonProtoEnd := 0

	for pos < len(buf) {
		if buf[pos] != '\x1b' {
			foundResponse = true
			t.finishProto()
			break
		}

		seq, n := extractEscapeSeq(buf[pos:])
		if n == 0 {
			break
		}

		if isKittyFlagsResponse(seq) || isDADeviceAttributes(seq) {
			t.handleProtoResponse(seq)
			foundResponse = true
			pos += n
			break
		}

		pos += n
		nonProtoEnd = pos
	}

	t.applyScanResult(buf, foundResponse, pos, nonProtoEnd)
}

func (t *ProcessTerminal) applyScanResult(buf string, foundResponse bool, pos, nonProtoEnd int) {
	if foundResponse {
		t.protoPending.Store(false)
		t.protoBuf = ""
		if nonProtoEnd > 0 {
			t.forwardToInput(buf[:nonProtoEnd])
		}
		if pos < len(buf) {
			t.forwardToInput(buf[pos:])
		}
		return
	}

	if nonProtoEnd > 0 {
		t.forwardToInput(buf[:nonProtoEnd])
		t.protoBuf = buf[nonProtoEnd:]
		return
	}

	if len(buf) > 128 {
		t.finishProto()
		t.forwardToInput(buf)
	}
}

// extractEscapeSeq extracts a complete escape sequence starting at buf[0].
// Delegates to the shared nextSequence parser in escape.go.
func extractEscapeSeq(buf string) (string, int) {
	return nextSequence([]byte(buf))
}

// isKittyFlagsResponse checks if a sequence is a Kitty flags response: ESC [ ? NNN u
func isKittyFlagsResponse(seq string) bool {
	return strings.HasPrefix(seq, "\x1b[?") && strings.HasSuffix(seq, "u")
}

// isDA checks if a sequence is a Device Attributes response: ESC [ ? NNN c
func isDADeviceAttributes(seq string) bool {
	return strings.HasPrefix(seq, "\x1b[?") && strings.HasSuffix(seq, "c")
}

// handleProtoResponse processes a detected protocol response.
// Sets kittyActive so the TUI knows Kitty keyboard protocol is available.
func (t *ProcessTerminal) handleProtoResponse(seq string) {
	if t.protoTimer != nil {
		t.protoTimer.Stop()
		t.protoTimer = nil
	}
	if !t.running {
		return
	}
	if isKittyFlagsResponse(seq) {
		t.kittyActive = true
	}
	t.protoPending.Store(false)
}

// finishProto aborts protocol negotiation (timeout or unexpected data).
func (t *ProcessTerminal) finishProto() {
	if t.protoTimer != nil {
		t.protoTimer.Stop()
		t.protoTimer = nil
	}
	t.protoPending.Store(false)
	t.protoBuf = ""
}

// forwardToInput forwards raw bytes through the persistent StdinBuffer
// and sends complete sequences directly to the input handler (no decodeKeys).
// The StdinBuffer emits complete sequences; TUI.handleKey
// routes them raw via matchesKey().
//
// Panic safety: onInput runs in the readLoop goroutine, which is the only
// stdin consumer. A panic there would permanently freeze input. Any panic is
// recovered, logged to stderr, and the loop continues so a single malformed
// event cannot kill all keyboard input.
func (t *ProcessTerminal) forwardToInput(data string) {
	events := t.stdinBuffer.Process([]byte(data))
	for _, ev := range events {
		select {
		case <-t.done:
			return
		default:
		}
		if t.onInput != nil {
			t.dispatchInput(ev)
		}
	}
}

// dispatchInput invokes the registered input handler with panic recovery.
func (t *ProcessTerminal) dispatchInput(ev string) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "goa: input handler panic recovered: %v\n", r)
		}
	}()
	t.onInput(ev)
}

// Stop restores terminal settings.
// Shutdown order: disable input-generating protocols before
// draining, then reset attributes, flush output, and finally restore cooked
// mode so the parent shell receives a clean terminal.
//
// stopOnce guarantees the entire restore (including Kitty pop \x1b[<u and
// termios restore) runs exactly once even when normal shutdown and an
// emergency restore race on different goroutines. Start resets stopOnce for
// a fresh session.
func (t *ProcessTerminal) Stop() {
	if t == nil {
		return
	}
	t.stopOnce.Do(t.stopNow)
}

func (t *ProcessTerminal) stopNow() {
	defer func() {
		if r := recover(); r != nil {
			// suppress shutdown panics so terminal cleanup never propagates one
		}
	}()
	// Release screen ownership first (exactly once, on any path): from here
	// on, captured process stderr may be forwarded to the terminal again.
	if t.screenClaimed {
		t.screenClaimed = false
		releaseScreen()
	}
	if !t.running {
		// Raw mode was never entered (partial startup). Still attempt a
		// terminal restore and unblock readLoop via done once.
		if t.restore != nil {
			t.restore()
			t.restore = nil
		}
		if t.done != nil {
			close(t.done)
		}
		closeTermLog()
		return
	}

	// Stop any pending protocol negotiation timer so a late fallback cannot
	// re-enable modifyOtherKeys/Kitty after shutdown.
	if t.protoTimer != nil {
		t.protoTimer.Stop()
		t.protoTimer = nil
	}
	t.protoPending.Store(false)
	t.protoBuf = ""

	// Cancel any pending escape debounce.
	t.escapeMu.Lock()
	t.escapePending.Store(false)
	if t.escapeTimer != nil {
		t.escapeTimer.Stop()
		t.escapeTimer = nil
	}
	t.escapeMu.Unlock()

	// Disable bracketed paste first; this stops the terminal from wrapping
	// pasted content in 200~...201~ sequences.
	os.Stdout.WriteString("\x1b[?2004l")

	// Disable Kitty keyboard protocol and modifyOtherKeys before draining so
	// no new escape sequences are generated while we read out the queue.
	os.Stdout.WriteString("\x1b[<u")    // Disable Kitty protocol
	os.Stdout.WriteString("\x1b[>4;0m") // Disable modifyOtherKeys
	t.kittyActive = false

	// Ensure the disable sequences have actually left the process before
	// restoring cooked mode; otherwise they can be buffered and leak into
	// the parent shell (observed in Ghostty).
	_ = os.Stdout.Sync()

	// Signal readLoop to stop and stop forwardToInput dispatch BEFORE draining
	// or restoring termios so no further input is dispatched into the UI while
	// we restore the terminal for the parent shell.
	if t.done != nil {
		close(t.done)
	}

	// Drain any queued input (key releases, late protocol responses).
	t.drainInput(1000, 50)

	// Final reset: clear SGR, show cursor, re-enable auto-wrap, stop cursor
	// blinking, and perform a soft terminal reset. This restores the terminal
	// emulator state (not just termios) so the parent shell renders correctly
	// after exit. The soft reset clears lingering modes/margins that can cause
	// wrapping corruption (observed in Ghostty).
	os.Stdout.WriteString("\x1b[0m")   // Reset SGR
	os.Stdout.WriteString("\x1b[?25h") // Show cursor
	os.Stdout.WriteString("\x1b[?7h")  // Enable auto-wrap (DECAWM)
	os.Stdout.WriteString("\x1b[?12l") // Stop blinking cursor
	os.Stdout.WriteString("\x1b[!p")   // Soft reset (DECSTR)
	os.Stdout.WriteString("\r\n")
	_ = os.Stdout.Sync()

	t.running = false
	t.protoBuf = ""

	// Restore the pre-session console output code page (Windows only; the
	// CP was switched to UTF-8 in Start so UTF-8 art renders correctly).
	if t.restoreCP != nil {
		t.restoreCP()
		t.restoreCP = nil
	}

	if t.restore != nil {
		t.restore()
		t.restore = nil
	}
	// Release the optional GOA_TERM_LOG capture: an open handle locks the
	// log file on Windows for the rest of the process.
	closeTermLog()
}

// drainInput reads any pending stdin data until idle for idleMs or maxMs reached.
// Prevents buffered key sequences from leaking to the parent shell after exit.
// The platform-specific implementation avoids leaking goroutines by using
// non-blocking I/O where available.
func (t *ProcessTerminal) drainInput(maxMs, idleMs int) {
	drainInputNonBlocking(t.fd, maxMs, idleMs)
}

// termLog is the optional terminal-output capture (GOA_TERM_LOG). When set,
// every byte written to stdout is also appended to the file — the diagnostic
// for rendering bugs that only reproduce on a real terminal
// Issue 20: escape-sequence semantics the byte-level harness cannot
// arbitrate). Lazily opened on first write; append so relaunches keep history.
var termLog struct {
	once sync.Once
	file *os.File
}

// fileMu guards the termLog.file swap against a concurrent Write.
var fileMu sync.Mutex

func termLogWriter() *os.File {
	// Check the env first so the once only fires when the feature is enabled
	// (an early write with GOA_TERM_LOG unset must not latch a nil file for
	// the rest of the process).
	path := os.Getenv("GOA_TERM_LOG")
	if path == "" {
		return nil
	}
	termLog.once.Do(func() {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err == nil {
			termLog.file = f
		}
	})
	return termLog.file
}

// closeTermLog releases the capture file (Stop calls it) and re-arms the
// lazy open, so the next session logs again.
//
// Windows will not delete or truncate a file that is still open, so a capture
// handle left behind by one session locked the log path for the rest of the
// process: a relaunch appended to a file the user could not remove, and test
// temp dirs failed to clean up.
func closeTermLog() {
	termLog.once.Do(func() {}) // mark consumed so the swap below is safe
	fileMu.Lock()
	f := termLog.file
	termLog.file = nil
	termLog.once = sync.Once{}
	fileMu.Unlock()
	if f != nil {
		_ = f.Sync()
		_ = f.Close()
	}
}

// Write writes bytes to stdout.
func (t *ProcessTerminal) Write(p []byte) (n int, err error) {
	if f := termLogWriter(); f != nil {
		_, _ = f.Write(p)
	}
	return os.Stdout.Write(p)
}

// WriteString writes a string.
func (t *ProcessTerminal) WriteString(s string) {
	if f := termLogWriter(); f != nil {
		_, _ = f.WriteString(s)
	}
	os.Stdout.WriteString(s)
}

// Size returns terminal dimensions.
//
// Transient-filtered (Mascot redraw): a failed or degenerate
// TIOCGWINSZ read does NOT fall back to the 80x24 default once a plausible
// size is known — that single-frame 80x24 blip was the source of the
// mid-session header repaint. Instead the last known-good size is returned
// until a real, plausible size is read again. Genuine resizes still pass
// through immediately (they read as valid, non-degenerate sizes).
func (t *ProcessTerminal) Size() (width, height int) {
	w, h, err := platformSize()
	return t.filteredSize(w, h, err != nil)
}

// filteredSize applies the transient filter to a raw ioctl result. It is the
// testable decision point: GetSize itself cannot be mocked (fixed fd), but
// the accept/cache/fallback logic can. readErr reports the ioctl failed.
func (t *ProcessTerminal) filteredSize(w, h int, readErr bool) (int, int) {
	t.sizeMu.Lock()
	defer t.sizeMu.Unlock()

	// A valid, non-degenerate read: cache and return it. Degenerate means
	// below the minimum the UI can lay out in (the compositor itself clamps
	// height<10 to 24) — a real terminal is never 0-2 rows mid-session.
	if !readErr && w >= 10 && h >= 3 {
		t.lastGoodW = w
		t.lastGoodH = h
		return w, h
	}

	// Transient failure or degenerate read: return the last known-good size
	// if we have one, else the historical default.
	if t.lastGoodW > 0 && t.lastGoodH > 0 {
		return t.lastGoodW, t.lastGoodH
	}
	if w < 10 {
		w = 80
	}
	if h < 3 {
		h = 24
	}
	return w, h
}

// SetRaw enters raw mode.
func (t *ProcessTerminal) SetRaw() (restore func(), err error) {
	fd := int(os.Stdin.Fd())
	oldState, err := term.MakeRaw(fd)
	if err != nil {
		return nil, err
	}
	return func() { term.Restore(fd, oldState) }, nil
}

// HideCursor hides the cursor.
func (t *ProcessTerminal) HideCursor() { os.Stdout.WriteString("\x1b[?25l") }

// ShowCursor shows the cursor.
func (t *ProcessTerminal) ShowCursor() { os.Stdout.WriteString("\x1b[?25h") }

// ClearScreen clears the screen.
func (t *ProcessTerminal) ClearScreen() { os.Stdout.WriteString("\x1b[2J\x1b[H") }

// SetTitle sets the terminal window title via OSC 0 escape sequence.
func (t *ProcessTerminal) SetTitle(title string) {
	os.Stdout.WriteString("\x1b]0;" + title + "\x07")
}
