# F3 — Default template `customized` model wizard (Archived 2026-12-23)

## Verbatim item from `bugs.md`

## F3 — Default template `customized` model wizard (same as default / provider / model / level, save)

### Observed behavior
`Default template:` (`openOrchestratorDefaultTemplate`) only picks an existing template ID or `(none)` for `default_template`; it cannot configure model/provider/thinking level for the default roles. Built-in `default` binds every role to `main` with no guided way to customize and save those bindings.

### Expected behavior
- `Default template:` selector adds a `customized` row (`Value: ":customized"`, Label `customized`) alongside sorted template IDs (still set `default_template` directly in one write as before) and `(none)` (`:clear`).
- Selecting `customized` launches a wizard over the effective current default template (or built-in `default` when unset):
  1. Bindings hub `Customize models (<baseID>):` lists each role with its pending `provider/model · thinking` binding (initially from base template; built-in roles start on `main`), plus `same as default for all roles` (`:all_main` sets every role `model: main`, clears provider override so provider resolves from active model), `Review & save…` (`:review`), `Cancel` (`:cancel`).
  2. Selecting a role walks atomic model+provider picker (`main (same as default — active session model)` first, then configured catalog models, then `— other model —` provider→model) → thinking level picker (`(inherit)` or `off..xhigh`) → returns to bindings hub showing updated row. Cancel at a sub-step returns to hub without mutating that role.
  3. Review & save page shows per-role binding summary (multiline title) and offers: save as `<baseID>` user override and set as `default_template` (for base `default`, writes `orchestrator.templates["default"]` and `default_template: "default"`), save as new free-form template and set as default, save as new free-form template only (keep current `default_template`), back to bindings, or cancel (zero writes).
- All saves go through `saveOrchestratorTemplateDraft` (one validated candidate write, `ctx.Config` updated only on success, higher-layer override warning preserved). Active session model/provider never mutated.

### Plan & test approach
- New `core/commands/orchestrator_default_models_wizard.go` built on small `*templateEditor` reuse for `pickRoleModel` and `saveOrchestratorTemplateDraft`; add `same as default` wording to `main` model option label while keeping value `config.ModelMain`.
- Tests: selecting existing ID in `Default template:` still writes once (`DefaultTemplate` set); `(none)` clears; `:customized` opens wizard, `same as default` bulk resets bindings, per-role model `m2`/`p2` + thinking `high` mutates draft only (zero writes before save), review summary shows exact bindings, all 3 save variants persist correctly with 1 write, new-ID validation rejects duplicate/invalid free-form ID without writing, cancel at each step writes 0 and leaves config untouched, active model/provider unchanged.

### Validation
- `go test -race` on `core/commands`; filmstrip test in `internal/app` driving `Default template:` → `customized` → role model/level → review → save, verifying on-screen summary via `TermEmulator` and persisted `Templates`/`DefaultTemplate`.

---

## Closure record

- **Closed**: 2026-12-23 on `feat/orchestration-overhaul`
- **Fix commit**: `1b191c4` (`feat(orchestrator): Default template customized model wizard with review and save targets (F3)`)

