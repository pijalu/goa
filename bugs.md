# Bug and feature Tracking

## Guideline
1. Create a detailed fix plan for each bug - the plan must contain test approach and validation steps - execute the plan and validate the fix when all elements are in place.
2. Any issues found must be fixed and the fix plan must be updated accordingly.
3. Issues found during testing must be fixed and the fix plan must be updated accordingly.
4. Each bug should be moved to docs/archive when tested and closed as the associated plan.
5. Use interactive shell/filmstrip to validate the output of the tool - you must verify the actual terminal output.
6. Check code quality with each tool run separately (do not chain them with `;` or `&&`):
- `go vet ./...`
- `staticcheck ./...`
- `gocognit -over 15 .`
- `gocyclo -over 12 .`
- `go test -count=1 -race -cover ./...`
Fix any issues.
7. Name files, tests, and helpers after the behavior or property they verify — never after milestone/wave/micro-goal codes (e.g. `M13`, `m13`, `M1.3`, `W2`). Examples: `crash_log_preservation_test.go` and `TestProcessTerminalStopConcurrentIdempotent`, not `*_m13_test.go` or `Test...M13`.
! For cognitive and cyclomatic complexity, Pre-existing warnings are acceptable only if they are unrelated to the change and explicitly noted !

At the end of the session - the bug list should be empty, change committed and this file should only contain the guidelines for bug reporting.
If new items are added, restart the process.

Use goals to execute the fix plan - focus on micro tasks goals with new contextto lower context usage - use todos for micro tasks that should share context

Commit at the end of each fix with a clear and descriptive commit message

## Report format
Describe the bug or feature request under `# To fix` below. Keep one section
per item with a short title, the observed behavior, and the expected behavior.

# To fix

Execution contract for every fix goal working below (read first):
`docs/plans/2026-12-28-webui-chrome-and-attach-fixes.md` section **Global execution
contract (mandatory for every fix goal)** — binds scope per goal, union of `bugs.md`
+ spec plans, the user mandate to log in `bugs.md` AND fix any issue discovered
regardless of source, one commit per fix with archival to
`docs/archive/bugs.20261228-<slug>.md` (`**Resolution.**`) and removal from this
file in the same commit, complexity/naming budgets, strict CSP rules, real PTY +
headless Chromium validation, cleanup of all spawned server/browser processes,
and goal completion protocol.

Shared invariants for all WebUI items below:
- Files: `internal/webui/assets/chat-ui.js`, `chat.js`, `chat-modal.js`, `chat.css`.
- Strict CSP / static tests forbid `.style.`, `setAttribute("style", ...)`,
  `innerHTML`, `outerHTML` and inline `on*` handlers in `chat-ui.js` and
  `chat-modal.js`. Style via classes and `data-*` attributes only.
- `#gchat-topbar` must never contain a `<select>` element (checked by
  `TestTitlebarIconControlsUseInlineSVGAndAccessibleNames`). Menus containing
  selects therefore mount outside `#gchat-topbar` (e.g. under `.gchat-main`,
  which is already `position: relative`).
- `#gchat-tools-btn` must stay a `type="button"` button with `aria-label="Configure
  tools"`, `title` starting with `Configure tools`, `.gchat-tool-count` numeric
  badge, inline `<svg>`, bare text matching `/^[0-9]*$/`, and `click` opening the
  Tools palette (`#gchat-tools-list`). `#gchat-tools-btn` and
  `#gchat-diagnostics-btn` SVGs must stay painted with non-zero bounding boxes
  (`e2e/chatplane/webui_fixes_test.go` `titlebarIconIds`).

---

## `goa attach` redraws too much (full-screen clears and stamp storms)

### Observed behavior
`goa attach` visibly repaints/redraws far too often: flickering screen clears,
repeated whole-screen repaints on attach and while output streams, and long
freezes/redraw storms when the transcript scrolls or history is re-emitted.

### Expected behavior
`goa attach` paints minimally and coalesces output like a well-behaved terminal
client: steady-state updates repaint only changed rows (usually 1-2 rows),
initial attach paints once from the authoritative snapshot, and each logical
frame reaches the terminal in one contiguous write instead of a storm of small
writes.

### Root cause / code explanation
1. Double full snapshot on every connect (`server.go` `handleWS` + `client.go`):
   - `handleWS` (~line 641) always sends `AttachFrame` (`Full: true`) before
     `ReadLoop`.
   - Client `attachAndServe` (`internal/attach/client.go` ~lines 312-315) calls
     `c.screen.Start()` and `sendResize()` and immediately queues
     `hello{since: c.lastSeq}` (`since: 0` on first attach).
   - `Server.resyncer` (`server.go` ~line 704) applies `helloThrottle` only when
     `plane == PlaneBlocks`, so cells `hello{since: 0}` reaches
     `VirtualTerminal.Resync` (~line 698) where `since != 0` guard fails for `0`
     and returns `AttachFrame(plane)` again. Result: two full snapshots on every
     fresh attach and every reconnect, plus a redundant resize round trip.
