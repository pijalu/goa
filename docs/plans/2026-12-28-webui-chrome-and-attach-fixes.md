# WebUI chrome/stream fixes + `goa attach` TUI repair — execution spec (2026-12-28)

> **Session closed 2026-12-29:** all items fixed, verified and archived. Fixes landed in `fc7507bd..90ee9ed5` (followed by the final `docs(bugs)` closure commit); every closed item lives in `docs/archive/bugs.20261228-*.md` with `**Resolution.**` and `Tests:`.

## Global execution contract (mandatory for every fix goal)

Every micro-goal executing items from `bugs.md` MUST read and obey this section.
It binds the paused/resumed G1 goal and every queued micro-goal.

### 1. Scope, sources of truth, and union of plans
- Each goal's `objective`/`handover` names the exact `##` item title(s) under
  `# To fix` in `bugs.md` that it owns. Only those items (plus newly discovered
  issues per rule 3 below) belong in this goal's commits; items owned by later
  queued goals must not be implemented here.
- Before writing code, read the full `bugs.md` section(s) (observed, expected,
  root cause, fix plan, test approach) AND the corresponding section(s) of this
  spec:
  - `Model detail is a two-line card and lacks the inline usage bar` → G1
  - `Busy spinner sits in the sidebar bottom...` and `Show reasoning and theme ("System")...` → G2
  - `Modal content changes refresh the whole screen...` → G3
  - `Timestamped bubble (e.g. 08:24) gets stuck...` and `Multiple Think blocks render for a single turn` → G4
  - `goa attach misses typed input...` and `Ctrl+C in goa attach stops the session/server...` → G5
  - `goa attach produces duplicate lines and missing lines...` (and client seq/gap in G7) → G6 + G7 client seq/batch sections
  - `goa attach redraws too much...` (and G7 Screen painting sections) → G7 Screen/client resize sections
  - `No WebUI menu shortcut to set collapse state...` and `Collapsed cards lack content previews...` → G8
- Implement the **union** of `bugs.md` and this spec: where one is more specific
  (e.g. G7 non-replace scroll physical model, `visSet` cursor flag, G6 `app.js`
  scrollback dedupe), implement the more specific behavior too.
- Labels like G1..G8 below are spec section names ONLY. Never put milestone,
  wave, or goal codes (`G1`, `M1`, `m13`, `W2`, etc.) in test names, test file
  names, helper names, or production identifiers (`bugs.md` guideline 7).

### 2. Attachment/PTY ownership split (avoid cross-goal double ownership)
- Duplicate/missing-lines goal owns: `wsClient` single bounded FIFO of
  `*Payload` (frame `Data` + `Scrollback` kept together, no silent drops, `Send`
  returns `false` on full queue so hub's slow-client policy drops/closes the
  client and it reconnects for a snapshot); `writeFrame` writing `p.Scrollback`
  immediately before `p.Data` on the wire; non-mutating `CellGrid` snapshot
  helpers and `VirtualTerminal.FullFrame` (must NOT touch `g.prev`,
  `stateDirty`, `sentScrollback`, or `replacePending`); `server.go` `handleWS`
  running `ensureLegacyRender` + handshake geometry resize before snapshot and
  building + `sendFrame(client, attach)` BEFORE `s.hub.Attach(client, plane)`;
  scrollback absolute `Row` high-water dedupe in `internal/attach/client.go`
  and `internal/webui/assets/app.js`; `client.go` `lastSeq` stale-drop and
  seq-gap throttled `hello{since:lastSeq}` + skip gapped delta until full frame;
  `client.go` pairing `MsgScrollback` (decoded via `webui.FrameCodec.DecodeScrollback`)
  by `seq` with `MsgFrame` into `Screen.Frame(f, &batch)`; `Screen` applying batch
  + patches atomically so late scrollback never shifts an already-painted frame
  and screen + native scrollback match server `CellGrid` (repainting all model
  rows after a stamped batch is acceptable here for correctness).
- Verified wire facts for that goal: `Frame.Scrollback` (`[]RowPatch`, each has
  `Row` = absolute transcript row index, `Runs`) and `Frame.ScrollbackReplace`
  ride `EncodePayload` as `p.Scrollback` JSON `{"t":"scrollback","seq":..., "sbr":true, "sb":[{"row":N,"runs":...}]}`
  (`sbr` omitted when false, `sb` omitted when empty; `EncodeFrame` does NOT put
  `sb` inside frame JSON). `FullFrame` snapshot should populate non-consuming
  snapshot scrollback (rows `[g.emu.ScrollbackBase(), base+ScrollbackLen())` via
  `rowsFromLocked` under lock) and set `f.ScrollbackReplace = true` on the
  snapshot frame so a fresh/resyncing client replaces its transcript baseline
  (`sbr` also emitted for an empty Replace batch). For subsequent non-replace
  batches, a client skips `rp.Row < nextScrollbackRow` and advances
  `nextScrollbackRow = rp.Row + 1` per accepted row; on `sbr`/`Replace` (or on
  re-applying a full snapshot) the client clears its transcript, resets
  `nextScrollbackRow` to 0 (then advances per row), so post-snapshot overlapping
  batches `[sentScrollbackBeforeSnapshot, end)` are skipped exactly once. In
  browser `app.js` `onScrollback(msg)` (`msg.sb`, `msg.sbr`, `row.row`,
  `row.runs`), track the high-water row index, skip `row < mark` on non-`sbr`
  batches, and reset the mark on `sbr` before appending. Do not break blocks
  plane (`PLANE !== "cells"`) or `test` harness for `app.js` (check existing
  `app.js` tests in `internal/webui` before editing).
