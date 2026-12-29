# Ctrl+C in `goa attach` stops the session/server instead of exiting attach

**Observed.** Pressing Ctrl+C inside `goa attach` forwards Ctrl+C to the remote
session (where `TUI.handleCtrlC` cancels generation, clears the editor or
triggers session/app quit) instead of exiting `goa attach` locally. Stopping
the server/session from the attached terminal is wrong for a detachable client.

**Expected.** Ctrl+C in `goa attach` exits the local `goa attach` TUI client
cleanly (exit code 0, terminal restored to normal mode with cursor visible and
auto-wrap on) without sending Ctrl+C to the server and without stopping the
server or its session. `Ctrl+]` also keeps working as detach. Server shutdown
remains an explicit separate action (`goa server stop`, server console Ctrl+C,
or `/quit` inside the session).

**Review.**
- `internal/attach/client.go` `Run` intercepted only exact `in == DetachKey`
  (`"\x1d"`) in `term.Start`; `"\x03"`, Kitty CSI-u `"\x1b[99;5u"`, modifyOtherKeys
  `"\x1b[27;5;99~"`, and bundled `0x03` inside a multi-byte non-paste chunk all
  went straight to `c.sendInput(in)` → `MsgInput` → server `s.term.Input` →
  `tui.TUI.handleKey` → `handleCtrlC` (cancel turn / clear editor / quit
  session loop).
- `c.screen.Stop()` was never called anywhere in the client (`attachAndServe`
  only called `c.screen.Start()`), so screen teardown (DECSTBM reset, SGR reset,
  caret show, auto-wrap on) was not emitted on exit before `term.Stop()`.
- `StdinBuffer` stripped `\x1b[200~` / `\x1b[201~` wrappers and emitted paste
  content through the same `onInput(string)` callback as keys, with no paste
  marker — so a naive `0x03` byte check in `onInput` would wrongly detach on a
  literal `0x03` pasted from the clipboard.
- `attachUsage` (`internal/app/attach.go`) explicitly claimed Ctrl+C "belongs
  to the session, not to attach" and `webServerUsage` / `HOTKEYS.md` / `SETUP.md`
  / `USER-GUIDE.md` / `README.md` / `WEBUI.md` documented only `Ctrl+]` detach.

**Fix plan (union of bugs.md and spec G5).**
- Add pure helper `isLocalDetachInput(s string) bool` in
  `internal/attach/detach_input.go` matching exact `DetachKey` (`\x1d`), `"\x03"`,
  `"\x1b[99;5u"` (CSI-u), `"\x1b[27;5;99~"` (modifyOtherKeys), or any non-paste
  chunk containing raw byte `0x03` (`strings.IndexByte(s, 0x03) >= 0`). Return
  bool only (simplified from `(detach, forward string)`): on detach the socket
  closes immediately, so no neighbor bytes from a `0x03`-containing chunk are
  ever forwarded — nothing can leak to the session after Ctrl+C.
- Route `Run`'s key callback through `c.handleLocalInput(in)`: on
  `isLocalDetachInput(in)` call `c.finish(nil)` (sets `detached`, closes `done`,
  clears `pendingInput` under `pmu`, closes the live socket so `readLoop`
  unblocks and `serve` returns nil → exit code 0) and never call `sendInput`.
- Protect literal `0x03` inside pastes explicitly (pastes ARE distinguishable):
  `tui.StdinBuffer` now tracks a per-event paste flag (`ProcessEvents` returns
  `[]StdinEvent{Data, Paste}`, while `Process` keeps returning `[]string` for
  existing callers); `tui.ProcessTerminal` gains `SetPasteHandler(func(string))`
  and routes paste events to it when non-nil, otherwise to `onInput` with
  unchanged panic recovery and `done` checks. `attach.Run` registers
  `c.handleLocalPaste` via the optional `interface{ SetPasteHandler(func(string)) }`
  on `term` (so fake/other `Terminal` implementations need no interface change);
  `handleLocalPaste` forwards the assembled unwrapped paste body as ONE
  `MsgInput` via `c.sendInput` without testing local detach chords. (Server
  editor paste normalization — `filterPastedText` stripping control bytes and
  `isPrintable` gating non-paste bulk strings — is pre-existing server behavior
  and unchanged; the client delivers the paste body intact to `s.term.Input`.)