2. `Screen.repaintAll` (`internal/attach/render.go` ~line 369) emits
   `clearScreen` (`\x1b[2J\x1b[H`) and repaints all rows on every `f.Full`,
   geometry change, or `batch.Replace` / `len(batch.Rows) > s.rows` event. The
   TUI compositor's resize/replay path emits `CSI 3J` wipe + transcript batches
   frequently (`replacePending`), and each one triggers `clearScreen` + full
   repaint even when painting every row would overwrite every cell anyway.
3. `writeTranscript` (~lines 339-351) stamps each transcript row individually
   with `cup(1,1)` + runs + `cup(s.rows,1)` + `"\n"` — thousands of tiny
   `WriteString` calls and thousands of physical screen scrolls when a large
   `Replace` batch (or a snapshot batch split into separate scrollback
   messages) arrives. `Scrollback` then also repaints `lastPatches` again.
4. `Screen.paintRow` writes every row in `f.Patches` without checking whether
   the row's runs actually changed from what is already on screen, and writes
   each row/patch as separate small `WriteString` syscalls to the pty, so the
   terminal renders partial/torn intermediate states.
5. `VirtualTerminal.Resize` (`internal/webui/terminal.go` ~line 347) calls
   `v.grid.Resize` + `v.publish(true)` (publishing a full snapshot immediately)
   before invoking `onResize` (`engine.RequestRender`), which then renders the
   engine layout at the new width and publishes a second full frame.

### Fix plan
- Server (`internal/webui`):
  - Apply `helloThrottle` (at least `helloAttachGrace` and `helloReplyInterval`)
    to `PlaneCells` in `resyncer` too so an `AttachFrame` already in flight is
    not duplicated by a connect-time `hello`.
  - In `VirtualTerminal.Resize`, avoid publishing a throwaway pre-layout full
    frame before `cb()` — fire engine resize callback and let the engine's
    render publish once (or coalesce the synchronous pre-publish so only one
    authoritative post-resize frame is sent). Cover existing resize tests.
- Client `Screen` (`internal/attach/render.go`):
  - Buffer all escape sequences and row bytes for one logical update into a
    single `strings.Builder` and flush with one `s.out.WriteString(buf.String())`
    per `Frame`/`Attach`/`Stop` call.
  - Remove `clearScreen` from `repaintAll`: painting every model row at
    `cup(r+1,1)` with runs + SGR reset + `eraseBelow` (`EL`) already overwrites
    every row on screen; `Start()` does the initial clear once only.
  - Skip painting rows whose rendered runs equal what is already physically on
    that terminal row (`runsEqual` comparison on normalized runs).

### Test approach and validation steps
- Add `TestAttachConnectSendsSingleFullSnapshot` (webui): dial WS with
  `plane=cells`, send `hello{since:0}` immediately, assert only one initial full
  frame is delivered in the attach grace window.
- Add `TestAttachScreenFullRepaintDoesNotClearScreenOrDuplicateUnchangedRows`:
  feed two identical `Full` frames and partial delta frames to `Screen` backed
  by a `tui.TermEmulator` + write counter; assert zero `\x1b[2J` after `Start()`,
  unchanged rows emit zero paint bytes, and each `Frame` performs one
  `WriteString` call.
- Run `go test -count=1 -timeout 180s ./internal/webui` and
  `go test -count=1 -timeout 300s ./internal/attach`.

---

## Pre-existing cyclomatic complexity above 12 budget in seven functions

### Observed behavior
`gocyclo -over 12 .` reports 7 functions above the project's max 12 cyclomatic
complexity budget (baseline captured 2026-12-29 on HEAD `fc7507bd`; `gocognit -over 15 .`
is 0 and `staticcheck ./...` is 0). CI complexity job uses `|| true`, so these
accumulated without failing CI:
1. `TestProjectorSpinnerChangedOp` — 17 — `internal/webui/chat/projector_ops_spinner_test.go:13`
2. `TestUixLoopStrikeWithBufferedCallsExecutesThem` — 14 — `internal/agentic/agent_tool_fix_uix_test.go:251`
3. `(*Agent).classifyPrematureStop` — 13 — `internal/agentic/agent_stream_heal.go:375`
4. `TestAttachPTYDetachExitsPromptlyAndKeepsServer` — 13 — `internal/app/attach_pty_e2e_unix_test.go:186`
5. `(*App).pushPluginSegments` — 13 — `internal/app/app.go:481`
6. `TestRunServerStopSelectsByAddrAmongSeveral` — 13 — `internal/app/server_stop_cli_test.go:152`
7. `TestServerStateAddRemoveRoundtrip` — 13 — `internal/app/server_stop_cli_test.go:74`

