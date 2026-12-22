<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: Per-model compression overrides promoted to main Compression menu

Closed 2026-12-22. Moved from `bugs.md` (entry: "Compression menu: make
Per-model overrides a top-level Compression row instead of buried under
Advanced…"). Fixed and committed separately before Item 1.

## Execution & validation results

- Execution-found issue fixed (guideline #2): stale path also present in
  `docs/COMMANDS.md:141` (`/config → Compression → Advanced → Per-model overrides`);
  updated to `/config → Compression → Per-model overrides` alongside
  `core/commands/help/compress.long.md:40` and `docs/CONFIGURATION.md:614`.
  Plan updated in place before archiving.
- Execution-found complexity warnings fixed: the strengthened unit tests
  initially exceeded gocognit/gocyclo limits (24/19 and 18/15); assertions were
  extracted into small helpers (`assertCompressionMainOrder`,
  `assertPerModelMainRow`, `assertPerModelRemovedFromAdvanced`) with no assertion
  weakened and no `nolint` used.
- RED captured before production edit:
  - `core/commands`: `TestConfigMenu_CompressionSubmenu` ("expected 8 compression
    items, got 7") and `TestConfigMenu_CompressionShowsPerModelEntry` ("main
    compression menu missing direct per_model entry") failed on target behavior.
  - `internal/app`: `TestConfigCompressionMenu_Filmstrip` ("compression menu
    missing row \"Per-model overrides\"") and
    `TestConfigCompressionPerModelIdleSummarize_Filmstrip` (`no matches` on
    `Compression:` filter) failed on target behavior.
- GREEN after fix:
  - `go test -timeout 60s -count=1 ./core/commands/ -run 'Compression'` → `ok`.
  - `go test -timeout 120s -count=1 -race -v ./internal/app/ -run 'ConfigCompression|Help'` → `ok` (`6.584s`).
  - `go test -timeout 60s -count=1 ./docs/` and `./core/commands/help/` → `ok`.
- Guideline #5 filmstrip verification (`film.Render()` output inspected):
  - `Compression:` renders all 8 rows at once in pinned order (`Enabled`,
    `Per-model overrides` with `none (global only)`, `Soft ceiling %`,
    `Soft ceiling method`, `Hard ceiling %`, `Hard ceiling method`, `On error`,
    `Advanced…`), no `(N more)` footer.
  - Selecting `Per-model overrides` opens `Per-model compression overrides — pick a model:`
    directly; one Escape returns to `Compression:` (not `Settings:`); second
    Escape returns to `Settings:`.
  - `Compression — advanced:` shows 8 visible rows + `(6 more)` (14 rows total)
    and contains no `Per-model overrides` row.
- Quality gates (each run separately, guideline #6):
  - `go vet ./...` → exit 0.
  - `staticcheck ./...` → exit 0.
  - `gocognit -over 15 .` → only pre-existing unrelated warnings:
    `TestLoadConfigDiagnosticConsoleRouting` (`internal/app/config_repair_test.go:71`, 28)
    and `runDoctorConsole` (`internal/app/doctor_cli.go:39`, 22).
  - `gocyclo -over 12 .` → only pre-existing unrelated warnings:
    `runDoctorConsole` (`internal/app/doctor_cli.go:39`, 15),
    `(*App).handleChatEvent` (`internal/app/events_control.go:173`, 13),
    `TestLoadConfigDiagnosticConsoleRouting` (`internal/app/config_repair_test.go:71`, 13).
  - `go test -count=1 -race -cover -timeout 240s ./...` → exit 0 (96 packages `ok`).
- Tracked `internal/agentic/provider/models/api.json` catalog churn included in
  commit per project Key Conventions.

---

## Original report, review, and executed plan

## Compression menu: make Per-model overrides a top-level Compression row instead of buried under Advanced…

Logged and reviewed 2026-12-22. Touches `compressionItems`,
`compressionAdvancedItems`, `settingCompression`, `settingCompressionAdvanced`
and `internal/app/config_compression_filmstrip_test.go` — land in its own small
commit before Item 1's per-model editor work (Item 1 filmstrips then use the
shorter navigation path directly).

### Observed behavior

`Per-model overrides` is three levels deep and off-screen even inside its
immediate parent menu:

- Path today: `/config` (`Settings:`) → `Compression` (`Compression:`) →
  `Advanced…` (`Compression — advanced:`) → `Per-model overrides` → `<model>` → `<field>`.
- `Per-model overrides` is NOT in `compressionItems()`
  (`core/commands/config_compression.go:47-61`), which only builds `enabled`,
  `soft_percent`, `soft_method`, `hard_percent`, `hard_method`, `on_error`,
  `advanced`. The `Advanced…` row's description advertises
  `"trigger layer, cache gate, max tokens, micro, per-model"` (`:59`).
- It IS the LAST (15th) row of `compressionAdvancedItems()` (`:211`, value
  `"per_model"`), opened via `openers["per_model"]` in `settingCompressionAdvanced`
  (`:152`).
- Selector window shows at most 8 items initially: `Selector.visibleCount()`
  returns `maxShow = 8` (`tui/selector.go:723-729`) and `itemWindowStart(8)`
  starts at 0 when `selected` is 0 (`:731-743`), rendering rows 1–8 plus a
  `(7 more)` footer (`:714-718`). So when `Advanced…` opens, `Per-model overrides`
  is not even on screen — hidden below `(7 more)` inside `Advanced…`.

### Expected behavior

- `Per-model overrides` is a first-class row directly on the main `Compression:`
  menu (`/config` → `Compression` → `Per-model overrides` → `<model>`), with no
  `Advanced…` hop and visible in the initial 8-row window without scrolling.
- It is removed from the `Advanced…` (`Compression — advanced:`) menu and from
  `Advanced…`'s description text, so there is ONE canonical entry point (no
  duplicate rows to keep in sync).
- Selecting it opens the model picker via `m.open`, so Escape (`!ok`) from the
  model picker (`settingCompressionPerModel` → `m.back()`) returns to
  `Compression:` (its real parent now), and Escape again returns to `Settings:`.
  Inside the per-model editor, `m.back()` chains stay consistent (field picker →
  per-model editor → model list → `Compression:`).
- Row keeps `CloseOnSelect: true` and live `Description` from
  `perModelCompressionLabel(cfg)` (`"none (global only)"` or
  `"N model(s) overridden"`), and every row on `Compression:` remains non-dead.

### Review

1. How `settingCompression` handles rows (`core/commands/config_compression.go:13-43`):
   - Sticky picker (`SelectOptionSticky`): `openers` map handles
     `soft_percent`, `soft_method`, `hard_percent`, `hard_method`, `on_error`,
     `advanced` via `m.open(open)` (`m.open` pushes `m.current` onto `history`,
     `config.go:127-133`). `enabled` toggles inline via `applySet` and refreshes
     with `m.ctx.UpdateSelectorItems(m.compressionItems())`, which
     replaces items in place without losing highlighted row (`tui.Selector.UpdateItems`).
   - Adding `"per_model": m.settingCompressionPerModel` to `settingCompression.openers`
     and `{Value: "per_model", Label: "Per-model overrides", Description: perModelCompressionLabel(cfg), CloseOnSelect: true}`
     to `compressionItems()` reuses the exact existing opener pattern: because
     `CloseOnSelect` is true, confirming the row closes the main picker and runs
     `m.open(m.settingCompressionPerModel)`, pushing `settingCompression`
     onto `m.history`. Escape from model picker then pops back to `settingCompression`.
2. Removal from Advanced: delete `"per_model": m.settingCompressionPerModel`
   from `settingCompressionAdvanced.openers` and the `per_model` entry
   from `compressionAdvancedItems()`, and update `Advanced…` description
   from `"trigger layer, cache gate, max tokens, micro, per-model"` to
   `"trigger layer, cache gate, max tokens, micro"` (also update stale comments
   and `perModelCompressionLabel` doc mentioning "top-level menu row" — after this
   change it IS the Compression menu row).
   Advanced drops from 15 rows to 14 rows (initial window shows 8 + `(6 more)`).
3. Placement / sort order in `Compression:`:
   - `compressionItems()` and `compressionAdvancedItems()` previously did NOT set
     `PreserveOrder`, so `sortSelectorItems` sorted displayed rows alphabetically
     by `Label` (`tui/selector.go:141-163`; `preserveSelectorOrder` requires EVERY
     item to set `PreserveOrder`).
   - Chosen ("top feature"): `PreserveOrder: true` on all 8 items of
     `compressionItems()` and slice ordered `Enabled`, `Per-model overrides`,
     `Soft ceiling %`, `Soft ceiling method`, `Hard ceiling %`, `Hard ceiling method`,
     `On error`, `Advanced…` → `Per-model overrides` is row 2, right under the
     master switch, stable against label renaming and always on screen.
   - Root `Settings:` placement rejected: `Settings:` already has 24 rows and
     `Per-model overrides` only configures `context_compression.per_model.*`;
     a root duplicate would split ownership.
4. No behavior change to per-model override semantics, config keys
   (`context_compression.per_model.<id>.*`), persistence, or runtime refresh —
   pure menu information-architecture change plus tests.

### Executed changes

1. `core/commands/config_compression.go`:
   - `compressionItems()` returns 8 items all with `PreserveOrder: true` ordered
     `enabled`, `per_model`, `soft_percent`, `soft_method`, `hard_percent`,
     `hard_method`, `on_error`, `advanced`. `per_model` has `CloseOnSelect: true`
     and `Description: perModelCompressionLabel(cfg)`. `advanced` description
     is `"trigger layer, cache gate, max tokens, micro"`.
   - `settingCompression.openers` adds `"per_model": m.settingCompressionPerModel`.
   - `settingCompressionAdvanced.openers` and `compressionAdvancedItems()` drop
     `per_model`; doc comments updated.
2. Docs updated: `core/commands/help/compress.long.md`,
   `docs/CONFIGURATION.md`, `docs/COMMANDS.md`.
3. Tests updated: `core/commands/config_menu_compression_test.go`,
   `core/commands/config_compression_test.go`,
   `internal/app/config_compression_filmstrip_test.go`.
