# Archived Orchestration Bug: Documentation, Quality Gates, Filmstrip Validation, and Archival (B11)

Closed: 2026-12-23 on branch `feat/orchestration-overhaul` (single branch; no other branches created).

## Original `bugs.md` item (verbatim)

```text
## B11 — Documentation, quality gates, filmstrip validation, archival of closed items
- Observed: docs/help still describe old menu flow, `:template:` placeholder syntax in prose/completions, capital-sensitive roles, no `main` model/`entry_role`/built-in default/Esc/quota behavior; closed bug plans not yet archived.
- Expected:
  - `docs/ORCHESTRATOR.md`, `docs/CONFIGURATION.md`, `docs/COMMANDS.md`, `docs/USER-GUIDE.md`, `docs/WEBUI.md` (keep required heading/syntax strings), `docs/HOTKEYS.md` (Esc stops orchestration), and command long-help files (`orchestrate.long.md`, `config.long.md` — locate directory first) document new direct `/orchestrate` + `/orchestrator` flow, `/orchestrate:manage`, built-in `default` template, `entry_role`, `main` model sentinel, case-insensitive roles normalized to lowercase, role prompt precedence (inline `prompt` > prompt file > built-in role focus), coordinator read-only default tools + explicit `allowed_tools` override, workflow stages and `STATUS:` handoff contract, `+`/`-` picker management, browser keys, footer role rows with per-provider quota, ESC stop behavior.
  - All required and forbidden strings in `core/commands/orchestrate_docs_syntax_test.go` respected (read full file before editing docs; never remove required examples like `/orchestrate:template:build-review` from docs even though completions now emit clean `template:<id>` — parser still accepts them).
  - Quality gates run separately (no `;` or `&&` chaining): `go vet ./...`, `staticcheck ./...` (if installed; note if unavailable), `gocognit -over 15 .`, `gocyclo -over 12 .`, `go test -count=1 -race -cover -timeout ...` on all touched packages and `./...` (with timeout). Complexity budgets: TUI ≤18 cognitive / 12 cyclo, config ≤20 cognitive / 12 cyclo, other logic ≤15 cognitive / 12 cyclo; new/modified functions within budget, unrelated pre-existing warnings explicitly noted.
  - `internal/agentic/provider/models/api.json` either clean or committed per project convention (never left dirty).
  - Every closed B-item moved from `bugs.md` to `docs/archive/orchestration-<slug>.2026-12-23.md` (or combined dated archive files per milestone with full plan + validation results recorded). At end `bugs.md` contains only original guidelines (and empty `# To fix`), working tree clean, all commits on `feat/orchestration-overhaul` (single branch).
- Plan:
  1. Read `core/commands/orchestrate_docs_syntax_test.go` in full and list help markdown paths (`find . -name 'orchestrate.long.md' -o -name 'config.long.md'`).
  2. Update docs and long-help text keeping required strings and quoted examples parseable by doc syntax test.
  3. Run filmstrip/interactive terminal validations for: browser overlay borders, template completion `/orchestrate::template:`, bare `/orchestrate` direct picker flow, ESC stopping run with popup open, footer orchestration layout at 80/153 columns.
  4. Run each quality command in its own `bash` call without `;` or `&&`; fix regressions introduced by our changes; record unrelated pre-existing warnings by file/function in archive notes.
  5. Archive each closed B1–B10 section from `bugs.md` into `docs/archive/*.2026-12-23.md` with validation evidence, commit per fix, and make final commit with docs/archive/`bugs.md` cleanup so working tree is clean on `feat/orchestration-overhaul`.
- Tests: `go test -count=1 -race -timeout 60s ./core/commands -run 'TestOrchestrateDocs|TestDocs'` plus full package suites and `go build ./...`.
- Validation: all quality gates executed individually, full race test pass with timeouts, `git status` clean, `bugs.md` reduced to guidelines, all work on `feat/orchestration-overhaul` only.
```

## Plan updates and execution status

- Plan step 1: DONE — `core/commands/orchestrate_docs_syntax_test.go` read in full; help files located at `core/commands/help/orchestrate.long.md` and `core/commands/help/config.long.md`.
- Plan step 2: DONE — all 6 named docs, `docs/HOTKEYS.md`, and both long-help files updated; required and forbidden strings verified by tests. Additional code-traced checks aligned noninteractive selection, `allowed_tools`, and `delegate` role rules with actual implementation.
- Plan step 3: DONE — all 5 required terminal/filmstrip validations run with `-race` and verified on both `AgentFrame.Visible` (screen-order, includes overlays) and real terminal bytes replayed through `tui.NewTermEmulator` (`TermEmulator.Visible`), plus new dedicated Esc-with-popup-open filmstrip test.
- Plan step 4: DONE — `go vet`, `staticcheck`, `gocognit`, `gocyclo`, and `go test` suites each run in separate `bash` calls without `;` or `&&` chaining. Pre-existing complexity findings recorded below with file/function/scores; zero new/modified B11 functions exceed budgets.
- Plan step 5: DONE (B1–B10 and B12 were archived in their per-fix commits on `feat/orchestration-overhaul`; B11 archived here). `bugs.md` restored byte-identically to `git show f88426f4:bugs.md` (`git checkout f88426f4 -- bugs.md`; `git diff f88426f4 -- bugs.md` empty; `wc -l bugs.md` = `29`, last line `# To fix`).
- Added plan step 6 (issue found during `./...` gate, updated per `bugs.md` rules): root-cause and fix pre-existing flaky test `internal/filefind` `TestComplete_FDRescueBounded` that failed the first full `./... -race` run. Fixed and committed separately in `49b91df` before final B11 commit (details in §2 below), then re-ran `./...` to green.

---

## 1. Documentation and long-help updates

All 8 files updated to match verified code behavior across B1–B10 and B12:

| File | What changed |
|---|---|
| `core/commands/help/orchestrate.long.md` | Clean Tab completions (`template:<id>`, no double colon, no placeholder rows); effective template set including built-in `default` (`orchestrator`/`executor`/`reviewer`, all `model: main`) and user overrides; `/orchestrate` direct flow (template picker → objective prompt → run) vs `/orchestrate:manage` (`/orchestrator` alias) management menu; `/orchestrate:new`, `:resume`, `:delete`, `:steer`, `:browser`, `:templates`, `:roles`; `entry_role` resolution and precedence (template `entry_role` → `orchestrator.defaults.entry_role` → `orchestrator`, validated via `ResolveEntryRole`); `model: main` sentinel (uses active main model/provider, exempt from role model heal); case-insensitive role names normalized to lowercase with duplicate-case rejection; role prompt precedence and composition (inline `prompt` > prompt file > built-in role focus; coordinator hub/specialist base prompts plus role instructions); coordinator default read-only tools and explicit non-empty `allowed_tools` override; `delegate` roster excluding `coordinatorRole()` (and `managedRoles` excluding both coordinator and `"orchestrator"`); hub 6-stage workflow and specialist `STATUS:` handoff contract (`PASS`/`APPROVE`, `ISSUES`/`CHANGES_REQUESTED`, `BLOCKED`, `INCOMPLETE:`); `+` add / `-` delete in pickers with `NonDeletable` protection on built-in, Legacy, and `+ New template` rows; picker initial highlight (`default` or configured `default_template`); noninteractive selection rules (`default_template`, empty user `orchestrator.templates` → legacy selection, else error listing user template IDs); idle summarize (`idle_summarize_seconds`, default 300s, `0` disables, YAML-only); `SessionID` fallback and `x-opencode-session` header for OpenCode providers; live footer role rows (spinner next to role name, tokens, branch line, right-aligned provider/model/thinking/quota, per-provider last-good quota cache); Esc hard-stop behavior (`cancelled` outcomes, `⏹ orchestration stop requested (Esc)` flash, snapshot marked finished, draft preserved, popup closed). All 8 `Examples:` lines and `Aliases:` trailer preserved unchanged. |
| `core/commands/help/config.long.md` | Updated `Orchestrator settings` rows: `Orchestrator`, `Templates`, `default_template`, `Request role` (`defaults.entry_role`), role wizard (`name → model → thinking → prompt`, raw whitespace rejected, stored lowercase, `main` model supported, provider inherited from main model for `main` or required model match rules), `+`/`-` management and `NonDeletable` rows. |
| `docs/CONFIGURATION.md` | Updated `orchestrator` YAML block comments and `## Orchestrator and named templates` (built-in `default` template, `entry_role` precedence and `GOA_ORCHESTRATOR_DEFAULTS_ENTRY_ROLE`, `model: main`, case-insensitive roles, prompt/tool resolution, `idle_summarize_seconds` YAML-only semantics including why pointer fields are not bound by env walk); noninteractive template selection rules stated against user `orchestrator.templates` map. |
| `docs/COMMANDS.md` | Updated `/orchestrate` section: direct flow, `/orchestrate:manage` (`/orchestrator`), clean completions vs parser-accepted legacy syntax, picker `+`/`-` and `NonDeletable`, built-in `default` and `default_template`, exact noninteractive behavior, `entry_role` and `main` sentinel. |
| `docs/WEBUI.md` | Updated `## 7. Orchestration and templates in WebUI` bullets for direct run vs manage definitions, templates/`default_template`/`entry_role`, `model: main`, and Esc stop semantics. |
| `docs/HOTKEYS.md` | Updated `Esc` row (hard stop for running models and orchestration, closes popup first per popup routing then stops active run), `Ctrl+X` (`ctrl+x` orchestration cancel kept), picker `+`/`-` rows and `NonDeletable` note, and `### Esc — hard stop for running models (including orchestration)` section. |
| `docs/ORCHESTRATOR.md` | Updated quick start, `## Templates` (`model: main`, built-in `default`, effective templates vs user `orchestrator.templates`), `### Template selection syntax` (kept `:template:<id>` and clean Tab completion explanation), `### Selection matrix` (initial highlight, `+`/`-`, `NonDeletable`, exact noninteractive rules), `### Topology precedence` (`entry_role` precedence, `ResolveEntryRole` lowercase canonical fallback to `orchestrator`, `coordinatorRole()` `"orchestrator"` for fanout/pipeline, `runHub` fanout fallback only when coordinator role missing), `### Template editor and /config CRUD` (`Orchestrate manage:`, `/config` rows, role wizard steps and lowercase storage, `main` validation, `+`/`-`), merge table (`defaults.entry_role`, `defaults.idle_summarize_seconds`), env overrides (`GOA_ORCHESTRATOR_DEFAULTS_ENTRY_ROLE` supported; pointer `idle_summarize_seconds` YAML-only), startup validation (`main` exempt from model heal/`Validate`, duplicate case roles, `idle_summarize_seconds >= 0`, effective `default_template` validation), Roles section (case-insensitive normalization, `entry_role`, `main` provider rule), role options (prompt precedence/composition for coordinators and specialists, `toolsForRole`/`ExactAllowedTools` behavior for omitted and non-empty `allowed_tools`, idle summarize resolution, `SessionID`/`x-opencode-session`), hub 6 stages + handoff contract (`STATUS:` labels and synonyms), `### Footer during orchestration`, browser box geometry and keys, new `## Stopping with Esc` before `## Steering` (`Ctrl+x` retained). All 5 required quoted snippets and 5 required heading/syntax strings preserved. |
| `docs/USER-GUIDE.md` | Updated orchestration bullet list, Hub Topology, Fanout managed roles, YAML example, manage prose + idle summarize, Command Reference (direct `/orchestrate` flow, `/orchestrate:manage`, `/orchestrator` alias, clean completions, picker `+`/`-`/built-in `default`, exact noninteractive rule, `model: main` qualifier), Live Run View (B10 footer, browser box/keys, `#### Stopping an Orchestration with Esc`), env table row `GOA_ORCHESTRATOR_DEFAULTS_ENTRY_ROLE`. All 7 required syntax snippets preserved. |

### Required doc contract strings

`core/commands/orchestrate_docs_syntax_test.go` passed: legacy parser forms (`:template:<id>`, `/orchestrate:template:build-review`, `/orchestrate :template:review`, `/orchestrate new :template:review`, `/orchestrate:new:template=review,objective=Review auth`, `/orch:template:review`, `/orch:resume:id=happy.hare`, `/orchestrate:steer:id=orchestrator,message=staying on scope`) remain documented as parser-accepted examples, while completions emit clean `template:<id>` without double colons or placeholders.

---

## 2. Issues found during B11 and how they were fixed

All issues discovered during B11 work (doc fact-checking, formatting, and full `./...` validation) were investigated against code and fixed before closing.

1. **Doc claim vs `delegateRoles` code mismatch (caught by reading code before commit).**
   - Draft text said `delegate` offers roles excluding the coordinator and `"orchestrator"`.
   - Code trace: `delegateRoles` and `specialistRoleRoster` (`internal/app/orchestrator_adapter.go:541`, `internal/app/orchestrator_prompt.go:99`) exclude only `coordinatorRole()`. For non-hub or default hub `coordinatorRole() == "orchestrator"`, so `"orchestrator"` is excluded; with a custom hub `entry_role` (e.g. `lead`), `coordinatorRole()` is `"lead"`, so `"orchestrator"` **is** a delegate-able role. `managedRoles()` separately excludes both `coordinatorRole()` and `"orchestrator"`.
   - Fix: corrected `core/commands/help/orchestrate.long.md` and documented exact `delegateRoles` vs `managedRoles` sets in `docs/ORCHESTRATOR.md`.

2. **Doc claim vs `toolsForRole` code mismatch for empty `allowed_tools` (caught by reading code before commit).**
   - Draft text said explicitly empty `allowed_tools: []` with `ExactAllowedTools: true` yields zero pool tools on the coordinator.
   - Code trace: `toolsForRole` (`internal/app/orchestrator_prompt.go:32`) checks `len(allowed) > 0`. Omitted or empty `allowed_tools` has `len == 0`, so coordinator gets read-only pool intersection (`glob, grep, lsp, read, read_media_file, search, smartsearch, webfetch`) and specialists get pool tools (`nil` allowed list). Only a non-empty list overrides verbatim.
   - Fix: corrected `core/commands/help/orchestrate.long.md` and `docs/ORCHESTRATOR.md` to describe exact `len(allowed) > 0` semantics.

