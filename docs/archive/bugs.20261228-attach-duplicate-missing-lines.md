# `goa attach` produces duplicate lines and missing lines on screen and in scrollback

**Observed.** Lines appear twice (both in native scrollback and on screen), and
other lines never appear or vanish after scrolls, resizes, reconnects, or when
a second client attaches to the same server session. After a scroll batch
arrives the upper part of the terminal screen shows shifted/blank/wrong
content.

**Expected.** Every transcript row enters native scrollback exactly once and
every live screen row matches the server's screen at its revision — identical
to what the TUI renders, stable across bursts, resizes, reconnects and multiple
simultaneous attachments.

**Review.** Six compounding transport, snapshot and rendering defects:
1. `wsClient` (`internal/webui/transport_ws.go`) dropped delta frames silently:
   `enqueueFrame` popped EVERY queued frame out of `c.frames` before pushing
   the new frame, leaving at most one frame queued regardless of `wsQueue`.
   Because `CellGrid.Patches()` advances the shared diff baseline `g.prev` once
   per global publish, any dropped delta frame permanently lost its row
   changes for that client.
2. `wsClient` split `p.Scrollback` into a separate `batches` channel while
   stripping it from the queued frame; `writeLoop` preferred `frames` over
   `batches` and `outboundIsOver` selected randomly between ready channels, so
   a frame could be written before an earlier frame's scrollback batch.
   `writeFrame` also wrote `p.Data` before `p.Scrollback` on the socket.
3. Late `Screen.Scrollback` / non-atomic `applyBatch` (`internal/attach/render.go`)
   applied transcript batches after (or separately from) painting frame
   patches: `applyBatch` used a physical `scrollUp(k)` without repainting all
   shifted rows, and `Scrollback` stamped rows via `cup(1,1)` + LF then repainted
   only `s.lastPatches` (often just one spinner/editor row), leaving the rest
   of the physical screen shifted/blank and pushing wrong rows into native
   scrollback on subsequent scrolls.
4. `VirtualTerminal.FullFrame()` (`internal/webui/terminal.go`) was destructive
   to shared state: it called `grid.FullPatches()` (overwriting `g.prev` and
   clearing `stateDirty` for all clients, folding unpublished changes into the
   baseline without sending them to already-connected clients) and
   `grid.TakeScrollback()` (advancing global `sentScrollback` and clearing
   `replacePending`, stealing unscrolled transcript rows and `Replace` flags).
   `newBlocksSnapshotFrame` also called `FullPatches()`, so a blocks-plane
   attach/resync could likewise steal pending cells deltas.
5. `handleWS` (`internal/webui/server.go`) registered the client in the hub
   BEFORE building and sending `AttachFrame`, and `publish` incremented
   `frameNo`, computed `Patches()`/`TakeScrollback()` and called `sink.Publish`
   without serialization against snapshot building — concurrent publishes
   could enqueue deltas before the snapshot, or compute state before the
   snapshot and fan out after it.
6. `goa attach` (`internal/attach/client.go`) ignored frame sequence numbers
   (`onFrame` painted everything and overwrote `lastSeq`, never dropping stale
   frames, never detecting seq gaps, never sending `hello{since:lastSeq}`),
   applied `MsgScrollback` immediately on arrival without pairing by `seq`,
   sent a redundant connect-time `hello`, and neither `goa attach` nor browser
   `app.js` `onScrollback` deduplicated overlapping transcript rows by absolute
   `Row` index after a snapshot re-baseline.

Related defects inside the same lossless slow-client/farewell contract found
and fixed during this work (not separate user items):
- A `slow_client` bye (the very signal hub's slow-client policy sends to a
  client whose lossless FIFO overflowed so it reconnects for a clean snapshot)
  was treated as a terminal session end by `goa attach` (`SessionEnded` →
  `Run` exits) and by browser `app.js` (`detached = true` → reconnect machinery
  disabled, page frozen on `"closed: slow_client"`).
- `wsClient.flushControl` polled `len(c.control) == 0` (queue dequeue), not
  completion of the socket write: `Close()` closed the TCP socket while
  `writeControl` was still writing `bye` (`session ended`, `viewer limit
  reached`, `slow_client`), causing clients to see raw EOF/reset instead of
  the farewell control message (caught by `-race` in `TestClientByeOnServerClose`).

