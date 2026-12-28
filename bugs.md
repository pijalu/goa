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

## W1 webui: model control must be a summary button opening a model/params picker
Observed: sidebar shows a bare model `<select>` plus a separate info icon and a
thinking `<select>`. No summary affordance, no way to search models or adjust
the thinking level from one place.
Expected: a summary control showing `(provider) model • level • [quota]` like
the TUI status bar; clicking it opens a picker modal (open-webui/ZCode style):
provider header, "Models" + search field, model rows (name + Vision badge +
check on selected), and an "Effort" slider for the thinking level (discrete
levels, green→blue gradient fill, white thumb). Reference:
ZCode `packages/ui/src/chat-input-toolbar/ComposerModelMenu.tsx` +
`composer-thought-slider.css`.

## W2 webui: usage stats missing from chat UI
Observed: chat UI shows only context %; the TUI footer also renders
`↑161.9K ↓45.5K 78.8 tok/s CH:99.3%▸100.0% TC:267 1.5%/1.0M c:0m-1`.
Expected: sidebar status block mirrors that usage line (same locality/order,
webui styling): input/output tokens, tok/s, cache-hit avg▸last, tool-call
count, context %/max, micro/compaction counts. Server `StatusView` must expose
the missing stats.

## W3 webui: persona must match TUI (majors, no label, "normal" shows "coder")
Observed: composer has a "Persona" label + select with wire modes
normal/plan/auto/orchestrator; metadata majors like `coding-posture` are not
selectable; the default shows "normal" instead of TUI's "coder".
Expected: persona select lists the mode registry majors (coder, planner,
reviewer, coding-posture, …), displays the current major TUI-style, no visible
"Persona" label (aria-label only), defaults to the live session major.
Autonomy shows TUI levels (yolo/solo/confirm/review) instead of
manual/supervised/autonomous. `mode.set` must accept registry majors.

## W4 webui: sessions list must scroll
Observed: with many sessions the list must scroll inside its clipped details
box; verify the behavior in the browser and fix any overflow regression.

## W5 webui: session rows must show first message, details on hover
Observed: rows must render the first user message (never the timestamp id) and
a hover tooltip with name, longer preview, date, events/tokens, models.
Verify in browser; fix any regression.

## W6 webui: review all buttons — icon + hover text (open-webui style)
Observed: many buttons carry full text labels where an icon button with
`title`/`aria-label` would do (New, Branches, Expand all, Close, Copy…, Retry,
Remove, Edit…).
Expected: open-webui ghost style — monochrome inline-SVG icon buttons, subtle
hover background, rounded, tooltip via title, aria-label kept; text kept only
where the action needs words (Undo — restore to composer, Resume into live
session…, Load full output (size), Queue after turn).

## W7 webui: title must be "goa" + gopher icon
Observed: sidebar header shows "Goa Chat" text; document title "Goa Chat"; no
favicon.
Expected: header shows a gopher icon + "goa" wordmark; document title "goa";
gopher favicon. Image generation is allowed for the icon.

## W8 webui: quota segments in sidebar status line
Observed: quota plugin segments render as their own row; TUI appends them to
the model display (`… • [7%|12%]`).
Expected: quota segments render inline at the end of the model summary line
(shared ANSI→tone parser, colored spans, webui style).
