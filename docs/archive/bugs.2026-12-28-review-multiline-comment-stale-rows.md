# Archived bug — TUI review: multiline comment leaves stale rows the review pane never covers

- Logged in `bugs.md` `# To fix`: 2026-12-28
- Closed & moved to `docs/archive/` (`bugs.md` guideline 4): 2026-12-28
- Discovered while: review-pane QA of the rebuilt webui status block session

## Observed behavior

While typing a long (multiline) review comment on the main input line, the
editor box grows (`stableMaxLines` hysteresis) and the review overlay clamps
above the taller bottom-chrome band. When the comment request ends, the
prompt teardown (`clearMainInputRequestOnLoop`,
`internal/app/app.go:1019` pre-fix) restored the pre-prompt draft with
`Editor.SetText` alone — which deliberately KEEPS the editor's reserved
height (history-browsing stability, pinned by
`TestEditor_SetTextKeepsStability`). The editor box stayed as tall as the
multiline comment had been; the stale chrome band kept the review overlay
clamped above rows the multiline input no longer occupied, so the review
pane never covered the place hidden by the multiline input again.

The submit path was unaffected: `Editor.submit` runs `clearLocked` (which
resets `stableMaxLines`) before the host callback, so the box collapsed —
the reproducible path was cancel (Esc / Ctrl+C).

## Expected behavior

When a main-input prompt ends, the editor height follows the restored
draft: a short/empty draft collapses the box back to one content line,
letting the review pane cover the full region again; a multiline draft
still grows the box to its own content.

## Fix executed

`clearMainInputRequestOnLoop` pairs the draft restore with `inp.Clear()`
before `inp.SetText(req.prevDraft)`: `Clear` resets the reserved height
(and completion/search/prompt leftovers, all correct at prompt teardown),
`SetText` then re-grows the box only when the draft itself is multiline.
`Editor.setTextLocked` documents the SetText-keeps-height semantics so
hosts know to pair it with `Clear()` on prompt teardown; no editor
behavior change (the two existing height-stability tests still pin it).

Blast radius: `clearMainInputRequestOnLoop` is the single teardown for every
main-input prompt (`handlePendingMainInput` submit,
`cancelPendingMainInputOnLoop` cancel, prompter cancel), so the fix covers
all prompt owners (review/file-review/plan comment + confirm, /goal,
/config, clarify).

## Test approach and validation evidence

- App level (`internal/app/review_comment_multiline_test.go`): uiScenario
  drives the production chat-event path (`handleChatOverlayEvent` →
  `showReviewPager`), presses `c`, types a 5-line comment, presses Esc, and
  asserts `pendingInput` is consumed and the Editor node collapses to 3
  rows (`TestReviewCommentMultiline_CancelRestoresEditorHeight`); the submit
  twin asserts the comment lands in the session and the editor collapses.
  The cancel test fails (7 rows) with the pre-fix app code and passes with
  the fix.
- TUI layer (`tui/review_comment_multiline_test.go`): production-shaped
  tree (transcript fill + editor + status stub) with the review pager
  overlay at the `reviewOverlayGeometryFor` geometry — during multiline
  entry the editor owns 7 rows (border row 15 of 24), after teardown the
  border returns to row 19 so the rows the input hid are covered again;
  plus `TestEditor_ClearThenSetTextRestoresHeight` pinning the restore
  idiom (short draft → 3 lines, multiline draft → grows).
- Gates: `go vet ./...` exit 0; `staticcheck ./internal/webui/...`,
  `staticcheck ./internal/app/... ./tui/...` exit 0; `gocognit -over 15` /
  `gocyclo -over 12` clean on changed files;
  `go test -count=1 -race -timeout 300s ./internal/webui ./internal/app ./tui`
  green (app 54.8s, webui 48.7s, tui 10.9s); one earlier `internal/app`
  race-run failure was a flake (same command green on rerun, 2/2).
