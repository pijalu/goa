# Clarification option selector hides the question — fixed 2026-11-30

Archived from `bugs.md` after reproduction, regression coverage, and validation.

## Observed behavior

When `ask_user_question` supplied options, the bottom-aligned selector overlay
painted over the clarification card body. The visible frame could contain the
card border/title and every option while omitting the question itself. A long
question placed in the unwrapped selector title would also be clipped
horizontally.

## Expected behavior

The complete question remains visible while its options are active, including
when the question wraps, without relying on hidden content underneath the
overlay.

## Reproduction and root cause

`TestClarify_OptionsKeepQuestionVisible` drives the real `App.clarify` path with
progress set to question 2 of 6 and the reported connector-naming options.
Before the fix, its `AgentFrame`/`Filmstrip` contained the selector title,
search row, all options, and custom-answer row, but none of the question text.

`App.clarify` appends the `ClarifyCard` to the transcript and immediately opens
a bottom-aligned `Selector`. The selector occupied the same terminal rows as
the card body. Existing option-selector tests asserted option visibility and
input routing, but never asserted question visibility.

## Fix

- `internal/app/app.go`: option selectors now include the question on a second
  title paragraph, after the compact title/progress line. Empty-title behavior
  remains unchanged, and a title already equal to the question is not repeated.
- `tui/selector.go`: multiline selector titles are normalized and each paragraph
  is wrapped with `ansi.Wrap` before being emitted as separate renderer rows.
  This both exposes the clarification question and prevents horizontal title
  clipping without changing selection, filtering, or cancellation behavior.

## Regression tests

- `TestClarify_OptionsKeepQuestionVisible` failed before the fix and now passes;
  its verbose filmstrip shows the complete question split across two wrapped
  rows above the active options. Cleanup cancels the live clarification and
  verifies that the blocked call returns.
- `TestSelector_RenderMultilineTitleWrapped` failed before the fix with a raw
  newline and a 111-cell title row at width 32. It now verifies complete wrapped
  text, no raw line breaks inside rows, and title rows no wider than 32 cells.
- Existing clarification and selector suites verify option selection,
  type-your-own-answer, Escape cancellation, and other selector behavior remains
  intact.

## Validation

- `go test -count=1 -race -cover ./internal/app` — PASS, 67.4% coverage.
- `go test -count=1 -race -cover ./tui` — PASS, 78.7% coverage.
- `go test -count=1 -race -cover ./...` — PASS across all packages.
- `go vet ./...` — PASS.
- `staticcheck ./...` — PASS.
- `gocyclo -over 12 .` — PASS.
- `gocognit -over 15 .` — only pre-existing warnings in unrelated files:
  `provider/manager_auth_startplan_test.go`,
  `tools/mcp_binary_test.go`, `internal/app/tool_factory_coverage_test.go`,
  `internal/app/subsystems_goal.go`, `core/commands/orchestrate.go`,
  `core/agentmanager_turns.go`, `config/tools_default_mirror_test.go`, and
  `internal/agentic/provider/tool_projection.go`. No changed function was
  reported.