**Fix plan.**
- Server transport (`internal/webui/transport_ws.go`): one bounded FIFO
  `queue chan *Payload` (`wsQueue = 64`) keeping `Data` and `Scrollback`
  together on the intact `*Payload` (never stripped/re-allocated). Non-blocking
  `Send` returns `false` on full queue or closed client — zero eviction, zero
  silent delta drops. `Hub.Publish`'s existing slow-client policy removes the
  slow client, sends `CtrlBye` `"slow_client"` and closes it. `writeFrame`
  writes `p.Scrollback` (when non-empty) immediately before `p.Data`.
  `writeLoop`/`outboundIsOver` read the single `queue` (with non-blocking FIFO
  priority over other ready events); `pendingCtrl` atomic counter (incremented
  before enqueue, decremented after `writeControl` finishes) makes
  `flushControl` wait for actual socket write completion before closing.
- Non-mutating snapshots (`internal/webui/cells.go`, `terminal.go`): add
  `CellGrid.SnapshotPatches()` (all current screen rows under `RLock`, no
  writes to `g.prev`, `stateDirty`, `pending` or emulator dirty flags) and
  `CellGrid.SnapshotScrollback()` (`[ScrollbackBase(), base+len)` via
  `rowsFromLocked` with absolute `Row`, `Replace: true`, non-consuming). Make
  `VirtualTerminal.FullFrame()` use both and set `f.Full = true` and
  `f.ScrollbackReplace = true` (so `EncodePayload` emits `sbr:true` even with
  0 rows to clear stale client transcripts), keeping `f.Seq = v.Seq()`. Make
  `newBlocksSnapshotFrame` use `SnapshotPatches()` too so blocks snapshots
  never steal cells deltas.
- Snapshot-before-hub serialization (`terminal.go`, `hub.go`, `server.go`):
  add `VirtualTerminal.publishMu` held across grid mutation + `publish` (and
  across `frameNo` increment, `Patches`/`TakeScrollback` and `sink.Publish` in
  `publishLocked`), and hold it for `handleWS` snapshot attach and `resyncer`
  snapshot sends. Under `publishMu`, `prepareCellsSnapshotLocked` flushes
  pending unpublished deltas to existing cells clients first (or advances
  `g.prev`/`sentScrollback` directly when no cells clients are in hub) so the
  joining client's snapshot baseline equals shared `g.prev`/`sentScrollback`
  (`prepareCellsSnapshotLocked`). `Hub.AttachWithSnapshot` then holds `h.mu`
  while registering the client and building + enqueuing its snapshot so no
  `Publish` fan-out can interleave between snapshot and registration.
  `handleWS` runs `ensureLegacyRender` and handshake `sizeFromQuery` `Resize`
  BEFORE snapshotting/registering in hub.
- Slow-client client recovery: `goa attach` `onControl` treats `slow_client`
  `CtrlBye` as retryable (`errSlowClientResync`, does not close `c.done`) so
  `serve` reconnects and repaints from a fresh snapshot; browser `app.js` `bye`
  handler closes socket (or SSE stream + reopen) for `msg.text === "slow_client"`
  without setting `detached = true`. Non-slow `bye` still ends cleanly.
- `goa attach` protocol (`internal/attach/client.go`): `resetStreamState` on
  `newClient` and each new socket resets `lastSeq = 0`, `sbMark = -1`, pending
  batch map and `lastHelloAt`. Remove connect-time `hello` (rely on server's
  `AttachFrame`). `acceptSeq` accepts `f.Full` as base, drops non-full
  `f.Seq <= lastSeq`, and on delta gap (`lastSeq != 0 && f.Seq > lastSeq+1`)
  sends throttled `hello{since:lastSeq}` (~100 ms via injectable `c.now`
  clock, default `time.Now`) and skips gapped delta (`lastSeq` unchanged).
  `onScrollback` stores `(seq, batch)` in a map bounded to 8 (oldest dropped);
  `onFrame` pairs matching `seq` batch and discards stale/superseded batches
  into `render(f, batch)` → `Screen.Frame(f, batch)`. `filterScrollback`
  skips `rp.Row < sbMark` (mark resets to `-1` on `Replace`, on `f.Full`
  re-baseline, and on new socket; first row initializes mark at arbitrary
  `base`), preserving non-nil `Replace` batches even with 0 rows.