### Expected behavior
`gocyclo -over 12 .` reports 0 functions and `gocognit -over 15 .` remains 0, with
zero behavior change to production logic and identical test coverage.

### Root cause / code explanation
Long branching functions accumulate `if`/`for`/`case` paths in one function body
(test bodies repeat per-case assertions/loops instead of table-driven helpers;
production methods chain conditionals instead of early-return helpers). CI's
complexity step appends `|| true` (`.github/workflows/build.yml:61-62`), so it is
advisory only.

### Fix plan
- Refactor each remaining function above 12 (skip any already brought to ≤12 by
  an earlier attach/WebUI fix goal — check `gocyclo` on the files first):
  - Test functions: extract table-driven cases and small assertion helpers
    named after behavior (`assert...`, `run...Case`), keeping every existing
    scenario and assertion.
  - `(*App).pushPluginSegments` (`internal/app/app.go`): extract pure helpers for
    segment filtering/mapping/dedupe and change comparison (single
    responsibility per helper).
  - `(*Agent).classifyPrematureStop` (`internal/agentic/agent_stream_heal.go`):
    extract small single-condition classifiers or a rule table so the main
    classifier is a short dispatch loop / guard chain.
- Pure refactor only (`refactor` mode): do not change behavior; run package
  tests with `-race` before and after.

### Test approach and validation steps
- Run `go test -count=1 -race -timeout 180s` on each touched package
  (`./internal/webui/chat`, `./internal/agentic`, `./internal/app` — note
  `internal/app` with `-race` may take longer; use detached background run with
  exit-code file if >250s).
- Run `gocyclo -over 12 .` and `gocognit -over 15 .` separately (with
  `PATH="$PATH:/Users/muaddib/go/bin"`): both produce zero code warnings.
- Commit as `refactor: reduce pre-existing cyclomatic complexity below 12` moving
  this item to `docs/archive` with `**Resolution.**` and removing it from
  `bugs.md`.

---

## Execution order and closure checklist

Remaining work is executed as ordered fresh-context micro-goals via the `goal`
queue (one active goal at a time, fresh context per goal, one commit per bug
with per-bug `docs/archive/bugs.20261228-<slug>.md` + removal from this file in
that commit). Titles in quotes below are the exact `##` section titles above
owned by that step; remove a line from this list in the same commit that closes
the item (and renumber). Newly discovered issues are inserted at the front of
the active/next micro-goal's scope per the Global execution contract rule 3.

1. "`goa attach` redraws too much (full-screen clears and stamp storms)" (spec G7 Screen painting + server `helloThrottle` on `PlaneCells` + `VirtualTerminal.Resize` coalescing, goal 8 — builds on the preceding item's `Screen`).
2. "Pre-existing cyclomatic complexity above 12 budget in seven functions" (goal 9 — one behavior-preserving refactor commit closing this one item after the preceding items have landed any overlapping refactors).

(Match your item by exact `##` heading text in this file; remove its `##`
section and its numbered line here, then renumber the remaining lines.)

Final session closure (after all numbered items above are committed and archived):
- `go vet ./...`
- `GOOS=linux GOARCH=amd64 go vet ./...` and `GOOS=windows GOARCH=amd64 go vet ./...`
- `go vet -tags e2e ./e2e/chatplane`
- `staticcheck ./...`
- `gocognit -over 15 .` and `gocyclo -over 12 .` (both zero code warnings)
- `go test -count=1 -race -cover ./...` (detached run with exit-code file if
  >250s; must exit 0 — log and fix any failure found per rule 3, archive, commit)
- PTY / filmstrip validation of actual terminal output for TUI and `goa attach`
  (guideline 5) and headless Chromium validation of WebUI layout/menus/modals/
  previews/presentation (targeted `e2e/chatplane` tests; shut down any manual
  `goa server` with `kill -9` after `ps` check and close browsers with
  `agent-browser close --all`, verifying `ps` clean).
- Verify `bugs.md` contains only guidelines, report format, and empty `# To fix`,
  tree clean, everything committed (never amend), and all closed items moved to
  `docs/archive` with `**Resolution.**`.

Before finishing the fix session (per guideline 6 — run each command separately,
never chained with `;` or `&&`):
- `go vet ./...`
- `go vet -tags e2e ./e2e/chatplane`
- `staticcheck ./...`
- `gocognit -over 15 .`
- `gocyclo -over 12 .`
- `go test -count=1 -race -cover ./...`
- PTY / filmstrip validation of actual terminal output for `goa attach` (guideline
  5) and headless browser validation of WebUI layout/modals/previews (always shut
  down any test `goa server` and browser processes afterwards; `kill -9` and verify
  with `ps` since `goa server` ignores SIGINT/SIGTERM).
- Move each verified and closed item to `docs/archive` per guideline 4, leaving
  this file with guidelines only, and commit each fix with a clear descriptive
  message (never leaving `internal/agentic/provider/models/api.json` dirty).