- Terminal restore on every `Run` exit: `defer c.term.Stop()` plus a deferred
  `c.screen.Stop()` (registered after `term.Stop` so LIFO runs `screen.Stop`
  BEFORE `term.Stop`, while VT output is active and before cooked-mode restore),
  guarded by `c.screenStarted` (set right after `c.screen.Start()` in
  `attachAndServe`) so failed handshakes that never painted a screen do not emit
  screen resets into the caller's terminal. Note: guarding on `screenStarted`
  also fixed an interaction found by our `-race` test run where unconditional
  `screen.Stop()` on a failed first handshake filled `fakeTerminal.out` and made
  `TestClientTokenAuth`'s `len(term.drawn()) > 0` readiness check return early
  before the second `Run` replaced `onInput`. Raw mode clears `ISIG` (verified
  in Commit 1's PTY test and in real-process PTY runs: byte `0x03` reaches the
  read loop rather than delivering SIGINT); `SIGINT` via `signal.NotifyContext`
  remains mapped to exit 0 as before.
- Update help and docs: `attachUsage` (`internal/app/attach.go`, also used by
  `goa help attach` via `cliUnits` in `cli_help.go`), `cliShortUsage` attach line
  (`internal/app/cli_help.go`), `webServerUsage` (`internal/app/webui.go`),
  `docs/HOTKEYS.md`, `docs/SETUP.md`, `docs/USER-GUIDE.md`, `docs/ARCHITECTURE.md`,
  `docs/WEBUI.md` and `README.md` now state `Ctrl+C` and `Ctrl+]` both detach/exit
  attach locally (exit 0, session and server keep running) and `/quit` inside
  the session, `goa server stop`, or server-console Ctrl+C stop session/server
  explicitly.
- Refactor `TestAttachPTYDetachExitsPromptlyAndKeepsServer` (gocyclo 13 on
  baseline) with extracted `assertAttachFirstPaintGeometry` / shared
  `assertAttachHealthOK` helpers so `gocyclo -over 12 .` no longer lists it
  (pre-existing gocyclo baseline drops from 7 entries to 6 — handoff note for
  the final complexity goal, which should skip this function).

**Tests.**
- `internal/attach/detach_input_unit_test.go` — `TestIsLocalDetachInput` (17-row
  table covering `DetachKey`, raw/CSI-u/modifyOtherKeys Ctrl+C, embedded `0x03`
  forms and non-detach near-misses like `Ctrl+D`, `Ctrl+A`, unmodified `99;1u`,
  literal text `"ctrl+c"`) and `TestHandleLocalInputCtrlCDropsQueuedInput`
  (`handleLocalInput("\x03")` finishes as `detached` and clears `pendingInput`).
- `internal/attach/client_detach_input_test.go` —
  `TestAttachInputCtrlCDetachesLocallyWithoutSendingToServer` (table over raw
  `\x03`, CSI-u, modifyOtherKeys, `"ab\x03cd"`, `"xy\x03"` through real `Run` and
  `fakeTerminal.typeKeys` against a recording WS server: baseline key `"k"`
  forwarded, then detach `Run` returns nil within 3s, `term.Stop` called,
  `Screen.Stop` sequences `regionReset`/`sgrReset`/`showCursor`/`autoWrapOn`
  emitted near output end, server received only `["k"]`, zero reconnects),
  `TestAttachInputDetachKeyStillDetaches` (`DetachKey` keeps detaching cleanly
  with full restore and no forwarding),
  `TestAttachInputPasteWithLiteralCtrlCIsForwardedNotDetach` (`SetPasteHandler`-capable
  fake terminal: paste `"line1\x03line2\nline3"` forwarded as one intact
  `MsgInput` and client stays attached; following raw Ctrl+C detaches).
- `tui/terminal_paste_unix_test.go` —
  `TestProcessTerminalPasteHandlerReceivesPasteBodySeparateFromKeys` (real PTY
  on `ProcessTerminal` in attach mode: `\x1b[200~first\x03second\nthird\x1b[201~`
  delivered once to `SetPasteHandler` with `0x03` and `\n` intact and no 200~/
  201~ wrappers, key `"a"` delivered to `onInput`, zero cross-contamination).
