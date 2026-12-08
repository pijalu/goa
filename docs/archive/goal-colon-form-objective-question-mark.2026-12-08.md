<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: B1 — `/goal:next:last <objective>` does not create the goal

Closed 2026-12-08. Moved from `bugs.md`.

## Reported item

**Observed behavior:** typing

```
/goal:next:last Investigate possible crash on bg_exec end of execution that could crash goa - possible race ?
```

did not create a goal carrying that objective. The terminal echoed the input in
the input box and then showed the panel

```
╭───────────────────────────────────────────────╮
│ Manage autonomous goals                       │
╰───────────────────────────────────────────────╯
```

— read as the interactive goal manager, i.e. the same UI an objective-less
`/goal:next:last` opens.

**Expected behavior:** the line parses exactly like `/goal:next last Investigate
…` — placement `last`, configured context mode, objective `Investigate possible
crash on bg_exec end of execution that could crash goa - possible race ?` — and
the goal is appended to the queue with a confirmation.

## Root cause

`core/router.go` stripped a trailing documentation suffix (`?` / `??`) from the
whole input line before splitting it on `:`:

```go
// core/router.go:80-87 (before the fix)
docLevel := DocSuffixNone
if strings.HasSuffix(rest, "??") {
	docLevel = DocSuffixLong
	rest = strings.TrimSuffix(rest, "??")
} else if strings.HasSuffix(rest, "?") {
	docLevel = DocSuffixShort
	rest = strings.TrimSuffix(rest, "?")
}
```

The reported objective ends in a question mark, so the line was classified as a
`/goal?` SHORT-HELP request: `CommandRouter.Execute` returned
`resolveShortStatus(...)` → `GoalCommand.ShortHelp()` =
`"Manage autonomous goals"` and `GoalCommand.Run` was never called. That is the
panel in the report — the command's short help, not the interactive manager, and
not the objective.

The doc suffix is a suffix of the COMMAND token. It is only meaningful on a
whitespace-free line (`/help?`, `/mode??`, `/goal:next:last?`); once the line
carries free text after a space, a trailing `?` belongs to that text.

## Fix

`core/router.go` — new `splitDocSuffix(rest string) (body string, level
DocSuffix)`: returns `DocSuffixNone` unchanged as soon as the line contains
whitespace, otherwise strips `??` then `?` exactly as before. `Parse` calls it in
place of the inline logic, so `/help?`, `/mode??`, `/goal:next:last?` and
`/skill:run:refactor?` are unchanged, while free-text objectives ending in `?`
are forwarded verbatim.

No behavior change for the space-separated form: `/goal:next last Investigate …`
already reached `splitGoalNextArgs` with the objective and still does.

## Evidence

- `core/router_test.go` — `TestRouterParseDocSuffixRequiresBareCommandLine`
  (table: doc suffix on bare/colon command lines still recognized; trailing and
  glued `?` in the objective preserved). Fails before the fix with
  `DocLevel = 1, want 0` and the `?` stripped from `Args[1]`.
- `core/commands/goal_command_queue_test.go` —
  `TestGoalCommand_B1_ColonAndSpaceFormsAgree` is a table test over three
  objectives (the exact reported line with a trailing `?`, a glued `?`, and a
  plain objective). For each case it routes `/goal:next:last <objective>` and
  `/goal:next last <objective>` through the real `CommandRouter` and asserts
  both parse to the same `parsedGoalArgs` (placement `last`, no context token,
  the WHOLE objective), then drives the colon form through
  `CommandRouter.Execute` → `GoalCommand.Run` and asserts the goal is APPENDED
  to the queue after a pre-existing entry, with its full objective and a
  `Queued goal` confirmation. Fails before the fix at `DocLevel = 1` and with a
  single-entry queue.
- `internal/app/goal_b1_slash_test.go` —
  `TestHandleSlashCommand_B1_GoalObjectiveWithTrailingQuestionMark` drives
  `App.handleSlashCommand` and renders the chat viewport. Before the fix it
  reproduces the reported panel verbatim (`│ Manage autonomous goals │`) and
  no queue entry; after the fix the objective is queued and the confirmation
  names it.

## Validation

`go vet ./...`, `staticcheck ./...`, `gocognit -over 15 .`, `gocyclo -over 12 .`,
`go test -count=1 -timeout 900s ./...` and
`go test -count=1 -race -cover ./core/ ./core/commands/ ./internal/app/` — all
clean. Remaining gocognit/gocyclo warnings are pre-existing and unrelated
(`tools/tool_search_test.go`: `assertScheduleToolsLoadable`,
`TestPythonToolIsDeferred`).