3. **Doc claim on noninteractive template selection fallback (caught by reading `selectNonInteractiveTemplate`).**
   - Code trace (`core/commands/orchestrate_template.go:97–108`): `selectNonInteractiveTemplate` tests `len(oCfg.Templates) == 0` on the **user-defined** `orchestrator.templates` map, not the effective merged map (which always contains built-in `default`). So noninteractive runs with no `default_template` and no user templates use legacy roles/active model; built-in `default` is auto-selected noninteractively only when `default_template: "default"`.
   - Fix: aligned all 5 places stating noninteractive selection (`orchestrate.long.md`, `docs/CONFIGURATION.md`, `docs/COMMANDS.md`, `docs/ORCHESTRATOR.md`, `docs/USER-GUIDE.md`).

4. **Doc phrasing on cancelled snapshot status (caught against `Runtime` event handling).**
   - `EventAgentFinished` sets per-agent status `AgentCancelled` (`"cancelled"`), while `EventRunFinished` sets run snapshot `Finished = true` (not a string status `"cancelled"`).
   - Fix: wording in `orchestrate.long.md` corrected to describe per-agent `cancelled` outcome and finished run snapshot precisely.

5. **Documented `GOA_ORCHESTRATOR_DEFAULTS_ENTRY_ROLE` env override not pinned by config test.**
   - Code trace: `walkStructForEnv` (`config/loader_overrides.go:112`) uses yaml tag names and handles `String` fields, so `GOA_ORCHESTRATOR_DEFAULTS_ENTRY_ROLE` binds to `Defaults.EntryRole` (`string`), whereas `IdleSummarizeSeconds` (`*int`, `reflect.Pointer`) is skipped by `setFieldFromEnv` (YAML-only).
   - Fix: extended `config/orchestrator_docs_semantics_test.go` `TestOrchestratorEnvOverridesMatchDocs` (`t.Setenv("GOA_ORCHESTRATOR_DEFAULTS_ENTRY_ROLE", "lead")` + assertion `o.Defaults.EntryRole == "lead"`), passing with `-race`.

6. **Markdown block indentation drift from fuzzy `edit` indentation preservation.**
   - Found extra 1-space indent / orphan indented lines in `docs/CONFIGURATION.md` YAML block and role-wizard block in `docs/ORCHESTRATOR.md`.
   - Fix: replaced exact line ranges with `indent_mode: "as-is"` and re-read the files to verify exact indentation. Verified via doc syntax/help tests and full test suites.

7. **Flaky pre-existing test `internal/filefind` `TestComplete_FDRescueBounded` failed full `./...` race gate (found during B11 `./...` validation; fixed and committed separately in `49b91df`).**
   - **Exact failure**: first `go test -count=1 -race -cover -timeout 240s ./...` failed only `internal/filefind` with `b49_test.go:116: got []filefind.Entry(nil), want [a/b/c/target.txt]` (all other packages `ok`).
   - **Reproduction in isolation (RED before edit)**: `go test -count=10 -race -timeout 60s -v -run 'TestComplete_FDRescueBounded' ./internal/filefind` failed 5 of 10 iterations, each failing run taking ~`0.26s` vs ~`0.15s` on passing runs — pointing directly at the `250 ms` deadline.
   - **Byte/code path trace**:
     - `b49_test.go` called `New(root).Complete("target")` without `.WithTimeout(...)`, leaving `s.budget == 0` so `fdCandidates` (`internal/filefind/filefind.go:194-197`) fell back to production `fdTimeout = 250 * time.Millisecond` (`filefind.go:31`).
     - The fake `fd` stub installed by `fakeFDLogging` (`b49_test.go:35-39`) is a `/bin/sh` script running `for a in "$@"; do echo "$a" >> <log>; done` (~20 args → ~20 separate file open/append/close cycles) followed by a heredoc `cat`.
     - Under `-race` on macOS, shell spawn + ~20 log file appends frequently exceeded 250 ms; `context.WithTimeout` then cancelled `exec.CommandContext` (`filefind.go:198,255`), `cmd.Output()` returned `signal: killed`, `fdCandidates` returned `nil` (`filefind.go:201-202`), and `Complete` returned `[]filefind.Entry(nil)`.
     - Production `fdTimeout` is intentional B49 policy pinned by `TestComplete_FDSlowButWithinBudget` (`b54_test.go:30-35`). `Search.WithTimeout` doc (`filefind.go:71-76`) and `filefind_test.go:274-279` already establish that tests asserting rescue results must pass `.WithTimeout(5 * time.Second)` so assertions depend on contract rather than machine load. B54 commit `d9753f89` updated `filefind_test.go` and `b54_test.go` but missed `b49_test.go:114`. Checked all other `fakeFDLogging`/`fakeFD` callers: every other one is answered by the shallow `readDirCandidates` pass or explicitly tests default budget cutoff, so only this test had the hazard.
   - **Minimal fix (`49b91df`)**: `b49_test.go` now calls `New(root).WithTimeout(5 * time.Second).Complete("target")` with an explanatory comment and `"time"` import. Production code and the 250 ms interactive cap untouched.
   - **GREEN verification**: `go test -count=50 -race -timeout 120s -run 'TestComplete_FDRescueBounded' ./internal/filefind` → `ok github.com/pijalu/goa/internal/filefind 8.647s` (50/50 pass); `go test -count=1 -race -cover -timeout 120s ./internal/filefind` → `ok` (89.2%); full `./...` re-run passed (`exit 0`).

8. **Temporary diagnostic log line cleanup.**
   - A temporary `t.Logf` used to capture `AgentFrame.Visible` browser box lines was removed completely from `internal/app/orchestrator_browser_filmstrip_test.go`; verified `git diff -- internal/app/orchestrator_browser_filmstrip_test.go` is empty (file byte-identical to `HEAD`) and re-ran `TestOrchestratorBrowserOverlayFilmstrip` pristine (PASS).

---

## 3. Documentation and build tests

Each command run in its own `bash` call:

| Command | Result |
|---|---|
| `go test -count=1 -race -timeout 60s ./core/commands -run 'TestOrchestrateDocs\|TestDocs'` | PASS — `ok github.com/pijalu/goa/core/commands` (3.478s) |
| `go test -count=1 -race -timeout 60s ./core/commands -run 'TestOrchestrateLongHelp\|TestOrchestrateHelp\|TestOrchestrateDocumented\|TestOrchestrateDemo'` | PASS — `ok` (2.172s) |
| `go test -count=1 -race -timeout 60s ./core/commands -run 'TestOrchestrateDocs\|TestDocs\|TestOrchestrateLongHelp\|TestOrchestrateHelp\|TestOrchestrateDocumented\|TestOrchestrateDemo'` | PASS — `ok github.com/pijalu/goa/core/commands 2.286s` |
| `go build ./...` | PASS — exit 0 |
| `go test -count=1 -race -timeout 60s ./config -run 'TestOrchestrator'` | PASS — `ok` (2.131s), includes extended `TestOrchestratorEnvOverridesMatchDocs` |
| Full `./docs`, `./core/commands/help`, `./core/commands` packages | PASS — in goal `verifyCommand` and `./...` suites below (`core/commands` 69.5% cov, `core/commands/help` 100.0% cov, `docs` 52.1% cov) |

