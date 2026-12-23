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

## F1 — Role prompt presets targeted on actual role (orchestration / reviewer / executor)

### Observed behavior
Creating a role in orchestration (`/orchestrate:manage` → `roles` → `— add role —` or `/config → Orchestrator → Roles`, and template role add/edit) prompts for the prompt via single-line `ShowInput` prefilled with a short generic paragraph (`defaultRolePromptDraft`), with no prepopulated preset list and no reuse of the richer current prompts (built-in default role prompts, `coding-posture` mode, `reviewer` mode). Global `Orchestrator roles:` list also ignores `-`/`e` selector hotkeys (`__delete__*` emitted by `-` is mistaken for a role name and opens a non-existent role detail).

### Expected behavior
- Prompt step opens a prepopulated selector list with `orchestration`, `reviewer`, `executor` presets, plus `Keep current prompt` (when non-empty), `Custom prompt…`, and `(no extra prompt)`.
- Presets target the actual role being edited/created (preselected preset matching role name/aliases; prompt body rendered with `{{.Role}}` = actual role name) and reuse elements of current prompts:
  - `orchestration`: built-in default orchestrator prompt + coordinator ownership/workflow stages from `hub_orchestrator.md` context.
  - `reviewer`: built-in default reviewer prompt + `reviewer` mode checklist (`prompts/mode/reviewer/definition.md`); recommends read-only `allowed_tools` on new roles.
  - `executor`: built-in default executor prompt + adapted `coding-posture` mode body (`prompts/mode/coding-posture/definition.md`, `Priority:` through Modes, rendered under a Coding posture section).
- Prompt text lives in embedded Markdown (`prompts/orchestrate/preset_orchestrator.md`, `preset_reviewer.md`, `preset_executor.md`), loaded via `prompts.LoadOrchestratePrompt` (supports `prompts.dir` user overrides); coding-posture/reviewer mode bodies loaded via exported `prompts.LoadModeBody` (no prompt prose hardcoded in Go).
- Used by global role add wizard, global role detail `prompt` row, and template role add/edit `prompt` flow.
- Global roles list uses standard list hotkeys: `+`/`__add__` adds, `-`/`__delete__<name>` confirms removal and returns to list (action rows `NonDeletable: true`), `e`/`__edit__<name>` or Enter edits role detail; global role detail Model+Provider row becomes one atomic model/provider picker (`pickRoleModelOption`) instead of two free-text inputs.

### Plan & test approach
- Add `prompts.LoadModeBody` + tests; add 3 embedded preset `.md` files; add `core/commands/orchestrator_role_presets.go` (`RenderRolePromptPreset`, `pickRolePromptPreset`, `defaultPresetKeyForRole`) with unit tests asserting:
  - executor preset contains coding-posture `Core loop` and `Never weaken/skip/hard-code tests` text and built-in executor prompt fragment;
  - reviewer preset contains review checklist and built-in reviewer prompt fragment;
  - orchestration preset contains delegation/review ownership and role name substitution for custom role names (`{{.Role}}` → target role);
  - preset picker preselects matching preset for `executor`/`reviewer`/`orchestrator` and renders `Keep current`/`Custom` paths, cancel atomicity.
- Wire global role add/edit/list + template role prompt editor to shared preset picker; keep add atomic on draft/pending role (cancel at any step writes nothing).

### Validation
- `go test -race` on `prompts`, `config`, `core/commands`; filmstrip test in `internal/app` driving real TUI selector + editor keys and checking `TermEmulator` screen rows and `AgentFrame.Visible` order (presets listed `orchestration` → `reviewer` → `executor`, selected preset persisted).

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

## F4 — Template creation: roles first via known-role dropdown + list add/remove

### Observed behavior
Creating a template goes `Template ID:` → `Topology` → hub with inline `Role: <name>` rows and `+ Add role`. `+ Add role` opens free-text `ShowInput("Role name:")` with no dropdown of known roles or preview of associated prompts, and roles are not managed in a dedicated list with add/remove hotkeys.