- Atomic `Screen` (`internal/attach/render.go`): `Frame(f, batch)` updates
  `s.model` from patches, then if `geomChanged || f.Full || batch` has
  transcript work (`Replace` or `len(Rows) > 0`) stamps `batch` via
  `writeTranscript` (emits `eraseScrol` on `Replace`, pushes each authoritative
  row once via `cup(1,1)`+LF at `cup(rows,1)`) and repaints ALL model rows via
  `repaintAll` + cursor + title (keeping `physAtCursor` and `clearScreen` — Goal
  8 owns minimal-diff painting). Plain delta frames with no batch work paint
  only `f.Patches` rows + cursor + title. `Screen.Scrollback` delegates to
  stamp + full model repaint (never `lastPatches` subset).
- Browser `app.js`: `onScrollback` (cells plane only) tracks `transcriptNextRow`
  high-water mark, skips `item.row < transcriptNextRow` on non-`sbr` batches,
  appends accepted rows and advances mark; `clearTranscript` resets mark to
  `-1` BEFORE its empty-list early-return (runs on every `msg.sbr`, including
  snapshot baselines and empty `sbr`).
- Tests that pinned old split/newest-wins/single-message-snapshot contracts
  updated to the new contract (absolute `Row` offsets in scrollback harness
  helpers; WS `readFrame`/`readFirstFrame` skip `scrollback` messages; SSE live
  test uses `awaitEvent`). Docs (`docs/WEBUI.md`, `specs/webui.md`,
  `specs/webui-openwebui-ui.md`) updated where they described `wsQueue`
  newest-wins dropping or old scrollback ordering.
- Left to next goal (ownership split, NOT implemented here): `helloThrottle`
  on `PlaneCells` in `resyncer`, `VirtualTerminal.Resize` coalescing, client
  `sendResize` coalescing, `visSet` cursor flag, single-`strings.Builder`
  buffering, removing `clearScreen` from `repaintAll`, and minimal-diff
  `runsEqual` row painting.

**Tests.**
- Server transport unit + real WS tests (`internal/webui`):
  `TestWSDeliversEveryDeltaFrameWithoutSilentDrops` (30 rapid scrolling delta
  frames all delivered in contiguous seq order, each immediately preceded by
  its own `scrollback` batch, each carrying its marker patch),
  `TestWSSendReturnsFalseOnFullQueueWithoutEvicting` (non-blocking false on
  full `wsQueue`, all queued payloads intact and unstripped, false when
  closed), `TestHubClosesSlowClientWhenFIFOFullWithoutEvicting` (hub removes,
  sends bye and closes slow client on overflow, queued items not evicted),
  `TestWSCloseDeliversFarewellControlBeforeSocketClose` (25 iterations of
  enqueue frame + `session ended` control + immediate `Close` all deliver bye
  before socket close).
- Snapshot / hub race tests: `TestFullFrameSnapshotLeavesGridDiffAndScrollbackUntouched`
  (byte/deep-equal `g.prev`, `pending`, `sentScrollback`, `replacePending`,
  `stateDirty` before/after `FullFrame`; all rows + retained `Row` indices +
  `sbr:true` wire baseline even with 0 rows),
  `TestAttachFrameSnapshotDoesNotStealStateFromExistingClients` (client A WS
  attached with unshipped `replacePending` deltas; direct `FullFrame` plus
  real second same-geometry WS client B join; publish → both converge exactly
  to server screen and retained transcript), `TestWSSnapshotPrecedesHubDeltasForJoiningClient`
  (continuous concurrent publishes while 6 clients join and stay attached;
  first frame always `Full`, every `sb` immediately followed by same-seq
  `frame`, strict `seq == prev+1` contiguity and final screen + retained
  scrollback window parity under `-race`).
- Browser `app.js` goja tests: `TestClientJSScrollbackDeduplicatesByAbsoluteRow`,
  `TestClientJSScrollbackUntouchedOnBlocksPlane`,
  `TestClientJSSlowClientByeReconnectsWhileSessionByeStops`.