- Redraw-budget goal (runs AFTER duplicate/missing-lines goal is committed)
  owns: `resyncer` `helloThrottle` on `PlaneCells` (`helloAttachGrace`,
  `helloReplyInterval`) so connect-time `hello` does not emit a second full
  snapshot; `VirtualTerminal.Resize` avoiding a throwaway pre-layout full
  publish before `onResize`/engine render (one authoritative post-resize frame);
  `client.go` not sending redundant initial `hello`/`sendResize` right after
  dial (URL already carries cols/rows and server sends `AttachFrame`) and
  coalescing/skipping unchanged resize geometry; `Screen` buffering each
  logical update into ONE `strings.Builder` flushed with a single
  `out.WriteString` per `Frame`/`Attach`/`Scrollback`/`Start`/`Stop` call;
  removing `clearScreen` (`\x1b[2J`) from `repaintAll` (every model row painted
  with runs + SGR reset + `EL` overwrites all cells; `Start()` clears once);
  `Screen` tracking physical rows (`physModel`) and skipping unchanged rows
  (`runsEqual`) including post-scroll shifted model; non-replace scroll via ONE
  physical `scrollUp(k)` (`cup(rows,1)` + k×`\n`) plus diff paint when the
  model's shifted-off top rows match the batch (fallback to stamp+full-model
  repaint only when they diverge, preserving the duplicate/missing parity);
  `Replace` batch written once batched and repainted without redundant work;
  cursor DECTCEM visibility tracked via separate `visSet` flag emitted on first
  draw and whenever `cur.Visible` changes; redraw-budget unit and PTY parity
  gates.
- Never regress commit `6ace9439` fixes that are still valid: DECAWM handling in
  `tui/term_emulator.go`, `replacePending = true` in `CellGrid.Resize`, physical
  caret tracking (`physAtCursor` — re-emit CUP after any paint even if logical
  cursor unchanged), and `TermEmulator` screen+scrollback assertions. Update
  tests that pinned the old silent-drop / newest-wins frame / frame-before-
  batch / late-`Scrollback` contracts to pin the new contract (and keep their
  slow-client isolation checks green).

### 3. User mandate: every discovered issue is logged in `bugs.md` and fixed
User instruction (overrides any narrower scope):
"any issues discovered must be logged in bugs.md and planned/fixed as well -
regardless of the source".
- Whenever you find a REAL defect during implementation, code reading, unit or
  race tests, vet/staticcheck/complexity runs, PTY/e2e/browser runs, or server
  logs — pre-existing, caused by your change, or in seemingly unrelated files:
  1. Log it immediately under `# To fix` in `bugs.md` as its own `## <short
     behavior title>` with `### Observed behavior`, `### Expected behavior`,
     `### Root cause / code explanation`, `### Fix plan`, `### Test approach and
     validation steps` (update an existing matching section instead of
     duplicating if one already exists). Also add a matching line to the
     numbered list under `## Execution order and closure checklist`.
  2. Plan and FIX it before your goal completes — never leave a newly
     discovered issue open at goal end and never punt it to "later".
     - Fix it in its own separate commit with its regression tests, moving its
       `bugs.md` section to `docs/archive/bugs.20261228-<slug>.md` with
       `**Resolution.**` in that same commit (rule 4).
     - You have goal budget for this. Do not mark a real bug fixed without a
       regression test that failed (or demonstrably reproduced the bug) before
       the fix and passes after.
  3. Do NOT log intentional, documented behavior as a bug just because an old
     test pinned the buggy behavior this goal is explicitly replacing. When a
     test pins the old contract named in the bug item's root cause, update that
     test to assert the NEW specified behavior and keep/strengthen coverage.

### 4. Per-bug commit + archive + `bugs.md` hygiene
- Commit EACH fix separately with a clear conventional commit message
  (`fix(webui): ...`, `fix(attach): ...`, `fix(tui): ...`, `test: ...`). Never
  bundle unrelated bugs into one commit.
- In the same commit that lands a bug's fix:
  - Move that `## <title>` section out of `bugs.md` into a new file
    `docs/archive/bugs.20261228-<kebab-case-behavior-slug>.md` (pick a unique,
    descriptive slug). Format it like `docs/archive/bugs.20261227-titlebar-icon-controls.md`:
    `# <Title>` then `**Observed.**`, `**Expected.**`, `**Review.**` (root
    cause), `**Fix plan.**` (final plan including any updates), `**Tests.**`,
    `**Validation.**` (commands actually run and observed results, including
    PTY/browser evidence), and `**Resolution.**` (accurate description of the
    code changes made and a `Tests:` list naming exact test files and test
    function names added/updated). Wrap prose ~80 columns.
  - Delete the section from `bugs.md` and remove its corresponding entry from
    the numbered list under `## Execution order and closure checklist` (renumber
    remaining entries cleanly).
  - If you updated that bug's `Fix plan` in `bugs.md` during execution
    (guidelines 2–3 require updating the plan when issues are found), carry the
    UPDATED plan into the archived file.
- Update `docs/WEBUI.md` when WebUI layout, menu, modal, presentation, or
  keybinding/help contracts change, and CLI help docs when `goa attach` flags
  or shortcuts change.
- Never leave `bugs.md` or any source/test/doc file uncommitted or dirty when
  completing your goal (`git status --porcelain` must be empty). Never use
  `git add -A` blindly — stage explicit paths. ALWAYS keep
  `internal/agentic/provider/models/api.json` clean: if regenerated or touched,
  commit it (repo rule: it is tracked and must never be left dirty).
- Do NOT amend or rewrite earlier commits; add new commits on top.

### 5. Quality gates, naming, and complexity budgets
- Run each tool as its OWN command (guideline 6: never chain with `;` or `&&`):
  - `go vet ./...`
  - `GOOS=linux GOARCH=amd64 go vet ./...` and
    `GOOS=windows GOARCH=amd64 go vet ./...` (fast once cached; mandatory when
    touching Go files in terminal/attach/webui/app)
  - `go vet -tags e2e ./e2e/chatplane` (mandatory for WebUI goals and anything
    touching `e2e/`)
  - `staticcheck ./...` (baseline is 0 warnings — must stay 0)
  - `export PATH="$PATH:/Users/muaddib/go/bin"` then `gocognit -over 15 .`
    (baseline is 0 warnings — must stay 0)
  - `export PATH="$PATH:/Users/muaddib/go/bin"` then `gocyclo -over 12 .`