### What shipped
- `Default template:` selector (`core/commands/config_orchestrator_templates.go`) adds `customized` (`Value: ":customized"`, `Label: "customized"`, `NonDeletable: true`, `PreserveOrder: true`) between sorted template IDs and `(none)` (`:clear`). Selecting an existing ID or `(none)` still writes once via `setDefaultOrchestratorTemplateByID` (unchanged behavior, verified by tests).
- Selecting `customized` opens `core/commands/orchestrator_default_models_wizard.go` over `oCfg.DefaultTemplate` when present in `EffectiveOrchestratorTemplates`, else built-in `default` (`config.BuiltinDefaultTemplateID`). Draft is cloned via `templateDraftFromExisting` so in-memory `ctx.Config` and active session model/provider stay untouched until explicit save.
  - Page 1 `Customize models (<baseID>):`: role rows (`role:<name>`, showing `provider/model · thinking` with `main` for `Model: main`), `same as default for all roles` (`:all_main` — sets `Model: main` and clears `Provider` on all draft roles), `Review & save…` (`:review`), `Cancel` (`:cancel`). Role edit uses shared `pickRoleModelCallback` (first row already labeled `main (same as default — active session model)` with `Value: config.ModelMain`, catalog models, `— other model —`) → thinking picker (`(inherit)` / `off..xhigh`) with draft role mutated only after both steps succeed.
  - Review page `Review & save models (<baseID>):` renders a multiline title listing `role: provider/model · thinking` per role and offers: save as `<baseID>` user override & set default (`:save_base`), save as new template & set default (`:save_new_default`), save as new template only (`:save_new_only`), Back to bindings (`:back`), Cancel (`:cancel`). All items `NonDeletable: true`, `PreserveOrder: true`.
  - New-template ID input validates via `config.ValidateOrchestratorTemplateID` plus duplicate rejection against `EffectiveOrchestratorTemplates` (so a "new" save never shadows an existing template or built-in `default`), re-prompts with `Invalid template ID: ...` flash on failure, returns to Review on Esc.
  - Persistence goes through `saveOrchestratorTemplateDraft` (one validated candidate write, `ctx.Config` replaced only after writer success, `TemplateDraft.DefaultMode` `templateDefaultSet` vs `templateDefaultKeep` controlling `default_template`). Save failure flashes `Cannot save template: ...` and stays on Review so user can retry. Higher-layer override is reported with a `higher-precedence` warning and effective cascade values restored (`writeCandidateOrchestrator`). On non-overridden save, returns cleanly to the parent page (`m.back()` when history non-empty, else `Default template:`); on wizard Cancel/Esc, returns to `Default template:` without touching `m.history` so Esc afterwards goes straight to `Orchestrator templates:`.

### Issues found during testing and fixed (Rules 2 & 3)
1. **Thinking picker accepted arbitrary emitted string**: initial `onRoleThinkingPicked` guard only rejected `!ok || v == ""`, so a scripted invalid value (`nonexistent-thinking` passed to the thinking picker in a unit test) would set an invalid `ThinkingLevel` into the draft. Hardened with `v != inheritClearValue && !internal.IsValidThinkingLevel(v)` guard so only `(inherit)` or valid thinking levels (`off..xhigh`) can commit. Also fixed test case 3 to exercise unknown-model rejection on the **model** picker (where `resolveCatalogRoleModel` rejects non-catalog models with a flash and no draft mutation) plus a separate invalid-thinking-emit check on the thinking picker.
2. **Fixture `ActiveModel` assumption in real cascade test**: `loadF3ProjectOverrideEnv` called `loader.Load()`, and seed home YAML had no `active_model` key, so `loaded.ActiveModel` was `""`. Test updated to set `loaded.ActiveModel = "session-m"` (simulating the live session model) and compare `ActiveModel`/`ActiveProvider` against captured pre-wizard values rather than assuming fixture values survived reload.
3. **Exact-option test expectation updated**: `config_orchestrator_templates_more_test.go` (`driveDefaultPickerSetZeta`) updated its exact `Default template:` option values slice to `["alpha", "default", "review", "zeta", ":customized", ":clear"]` — intentional F3 contract change, not a weakened assertion.
4. **Test-only complexity cleanup**: extracted `t.Run` closures in `TestF3_CustomizedWizardSaveNewVariants` into named case functions and split filmstrip `assertSourceAndSessionUntouchedAndDiskReload` so all F3 files pass `gocognit -over 12` and `gocyclo -over 12` with zero findings.