- Attach client / Screen unit + WS parity tests (`internal/attach`):
  `TestAttachClientDropsStaleAndHealsSeqGapsWithThrottledHello` (fake clock
  throttling, stale drop, skip until Full, recovery),
  `TestAttachClientPairsScrollbackWithFrameAndDropsOrphans` (no mutation before
  matching frame, orphan discarded, map capped at 8),
  `TestAttachClientScrollbackHighWaterDedupe` (non-zero base, overlap skip,
  empty Replace wipes scrollback and repaints model, full re-baseline),
  `TestAttachWireProtocolHealsStaleGapAndPairsBatchesOverWebSocket` (scripted
  real WS server → real `Run` → `tui.TermEmulator`),
  `TestClientResetPerConnectionSeqAndScrollback`,
  `TestAttachSlowClientByeReconnectsForSnapshotInsteadOfExiting` (socket 1
  `slow_client` bye → socket 2 fresh snapshot on same `Run`),
  `TestAttachClientSlowClientByeIsRetryableWhileSessionByeFinishes`,
  `TestScreenParityWithServerGridAcrossBurstsClearsAndResizes` and
  `TestMultiClientWebSocketParityThroughBurstsJoinsAndResizes` (cell-exact
  visible + cursor + `ScrollbackCells()` parity with server `CellGrid` through
  styled bursts, multi-scroll, `3J` replacement, resize down/up, clear/full
  republish and mid-unshipped multi-client joins).
- Real PTY tests: `TestAttachPTYEndToEnd` (existing) and new
  `TestAttachPTYMultiClientBurstParity` (`internal/attach/render_pty_multi_unix_test.go`:
  real PTY `goa attach` clients A, B, C plus 3 transient clients joining and
  leaving mid-burst, unshipped `replacePending` on C's attach, `3J` wipe
  re-emission, resizes to 30x6 and back to 40x8 — `e2eScreensAgree` comparing
  visible screen, cursor AND `emu.ScrollbackCells()` against `grid.Scrollback()`
  after every phase).
- Updated existing tests (`transcript_client_test.go` absolute `Row` batch
  helpers/callers; `follow_tail_race_test.go` contiguous batch offsets;
  `server_test.go` `readFrame`; `checkpoint_auth_test.go` `readFirstFrame`;
  `transport_test.go` `TestSSE_DeliversLiveFrames`).

**Validation.**
- RED before fix (run against `HEAD` `d52e8723` production and helper test
  files via temporary checkout with trap restore; new-field unit tests
  excluded/mirrored via HEAD-compatible probe):
  - `TestWSDeliversEveryDeltaFrameWithoutSilentDrops`: FAIL (`received 27/30
    frames (silent delta frame drops)`).
  - `TestFullFrameSnapshotLeavesGridDiffAndScrollbackUntouched`: FAIL
    (`prevSame=false sent=0/3 repl=true/false state=true/false`).
  - `TestAttachFrameSnapshotDoesNotStealStateFromExistingClients`: FAIL
    (client A lost `"pending-screen-row"` and `"push-2"` row deltas and
    `"hist-A"`/`"hist-B"` transcript rows).
  - `TestWSSnapshotPrecedesHubDeltasForJoiningClient`: FAIL
    (`scrollback batch seq=1 not immediately followed by its frame`).
  - `TestClientJSScrollbackDeduplicatesByAbsoluteRow`: FAIL (`after overlapping
    batch transcript has 7 rows, want 5`).
  - `TestClientJSSlowClientByeReconnectsWhileSessionByeStops`: FAIL
    (`slow_client bye did not close the live socket to trigger reconnect`).
  - HEAD-compatible attach wire probe matching `TestAttachWireProtocolHealsStaleGapAndPairsBatchesOverWebSocket`:
    FAIL (`no gap hello since=11: read tcp ... i/o timeout`).