- Pre-existing `gocyclo -over 12 .` baseline is SEVEN entries (tracked in their
  own `bugs.md` item owned by the final quality goal, or already fixed by an
  earlier goal if you touched that function):
  `TestProjectorSpinnerChangedOp` (17, `internal/webui/chat/projector_ops_spinner_test.go`),
  `TestUixLoopStrikeWithBufferedCallsExecutesThem` (14, `internal/agentic/agent_tool_fix_uix_test.go`),
  `(*Agent).classifyPrematureStop` (13, `internal/agentic/agent_stream_heal.go`),
  `TestAttachPTYDetachExitsPromptlyAndKeepsServer` (13, `internal/app/attach_pty_e2e_unix_test.go`),
  `(*App).pushPluginSegments` (13, `internal/app/app.go`),
  `TestRunServerStopSelectsByAddrAmongSeveral` (13, `internal/app/server_stop_cli_test.go`),
  `TestServerStateAddRemoveRoundtrip` (13, `internal/app/server_stop_cli_test.go`).
  - Every NEW or MODIFIED function (production OR test) must have gocyclo ≤ 12
    and gocognit ≤ 15 (project budget for logic is gocognit ≤ 15 / gocyclo ≤ 12).
    Never add new entries to either list. If you modify one of the seven
    pre-existing gocyclo offenders, refactor it in your commit so it drops to
    ≤ 12 (extract small helpers/table cases) and note it in your handoff so
    the final goal skips it.
- Test files, test functions, and helpers are named after the behavior or
  property verified — NEVER after milestone/wave/micro-goal codes (`M13`,
  `m13`, `M1.3`, `W2`, `G1`, etc.).
- Unit tests: independent, table-driven for validation, `t.TempDir()` for FS,
  fast (`<100ms` per pure unit test target), always pass `-timeout` to `go test`.
- Follow Hard Rules: debug root causes, don't remove features; fix code not
  tests (except updating tests that explicitly pinned the replaced buggy
  contract, with new regression tests added); don't weaken assertions.

### 6. WebUI strict CSP and DOM invariants (WebUI goals)
- Never use `.style.`, `setAttribute("style", ...)`, `innerHTML`, `outerHTML`,
  or inline `on*` attributes in `chat-ui.js`, `chat-modal.js`, or `chat.js`
  (static tests enforce). Use classes and `data-*` attributes only.
- `#gchat-topbar` must NEVER contain a `<select>` (mount dropdown menus that
  hold `<select>` under `.gchat-main`, which is `position: relative`, outside
  `#gchat-topbar`).
- `#gchat-tools-btn` stays `<button type="button">` with
  `aria-label="Configure tools"`, `title` starting `Configure tools`,
  `.gchat-tool-count` numeric badge, inline `<svg>`, bare text matching
  `/^[0-9]*$/`, and click opening Tools palette (`#gchat-tools-list`).
  `#gchat-diagnostics-btn` keeps `aria-label="Open diagnostics"` (verify
  existing test) and inline `<svg>`. Both `#gchat-tools-btn` and
  `#gchat-diagnostics-btn` SVGs must paint with non-zero bounding boxes in
  headless Chromium (`titlebarIconIds` in `e2e/chatplane/webui_fixes_test.go`).
- `#gchat-show-reasoning` stays `<input type="checkbox" aria-label="Show
  reasoning">` inside `<label for="gchat-show-reasoning" class="gchat-toggle">`
  with visible text `Show reasoning`. `#gchat-theme-select` keeps
  `aria-label="Theme"` with `system`/`light`/`dark` labelled
  `System`/`Light`/`Dark`.

### 7. Real PTY / terminal output and real headless-browser validation
- Guideline 5: verify ACTUAL terminal output for TUI/attach changes — run
  filmstrip/`TermEmulator` parity assertions AND a real PTY run of the compiled
  binary (`scripts/repro/setup_env.py` + a Python `pty` driver or
  `scripts/repro/drive_goa.py` pattern). For `goa attach` goals, run a real
  `goa server` + real `goa attach` inside PTYs (or existing Go PTY harness in
  `internal/attach` / `internal/app`) and inspect captured screen rows and
  native scrollback — not just exit codes.
- For WebUI changes, run targeted REAL headless Chromium tests via the
  self-contained e2e suite (`-tags e2e`, mock LLM + `agent-browser` headless):
  `go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run '<regex from goal handover>'`
  (check `TestMain` reports `final_ps_leaked_processes=0`). Also update
  `e2e/chatplane` helpers that interact with moved controls so real-mouse
  flows open the right menu first.
- Cleanup requirement (project hard rule): never leave a test `goa server`,
  `goa attach`, Chromium, or `agent-browser` session running when you finish.
  `goa server` ignores SIGINT/SIGTERM — verify with `ps`, and `kill -9` any
  leftover server PIDs you started; close browser sessions
  (`agent-browser close --all`) and check `ps`.

### 8. Goal todos, long commands, and completion protocol
- At goal start, add 4–8 micro-task steps with `goal` `add_todo` and mark each
  `in_progress` → `done` via `goal` `update_todo` as you complete them. A gated
  `complete` is REJECTED while any todo is not `done`.
- The `bash` tool has a hard 300s timeout and `goals.verify_timeout` is 5m.
  Keep per-goal `verifyCommand` package-scoped so it finishes well under 5m.
  For longer runs (e.g. `go test -count=1 -race -cover ./...` or full
  `e2e/chatplane` suite), launch detached with exit-code capture:
  `rm -f /tmp/<name>.exit; nohup sh -c '<cmd> > /tmp/<name>.log 2>&1; echo $? > /tmp/<name>.exit' >/dev/null 2>&1 &`
  then poll `cat /tmp/<name>.exit 2>/dev/null` and `tail -20 /tmp/<name>.log`
  every 20–30s until `.exit` exists and equals `0`. Never claim a command
  passed unless you read its exit status / `ok` output.