### Expected behavior
- New template create flow order: `Template ID:` (free-form per F2) → **Roles list first** (`Template roles (<id>):`) → `Topology` → template settings hub → `Save template`. Existing template edit opens hub with a `Roles` row (`Value: "roles"`) summarizing count and opening the same roles list.
- Roles list selector uses standard list mechanics:
  - Role rows: `Value: "role:<name>"`, `Editable: true` (`e edit` hint and hotkey), deletable (`-` / Delete emits `__delete__role:<name>`), description shows model/provider, thinking, prompt summary; `PreserveOrder: true`.
  - Action rows: `+ Add role` (`Value: "__add__"`, `NonDeletable: true` so `+` hotkey and Enter on row both add), `Continue` / `Done` (`:done`, `NonDeletable: true`). Footer shows `+ add / - delete` and `e edit`.
  - `-` / `__delete__` removes role from draft immediately (reversible via wizard Cancel, zero persistence until Save), reopens list highlighting a neighbor, clears `draft.EntryRole` if it pointed at removed role. Esc returns to `back` (`finish(false)` in create step before topology, `showHub` when opened from hub).
- `+` / `__add__` opens **known-role dropdown** (`SelectOption`, not text input) proposing:
  - Built-in known roles not yet in draft: `orchestrator`, `reviewer`, `executor` — each row shows its associated preset prompt summary in Description and full prompt in `SearchLabel`.
  - User's configured global roles (`orchestrator.roles`) not yet in draft (`Value: ":global:<name>"`, showing configured model + prompt summary in Description; prefills model, provider, thinking, prompt, tools from global role).
  - `Custom role name…` (`Value: ":custom"`) → `ShowInput("Role name:")` for arbitrary valid unique role name.
- After choosing from dropdown: model picker (preselected, `main` default for built-in known roles) → thinking picker (preselected) → F1 prompt preset selector preloaded with the role's associated prompt (preselected preset or `Keep current prompt` for global role prompt) → adds role to draft and returns to roles list highlighting the new role. Cancel at any add sub-step returns to roles list without partial role.
- Per-role editor `Back` returns to roles list when opened from roles list (or hub for legacy direct callers); Remove role from role editor removes from draft and returns to roles list.

### Plan & test approach
- New `core/commands/orchestrator_template_role_list.go` for list items, role-list page, and known-role dropdown; refactor `orchestrator_template_role_editor.go` to callback-only sub-steps with explicit return closures (`onCancel` / `back`) so `overlayStackUI` never stacks overlays or leaves inputs behind selectors.
- Update existing template editor tests (`config_orchestrator_templates_*`, `orchestrate_template_picker_flow_test.go`, `orchestrator_template_shared_test.go`, `orchestrator_template_overlay_test.go`, `orchestrate_direct_flow_b7_test.go`) to drive the new flow while preserving and strengthening every invariant they check (draft isolation, zero writes before Save, single write on Save, atomic model validation, thinking vocabulary, cancel at every sub-step adds nothing, single overlay on stack, shared wizard parity between `/config` and `/orchestrate` picker).
- Add new unit tests for: create order (ID → roles list → topology → hub), known-role dropdown contents (presets with associated prompts + global roles + custom; already-added roles omitted from presets), dropdown add prefills associated prompt, `-` / `__delete__` removes from list and keeps list open across multiple add/remove cycles (`+` add → `-` remove → `+` add → `-` remove), `-` on action rows impossible (`NonDeletable`), entry_role cleanup on delete.

### Validation
- `go test -race` on `core/commands` and `internal/app`; filmstrip test in `internal/app` typing `My orchestrator` into real editor prompt, pressing `+` key on real `Selector`, choosing `executor` then `reviewer` from dropdown via keys, pressing `-` to remove and re-adding, completing wizard Save, and verifying persisted template plus `TermEmulator`/`AgentFrame.Visible` screen rows.
