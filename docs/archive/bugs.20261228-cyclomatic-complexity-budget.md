# Pre-existing cyclomatic complexity above 12 budget in seven functions

**Observed.** `gocyclo -over 12 .` reported 7 functions above the project's max
12 cyclomatic complexity budget (baseline captured 2026-12-29 on HEAD
`fc7507bd`; `gocognit -over 15 .` was 0 and `staticcheck ./...` was 0). CI's
complexity job uses `|| true` (`.github/workflows/build.yml`), so these
accumulated without failing CI:
1. `TestProjectorSpinnerChangedOp` — 17 — `internal/webui/chat/projector_ops_spinner_test.go:13`
2. `TestUixLoopStrikeWithBufferedCallsExecutesThem` — 14 — `internal/agentic/agent_tool_fix_uix_test.go:251`
3. `(*Agent).classifyPrematureStop` — 13 — `internal/agentic/agent_stream_heal.go:375`
4. `TestAttachPTYDetachExitsPromptlyAndKeepsServer` — 13 — `internal/app/attach_pty_e2e_unix_test.go:186`
5. `(*App).pushPluginSegments` — 13 — `internal/app/app.go:481`
6. `TestRunServerStopSelectsByAddrAmongSeveral` — 13 — `internal/app/server_stop_cli_test.go:152`
7. `TestServerStateAddRemoveRoundtrip` — 13 — `internal/app/server_stop_cli_test.go:74`

At goal start (HEAD `8e84559a`), `gocyclo -over 12 .` reported 6 entries (items
1, 2, 3, 5, 6, 7 with the same scores); item 4 had already been refactored down
by an earlier attach fix goal.

**Expected.** `gocyclo -over 12 .` reports 0 functions and `gocognit -over 15 .`
remains 0, with zero behavior change to production logic and identical test
scenarios and assertions preserved (pure behavior-preserving refactor).

**Review.** Long branching functions accumulated `if`/`for`/`case` paths in one
function body: test bodies repeated per-case assertions and scan loops instead
of small assertion helpers, `(*App).pushPluginSegments` mixed segment rendering
fallbacks, footer mutation, WebUI view projection, and orchestration quota
refresh triggers in one body, and `(*Agent).classifyPrematureStop` chained a
multi-case `switch` with nested `if`s for unrelated stop reasons. CI's
complexity step appends `|| true`, making the budget advisory only.

**Fix plan.** Pure behavior-preserving refactor (`refactor` mode) of every
function still reported by `gocyclo -over 12` at goal start, skipping functions
already <=12:
- Test functions: extract small behavior-named helpers (`assert...`, `must...`)
  keeping every input value, call order, assertion condition, and failure
  message, and keeping `t.Parallel()` and shared state setup in the top-level
  test function.
- `(*App).pushPluginSegments` (`internal/app/app.go`): extract single-purpose
  helpers for rendering segments with previous-text fallback on skipped
  renders (`renderPluginSegments`, `pluginSegmentTextByID`,
  `renderPluginSegment`), mapping and emitting chat projector views
  (`emitPluginSegmentsChanged`, `pluginSegmentViews`), and the orchestration
  quota refresh predicate (`shouldRefreshOrchQuotaAfterSegments`).
- `(*Agent).classifyPrematureStop` (`internal/agentic/agent_stream_heal.go`):
  extract single-purpose pure predicates/classifiers (`hitOutputTokenLimit`,
  `classifyStoppedContent`, `classifyEmptyAnswerStop`) preserving exact rule
  precedence, short-circuit evaluation, and mutex lock/unlock boundaries.
- Run package tests with `-race` before and after, plus `go vet` (host, Linux,
  Windows, `e2e` tag), `staticcheck`, `gocyclo`, and `gocognit`, each command
  run separately. Move this item to `docs/archive` and remove it from `bugs.md`
  in one refactor commit.

**Tests.** No test scenarios or assertions were added, removed, weakened, or
renamed; no new `Test...` functions were introduced. All existing tests in the
touched packages cover the refactored code, including:
- Premature-stop classification: `agent_premature_stop_test.go` and
  `agent_trailing_intent_test.go` (call `classifyPrematureStop` directly across
  table-driven cases) plus `agent_tool_fix_uix_test.go` and
  `retry_budget_test.go`.
- Loop-strike buffered call execution:
  `TestUixLoopStrikeWithBufferedCallsExecutesThem`.
