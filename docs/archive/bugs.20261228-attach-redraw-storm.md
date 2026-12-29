# `goa attach` redraws too much (full-screen clears and stamp storms)

**Observed.** `goa attach` visibly repainted and cleared far too often: flickering
`\x1b[2J` screen clears on attach and during transcript re-emits, repeated
whole-screen repaints while output streamed, thousands of tiny `WriteString`
syscalls per frame, and long freezes/redraw storms when transcript history was
re-emitted. Fresh attach also delivered two full snapshots (connect `hello`
plus server `AttachFrame`) and a redundant resize round trip, and terminal
resize published a throwaway pre-layout full frame immediately superseded by a
second full frame.

**Expected.** `goa attach` paints minimally and coalesces output like a
well-behaved terminal client: steady-state updates repaint only changed rows
(usually 1–2 rows), initial attach paints once from the authoritative snapshot,
scrolled-off lines reach native scrollback once by physical scrolling without
re-stamping, and each logical frame reaches the terminal in one contiguous
`WriteString` (or zero writes when nothing changed). Connect sends one full
snapshot without redundant `hello`/`resize`, resize publishes one authoritative
post-layout frame (no-op on unchanged geometry), and screen + native scrollback
stay exact with server `CellGrid` across bursts, scrolls, resizes and joins.

**Review.** Five compounding causes confirmed in code and reproduced by tests:
1. Double snapshot on connect: `handleWS` sends `AttachFrame`, client sent
   `hello{since:0}` and `sendResize()` after dial, and `resyncer` applied
   `helloThrottle` only to `PlaneBlocks`. Cells `hello{since:0}` fell through
   `VirtualTerminal.Resync`'s `since != 0` guard into a second full `AttachFrame`.
2. `Screen.repaintAll` emitted `clearScreen` (`\x1b[2J\x1b[H`) and painted all
   model rows on every `f.Full`, geometry change or `batch.Replace`/`len >= rows`,
   even when overwriting rows with runs + SGR reset + EL already replaces every
   cell.
3. `writeTranscript` stamped each row individually (`cup(1,1)` + runs +
   `cup(rows,1)` + `\n`) with its own `WriteString` calls, and `Scrollback` then
   repainted all `lastPatches` rows again. Non-replace scroll batches never used
   the existing physical lines already on screen, so scrolled-off rows were
   re-emitted and re-pushed, or shifted rows were needlessly repainted.
4. `Screen.paintRow` painted every patch in `f.Patches` (including duplicate
   row patches and rows whose runs matched what was already physically on that
   terminal row) in separate `WriteString` syscalls, so terminals drew torn
   intermediate states. `drawCursor` also had an unreachable `!s.cursorSet`
   visibility check after `cursorSet` had already been set above it, conflating
   visibility with position state.
5. `VirtualTerminal.Resize` called `v.grid.Resize` + `v.publishLocked(true)`
   before `onResize`. `TUI` resize callback is `RequestRender`, which only sets
   `renderDirty` for the next 33ms ticker — layout had not run yet, so the first
   full frame was pre-layout and immediately superseded by the engine's next
   render (with a second `Replace` transcript batch). Client `sendResize` also
   sent a resize on every SIGWINCH and right after dial without comparing last
   announced geometry.

Two further real defects found by real PTY process validation were fixed in
their own commits per Global Contract rule 3 (archived separately):
- `5e4a4fc2` (`docs/archive/bugs.20261228-term-emulator-partial-utf8.md`):
  `TermEmulator.Process` did not buffer partial multi-byte UTF-8 runes across
  chunk boundaries, corrupting PTY chunk decodes (and real terminal streams).
- `0342ba91` (`docs/archive/bugs.20261228-processterminal-onresize-not-fired.md`):
  `ProcessTerminal.Start` never called `onResize` on SIGWINCH because only
  `tui.TUI.listenResize` read `resizeEvents`, leaving `goa attach` deaf to real
  terminal window resizes.

