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

## TUI attach view renders incorrectly

- Observed: `goa attach` opens a corrupted, jumbled, or otherwise incorrect TUI view, making the attached session difficult to read or use.
- Expected: `goa attach` renders the session with the same correct layout, alignment, and interaction behavior as the TUI's normal attached view.

## Quota plugin unavailable or not visible in WebUI

- Observed: The quota plugin does not work or is not shown in the WebUI.
- Expected: The quota plugin is available and functional in the WebUI, with its controls and quota information visible where appropriate.

## WebUI cannot collapse or expand all cards

- Observed: Disclosure cards and tool-call sections must be collapsed or expanded individually.
- Expected: A WebUI control collapses or uncollapses all applicable cards and disclosures together.

## Tool-call title details are insufficient

- Observed: The tool-call title is generic or sparse, omitting target filenames for edit/write calls and search parameters; long or multiline details are not summarized usefully.
- Expected: Titles include concise identifying details (such as edit/write filename or search parameters), truncating long or multiline content with an ellipsis.

## WebUI action buttons rely on text labels

- Observed: Action buttons such as Send use visible text labels, taking space in the composer and other controls.
- Expected: Replace text labels with icon buttons, with hover tooltips and accessible names that preserve discoverability.
