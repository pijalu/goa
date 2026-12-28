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

## TUI review: multiline comment leaves stale rows the review pane never covers

Observed: while typing a long (multiline) review comment on the main input
line, the editor box grows and the review overlay clamps above it. When the
comment request ends (cancel via Esc/Ctrl+C is the reproducible path), the
prompt teardown restored the pre-prompt draft with `Editor.SetText` alone —
which deliberately keeps the editor's reserved height (history-browsing
stability). The editor box stayed as tall as the multiline comment had been;
the stale bottom-chrome band kept the review overlay clamped above rows the
multiline input no longer occupied, so the review pane never covered the
place hidden by the multiline input again.

Expected: when a main-input prompt ends, the editor height follows the
restored draft — a short/empty draft collapses the box back to one content
line, letting the review pane cover the full region again.

