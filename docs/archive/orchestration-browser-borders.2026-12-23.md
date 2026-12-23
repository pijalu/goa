# B8 — Orchestrator browser borders misaligned, right pane unpadded, footer outside box

- Status: closed (fixed, tested, archived)
- Date: 2026-12-23
- Branch: `feat/orchestration-overhaul`
- Validation:
  - `go test -count=1 -race -timeout 60s ./tui/orchestrator` (PASS, 2.172s)
  - `go test -count=1 -race -timeout 120s -run TestOrchestratorBrowserOverlayFilmstrip -v ./internal/app` (PASS at widths 80 and 153)
  - `go test -count=1 -race -timeout 300s ./internal/app` (PASS full package, 62.807s)
  - `go vet ./tui/orchestrator ./internal/app` (exit 0)
  - `gofmt -l` clean; `gocognit -over 15` and `gocyclo -over 12` on `tui/orchestrator/browser.go` and `internal/app/orchestrator_browser.go` (exit 0, zero findings).

## Original observation and expected behavior

- Observed on screen:
  ```
  ╭──────────────────────────────────────────────╮   <- chat panel border sitting above overlay
  ┌────────────────┬──────────────── Orchestrator Runs ┐
  │ no runs │ No runs found.
  │ │
  └────────────────┴─────────────────────────────────┘
  loaded 23:57:01 · 0 run(s)
  ```
- Expected: single self-contained box filling requested width with aligned corners/junctions (`┌─…─┬─…─┐`, `├─…─┼─…─┤`, `│` pane dividers aligned with `┬`/`┴`, `└─…─┴─…─┘`), every line exact `width` display columns, footer inside box (`│ loaded … │`), right pane content padded/truncated within borders, ANSI/multibyte safe, no `╭` row inside the rendered component and full-width overlay rows leaving no side leakage. Required strings preserved: lowercase `"no runs"` on empty state, run ID (`happy.hare`), topology (`fanout`), objective (`refactor auth`) at width 80, `q`/`esc` close.

## Root cause

In `tui/orchestrator/browser.go`:
- `renderLeftPane` emitted its own `│` with width `leftW`, while `renderTopBorder`/`renderBottomBorder` placed `┬`/`┴` at `leftW-1` (off-by-one) and computed fill from `visibleLen` inconsistent with body widths; `renderTopBorder` left padding/length drifted with title width.
- `renderRightPane` emitted unpadded strings with no enclosing `│` or padding (`"  No runs found."`, bare `"  "+r.NameOrID()`), and `renderBodyHeight` lines padded with raw `strings.Repeat(" ", width)`; body assembly joined `leftLines[i]` (already containing `│` and sized `leftW`) with `midLines` and `rightLines` via `clip(line, width)` which byte-sliced `line[:width]`.
- `renderFooter` was appended after `renderBottomBorder` (outside the box) and `Render` forced `width >= 20` even when caller width was smaller.
- `padOrTrunc` and `clip` byte-sliced `s[:n]`, corrupting ANSI escape sequences and multi-byte UTF-8 runes (and negative-slice panics were latent in `obj[:inner-13]` when narrow).
- In production `ShowBrowser` (`subsystems_assembly.go`), `ShowOverlay` used `Center: false`, bottom-stacking the short overlay against chrome so underlying chat rounded boxes (`╭─...─╮` from `tui/chat_viewport_components.go`) sat directly adjacent above the box, compounding the broken-border look.

## Implemented changes

1. `tui/orchestrator/browser.go` full geometry rewrite:
   - `Render(width)`: for `width <= 0` returns nil; for `1 <= width < 4` returns one space-padded line of exact `width`; otherwise respects caller `width` exactly.
   - `browserPaneWidths(width)` computes `L, R` with `L + R + 3 == width` (`L ≈ (width-3)*2/5`, minimum 8 on `width >= 20` so `" no runs"` always fits in the left pane; `L` in `[1, inner-1]` for small widths so `R >= 1`).
   - Explicit column layout: `│` at display columns `0`, `L+1`, `width-1`; top `┌` + `─`*L + `┬` + `─`*R + `┐`; header row; header divider `├` + `─`*L + `┼` + `─`*R + `┤`; `bodyH` body rows (`8` at `width <= 40`, `12` at `width > 40`); full-width footer row `│` + pad(`width-2`) + `│` (contains `loaded HH:MM:SS · N run(s)` and right-aligned `↑↓ select · q/esc close` when space permits); bottom `└` + `─`*L + `┴` + `─`*R + `┘` as the LAST line (footer is never outside the box). No `╭`/`╮`/`╰`/`╯` anywhere.
   - Both `renderLeftPane` and `renderRightPane` return raw content cells only (never border glyphs); `paneRow` wraps them via `padCell` which:
     - flattens `\r\n`, `\n`, `\r`, `\t` to single spaces (`sanitizeBrowserText`) so multi-line objectives or run names can never break the row model;
     - truncates with grapheme/ANSI-aware `ansi.Truncate(s, n)` (no byte slicing, safe for CJK, emoji ZWJ clusters, combining marks, SGR codes);
     - appends `ansi.Reset` before trailing spaces when ANSI escapes are present so pane colors never bleed into borders or adjacent cells;
     - pads with plain spaces to exact `n` display columns verified via `ansi.Width`.
   - Left list rows align markers (`" ▶ "` highlighted prefix vs `"   "` normal prefix — 3 display columns each) with status label (`finished`/`running` dimmed); window start keeps `b.selected` visible when there are more runs than body rows. Empty left cell line 0 is `" no runs"`. Empty right pane line 0 is `" no runs"` and line 1 `" No runs found."` so lowercase `"no runs"` appears in both panes and survives narrow widths (`lw >= 8`, `rw >= 9` at width 20).
   - Right details include run name, topology, status, agent count, updated timestamp, objective, and resume/delete/keys hints (within `height`). `HandleInput` navigation and `q`/`Escape`/`Ctrl+C` close callbacks unchanged.

