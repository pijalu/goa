# `/orchestrate` template completion cleanup (B1) — 2026-12-23

Closed on branch `feat/orchestration-overhaul`.

## Original item (as tracked in `bugs.md`)

- Observed: `/orchestrate::template:` proposes `/orchestrate::template: select an orchestration template` and `/orchestrate::template:normal ...` (double colon separator + non-template placeholder row).
- Expected: completions under `template` / `template:` propose only existing template IDs (including built-in `default` unless overridden), with a single `:` separator and no duplicate or bare placeholder rows.
- Root cause:
  - `core/commands/orchestrate_template.go` `orchestrateTemplateCompletions`, `orchestrateRootCompletions`, `orchestrateScopedTemplateCompletions` emit bare `{Value: formPrefix}` rows, `:template:<id>` values, and `"template:"` placeholders.
  - `tui/autocomplete.go` `expandArg` unconditionally prepends `cmdName + ":"` so values starting with `:` become `cmd::...`, and appends nested completions without deduplicating.

## Plan (as executed; updates noted explicitly per guideline 2)

1. `tui/autocomplete.go`:
   - `joinCommandValue(cmdName, val)` joins with a single `:` (`strings.TrimRight(cmdName, ":")` + `":"` + `strings.TrimLeft(val, ":")`; returns `cmd` when trimmed `val` empty).
   - `completeArgs` trims leading `:` from `argPrefix` before calling `argCompleter` (so legacy typed `/orchestrate::template:` queries `argCompleter` with `"template:"`) and deduplicates expanded items by `Value` via `expandUniqueArgs`; parent fallback extracted to `parentFallbackCompletions` (keeps `completeArgs` cognitive complexity ≤15, extracted `appendModifierIfMatch` similarly for `appendModifiersForCommand` and deduped modifiers).
   - `expandArg` uses `joinCommandValue` for both level-1 and nested items and dedupes nested items. `appendMostUsedForCommand` and `appendModifiersForCommand` also use `joinCommandValue`.
2. `core/commands/orchestrate_template.go` completion builders rewritten:
   - `orchestrateTemplateCompletions(ids, scope)` emits only `template:<id>` (or `new:template:<id>` when `scope == "new:"`) with description `"run with orchestration template <id>"` — never bare `template:` / `:template:` / `:template:<id>` values and never `"select an orchestration template"` placeholder rows.
   - `filterCleanArgCompletions` drops empty, leading-colon, or `::` values and dedupes/sorts deterministically.
   - `orchestrateArgCompletions` normalizes leading `:` and spaces, routes `new:` scope to `new:template:<id>`, `template` / `template:` scope to only `template:<id>` values, and root to clean subcommands (`new`, `list`, `resume`, `delete`, `steer`, `tab`, `browser` — only currently implemented subcommands) plus `template:<id>` entries.
   - Plan sequencing notes:
     - Built-in `default` template and `config.EffectiveOrchestratorTemplates` are introduced in B7 together with `model: main` resolution. Proposing built-in `default` in B1 before B7 lands would propose a template that fails `model` validation until B7. B1 proposes existing configured templates from `oCfg.Templates`; B7 switches sourcing to `EffectiveOrchestratorTemplates` so built-in `default` appears once alongside user templates.
     - `manage` completion entry is added in B7 together with the `manage` subcommand handler so completions never propose an unimplemented subcommand on this branch's intermediate commit.
3. Parser unchanged: `parseOrchestrateInput` and `core.CommandRouter.Parse` continue accepting `:template:<id>`, `template:<id>`, `/orchestrate::template:<id>`, `/orchestrate:new:template:<id>`, and space-separated `/orchestrate template <id>` forms (verified through real router).

## Tests and validation executed

### Unit and editor integration tests

- Updated `TestOrchestrateTemplateCompletions` (`core/commands/orchestrate_template_input_test.go`): root sorted clean values, `template` / `template:` / `:template:` / `::template:` returning only `template:alpha|beta|zeta`, prefix filtering `template:al` → `template:alpha`, unknown prefix → empty, `new:` → `new:template:<id>` only, nil/empty config → no placeholders, and parser legacy/space forms.
- Added `core/commands/orchestrate_completion_editor_test.go` (`TestOrchestrateCompletionEditor_RealTerminalBuffer`): real `tui.Editor` (focused, typing runes) + `tui.CommandCompleter` bridged to real `OrchestrateCommand.CompleteArgs` (exact production wiring), checking rendered editor and `PopupLines` text (ANSI/cursor marker stripped) for no `::` and no placeholder, Tab acceptance to `/orchestrate:template:normal`, router + parser round-trip, legacy `::template:` cleanup, and empty catalog.
- Added `tui/autocomplete_colon_join_test.go`: `joinCommandValue` table and `completeArgs`/`expandArg` dedupe of leading-colon and nested duplicate values.

### Quality commands (run separately, no `;` or `&&` chaining)

- `go test -count=1 -race -timeout 90s ./tui ./core/commands` → both `ok` (`tui` 14.994s, `core/commands` 10.027s).
- `go vet ./tui ./core/commands` → clean (exit 0).
- `gocognit -over 15 tui/autocomplete.go core/commands/orchestrate_template.go` → exit 0, zero findings.
- `gocyclo -over 12 tui/autocomplete.go core/commands/orchestrate_template.go` → exit 0, zero findings.

### Rule 5 terminal filmstrip validation

`TestB1_OrchestrateTemplateCompletionFilmstrip` (`tui/orchestrate_completion_filmstrip_test.go`) drives a real `tui.TUI` engine (`newPopupScene`) over a fake terminal byte stream, renders frames, and replays bytes through `newScreenEmulator` (run with `-count=1 -race -v`, PASS). Captured replayed terminal screen after typing `/orchestrate:template`:

```text
╭──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────╮
│ TBLROW00 xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx    │
╰──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────╯
── Modifiers ──
› /orchestrate:template:build  run with orchestration template build
  /orchestrate:template:normal  run with orchestration template normal
────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
/orchestrate:template
────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
/test                                                                                                       coder │ YOLO
                                                                                                                       m
```

Second subtest typed legacy `/orchestrate::template:`, verified popup rows clean (no `::`, no placeholder), pressed Tab, and captured replayed terminal screen (popup closed cleanly, buffer replaced with single-colon value, no `::` anywhere on screen):

```text
────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
/orchestrate:template:build
────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
/test                                                                                                       coder │ YOLO
                                                                                                                       m
```
