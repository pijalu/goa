# Orchestrator F1–F4 UX consolidation — docs, combined filmstrips, and final quality-gate validation

Date: 2026-12-23
Branch: `feat/orchestration-overhaul` (no branches created; pre-existing `main` untouched)

## Scope and commit map

Four user-requested orchestrator UX features (F1–F4) were consolidated, implemented, unit/race-tested, filmstrip-validated, committed per item, and archived per item. This document is the cross-item closure record for documentation/help updates, combined Rule 5 terminal validation, and the repo-wide `bugs.md` Rule 6 quality gates (including one test-only complexity cleanup found during those final gates).

| Item | Delivered behavior | Implementation commit | Closure / archive commit | Verbatim section archive |
| --- | --- | --- | --- | --- |
| F1 | Role prompt presets `orchestration` (preset key `orchestrator`) / `reviewer` / `executor` targeted at the actual role name (`{{.Role}}`) reusing built-in role prompts plus `coding-posture` (`Priority:`) and `reviewer` (`When reviewing:`) sections; preset picker in global and template role flows; atomic `Model & provider` picker; global `Orchestrator roles:` `+`/`-`/`e` list hotkeys | `0b3b2805` | `f7e29fb1` | `docs/archive/orchestration-role-prompt-presets.2026-12-23.md` |
| F2 | Free-form template IDs (`ValidateOrchestratorTemplateID`: 1–64 runes, trimmed, Unicode letter/digit first rune, letters/digits/ASCII space/`.`/`_`/`-` after, case-sensitive) e.g. `My orchestrator`, `Équipe QA`; inline parser and cross-space candidate-confirmed Tab completion | `6b19b75c` | `e5e77e5e` | `docs/archive/orchestration-free-form-template-ids.2026-12-23.md` |
| F4 | Roles-first template creation (`Template ID:` → `Template roles (<id>):` → `Template topology:` → draft hub); known-role dropdown (`orchestrator`/`reviewer`/`executor` preset previews omitting names already in draft, global roles, `Custom role name…`); draft roles list `+`/`-`/`e` add/remove/edit with buffered add sub-flow | `96068b62` | `c0258e71` | `docs/archive/orchestration-template-role-list-dropdown.2026-12-23.md` |
| F3 | `Default template:` picker with `customized` and `(none)` alongside effective IDs; `customized` model wizard (`Customize models (<baseID>):`, per-role model + thinking, `same as default for all roles`, multiline `Review & save models (<baseID>):` with three save targets, single validated home write, override warning, failure stays on Review, `active_model`/`active_provider` unchanged) | `1b191c41` | `2e42252d` | `docs/archive/orchestration-default-model-wizard.2026-12-23.md` |

Additional closure commits on this branch:

- `b9817026` — initial `bugs.md` plan commit for F1–F4 (plan only; `.go` tree identical to `f88426f4`).
- `ac5fd678` — `docs(orchestrator): document F1-F4 role presets, free-form IDs, roles-first lists, and customized wizard` (8 Markdown files).
- `7ca5e98` — `test(orchestrator): split F1 preset test bodies to satisfy complexity gates (Rule 6)` (2 F1 test files; zero assertions weakened or removed).

Verbatim archive verification (script-checked on 2026-12-23): splitting `git show b9817026:bugs.md` after `# To fix` on top-level `^## F[1-4] — ` headings produces four complete item blocks; each full block (F1: 25 lines / 3638 bytes, F2: 17 lines / 2515 bytes, F3: 19 lines / 3210 bytes, F4: 25 lines / 4524 bytes) is contained byte-for-byte verbatim in its archive file listed above. `bugs.md` contains none of them and is byte-identical to `git show f88426f4:bugs.md` (29 lines ending `# To fix\n`).

## Documentation and embedded help updates (`ac5fd678`)

Eight Markdown files were updated to describe F1–F4 behavior with exact labels cross-checked against `core/commands/` and `tui/` source:

