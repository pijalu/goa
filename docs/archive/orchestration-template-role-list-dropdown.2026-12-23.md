# F4 — Template creation: roles first via known-role dropdown + list add/remove (Archived 2026-12-23)

## Verbatim item from `bugs.md`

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

---

## Closure record

- **Closed**: 2026-12-23 on `feat/orchestration-overhaul`
- **Fix commit**: `96068b6` (`feat(orchestrator): roles-first template creation with known-role dropdown and add/remove list (F4)`)

### What shipped
- `core/commands/orchestrator_template_role_list.go` implements the roles-first `Template roles (<id>):` list, the known-role dropdown (`SelectOption` with built-in `orchestrator` / `reviewer` / `executor` presets showing associated prompt summaries + full prompt in `SearchLabel`, configured global roles via `:global:<name>` prefilled from `orchestrator.roles`, and `Custom role name…` via `:custom`), and the model → thinking → prompt-preset sub-flow with draft-only mutation and explicit `back` / `next` closures.
- Create order is now `Template ID:` → roles list (`Continue`) → `Topology` → draft hub → `Save template`. Draft hub uses a single `Roles` summary row (`Value: "roles"`, description `N role(s): ...`) and no longer hosts inline role rows.
- List mechanics use `tui.Selector` natively: role rows `Editable: true` and deletable (`+ add / - delete` and `e edit` hints in footer), `__add__` and `:done` action rows `NonDeletable: true` with `PreserveOrder: true` on every row. `-` removes from draft immediately with neighbor highlight and `EntryRole` cleanup; `e` / Enter opens the role editor whose `Back` returns to the roles list.
- `orchestrator_template_role_editor.go` refactored to explicit `back` / `reopen` closures (`showRoleEditorWithBack`), removing the old free-text add-role prompts; dead `showRoleEditor` wrapper removed.
- Tests: 7 new `TestF4_*` unit tests in `core/commands/orchestrator_template_role_list_test.go`, updated existing editor/picker/overlay/B7/shared tests (preserving and strengthening draft isolation, 0 writes before Save, 1 write on Save, single-overlay invariant, cancel atomicity, and `/config` vs `/orchestrate` parity), and Rule-5 filmstrip `TestOrchestrateTemplateRolesFirst_Filmstrip` in `internal/app/orchestrate_role_list_filmstrip_test.go` (widths 110 and 153).

### Issues found during testing and fixed (Rules 2 & 3)
1. **Scripted thinking-picker cancel vs inherit**: passing `thinking = ""` directly to `sr.onSel("", true)` hit the `!ok || v == ""` cancel guard on the thinking picker, cancelling role addition instead of selecting `(inherit)`. Fixed test helper `addRoleOnCurrentRoleList` to map `""` to `inheritClearValue`.
2. **Filmstrip `OnSubmit` not wired to `makeSubmitHandler`**: initial F4 filmstrip setup omitted `sc.editor.SetOnSubmit(sc.app.makeSubmitHandler(sc.engine, sc.chat))`, so pressing Enter on the `Template ID:` input never delivered text to `app.pendingInput`. Wired production submit handler in `newRoleListFilm`.
3. **Real-screen `CompactDescription` swap hid role summary**: real `TermEmulator` replay showed role rows rendering a huge blank gap with only `main` at the right edge, because `Selector.layoutItemRow` swaps `Description` for `CompactDescription` whenever `Description` overflows and `CompactDescription != ""`. Removed `CompactDescription` from role list rows so binding, thinking, tools, and prompt summary render. (Also removed `CompactDescription` from non-applicable action rows: action rows have `CompactDescription: ""`.)
4. **Screen assertion used `Value` instead of rendered `Label`**: dropdown global role row has `Value: ":global:legacy-coder"` and `Label: "legacy-coder"`, while `Selector.renderItem` draws `Label`. Fixed screen assertion to `"legacy-coder"`.
5. **Staticcheck U1000 dead method**: `staticcheck` flagged `(*templateEditor).showRoleEditor` as unused after `Back` became closure-driven. Removed the wrapper.
6. **Test complexity cleanup**: split F4 test bodies into focused helpers so every F4-touched file passes `gocognit -over 15` and `gocyclo -over 12` with zero findings (new F4 code/test files also pass `gocognit -over 12`). Two pre-existing F4-adjacent product functions remain unchanged and within project budgets (`pickEntryRoleField` at 14 cognitive in `core/commands/orchestrator_template_editor.go`, budget 15).

### Quality gates & tests (each run in its own unchained command)
- `go test -count=1 -race -cover -timeout 180s ./core/commands ./internal/app` → PASS (`core/commands` coverage 70.1%, `internal/app` coverage 69.1%).
- `go vet ./core/commands ./internal/app` → exit 0, no output.
- `/opt/homebrew/bin/staticcheck ./core/commands ./internal/app` → exit 0, no output.
- `gocognit -over 15` on all 12 F4-touched `.go` files → exit 0, zero findings (and `gocognit -over 12` on the 4 new F4 `.go` files → zero findings).
- `gocyclo -over 12` on all 12 F4-touched `.go` files → exit 0, zero findings.
- Rule 5: `TestOrchestrateTemplateRolesFirst_Filmstrip` asserts BOTH `AgentFrame.Visible` and `TermEmulator` replay of raw ANSI `sc.term.writes` at width 110 and 153, and verifies `loader.Load()` disk reload plus unchanged `ActiveModel`/`ActiveProvider`.

### Real `TermEmulator` screen excerpts (from `TestOrchestrateTemplateRolesFirst_Filmstrip` `-race -v`, width 110)

Roles list immediately after `Template ID: My orchestrator` (`Continue` action row, no topology chosen yet):
```
Template roles (My orchestrator):
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
search>
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
› + Add role                   choose a known role with its associated prompt, a global role, or a custom name
  Continue                                                                          finish editing draft roles
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
  ↑↓ nav  /  type filter  /  enter  /  esc
```

Known-role dropdown after `+` (consecutive screen rows in top-to-bottom order: orchestrator, reviewer, executor presets with associated prompts, then global role `legacy-coder`, then custom option):
```
Add role (My orchestrator):
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
search>
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
› ✓ orchestrator              Act as "orchestrator", the coordinator who owns the user objective end to end r…
  reviewer                    Act as "reviewer", the independent review specialist. Inspect read-only and jud…
  executor                    Act as "executor", the implementation specialist of the team.  Implement the co…
  legacy-coder                                                                     p2/m2 · Legacy coder prompt
  Custom role name…                   enter a custom role name and configure model, thinking level, and prompt
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
  ↑↓ nav  /  type filter  /  enter  /  esc
```

Roles list after adding `executor` then `reviewer` (consecutive screen rows; footer shows `+ add / - delete` and `e edit`):
```
Template roles (My orchestrator):
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
search>
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
  executor  main · medium · 0 tools · Act as "executor", the implementation specialist of the team.  Implemen…
› ✓ reviewer  main · default · 7 tools · Act as "reviewer", the independent review specialist. Inspect read-o…
  + Add role                   choose a known role with its associated prompt, a global role, or a custom name
  Continue                                                                          finish editing draft roles
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
  ↑↓ nav  /  type filter  /  enter  /  esc  /  + add / - delete  /  e edit
```

Hub after roles-first flow (`Roles` summary row, no inline role rows):
```
New template My orchestrator:
› Topology                                                                                              fanout
Request role (entry_role)                                                                auto (orchestrator)
Roles                                                                          2 role(s): executor, reviewer
Default template                                                                keep current default: (none)
Save template                                                                     validate and save template
Cancel                                                                        discard changes without saving
```