- Before calling `goal` `complete`, ensure all owned `bugs.md` items (and all
  issues you newly discovered) are fixed, tested, committed, moved to
  `docs/archive` with `**Resolution.**` and removed from `bugs.md`, and
  `git status --porcelain` is EMPTY.
- Complete via `goal` with `action: "update", status: "complete"` and `reason`
  citing exact commands run and passing, commit hashes, archived file paths,
  and a short handoff note for the next goal. The `verify` done gate intercepts
  the first completion call with a challenge (goal stays active): re-audit
  against `completionCriterion` (tree clean, `bugs.md` items removed, archives
  written, tests green) and call `goal` `action: "update", status: "complete"`
  again with concrete evidence in `reason`. Machine verification then runs
  `verifyCommand` — it must exit 0 for the goal to close and auto-start the
  next queued goal.

---

Spec micro-goals G1..G8 below give the per-feature contracts referenced above.
Conventions:

- WebUI client assets `internal/webui/assets/chat-ui.js`, `chat.js`,
  `chat-modal.js`, `chat.css` run under strict CSP: NEVER use `.style.`,
  `setAttribute("style", ...)`, `innerHTML`, `outerHTML`, or inline event
  attributes (`on*`) in `chat-ui.js` / `chat-modal.js` (static tests enforce).
  Use classes and `data-*` attributes for styling.
- `#gchat-topbar` must contain **no `<select>` elements** and no `style`/`href`/
  non-logo `src` attributes (`chat_client_titlebar_icons_test.go`).
- `#gchat-tools-btn`: `<button type="button">`, `aria-label="Configure tools"`,
  `title` starting `Configure tools`, `.gchat-tool-count` badge, inline `svg`,
  `textContent` matching `/^[0-9]*$/`; `click` opens Tools palette
  (`#gchat-tools-list`).
- `#gchat-diagnostics-btn`: icon button, `aria-label="Open diagnostics"`.
- `#gchat-show-reasoning`: `<input type="checkbox" aria-label="Show reasoning">`
  inside `<label for="gchat-show-reasoning" class="gchat-toggle">` containing
  visible text `Show reasoning`.
- `#gchat-theme-select`: `aria-label="Theme"`, options `system/light/dark`
  labelled `System/Light/Dark`, own `.hidden` stays `false`.

## G1 — Single-line model detail with usage bar (TUI status parity)

MANDATORY: read and obey `## Global execution contract` at the top of this
file and `bugs.md` guidelines. Your owned `bugs.md` item is
`Model detail is a two-line card and lacks the inline usage bar` (and nothing
else — mascot and Windows vet items are already fixed). Commit the fix with:
regression tests, `bugs.md` item moved to
`docs/archive/bugs.20261228-<slug>.md` with `**Resolution.**` (following
`docs/archive/bugs.20261228-tui-mascot-canonical-art.md` format), that `##`
section and numbered checklist line 1 removed from `bugs.md` (remaining
numbered lines renumbered), `docs/WEBUI.md` updated if status bar layout is
documented there, and `git status --porcelain` empty. Also run separately (not
chained with `;` or `&&`): `go vet -tags e2e ./e2e/chatplane` and real headless
Chromium checks with screenshots persisted (`W5_CHATPLANE_ROOT=/tmp/goa-e2e-g1`)
via `go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run
'TestWebUIModelSelectListsConfiguredModelsAndSwitches|TestWebUIFix6CSPAndConsoleCleanAcrossNewControls'`
(each bash call timeout 295s; verify `final_ps_leaked_processes=0`; inspect a
screenshot PNG with `read` `include_image: true` to confirm the single-line
status row and inline progress bar render on one line in dark and light themes
and no floating context meter row above `#gchat-scroll` remains). Keep strict
CSP and all topbar/tools/diagnostics icon invariants from Global Contract
section 6.

User: "the model detail should be a single element/line and include the usage
bar - it should match the TUI status bar".

Current defects:
- `buildStatusBar` `chat-ui.js` puts `#gchat-model-line` and `#gchat-usage-line`
  as two stacked children of `#gchat-model-summary`; `.gchat-model-summary` CSS
  is `flex-direction: column` with card border/padding/`max-width: 420px`.
- Usage bar `#gchat-context-indicator` (`<progress id="gchat-context-progress">`
  + `#gchat-context-text`) is floating above `#gchat-scroll` in a separate row
  `#gchat-context-chat-slot`.
- Broken progress CSS: `<progress>` itself carries `.gchat-context-meter`, so
  `display: flex` at `chat.css` (~640) applies to the `<progress>` element and
  breaks native meter painting (`.gchat-context-meter progress` matches nothing).
- Thinking level `off` renders ` • off` (TUI `orchThinkingSuffix` omits `off` and
  `""`), and `topbarRefs.summaryLevel.hidden` is never reset to `false`.

Contract:
- `#gchat-model-summary` has ONE line child `#gchat-model-line` on a single
  horizontal nowrap row. `#gchat-model-line` contains inline: usage stats
  `#gchat-usage-line`, usage bar `#gchat-context-indicator` (`<progress>` + `%`),
  model spans `#gchat-model-line-provider`, `-name`, `-level`, `-quota` (keep all
  these IDs; `usage.textContent` keeps existing `↑/↓/tok/s/CH/TC/c:` formatting
  plus `pct%/max` or equivalent TUI context figures — keep tests and code
  consistent). All are flex-row nowrap on one line.
- Remove `#gchat-context-chat-slot` row above `#gchat-scroll`; usage indicator
  lives inside the model summary line (not inside `#gchat-topbar`).
- Fix `<progress>` CSS so `<progress>` itself is a styled meter (`width` ~64px,
  `height` ~6px, `accent-color: var(--gchat-accent)`, themed track/fill) and
  reflects TUI warn/critical tones (>70% / >90%) via `data-tone` attribute.
