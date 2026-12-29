# `goa attach` misses typed input (keys and pastes do not reach the editor/session)

**Observed.** Typing in `goa attach` loses keys, modified keys (Backspace/Ctrl/
Shift/Enter variants) or bursts of characters, and short/multi-line pastes do
not insert as expected — making input unreliable or seemingly missing.

**Expected.** Keystrokes and pastes in `goa attach` reach the remote session
identically to typing directly on a local TUI terminal, with no keys dropped
during bursts or while frames are streaming.

**Review.** Three compounding client-side causes:
1. `tui.ProcessTerminal.Start` pushed Kitty keyboard flags 7 (`\x1b[>7u`) and,
   150ms later without a Kitty reply, enabled modifyOtherKeys 2 (`\x1b[>4;2m`),
   then `Stop()` unconditionally emitted `\x1b[<u` and `\x1b[>4;0m`. Under those
   modes local keys arrive as CSI-u / `27;mod;key~` sequences (with Kitty
   event-type/alternate-key subparameters like `97;1:3u`) that server
   `tui/keys.go` `decodeCSI`/`decodeStandardCSI` does not decode and drops.
   `Stop()` also popped Kitty even when this instance never pushed it, popping
   a parent shell's Kitty stack.
2. `internal/attach/client.go` `sendInput` pushed into `sends` (cap 64) with a
   non-blocking select and appended to `pendingInput` when full, but nothing
   drained `pendingInput` while the socket stayed connected (`replayPending`
   ran only right after dialing). Burst keystrokes sat stranded until reconnect.
3. `pendingInput` was a byte buffer concatenating separate input events into one
   `data` string on replay. Server `TUI.handleKey` routes each `MsgInput` through
   `decodeKeyForRouting`, which decodes at most ONE key per string (dropping the
   tail of `\x1b...` concatenations) or treats multi-char non-escape strings as
   one bulk text/paste event (`"a\x7f"` inserted literally, `"a\x1b[A"` dropped).
   Mixing per-key `sends` traffic with concatenated `pendingInput` traffic also
   broke FIFO ordering across an overflow boundary.

**Fix plan.**
- Add `tui.NewProcessTerminalAttach()` on `tui.ProcessTerminal`: enters raw mode
  and enables bracketed paste (`\x1b[?2004h`) with `StdinBuffer` assembly, but
  never calls `queryKitty()` (also guarded in `queryKitty` and
  `enableModifyOtherKeys`), so neither Kitty flags nor modifyOtherKeys (including
  the 150ms fallback timer) are ever enabled in attach mode.
- Track `kittyPushed` and `mokEnabled` under `ProcessTerminal.mu`, set only when
  this instance writes `\x1b[>7u` / `\x1b[>4;2m` (including the fallback timer).
  `Stop()` emits `\x1b[<u` only when `kittyPushed` and `\x1b[>4;0m` only when
  `mokEnabled`, and cancels the protocol timer so a late fallback cannot fire
  during/after shutdown. Default `NewProcessTerminal()` local TUI behavior stays
  unchanged.
- `internal/app/attach.go` `runAttachCLI` constructs
  `tui.NewProcessTerminalAttach()`.
- Drain `pendingInput` from `writeLoop` itself: `pendingInput` is a FIFO of
  per-event `string` payloads guarded by `pmu` (with `pendingBytes` tracking the
  offline byte bound `pendingInputLimit`), woken by a capacity-1 `inputWake`
  channel. `sendInput` appends events without coalescing them and signals
  `inputWake`; `writeLoop` consumes wake tokens before inspecting `pendingInput`,
  drains FIFO batches directly to the live socket under `wmu` (never holding
  `pmu` across network I/O), and on write error requeues the unsent remainder at
  the front for the next reconnect and drops the broken socket via
  `CompareAndSwap`. `finish` closes `done` and clears `pendingInput` atomically
  under `pmu` and refuses post-finish input.
- Note (owned by later goals, not changed here): echo frame-loss / duplicate /
  stale-snapshot rendering effects belong to the transport and Screen goals;
  this commit fixes local keyboard protocol mode and client input queue
  delivery.

**Tests.**
- `tui/terminal_attach_test.go` — `TestProcessTerminalStopOnlyPopsKittyWhenPushed`
  (table over `kittyPushed`/`mokEnabled`, idempotent second Stop).
- `tui/terminal_attach_unix_test.go` —
  `TestProcessTerminalAttachModeAvoidsKittyAndModifyOtherKeys` (real PTY:
  `\x1b[?2004h` present; no `\x1b[>7u`, `\x1b[>4;2m`, `\x1b[?u` even past the
  150ms fallback window; `a`, `\r`, `\x7f`, `\x1b[A`, `\x03`, UTF-8 `é`, and
  fragment-split bracketed paste decode to standard events; `0x03` delivered as
  byte proving ISIG cleared; `Stop()` emits no `\x1b[<u`/`\x1b[>4;` and restores
  paste-off/caret/auto-wrap) and
  `TestProcessTerminalDefaultModeKeepsKittyNegotiation` (default mode still
  pushes Kitty, falls back to modifyOtherKeys, and pops/resets both on Stop).
- `internal/attach/client_input_queue_test.go` —
  `TestAttachSendInputFlushesWithoutReconnect` (500-key burst forced past
  `sends` overflow via `wmu` block arrives in order as 500 individual events on
  one connection without reconnect, `pendingInput` emptied),
  `TestAttachPendingInputFlushesAsOrderedEventsOnReconnect` (offline keys/paste
  replay as separate ordered `MsgInput` events), and
  `TestAttachFinishClearsPendingInput` (finish clears `pendingInput` and blocks
  post-finish input).
