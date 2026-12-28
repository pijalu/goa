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

## WebUI sidebar controls overlap the session list

- Observed: The sidebar controls panel (model, thinking, autonomy) renders on top of the session list content — the sessions `<details>` is flex-shrunk below its content height while its inner scroll container keeps a larger fixed `max-height`, so session rows overflow visibly under/behind the selects and clicks on lower rows land on the controls instead.
- Expected: Every sidebar control is a normal element of the sidebar flow; the session list clips and scrolls within its own box and never overlaps or is overlapped by other sidebar sections.

## WebUI composer still shows the steering "When busy" dropdown

- Observed: The composer toolbar renders a select whose visible value reads "Steer (default)" (aria-label "When busy"), which reads as a leftover steering control.
- Expected: No steering-labelled dropdown in the composer toolbar.

## WebUI persona control is not identifiable

- Observed: The persona (mode) select in the composer toolbar shows only the raw mode value ("normal") with no visible label, so the requested Persona control is not present as far as the user can tell.
- Expected: A visible, identifiable Persona select in the composer toolbar.

## WebUI quota status renders raw ANSI escapes

- Observed: The sidebar plugin status area prints quota segments verbatim, e.g. `[ [38;2;63;185;80m11% [0m]`, showing SGR RGB escape sequences instead of colored text.
- Expected: Quota segments render as readable colored text (SGR RGB parsed into styled spans), matching the model-details dialog.
