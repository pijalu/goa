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
! For cognitive and cyclomatic complexity, Pre-existing warnings are acceptable only if they are unrelated to the change and explicitly noted !

At the end of the session - the bug list should be empty, change committed and this file should only contain the guidelines for bug reporting.
If new items are added, restart the process.

Use goals to execute the fix plan - focus on micro tasks goals with new contextto lower context usage - use todos for micro tasks that should share context

Commit at the end of each fix with a clear and descriptive commit message

## Report format
Describe the bug or feature request under `# To fix` below. Keep one section
per item with a short title, the observed behavior, and the expected behavior.

# To fix

## B1 — `/goal:next:last <objective>` does not create the goal

**Observed** (reported 2026-12-09): typing

```
/goal:next:last Investigate possible crash on bg_exec end of execution that could crash goa - possible race ?
```

does not create a new goal carrying that objective. The terminal shows the input
echoed in the input box, then the panel

```
╭───────────────────────────────────────────────╮
│ Manage autonomous goals                       │
╰───────────────────────────────────────────────╯
```

i.e. the interactive goal manager — the same UI an objective-less
`/goal:next:last` opens. Strong indication that the objective text is dropped
before parsing, leaving `rest == ""` (`splitGoalNextArgs` returns placement
`last` + empty text → interactive path).

**Expected**: the command parses exactly like `/goal:next last Investigate …` —
placement `last`, context mode default, objective `Investigate possible crash on
bg_exec end of execution that could crash goa - possible race ?` — and the goal
is appended to the queue (queued, not started, while another goal owns the
active slot; the confirmation must still say a goal was created).

**Repro / evidence to collect before fixing**:
1. `go test ./core/commands -run TestGoalParseArgs -v` plus a new table case with
   the exact colon form `/goal:next:last Investigate … ?` and the
   space-separated form, comparing the resulting `parsedGoalArgs`.
2. The same input through `cmd.Run(ctx, args)` in a `goal_command_queue_test.go`
   case: assert one goal exists with the full objective and queued status.
3. Check the TUI slash dispatcher: whether `/goal:next:last …` reaches the
   command as `args = ["last", "Investigate", …]` or with the colon form folded
   into a single argument (split on the first `:` only).

**Hypotheses to test, in order**:
- **Leading (corroborated by the panel above):** the colon form's trailing free
  text is not forwarded as args, so `splitGoalNextArgs` sees only `"last"`, the
  objective is empty, and the command opens the interactive manager. Trace the
  TUI slash dispatcher: does it split the whole line on `:` (so
  `/goal:next:last Investigate …` yields `["goal","next","last Investigate"]`
  or drops the tail) or cut the command at the first space?
- `splitGoalNextArgs` / `splitLeadingToken` (`core/commands/goal.go:300-350`)
  consuming a token from inside the objective, or the `?`/`-` in the text tripping
  an argument guard.
- The create path answering with the interactive picker
  (`goal_command_create.go:53`) even when the objective is present, so nothing is
  persisted.

**Fix plan**: smallest correct fix at the parse/dispatch seam found above; no
behavior change for the space-separated form.

**Test approach / validation**: the new `TestGoalParseArgs` table case (fails
before the fix), the queue integration case, `go vet ./...`,
`gocognit -over 15 .`, `gocyclo -over 12 .`, and
`go test -count=1 -race -cover ./core/commands/`. Interactive check in a real
terminal per guideline 5.