- GREEN after fix:
  - `go test -count=1 -timeout 240s ./internal/webui ./internal/attach` → both
    `ok` (`webui` 12.33s, `attach` 2.45s).
  - `go test -count=1 -race -timeout 240s ./internal/attach` → `ok` (3.75s);
    `go test -count=1 -race -timeout 240s ./internal/webui` → `ok` (75.26s).
    (`-race` initially caught `TestClientByeOnServerClose` failing because of
    the `flushControl` dequeue-vs-write race → fixed root cause with
    `pendingCtrl` and added `TestWSCloseDeliversFarewellControlBeforeSocketClose`,
    then `-race` passed on both packages.)
  - `go test -count=1 -race -timeout 200s ./internal/attach -run 'PTY|Attach|Scrollback|Screen' -v`
    → all PASS including `TestAttachPTYEndToEnd` and `TestAttachPTYMultiClientBurstParity`.
  - `go test -count=1 -timeout 240s ./internal/app -run 'TestAttachPTY' -v` →
    `TestAttachPTYCtrlCDetachesLocallyWithoutStoppingSession`,
    `TestAttachPTYDetachExitsPromptlyAndKeepsServer`,
    `TestAttachPTYTwoSimultaneousClients`,
    `TestAttachPTYBurstBackspacePasteReachEditor` all PASS.
  - Real-process compiled-binary PTY validation (built real `goa` binary to
    `/tmp/goa-validate-bin`, started real `goa server` binary subprocess with
    `--server-ui cells` and mock LLM `e2e/mockllm/server.py`, attached TWO real
    `goa attach` binary processes in real PTYs 100x30, typed prompts on client 1,
    attached client 2 mid-stream, typed prompt 3 on client 2, then compared
    PTY-decoding `tui.TermEmulator` (`SetScrollbackStorage(true)`) visible
    rows and `ScrollbackCells()` against a fresh server WS snapshot):
    both clients matched screen 30/30 rows and native scrollback exactly
    (199 rows client == 199 rows server, identical order/content, no
    duplicates or gaps). Cleanup used `SIGKILL` + `Wait()` on `goa server`
    (since server ignores SIGINT/SIGTERM), `Process.Kill`/`Wait` on attach and
    mock processes; `ps` verified zero leftover `goa`/`mockllm` processes.
  - Real headless Chromium e2e (`-tags e2e`, `W5_CHATPLANE_ROOT=/tmp/goa-e2e-cells`),
    each run separately on final code:
    - `-run 'TestDefaultChatAndPlaneOverrides|TestConsolePlaneBlocksShowsConversationInBlocksWithBandOnlyGrid|TestConsolePlaneCursorVisibleOnInputLine'`
      → `ok` (27.28s), `final_ps_leaked_processes=0`, `browser_cleanup_ok=true`.
    - `-run 'TestTerminalPlaneShowsLiveGridWithScrollingScrollback|TestLazyRenderLoopWithGoAttachOnChatServer'`
      → `ok` (19.82s), `final_ps_leaked_processes=0`, `browser_cleanup_ok=true`.
    - `-run 'TestSlowConsumerIsolation|TestReconnectDeltaAndSnapshotHealing'`
      → `ok` (11.61s), `final_ps_leaked_processes=0`, `browser_cleanup_ok=true`.
  - Static / complexity gates (each run separately):
    `go vet ./...`, `GOOS=linux GOARCH=amd64 go vet ./...`,
    `GOOS=windows GOARCH=amd64 go vet ./...`,
    `go vet -tags e2e ./e2e/chatplane`, `staticcheck ./...` all exit 0;
    `gocognit -over 15 .` 0 warnings;
    `gocyclo -over 12 .` reports ONLY the 6 remaining pre-existing baseline
    entries (`TestProjectorSpinnerChangedOp` 17, `TestUixLoopStrikeWithBufferedCallsExecutesThem` 14,
    `(*Agent).classifyPrematureStop` 13, `(*App).pushPluginSegments` 13,
    `TestRunServerStopSelectsByAddrAmongSeveral` 13, `TestServerStateAddRemoveRoundtrip` 13 —
    the 7th, `TestAttachPTYDetachExitsPromptlyAndKeepsServer`, was already
    refactored ≤12 by commit `d52e8723`; next complexity goal should skip 7 → 6
    remaining). Zero new `gocognit`/`gocyclo` entries added.