### Quality gates & tests (each run in its own unchained command)
- TDD red verified before implementation: `go test -count=1 -timeout 60s -run 'TestF3_' ./core/commands` failed on all 12 initial `TestF3_*` tests with `Default template:` lacking `:customized`.
- `go test -count=1 -race -cover -timeout 180s ./core/commands ./internal/app` → PASS (`core/commands` coverage 70.4%, `internal/app` coverage 69.1%).
- `go vet ./core/commands ./internal/app` → exit 0, no output.
- `/opt/homebrew/bin/staticcheck ./core/commands ./internal/app` → exit 0, no output.
- `gocognit -over 12` on `orchestrator_default_models_wizard.go`, `orchestrator_default_models_wizard_test.go`, `config_orchestrator_templates.go`, `orchestrate_default_models_wizard_filmstrip_test.go` → exit 0, zero findings.
- `gocyclo -over 12` on all F3 code/test files (including `config_orchestrator_templates_more_test.go`) → exit 0, zero findings.
- Tests: 13 new `TestF3_*` unit tests in `core/commands/orchestrator_default_models_wizard_test.go` (all run with `-race`) covering all save targets, 1-write semantics, invalid/duplicate ID rejection, higher-layer override warning with real `CascadeLoader`, cancel at every sub-step/page with 0 writes and unchanged config, active model/provider preservation, and single-overlay + main-input routing via `overlayStackUI`.
- Rule 5 filmstrip: `TestOrchestrateDefaultModelsCustomized_Filmstrip` (`internal/app/orchestrate_default_models_wizard_filmstrip_test.go`, widths 110 and 153) drives `/config` → Orchestrator → Templates → Default template → customized → `same as default for all roles` → per-role `m2` (`p2`) / `high` and `main` / `high` via real Down/Enter keys → multiline Review summary asserted on BOTH `AgentFrame.Visible` and `TermEmulator` replay of raw ANSI `sc.term.writes` → save as free-form `"My Default Models"` + set default via real main-editor input → asserts live `Templates`/`DefaultTemplate`, `loader.Load()` disk reload, unchanged source `review` template, and unchanged `ActiveModel`/`ActiveProvider`.

### Real `TermEmulator` consecutive screen excerpts (width 110, replayed from raw ANSI `sc.term.writes`)

`Default template:` picker with `customized` row:
```
Default template:
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
search>
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
  default                                                   use default as default for noninteractive new runs
› ✓ review                                                   use review as default for noninteractive new runs
  customized                   customize provider/model and thinking level for default template roles and save
  (none)                                                                                clear default_template
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
  ↑↓ nav  /  type filter  /  enter  /  esc
```

`Customize models (review):` bindings hub after bulk `same as default for all roles`, then worker set to `m2`/`high` and orchestrator set to `main`/`high`:
```
Customize models (review):
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
search>
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
› ✓ orchestrator                                                                                   main · high
  worker                                                                                          p2/m2 · high
  same as default for all roles                   set every role model to main (active session model) in draft
  Review & save…                                               review per-role bindings and choose how to save
  Cancel                                         discard binding changes and return to Default template picker
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
  ↑↓ nav  /  type filter  /  enter  /  esc
```

Review page multiline summary (`orchestrator: main · high` and `worker: p2/m2 · high` rendered on consecutive lines) and save targets:
```
Review & save models (review):
  orchestrator: main · high
  worker: p2/m2 · high
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
search>
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
› ✓ Save as review user override & set default  write orchestrator.templates["review"] and set default_templa…
  Save as new template & set default                     save under a new template ID and set default_template
  Save as new template only                        save under a new template ID, keep current default_template
  Back to bindings                                                   return to Customize models without saving
  Cancel                                                                 exit customized wizard without saving
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
  ↑↓ nav  /  type filter  /  enter  /  esc
```

After saving as new free-form template `"My Default Models"` and setting it as default:
```
Orchestrator templates:
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
search>
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
› My Default Models (default)                                                                  hub · 2 role(s)
  default (built-in)                                                                           hub · 3 role(s)
  review                                                                                       hub · 2 role(s)
  + New template                                                              create an orchestration template
  Default template                                                                           My Default Models
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
  ↑↓ nav  /  type filter  /  enter  /  esc  /  + add / - delete
```