1. `core/commands/help/orchestrate.long.md` — free-form ID grammar and spaced command forms, cross-space completion (`completionPrefix()` candidate-confirmed), roles-first creation and known-role dropdown, global/template role lists and `+`/`-`/`e`/`Delete` semantics, `Model & provider` atomic picker, prompt preset picker options and preset reuse/override rules, `Default template:` `customized` and `(none)` and wizard pages/save targets. Exact `Examples:` block (8 locked lines) and `Aliases:` trailer left untouched.
2. `core/commands/help/config.long.md` — `Orchestrator settings` `Roles` and `Templates` entries rewritten for role list hotkeys, `Model & provider`, prompt presets, roles-first template creation, known-role dropdown, draft role list/detail semantics, free-form IDs, and `Default template:` `customized` wizard. `Orchestrator`, `Templates`, `default_template`, top `Usage:` line, and all `Examples:` lines preserved.
3. `docs/CONFIGURATION.md` — YAML comments, `ValidateOrchestratorTemplateID` rules replacing old `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$` regex, `Model & provider` picker rules, `Role prompt presets (UI)` bullet, spaced command bullets, candidate-confirmed cross-space Tab completion paragraph, template list/detail/`Default template:`/`customized` wizard and draft editor subsections. SSH `tools.ssh.hosts` requirements and forbidden-string rules preserved; no body HTML comments added.
4. `docs/ORCHESTRATOR.md` — `Template selection syntax` table kept and extended with 5 verified spaced-ID rows, cross-space Tab completion and `ValidateOrchestratorTemplateID` rules, `Selector` hotkey semantics (`ReorderMode`, empty filter, `Delete` vs `Backspace`), and full `Template editor and /config CRUD` update covering list/detail labels, `customized` wizard, roles-first flow, known-role dropdown, buffered add, role detail rows, presets, atomic model picker, and global role editor.
5. `docs/USER-GUIDE.md` — template YAML comments and role `provider`/`model` comments (fixed stale regex and `provider` always-required comments to reflect `model: main` optional provider and matching non-`main` provider), role/template management section rewritten around global role lists, `Model & provider`, prompt presets, roles-first creation, and `Default template:` `customized` wizard, Command Reference intro + code block examples for spaced IDs and cross-space completion.
6. `docs/COMMANDS.md` — `/orchestrate` section updated for free-form IDs, cross-space Tab completion, roles-first creation, global vs template role list/detail flows, `Model & provider` picker and `Role prompt (<role>):` presets, `Default template` / `customized` overview; `/config` section adds `Orchestrator` to settings list plus detailed `/config → Orchestrator` (`Roles`, `Templates`, `Default template:` `customized` wizard steps 1–3) paragraphs. `/orchestrate:template:<id>` and all 5 quoted parse-checked examples preserved verbatim.
7. `docs/WEBUI.md` — `## 7. Orchestration and templates in WebUI` updated for free-form spaced IDs and cross-space completion in page, roles-first wizard overlays, known-role dropdown and draft role list `+`/`-`/`e`/`Delete` behavior, server-side `Model & provider` catalog validation and prompt presets, server-host home config writes on `Save template`, and `/config → Orchestrator → Templates` `Default template` → `customized` model wizard on the server (never changing browser session `active_model`/`active_provider`). `Orchestration and templates in WebUI` and `/orchestrate:template:<id>` preserved.
8. `docs/HOTKEYS.md` — `## Modals & Overlays` `+`, `-`/`Delete` rows updated and `e` row added; non-deletable row paragraph corrected and expanded for empty-filter `+`/`-`/`e`, `ReorderMode` exceptions, `Delete` key independent of filter text, `Backspace` filter-only, and draft-only removal until `Save template`. Forbidden string `Switch orchestrator tab (Conversation ↔ Stats)` absent.

Doc/help verification commands (each run separately, never chained with `;` or `&&`, tests run one at a time):

- `go vet ./core/commands ./core/commands/help ./config ./docs ./tui` → exit 0, no output (1.27s).
- `/opt/homebrew/bin/staticcheck ./core/commands ./config ./docs` → exit 0, no output (2.70s).
- `go test -count=1 -race -cover -timeout 180s ./core/commands ./core/commands/help ./config ./docs` → all PASS with `-race`:
  - `core/commands` coverage 70.4% (9.806s)
  - `core/commands/help` coverage 100.0% (1.466s)
  - `config` coverage 86.1% (10.116s)
  - `docs` coverage 52.1% (1.479s)
- `go test -count=1 -race -timeout 180s ./tui` → PASS (14.042s).
- `go test -count=1 -race -timeout 180s ./internal/app -run 'Help|Docs|OrchestrateCommand'` → PASS (2.534s).

## Combined F1–F4 Rule 5 filmstrip validation

Command (run in one `bash` call with `-race`, after docs commit `ac5fd678`):

```
go test -count=1 -race -v -timeout 180s ./internal/app -run '^(TestOrchestrateRolePromptPreset_Filmstrip|TestOrchestrateFreeFormTemplateID_CompletionFilmstrip|TestOrchestrateTemplateRolesFirst_Filmstrip|TestOrchestrateDefaultModelsCustomized_Filmstrip)$'
```

Result: **PASS** — `ok github.com/pijalu/goa/internal/app 8.581s` (all 4 top-level tests and all 8 width subtests PASS under `-race`). Re-run after the test-complexity cleanup in `7ca5e98` also **PASS**: `ok github.com/pijalu/goa/internal/app 8.672s`.

All four filmstrips drive real `TUI` key/input events (no callback shortcuts) and assert on **BOTH** `sc.engine.AgentFrame().Visible` (`AgentFrame.Visible`) and `TermEmulator` replay of raw ANSI (`escapeFilmstripTermRows` creates `tui.NewTermEmulator(h, w)` and calls `emu.Process(wr)` for every `wr` in `sc.term.writes`, reading `emu.Visible(r)`):