- Updated existing tests pinning old buffer/unconditional-pop contracts:
  `tui/terminal_stop_idempotent_test.go` (Stop idempotence with both modes
  enabled) and `internal/attach/client_extra_test.go`
  (`TestSendInputBuffersWhileDisconnected`, `TestReplayPendingFlushesOnce`).
- `internal/app/attach_pty_input_e2e_unix_test.go` —
  `TestAttachPTYBurstBackspacePasteReachEditor` (compiled `goa attach` in a real
  PTY against a real server `tui.TUI` + focused `tui.Editor`: asserts local PTY
  sees `\x1b[?2004h` and zero Kitty/modifyOtherKeys sequences after 250ms;
  160-char burst in 20-char chunks, 3 Backspaces + `XYZ` correction, short
  bracketed paste `"hi"`, multi-line paste `"alpha beta\ngamma delta"`, screen
  echo verified via `tui.TermEmulator` replay, and Enter submit delivers exact
  text via `SetOnSubmit`; Ctrl+] exits 0 and `/healthz` stays 200).

**Validation.**
- RED before implementation:
  `go test -count=1 -timeout 60s ./internal/attach -run 'TestAttachSendInputFlushesWithoutReconnect|TestAttachPendingInputFlushesAsOrderedEventsOnReconnect|TestAttachFinishClearsPendingInput'`
  failed all 3 (timeout on stranded burst, timeout on concatenated replay, and
  pendingInput left after finish). On compiled binary PTY,
  `go test -count=1 -timeout 120s ./internal/app -run 'TestAttachPTYBurstBackspacePasteReachEditor'`
  failed with `goa attach emitted "\x1b[>7u" on its local terminal`.
- GREEN after implementation:
  `go test -count=1 -race -timeout 120s ./internal/attach ./tui` → both `ok`;
  `go test -count=1 -race -timeout 120s ./internal/app -run 'Attach'` → `ok`;
  `go test -count=1 -timeout 240s ./internal/attach ./tui ./internal/app` → all
  three `ok` (`attach` 1.15s, `tui` 10.81s, `app` 25.81s).
- `go vet ./...` (darwin), `GOOS=linux GOARCH=amd64 go vet ./...` (caught and
  fixed a darwin-only `lastNBytes` reference in the `darwin || linux` test file),
  `GOOS=windows GOARCH=amd64 go vet ./...` → all exit 0; `staticcheck ./...` → 0;
  `gocognit -over 15 .` → 0; `gocyclo -over 12 .` on touched files → 0 (repo-wide
  output remains only the seven pre-existing entries, untouched here).
- Real-process PTY run (`/tmp/validate_attach_manual.py commit1`) against a real
  compiled `goa server` (`go build -o /tmp/goa-attach-test-bin ./cmd/goa`) with
  isolated `GOA_HOME` and local `e2e/mockllm/server.py` on `127.0.0.1` and a real
  PTY running `goa attach`: attach PTY emitted `\x1b[?2004h` and no `\x1b[>7u` or
  `\x1b[>4;2m`; 150-char burst in 25-char chunks + 4 Backspaces + `XyZ9` + short
  paste `"hi"` + multi-line paste `"lineA paste body\nlineB tail"` all matched on
  the server's `/s/<id>/text` editor mirror and rendered on the attach screen;
  Ctrl+] exited 0 within 4s with `\x1b[?25h`; re-attached client typed
  `REATTACH-OK` into the still-running session and detached 0. Server and mock
  PIDs killed in `finally`; `ps` verified zero leftover processes.

**Resolution.** `tui.ProcessTerminal` gained attach mode
(`NewProcessTerminalAttach()`, `attachMode` flag skipping `queryKitty` in
`Start`, defensive `attachMode` guards in `queryKitty`/`enableModifyOtherKeys`)
and explicit `kittyPushed`/`mokEnabled` tracking under `t.mu` with idempotent
cleanup in `stopNow` (`stopProtocolNegotiation`, `cancelEscapeDebounceTimers`,
`disableKeyboardProtocols`); fallback timer and protocol response handlers lock
`t.mu` so timer/stop never race. `internal/app/attach.go` `runAttachCLI` now
constructs `tui.NewProcessTerminalAttach()`. `internal/attach/client.go` replaced
direct-to-`sends` plus byte-concatenating `pendingInput` with an event-preserving
`[]string` FIFO guarded by `pmu`, drained by `writeLoop` via `inputWake`
(`flushPendingInput`, `writeInputBatch`, `requeueInputFront`), cleared on
`finish` (which now also serializes double-close of `done` under `pmu`).

Tests:
- `tui/terminal_attach_test.go`: `TestProcessTerminalStopOnlyPopsKittyWhenPushed` (added)
- `tui/terminal_attach_unix_test.go`: `TestProcessTerminalAttachModeAvoidsKittyAndModifyOtherKeys`, `TestProcessTerminalDefaultModeKeepsKittyNegotiation` (added)
- `tui/terminal_stop_idempotent_test.go`: `TestProcessTerminalStopSequentialIdempotent`, `TestProcessTerminalStopConcurrentIdempotent` (updated helper to model Kitty/MOK-enabled terminal)
- `internal/attach/client_input_queue_test.go`: `TestAttachSendInputFlushesWithoutReconnect`, `TestAttachPendingInputFlushesAsOrderedEventsOnReconnect`, `TestAttachFinishClearsPendingInput` (added)
- `internal/attach/client_extra_test.go`: `TestSendInputBuffersWhileDisconnected`, `TestReplayPendingFlushesOnce` (updated to per-event buffer contract)
- `internal/app/attach_pty_input_e2e_unix_test.go`: `TestAttachPTYBurstBackspacePasteReachEditor` (added)
