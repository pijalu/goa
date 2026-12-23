# B7 — `/orchestrator` direct flow, `/orchestrate:manage`, role prompts, `entry_role`, built-in default template

Date closed: 2026-12-23
Branch: `feat/orchestration-overhaul` (single branch, committed per fix)
Status: Implemented, unit/race/cover tested, quality-gated, and validated with real terminal filmstrips at 80 and 153 columns.

## 1. Original report and expected behavior (`bugs.md` B7)

- Observed: `/orchestrator` unknown; bare `/orchestrate` opens management menu; role-add wizard asks only name/model/thinking (no role prompt); no way to configure which role/model receives user request besides fixed literal `orchestrator`; no built-in `orchestrator–executor–reviewer` template bound to main model.
- Expected (per user):
  - `/orchestrate` and `/orchestrator` (alias) bare interactive run goes DIRECTLY: select template → ask objective → run passing main model for `model: main` roles. Management features under `/orchestrate:manage` (and `/orchestrate manage`): new run, templates & roles management (name / provider / model / thinking / prompt per role; user can add roles; a role = a prompt), request-receiving role selection, resume, list, delete runs, browser, steer.
  - Typed legacy subcommands keep working (`:template:<id>`, `:new:...`, etc.).
  - Built-in `default` template (`hub` topology: `orchestrator`, `executor`, `reviewer`) shipped with adapted prompts and `model: main`, overridable by user `orchestrator.templates.default`, non-deletable when built-in.
  - Request-receiving role configurable via `entry_role` on template (and `orchestrator.defaults.entry_role`), selectable in template editor, validated to exist in template roles.

## 2. Implemented design and behavior

### 2.1 Config model, built-in default template, validation, healing guards

- `config.ModelMain = "main"` (`config/orchestrator_builtin.go`): sentinel model binding meaning "use the active session model at run start".
- `config.BuiltinDefaultTemplateID = "default"` and `config.BuiltinOrchestratorTemplate()`:
  - `Topology: "hub"`, `EntryRole: "orchestrator"`.
  - Roles `orchestrator`, `executor`, `reviewer`, each `Model: ModelMain` with explicit adapted `Prompt` describing role focus, delegation flow, and `STATUS:` handoff (`STATUS: PASS` / `ISSUES` / `BLOCKED` review verdicts).
  - Reviewer `AllowedTools` restricted to read-only tools (`read`, `grep`, `glob`, `search`, `lsp`, `smartsearch`, `webfetch`); coordinator `AllowedTools` empty so framework read-only defaults + delegate tools apply.
  - Every call returns a deep copy (fresh `AllowedTools` slices, fresh `Roles` map).
