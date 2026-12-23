# Closed — F1: Role prompt presets targeted on actual role (orchestration / reviewer / executor)

- **Closed**: 2026-12-23
- **Branch**: `feat/orchestration-overhaul`
- **Fix commit**: `0b3b280` — `feat(orchestrator): role prompt presets with coding-posture/reviewer reuse and role list hotkeys (F1)`
- **Status**: Closed, tested, archived.

## Verbatim plan from bugs.md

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

## Implementation and closure record

### What shipped
- `prompts.LoadModeBody(major)` exported in `prompts/mode.go` (embedded-only body load; tested in `prompts/mode_body_test.go`).
- Embedded Markdown templates `prompts/orchestrate/preset_orchestrator.md`, `preset_reviewer.md`, `preset_executor.md` (loadable via `prompts.LoadOrchestratePrompt`, so `prompts.dir` user overrides work; tested for override and malformed-template fallback).
- `core/commands/orchestrator_role_presets.go`: `RenderRolePromptPreset` substitutes actual role name (`{{.Role}}`), reuses `BuiltinOrchestratorTemplate` role prompts, `coding-posture` `Priority:`..Modes section (executor) and `reviewer` `When reviewing:` checklist (reviewer). `pickRolePromptPreset` renders `orchestration` / `reviewer` / `executor` preset items in that exact order, preselecting the role's matching preset (or current matching preset / `:current`), plus `Keep current prompt` (when non-empty), `Custom prompt…`, and `(no extra prompt)`.
- `core/commands/orchestrator_model_picker.go`: shared `(*configMenu).pickRoleModelCallback` (atomic model+provider with `main (same as default — active session model)` first and `__other__` flow; all rows `NonDeletable`) and `resolveCatalogRoleModel` (never upserts models). Used by both global and template role editors.
- Global roles (`core/commands/config_orchestrator.go`) and template role draft prompt editor (`core/commands/orchestrator_template_role_editor.go`) use `pickRolePromptPreset`. New roles applying a reviewer preset get reviewer read-only suggested `allowed_tools`.

### Issues found during implementation/testing and fixed
1. **Global roles list `-`/`e` sentinels leaked into role IDs** (product bug found while tracing): pressing `-` emitted `__delete__<name>` which fell through to `m.openRoleDetail(v)` for a non-existent name. Fixed with `onOrchestratorRolesSelected` handling `__delete__`, `__edit__`, `__add__`, and `NonDeletable: true` on the add row.
2. **Role detail Escape skipped the roles list** (product bug): `openOrchestratorRoles` called `m.openRoleDetail(v)` without pushing history. Fixed by routing entry via `m.open(...)` and verifying Esc returns from detail → `Orchestrator roles:` → `Orchestrator settings:`.
3. **Free-text Provider + Model inputs on global role detail** allowed model/provider drift and bypassed catalog validation. Replaced with one atomic `Model & provider` picker row (`pickGlobalRoleModelField`).
4. **Test-setup issue (not product code)**: initial `TestGlobalRolesList_HotkeysPresetAddAndModelEdit` opened roles via `m.open` with empty `m.history` so Esc closed the menu (`m.current = nil`, leaving `sr.title` at last recorded selector). Updated test to enter through `Orchestrator settings:` (`m.openOrchestrator` → `roles`) and assert `Orchestrator settings:` on final Esc.
5. **Filmstrip assertion helper matched title text**: `Role prompt (executor):` contains `"executor"` on title line before label rows. Tightened screen-order helper to match label column (`label + "  "`). Real terminal ANSI rows were verified in failure output before fix.

### Test and quality-gate results (executed)
- `go test -count=1 -race -cover -timeout 120s ./prompts ./core/commands` → PASS (`prompts` coverage 56.9%, `core/commands` 69.9%).
- `go test -count=1 -race -timeout 90s -run 'TestOrchestrateRolePromptPreset_Filmstrip' -v ./internal/app` → PASS (`width=100`, `width=153`):
  - Real TUI key events: `+` on roles list opens `Role name` main input (no overlay left capturing keys), editor typing submits name, model `main` and thinking `high` selected via Down/Enter keys, preset selector preselects `executor`, Enter saves preset prompt (contains coding-posture `Core loop`), `subs.loader.Load()` confirms prompt persisted in temp home config, Esc returns to roles list, `-` on `executor` opens `Remove role executor?` confirm, `yes` deletes role.
- Screen excerpts (100 columns, `TermEmulator` replay of raw terminal ANSI bytes):
  ```text
  Role prompt (executor):
  ────────────────────────────────────────────────────────────────────────────────────────────────────────
  search> 
  ────────────────────────────────────────────────────────────────────────────────────────────────────────
    orchestration  Coordinator — intake/plan ownership, delegate implementation, route review, bounded rework (reuses def…
    reviewer  Read-only review — severity/file-line checklist + verdict mapping (reuses default reviewer prompt and revie…
  › ✓ executor  Implementation — scoped coding, verification, adapted coding posture (reuses default executor prompt and …
    Custom prompt…                                         edit prompt text directly (starts from current or preset draft)
    (no extra prompt)                                     clear inline prompt; use built-in role focus and workflow prompt
  ────────────────────────────────────────────────────────────────────────────────────────────────────────
    ↑↓ nav  /  type filter  /  enter  /  esc
  ```
- Quality checks (each run in its own tool call):
  - `go vet ./prompts ./core/commands ./internal/app` → exit 0.
  - `/opt/homebrew/bin/staticcheck ./core/commands ./prompts` → exit 0.
  - `gocognit -over 15` on `orchestrator_role_presets.go`, `orchestrator_model_picker.go`, `config_orchestrator.go`, `orchestrator_template_role_editor.go` → no functions over 15.
  - `gocyclo -over 12` on same four files → no functions over 12 (zero pre-existing warnings in these files).