---

## 4. Filmstrip / real terminal validations (Rule 5)

All 5 required filmstrip validations were run with `-race` against `uiScenario` in-process TUIs (deterministic spinner, single-goroutine event loop stepped by `RenderNow()`/`SendKey`). Screen-order assertions and excerpts below come from `AgentFrame.Visible` (top-to-bottom composited viewport, including overlay layers such as the completion popup) and `tui.NewTermEmulator` replay of actual terminal bytes written to the pty/writer.

### 4.1 Browser overlay borders and layout (B8)

- Command: `go test -count=1 -race -timeout 90s -v ./internal/app -run 'TestOrchestratorBrowserOverlayFilmstrip'`
- Result: PASS — `TestOrchestratorBrowserOverlayFilmstrip` (0.23s: `width=80` 0.10s, `width=153` 0.13s), `ok github.com/pijalu/goa/internal/app 3.045s` (pristine tree run).
- Test asserts exact `ansi.Width(line) == width` on every box row, `┌`/`┬`/`┐` top, `├`/`┼`/`┤` divider, `└`/`┴`/`┘` bottom with identical junction columns on all three border rows, padded right pane, footer inside box, zero chat leak inside overlay rows, and overlay closed via `q` through TUI.
- Real composited `frame.Visible[top:bot+1]` rows captured during validation (via a temporary `t.Logf` immediately removed; pristine re-run also PASS above):

Width 80 (`exact width 80` asserted on every line):
```text
┌──────────────────────────────┬───────────────────────────────────────────────┐
│ Orchestrator Runs            │ Run details                                   │
├──────────────────────────────┼───────────────────────────────────────────────┤
│ ▶ happy.hare running         │ happy.hare                                    │
│                              │ topology: fanout                              │
│                              │ status:   running                             │
│                              │ agents:   0                                   │
│                              │ updated:  2026-12-23 02:13                    │
│                              │ objective: refactor auth                      │
│                              │                                               │
│                              │ resume: /orchestrate:resume:id=happy.hare     │
│                              │ delete: /orchestrate:delete:id=happy.hare     │
│                              │ ↑↓ select · q/esc close                       │
│                              │                                               │
│                              │                                               │
│ loaded 02:13:56 · 1 run(s)                           ↑↓ select · q/esc close │
└──────────────────────────────┴───────────────────────────────────────────────┘
```

Width 153 (`exact width 153` asserted on every line):
```text
┌────────────────────────────────────────────────────────────┬──────────────────────────────────────────────────────────────────────────────────────────┐
│ Orchestrator Runs                                          │ Run details                                                                              │
├────────────────────────────────────────────────────────────┼──────────────────────────────────────────────────────────────────────────────────────────┤
│ ▶ happy.hare running                                       │ happy.hare                                                                               │
│                                                            │ topology: fanout                                                                         │
│                                                            │ status:   running                                                                        │
│                                                            │ agents:   0                                                                              │
│                                                            │ updated:  2026-12-23 02:13                                                               │
│                                                            │ objective: refactor auth                                                                 │
│                                                            │                                                                                          │
│                                                            │ resume: /orchestrate:resume:id=happy.hare                                                │
│                                                            │ delete: /orchestrate:delete:id=happy.hare                                                │
│                                                            │ ↑↓ select · q/esc close                                                                  │
│                                                            │                                                                                          │
│                                                            │                                                                                          │
│ loaded 02:13:56 · 1 run(s)                                                                                                    ↑↓ select · q/esc close │
└────────────────────────────────────────────────────────────┴──────────────────────────────────────────────────────────────────────────────────────────┘
```

### 4.2 Template completions without double colons or placeholders (B1)

- Command: `go test -count=1 -race -timeout 90s -v ./tui -run 'TestB1_OrchestrateTemplateCompletionFilmstrip'`
- Result: PASS — `TestB1_OrchestrateTemplateCompletionFilmstrip` (0.03s; both subtests PASS), `ok github.com/pijalu/goa/tui 1.526s`.

Real terminal screen replay (`TermEmulator` over written bytes) after typing `/orchestrate:template` (bottom 10 non-empty rows):
```text
╭──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────╮
│ TBLROW01 xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx    │
╰──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────╯
── Modifiers ──
› /orchestrate:template:build  run with orchestration template build
  /orchestrate:template:normal  run with orchestration template normal
────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
/orchestrate:template
────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
/test                                                                                                       coder │ YOLO
```

Legacy typed `/orchestrate::template:` after Tab acceptance — editor cleaned to `/orchestrate:template:build`, popup closed:
```text
────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
/orchestrate:template:build
────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
/test                                                                                                       coder │ YOLO
```

### 4.3 Bare `/orchestrate` direct template → objective → run flow and `/orchestrate:manage` (B7, B9)

- Command: `go test -count=1 -race -timeout 90s -v ./internal/app -run 'TestOrchestrateDirectFlow'`
- Result: PASS — `TestOrchestrateDirectFlow_Filmstrip` (0.18s: `width=80` 0.08s, `width=153` 0.10s), `ok github.com/pijalu/goa/internal/app 2.390s`.
- Also asserts `frame.Visible` screen-order (`assertManageMenuScreenOrder`) of `Orchestrate manage:` and `› new` / `templates` / `roles` / `request role (entry_role)` / `resume` / `browser` / `list` / `delete`.

Width 80 stages from filmstrip (`AgentFrame.Visible`):
```text
=== step 1: template-picker ===
Orchestration template:
search>
› ✓ default (built-in)                                                       hub
review                             hub; orchestrator  p2/m2  ; worker  p2/m2
Legacy roles / active model  use orchestrator.roles (or active model role syn…
+ New template                  create a template and return here to select it
↑↓ nav  /  type filter  /  enter  /  esc  /  + add / - delete

=== step 2: objective-prompt ===
Let's run a structured orchestration
─────────────────────────────────┨ Objective ┠──────────────────────────────────

=== step 3: run-started ===
╭──────────────────────────────────────────────────────────────────────────────╮
│ Started orchestration [hub] jolly.newt: Add rate limiting to auth endpoints  │
╰──────────────────────────────────────────────────────────────────────────────╯

=== step 4: manage-menu (Orchestrate manage) ===
Orchestrate manage:
search>
› new                     start a new orchestration (template → objective → run)
templates                  manage orchestration templates and built-in default
roles  manage global roles (name / provider / model / thinking / prompt / too…
request role (entry_role)     choose the role that receives the user objective
resume                                                  resume an existing run
browser                                  open the orchestrator browser overlay
list                                                             list all runs
delete                                                delete a run or all runs
(1 more)
↑↓ nav  /  type filter  /  enter  /  esc
```
Note: `Filmstrip.Render()` sorts `AddedLines` alphabetically per stage (which is why `+` lines above are reordered when taken from `film.Render()`); the test's screen-order check runs directly on `frame.Visible` top-to-bottom and passed, and the manage footer has **no** `+ add / - delete` hint while the template picker footer **does**.