- Plugin segment push/skip/empty/clear, WebUI segment mirror, orchestration
  quota refresh, and allocation budget:
  `internal/app/plugin_segment_filmstrip_test.go` (including
  `TestFilmstrip_PluginSegmentSkippedRenderKeepsPrevious`,
  `TestFilmstrip_PluginSegmentExplicitEmptyClears`), `orch_quota_test.go`,
  `orch_footer_filmstrip_test.go`, `plugin_segment_cpu_test.go`
  (`TestCPU_CarouselSteadyState`), `plugin_segment_filmstrip_test.go`.
- Server state registry and stop CLI: `TestServerStateAddRemoveRoundtrip`,
  `TestRunServerStopSelectsByAddrAmongSeveral`,
  `TestRunServerStopStopsTheRecordedServer`, `TestServerStateAddPrunesDeadPids`,
  `TestRunServerStopRefusesWithoutARecord`,
  `TestRunServerStopClearsAStaleRecord`.
- Spinner projector ops: `TestProjectorSpinnerChangedOp` (and sibling
  `TestSpinnerViewNormalize`, `TestSnapshotSpinnerDeepCopy`).

**Validation.** Baseline before editing (all three packages compiled and ran
before any source edit; `-race` run launched detached with exit-code file and
polled to completion):
- `PATH="$PATH:/Users/muaddib/go/bin" gocyclo -over 12 .` → exit 1, 6 lines:
  `TestProjectorSpinnerChangedOp` (17), `TestUixLoopStrikeWithBufferedCallsExecutesThem`
  (14), `TestRunServerStopSelectsByAddrAmongSeveral` (13),
  `TestServerStateAddRemoveRoundtrip` (13), `(*App).pushPluginSegments` (13),
  `(*Agent).classifyPrematureStop` (13).