| Test (`internal/app/`) | Widths (height) | Flow validated on real screen models | Result (`-race`) |
| --- | --- | --- | --- |
| `TestOrchestrateRolePromptPreset_Filmstrip` (`orchestrate_role_preset_filmstrip_test.go:21`) | 100, 153 (h=40) | `/orchestrate:manage` → `roles` (`Orchestrator roles:`) → `+` key opens `Role name:` main input → `executor` → `Model & provider` `main` → `high` → `Role prompt (executor):` preset list with `orchestration`, `reviewer`, `executor` in order (`assertPresetScreenOrder` on `frame.Visible` and `termRows`, plus `Role prompt (executor)` on `termRows`) → `Enter` persists executor preset to live config and reloads from disk via `subs.loader.Load()` → `Esc` → focus `executor` → `-` opens `Remove role executor?` confirm → `yes` removes role. Captures filmstrip frame `preset-list-executor-preselected`. | PASS (width=100 0.12s, width=153 0.14s) |
| `TestOrchestrateFreeFormTemplateID_CompletionFilmstrip` (`orchestrate_freeform_id_filmstrip_test.go:197`) | 100, 153 (h=40) | Real `Editor` with production `CombinedCompleter` typing `/orchestrate:template:My ` → popup stays active across the space showing `/orchestrate:template:My orchestrator` candidate on both screen models → type `orche` → `Tab` inserts exact buffer `/orchestrate:template:My orchestrator` (single `template:`, no `::`) → `Enter` through real `core.CommandRouter.Parse` → `OrchestrateCommand.Run` → objective main input `Ship free-form template IDs` → starts `fanout` run with spaced template's `m2`/`p2` reviewer roles while session active model stays `m-main`/`p1`. | PASS (width=100 0.05s, width=153 0.06s) |
| `TestOrchestrateTemplateRolesFirst_Filmstrip` (`orchestrate_role_list_filmstrip_test.go:266`) | 110, 153 (h=44) | Roles-first creation for `My orchestrator`: `Template roles (My orchestrator):` appears first with `+ Add role` and `Continue` → known-role dropdown `Add role (My orchestrator):` shows `orchestrator`/`reviewer`/`executor` with preset prompt previews plus global `legacy-coder` and `Custom role name…` → add `executor` and `reviewer` → draft list shows `+ add / - delete / e edit` footer and tool counts (reviewer 7 suggested read-only tools) → `-` removes `reviewer` immediately from draft with neighbor highlight on `executor` → `Continue` to topology `fanout` → `New template My orchestrator:` hub (`Roles` `2 role(s): executor, reviewer`) → save to temp home and reload via `loader.Load()`, `ActiveModel`/`ActiveProvider` unchanged. | PASS (width=110 0.65s, width=153 0.80s) |
| `TestOrchestrateDefaultModelsCustomized_Filmstrip` (`orchestrate_default_models_wizard_filmstrip_test.go:269`) | 110, 153 (h=48) | `/config` → Orchestrator → Templates → `Default template:` (`default`, `review` preselected `✓`, `customized`, `(none)`) → `customized` opens `Customize models (review):` → `same as default for all roles` sets both roles to `main` → per-role `worker` `p2/m2` `high` and `orchestrator` `main` `high` via Down/Enter keys → multiline `Review & save models (review):` title containing `orchestrator: main · high` and `worker: p2/m2 · high` asserted verbatim on both screen models → `Save as new template & set default` → `Template ID:` `My Default Models` → `Orchestrator templates:` shows `My Default Models (default)` and `Default template` row `My Default Models`, `loader.Load()` confirms disk persistence, source `review` template and session `ActiveModel`/`ActiveProvider` unchanged. | PASS (width=110 2.43s, width=153 2.14s) |

Latest post-cleanup `-race -v` confirmation run of all four filmstrips together (on clean `7ca5e98` working tree) also **PASS**: `ok github.com/pijalu/goa/internal/app 8.626s` (subtests: F3 `width=110` 2.44s / `width=153` 2.16s, F2 `width=100` 0.05s / `width=153` 0.06s, F4 `width=110` 0.66s / `width=153` 0.79s, F1 `width=100` 0.12s / `width=153` 0.15s — top-level times F3 4.59s, F2 0.11s, F4 1.45s, F1 0.26s).

Verbatim screen rows from that `-race -v` output (`/tmp/film_v.txt`, captured directly from `go test -count=1 -race -v ... > /tmp/film_v.txt`). Lines below are copied verbatim after removing the `t.Logf` 8-space `go test` indentation and the filmstrip's 2-character diff prefix (`+ ` or `- `); `=== step ... ===` headers have only the 8-space log indent removed. Rows prefixed `- ` in raw output were omitted from the excerpts to keep only incoming/current rows.

F3 `Default template` customized wizard — Review summary and saved spaced-ID default (width=110):

```
=== step 5: review-multiline-summary ===
Back to bindings                                                   return to Customize models without saving
Cancel                                                                 exit customized wizard without saving
Review & save models (review):
Save as new template & set default                     save under a new template ID and set default_template
Save as new template only                        save under a new template ID, keep current default_template
orchestrator: main · high
worker: p2/m2 · high
› ✓ Save as review user override & set default  write orchestrator.templates["review"] and set default_templa…
=== step 6: after-custom-default-saved ===
+ New template                                                              create an orchestration template
Default template                                                                           My Default Models
Orchestrator templates:
default (built-in)                                                                           hub · 3 role(s)
review                                                                                       hub · 2 role(s)
› My Default Models (default)                                                                  hub · 2 role(s)
↑↓ nav  /  type filter  /  enter  /  esc  /  + add / - delete
```

F2 cross-space Tab completion and run start (width=100; run ID `clever.quail` is randomly generated per run):

```
=== step 1: completed-across-space ===
/orchestrate:template:My orchestrator
=== step 2: run-started ===
│ Started orchestration [fanout] clever.quail: Ship free-form template IDs                         │
```

F4 roles-first draft list, `-` draft removal, and template hub (width=110):