- `internal/app/attach_pty_ctrlc_e2e_unix_test.go` —
  `TestAttachPTYCtrlCDetachesLocallyWithoutStoppingSession` (compiled `goa`
  binary under real PTY vs real server `tui.TUI` + focused `Editor` with unsent
  draft `"partial-unsent-draft"`: raw `\x03` exits attach 0 within 4s with
  `\x1b[r`, `\x1b[?25h`, `\x1b[?7h` in exit tail and no `\x1b[<u`; `/healthz` 200;
  server editor text unchanged (Ctrl+C never reached session); re-attach #2
  renders draft and exits 0 on CSI-u `"\x1b[99;5u"`; re-attach #3 accepts `"+ok"`
  and exits 0 on `"\x1d"`).
- `internal/app/attach_help_test.go` —
  `TestAttachHelpDocumentsCtrlCAndCtrlBracketDetach` (`attachUsage`, `Keys:`
  section, `webServerUsage`, `goa help attach` body from `cliUnits`, and
  `cliShortUsage` all document `Ctrl+C` and `Ctrl+]` local detach and
  `/quit`/`goa server stop` explicit stop; none still say "belongs to the session").
- Updated `internal/app/attach_pty_e2e_unix_test.go`:
  `TestAttachPTYDetachExitsPromptlyAndKeepsServer` refactored (extracted
  `assertAttachFirstPaintGeometry`, reused `assertAttachHealthOK`, strengthened
  exit assertions to check `\x1b[?7h` auto-wrap too) — gocyclo now ≤12.
- Checked existing attach tests for `\x03`-forwarding assumptions: none existed
  (`grep -rn '\\x03' --include=*_test.go internal/ e2e/` filtered to attach
  found none); Commit 1's `TestAttachPTYBurstBackspacePasteReachEditor` already
  detaches via `\x1d` and continues to pass unchanged.

**Validation.**
- RED before implementation (on Commit 1 commit `b938cedb`):
  `go test -count=1 -timeout 60s ./internal/attach -run 'TestAttachInput'` → all
  three functions failed (`Run did not return within 3s of detach chord` for
  all five Ctrl+C forms and paste test; `screen teardown regionReset ... missing`
  on DetachKey).
  `go test -count=1 -timeout 90s ./internal/app -run 'TestAttachPTYCtrlCDetachesLocallyWithoutStoppingSession'`
  → failed `attach process did not exit within 4s` on real `\x03` input.
  `go test -count=1 -timeout 60s ./internal/app -run 'TestAttachHelpDocumentsCtrlCAndCtrlBracketDetach'`
  → failed `attachUsage still claims Ctrl+C belongs to the session`.
- GREEN after implementation:
  `go test -count=1 -race -timeout 120s ./internal/attach` → `ok` (2.868s);
  `go test -count=1 -race -timeout 120s ./tui` → `ok` (15.712s);
  `go test -count=1 -race -timeout 180s ./internal/app -run 'Attach'` → `ok` (7.395s);
  `go test -count=1 -timeout 240s ./internal/attach ./tui ./internal/app` → all
  three `ok` (`attach` 1.849s, `tui` 10.893s, `app` 23.657s).
- Quality gates (each run as its own command): `go vet ./...` (exit 0),
  `GOOS=linux GOARCH=amd64 go vet ./...` (exit 0),
  `GOOS=windows GOARCH=amd64 go vet ./...` (exit 0),
  `go vet -tags e2e ./e2e/chatplane` (exit 0), `staticcheck ./...` (0),
  `gocognit -over 15 .` and `gocognit -exact-recursion -over 15 .` (both 0
  warnings), `gocyclo -over 12 .` (only the 6 remaining pre-existing offenders;
  `TestAttachPTYDetachExitsPromptlyAndKeepsServer` removed from list, zero new
  or touched functions >12).