**Resolution.** Replaced `wsClient`'s split newest-wins `frames` and
lossless `batches` queues with one bounded FIFO `queue chan *Payload`
(`wsQueue = 64`, intact `*Payload` pointers) with non-blocking non-evicting
`Send` (`false` on full queue → `Hub.Publish` slow-client policy closes client
with `slow_client`), `writeFrame` writing `p.Scrollback` immediately before
`p.Data`, and `pendingCtrl` tracking so `Close` flushes control writes before
closing the socket. Added non-mutating `CellGrid.SnapshotPatches` and
`SnapshotScrollback`, switched `VirtualTerminal.FullFrame` and blocks snapshot
band rows to them (`ScrollbackReplace = true` always, absolute `Row` indices
preserved), serialized publishes and grid writes with `VirtualTerminal.publishMu`,
and added `Hub.AttachWithSnapshot` + `prepareCellsSnapshotLocked` so `handleWS`
applies handshake geometry before snapshotting, flushes unpublished deltas to
existing cells clients first, and enqueues the snapshot under hub fan-out lock
before any hub delta can reach the joining client (same serialization applied
to `resyncer` answers). Made `goa attach` track `lastSeq` per connection
(dropping stale/duplicate deltas, sending throttled `hello{since:lastSeq}` on
gaps and skipping gapped deltas until a Full snapshot, removing connect-time
`hello`), pair `MsgScrollback` with `MsgFrame` by `seq` into `Screen.Frame(f, batch)`,
deduplicate transcript rows by absolute `Row` high-water mark (reset on
`Replace`/full snapshot), and apply batch stamping + full-model repaint
atomically in `Screen.Frame` (and `Screen.Scrollback`). Implemented identical
high-water `row` dedupe in browser `app.js` `onScrollback` (resetting mark on
`sbr` even when transcript is already empty), and made both `goa attach` and
`app.js` reconnect on `slow_client` bye while still exiting/stopping on real
session `bye`. Updated affected tests and transport docs and removed the item
from `bugs.md`.

Tests:
- `internal/webui/ws_lossless_snapshot_test.go`: `TestWSDeliversEveryDeltaFrameWithoutSilentDrops`, `TestFullFrameSnapshotLeavesGridDiffAndScrollbackUntouched`, `TestAttachFrameSnapshotDoesNotStealStateFromExistingClients`, `TestWSSnapshotPrecedesHubDeltasForJoiningClient`, `TestClientJSScrollbackDeduplicatesByAbsoluteRow`, `TestClientJSSlowClientByeReconnectsWhileSessionByeStops`, `TestClientJSScrollbackUntouchedOnBlocksPlane` (added)
- `internal/webui/ws_queue_policy_test.go`: `TestWSSendReturnsFalseOnFullQueueWithoutEvicting`, `TestWSCloseDeliversFarewellControlBeforeSocketClose`, `TestHubClosesSlowClientWhenFIFOFullWithoutEvicting` (added)
- `internal/attach/client_sync_parity_test.go`: `TestAttachClientDropsStaleAndHealsSeqGapsWithThrottledHello`, `TestAttachClientPairsScrollbackWithFrameAndDropsOrphans`, `TestAttachClientScrollbackHighWaterDedupe`, `TestScreenParityWithServerGridAcrossBurstsClearsAndResizes`, `TestMultiClientWebSocketParityThroughBurstsJoinsAndResizes`, `TestAttachWireProtocolHealsStaleGapAndPairsBatchesOverWebSocket`, `TestAttachSlowClientByeReconnectsForSnapshotInsteadOfExiting`, `TestAttachClientSlowClientByeIsRetryableWhileSessionByeFinishes`, `TestClientResetPerConnectionSeqAndScrollback` (added)
- `internal/attach/render_pty_multi_unix_test.go`: `TestAttachPTYMultiClientBurstParity` (added)
- `internal/webui/transcript_client_test.go`: `TestClientJS_TranscriptIsBounded`, `TestClientJS_TranscriptDropsOldestRows`, `TestClientJS_TranscriptTrimCompensatesScroll`, `TestClientJS_TranscriptTrimDoesNotGoNegative`, `TestClientJS_TranscriptTrimKeepsFollowTailArmed`, `TestClientJS_TranscriptBoundSurvivesRepeatedScrolling`, `TestClientJS_TranscriptReplaceDropsWhatTheClientAlreadyHad`, `TestClientJS_TranscriptReplaceWithoutRowsClearsTheList`, `TestClientJS_TranscriptScrollsWithoutASpacer` (updated absolute `Row` helper arguments)
- `internal/webui/follow_tail_race_test.go`: `TestClientJS_FollowTailSurvivesLateScrollEventAfterGrowth`, `TestClientJS_UserScrollUpWhileTailQueuedStillDetaches` (updated contiguous absolute `Row` arguments)
- `internal/webui/server_test.go` (`readFrame` helper) and `internal/webui/checkpoint_auth_test.go` (`readFirstFrame` helper): skip scrollback/control WS documents when reading frames
- `internal/webui/transport_test.go`: `TestSSE_DeliversLiveFrames` (uses `awaitEvent` to await the live update past the snapshot `sbr` SSE event)