### 4.4 ESC stopping an orchestration run with completion popup open (B6 — new filmstrip test)

- New test file: `internal/app/orchestrate_escape_filmstrip_test.go` (`TestOrchestrateEscapeStopsRun_Filmstrip`, table-driven: `hub` 80×30, `hub` 153×30, `fanout` 80×30, `pipeline` 100×30).
- What it drives on the real TUI pipeline:
  1. Starts a real blocking `orchestrator.Runtime` (`startBlockingEscapeRun`) for the given topology and binds it to `subs.orchActive`; wires `OnEscape` → `App.handleEscape`.
  2. Types `"/"` via `sc.engine.SendKey("/")` so the real completion popup is open (`sc.engine.AutoCompActive()` asserted true); captures before-stage on both `AgentFrame.Visible` and `TermEmulator`.
  3. Sends `sc.engine.SendKey("escape")` through the TUI key routing; asserts popup closes **and** orchestration is cancelled (not swallowed by popup).
  4. Waits for `<-rt.Done()` (2s timeout), drains `rt.Events()` after channel close, calls `ApplySync(func(){})` + `RenderNow()`, captures after-stage on both `AgentFrame.Visible` and `TermEmulator` rows.
  5. Asserts: draft `"/"` preserved in editor; popup gone; `"orchestration stop requested (Esc)"` present in both `AgentFrame.Visible` and `TermEmulator` visible rows; no `"crashed"` text anywhere on screen; no `/orchestrate:manage` leftover popup; `EventRunFinished` has `cancelled == true` and `ok == false`; at least one `EventAgentFinished` has `outcome == "cancelled"`; zero `EventAgentFinished` with `outcome == "crashed"`; no `DELEGATION FAILED` text in orchestrator/executor chat output.
- Commands and results (each in its own `bash` call):
  - `go test -count=1 -race -timeout 90s -v ./internal/app -run 'TestOrchestrateEscapeStopsRun_Filmstrip'` → PASS — `TestOrchestrateEscapeStopsRun_Filmstrip` (0.32s: `hub-80cols` 0.08s, `hub-153cols` 0.09s, `fanout-80cols` 0.07s, `pipeline-100cols` 0.08s), `ok github.com/pijalu/goa/internal/app 2.489s`.
  - `go test -count=1 -race -timeout 90s -v ./internal/app -run 'TestOrchestrateEscapeStopsModels|TestEditorEscape'` → PASS — `TestOrchestrateEscapeStopsModels` (0.11s: `hub_escape_via_TUI_stops_run` 0.04s, `hub_escape_via_TUI_with_completion_popup_open_stops_run` 0.04s, `pipeline_rt.Cancel_stops_in-flight_agents` 0.03s), `ok github.com/pijalu/goa/internal/app 2.940s`.

Real screen excerpt (hub, width 80 — identical on `AgentFrame.Visible` and `TermEmulator` byte-stream replay):

Before ESC (popup open, run active in background):
```text
── Most Used ──
› /orchestrate
  /orchestrate:manage
────────────────────────────────────────────────────────────────────────────────
/
────────────────────────────────────────────────────────────────────────────────
.                                                                             │
```

After ESC (popup closed, stop flash in chat, draft `/` intact):
```text
Run hub orchestration for objective X
╭──────────────────────────────────────────────────────────────────────────────╮
│ ⏹ orchestration stop requested (Esc)                                         │
╰──────────────────────────────────────────────────────────────────────────────╯
────────────────────────────────────────────────────────────────────────────────
/
────────────────────────────────────────────────────────────────────────────────
.                                                                             │
```

Width 153 after ESC (box padded to exact width, popup gone, draft `/` intact):
```text
Run hub orchestration for objective X
╭───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────╮
│ ⏹ orchestration stop requested (Esc)                                                                                                                  │
╰───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────╯
─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
/
```

Fanout 80 and pipeline 100 after ESC show `Run fanout orchestration for objective X` and `Run pipeline orchestration for objective X` respectively with the same boxed `⏹ orchestration stop requested (Esc)` flash, zero popup lines, and `cancelled:true, ok:false` / `outcome:"cancelled"` events.

### 4.5 Footer orchestration role rows with branch, thinking, spinner, and per-provider quota at 80/153 (B10)

- Command: `go test -count=1 -race -timeout 90s -v ./internal/app -run 'TestOrchestratorFooter_Filmstrip'`
- Result: PASS — `TestOrchestratorFooter_FilmstripLayoutBranchQuotaSpinner` (0.09s: `width=80` 0.04s, `width=153` 0.05s), `ok github.com/pijalu/goa/internal/app 2.261s`.

Real footer screen lines (top-to-bottom) at width 80:
```text
Stage 1 (active, YOLO):
/srv/goa (⎇ feat/orchestration)                                    coding │ YOLO
⟳ Orchestrator: ↑118.2K ↓3.9K             (kimi-code) k3-1-pro • xhigh [42%|18%]
  Executor: ↑5.0K ↓1.2K          (opencode-go) deepseek-v4-1-flash • xhigh [15%]

Stage 2 (quota/mode refresh → PLAN):
/srv/goa (⎇ feat/orchestration)                                    coding │ PLAN
⟳ Orchestrator: ↑118.2K ↓3.9K             (kimi-code) k3-1-pro • xhigh [55%|20%]
  Executor: ↑5.0K ↓1.2K          (opencode-go) deepseek-v4-1-flash • xhigh [25%]

Stage 3 (run ended → normal chrome):
────────────────────────────────────────────────────────────────────────────────
/srv/goa (⎇ feat/orchestration)                                    coding │ PLAN
                                                                            no-model
```

Real footer screen lines at width 153:
```text
Stage 1:
/srv/goa (⎇ feat/orchestration)                                                                                                             coding │ YOLO
⟳ Orchestrator: ↑118.2K ↓3.9K                                                                                      (kimi-code) k3-1-pro • xhigh [42%|18%]
  Executor: ↑5.0K ↓1.2K                                                                                   (opencode-go) deepseek-v4-1-flash • xhigh [15%]

Stage 2:
/srv/goa (⎇ feat/orchestration)                                                                                                             coding │ PLAN
⟳ Orchestrator: ↑118.2K ↓3.9K                                                                                      (kimi-code) k3-1-pro • xhigh [55%|20%]
  Executor: ↑5.0K ↓1.2K                                                                                   (opencode-go) deepseek-v4-1-flash • xhigh [25%]
```

Confirms requested B10 behavior: top line carries location/branch on the left and mode on the right; spinner (`⟳`) sits immediately left of the busy role profile (`Orchestrator`); provider/model/thinking/quota sit right-aligned to full width with per-provider quota (`[42%|18%]` for `kimi-code`, `[15%]` for `opencode-go`).

---

## 5. Quality gates (each executed in its own separate `bash` call — never `;` or `&&`)