- `config.EffectiveOrchestratorTemplates(oCfg)` returns cloned user templates plus built-in `"default"` ONLY if user `Templates` lacks `"default"`. Never mutates `oCfg`, never sets `DefaultTemplate` on live config, so embedded default `DefaultTemplate == ""` and noninteractive empty user catalog (`OrchestrateSourceLegacy`) semantics remain intact (`config/orchestrator_docs_semantics_test.go` pins this).
- `EntryRole string` (`yaml:"entry_role,omitempty" json:"entry_role,omitempty"`) added to `OrchestratorTemplate` and `OrchestratorDefaultsConfig`; `Clone()` copies it, `mergeOrchestrator` merges non-empty `Defaults.EntryRole`, `CanonicalResolvedConfig` canonicalizes `out.Defaults.EntryRole`.
- `config.ResolveEntryRole(oCfg, roles)` canonicalizes `oCfg.Defaults.EntryRole` and returns it when present among `roles` (case-insensitive); otherwise `"orchestrator"`.
- Validation (`config/config_validate.go`, `config/orchestrator_template.go`):
  - `default_template` validated against `EffectiveOrchestratorTemplates(oc)` (so `default_template: "default"` is valid with empty user templates).
  - `defaults.entry_role` syntax validated via `ValidateOrchestratorRoleName` (global field cannot be restricted to a single template's roles).
  - Template `EntryRole`, when non-empty, must match one of `tmpl.Roles` keys case-insensitively.
  - `ModelMain` skips model catalog lookup and model-provider match (provider is optional on `main`; non-empty provider must exist). Non-`main` model/provider rules unchanged (provider required, must exist, must match model's catalog provider).

### 2.2 Run resolution (`model: main` and `entry_role` precedence)

In `core/commands/orchestrate_template.go` (`resolveTemplateOrchestrateConfig`):
1. Looks up template in `EffectiveOrchestratorTemplates` and `.Clone()`s it (never mutates user/built-in catalog).
2. Resolves topology.
3. Runs `validateOrchestrateTemplateForRun` **before** binding `ModelMain`.
4. Binds `ModelMain` roles via `resolveTemplateMainModelRoles`: `Model = cfg.ActiveModel` (errors with actionable message mentioning `"main"` and `"active session model"` when `ActiveModel == ""`), and `Provider` = explicit role `Provider` if non-empty, else `cfg.GetModelByID(activeModel).ProviderID`, else `cfg.ActiveProvider`.
5. Sets `oCfg.Roles` (canonicalized keys) and `oCfg.Defaults.EntryRole` = canonical `tmpl.EntryRole` if set, else canonical inherited `cfg.Orchestrator.Defaults.EntryRole` (which falls back to `"orchestrator"` at `ResolveEntryRole`).

Selection and completions:
- `selectNewRunTemplateSelection` checks explicit template ID and `DefaultTemplate` against `EffectiveOrchestratorTemplates`, so `default_template: "default"` works without a user `default` entry and an empty user catalog interactive run preselects built-in `default`. `selectNonInteractiveTemplate` still uses `oCfg.Templates` (preserves noninteractive legacy behavior).
- `orchestrateArgCompletions` uses `EffectiveOrchestratorTemplates(oCfg)` (nil config still completes `template:default`).
- Run-time structure validation (`validateOrchestrateTemplateStructure`) checks `entry_role` via `hasTemplateRoleNamed` and `validateTemplateRoleCatalog` skips model catalog lookup for `ModelMain` while still validating provider existence.

### 2.3 Runtime and adapter generalization

- `core/orchestrator/runtime.go`:
  - `Runtime.coordinatorRole()` returns `config.ResolveEntryRole(r.cfg, r.cfg.Roles)` for hub topology, `"orchestrator"` otherwise.
  - `runHub` checks presence of `r.cfg.Roles[r.coordinatorRole()]`.
  - `managedRoles` unchanged (excludes `coord` and always excludes `"orchestrator"` so a non-coordinator `"orchestrator"` role on custom entry-role setups is never treated as a worker when it shouldn't, matching planned non-hub safety rule).
- `core/orchestrator/runtime_loop.go`: `specialistRosterText` skips only `name == coord` (so a non-coordinator `"orchestrator"` role CAN appear in specialist roster when `entry_role` is another role; function cognitive/cyclo unchanged, `runOrchestratorLoop` untouched).
- `core/orchestrator/runtime_steer.go`: `SteerOrchestrator` matches `h.Role == r.coordinatorRole()`, so steering reaches custom `entry_role` coordinator handles.
- `internal/app/orchestrator_adapter.go`:
  - `f.coordinatorRole()` returns `config.ResolveEntryRole(f.oCfg, f.oCfg.Roles)`.
  - `delegateRoles(oCfg)` excludes `ResolveEntryRole(oCfg, norm)` so the coordinator never delegates to itself (if `entry_role` is `"lead"` and `"orchestrator"` is also a role, `"orchestrator"` is a delegatable specialist and does not receive `delegate`/`rework`/`ask_user` loop tools in `newHandle`).
  - `specialistSystemPrompt` literal `"orchestrator"` skip intentionally kept unchanged (pinned by existing adapter prompt tests).

### 2.4 Commands and configuration UI

- `core/commands/orchestrate.go`:
  - `Aliases()` = `[]string{"orch", "orchestration", "orchestrator"}` — `/orchestrator` (and `/orch`, `/orchestration`) resolve to `orchestrate`.
  - Bare `/orchestrate` (and `/orchestrator`): interactive runs direct flow `runNewInteractive(ctx, OrchestrateInput{})` (template picker → Objective editor prompt → start run); noninteractive bare prints `usage`. Removed obsolete `showMenu` wrapper (staticcheck U1000 cleanup).
  - `Run` dispatches typed subcommands via `runSubcommand` (`new`, `list`, `resume`, `delete`, `steer`, `tab`, `browser`, `manage` plus unknown-command error). `manage` case calls `showManageMenu`.
  - `showManageMenu` (`"Orchestrate manage:"`): `PreserveOrder: true` and `NonDeletable: true` options `new`, `templates`, `roles`, `entry_role`, `resume`, `list`, `delete`, `browser`, `steer`. Split into `onManageMenuSelected` and `runManageAction` (complexity budget). Management config subpages (`templates`, `roles`, `entry_role`) open via `manageConfigOpeners` on a fresh `newConfigMenu(ctx)` with `m.history = [back to showManageMenu]` and `m.current = nil` so Esc returns cleanly to `"Orchestrate manage:"` without corrupting history or recursing into selector callbacks.
  - `startResolvedNew` hub note uses `config.ResolveEntryRole(oCfg, oCfg.Roles)`.
  - `"manage"` added to `orchestrateKnownKeys`, `isKnownSubcommand`, and `orchestrateSubcommands` completion.
- Template picker & `/config` template pages:
  - `templatePickerItems` lists effective catalog (`default (built-in)` labelled `NonDeletable: true` unless user overrides `default`, `(default)` marker when selected default, `current` preselects `DefaultTemplate` if in effective catalog else `"default"`, then `:legacy` / `:new` `NonDeletable` action rows). Delete confirm guarded for non-user-owned built-in `default`.
  - `/config` templates list shows built-in `default (built-in)` `NonDeletable` when not user-owned; template detail for built-in `default` shows `Create user override in editor` and omits `Delete template` (and guards delete action). Detail adds `:topology` and `:entry_role` `NonDeletable` rows; all detail rows `NonDeletable`.
  - `openOrchestratorDefaultTemplate` lists effective IDs and accepts `default` via `setDefaultOrchestratorTemplateByID` (which validates against `EffectiveOrchestratorTemplates`).
- Template editor and role wizards:
  - Shared template editor draft carries `EntryRole` (`templateDraftFromExisting`, `toTemplate`, `orchestratorTemplateContentEqual`). Hub shows `entry_role` row (`pickEntryRoleField`: `:auto` or draft role names). New template ID check allows overriding `default` in `oCfg.Templates` (checks user catalog, not effective catalog).
  - Template detail in `/config` also exposes `entry_role`.
  - Global orchestrator page (`openOrchestrator`) adds `entry_role` row → `openOrchestratorEntryRole` (`Request-receiving role (defaults.entry_role):`) offering `:auto` + sorted canonical roles + `orchestrator`; `:auto` clears `Defaults.EntryRole`, others store canonical name, cancel calls `m.back()`.
  - Role model picker (`pickRoleModel` in template role editor, `pickGlobalRoleModel` in global roles page) offers `main (active session model)` (`config.ModelMain`) first, then catalog models (`PreserveOrder: true`), then `__other__` custom input. `resolveConfiguredModel` handles `ModelMain` first (preserving optional trimmed provider) and keeps unknown-model flash text verbatim. Replaced old `selectModelPageFullCallback` (removed unused method, staticcheck clean).
  - Role-add wizard order is now `name → model → thinking → prompt` in BOTH template role editor (`promptNewRoleInstructions` with `defaultRolePromptDraft(name)` prefill, title `Role prompt (<name>) — instructions defining this role:`) and global `addOrchestratorRole` wizard (`name → model (main first) → thinking → prompt`). In both, config/draft write happens only at the end; cancel at prompt returns to hub with no partial role and zero writes.
  - Global `openRoleDetail` adds editable `thinking` (`promptRoleThinking`) and `prompt` (`promptRolePrompt`) rows.

## 3. Issues discovered during implementation and testing (fixed; plan updated)

1. **`model: main` validate-then-resolve ordering vs explicit provider**:
   - Initial implementation resolved `ModelMain` to `cfg.ActiveModel` before template validation. An explicit `Provider: "p2"` on a `model: main` role then failed `provider "p2" does not match model "session-m" provider "p1"` because `session-m` belongs to catalog provider `p1`.
   - Fix: validators explicitly support `ModelMain` sentinel (provider optional but must exist when set, model-provider match skipped for `main`), so `validateOrchestrateTemplateForRun` runs **while `Model` is still `ModelMain`**, and `resolveTemplateMainModelRoles` runs **after** validation. Explicit provider overrides on `main` roles are preserved. Covered by `TestB7TemplateEntryRolePrecedenceAndExplicitProvider`.
2. **Startup healing and model-clearing rewriting `main`**:
   - `healDanglingOrchestratorRoleModels` / `sanitizeDanglingModelRefs` and `ClearModelReferences` treated `"main"` as a dangling catalog model ID and rewrote it to `active_model` on config load.
   - Fix: skip `ModelMain` in both `sanitizeDanglingModelRefs` (`config/loader_overrides.go`) and `ClearModelReferences` (`config/config_lookup.go`). Covered by `TestModelMainStartupHealAndClearSkipSentinel`.
3. **Slash router colon-only parsing vs space-only `/orchestrate manage`**:
   - `core.CommandRouter` / `splitColonHead` splits `:` tokens; space-before-colon splitting runs only when input already has a colon (`hasColon == true`). Consequently space-only `/orchestrate manage` and `/orchestrate list` do not resolve via slash parser (global contract pinned by `core/router_test.go` `TestRouterParseSpaceBeforeColonHead` and `core/commands/orchestrate_docs_syntax_test.go` for `"/orchestrate list"`).
   - Decision: do NOT change global `splitColonHead` (would break pinned router contract and other commands). `/orchestrate:manage` and `/orchestrator:manage` resolve end-to-end through `router.Parse` → `parseOrchestrateInput` → `Run`; `Run(ctx, []string{"manage"})` and `parseOrchestrateInput([]string{"manage"})` also work directly. `usage` and `orchestrate.long.md` document `/orchestrate:manage` as the canonical slash form and explicitly note the space-only slash caveat. Covered by `TestB7OrchestrateAliasesAndManageParsing`.
4. **Filmstrip harness input binding and title normalization**:
   - `uiScenario` leaves `subs.inputEditor` nil, so production `ShowInputFunc` (`requestMainInputWithCancel`) calling `subs.getInput()` found no editor to title. Set `subs.inputEditor = sc.editor` in `setupDirectFlowUIScenario` test harness.
   - `Editor.SetTitle("Objective:")` normalizes to `"Objective"` (renders as titled border `┠ Objective ┠`). Assertions check `inp.Title() == "Objective"` and frame contains `Objective`.
5. **Filmstrip-discovered UI bug: management menu rows deletable via `-`**:
   - Initial `showManageMenu` items had `PreserveOrder: true` but omitted `NonDeletable: true`. Real terminal filmstrip showed footer `↑↓ nav  /  type filter  /  enter  /  esc  /  + add / - delete` on an action-only menu; pressing `-` would emit `__delete__<action>` into `onManageMenuSelected` → `runManageAction` unknown action error.
   - Fix: set `NonDeletable: true` on all 9 `showManageMenu` rows. Verified in filmstrip: footer is now `↑↓ nav  /  type filter  /  enter  /  esc`.
   - Also added `assertManageMenuScreenOrder` on `mgmtFrame.Visible` (screen lines top-to-bottom) because `Filmstrip.Render()` prints `Diff.AddedLines` sorted lexically (`sortStableLines` in `tui/filmstrip.go`), which is not screen order. Screen-order assertion verifies `Orchestrate manage:` → `› new` → `templates` → `roles` → `request role (entry_role)` → `resume` → `list` → `delete` → `browser` on real composited terminal lines.
6. **Unused dead code from replacement helpers (`staticcheck` U1000)**:
   - `selectModelPageFullCallback` (replaced by `pickRoleModel` with `main` option) and `showMenu` (replaced by direct flow) were removed. `staticcheck ./...` now exits 0.
7. **Complexity budget refactors (Rule 6)**:
   - `OrchestrateCommand.Run` split into `runSubcommand`; `showManageMenu` callback split into `onManageMenuSelected` / `runManageAction` with declarative `manageConfigOpeners`; `validateOrchestrateTemplateStructure` uses `hasTemplateRoleNamed`.
   - New B7 test suites decomposed into focused tests and small assertion/driver helpers; pre-existing tests extended by B7 were refactored back to or below baseline complexity (`TestOrchestrateCompletionEditor_RealTerminalBuffer` and `TestConfigMenu_AtomicModelAndThinkingSelectionRules` are now completely under budgets and no longer appear in `gocognit`/`gocyclo`; `TestConfigMenu_TemplatesListNonDeletableAndHotkeySentinels` also no longer appears; `TestOrchestrateTemplateCompletions` reduced from baseline 73 cognitive / 35 cyclo to 53 cognitive / 23 cyclo; `TestTemplatePickerItemsOrderingDefaultLegacyAndNew` reduced to under budgets from baseline cyclo 14).

## 4. Tests added and updated

New test files:
- `config/orchestrator_builtin_test.go`: `TestModelMainValidation`, `TestModelMainProviderAndCatalogGuards`, `TestModelMainStartupHealAndClearSkipSentinel`, `TestBuiltinOrchestratorTemplateShape`, `TestEffectiveOrchestratorTemplatesCloneAndOverride`, `TestEntryRoleCloneAndMerge`, `TestEntryRoleValidation`, `TestResolveEntryRoleCases`.
- `core/commands/orchestrate_direct_flow_b7_test.go`: `TestB7ResolveBuiltInDefaultMainModel`, `TestB7TemplateEntryRolePrecedenceAndExplicitProvider`, `TestB7EntryRoleInheritanceAndEmptyActiveModelError`, `TestB7OrchestrateAliasesAndManageParsing`, `TestB7BareOrchestratorAliasDirectFlowStartsRunOnMainModel`, `TestB7TypedTemplateDefaultAndBareNonInteractiveUsage`, `TestB7ManageMenuOptionsAndEntryRolePage` (incl. `NonDeletable` + `PreserveOrder` assertions), `TestB7ManageConfigSubpagesEscReturnToManage`, `TestB7BuiltInDefaultOverrideLifecycle`, `TestB7GlobalRolesWizardAndDetailPromptThinking`.
- `core/orchestrator/runtime_entry_role_test.go`: `TestRuntime_CustomEntryRoleCoordinatorTopologyAndRoster`, `TestRuntime_CustomEntryRoleRunsLoopAndReceivesSteering` (runs real `Runtime.Run` with `entry_role: "Lead"` → `lead`, verifies loop execution and live `SteerOrchestrator` delivery to `lead`).
- `internal/app/orchestrator_adapter_entry_role_test.go`: `TestRuntimeAgentFactory_CustomEntryRolePromptsAndDelegateRoles`, `TestRuntimeAgentFactory_CustomEntryRoleHandleToolsAndRelease` (verifies `delegate`/`rework`/`ask_user` only on coordinator handle, `delegateRoles` excludes coordinator, release paths).
- `internal/app/orchestrate_direct_flow_filmstrip_test.go`: `TestOrchestrateDirectFlow_Filmstrip` at widths 80 and 153 driving real `tui.Selector` overlays via `SendKey(KeyEnter)` + deterministic pump, real `tui.Editor` typing via `HandleInput` + `makeSubmitHandler`, verifying real terminal `AgentFrame` and built runtime `config.OrchestratorConfig`.

Existing tests updated to new intended contracts (all pass):
`config_orchestrator_templates_delete_test.go`, `orchestrate_template_picker_delete_test.go`, `config_orchestrator_templates_test.go`, `config_orchestrator_templates_more_test.go`, `orchestrate_completion_editor_test.go`, `orchestrate_template_input_test.go`, `orchestrate_template_picker_flow_test.go`, `orchestrate_template_test.go`, `orchestrator_template_overlay_test.go`, `orchestrator_template_shared_test.go`, `config_models.go` (removed unused `selectModelPageFullCallback`).

## 5. Validation evidence

### 5.1 Test suites (each run in its own shell invocation)

- B7 plan validation command + `./tui`:
  `go test -count=1 -race -timeout 150s ./config ./core/orchestrator ./core/commands ./internal/app ./tui`
  Result: PASS —
  - `github.com/pijalu/goa/config` `ok` (9.693s)
  - `github.com/pijalu/goa/core/orchestrator` `ok` (3.895s)
  - `github.com/pijalu/goa/core/commands` `ok` (9.656s)
  - `github.com/pijalu/goa/internal/app` `ok` (64.777s)
  - `github.com/pijalu/goa/tui` `ok` (14.863s)
- Coverage run (`go test -count=1 -race -cover -timeout 150s ./config ./core/orchestrator ./core/commands ./internal/app ./tui`):
  - `config` 85.9% (config target ≥85% met)
  - `core/orchestrator` 84.5%
  - `core/commands` 69.5%
  - `internal/app` 69.0%
  - `tui` 79.7% (TUI target ≥70% met)

### 5.2 Terminal filmstrip validation (Rule 5)

Command: `go test -count=1 -race -timeout 150s -v -run 'TestOrchestrateDirectFlow_Filmstrip' ./internal/app`
Result: PASS (`width=80` 0.08s, `width=153` 0.10s).

Stages captured on real composited `AgentFrame` at both 80 and 153 columns:
1. `before-orchestrate`: normal chat with `"Let's run a structured orchestration"`.
2. `template-picker` (bare `cmd.Run(ctx, nil)`):
   - Overlay titled `Orchestration template:`, preselected `› ✓ default (built-in)` with description `hub; executor  main  ; orchestrator  main  ; reviewer  main`, user template `review`, `Legacy roles / active model`, `+ New template`.
   - Does NOT contain `Orchestrate manage:` (proves bare `/orchestrate` goes direct, not to management menu).
3. `objective-prompt` (after `SendKey(KeyEnter)` on picker):
   - Selector closed; main editor titled `Objective`, rendered border line `─…┨ Objective ┠─…` spanning full terminal width; `app.pendingInput` non-nil.
4. `run-started` (typed `"Add rate limiting to auth endpoints"` into editor via `HandleInput`, then `HandleInput(KeyEnter)` through real submit handler):
   - Chat frame contains `│ Started orchestration [hub] <name>: Add rate limiting to auth endpoints │` inside box borders.
   - Built runtime received `Defaults.Topology == "hub"`, `Defaults.EntryRole == "orchestrator"`, roles `orchestrator`/`executor`/`reviewer` all resolved to `Model="m-main", Provider="p1"`.
   - Session `ActiveModel`/`ActiveProvider` unchanged (`m-main`/`p1`); built-in `default` did NOT leak into `subs.cfg.Orchestrator.Templates`.
5. `manage-menu` (`cmd.Run(ctx, []string{"manage"})`):
   - Real screen order verified via `mgmtFrame.Visible` (`assertManageMenuScreenOrder` PASS).
   - Footer on manage menu is `↑↓ nav  /  type filter  /  enter  /  esc` (no `+ add / - delete` after `NonDeletable` fix).
   - `Esc` (`SendKey(KeyEscape)`) closes selector overlay (`ActiveSelector() == nil`).

Note on reading `film.Render()`: `tui/filmstrip.go` `diffFrames` sorts `Diff.AddedLines` alphabetically via `sortStableLines`, so the `+` diff listing is alphabetical by design, whereas actual on-screen order is verified directly against `AgentFrame.Visible`.

## 6. Quality gates (run separately, never chained)

Each command was run in its own separate `bash` call with no `;` or `&&`:

| Gate | Result |
|---|---|
| `go vet ./...` | PASS (exit 0, no output) |
| `staticcheck ./...` (`/opt/homebrew/bin/staticcheck`) | PASS (exit 0, no output) |
| `gocognit -over 15 .` | Non-zero exit solely for pre-existing warnings listed below; ZERO new B7 production or test functions exceed budget |
| `gocyclo -over 12 .` | Non-zero exit solely for pre-existing warnings listed below; ZERO new B7 production or test functions exceed budget |
| `go test -count=1 -race -cover -timeout 150s ...` (touched packages) | PASS (see 5.1) |

### 6.1 Complexity notes on changed files

- All new B7 production functions (config built-in/effective/resolve-entry-role helpers, `Runtime.coordinatorRole`, adapter `coordinatorRole`/`delegateRoles`, `OrchestrateCommand.Run`/`runSubcommand`/`showManageMenu`/`onManageMenuSelected`/`runManageAction`/`openManageConfigPage`, `pickRoleModel`/`resolveConfiguredModel`/`promptNewRoleInstructions`/`openOrchestratorEntryRole`/`pickGlobalRoleModel`/`addOrchestratorRole`/`promptGlobalRolePrompt`/`openRoleDetail`, template editor `pickEntryRoleField`, resolution `resolveTemplateMainModelRoles`/`hasTemplateRoleNamed`) are within budget.
- `config/validateRoles` (`config/config_validate.go:670`): baseline cognitive 16, cyclo ≤12; after adding `&& role.Model != ModelMain` cognitive is 17, cyclo ≤12. **Config package budget is ≤20 cognitive / ≤12 cyclo**, so `validateRoles` is within its package budget (and cyclo unchanged). Recorded explicitly here for transparency.
- Pre-existing unrelated production warnings (identical scores at baseline `535e321` and current HEAD):
  - `internal/app/doctor_cli.go:39` `runDoctorConsole` — cognitive 22, cyclo 15 (budget 15/12; untouched by B7).
  - `core/orchestrator/runtime_loop.go:17` `(*Runtime).runOrchestratorLoop` — cognitive 18, cyclo ≤12 (untouched function by B7).
  - `internal/app/events_control.go:173` `(*App).handleChatEvent` — cyclo 13, cognitive ≤15 (untouched by B7).

### 6.2 Pre-existing test warnings (baseline at `535e321` → current)

All remaining `gocognit -over 15 .` / `gocyclo -over 12 .` findings are test functions that already exceeded limits at baseline `535e321` (measured via `git archive 535e321` extracted to `/tmp/goa-b7-base`, removed after comparison). Scores below are `cognitive / cyclo` (`–` means under threshold and not printed):

| File / function | Baseline | Current | Note |
|---|---|---|---|
| `core/orchestrator/cancellation_test.go` `TestRuntimeCancel_OutcomesReportCancelledNotCrashed` | 62 / 23 | 62 / 23 | unchanged |
| `core/commands/config_orchestrator_templates_more_test.go` `TestTemplateCRUDPersistsYAMLAndHonorsHigherLayerOverrides` | 53 / 28 | 53 / 28 | unchanged body |
| `core/commands/orchestrate_template_input_test.go` `TestOrchestrateTemplateCompletions` | 73 / 35 | 53 / 23 | improved by B7 helper extraction |
| `core/commands/orchestrate_template_test.go` `TestOrchestrateCommandInteractiveTemplatePicker` | 48 / 28 | 48 / 29 | pre-existing over-budget; +1 cyclo from updated item-count assertion |
| `core/commands/orchestrator_template_store_test.go` `TestSaveOrchestratorTemplateDraftSingleWriteAndValidation` | 48 / 25 | 48 / 25 | unchanged |
| `core/orchestrator/hub_workflow_contract_test.go` `TestHubWorkflow_DelegateReviewReworkSynthesize` | 41 / 32 | 41 / 32 | unchanged |
| `core/commands/orchestrate_template_test.go` `TestResolveOrchestrateDefaultAndSelectionRules` | 39 / 24 | 39 / 24 | unchanged |
| `core/commands/orchestrator_template_store_test.go` `TestDeleteAndDefaultOrchestratorTemplatesAtomicSaves` | 39 / 23 | 39 / 23 | unchanged |
| `core/commands/orchestrate_template_test.go` `TestOrchestrateCommandNewRunsWithTemplatesViaRun` | 38 / 14 | 38 / 14 | unchanged |
| `internal/app/orchestrator_browser_filmstrip_test.go` `assertOverlayFrameBox` | 37 / 34 | 37 / 34 | unchanged |
| `core/commands/orchestrate_template_test.go` `TestResolveOrchestrateLegacyAndActiveModelCompatibility` | 33 / 18 | 33 / 18 | unchanged |
| `internal/app/orchestrator_wire_prompt_test.go` `TestWirePrompt_OrchestratorAndRolePrompts` | 32 / 25 | 32 / 25 | unchanged |
| `core/orchestrator/run_provenance_test.go` `TestReplaySnapshot_MalformedSnapshotDataFailsExplicitly` | 30 / 15 | 30 / 15 | unchanged |
| `internal/app/orchestrator_browser_filmstrip_test.go` `TestOrchestratorBrowserOverlayFilmstrip` | 28 / – | 28 / – | unchanged |
| `internal/app/config_repair_test.go` `TestLoadConfigDiagnosticConsoleRouting` | 28 / 13 | 28 / 13 | unchanged |
| `tui/orchestrator/browser_test.go` `TestBrowser_ExactBoxGeometryWidthsAndStates` | 28 / – | 28 / – | unchanged |
| `tui/orchestrate_completion_filmstrip_test.go` `TestB1_OrchestrateTemplateCompletionFilmstrip` | 28 / 14 | 28 / 14 | unchanged |
| `tui/orchestrator/browser_test.go` `assertBrowserBoxGeometry` | 27 / 20 | 27 / 20 | unchanged |
| `core/commands/config_orchestrator_templates_test.go` `TestConfigMenu_EditTemplateIsolationCancelSaveAndImmutableID` | 27 / 30 | 27 / 30 | unchanged |
| `core/commands/orchestrate_template_picker_flow_test.go` `TestOrchestratePickerPlusNewTemplateFullFlowPreselectsAndWaitsForRun` | 27 / 30 | 27 / 30 | unchanged |
| `core/router_test.go` `TestRouterParseSpaceBeforeColonHead` | 26 / – | 26 / – | unchanged |
| `core/orchestrator/run_provenance_test.go` `TestRuntime_PersistsResolvedSnapshotBeforeAgentsExecute` | 26 / 17 | 26 / 17 | unchanged |
| `core/commands/orchestrate_template_picker_flow_test.go` `TestOrchestratePickerNewTemplateCancelPathsCreateNeitherTemplateNorRun` | 25 / 13 | 25 / 13 | unchanged |
| `core/commands/orchestrate_template_picker_flow_test.go` `TestOrchestratePickerWithEmptyCatalogEndToEnd` | 24 / 16 | 24 / 16 | unchanged |
| `internal/app/orchestrate_snapshot_resume_test.go` `TestOrchestratorAdapter_RestoredSnapshotBindingsReachPoolAndHandles` | 24 / 26 | 24 / 26 | unchanged |
| `core/commands/orchestrate_template_picker_delete_test.go` `TestOrchestratePickerDeleteSentinelsScripted` | 22 / 23 | 22 / 23 | unchanged |
| `internal/app/orchestrate_snapshot_resume_test.go` `TestOrchestrate_NewRunPersistsTemplateProvenanceAndResolvedConfig` | 20 / 23 | 20 / 23 | unchanged |
| `internal/app/orchestrate_snapshot_resume_test.go` `TestOrchestrate_ResumeMalformedSnapshotFailsBothPathsWithoutBuilding` | 20 / – | 20 / – | unchanged |
| `core/commands/orchestrator_template_shared_test.go` `TestSharedTemplateWizardUsedByConfigAndOrchestrate` | 18 / 20 | 18 / 20 | returned to exact baseline via helper |
| `core/commands/config_orchestrator_templates_test.go` `TestConfigMenu_CreateTemplateViaSharedEditorDraftThenSave` | 18 / 24 | 18 / 24 | unchanged body |
| `config/orchestrator_template_test.go` `TestOrchestratorTemplateValidationPaths` | 17 / – | 17 / – | unchanged |
| `core/commands/orchestrate_template_picker_delete_test.go` `TestOrchestratePickerRealSelectorKeysAddAndDelete` | 17 / 17 | 17 / 17 | unchanged |
| `core/orchestrator/role_case_test.go` `TestRuntime_HubWithCapitalizedRolesRunsHubLoop` | 17 / – | 17 / – | unchanged |
| `core/commands/orchestrate_template_test.go` `TestResolveOrchestrateTemplateBindingsGlobalsAndIsolation` | 17 / 17 | 17 / 17 | unchanged |
| `config/orchestrator_template_test.go` `TestValidateOrchestratorTemplateBindingsForUse` | 16 / – | 16 / – | unchanged |
| `core/commands/config_orchestrator_templates_more_test.go` `TestConfigMenu_DefaultSetClearAndDeleteConfirmationFlows` | 16 / 17 | 16 / 17 | unchanged |
| `core/commands/orchestrate_template_input_test.go` `TestOrchestrateRouterAliasAndColonTemplateForms` | 16 / – | 16 / – | unchanged |
| `core/commands/orchestrate_router_parse_test.go` `TestOrchestrateTemplateFormsThroughCommandRouter` | 16 / – | 16 / – | unchanged |
| `internal/agentic/agent_sessionid_test.go` `TestAgentStreamStampsSessionIDFallback` | – / 15 | – / 15 | unchanged |
| `core/orchestrator/run_provenance_test.go` `TestReplaySnapshot_OldLogsFallBackSafely` | – / 15 | – / 15 | unchanged |
| `internal/app/orchestrate_snapshot_resume_test.go` `assertResumedMatchesOriginal` | – / 14 | – / 14 | unchanged |
| `core/orchestrator/run_provenance_test.go` `TestRuntime_ResumeRestoresSnapshotOntoPrebuiltRuntime` | – / 14 | – / 14 | unchanged |
| `multiagent/agent_pool_idle_summarize_test.go` `TestAgentPool_EphemeralIdleSummarizeOverrideRunsAfterIdle` | – / 13 | – / 13 | unchanged |

Now fully within budgets (removed from `gocognit`/`gocyclo` lists by B7 refactor): `TestOrchestrateCompletionEditor_RealTerminalBuffer` (baseline 46/27), `TestConfigMenu_AtomicModelAndThinkingSelectionRules` (baseline 57/29), `TestConfigMenu_TemplatesListNonDeletableAndHotkeySentinels` (baseline 30/25), `TestTemplatePickerItemsOrderingDefaultLegacyAndNew` (baseline cyclo 14).

## 7. Branch and repository hygiene

- All work on `feat/orchestration-overhaul` only.
- `internal/agentic/provider/models/api.json` untouched and clean.
- `~/.goa/config.yaml` and `.goa/backups/` untouched.
- `/tmp/goa-b7-base` baseline extraction cleaned up (`rm -r`).
