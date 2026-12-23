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