- Real-process PTY run (`/tmp/validate_attach_commit2.py` against fresh
  `go build -o /tmp/goa-attach-test-bin ./cmd/goa` server on `127.0.0.1` with
  local `e2e/mockllm/server.py` and separate real PTYs running `goa attach`):
  - `goa help attach` documented Ctrl+C and Ctrl+] and not "belongs to the session".
  - Multi-line paste with literal `\x03` (`\x1b[200~PASTE-START\x03\nPASTE-END\x1b[201~`)
    did not detach attach and reached the session (server `/s/<id>/text` mirror
    contained `PASTE-START` and `PASTE-END`; paste arriving to terminal via
    `\x03` reached server `MsgInput` intact — literal `\x03` in single-line
    bulk strings without `\n` is filtered by server `Editor.isPrintable` as on
    a local TUI, so attach must not and does not detach on it).
  - Started a real slow busy turn (`SLOW-TURN-START` → 1200 unique tokens with
    `SLOW-DONE` sentinel), verified streaming on server screen, then sent raw
    `\x03` to the attach PTY: attach exited **0 in 0.067s** with `\x1b[r`,
    `\x1b[?25h`, `\x1b[?7h` in exit bytes, no `\x1b[<u`, and server `/healthz`
    returned 200. The busy turn ran all the way to completion (`SLOW-DONE`
    appeared on server screen) after attach detached — it was NOT cancelled.
  - Re-attached (#2): typing `REATTACH-OK` reached the session; CSI-u Ctrl+C
    (`\x1b[99;5u`) exited 0 within 4s; `/healthz` 200.
  - Re-attached (#3): Ctrl+] exited 0; `/healthz` 200.
  - Server and mock LLM killed in `finally`; `ps` verified zero leftover
    `goa-attach-test-bin` or `mockllm/server.py` processes.
  - Note: `goa server` was terminated with SIGKILL (`srv.kill()`) per project
    rule that `goa server` ignores SIGINT/SIGTERM; `ps` confirmed cleanup.

**Resolution.** Added `internal/attach/detach_input.go` with pure
`isLocalDetachInput` and `Client.handleLocalInput` / `Client.handleLocalPaste`;
`Run` now routes keys to `handleLocalInput` (calling `c.finish(nil)` on
`DetachKey` or any Ctrl+C encoding, which closes socket + `done` and clears
`pendingInput`) and registers `handleLocalPaste` on terminals implementing
`SetPasteHandler` (`*tui.ProcessTerminal` does via `tui.StdinBuffer`'s new
paste-tagged `ProcessEvents`/`StdinEvent` API). `Run` defers `c.screen.Stop()`
before `c.term.Stop()` (LIFO) on all exits once `screen.Start()` ran
(`screenStarted` flag). Updated `attachUsage`, `cli_help.go` short synopsis,
`webServerUsage`, and user-facing docs/README so Ctrl+C and Ctrl+] are both
documented as local detach while `/quit` and `goa server stop` stop the
session/server. Refactored `TestAttachPTYDetachExitsPromptlyAndKeepsServer`
below the gocyclo 12 budget (pre-existing `gocyclo -over 12 .` count is now 6).

Tests:
- `internal/attach/detach_input_unit_test.go`: `TestIsLocalDetachInput`, `TestHandleLocalInputCtrlCDropsQueuedInput` (added)
- `internal/attach/client_detach_input_test.go`: `TestAttachInputCtrlCDetachesLocallyWithoutSendingToServer`, `TestAttachInputDetachKeyStillDetaches`, `TestAttachInputPasteWithLiteralCtrlCIsForwardedNotDetach` (added)
- `tui/terminal_paste_unix_test.go`: `TestProcessTerminalPasteHandlerReceivesPasteBodySeparateFromKeys` (added)
- `internal/app/attach_pty_ctrlc_e2e_unix_test.go`: `TestAttachPTYCtrlCDetachesLocallyWithoutStoppingSession` (added)
- `internal/app/attach_help_test.go`: `TestAttachHelpDocumentsCtrlCAndCtrlBracketDetach` (added)
- `internal/app/attach_pty_e2e_unix_test.go`: `TestAttachPTYDetachExitsPromptlyAndKeepsServer` (refactored to gocyclo ≤12, strengthened exit auto-wrap/caret assertions, kept passing)
