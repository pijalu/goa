# ProcessTerminal never invokes onResize on SIGWINCH

**Observed.** On a real PTY/TTY, `ProcessTerminal.Start(onInput, onResize)` never
calls `onResize` when the terminal size changes: `t.onResize` was stored in
`Start` and never read anywhere again. Local `goa` TUI sessions appeared to
resize only because `tui.TUI` runs its own `TUI.listenResize` loop reading
`resizeEvents` directly and calling `RequestRender`. `goa attach` is a plain
`Client`, not a `TUI`, so resizing the local terminal window never reached the
server session grid — `goa attach` kept painting at the old geometry until
reconnect. Discovered by the real `goa server` + real `goa attach` PTY process
parity gate when `pty.Setsize` + SIGWINCH on the attach PTY left the server
grid at 100x30 after the attach terminal resized to 84x24.

**Expected.** `ProcessTerminal.Start(onInput, onResize)` delivers `onResize`
when the terminal size changes (SIGWINCH on Unix, console resize events with
polling fallback on Windows) and stops delivering after `Stop()` closes
`t.done`. `goa attach` attached to a real PTY forwards local SIGWINCH geometry
to the remote session so both grids converge at the new size.

**Review.** `tui/terminal.go` `ProcessTerminal.Start` assigned
`t.onResize = onResize` (line 186) and no method in `terminal.go` ever read the
field (`grep -n "onResize" tui/terminal.go` matched only the interface doc
line, field declaration and `Start` assignment). `resizeEvents`
(`tui/resize_common.go`) was consumed only by `TUI.listenResize`
(`tui/tui.go:2308`). Existing attach resize tests used fake `Terminal`
implementations (`e2eTerminal`, `emuTerminal`) that invoked their captured
`onResize` callback manually from test code, and `render_e2e_pty_unix_test.go`'s
comment ("the resize callback the production ProcessTerminal fires on
SIGWINCH") assumed wiring that did not exist.

**Fix plan.**
- Add `startResizeWatch(onResize)` on `ProcessTerminal`, called at the end of
  `Start` before starting `readLoop` (only when `onResize != nil` and `t.done !=
  nil`).
- `watchResizeLoop(done, events)` iterates selecting on `done` and `events`
  from `resizeEvents(t.done)` (one watcher instance per call, cancelled by
  closing `done` in `Stop`). On each event it double-checks `doneClosed(done)`
  so a buffered event cannot fire a callback after `Stop`, reads `t.onResize`
  under `t.mu` and releases `t.mu` before invoking `cb()`.
- Coexistence with `tui.TUI`: local TUI passes `func(){ t.RequestRender() }` as
  `onResize` and also runs `TUI.listenResize`; both callbacks only execute
  `renderDirty.Store(true)` (idempotent, coalesced at the next 33ms frame
  tick). `TUI.listenResize` never calls `ProcessTerminal.onResize` directly.
  Windows `winResizeWatcher` is strictly peek-only on the console queue and a
  fresh instance per `resizeEvents` call, so concurrent watchers are safe.

**Tests.**
- New `tui/terminal_resize_callback_unix_test.go`:
  `TestProcessTerminalFiresOnResizeOnSIGWINCH` (with subprocess helper
  `TestProcessTerminalResizeCallbackHelper`) — spawns a helper with its
  stdin/stdout on a real PTY, runs `NewProcessTerminalAttach().Start` with an
  `onResize` callback that reports `pt.Size()`, then resizes the PTY master via
  `pty.Setsize` to 97x31 and 110x36 and delivers `SIGWINCH` to the child PID.
  Asserts both new geometries are reported through `onResize`. Verified RED
  before the fix (`got map[]` — zero callbacks) and GREEN after.

**Validation.**
- RED before fix:
  `go test -count=1 -timeout 30s -run 'TestProcessTerminalFiresOnResizeOnSIGWINCH' -v ./tui`
  → `FAIL: ProcessTerminal onResize did not report new PTY sizes (got map[])`.
- GREEN after fix: same command passed; tightened to 800ms windows and run with
  `-count=5` → 5/5 PASS.
- `go test -count=1 -timeout 120s ./tui` → `ok github.com/pijalu/goa/tui 13.356s`.
- `go vet ./tui`, `GOOS=linux GOARCH=amd64 go vet ./tui`,
  `GOOS=windows GOARCH=amd64 go vet ./tui` → all exit 0.
- `gocyclo -over 12` and `gocognit -over 15` on `tui/terminal.go` and
  `tui/terminal_resize_callback_unix_test.go` → 0 warnings.
- Real PTY end-to-end validation (real `goa server` + real compiled
  `goa attach` binary, each in its own PTY, server grid mirrored from a
  cells-plane WebSocket and attach PTY output decoded into `TermEmulator`):
  `TestAttachRealProcessesRedrawBudgetAndParity` PASS in 7.64s. Parity held at
  initial 100x30 attach, after streaming turn 1 (serverFrames=12, zero `2J` and
  zero `3J`), after 96-line scrolling turn 2 (serverFrames=22, zero `2J` and
  zero `3J`), after real PTY SIGWINCH resize to 84x24 (server session grid
  resized to 84x24 and screens matched), after resize back to 100x30, and
  after a second real `goa attach` client attached.

**Resolution.** Wired `ProcessTerminal.Start` to run a lifecycle-bound resize
watcher (`startResizeWatch` → `watchResizeLoop` over `resizeEvents(t.done)`)
that invokes the stored `onResize` callback on terminal resize notifications
and exits cleanly when `Stop` closes `t.done`, without holding `t.mu` during
the callback and without post-`Stop` callback delivery.

Tests:
- `tui/terminal_resize_callback_unix_test.go` (`TestProcessTerminalFiresOnResizeOnSIGWINCH`, `TestProcessTerminalResizeCallbackHelper`, `triggerPTYResize`/`waitForHelperReady`/`collectResizeSignals` — new).