2. Production overlay placement:
   - Extracted `showOrchestratorBrowserOverlay(engine *tui.TUI, rootDir string) *orchpanel.Browser` in new `internal/app/orchestrator_browser.go` (single source of truth shared by production wiring and filmstrip test).
   - Uses `tui.OverlayOptions{CaptureInput: true, Center: true}` and wires `b.SetCloseFunc(func() { handle.Hide() })`. `orchCmd.ShowBrowser` in `internal/app/subsystems_assembly.go` now calls this helper.

## Plan adjustments and test findings

- Footer layout: kept as a clean full-width bar inside the box (`│ loaded … │` with `│` at columns 0 and `width-1`, no interior split at `L+1`). Tests assert footer enclosure/exact width/`loaded` separately from 3-column body/header pane rows.
- Left pane minimum width raised to 8 on `width >= 20` after tests caught `" no runs"` truncated at `L=6` on width 20. Plan's `L = (width-3)*2/5` minimum-4 rule alone did not fit the required literal `"no runs"` on width 20; min 8 preserves `"no runs"` at every table width `20..153`.
- Row count is `bodyH + 5` (top border, header row, header divider, footer row, bottom border = 5 chrome rows plus `bodyH` body rows) — initial test expectation of `bodyH + 6` corrected after real run showed 17 rows for `bodyH=12` and 13 for `bodyH=8`.

## Verification / regression tests

- `tui/orchestrator/browser_test.go`:
  - Existing `TestBrowser_RenderEmpty`, `TestBrowser_RenderWithRuns` (extended to check both `q` and `Escape` close callbacks), `TestBrowser_Navigation` pass.
  - `TestBrowser_ExactBoxGeometryWidthsAndStates`: table widths `20, 30, 40, 60, 80, 153` × states `0, 1, 20` runs with ANSI-colored and CJK/emoji multi-cluster objectives. Checks exact `ansi.Width(line) == width` on every line, valid UTF-8, no rounded border glyphs, exact corner/junction positions (`┬`, `┼`, `┴` at column `L+1` with count 1), exactly 3 `│` in every pane row at display widths `0, lw, rw` cells, footer inside box containing `loaded` and ending `│`, bottom border last, lowercase `"no runs"` when empty, `fanout` and `refactor auth` at width 80.
  - `TestBrowser_RunIDTopologyObjectiveVisibleAtWidth80`: file-store-backed `happy.hare`, `fanout`, `refactor auth` all visible at width 80 with exact box geometry.
  - `TestBrowser_TinyAndZeroWidthsNeverPanicOrOverflow`: widths `-2` through `19` all exact width and valid UTF-8, no panic.
  - `TestBrowser_MultiLineObjectiveAndLabelsFlattenedInsideBox`: control/newline injection in run name/ID/objective flattened inside cells without extra rows or broken borders.
- `internal/app/orchestrator_browser_filmstrip_test.go` (`TestOrchestratorBrowserOverlayFilmstrip`):
  - Uses `newUIScenario` at widths `80` and `153` (height 34), seeds real chat transcript with `╭─...─╮` rounded box lines plus user and assistant messages, captures filmstrip before opening browser, after opening via `showOrchestratorBrowserOverlay` (populated and empty run stores), and after pressing `q` (and `Esc` for second overlay).
  - Asserts on `engine.AgentFrame().Visible` (ANSI-stripped composited screen): contiguous `expectedRows` box block (`top..bot`), every overlay row `ansi.Width == width` (full-width replacement, zero chat side leakage), aligned `┌/┬/┐`, `├/┼/┤`, `└/┴/┘` junctions, aligned interior `│` columns, footer inside box above bottom border, required strings (`happy.hare`, `fanout`, `refactor auth` when populated, `no runs` when empty), no `╭`/`╮` inside overlay rows, no underlying `"chat panel content"` inside overlay rows, and `q` removes overlay from subsequent frame.

## Complexity / static-check notes

- `go vet ./tui/orchestrator ./internal/app`: clean.
- `gocognit -over 15` and `gocyclo -over 12` on modified non-test files: zero findings.
- No pre-existing unrelated warnings in touched files.