- Omit `• off` (TUI `orchThinkingSuffix` parity); unhide `summaryLevel` when
  non-empty and not `off`.

## G2 — TUI spinner above input; cog config menu in title bar

User: "spinner *must* be just above the input bar, like in the TUI", "status bar:
show reasoning/system should be part of the config icon - the config icon should
be part of the title bar", "/config should be part of the menu on top (via a cog)".

Contract:
- Spinner: remove `#gchat-status-spinner` from sidebar `g2`. Create
  `#gchat-spinner-line` inside `#gchat-composer-region` immediately before
  `#gchat-composer` (`.gchat-composer-wrap` input box): contains
  `#gchat-status-spinner` (exact server frame while `state.spinner.active`,
  `""` when inactive — `chat_client_spinner_test.go` pins textContent) and
  sibling `#gchat-spinner-text` (TUI `StatusMsg.Text()` = `status.command_busy_label`
  while active / busy, `""` when idle). Fixed/min-height single line, muted mono,
  reserved height so input never jumps (TUI `StatusMsg.Render` parity).
- Title bar `#gchat-topbar` right-aligned icon group holds `#gchat-tools-btn`,
  `#gchat-diagnostics-btn` (moved from sidebar into title bar — fixes all
  "topbar must contain ..." contracts and e2e `titlebarIconIds` paint checks),
  and cog icon button `#gchat-config-btn` (`iconBtn("settings", ..., ...)` with a
  gear path added to `ICON_PATHS`, `aria-haspopup="true"`, `aria-expanded`,
  `aria-controls="gchat-config-menu"`).
- Cog menu `#gchat-config-menu` appended to `.gchat-main` (NOT `#gchat-topbar`),
  `hidden` toggled by cog, Escape / outside pointerdown closes it, positioned via
  CSS class only. Contains:
  - `/config` entry button (`#gchat-config-open-cmd`) that closes the cog menu
    and runs `/config` on the server. VERIFIED production path: `command.run`
    action (`internal/webui/chat/actions.go:245` → `SessionActions.RunCommand`,
    `CommandRequest` JSON `{"command": "/config", "args": ""}`). Do NOT call
    `submitSlashCommand` from the menu because it clears the composer's draft
    `input.value` and pushes prompt history; call
    `getCtx().sendAction("command.run", { command: "/config", args: "" }, null)`
    (or `ctxRef.sendAction(...)` matching how sibling controls in
    `chat-ui.js` get their context — verify the ctx accessor used in scope)
    directly and close the cog menu. `/config` with no subcommand opens a
    broker selector modal (`ConfigCommand` → `newConfigMenu(ctx).showRoot()`)
    which `chat-modal.js` already renders as a `<dialog>` modal.
  - `Show reasoning` label+checkbox (`#gchat-show-reasoning`).
  - Theme label + `#gchat-theme-select` (`System`/`Light`/`Dark`).
- Remove obsolete sidebar `g2` config block (sidebar stays sessions). Non-quota
  `#gchat-plugin-segments` moves into `#gchat-status-bar`; `#gchat-readonly-badge`
  moves into `#gchat-topbar` (span, no select). Update stale layout tests
  (`chat_client_sidebar_sessions_overflow_test.go`, `titlebar_icons_test.go`)
  and update `e2e/chatplane` helpers to open the cog menu before clicking
  `#gchat-show-reasoning` with real mouse (`go vet -tags e2e ./e2e/chatplane`).
- Guard `topbarRefs.*` uses (`statusPill` removed; guard `ctxProg`, `ctxText`,
  `roBadge`, `showReasoning`, `disclosures`, `theme` — all remain non-null).

## G3 — Modal content changes update only the modal, in place

User: "change of content on a modal *should* not refresh the whole screen - only
the modal".

Current defects:
- Every modal interaction (`interaction.requested/updated/resolved`,
  `ui.modal`, `interaction.respond` ack, `tool.set` ack) calls `requestRender()`
  → full `ui.render(ctx)` → `reconcileStream` + `stickToBottom` + sidebar/
  session/branch/topbar rebuilds.
- `renderSelectorOptions` (`chat-modal.js`) calls `clearNode(list)` on every
  highlight/filter/content update — destroys focused buttons and list scroll
  position; `updateSelectorInPlace` doesn't update dialog title/hints.
- `renderToolRows` calls `clearNode(list)` on every toggle/refresh — drops focus.

Contract:
- Add `ui.renderModals(ctx)` in `chat-ui.js` that runs only modal reconciliation
  (`G.modal.reconcile(ctx)`; `M.reconcile` already reconciles composer prompt
  banner and broker dialogs). No `reconcileStream`, no `stickToBottom`, no
  sidebar/topbar/composer DOM work.
- In `chat.js`: when an envelope's ops are exclusively modal-scoped
  (`interaction.requested`, `interaction.updated`, `interaction.resolved`,
  `ui.modal`, `notice` if modal-only — keep conservative list) and intents carry
  nothing outside modal state, schedule modal-only render. `interaction.respond`
  acks and handled `tool.set` acks in `handleAck` use modal-only render.
  (If a batch mixes modal ops with other ops, do full `requestRender()`.)
- In `chat-modal.js`:
  - Reconcile selector rows keyed by `data-option-value` (or option value index)
    reusing DOM nodes when option shape is unchanged; add a highlight-only
    update for arrow/highlight moves that just flips `is-active`/`aria-selected`
    and keeps focus & `scrollTop`. Update dialog title (`iv.title`) and hint/
    description in `updateSelectorInPlace`.
  - `renderToolRows` updates existing `li` rows in place (switch `aria-checked`
    /busy/disabled, text) and keeps list `scrollTop` and focused switch.
- Tests: open a modal, capture references to stream `<li>` nodes, sidebar nodes,
  scroller `scrollTop`; drive modal content/highlight updates and assert those
  outside nodes & scrollTop are untouched while modal content updates in place
  (option button node identity preserved, focus preserved).

## G4 — Stuck bottom bubble (`08:24`) & multiple Think blocks

