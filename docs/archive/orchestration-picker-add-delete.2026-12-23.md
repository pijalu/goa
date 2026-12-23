# B9 — Picker `+` / `-` (`__add__`, `__delete__`) ignored; non-deletable rows deletable

- Status: closed (fixed, tested, archived)
- Date: 2026-12-23
- Branch: `feat/orchestration-overhaul`
- Validation: `go test -count=1 -race -timeout 120s ./tui ./core/commands` (PASS: `tui` 15.093s, `core/commands` 9.626s), `go vet ./tui ./core/commands` (exit 0), `gofmt -l` (clean), `gocognit -over 15` and `gocyclo -over 12` on all touched non-test files (exit 0, zero findings).

## Original observation and expected behavior

- Observed: `Orchestration template:` picker footer advertises `+ add / - delete`, but pressing `-` emits `"__delete__"+value` into `onNewRunTemplatePicked` which treats it as template ID (`unknown template __delete__normal`) and `+` emits `"__add__"` which is unhandled. `/config` templates list similarly does not handle `__add__`/`__delete__<id>` and action rows are deletable (including `__delete____delete__` sentinels on detail-page action rows).
- Expected:
  - `+` in `/orchestrate` template picker opens the new-template editor wizard and returns to the picker (preselecting the new template on save, prior highlight on cancel).
  - `-` (or Delete key) on a user template row asks `Delete template <id>?` defaulting to `no`. On yes, deletes via `deleteOrchestratorTemplateByID`, flashes confirmation (and cascade override note if overridden), and reopens the picker with a sensible highlight. On no/Esc, reopens the picker with the same row preselected.
  - `-` and Delete on non-deletable rows (`:legacy`, `:new`, action rows) are consumed without emitting and without closing the selector; `- delete` footer hint hidden when no item is deletable (`hasDeletableItems` false).
  - `/config` templates list handles `__add__` and `__delete__<id>` and marks action rows `NonDeletable: true`. Detail page `case v == orchTplActionDelete:` remains an exact match so the Enter path on "Delete template" still works.

## Root cause

- `core/commands/orchestrate_template_picker.go` `onNewRunTemplatePicked` and `core/commands/config_orchestrator_templates.go` `onOrchestratorTemplatesSelected` had no `"__add__"` or `"__delete__<id>"` branches.
- `tui/selector.go` had no per-item `NonDeletable` flag and `hasDeletableItems` treated every value not starting with `__` (including `:legacy`, `:new`, `:clear`, `:topology`, `:role:...`) as deletable.

## Implemented changes

1. `tui/selector.go`:
   - Added `SelectorItem.NonDeletable bool` (documented).
   - Extracted `deleteTargetValue() (string, bool)` shared by `handleDelete` (Delete key) and `deleteHotkey` (`-` hotkey outside ReorderMode): returns false for empty lists, out-of-range selection, `NonDeletable` items, and `isSelectorSentinel` values. Both key paths consume the key and return nil (no emit, `done()` never called, selector stays open and selection unchanged). `+` still emits `"__add__"` on any highlighted row.
   - `hasDeletableItems` now requires `!item.NonDeletable && !strings.HasPrefix(item.Value, "__")`, hiding the `- delete` segment of the footer hint when only non-deletable rows exist.
2. `core/commands/orchestrate_template_picker.go`:
   - Marked `orchestratePickerLegacyValue` and `orchestratePickerNewValue` `NonDeletable: true`.
   - `onNewRunTemplatePicked` dispatches `orchestratePickerNewValue` and `"__add__"` to `openNewTemplateFromPicker` (reuses the standalone `configMenu` + `launchTemplateEditor` flow, returning to `pickNewRunTemplatePreselect` preselecting the saved ID on save or prior `preselect` on cancel).
   - Handles `__delete__<id>` via `confirmDeletePickerTemplate`: guards empty, `:`-prefixed, and `__`-prefixed ids (reopens picker immediately with no dialog/write); otherwise opens `SelectOption("Delete template "+id+"?", confirmItems(), "no", ...)`. On decline/Esc reopens preselecting `id`; on yes calls `deleteOrchestratorTemplateByID` (which already updates live `ctx.Config.Orchestrator` after persistence and clears `default_template` atomically when deleting the default). Flashes `Template "<id>" deleted.` (or cascade-override note / error), then reopens the picker preselecting `id` — which keeps `id` highlighted if a higher-precedence layer still exposes it and otherwise falls back to `default_template` or the first row via `pickNewRunTemplatePreselect`. Never starts a run and never invokes `onChoose`.