```
=== step 2: roles-list-with-hints ===
+ Add role                   choose a known role with its associated prompt, a global role, or a custom name
Continue                                                                          finish editing draft roles
Template roles (My orchestrator):
executor  main · medium · 0 tools · Act as "executor", the implementation specialist of the team.  Implemen…
› ✓ reviewer  main · default · 7 tools · Act as "reviewer", the independent review specialist. Inspect read-o…
↑↓ nav  /  type filter  /  enter  /  esc  /  + add / - delete  /  e edit
=== step 3: after-dash-delete ===
› ✓ executor  main · medium · 0 tools · Act as "executor", the implementation specialist of the team.  Implem…
=== step 4: hub-after-roles-first ===
Cancel                                                                        discard changes without saving
Default template                                                                keep current default: (none)
New template My orchestrator:
Request role (entry_role)                                                                auto (orchestrator)
Roles                                                                          2 role(s): executor, reviewer
Save template                                                                     validate and save template
› Topology                                                                                              fanout
↑↓ nav  /  type filter  /  enter  /  esc
```

## Final repo-wide quality gates (`bugs.md` Rule 6)

Each gate was run in its **own separate `bash` tool call**, **never chained with `;` or `&&`**, and never run concurrently with another `go test` binary. `-timeout 240s` was included on `go test` per project Testing rule ("Always enforce a timeout when running tests") while keeping all Rule 6 flags (`-count=1 -race -cover ./...`) intact.

Final runs executed on commit `7ca5e98` (clean working tree before archive file creation):

| Gate | Exact command | Exit code | Result |
| --- | --- | --- | --- |
| 1 | `go vet ./...` | 0 | PASS — zero output (1.01s final run; also 2.60s before cleanup) |
| 2 | `/opt/homebrew/bin/staticcheck ./...` | 0 | PASS — zero output (3.27s final run; also 4.58s before cleanup) |
| 3 | `gocognit -over 15 .` | 1 (threshold tool reports findings with exit 1) | **31 findings, all pre-existing with identical baseline scores** — zero F1–F4-introduced cognitive findings (listed in full below). Note from tool: `gocognit: note: some calls could not be resolved from the source alone; recursion may be under-counted. Re-run with -exact-recursion for exact results` (informational tool note, same on baseline) |
| 4 | `gocyclo -over 12 .` | 1 (threshold tool reports findings with exit 1) | **26 findings, all pre-existing with identical baseline scores** — zero F1–F4-introduced cyclomatic findings (listed in full below) |
| 5 | `go test -count=1 -race -cover -timeout 240s ./...` | 0 | **PASS across the entire repository** — every package with tests `ok` with `-race` and coverage, zero failures (87.00s wall) |

Full-suite coverage highlights from Gate 5 (`go test -count=1 -race -cover -timeout 240s ./...`): `config` 86.1%, `core` 76.8%, `core/commands` 70.4%, `core/commands/help` 100.0%, `core/goal` 88.5%, `core/orchestrator` 84.3%, `internal/app` 69.1% (67.658s), `internal/agentic` 87.1%, `internal/agentic/provider` 84.2%, `internal/ansi` 83.3%, `internal/webui` 89.6%, `multiagent` 71.0%, `plugins` 79.8%, `prompts` 56.9%, `tui` 80.1%, `tui/orchestrator` 88.7%, `tools` 84.3%. (Repository-wide `./...` coverage numbers are package-statement coverages reported by `go test`; pre-existing overall targets from project docs are not all met repo-wide and no test was changed to alter coverage.)

### Rule 2/3/6 issue found in final gates and fixed

`bugs.md` Rule 6 states: "Fix any issues. ! For cognitive and cyclomatic complexity, Pre-existing warnings are acceptable only if they are unrelated to the change and explicitly noted !" Rules 2 and 3 require issues found during testing to be fixed and the plan/record updated.

- **Issue found**: the first final `gocognit -over 15 .` / `gocyclo -over 12 .` runs (on `ac5fd678`) reported 4 **new** F1 test functions above thresholds that F1's per-item quality check had missed because F1's closure archive ran `gocognit`/`gocyclo` only on its 4 production `.go` files (`orchestrator_role_presets.go`, `orchestrator_model_picker.go`, `config_orchestrator.go`, `orchestrator_template_role_editor.go`), omitting `orchestrator_role_presets_test.go` and `orchestrate_role_preset_filmstrip_test.go`:
  - `TestRolePromptPreset_ContentReusesCurrentPromptsAndTargetsRole` (`core/commands/orchestrator_role_presets_test.go`): 18 cognitive / 16 cyclomatic.
  - `TestRolePromptPreset_PickerItemsPreselectionAndPaths` (`core/commands/orchestrator_role_presets_test.go`): 28 cognitive / 28 cyclomatic.
  - `TestGlobalRolesList_HotkeysPresetAddAndModelEdit` (`core/commands/orchestrator_role_presets_test.go`): 27 cognitive / 31 cyclomatic.
  - `TestOrchestrateRolePromptPreset_Filmstrip` (`internal/app/orchestrate_role_preset_filmstrip_test.go`): 33 cognitive / 17 cyclomatic.
  These are not pre-existing (baseline score 0 / function absent at `b9817026`) and are F1 tests, so they could not be left as pre-existing warnings.