**Fix plan.**
- Server (`internal/webui/server.go`, `internal/webui/terminal.go`):
  - Apply `helloThrottle.allow` to `PlaneCells` in `resyncer` as well as blocks
    (`helloAttachGrace` for `since < attachSeq`, `helloReplyInterval` coalescing).
    Record `throttle.record(false, f.Seq, now)` for cells replies (screen
    snapshots are not multi-megabyte block journals, so no 1s full-journal
    cooldown blocks cells gap healing). Genuine `since != 0` gap hellos after
    reply interval — and `since=0` after grace — still get `FullFrame`.
  - `VirtualTerminal.Resize`: early-return on unchanged clamped geometry before
    `grid.Resize` (no `replacePending`, no callback, no publish, no scrollback
    wipe). On real change, `grid.Resize`, mark `resizePending`, call `cb()` with
    no pre-layout publish. `publishLocked` upgrades `cellsFull` (cells plane
    only, `FullPatches` + `Full:true` so unchanged-blank rows are still shipped
    and stale cells cleared; blocks plane keeps its normal `full`/`bandMoved`
    rules so band frames never reset client grids) and consumes
    `resizePending`. `WriteString` publishes whenever `resizePending` even if
    compositor bytes made no cell delta. A coalesced fallback `time.AfterFunc`
    (`resizePublishDelay = 50ms`) ships the owed full cells frame only if
    neither a synchronous callback nor the engine's render already did;
    cancelled/consumed cleanly and stopped in `Stop()`.
- Client `Screen` (`internal/attach/render.go`):
  - Every logical method (`Start`, `Stop`, `Attach`, `Frame`, `Scrollback`,
    `SetTitle`) builds one `strings.Builder` via helpers taking `*strings.Builder`
    and flushes once through `flush(b)` (`WriteString` only when `b.Len() > 0`).
    `Attach` combines setup and frame in one builder/one write.
  - `Start` is the ONLY place emitting `clearScreen` (`\x1b[2J`), once, plus
    `autoWrapOff` and `hideCursor`. `repaintAll` never clears: it walks model
    rows once (deduplicating patches automatically because patches are applied
    to `s.model` first and painting iterates rows), painting only rows where
    canonical normalized runs differ from known `physModel` rows, at `cup(r+1,1)`
    with runs + SGR reset + EL (EL only when `runWidth < cols`, preserving
    `6ace9439` full-width row last-cell rule). `invalidatePhys` forces one
    overwrite pass over all model rows after geometry change or stamping.
  - Physical row tracking: `physModel []physRow{runs, known}` stores canonical
    normalized runs per row (`normalizeRunsInto` merges same-style runs,
    normalizes `AttrLink` bit with `Link`, lowercases hex colors, drops empty
    runs, trims trailing default-blank spaces ONLY after merging so interior
    spaces are preserved; `runsEqual` tested for aliases/equivalences). After
    `Start` all rows are known-blank. After row paint `physModel[r]` is set to
    painted canonical runs.
  - Non-replace scroll of `k` rows (`0 < k < rows`, unchanged geometry, and
    pre-frame `s.model[0..k-1]` matching `batch.Rows` via `runsEqual`):
    `scrollUp(k)` emits `regionReset` + `cup(rows,1)` + `k` line feeds ONCE
    into the builder so existing physical top `k` lines go to native scrollback
    once each, `shiftPhysModel(k)` shifts physical rows up with known-blank
    tail rows, `s.model` gets `f.Patches` (absolute post-scroll row indices),
    and only rows differing from post-scroll `physModel` are painted. Divergent
    top rows, `k >= rows` or geometry change fall back to batched
    `writeTranscript` stamping + `invalidatePhys` + full diff repaint.
  - `Replace` batch: if identical to `lastReplaceSig` and nothing appended
    since (`!transcriptAppended`) and geometry unchanged, skip entirely (native
    scrollback already equals those exact rows — no `3J` wipe and no re-stamp).
    Otherwise emit `eraseScrol` (`3J`) + batched stamp rows once, invalidate
    `physModel` (needed because `TermEmulator` `3J` also clears visible cells),
    update `lastReplaceSig`, reset `transcriptAppended = false`.
  - Cursor: separate `visSet` flag (reset false in `Start`) emits DECTCEM on
    first draw after `Start` and whenever `cur.Visible` changes; CUP clamped to
    geometry emitted after painting whenever `!physAtCursor` or position
    changed (`physAtCursor = true` after CUP). `physDirty atomic.Bool` set by
    `InvalidatePhysical()` from local SIGWINCH invalidates cached physical rows
    safely across goroutines. `SetTitle` exported for standalone title updates.