Budgets: TUI ≤18 cognitive / ≤12 cyclo; config ≤20 cognitive / ≤12 cyclo; other logic (`plugins`, `internal/app`, `core/...`, etc.) ≤15 cognitive / ≤12 cyclo.

| Gate | Exact command | Result |
|---|---|---|
| Go vet | `go vet ./...` | PASS — exit 0, no output (run twice: before `filefind` test fix and again on final tree after `49b91df`) |
| Staticcheck | `/opt/homebrew/bin/staticcheck ./...` (`staticcheck ./...` — binary installed at `/opt/homebrew/bin/staticcheck`) | PASS — exit 0, no output (both runs) |
| Cognitive complexity | `gocognit -over 15 .` | Non-zero exit (1) solely for pre-existing functions listed in §5.2; **ZERO** B11 new or modified functions listed |
| Cyclomatic complexity | `gocyclo -over 12 .` | Non-zero exit (1) solely for pre-existing functions listed in §5.2; **ZERO** B11 new or modified functions listed |
| Goal race + coverage suites | `go test -count=1 -race -cover -timeout 600s ./config ./core/orchestrator ./internal/agentic ./core/commands ./tui ./tui/orchestrator ./plugins ./internal/app` | PASS — exit 0, all 8 packages `ok` (see §5.3; touched packages `config`, `core/commands`, `internal/app` all run here with `-race -cover`, and `internal/filefind` run directly with `-race -cover`) |

### 5.1 Complexity scores of new/modified B11 functions (measured with `gocognit` / `gocyclo` without `-over`)

Measured via separate calls `gocognit internal/app/orchestrate_escape_filmstrip_test.go config/orchestrator_docs_semantics_test.go` and `gocyclo internal/app/orchestrate_escape_filmstrip_test.go config/orchestrator_docs_semantics_test.go`.

| Function | File | Cognitive | Cyclomatic | Budget |
|---|---|---|---|---|
| `drainEscapeRunEvents` | `internal/app/orchestrate_escape_filmstrip_test.go:58` | 12 | 7 | ≤15 / ≤12 |
| `assertEscapeFilmstripAfter` | `internal/app/orchestrate_escape_filmstrip_test.go:94` | 7 | 8 | ≤15 / ≤12 |
| `assertEscapeCancelledOutcomes` | `internal/app/orchestrate_escape_filmstrip_test.go:121` | 7 | 7 | ≤15 / ≤12 |
| `linesContain` | `internal/app/orchestrate_escape_filmstrip_test.go:30` | 3 | 3 | ≤15 / ≤12 |
| `assertEscapeFilmstripBefore` | `internal/app/orchestrate_escape_filmstrip_test.go:81` | 3 | 4 | ≤15 / ≤12 |
| `trimNonEmptyLines` | `internal/app/orchestrate_escape_filmstrip_test.go:39` | 3 | 3 | ≤15 / ≤12 |
| `escapeFilmstripTermRows` | `internal/app/orchestrate_escape_filmstrip_test.go:18` | 2 | 3 | ≤15 / ≤12 |
| `runEscapeFilmstripCase` | `internal/app/orchestrate_escape_filmstrip_test.go:139` | 2 | 4 | ≤15 / ≤12 |
| `TestOrchestrateEscapeStopsRun_Filmstrip` | `internal/app/orchestrate_escape_filmstrip_test.go:186` | 1 | 2 | ≤15 / ≤12 |
| `TestOrchestratorEnvOverridesMatchDocs` (modified by +1 env check) | `config/orchestrator_docs_semantics_test.go:50` | 8 | 11 | ≤20 / ≤12 (also ≤15 / ≤12) |

Every new/modified B11 function is well within budget. Documentation-only files add no functions.

### 5.2 Pre-existing `gocognit -over 15 .` / `gocyclo -over 12 .` findings (untouched by B11, recorded per Rule 6)

Fresh outputs after `49b91df` and with `orchestrator_browser_filmstrip_test.go` byte-identical to `HEAD`.

**Production functions** (4; scores unchanged from B7/B10 baselines except `handleChatEvent` cyclo-only):

| File:line | Function | Cognitive | Cyclomatic | Budget check |
|---|---|---|---|---|
| `internal/app/doctor_cli.go:39` | `runDoctorConsole` | 22 | 15 | Over budget 15/12 — pre-existing, untouched by B11 |
| `core/orchestrator/runtime_loop.go:17` | `(*Runtime).runOrchestratorLoop` | 18 | ≤12 | Over cognitive budget 15 — pre-existing, untouched by B11 |
| `internal/app/events_control.go:173` | `(*App).handleChatEvent` | ≤15 | 13 | Over cyclo budget 12 — pre-existing, untouched by B11 |
| `config/config_validate.go:670` | `validateRoles` | 17 | ≤12 | **Within** config budget 20/12 (listed only because global flag is `-over 15`) |

**Test / test-helper functions with cognitive > 15** (38 test/helper entries from `gocognit -over 15 .`; `cyclo` shown exact where >12 in `gocyclo -over 12 .`, else `≤12`). Combined with the 3 production functions reported by `gocognit` (`runDoctorConsole`, `runOrchestratorLoop`, `validateRoles`; `handleChatEvent` has cognitive ≤15 so is reported only by `gocyclo`), this accounts for all 41 lines of `gocognit -over 15 .`:

| File:line | Function | Cog | Cyclo | Prior archive note |
|---|---|---|---|---|
| `core/orchestrator/cancellation_test.go:20` | `TestRuntimeCancel_OutcomesReportCancelledNotCrashed` | 62 | 23 | pre-existing (B6 test; noted in B7/B10 archives) |
| `core/commands/config_orchestrator_templates_more_test.go:449` | `TestTemplateCRUDPersistsYAMLAndHonorsHigherLayerOverrides` | 53 | 28 | pre-existing |
| `core/commands/orchestrate_template_input_test.go:254` | `TestOrchestrateTemplateCompletions` | 53 | 23 | pre-existing |
| `core/commands/orchestrator_template_store_test.go:91` | `TestSaveOrchestratorTemplateDraftSingleWriteAndValidation` | 48 | 25 | pre-existing |
| `core/commands/orchestrate_template_test.go:538` | `TestOrchestrateCommandInteractiveTemplatePicker` | 48 | 29 | pre-existing |
| `core/orchestrator/hub_workflow_contract_test.go:50` | `TestHubWorkflow_DelegateReviewReworkSynthesize` | 41 | 32 | B4+B5 test (noted in B7/B10 archives) |
| `core/commands/orchestrate_template_test.go:184` | `TestResolveOrchestrateDefaultAndSelectionRules` | 39 | 24 | pre-existing |
| `core/commands/orchestrator_template_store_test.go:242` | `TestDeleteAndDefaultOrchestratorTemplatesAtomicSaves` | 39 | 23 | pre-existing |
| `core/commands/orchestrate_template_test.go:437` | `TestOrchestrateCommandNewRunsWithTemplatesViaRun` | 38 | 14 | pre-existing |
| `internal/app/orchestrator_browser_filmstrip_test.go:112` | `assertOverlayFrameBox` | 37 | 34 | B8 helper (noted in B7/B10 archives) |
| `core/commands/orchestrate_template_test.go:271` | `TestResolveOrchestrateLegacyAndActiveModelCompatibility` | 33 | 18 | pre-existing |
| `internal/app/orchestrator_wire_prompt_test.go:79` | `TestWirePrompt_OrchestratorAndRolePrompts` | 32 | 25 | B4+B5 test (noted in B7/B10 archives) |
| `core/orchestrator/run_provenance_test.go:395` | `TestReplaySnapshot_MalformedSnapshotDataFailsExplicitly` | 30 | 15 | pre-existing |
| `tui/orchestrate_completion_filmstrip_test.go:37` | `TestB1_OrchestrateTemplateCompletionFilmstrip` | 28 | 14 | B1 TUI filmstrip test (pre-existing; noted in B7/B10 archives) |
| `internal/app/config_repair_test.go:71` | `TestLoadConfigDiagnosticConsoleRouting` | 28 | 13 | pre-existing |
| `internal/app/orchestrator_browser_filmstrip_test.go:21` | `TestOrchestratorBrowserOverlayFilmstrip` | 28 | ≤12 | B8 filmstrip test (noted in B7/B10 archives) |
| `tui/orchestrator/browser_test.go:77` | `TestBrowser_ExactBoxGeometryWidthsAndStates` | 28 | ≤12 | B8 test (noted in B10 archive) |
| `core/commands/orchestrate_template_picker_flow_test.go:156` | `TestOrchestratePickerPlusNewTemplateFullFlowPreselectsAndWaitsForRun` | 27 | 30 | B9 test (noted in B7/B10 archives) |
| `tui/orchestrator/browser_test.go:175` | `assertBrowserBoxGeometry` | 27 | 20 | B8 helper (noted in B10 archive) |
| `core/commands/config_orchestrator_templates_test.go:198` | `TestConfigMenu_EditTemplateIsolationCancelSaveAndImmutableID` | 27 | 30 | pre-existing |
| `core/orchestrator/run_provenance_test.go:127` | `TestRuntime_PersistsResolvedSnapshotBeforeAgentsExecute` | 26 | 17 | pre-existing |
| `core/router_test.go:407` | `TestRouterParseSpaceBeforeColonHead` | 26 | ≤12 | pre-existing |
| `core/commands/orchestrate_template_picker_flow_test.go:267` | `TestOrchestratePickerNewTemplateCancelPathsCreateNeitherTemplateNorRun` | 25 | 13 | B9 test (noted in B7/B10 archives) |
| `core/commands/orchestrate_template_picker_flow_test.go:338` | `TestOrchestratePickerWithEmptyCatalogEndToEnd` | 24 | 16 | pre-existing |
| `internal/app/orchestrate_snapshot_resume_test.go:596` | `TestOrchestratorAdapter_RestoredSnapshotBindingsReachPoolAndHandles` | 24 | 26 | pre-existing |
| `core/commands/orchestrate_template_picker_delete_test.go:110` | `TestOrchestratePickerDeleteSentinelsScripted` | 22 | 23 | B9 test (noted in B10 archive) |
| `internal/app/orchestrate_snapshot_resume_test.go:524` | `TestOrchestrate_ResumeMalformedSnapshotFailsBothPathsWithoutBuilding` | 20 | ≤12 | pre-existing |
| `internal/app/orchestrate_snapshot_resume_test.go:285` | `TestOrchestrate_NewRunPersistsTemplateProvenanceAndResolvedConfig` | 20 | 23 | pre-existing |
| `core/commands/orchestrator_template_shared_test.go:28` | `TestSharedTemplateWizardUsedByConfigAndOrchestrate` | 18 | 20 | pre-existing |
| `core/commands/config_orchestrator_templates_test.go:107` | `TestConfigMenu_CreateTemplateViaSharedEditorDraftThenSave` | 18 | 24 | pre-existing |
| `core/commands/orchestrate_template_picker_delete_test.go:227` | `TestOrchestratePickerRealSelectorKeysAddAndDelete` | 17 | 17 | B9 test (noted in B10 archive) |
| `core/commands/orchestrate_template_test.go:131` | `TestResolveOrchestrateTemplateBindingsGlobalsAndIsolation` | 17 | 17 | pre-existing |
| `core/orchestrator/role_case_test.go:58` | `TestRuntime_HubWithCapitalizedRolesRunsHubLoop` | 17 | ≤12 | B2+B3 test (noted in B7/B10 archives) |
| `config/orchestrator_template_test.go:143` | `TestOrchestratorTemplateValidationPaths` | 17 | ≤12 | **Within** config cognitive budget 20 (test) |
| `core/commands/orchestrate_template_input_test.go:180` | `TestOrchestrateRouterAliasAndColonTemplateForms` | 16 | ≤12 | pre-existing |
| `config/orchestrator_template_test.go:210` | `TestValidateOrchestratorTemplateBindingsForUse` | 16 | ≤12 | **Within** config cognitive budget 20 (test) |
| `core/commands/config_orchestrator_templates_more_test.go:338` | `TestConfigMenu_DefaultSetClearAndDeleteConfirmationFlows` | 16 | 17 | pre-existing |
| `core/commands/orchestrate_router_parse_test.go:17` | `TestOrchestrateTemplateFormsThroughCommandRouter` | 16 | ≤12 | pre-existing |

**Test / test-helper functions with cyclomatic > 12 and cognitive ≤ 15** (5 additional entries from `gocyclo -over 12 .` not already listed in the tables above; `handleChatEvent` is already in the production table):

| File:line | Function | Cog | Cyclo | Note |
|---|---|---|---|---|
| `internal/agentic/agent_sessionid_test.go:60` | `TestAgentStreamStampsSessionIDFallback` | ≤15 | 15 | B3 test (noted in B7/B10 archives) |
| `core/orchestrator/run_provenance_test.go:351` | `TestReplaySnapshot_OldLogsFallBackSafely` | ≤15 | 15 | pre-existing (noted in B10 archive) |
| `internal/app/orchestrate_snapshot_resume_test.go:450` | `assertResumedMatchesOriginal` | ≤15 | 14 | pre-existing (noted in B10 archive) |
| `core/orchestrator/run_provenance_test.go:513` | `TestRuntime_ResumeRestoresSnapshotOntoPrebuiltRuntime` | ≤15 | 14 | pre-existing (noted in B10 archive) |
| `multiagent/agent_pool_idle_summarize_test.go:57` | `TestAgentPool_EphemeralIdleSummarizeOverrideRunsAfterIdle` | ≤15 | 13 | B12 test (noted in B10 archive list) |

Also note the TUI cognitive budget (≤18) on pre-existing TUI test functions (`TestB1_OrchestrateTemplateCompletionFilmstrip` 28, `TestBrowser_ExactBoxGeometryWidthsAndStates` 28, `assertBrowserBoxGeometry` 27 in `tui`/`tui/orchestrator`): all three are pre-existing tests from earlier milestones (B1/B8), not modified by B11, and were already recorded in B7/B10 archives. B11 intentionally did not refactor unrelated pre-existing tests (`fix` scope discipline; per-fix diffs stayed focused).