3. `core/commands/config_orchestrator_templates.go`:
   - Marked `orchTplActionNew` and `orchTplActionDefault` on the list page `NonDeletable: true`.
   - `onOrchestratorTemplatesSelected` handles `v == "__add__"` alongside `orchTplActionNew` and `strings.CutPrefix(v, "__delete__")` via `confirmDeleteTemplateFromList`.
   - Added `confirmDeleteTemplateFromList(id)` which guards sentinel/colon ids and, on confirm, deletes + flashes + calls `m.openOrchestratorTemplates()` directly without pushing onto `m.history` (cancel/Esc likewise calls `m.openOrchestratorTemplates()`). Because `m.history` is untouched, Esc from the reopened list still returns to the templates list's parent (`Orchestrator settings:`), unlike `returnAfterTemplateDelete()` which assumes a detail page on the stack. Existing detail-page `confirmDeleteOrchestratorTemplate` and `returnAfterTemplateDelete` are unchanged.
   - Marked all rows on `openOrchestratorTemplateDetail` (action rows including `__delete__` exact, `:topology`, `:role:<name>`) and `openOrchestratorDefaultTemplate` (template choices and `orchTplClearDefault`) `NonDeletable: true` so pressing `-` there is consumed cleanly instead of emitting bogus `__delete____edit__` or `__delete__:clear` values.

## Plan adjustments and test findings

- Plan suggested wiring list-page `__delete__<id>` to `m.confirmDeleteOrchestratorTemplate(id)` / `returnAfterTemplateDelete()`. Trace of `configMenu` history showed that reusing `returnAfterTemplateDelete()` from the list page would pop `openOrchestratorTemplates` and then `m.back()` into the parent page (`Orchestrator settings:`), leaving the user on the parent menu after deletion. Added `confirmDeleteTemplateFromList` so both cancel and delete land back on `Orchestrator templates:` with clean parent-back history (verified by test).
- Test adjustment during run: `templateWriteRecorder.totalWrites()` counts writer invocations including failed-save attempts, so after an intentional failed-save test the subsequent successful delete brings cumulative calls from 1 to 2. Test now asserts a `+1` delta for the single confirmed delete.

## Built-in `default` row note

Built-in `default` is introduced into `templatePickerItems` by B7; B7 marks it `NonDeletable: true` unless user-overridden. B9 marks the currently existing non-deletable rows and implements all `__add__`/`__delete__` dispatch logic that B7 reuses.

## Regression tests

- `tui/selector_nondeletable_test.go`:
  - `TestSelector_NonDeletableConsumesMinusAndDeleteWithoutClosing` (`-` and `KeyDelete` on `NonDeletable` rows never emit, never call `done()`, preserve selection).
  - `TestSelector_DeletableRowStillEmitsDeleteAndCloses` (`-` and `KeyDelete` on normal rows emit `__delete__alpha` and call `done()` once).
  - `TestSelector_NonDeletableKeyStillWorksWithNonEmptyFilter`.
  - `TestSelector_HasDeletableItemsIgnoresNonDeletableRowsAndHidesHint` (asserts rendered footer hint omits `- delete` when all rows are non-deletable).
- `core/commands/orchestrate_template_picker_delete_test.go`:
  - `TestTemplatePickerItemsActionRowsNonDeletable`.
  - `TestOrchestratePickerDeleteSentinelsScripted` (`no` cancel, Esc cancel, guarded ids, deleting default clears `default_template`, failed save keeps template, zero runs started).
  - `TestOrchestratePickerAddSentinelLaunchesWizardAndReturns` (`__add__` cancel and full create→save→picker-preselect flow).
  - `TestOrchestratePickerRealSelectorKeysAddAndDelete` (drives a real `tui.Selector` via `HandleInput` with `KeyDown`, `-`, `KeyDelete`, `KeyEnter`, verifying real emitted sentinels, confirm default `no`, preselect/highlight behavior, and refreshed items).
- `core/commands/config_orchestrator_templates_delete_test.go`:
  - `TestConfigMenu_TemplatesListNonDeletableAndHotkeySentinels` (real `/config` navigation stack via `openConfigTemplatesPath`, `__add__` cancel, `no`/Esc/`yes` list delete, Esc-back-to-parent history invariants, guarded ids, failed save).
  - `TestConfigMenu_TemplateDetailAndDefaultRowsNonDeletable` (all detail/default rows `NonDeletable`, `orchTplActionDelete` exact Enter match still opens confirm).
- Pre-existing `/config` template CRUD, atomic selection, cancellation, and persistence tests all pass unchanged.

## Complexity / static-check notes

- `go vet ./tui ./core/commands`: clean.
- `gocognit -over 15` and `gocyclo -over 12` on `tui/selector.go`, `core/commands/orchestrate_template_picker.go`, `core/commands/config_orchestrator_templates.go`: zero findings.
- No pre-existing unrelated warnings in touched files.