- Client (`internal/attach/client.go`):
  - `attachAndServe` no longer calls `sendResize()` after dial (no `hello`
    either — Goal 7 already omitted connect hello; `dial` URL carries `cols`/
    `rows` and server sends `AttachFrame` first).
  - Resize coalescing (`rmu`, `lastCols/lastRows`, `pendCols/pendRows`,
    `resizePending`, `resizeWake` cap 1): `sendResize` skips unchanged last-sent
    geometry or already-pending identical size, overwrites pending slot with
    latest size and non-blocking-wakes `writeLoop`. `dial` initializes
    `lastCols/lastRows` via `noteDialGeometry` from URL geometry. `writeLoop`
    drains `resizeWake` via `flushResize` writing at most one coalesced resize
    per wake via `writeOutbound` (never blocks SIGWINCH goroutine on socket
    I/O). Local `onResize` also calls `screen.InvalidatePhysical()`.
- Tests: redraw-budget, `runsEqual`, scroll/Replace/cursor unit tests, server
  connect/resize throttle tests, real-WebSocket gap-heal test, and a real
  compiled `goa server` + compiled `goa attach` multi-PTY parity and redraw
  budget gate under `//go:build unix` with saved filmstrip dumps.

**Tests.**
- New server tests (`internal/webui/attach_redraw_budget_test.go`):
  `TestAttachConnectSendsSingleFullSnapshot` (dial WS `plane=cells`, one initial
  Full `AttachFrame`, `hello{since:0}` burst produces 0 extra frames during
  grace, genuine `hello{since:<attachSeq>}` after grace heals simulated missed
  deltas with full snapshot, `hello{since:0}` after grace+reply interval also
  answered); `TestVirtualTerminalUnchangedResizeKeepsTranscriptAndDirtyState`.
- Updated/new server resize tests (`internal/webui/terminal_test.go`):
  `TestVirtualTerminal_ResizeFiresCallbackAndFullFrame` (no publish before cb,
  callback sees new geometry, exactly 1 Full frame with all rows patched,
  idempotent repeat no-op); `TestVirtualTerminalResizeSynchronousRenderPublishesOnce`
  and `TestVirtualTerminalResizeAsyncRenderPublishesOnceAfterLayout` (new).
  `recordSink` made mutex-safe (`snapshot()` accessor) with
  `TestVirtualTerminal_WriteUpdatesGrid`, `TestVirtualTerminal_CursorVisibilityFollowsDECTCEM`
  and `internal/webui/blocks_test.go` `TestVirtualTerminal_CellsPlaneUnchanged`
  updated accordingly.
- Updated `internal/webui/blocks_resync_test.go`:
  `TestServerResyncerCellsUnthrottled` renamed to
  `TestServerResyncerCellsCoalescesBurstsAndHealsGaps` (pinned old unthrottled
  cells behavior; now pins grace ignore, burst coalescing to 1 reply and
  post-interval gap heal with full snapshot).
- New client redraw unit tests (`internal/attach/render_budget_test.go`):
  `TestAttachScreenFullRepaintDoesNotClearScreenOrDuplicateUnchangedRows`
  (bugs.md-named contract: 2nd identical Full 0 writes, delta only row 1 once
  with duplicate patches collapsed, zero `2J` after Start, ≤1 WriteString,
  caret CUP re-emitted after paint);
  `TestAttachScreenSpinnerDeltaRedrawBudget` (20 single-row spinner ticks,
  1 WriteString and 1 row paint per tick, ~1000 bytes total for 20 ticks, zero
  `2J`/`3J`, caret accurate); `TestAttachScreenNonReplaceScrollPushesPhysicalTopRowsOnce`
  (k=2 scroll = 2 LFs, 0 re-emission of scrolled-off text, unchanged shifted
  rows 0–1 skipped, new rows painted, cell+cursor+scrollback parity with
  `CellGrid` over 20 more scrolls);
  `TestAttachScreenScrollDivergentTopFallsBackWithoutLosingParity`;
  `TestAttachScreenReplaceBatchDedupAndRestamp`;
  `TestRunsEqualNormalizesEquivalentStyles` (including adjacent default-run
  interior space preservation);
  `TestAttachScreenCursorVisibilityTrackedByVisSet`;
  `TestAttachScreenSingleWritePerOperation` (Start/Attach/Scrollback/SetTitle/
  Stop each exactly 1 WriteString).
