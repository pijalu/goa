<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: e2e vtscreen emulator scrolls pinned chrome (missing DECSTBM) and misplaces columns after wide glyphs

Closed 2026-12-25.

## Observed and expected behavior

During e2e of the workflow editor `Max iterations` main-input prompt (MG1),
invalid input (`-5`, `abc`) correctly refused with a flash and re-opened the
prompt with the title `Max loop iterations (0 = run once; integer >= 0, Esc to
cancel)` and prefill `2`, yet `TUIDriver` `grid` assertions reported the prompt
closed: row 45 no longer held `┨ Max loop iterations`, and `2` appeared
concatenated with border fragments (`2  ────`).

Expected: `e2e/vtscreen.py` reconstructs what a VT100/xterm terminal actually
displays for Goa's differential compositor output, so valid terminal streams
produce the same screen grid as Go's `tui.TermEmulator`.

## Root cause

1. `e2e/vtscreen.py` ignored `CSI ... r` (DECSTBM scroll region). Goa's
   compositor sets a transcript scroll region `\x1b[1;44r`, emits `\n`-separated
   rows to scroll only rows 1..44, then restores `\x1b[r`. Because `vtscreen.py`
   ignored `r`, its cursor ran past row 44 to row 49 and `_scroll_up()` popped
   row 0 of the *whole* 50-row screen, shifting pinned chrome (editor border and
   prefill) up into the transcript and placing scrolled chat lines over the
   prompt border.
2. `vtscreen.py` treated every printable rune as 1 column wide (`⚡` U+26A1 is
   East Asian Wide = 2 columns), so after flash lines starting with `⚡` its
   cursor column disagreed with the real terminal and partial-row diff writes
   landed one column off. It also wrapped immediately on filling the last
   column instead of deferring wrap until the next printable character.

## Fix

- `e2e/vtscreen.py`: track DEC scroll margins `top`/`bot`, `CSI r` (home cursor,
  set clamped margins), region-bounded `_scroll_up`/`_scroll_down` and
  `_linefeed` (cursor at bottom margin scrolls region; cursor below bottom
  margin advances clamped to screen bottom), `CSI S`/`T` margin-bounded
  scrolling, DEC deferred wrap (`wrap_pending` cleared by cursor moves/CR/LF),
  and display widths via `unicodedata` (`Mn`/`Me`/`Cf`/combining = 0,
  `east_asian_width` `W`/`F` and regional indicators = 2, else 1) matching
  `internal/ansi.ClusterWidth` non-CJK rules and `tui/term_emulator.go`.

## Tests and validation

- `e2e/vtscreen_test.py`: 5 new unit tests (DECSTBM region scroll preserves
  pinned chrome + cursor clamp + reset, partial DECSTBM params + below-region LF,
  `CSI S`/`T` margin bounds, wide/combining character column widths, deferred
  wrap) — all confirmed RED before the fix and GREEN after, alongside the 2
  pre-existing `vtscreen` tests.
- Replayed the real failing PTY capture (`probe_s6_dbg2/fix/pty.raw`) chunk by
  chunk with persistent pending escape tails: the `┨ Max loop iterations` border
  on screen row 45 and prefill `2` on row 46 now appear intact at prompt #2
  (frame 821 after `-5` rejection) and prompt #3 (frame 839 after `abc`
  rejection), proving the product prompt logic was correct and the emulator was
  the source of the false failures.