### 5.3 Full race + coverage suites

1. **Goal `verifyCommand` / touched packages with `-race -cover`** (run in its own `bash` call with 300s wrapper timeout):
   Command: `go test -count=1 -race -cover -timeout 600s ./config ./core/orchestrator ./internal/agentic ./core/commands ./tui ./tui/orchestrator ./plugins ./internal/app`
   Result: PASS — exit 0, wall duration 79.95s:

   | Package | Time | Coverage |
   |---|---|---|
   | `github.com/pijalu/goa/config` | 10.727s | 85.9% |
   | `github.com/pijalu/goa/core/orchestrator` | 4.022s | 84.5% |
   | `github.com/pijalu/goa/internal/agentic` | 15.790s | 87.1% |
   | `github.com/pijalu/goa/core/commands` | 11.982s | 69.5% |
   | `github.com/pijalu/goa/tui` | 19.290s | 79.8% |
   | `github.com/pijalu/goa/tui/orchestrator` | 4.465s | 88.7% |
   | `github.com/pijalu/goa/plugins` | 21.725s | 79.8% |
   | `github.com/pijalu/goa/internal/app` | 72.232s | 69.1% |

   Touched B11 Go packages are `config`, `core/commands`, and `internal/app` (plus `internal/filefind` test-only change committed in `49b91df`, run directly with `-race -cover`: `ok github.com/pijalu/goa/internal/filefind 2.077s coverage: 89.2%`). All are covered by `-race -cover`.

2. **Full repository `./...` race + coverage suite**:
   - First run: `go test -count=1 -race -cover -timeout 240s ./...` (bash wrapper timeout 300s) → exit 1 after 94.81s: **only** `internal/filefind` failed (`TestComplete_FDRescueBounded`); all other ~95 test packages passed. Root cause traced and fixed in `49b91df` (§2 item 7).
   - Re-run after `49b91df` (in its own `bash` call with 300s wrapper timeout): `go test -count=1 -race -cover -timeout 240s ./...` → **PASS, exit 0**, wall duration **74.71s**. Every package with tests reported `ok`. Selected coverage figures from this passing run:
     - `config` 85.9%, `core` 76.8%, `core/commands` 69.5%, `core/commands/help` 100.0%, `core/orchestrator` 84.5%, `core/swarm` 100.0%
     - `internal` 82.6%, `internal/agentic` 87.1%, `internal/agentic/provider` 84.2%, `internal/filefind` 89.2%, `internal/app` 69.1%, `internal/webui` 89.6%, `internal/lsp` 74.6%
     - `multiagent` 71.0%, `plugins` 79.9%, `tools` 84.3%, `tui` 79.8%, `tui/orchestrator` 88.7%, `docs` 52.1%.

---

## 6. Archive inventory and per-fix commit map (B1–B12)

Verified `ls docs/archive/orchestration-*.2026-12-23.md` (9 pre-existing archives before this file; with this file, **10** dated archive files cover all items B1–B12 and the B12 idle-summarize feature):

| File in `docs/archive/` | Item(s) closed | Commit(s) on `feat/orchestration-overhaul` |
|---|---|---|
| `orchestration-template-completions.2026-12-23.md` | B1 — clean template completions, single colon, no placeholders | `01ca7ffa` `fix(orchestrate): clean template completions with single colon and no placeholders` |
| `orchestration-role-case-session-id.2026-12-23.md` | B2 (case-insensitive role names) + B3 (SessionID fallback / OpenCode session header) | `f66e1ecc` `fix(orchestrator): normalize role name case and stamp fallback SessionID for OpenCode headers` |
| `orchestration-prompts-workflow-handoff.2026-12-23.md` | B4+B5 — coordinator/specialist prompts, read-only default tools, workflow stages, `STATUS:` handoff contract, model handoff/crash fixes | `bb765d96` `fix(orchestrator): send real coordinator prompt, read-only default tools, workflow stages and handoff contract` |
| `orchestration-esc-cancellation.2026-12-23.md` | B6 — ESC reliably stops models across topologies and closes popup | `7cb0e2d2` `fix(orchestrator): make ESC reliably stop models across all topologies` |
| `orchestration-direct-flow-entry-role.2026-12-23.md` | B7 — direct `/orchestrate` flow, `/orchestrate:manage`, `/orchestrator` alias, `entry_role`, `model: main`, built-in `default` template | `78f4383c` `feat(orchestrate): direct template-objective flow, entry role, main model, built-in default` |
| `orchestration-browser-borders.2026-12-23.md` | B8 — browser box borders, junction alignment, padding, footer inside box | `535e321b` `fix(orchestrator): rewrite browser box geometry and align overlay placement` |
| `orchestration-picker-add-delete.2026-12-23.md` | B9 — picker `+` add and `-` delete sentinels, `NonDeletable` rows | `e2628297` `fix(orchestrate): handle picker + add and - delete sentinels and protect non-deletable rows` |
| `orchestration-footer-quota.2026-12-23.md` | B10 — footer role rows, branch line, right-aligned provider/model/thinking/quota, spinner placement | `5d4382a6` `feat(footer): structured orchestration role rows with branch, thinking, and per-provider quota (B10)` |
| `orchestration-idle-summarize.2026-12-23.md` | B12 — idle summarize after configurable X seconds (default 5 min) | `5367ef46` `feat(orchestrator): idle summarize compression after configurable wait (default 5min)` |
| `orchestration-docs-gates-validation.2026-12-23.md` (this file) | B11 — docs/help, quality gates, filmstrip validations, archival, clean `bugs.md`; plus validation-found `filefind` flake fix | `49b91df` (`filefind` test budget flake fix) + final B11 commit on `feat/orchestration-overhaul` |

Supporting planning/research commits on the same branch before the per-fix commits: `3bbd1d10` (`docs(orchestrator): add baseline research synthesis and detailed bugs.md overhaul plan`) and research artifact `docs/ORCHESTRATION-RESEARCH.md`.

`bugs.md` closure state:
- Restored via `git checkout f88426f4 -- bugs.md`.
- `git diff f88426f4 -- bugs.md` → empty (0 bytes).
- `wc -l bugs.md` → `29` lines, last line exactly `# To fix` (original guidelines + empty `# To fix` only).

---

## 7. Repository and process hygiene

- Single working branch: `feat/orchestration-overhaul`. `git branch` lists only pre-existing `main` and current `feat/orchestration-overhaul` — no other branches created.
- `internal/agentic/provider/models/api.json` untouched and clean (`git status --short internal/agentic/provider/models/api.json` empty).
- `~/.goa/config.yaml` and `.goa/backups/` never touched.
- No background `goa server`, Chrome/Chromium, `agent-browser`, or browser-driver processes started at any point (only in-process `uiScenario` TUI engines in tests, stopped via `t.Cleanup`). Verified `pgrep -fl 'goa server|agent-browser|chrome-devtools|Google Chrome for Testing'` → no matches (exit 1).