- Updated `internal/attach/render_test.go` (`TestScreenWriteTranscript`,
  `TestScreenScrollUp` builder-append signatures; `TestScreenGeometryChangeRepaints`
  asserts zero `2J`, 1 WriteString, all 6 new-geometry rows overwritten and
  exact emulator row text) and `internal/attach/render_extra_test.go`
  (`TestScreenGeometryKeepsModel` asserts model row stays on physical screen
  without re-emitting unchanged physical row).
- New client wire tests (`internal/attach/client_resize_budget_test.go`):
  `TestAttachClientNoRedundantHelloOrResizeAfterDial`,
  `TestAttachClientResizeDedupesUnchangedGeometry`,
  `TestAttachClientWriterCoalescesSIGWINCHBurst`,
  `TestAttachGapHelloHealsThroughRealServerThrottle` (real WS to real
  `webui.Server` `PlaneCells` `resyncer`, drops a delta, `hello{since:lastSeq}`
  heals screen + scrollback to full server parity).
- New real process PTY gate (`internal/attach/pty_process_redraw_budget_unix_test.go`,
  `//go:build unix`): `TestAttachRealProcessesRedrawBudgetAndParity` — builds
  real `goa` binary once, starts real `goa server --server-cells` in a PTY
  against a pure-Go OpenAI SSE mock LLM, attaches real `goa attach` processes
  in PTYs, and compares `TermEmulator` screen + cursor + native scrollback
  with server cells-plane state mirrored over WebSocket. Optional
  `GOA_FILMSTRIP_DIR` saves `.raw` and `.screen.txt` filmstrip files.
- Pre-existing parity gates kept green (including `-race`):
  `TestScreenParityWithServerGridAcrossBurstsClearsAndResizes`,
  `TestMultiClientWebSocketParityThroughBurstsJoinsAndResizes`,
  `TestAttachWireProtocolHealsStaleGapAndPairsBatchesOverWebSocket`,
  `TestAttachPTYEndToEnd`, `TestAttachPTYMultiClientBurstParity`, `internal/app`
  `TestAttachPTYDetachExitsPromptlyAndKeepsServer`, `TestAttachPTYTwoSimultaneousClients`,
  `TestWebUI_RealCommandHelpAppearsOncePerRun` (and all `TestWebUI_LongOutput*`,
  `TestWebUI_LongOutputDuringStreamRendersEachLineOnce`).

**Validation.**
All commands run individually (quality tools not chained per guideline 6):
- `go test -count=1 -timeout 240s ./internal/attach ./internal/webui` →
  `ok github.com/pijalu/goa/internal/attach 8.999s`,
  `ok github.com/pijalu/goa/internal/webui 13.910s` (wall ~15s).
- `go test -count=1 -race -timeout 240s ./internal/attach` → `ok ... 10.528s`.
- `go test -count=1 -race -timeout 240s ./internal/webui` → `ok ... 65.721s`.
- `go test -count=1 -timeout 240s ./tui ./internal/app` →
  `ok github.com/pijalu/goa/tui 13.157s`,
  `ok github.com/pijalu/goa/internal/app 23.647s` (including all `internal/app`
  attach PTY and B2 WebUI output tests; after `ProcessTerminal` fix landed).
- `go vet ./...` → exit 0.
- `GOOS=linux GOARCH=amd64 go vet ./...` → exit 0.
- `GOOS=windows GOARCH=amd64 go vet ./...` → exit 0.
- `go vet -tags e2e ./e2e/chatplane` → exit 0.
- `staticcheck ./...` → exit 0 (0 warnings).
- `PATH="$PATH:/Users/muaddib/go/bin" gocognit -over 15 .` → 0 code warnings.
- `PATH="$PATH:/Users/muaddib/go/bin" gocyclo -over 12 .` → 6 pre-existing
  baseline entries only (`TestProjectorSpinnerChangedOp` 17,
  `TestUixLoopStrikeWithBufferedCallsExecutesThem` 14,
  `(*Agent).classifyPrematureStop` 13, `(*App).pushPluginSegments` 13,
  `TestRunServerStopSelectsByAddrAmongSeveral` 13,
  `TestServerStateAddRemoveRoundtrip` 13); `TestAttachPTYDetachExitsPromptlyAndKeepsServer`
  was already ≤12 before this goal; ZERO new/modified functions over 12 or 15.
