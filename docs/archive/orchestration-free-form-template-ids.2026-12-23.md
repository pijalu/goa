# F2 — Free-form template IDs (archive, closed 2026-12-23)

Branch: `feat/orchestration-overhaul`
Fix commit: `6b19b75` (`feat(orchestrator): free-form template IDs with spaces and cross-space completion (F2)`)

## Verbatim item from bugs.md

## F2 — Free-form template IDs (e.g. `My orchestrator`)

### Observed behavior
`ValidateOrchestratorTemplateID` and parser `orchestrateTemplateIDRe` enforce `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`, rejecting spaces (`My orchestrator` fails at creation and at `/orchestrate:template:...`). Editor Tab completion also splits `currentPrefix()` at spaces, so completing a template ID containing a space breaks after the space or duplicates text on Tab.

### Expected behavior
- Template IDs are free-form display names within safe bounds: 1–64 runes, no leading/trailing whitespace, first rune a letter or digit, other runes letters, digits, ASCII space, `.`, `_`, `-`. Reject control chars, `:`, `,`, `=`, `/`, `\`, `$`, `?`, leading `.`/`-`/`_`, >64 runes. Case preserved, map keys stay exact user string.
- Single validator `config.ValidateOrchestratorTemplateID` used by config validation, `ValidateOrchestratorTemplate`, and `parseOrchestrateInput` (remove duplicate `orchestrateTemplateIDRe`).
- Works in picker, templates list, `default_template`, `:template:<id>` / `template:<id>` / `template=<id>` syntaxes (including router split `/orchestrate:template:My orchestrator` and comma tail `,topology=fanout`), and Tab/autocomplete across spaces without duplicating text.
- Editor completion (`tui/editor_completion.go` / `editor_autocomp.go`) adopts the whole slash-command line (across spaces) as completion prefix ONLY when `CommandCompleter.Complete(full)` returns items starting with `full` (case-insensitive); non-matching lines (e.g. typing spaces in `objective=...`) keep existing behavior.

### Plan & test approach
- Replace regex check in `config/orchestrator_template.go`, `config/config_validate.go`; update `core/commands/orchestrate_input.go` to delegate to `config.ValidateOrchestratorTemplateID`.
- Tests: valid `My orchestrator`, `Refactor v2`, `Équipe QA` (unicode letters), `build.v2_beta-1`; invalid `leading `, ` trailing`, `-lead`, `.lead`, `has:colon`, `has,comma`, `has=eq`, `bad$id`, `a/b`, >64 runes; router round-trip for `/orchestrate:template:My orchestrator` and `/orchestrate:template:My orchestrator,topology=fanout`; `CommandCompleter` + `Editor` Tab and auto-popup after space replacing whole `/orchestrate:template:My orchestrator` without duplication, and objective with spaces not hijacked by popup.

### Validation
- `go test -race` on `config`, `core/commands`, `tui`; filmstrip completion check with spaced ID inserted from real editor keys and executed through router/parser.

## Implementation and closure record

### What shipped
- `config/orchestrator_template.go`: `ValidateOrchestratorTemplateID` rewritten without regex (`maxOrchestratorTemplateIDRunes = 64`, `utf8.RuneCountInString` rune bound, `strings.TrimSpace(id) == id`, first rune `unicode.IsLetter || unicode.IsDigit`, subsequent runes `isOrchestratorTemplateIDRune` = letter / digit / `' '` / `'.'` / `'_'` / `'-'`). `(*Config).ValidateOrchestratorTemplate` delegates to `ValidateOrchestratorTemplateID(name)` under the `orchestrator.templates.<id>` prefix.
- `config/config_validate.go`: removed `orchestratorTemplateIDPattern` and the now-unused `regexp` import; `validateOrchestratorTemplates` delegates to `ValidateOrchestratorTemplateID`.
- `core/commands/orchestrate_input.go`: removed `orchestrateTemplateIDRe` and `regexp` import; `validateOrchestrateTemplateID` keeps the explicit empty-ID message and delegates to `config.ValidateOrchestratorTemplateID`. Case and exact map-key spelling preserved.
- `tui/editor_completion.go`: added `(*Editor).completionPrefix()` and wired `triggerCompletion` to it. `currentPrefix()` itself is unchanged (so `LineEditor` and non-slash completion tiers are untouched). `completionPrefix()` adopts `string(e.buf[:e.pos])` (whole slash-command line up to cursor) only when it starts with `/`, contains `:`, and `e.completer.Complete(full)` returns at least one candidate whose lower-cased value starts with lower-cased `full`. Verified compatible with production `CombinedCompleter(CommandCompleter, FileCompleter)` (FileCompleter ignores non-`@` prefixes, CommandCompleter `completeArgs` filters relative values case-insensitively).
- `tui/editor_autocomp.go`: `resolveAutoCompPrefix` now calls `e.completionPrefix()`, keeping the existing `isSlashAtBufferStart` guard. Typing a space inside a template ID therefore re-opens the completion popup with `compState.Prefix` set to the whole line, and Tab/Enter replaces that whole line once (no leftover `My ` fragment or duplicated suffix). Objective text (`/orchestrate:new:objective=Fix race condition`) produces no matching candidates for `full`, so completion falls back to last-word `currentPrefix()` behavior.
- Intentional old-grammar test updates (without weakening other invariants): `config/orchestrator_template_test.go` removed `"has space"` from the invalid-ID list and added `TestValidateOrchestratorTemplateIDFreeForm` (valid unicode/64-rune/non-ASCII-byte-count cases; invalid commas, equals, slashes, backslashes, `$`, `?`, tabs, newlines, CR, NUL, NBSP, leading/trailing space, leading `.`/`-`/`_`, >64 runes); `core/commands/orchestrate_template_input_test.go` replaced the whitespace-invalid case with comma / leading space / trailing space / inner tab / inner `=` cases and added spaced router and parser round-trips plus `orchestrateArgCompletions` prefix filtering; `core/commands/orchestrator_template_shared_test.go` uses `"bad:id"` for the invalid-template-ID parity check.

### Issues found during testing and fixed (Rule 2/3)
No product bugs were found; two test-expectation/wiring mistakes in the new tests were caught by running them and corrected:
1. `TestOrchestrateSpacedTemplateCompletions` omitted built-in `"default"` from expected `template:` completions — `orchestrateArgCompletions` uses `EffectiveOrchestratorTemplates` (which includes built-in `default`), so expectation updated to include `template:default` in byte-sorted position.
2. Initial F2 filmstrip replaced the editor's `OnSubmit` permanently, so after `cmd.Run` opened the `Objective:` main-input request, submitting the objective re-entered the test's slash-command closure (`router.Parse("Ship free-form template IDs")`) instead of `App`'s pending-input handler. Fixed by delegating to production `makeSubmitHandler` whenever `sc.app.pendingInput != nil` and only running `router.Parse`/`Command.Run` for the top-level command submit. Also split the filmstrip into small stage helpers (`freeformFilmstrip` methods) to satisfy `gocognit -over 15` / `gocyclo -over 12` (initial single test function scored 77/29, then 16 cognitive after first split; final helpers all ≤15 cognitive / ≤12 cyclomatic).

### Verification results (all executed)
- `go test -count=1 -race -cover -timeout 180s ./config ./tui ./core/commands` → PASS (`config` 86.0%, `tui` 80.1%, `core/commands` 69.9%).
- `go test -count=1 -race -timeout 120s -run 'Orchestrate|Template|Completion|Editor' ./internal/app` → PASS.
- `TestOrchestrateFreeFormTemplateID_CompletionFilmstrip` at widths 100 and 153 (`-race`) → PASS: types `/orchestrate:template:My orchestr` rune-by-rune into the real `Editor` with production `CombinedCompleter` wiring, verifies the popup candidate row on BOTH `AgentFrame.Visible` and `TermEmulator` replay of raw ANSI, presses `Tab`, asserts exact buffer `"/orchestrate:template:My orchestrator"`, presses `Enter` into real `core.CommandRouter.Parse` → `OrchestrateCommand.Run` → objective main input → asserts `filmstripDirectBuilder` built a `fanout` runtime with the spaced template's `reviewer` `m2`/`p2` roles (not built-in `default`) and `Started orchestration` on both screen models.
- Quality checks (each in its own bash call, unchained): `go vet ./config ./tui ./core/commands ./internal/app` (exit 0), `/opt/homebrew/bin/staticcheck ./config ./tui ./core/commands ./internal/app` (exit 0), `gocognit -over 15` and `gocyclo -over 12` on all new/modified F2 files (zero warnings; pre-existing `validateRoles` in `config/config_validate.go` at 17 cognitive is within the config budget of 20 and untouched).

### Real TermEmulator / filmstrip excerpt (width 100)
```
=== step 0: popup-after-space ===
+ ── Modifiers ──
+ › /orchestrate:template:My orchestrator  run with orchestration template My orchestrator
+ ────────────────────────────────────────────────────────────────────────────────────────────────────
+ /orchestrate:template:My
=== step 1: completed-across-space ===
+ /orchestrate:template:My orchestrator
- /orchestrate:template:My
- › /orchestrate:template:My orchestrator  run with orchestration template My orchestrator
- ── Modifiers ──
=== step 2: run-started ===
+ │ Started orchestration [fanout] zesty.wren: Ship free-form template IDs                           │
```