- **Fix (`7ca5e98`)**: behavior-preserving test refactor only — extracted focused named helper functions and sequential `t.Run` subtests (no `t.Parallel()`, same execution order, same inputs, same `if`/`for` assertions and error messages; only preset `RenderRolePromptPreset` `Fatalf` wrapper message formatted uniformly with key/role). Zero assertions removed, weakened, or skipped. Production code untouched.
- **Verification of fix**:
  - `gocognit -over 12` on `core/commands/orchestrator_role_presets_test.go` and `internal/app/orchestrate_role_preset_filmstrip_test.go` (also verified with `gocognit -over 0` on each file): **exit 0, zero functions over 12** — every function in both files scores ≤9 cognitive (highest: `assertGlobalRolesListAndEditNav` 9, `TestRolePromptPreset_UserOverrideAndFallback` 7, `testPickerCancelBranches` 7, `assertGlobalRoleListDeleteFlow` 7; `TestOrchestrateRolePromptPreset_Filmstrip` now 2 cognitive via `runRolePromptPresetFilmstrip` 1).
  - `gocyclo -over 12` on both files (verified via `gocyclo -over 0` listing all functions from both files): **exit 0, zero functions over 12** — every function in both files scores ≤11 cyclomatic (highest: `assertGlobalRolesListAndEditNav` 11, `filmFocusValue` 9, `TestRolePromptPreset_UserOverrideAndFallback` 9; `TestOrchestrateRolePromptPreset_Filmstrip` now 2 cyclomatic).
  - `go test -count=1 -race -cover -timeout 180s ./core/commands` → PASS, coverage **70.4%** (identical to pre-refactor 70.4%, confirming assertion coverage unchanged).
  - Combined 4 filmstrips `-race` run → PASS (`internal/app` 8.672s).
  - Then committed (`7ca5e98`) and re-ran all 5 repo-wide gates on clean `7ca5e98` (table above).
- **Why `bugs.md` was not edited for this note**: `bugs.md` Rule 4 (closed items archived and removed), session-end rule ("At the end of the session - the bug list should be empty, change committed and this file should only contain the guidelines for bug reporting"), and the session goal's explicit completion criterion ("`bugs.md` byte-identical to `f88426f4` version ending `'# To fix'`") require `bugs.md` to stay byte-identical to `f88426f4`. The plan/fix record for this gate-found issue is therefore recorded here (this closure archive) and in commit `7ca5e98` rather than dirtying `bugs.md`.

### Baseline comparison method (pre-existing vs introduced)

To prove `gocognit`/`gocyclo` findings are genuinely pre-existing and not F1–F4-introduced, a temporary **detached** worktree was created at `b9817026` (`git worktree add --detach /tmp/goa-pre-f1 b9817026`; `b9817026` differs from `f88426f4` only in `bugs.md` plan text and has zero `.go` differences). `gocognit -over 0 .` and `gocyclo -over 0 .` were run on both `b9817026` and `HEAD` into `/tmp/*.txt` files, and a Python comparison matched functions by `(path, funcname)` and compared brace/source blocks per function:

- Functions unchanged between `b9817026` and HEAD (`UNCHANGED_FUNC` or `UNTOUCHED_FILE`) have **byte-identical function text and identical cognitive/cyclomatic scores**.
- Only 2 `gocognit -over 15` functions were edited inside F1–F4 with **unchanged scores and zero added control flow**:
  - `TestOrchestratorTemplateValidationPaths` (`config/orchestrator_template_test.go:143`): 17 cognitive / 9 cyclomatic before AND after — F2 only replaced string literals in its `[]string{...}` invalid-ID table literal. In `config`, budget is ≤20 cognitive / ≤12 cyclomatic, so **17/9 is within config budget** as well as pre-existing and unchanged.
  - `TestOrchestrateRouterAliasAndColonTemplateForms` (`core/commands/orchestrate_template_input_test.go:184`): 16 cognitive / 9 cyclomatic before AND after — F2 only appended 7 table rows to its existing `cases` slice literal (no new `if`/`for`/`switch`/`&&`/`||`). Score unchanged at pre-existing 16 (above the `-over 15` gate print threshold by 1; `core/commands` production budget 15 applies to logic; explicitly noted here with exact pre/post scores).
- The temporary worktree was removed (`git worktree remove /tmp/goa-pre-f1`) before finishing; `git worktree list` lists only `/Users/muaddib/dev/goa`, and `git branch` lists only `* feat/orchestration-overhaul` and `main` (no new branches).

Package budgets applied in notes below (project Complexity Budget):
- **Config**: cognitive ≤20, cyclomatic ≤12.
- **TUI** (`tui`, `tui/...`): cognitive ≤18, cyclomatic ≤12.
- **Other** (`core`, `core/commands`, `core/commands/help`, `core/orchestrator`, `internal/app`, `internal/agentic`, `multiagent`, `tools`, `plugins`): cognitive ≤15, cyclomatic ≤12.

Summary by budget:
- **Config budget violations remaining**: **0** (highest reported config cognitive is 17 ≤ 20; `validateRoles` cyclomatic 11 ≤ 12; no `config` entry appears in `gocyclo -over 12 .`).
- **F1–F4 new or modified production (`non-_test.go`) functions over `gocognit -over 15` or `gocyclo -over 12`**: **0**. In fact no F1–F4 new production function exceeds 12 cognitive or 12 cyclomatic. Touched `tui/editor_completion.go` `(*Editor).currentPrefix` is 13 cognitive / 10 cyclomatic, identical to baseline `b9817026` (13/10) and within TUI budget (18/12), so not printed by either gate.
- **F1–F4 new test functions over `gocognit -over 15` or `gocyclo -over 12` after `7ca5e98`**: **0**.
- **Other F1–F4-touched test functions near thresholds (for transparency)**: `TestConfigMenu_CancellationCausesZeroWritesEverywhere` (`core/commands/config_orchestrator_templates_more_test.go`) is 15 cognitive / 8 cyclomatic (baseline 12/7) — at the `core/commands` budget boundary of 15 cognitive, 8 cyclomatic ≤ 12, and **not** reported by `gocognit -over 15` (15 is not over 15). `TestOrchestratorTemplateValidationPaths` (17 cognitive, config budget 20) and `TestOrchestrateRouterAliasAndColonTemplateForms` (16 cognitive, unchanged pre-existing score 16) appear in `gocognit -over 15` and are explicitly noted in the full list below.