User: "Some bubble can get stuck on bottom and content arrive before: cf
screenshot - the 08:24 is stuck on bottom", "Multiple think blocks (also in
screenshot) => not normal".

Root causes:
- `reconcileStream` appends all `optimisticItems` AFTER all canonical items.
- `pruneOptimisticAgainstItems` (`chat.js` ~431) only matches
  `client_request_id`. Server `ChatItem.ClientRequestID` is only set when
  `dispatchNewTurnOnLoop` put `goa_client_request_id` in meta — steered/queued
  prompts or messages from other paths lack it, so the optimistic bubble
  (`appendMessageTime` shows its `08:24` timestamp) is NEVER pruned and stays
  stuck at the bottom while response content arrives above it.
- `presentationItems` pushes non-primary assistant bubbles after ALL tools and
  thinking items (bottom of turn group), so an earlier `08:24` assistant bubble
  gets yanked below newer content arriving above it.
- Each `tui.ConsoleThinkingBlock` is a separate `kind: "thinking"` item; a
  multi-tool turn renders N separate `Think` disclosure blocks (`th1`, `th2`...).

Contract:
- `pruneOptimisticAgainstItems` (and snapshot path): 1-to-1 multiset matching —
  prune by `client_request_id` first, then match remaining un-correlated
  optimistic items against canonical `kind === "user"` items by text
  (`markdown` === `o.text`, trimmed) with `created_at_ms >= o.created_at_ms -
  15000` (or when `created_at_ms` unknown), consuming each canonical item at most
  once per pass. Ensure `opts.optimistic` sets `created_at_ms` at send time.
- Position remaining (still-pending/failed) optimistic items chronologically by
  `created_at_ms` among desired view items (stable tiebreak after canonical
  items at same timestamp), never pinned after newer assistant output.
- `presentationItems`: stop relocating non-primary assistant bubbles below
  tools/thinking — keep non-primary items in their canonical relative order
  within the activity stack (only primary response is featured first). Update
  `chat_client_presentation_test.go` expectations accordingly.
- Coalesce `kind === "thinking"` items in a turn group into ONE merged thinking
  view record: `id` = first member's id (keeps `data-item-id` stable and
  `pruneDisclosures` live), `thinking` = non-empty trimmed segment texts joined
  by `"\n\n"`, `streaming` = true iff any member streaming, `turn_id` = turn id.
  Also coalesce adjacent standalone (`turn_id === ""`) thinking items. Skip
  empty/whitespace-only thinking items in merged record (all empty → omit
  thinking record, matching `renderThinkingRegion` returning null for empty).
  `presentationItems` record count now reflects merged records — update its
  unit test invariants. Assert N thinking segments in a turn render exactly ONE
  `details.gchat-thinking` containing all segments in order.

## G5 — Attach: Ctrl+C exits attach (server untouched) + reliable key bytes

User: "ctrl-c in attach TUI should not stop but exit the TUI - no need to stop
the server !" and "missing input".

Root causes:
- `attach.Client` only intercepts exact `in == DetachKey` (`\x1d`); Ctrl+C
  (`\x03` or Kitty `\x1b[99;5u` / modifyOtherKeys `\x1b[27;5;99~`) is forwarded to
  server TUI `handleCtrlC` (cancels generation / clears input / quits session).
- `tui.ProcessTerminal.Start` pushes Kitty flags 7 (`\x1b[>7u`) on local terminal
  and enables modifyOtherKeys 2 (`\x1b[>4;2m`) after 150ms fallback. Resulting
  CSI-u / `27;mod;key~` sequences forwarded raw to server fail `decodeCSI` /
  `decodeStandardCSI` and are dropped ("missing input"). Bracketed paste mode
  wrappers are stripped by `StdinBuffer`.
- `Client.sendInput`: when `sends` (cap 64) fills, `queue` fails and bytes go to
  `pendingInput`, which is ONLY flushed by `replayPending()` on reconnect —
  keystrokes typed during a burst vanish until disconnect.

Contract:
- `Client` input handler intercepts detach locally: `DetachKey` (`\x1d`) and
  Ctrl+C (`\x03`, `\x1b[99;5u`, `\x1b[27;5;99~`) both as exact event and when
  `\x03` appears in a non-paste chunk → `c.finish(nil)` (detached = clean exit 0,
  never forwarded to server, server/session untouched). Ctrl+] stays working.
  `runAttachCLI` maps clean detach return to exit 0. Update `attachUsage` and
  `cli_help.go` so Ctrl+C and Ctrl+] are documented as detach/exit attach.