- `PATH="$PATH:/Users/muaddib/go/bin" gocognit -over 15 .` → exit 0, 0 code
  warnings (only gocognit's standard unresolved-calls note).
- `go test -count=1 -race -timeout 600s ./internal/webui/chat ./internal/agentic ./internal/app`
  (detached via nohup with `/tmp/base_race.exit` capture) → exit file `0`;
  `ok` `internal/webui/chat` (2.835s), `internal/agentic` (13.592s),
  `internal/app` (58.905s).

After the refactor, every command below was run separately (never chained with
`;` or `&&`):
- `go test -count=1 -timeout 180s ./internal/webui/chat ./internal/agentic ./internal/app`
  → exit 0; `ok` `internal/webui/chat` (0.978s), `internal/agentic` (12.221s),
  `internal/app` (24.803s).
- `go test -count=1 -race -timeout 240s ./internal/webui/chat` → exit 0; `ok`
  (2.832s).
- `go test -count=1 -race -timeout 240s ./internal/agentic` → exit 0; `ok`
  (13.871s).
- `go test -count=1 -race -timeout 240s ./internal/app` → exit 0; `ok` (59.192s).
- `go vet ./...` → exit 0 (no output).
- `GOOS=linux GOARCH=amd64 go vet ./...` → exit 0 (no output).
- `GOOS=windows GOARCH=amd64 go vet ./...` → exit 0 (no output).
- `go vet -tags e2e ./e2e/chatplane` → exit 0 (no output).
- `staticcheck ./...` → exit 0, 0 warnings.
- `PATH="$PATH:/Users/muaddib/go/bin" gocyclo -over 12 .` → exit 0, 0 lines of
  output (repo-wide zero offenders).
- `PATH="$PATH:/Users/muaddib/go/bin" gocognit -over 15 .` → exit 0, 0 code
  warnings (only the standard note line).
- `gofmt -l` on all five modified Go files → empty output.
- No PTY/browser UI changes were made (pure Go complexity refactor); plugin
  segment terminal filmstrip parity tests ran and passed inside
  `internal/app` with `-race`. No servers or browser sessions were started.

**Resolution.** Refactored all six remaining `gocyclo -over 12` functions (and
verified item 4 already <=12) via small single-responsibility helpers, with
zero production logic change and every existing test scenario and assertion
preserved. Before → after cyclomatic complexity (gocognit in parentheses;
`gocognit` prints only non-zero scores, omitted scores are 0):
- `TestProjectorSpinnerChangedOp` (`internal/webui/chat/projector_ops_spinner_test.go`):
  cyclo 17 → 1 (gocognit 0). Extracted sequential helpers called on the same
  projector in the original order:
  `assertActiveSpinnerMirrored` (cyclo 7, gocognit 4),
  `assertInactiveSpinnerStopsMirror` (cyclo 5, gocognit 2),
  `assertSpinnerPayloadBounded` (cyclo 6, gocognit 5),
  `assertMalformedSpinnerOpKeepsMirror` (cyclo 2, gocognit 1).
  All 7 original `Fatalf` conditions and messages preserved verbatim.
- `TestUixLoopStrikeWithBufferedCallsExecutesThem` (`internal/agentic/agent_tool_fix_uix_test.go`):
  cyclo 14 → 6 (gocognit 5). Extracted
  `assertToolResultInHistory` (cyclo 4, gocognit 4) and
  `assertContentEventEmitted` (cyclo 4, gocognit 4), each with `t.Helper()` and
  the exact original failure messages. All 7 assertions preserved.
- `(*Agent).classifyPrematureStop` (`internal/agentic/agent_stream_heal.go`):
  cyclo 13 → 3 (gocognit 2). Kept budget guard and locked buffer read in the
  method, then delegated to `hitOutputTokenLimit` (cyclo 3, gocognit 2) →
  `classifyStoppedContent` (cyclo 7, gocognit 3) →
  `classifyEmptyAnswerStop` (cyclo 3, gocognit 2). Rule order, `||` short-circuit
  between `looksTruncated(content)` and `hasTrailingIntent(content)`, and
  unlock-before-classify semantics are unchanged.
- `TestAttachPTYDetachExitsPromptlyAndKeepsServer` (`internal/app/attach_pty_e2e_unix_test.go`):
  original 13 → cyclo 6 (gocognit 5), already refactored by an earlier attach
  fix goal; verified <=12/<=15 and left untouched in this commit.
- `(*App).pushPluginSegments` (`internal/app/app.go`): cyclo 13 → 4 (gocognit 3).
  Extracted `renderPluginSegments` (cyclo 2, gocognit 1),
  `pluginSegmentTextByID` (cyclo 2, gocognit 1), `renderPluginSegment` (cyclo 3,
  gocognit 3), `(*App).emitPluginSegmentsChanged` (cyclo 3, gocognit 2),
  `pluginSegmentViews` (cyclo 2, gocognit 1), and
  `(*App).shouldRefreshOrchQuotaAfterSegments` (cyclo 3, gocognit 2). Keeps
  identical render order, `ok=false`/nil-Render previous-text fallback,
  explicit-empty clear, footer `Data`/`SetData` sequence, chat op emission, and
  short-circuit quota refresh condition.
- `TestRunServerStopSelectsByAddrAmongSeveral` (`internal/app/server_stop_cli_test.go`):
  cyclo 13 → 1 (gocognit 0). Extracted shared `mustServerStateAdd` plus
  `assertStopWithoutServerListsAll` (cyclo 6, gocognit 5) and
  `assertStopSelectsOnlyNamedServer` (cyclo 6, gocognit 5), run sequentially on
  the same state path and `sleepingChild` processes.
- `TestServerStateAddRemoveRoundtrip` (`internal/app/server_stop_cli_test.go`):
  cyclo 13 → 8 (gocognit 7). Extracted `mustServerStateAdd` (shared, cyclo 2,
  gocognit 1) and `mustServerStateRemove` (cyclo 2, gocognit 1); kept
  `t.Parallel()`, `serverStateTestPath(t)`, record fields, and all remaining
  load/count/remove/stat assertions inline with their original messages.

Every extracted helper has gocyclo <= 7 and gocognit <= 5. Removed the item's
`##` section and its numbered checklist entry (`1.`) from `bugs.md`; the
numbered checklist under `## Execution order and closure checklist` now has
zero numbered entries (nothing left to renumber) and `Final session closure`
is left for the final closure goal.

Tests:
- Updated in place (same test names, scenarios, and assertions):
  - `internal/webui/chat/projector_ops_spinner_test.go`:
    `TestProjectorSpinnerChangedOp` (delegates to helpers
    `assertActiveSpinnerMirrored`, `assertInactiveSpinnerStopsMirror`,
    `assertSpinnerPayloadBounded`, `assertMalformedSpinnerOpKeepsMirror`).
  - `internal/agentic/agent_tool_fix_uix_test.go`:
    `TestUixLoopStrikeWithBufferedCallsExecutesThem` (uses helpers
    `assertToolResultInHistory`, `assertContentEventEmitted`).
  - `internal/app/server_stop_cli_test.go`: `TestServerStateAddRemoveRoundtrip`
    (uses `mustServerStateAdd`, `mustServerStateRemove`) and
    `TestRunServerStopSelectsByAddrAmongSeveral` (uses `mustServerStateAdd`,
    `assertStopWithoutServerListsAll`, `assertStopSelectsOnlyNamedServer`).
- Test names added: none. Test files added: none. New `Test...` names: none.
- Existing suites run and green (host and `-race`): full `go test` packages
  `./internal/webui/chat`, `./internal/agentic`, `./internal/app` listed in
  **Validation.**
