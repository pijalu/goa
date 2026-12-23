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