- Real headless Chromium e2e (each command run separately with
  `W5_CHATPLANE_ROOT=/tmp/goa-e2e-redraw`):
  - `go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run 'TestConsolePlaneBlocksShowsConversationInBlocksWithBandOnlyGrid|TestConsolePlaneCursorVisibleOnInputLine|TestTerminalPlaneShowsLiveGridWithScrollingScrollback'`
    → `ok ... 30.732s`; verified with `-v` pass (`27.659s`) printing
    `browser_cleanup_ok=true` and `final_ps_leaked_processes=0`.
  - `go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run 'TestDefaultChatAndPlaneOverrides|TestLazyRenderLoopWithGoAttachOnChatServer'`
    → `ok ... 12.743s`; verified with `-v` pass (`13.754s`) printing
    `browser_cleanup_ok=true` and `final_ps_leaked_processes=0`.
- Guideline 5 real PTY filmstrip verification (`TestAttachRealProcessesRedrawBudgetAndParity`
  with `GOA_FILMSTRIP_DIR=/tmp/goa-attach-filmstrip`, `go test -v` PASS in 5.77s).
  Saved `.raw` and `.screen.txt` dumps for all five stages and inspected plain
  `TermEmulator` screen dumps (all matched server grid cells + caret + native
  scrollback cell-for-cell):
  - `01-initial-attach`: `size=100x30 sbRows=0 rawBytes=8067 2J=1 3J=1 rowCUPs=40`.
    Observed rows: 0–8 mascot logo block; 10 `goa coding agent v0.1.0-dev`;
    11 `ctrl+c/d exit | / commands | tab complete | ↑↓ history`; 20–23
    skills/sticky skills/prompt context/`Connected to Mock (mock-chat).`;
    25 & 27 full-width `─` rules; 28 project path; 29 status `(mock) mock-chat • [∞]`.
    Exactly one `2J` (from `Start()`), one initial `Replace` baseline (`3J=1`),
    rows painted once.
  - Streaming turn 1 (46 lines over SSE): `serverFrames=11 clientBytes=18799`
    (avg 1709 B/frame), `rowCUPs=135` (12.27/frame), `2J=0`, `3J=0`.
  - `02-after-streaming-bursts` (after turn 2 with 96 more lines):
    `serverFrames=23` in window 2 (`clientBytes=37767`, avg 1642 B/frame,
    rowCUPs 11.74/frame, `2J=0`, `3J=0`); cumulative since connect STILL `2J=1`,
    `3J=1` (zero screen clears and zero extra scrollback wipes during all
    streaming/spinner phases!). Plain screen rows 0–22 held exact lines
    `stream-073 ...` through `stream-095 ...` (each distinct, no duplicates, no
    missing rows), rules at 25 & 27, path at 28, status `↑100 ↓240 ...` at 29;
    `sbRows=146` matched server scrollback line-for-line. Cumulative
    `rawBytes=64633`, `rowCUPs=445` across initial attach + 142 streamed lines.
  - `03-after-resize-84x24` (real PTY SIGWINCH): `size=84x24 sbRows=152`
    `2J=1` (still zero `2J` after Start!), rules re-laid out to 84 columns at
    rows 19 and 21, path cleanly truncated to 84 cols at row 22 (no stale tail
    cells), status at row 23, rows 0–16 `stream-079`–`stream-095`, server grid
    confirmed `84x24` and full parity held; then resized back to `100x30` with
    parity held.
  - `04-second-client-attach-client1` and `05-second-client-attach-client2`:
    both `size=100x30 sbRows=146`, identical rows (`stream-073`–`stream-095`,
    rules 25/27, path 28, status 29), client 1 cumulative `2J` STILL `1` (second
    client attaching caused zero screen clears on client 1); client 2 initial
    attach itself had `2J=1` and `3J=1` (`rawBytes=24555`).
  - Cleanup: test cleanup killed process groups with SIGKILL and reaped all
    PIDs; `ps` grep for `goa-proc-pty`, `goa-attach-e2e`, `goa-e2e-redraw` and
    `agent-browser-chrome` returned zero leftover processes. User's pre-existing
    Chrome on port 9222 was left untouched.