- Terminal setup for attach: add a constructor/option on `tui.ProcessTerminal`
  (e.g. `NewProcessTerminalAttach()` or option struct) that enters raw mode and
  enables bracketed paste but does NOT push Kitty flags and does NOT enable
  modifyOtherKeys. Track `kittyPushed` so `Stop()` only emits `\x1b[<u` pop when
  it actually pushed (never pop a parent shell's Kitty stack!). Local keys then
  arrive as standard VT bytes (`\r`, `\x7f`, `\x1b[A`, UTF-8 text) that server
  `decodeKeys` handles identically to a local TTY. Keep `tui.ProcessTerminal`
  default behavior unchanged for local `goa`.
- Fix `sendInput` queue-full stranding: signal writer (`inputWake` channel or
  dedicated input queue drained before/after `sends`) so `pendingInput` is
  flushed to the live socket as soon as writer has capacity without needing a
  reconnect; drop pending buffer on `finish`.

## G6 — Server cells transport: lossless ordered frames+batches, non-destructive snapshots

Root causes ("too many redraw", "duplicate lines / missing line"):
- `wsClient.enqueueFrame` pops EVERY queued frame on each `Send` (keeps only the
  newest!), dropping delta `Patches` that were computed once globally in
  `CellGrid.Patches()`. Client never receives dropped rows' deltas.
- `enqueueBatch` puts `Scrollback` into a separate channel; `writeLoop` prefers
  `frames` over `batches` → later frames paint before earlier scrollback batches
  arrive → client `Scrollback` runs on the wrong picture.
- `VirtualTerminal.FullFrame()` (`AttachFrame`/`Resync`/`sendFrame`) calls
  `grid.FullPatches()` (overwrites `g.prev` diff baseline and clears `stateDirty`
  for ALL clients) and `grid.TakeScrollback()` (advances global `sentScrollback`
  and clears `replacePending`, STEALING pending transcript rows and `Replace`
  flags from already-connected clients).
- `handleWS` registers client in hub BEFORE sending `AttachFrame` → hub deltas
  can precede the snapshot on client queue.
- `handleWS` always sends `AttachFrame`, then client sends `hello{since:0}` on
  connect and `resyncer` (`PlaneCells` not throttled by `helloThrottle`!) sends
  a SECOND `AttachFrame` → two full snapshots on every connect.

Contract:
- `wsClient`: single bounded FIFO of `*Payload` (frame bytes + scrollback bytes
  kept on the same item). No silent frame drops: queue full → `Send` returns
  `false` (hub's existing slow-client path closes with `slow_client` and client
  reconnects for full snapshot). `writeFrame` writes `p.Scrollback` (if any)
  IMMEDIATELY followed by `p.Data` (scrollback batch right BEFORE its frame, so
  `goa attach` holds batch and applies batch+frame atomically in `Frame`).
  Update `internal/webui` ws tests pinning old split/newest-wins behavior.
- `CellGrid` / `VirtualTerminal`:
  - Add non-mutating snapshot helpers (`SnapshotPatches` not touching `g.prev` or
    `stateDirty`; non-consuming scrollback snapshot for `FullFrame`).
  - `FullFrame()` builds full-row snapshot without touching `g.prev`,
    `stateDirty`, `sentScrollback`, or `replacePending`; marks
    `f.ScrollbackReplace = true` on its own snapshot rows so a fresh client
    treats its snapshot transcript as its baseline. Scrollback rows keep their
    absolute `Row` index; dedupe already-received scrollback rows on client by
    absolute `Row` index (`goa attach` tracks high-water mark; `app.js`
    `onScrollback` skips `row` values already appended for that transcript
    generation, handling `sbr` reset).
- `server.go` `handleWS`: run `ensureLegacyRender` + handshake `sizeFromQuery`
  resize BEFORE snapshot; build `AttachFrame` and `sendFrame(client, attach)`
  BEFORE `s.hub.Attach(client, plane)` (or before any hub publish can enqueue to
  `client`) so client's first frame is the snapshot and all hub frames follow in
  FIFO order. Apply `helloThrottle` to cells `hello` too (`helloAttachGrace`,
  `helloReplyInterval`) so initial `AttachFrame` isn't duplicated by a connect
  `hello`.
- Browser `app.js` (`onFrame` / `handleWire` / `onScrollback`) must keep passing
  existing tests: full frames replace grid, `msg.seq <= lastSeq` ignored, gap on
  delta → `hello{since:lastSeq}` and skip gapped delta; scrollback-before-frame
  works with `onScrollback` (verify no order assumption; adjust only if a test
  pins frame-first write order — update test to new contract).

## G7 — Attach `Screen` minimal-diff atomic painting, seq/gap recovery & PTY gates

Root causes:
- `Screen` paints every patch row even when unchanged, emits `\x1b[2J` on every
  `Full`/geometry/transcript paint (`repaintAll`), and `Scrollback` arrives as a
  separate late message that stamps rows via `cup(1,1)`+LF (shifting/destroying
  the visible screen) and only repaints `lastPatches` — leaving every non-patch
  row shifted/missing and duplicating scrollback lines.
- Writes happen row-by-row via many `WriteString` calls → terminal renders torn
  partial frames (flicker / many redraws).
- `Client` ignores `f.Seq` ordering (no stale drop, no gap resync), sends
  redundant `hello`/`sendResize` on connect, and sends resize on every SIGWINCH
  without coalescing. `drawCursor` visibility check has unreachable `!s.cursorSet`.

Contract:
- `Screen` buffers each paint into ONE `strings.Builder` and flushes with a
  single `out.WriteString(...)` per logical update:
  - `Frame(f, batch)`: apply `batch` + `f.Patches` + cursor + title atomically.
    Non-replace scroll of `k` rows: physically scroll screen up by `k` ONCE
    (`cup(rows,1)` + `k`×`\n` with full DECSTBM region) so the old top `k` lines
    go into native scrollback, compute post-scroll physical model (shifted old
    rows + blank tail), apply patches to logical model, and emit paint ONLY for
    rows where new model differs from post-scroll physical model. Never emit
    `\x1b[2J` (`repaintAll` paints every model row at `cup(r+1,1)` with runs +
    `EL`, overwriting all rows without clearing). Deduplicate patches per row
    and skip rows identical to current physical model (`runsEqual`).
  - `Replace` transcript batch: write batch rows once (batched builder) and
    repaint model rows; avoid redundant work when identical to last batch.
  - Cursor: separate `visSet` flag so DECTCEM visibility is emitted on first
    draw and whenever `cur.Visible` changes; `CUP` to cursor after painting.
  - Keep `Screen.Start()` / `Stop()` clean (autoWrapOff, cursor restore on Stop;
    initial clear only once at Start).
- `Client` (`internal/attach/client.go`):
  - `onScrollback` stores pending `(seq, batch)` (and handles immediate flush if
    unmatched when next frame has different seq); `onFrame` pairs matching
    pending batch `seq == f.Seq` into `screen.Frame(f, &batch)`.
  - Seq tracking: on fresh connect (`handleWS` sends `AttachFrame` first) accept
    first `Full` frame as authoritative base (`c.lastSeq = f.Seq`). Afterwards
    ignore frames with `f.Seq <= c.lastSeq` (stale/duplicate), and for delta
    `!f.Full && f.Seq > c.lastSeq + 1` send throttled `hello{since: c.lastSeq}`
    (e.g. 100ms throttle) and skip gapped delta until full snapshot arrives.
  - No `hello` and no duplicate `sendResize` immediately after dial (URL already
    carries cols/rows and `handleWS` already sends `AttachFrame`). On
    `onResize`, coalesce / skip unchanged `(cols, rows)` from last sent geometry.
- End-to-end gates (PTY + real WS server or compiled binary):
  - Screen + native scrollback row parity with server `CellGrid` after styled
    output, thinking/tool bursts, multi-scroll, resizes, and second client
    attaching (also assert client 1 unaffected by client 2 attaching).
  - Typing burst (>100 keys quickly), Enter, Backspace, short paste all reach
    server editor/session (input parity).
  - Ctrl+C in attach exits client process 0 within 4s, restores caret, leaves
    server healthy and session alive (does not cancel active turn / quit).
  - Redraw budget: no `\x1b[2J` after `Start()`; steady idle ticks / spinner
    frame change repaint bounded rows (no whole-screen repaint per delta).

## G8 — Top dropdown for tool/thinking collapse state + collapsed previews & streaming ticker

User: "user should have a short cut in the WebUI to: collapse/uncollapse all /
tool call / thinking block - this can be done via a menu option on top (drop down
and selected the state of tool/thinking", "collapse should show in the title a
preview of the content: bash the begining of the call - edit/write: file name /
change size (if fit) / thinking: begining of the message - during streaming: a
ticker of the content".

Current state (`chat-ui.js`):
- `fillToolItemContent` (`~3979`) builds `<details class="gchat-tool">` with
  `<summary class="gchat-tool-summary">` (name, status pill,
  `.gchat-tool-summary-text` from `toolCallDetail`). `toolCallDetail` (`~3956`)
  only handles edit/write `path|file|filename` and search — no bash command,
  no change size, and summary text renders even when expanded.
- `renderThinkingRegion` (`~3826`) `<summary class="gchat-thinking-toggle">`
  has only `Think` / `Think…`, no preview text.
- `disclosureState` keys are `<itemId>:tool` and `<itemId>:reasoning` /
  `<itemId>:activity`; `disclosuresExpanded` global default drives `open` in
  `fillToolItemContent` and `disclosureOpenFor`. Existing `#gchat-disclosure-toggle`
  button and `setDisclosuresExpanded` must keep working (`chat_client_disclosure_all_test.go`,
  `chat_client_ghost_icons_test.go`).

Contract:
- Top-bar menu dropdown (`#gchat-display-menu-btn` button in `#gchat-topbar` with
  `aria-haspopup`, `aria-expanded`, toggling `#gchat-display-menu` appended
  OUTSIDE `#gchat-topbar` — note display menu may contain `<select>` elements so
  must NOT live inside `#gchat-topbar` which forbids `<select>`). Place
  `#gchat-disclosure-toggle` inside it or keep alongside — it must remain in DOM
  with its icon and existing aria-label behavior.
  `#gchat-display-menu` contents:
  - All cards: Expand all / Collapse all actions (or `select` with
    expanded/collapsed) wired to `setDisclosuresExpanded`.
  - Tool calls state select (`#gchat-tool-state-select`, options Expanded/
    Collapsed) → sets open state of ALL `details.gchat-tool` disclosures and
    their `disclosureState` entries, updating open `<details>` nodes in place
    (no full stream rebuild) and tracking per-scope default for future/new
    items.
  - Thinking state select (`#gchat-thinking-state-select`, options
    Expanded/Collapsed) → same for `details.gchat-thinking` (`:reasoning` and
    `:activity` disclosure keys).
  - Individual `<details>` toggle keeps `disclosureState` in sync (listen to
    `toggle` or read `details.open` when syncing scope).
- Collapsed title preview (`chat-ui.js` + `chat.css`):
  - Pure CSS hides preview when `details[open]` (`details[open] .gchat-preview
    { display: none; }`) so expanding never needs re-render.
  - Tool summary preview element (`.gchat-preview`, inside `<summary>`):
    - bash / shell / terminal (`name` match or `parsed.command` string):
      beginning of command (`cleanPlain`, whitespace-collapsed, truncated with
      `…` to ~72 chars) — extend `toolCallDetail` (or dedicated preview helper)
      to extract `parsed.command`.
    - edit / write: file name/path (`parsed.path || parsed.file_path ||
      parsed.file || parsed.filename`) + change size when available & fits:
      `+adds/-dels` counted from `tool.diff` (`kind === "add"`/`"del"`), or
      fallback size from content bytes; label + size separated cleanly.
    - Other tools: existing `toolCallDetail` / `tool.summary` preview.
  - Thinking `<summary>` preview span (`.gchat-preview`): beginning of thinking
    text (`cleanPlain` / whitespace-collapsed first line prefix, ~80 chars).
  - Streaming ticker: while an item is streaming (`item.streaming === true` or
    `tool.status === "running" || tool.status === "pending"`) AND its
    `<details>` is collapsed, a preview ticker cycles a window of the content
    (e.g. sliding offset over the preview text / tail window every ~350ms on
    `G._clock.setTimeout`, driven like `syncSpinnerAnim` with signature-based
    start/stop so idle renders don't churn timers and timer stops when nothing
    collapsed-streaming remains). Preview also updates live from latest content
    on stream updates. Keep ticker deterministic and testable via harness
    `window.__advance(ms)`. Never use `.style.` or inline `style` attributes.
- Tests (goja): open top dropdown, select collapse for tool calls only →
  `details.gchat-tool.open === false` while `details.gchat-thinking.open` stays
  unchanged and stream `<li>` nodes are NOT replaced; select expand/collapse
  for thinking only and all; bash preview shows command start; edit/write
  preview shows file name and `+/-` change size from diff; thinking preview shows
  start of message; collapsed streaming thinking/tool preview text advances as
  ticker timer advances (`__advance`), and stops when expanded or finished;
  all CSS in `chat.css` (no inline styles).
