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

## Execution order and closure checklist

Remaining work is executed as ordered fresh-context micro-goals via the `goal`
queue (one active goal at a time, fresh context per goal, one commit per bug
with per-bug `docs/archive/bugs.20261228-<slug>.md` + removal from this file in
that commit). Titles in quotes below are the exact `##` section titles above
owned by that step; remove a line from this list in the same commit that closes
the item (and renumber). Newly discovered issues are inserted at the front of
the active/next micro-goal's scope per the Global execution contract rule 3.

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