**Resolution.** Eliminated the `goa attach` redraw storm across transport and
renderer while keeping cell, caret and native-scrollback parity exact:
`resyncer` applies `helloThrottle` to `PlaneCells` (grace + reply-interval
coalescing without blocking post-throttle gap heals); `VirtualTerminal.Resize`
skips unchanged geometry and owes one coalesced full cells frame at the new
geometry after callback/engine render instead of a throwaway pre-layout
snapshot; `Screen` buffers each logical operation into one `strings.Builder`
flushed with at most one `WriteString`, emits `\x1b[2J` only in `Start`, tracks
canonical physical rows (`physModel` + `runsEqual`) to skip unchanged rows and
dedupe patches, pushes matching non-replace scroll batches via ONE physical
`scrollUp(k)` (stamping + full diff repaint fallback on divergence/oversize),
skips identical clean `Replace` batches and stamps changed ones once batched,
tracks DECTCEM separately via `visSet` while preserving `physAtCursor` re-CUP;
`Client` omits post-dial `sendResize` and coalesces/dedupes SIGWINCH geometry
from latest-size slot on `writeLoop` seeded by URL geometry. Two real defects
uncovered by the new real-PTY gates (`TermEmulator` split UTF-8 decoding and
`ProcessTerminal` missing `onResize` delivery) were logged, fixed, tested and
archived in separate commits `5e4a4fc2` and `0342ba91` ahead of this commit.

Tests:
- `internal/webui/attach_redraw_budget_test.go` (`TestAttachConnectSendsSingleFullSnapshot` — new, `TestVirtualTerminalUnchangedResizeKeepsTranscriptAndDirtyState` — new).
- `internal/webui/terminal_test.go` (`TestVirtualTerminal_ResizeFiresCallbackAndFullFrame` — updated, `TestVirtualTerminalResizeSynchronousRenderPublishesOnce` — new, `TestVirtualTerminalResizeAsyncRenderPublishesOnceAfterLayout` — new, `TestVirtualTerminal_WriteUpdatesGrid` / `TestVirtualTerminal_CursorVisibilityFollowsDECTCEM` — updated for mutex-safe `recordSink`).
- `internal/webui/blocks_test.go` (`TestVirtualTerminal_CellsPlaneUnchanged` — updated for mutex-safe `recordSink`).
- `internal/webui/blocks_resync_test.go` (`TestServerResyncerCellsCoalescesBurstsAndHealsGaps` — renamed/updated from `TestServerResyncerCellsUnthrottled` to pin throttled cells resync).
- `internal/attach/render_budget_test.go` (`TestAttachScreenFullRepaintDoesNotClearScreenOrDuplicateUnchangedRows`, `TestAttachScreenSpinnerDeltaRedrawBudget`, `TestAttachScreenNonReplaceScrollPushesPhysicalTopRowsOnce`, `TestAttachScreenScrollDivergentTopFallsBackWithoutLosingParity`, `TestAttachScreenReplaceBatchDedupAndRestamp`, `TestRunsEqualNormalizesEquivalentStyles`, `TestAttachScreenCursorVisibilityTrackedByVisSet`, `TestAttachScreenSingleWritePerOperation` — all new).
- `internal/attach/render_test.go` (`TestScreenWriteTranscript`, `TestScreenScrollUp` — updated builder-append helper calls; `TestScreenGeometryChangeRepaints` — updated to pin zero `2J` and one-write row overwrite).
- `internal/attach/render_extra_test.go` (`TestScreenGeometryKeepsModel` — updated to pin model preservation without redundant repaint of unchanged physical rows).
- `internal/attach/client_resize_budget_test.go` (`TestAttachClientNoRedundantHelloOrResizeAfterDial`, `TestAttachClientResizeDedupesUnchangedGeometry`, `TestAttachClientWriterCoalescesSIGWINCHBurst`, `TestAttachGapHelloHealsThroughRealServerThrottle` — all new).
- `internal/attach/pty_process_redraw_budget_unix_test.go` (`TestAttachRealProcessesRedrawBudgetAndParity` — new real `goa server` + real `goa attach` PTY redraw-budget + parity gate, `//go:build unix`).