### Complete remaining `gocognit -over 15 .` findings (all 31, with baseline score and budget note)

Baseline column `Base cog` is the cognitive score at `b9817026` (pre-F1). `Same` means the function body is byte-identical at baseline and HEAD. `Same score (table literal only)` means F2 only changed literal strings/rows inside a table slice with identical control flow and identical score.

| Score | Base cog | Function | Location | Budget note / relation to F1–F4 |
| --- | --- | --- | --- | --- |
| 62 | 62 (Same) | `TestRuntimeCancel_OutcomesReportCancelledNotCrashed` | `core/orchestrator/cancellation_test.go:20` | Pre-existing test function over `core/orchestrator` 15 budget; unrelated to F1–F4, untouched body, unchanged score; explicitly noted per Rule 6 |
| 53 | 53 (Same) | `TestOrchestrateTemplateCompletions` | `core/commands/orchestrate_template_input_test.go:334` | Pre-existing test function over 15 budget; function body byte-identical at baseline (file had other functions edited by F2, this function untouched); unchanged 53; explicitly noted |
| 48 | 48 (Same) | `TestOrchestrateCommandInteractiveTemplatePicker` | `core/commands/orchestrate_template_test.go:538` | Pre-existing test function over 15 budget; untouched file/body, unchanged 48; explicitly noted |
| 48 | 48 (Same) | `TestSaveOrchestratorTemplateDraftSingleWriteAndValidation` | `core/commands/orchestrator_template_store_test.go:91` | Pre-existing test function over 15 budget; untouched file/body, unchanged 48; explicitly noted |
| 41 | 41 (Same) | `TestHubWorkflow_DelegateReviewReworkSynthesize` | `core/orchestrator/hub_workflow_contract_test.go:50` | Pre-existing test function over 15 budget; untouched, unchanged 41; explicitly noted |
| 39 | 39 (Same) | `TestDeleteAndDefaultOrchestratorTemplatesAtomicSaves` | `core/commands/orchestrator_template_store_test.go:242` | Pre-existing test function over 15 budget; untouched, unchanged 39; explicitly noted |
| 39 | 39 (Same) | `TestResolveOrchestrateDefaultAndSelectionRules` | `core/commands/orchestrate_template_test.go:184` | Pre-existing test function over 15 budget; untouched, unchanged 39; explicitly noted |
| 38 | 38 (Same) | `TestOrchestrateCommandNewRunsWithTemplatesViaRun` | `core/commands/orchestrate_template_test.go:437` | Pre-existing test function over 15 budget; untouched, unchanged 38; explicitly noted |
| 37 | 37 (Same) | `assertOverlayFrameBox` | `internal/app/orchestrator_browser_filmstrip_test.go:112` | Pre-existing test helper over 15 budget; untouched, unchanged 37; explicitly noted |
| 33 | 33 (Same) | `TestResolveOrchestrateLegacyAndActiveModelCompatibility` | `core/commands/orchestrate_template_test.go:271` | Pre-existing test function over 15 budget; untouched, unchanged 33; explicitly noted |
| 32 | 32 (Same) | `TestWirePrompt_OrchestratorAndRolePrompts` | `internal/app/orchestrator_wire_prompt_test.go:79` | Pre-existing test function over 15 budget; untouched, unchanged 32; explicitly noted |
| 30 | 30 (Same) | `TestReplaySnapshot_MalformedSnapshotDataFailsExplicitly` | `core/orchestrator/run_provenance_test.go:395` | Pre-existing test function over 15 budget; untouched, unchanged 30; explicitly noted |
| 28 | 28 (Same) | `TestLoadConfigDiagnosticConsoleRouting` | `internal/app/config_repair_test.go:71` | Pre-existing test function over 15 budget; untouched, unchanged 28; explicitly noted |
| 28 | 28 (Same) | `TestB1_OrchestrateTemplateCompletionFilmstrip` | `tui/orchestrate_completion_filmstrip_test.go:37` | Pre-existing TUI test function over TUI 18 budget; untouched, unchanged 28; explicitly noted |
| 28 | 28 (Same) | `TestOrchestratorBrowserOverlayFilmstrip` | `internal/app/orchestrator_browser_filmstrip_test.go:21` | Pre-existing test function over 15 budget; untouched, unchanged 28; explicitly noted |
| 28 | 28 (Same) | `TestBrowser_ExactBoxGeometryWidthsAndStates` | `tui/orchestrator/browser_test.go:77` | Pre-existing test function over TUI 18 budget; untouched, unchanged 28; explicitly noted |
| 27 | 27 (Same) | `assertBrowserBoxGeometry` | `tui/orchestrator/browser_test.go:175` | Pre-existing test helper over TUI 18 budget; untouched, unchanged 27; explicitly noted |
| 26 | 26 (Same) | `TestRouterParseSpaceBeforeColonHead` | `core/router_test.go:407` | Pre-existing test function over `core` 15 budget (space-before-colon router forms predate F2); untouched, unchanged 26; explicitly noted |
| 26 | 26 (Same) | `TestRuntime_PersistsResolvedSnapshotBeforeAgentsExecute` | `core/orchestrator/run_provenance_test.go:127` | Pre-existing test function over 15 budget; untouched, unchanged 26; explicitly noted |
| 24 | 24 (Same) | `TestOrchestratorAdapter_RestoredSnapshotBindingsReachPoolAndHandles` | `internal/app/orchestrate_snapshot_resume_test.go:596` | Pre-existing test function over 15 budget; untouched, unchanged 24; explicitly noted |
| 22 | 22 (Same) | `runDoctorConsole` (non-test production) | `internal/app/doctor_cli.go:39` | Pre-existing production function over `internal/app` 15 budget (and 15 cyclomatic over 12); unrelated to F1–F4, untouched, unchanged 22/15; explicitly noted per Rule 6 |
| 20 | 20 (Same) | `TestOrchestrate_NewRunPersistsTemplateProvenanceAndResolvedConfig` | `internal/app/orchestrate_snapshot_resume_test.go:285` | Pre-existing test function over 15 budget; untouched, unchanged 20; explicitly noted |
| 20 | 20 (Same) | `TestOrchestrate_ResumeMalformedSnapshotFailsBothPathsWithoutBuilding` | `internal/app/orchestrate_snapshot_resume_test.go:524` | Pre-existing test function over 15 budget; untouched, unchanged 20; explicitly noted |
| 18 | 18 (Same) | `(*Runtime).runOrchestratorLoop` (non-test production) | `core/orchestrator/runtime_loop.go:17` | Pre-existing production function over `core/orchestrator` 15 budget (cyclomatic 11 ≤ 12); unrelated to F1–F4, untouched, unchanged 18/11; explicitly noted per Rule 6 |
| 17 | 17 (Same) | `TestResolveOrchestrateTemplateBindingsGlobalsAndIsolation` | `core/commands/orchestrate_template_test.go:131` | Pre-existing test function over 15 budget; untouched, unchanged 17; explicitly noted |
| 17 | 17 (Same) | `validateRoles` (non-test production) | `config/config_validate.go:667` | Pre-existing production function; **within `config` budget (17 ≤ 20 cognitive, 11 ≤ 12 cyclomatic)**; file line references near it unchanged (`config_validate.go` touched by F1 for global role validation elsewhere, this function byte-identical); unchanged 17 |
| 17 | 17 (Same score, table literal strings only) | `TestOrchestratorTemplateValidationPaths` | `config/orchestrator_template_test.go:143` | **Within `config` budget (17 ≤ 20 cognitive, 9 ≤ 12 cyclomatic)** and unchanged pre-existing score: F2 only replaced strings in its `[]string` invalid-ID table literal; explicitly noted |
| 17 | 17 (Same) | `TestRuntime_HubWithCapitalizedRolesRunsHubLoop` | `core/orchestrator/role_case_test.go:58` | Pre-existing test function over 15 budget; untouched, unchanged 17; explicitly noted |
| 16 | 16 (Same score, 7 table rows appended) | `TestOrchestrateRouterAliasAndColonTemplateForms` | `core/commands/orchestrate_template_input_test.go:184` | Unchanged pre-existing score 16 (>15 gate threshold, above `core/commands` 15 by 1; cyclomatic 9 ≤ 12): F2 appended 7 string-table cases only, zero added control flow; explicitly noted |
| 16 | 16 (Same) | `TestValidateOrchestratorTemplateBindingsForUse` | `config/orchestrator_template_test.go:250` | Pre-existing test function; **within `config` budget (16 ≤ 20 cognitive, 9 ≤ 12 cyclomatic)**; byte-identical body, unchanged 16; explicitly noted |
| 16 | 16 (Same) | `TestOrchestrateTemplateFormsThroughCommandRouter` | `core/commands/orchestrate_router_parse_test.go:17` | Pre-existing test function over 15 budget; untouched file, unchanged 16; explicitly noted |

### Complete remaining `gocyclo -over 12 .` findings (all 26, with baseline score and budget note)

Baseline column `Base cyc` is the cyclomatic score at `b9817026`. All 26 functions have **byte-identical bodies** at baseline and HEAD (`Same`) and unchanged scores.

| Score | Base cyc | Function | Location | Budget note / relation to F1–F4 |
| --- | --- | --- | --- | --- |
| 34 | 34 (Same) | `assertOverlayFrameBox` | `internal/app/orchestrator_browser_filmstrip_test.go:112` | Pre-existing test helper over 12 budget; unrelated, untouched, unchanged; explicitly noted per Rule 6 |
| 32 | 32 (Same) | `TestHubWorkflow_DelegateReviewReworkSynthesize` | `core/orchestrator/hub_workflow_contract_test.go:50` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 29 | 29 (Same) | `TestOrchestrateCommandInteractiveTemplatePicker` | `core/commands/orchestrate_template_test.go:538` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 26 | 26 (Same) | `TestOrchestratorAdapter_RestoredSnapshotBindingsReachPoolAndHandles` | `internal/app/orchestrate_snapshot_resume_test.go:596` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 25 | 25 (Same) | `TestWirePrompt_OrchestratorAndRolePrompts` | `internal/app/orchestrator_wire_prompt_test.go:79` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 25 | 25 (Same) | `TestSaveOrchestratorTemplateDraftSingleWriteAndValidation` | `core/commands/orchestrator_template_store_test.go:91` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 24 | 24 (Same) | `TestResolveOrchestrateDefaultAndSelectionRules` | `core/commands/orchestrate_template_test.go:184` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 23 | 23 (Same) | `TestOrchestrate_NewRunPersistsTemplateProvenanceAndResolvedConfig` | `internal/app/orchestrate_snapshot_resume_test.go:285` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 23 | 23 (Same) | `TestRuntimeCancel_OutcomesReportCancelledNotCrashed` | `core/orchestrator/cancellation_test.go:20` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 23 | 23 (Same) | `TestDeleteAndDefaultOrchestratorTemplatesAtomicSaves` | `core/commands/orchestrator_template_store_test.go:242` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 23 | 23 (Same) | `TestOrchestrateTemplateCompletions` | `core/commands/orchestrate_template_input_test.go:334` | Pre-existing test function over 12 budget; function body byte-identical at baseline, untouched; explicitly noted |
| 20 | 20 (Same) | `assertBrowserBoxGeometry` | `tui/orchestrator/browser_test.go:175` | Pre-existing test helper over TUI 12 cyclomatic budget; unrelated, untouched; explicitly noted |
| 18 | 18 (Same) | `TestResolveOrchestrateLegacyAndActiveModelCompatibility` | `core/commands/orchestrate_template_test.go:271` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 17 | 17 (Same) | `TestRuntime_PersistsResolvedSnapshotBeforeAgentsExecute` | `core/orchestrator/run_provenance_test.go:127` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 17 | 17 (Same) | `TestResolveOrchestrateTemplateBindingsGlobalsAndIsolation` | `core/commands/orchestrate_template_test.go:131` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 15 | 15 (Same) | `runDoctorConsole` (non-test production) | `internal/app/doctor_cli.go:39` | Pre-existing production function over `internal/app` 12 cyclomatic budget (and 22 > 15 cognitive above); unrelated, untouched, unchanged; explicitly noted per Rule 6 |
| 15 | 15 (Same) | `TestAgentStreamStampsSessionIDFallback` | `internal/agentic/agent_sessionid_test.go:60` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 15 | 15 (Same) | `TestReplaySnapshot_MalformedSnapshotDataFailsExplicitly` | `core/orchestrator/run_provenance_test.go:395` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 15 | 15 (Same) | `TestReplaySnapshot_OldLogsFallBackSafely` | `core/orchestrator/run_provenance_test.go:351` | Pre-existing test function over 12 budget (cognitive 11 ≤ 15); unrelated, untouched; explicitly noted |
| 14 | 14 (Same) | `TestB1_OrchestrateTemplateCompletionFilmstrip` | `tui/orchestrate_completion_filmstrip_test.go:37` | Pre-existing TUI test function over TUI 12 cyclomatic budget; unrelated, untouched; explicitly noted |
| 14 | 14 (Same) | `assertResumedMatchesOriginal` | `internal/app/orchestrate_snapshot_resume_test.go:450` | Pre-existing test helper over 12 budget; unrelated, untouched; explicitly noted |
| 14 | 14 (Same) | `TestRuntime_ResumeRestoresSnapshotOntoPrebuiltRuntime` | `core/orchestrator/run_provenance_test.go:513` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 14 | 14 (Same) | `TestOrchestrateCommandNewRunsWithTemplatesViaRun` | `core/commands/orchestrate_template_test.go:437` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 13 | 13 (Same) | `TestAgentPool_EphemeralIdleSummarizeOverrideRunsAfterIdle` | `multiagent/agent_pool_idle_summarize_test.go:57` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |
| 13 | 13 (Same) | `(*App).handleChatEvent` (non-test production) | `internal/app/events_control.go:173` | Pre-existing production function over `internal/app` 12 cyclomatic budget by 1 (cognitive 1); unrelated to F1–F4, untouched, unchanged; explicitly noted per Rule 6 |
| 13 | 13 (Same) | `TestLoadConfigDiagnosticConsoleRouting` | `internal/app/config_repair_test.go:71` | Pre-existing test function over 12 budget; unrelated, untouched; explicitly noted |

No `config` package function appears in `gocyclo -over 12 .` (all `config` cyclomatic scores ≤12, within config budget 12).

## `bugs.md` and repository hygiene

- `bugs.md` left byte-identical to `f88426f4`: verified `git diff f88426f4 -- bugs.md` empty and Python byte comparison `open('bugs.md','rb').read() == git show f88426f4:bugs.md` is `True` (29 lines, ending `# To fix\n`, bug/feature list empty).
- All four F1–F4 item blocks removed from `bugs.md` and present verbatim in their four `docs/archive/orchestration-*.2026-12-23.md` files (verified byte-for-byte above). No pre-existing archive file modified; only this new archive file added.
- `internal/agentic/provider/models/api.json` checked clean before and after full test runs (`git status --short` empty after gate 5).
- Servers/browsers: no `goa server`, browser, or Chrome processes were started during F1–F4 closure validation. Post-completion process check `pgrep -fl 'goa server|agent-browser|Google Chrome for Testing'` expected exit 1 (none running) — recorded in session summary.
