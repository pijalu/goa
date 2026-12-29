# TUI startup mascot was replaced (terminator gopher head) instead of staying unchanged

**Observed.** The TUI splash mascot no longer matched the established Goa TUI
mascot. Commit `11f9bb34` (`feat(mascot): terminator gopher head — TUI splash
art + webui icon`) replaced `goaMascot` in `tui/header.go` with a 10-row x
38-column terminator Gopher head (sunglasses bar, red lens `38;5;196`, two
teeth, `\u2584` half-blocks with many explicit black `48;5;0` backgrounds).

**Expected.** The TUI splash renders the original, pre-`11f9bb34` `goaMascot`
ANSI art verbatim (9 rows, original colors and spacing). TUI-only scope:
`internal/webui/assets/goa-icon.png` (WebUI favicon/sidebar icon) stays as-is.

**Review.** `goaMascot` in `tui/header.go` is the single embedded ANSI string
rendered by `Header.Render` (`strings.Split(goaMascot, "\n")` in
`renderMascotLogoBand` / `renderSideBySide`). Commit `11f9bb34` overwrote that
string in place (9 rows -> 10 rows, hardcoded black cell backgrounds). Existing
tests derive expectations from `goaMascot` dynamically
(`TestHeader_MascotSurvivesLogoBand`, `MascotFirstRow()` in
`internal/app/webui_b3_geometry_test.go`), so they passed with any mascot art.

**Fix plan.** Restore `goaMascot` in `tui/header.go` to the exact value from
`11f9bb34~1` without touching `goa-icon.png` or `tui/logo.ansi` and without
changing `Header.Render` band layout logic. Pin `goaMascot` against a golden
fixture `tui/testdata/header_mascot.ansi` with a byte-exact test that fails
before the fix and passes after.

**Tests.** New `TestHeader_TUIMascotMatchesCanonicalArt` in
`tui/header_test.go` reads `testdata/header_mascot.ansi`, asserts 9 rows, and
compares `goaMascot` byte-for-byte against it. Verified RED before restoring
(`got 6177 bytes (10 rows), want 1893 bytes (9 rows)`) and GREEN after.

**Validation.**
- `go test -count=1 -timeout 60s ./tui -run TestHeader_TUIMascotMatchesCanonicalArt`
  → failed before fix (6177 bytes vs 1893 bytes), passed after (`PASS`).
- `go test -count=1 -timeout 120s ./tui -v -run 'Mascot'` → all 6 mascot tests
  pass (`TestFlashRepro_FirstScrollDoesNotPaintMascotAtBottom`,
  `TestHeader_TUIMascotMatchesCanonicalArt`, `TestHeader_Wide_ShowsLogoAndMascot`,
  `TestHeader_Wide_MascotAndLogoSideBySide`,
  `TestHeader_Wide_ShowsMascotLogoThenVersionBelow`,
  `TestHeader_MascotSurvivesLogoBand`).
- `go test -count=1 -timeout 120s ./tui` → `ok` (6.185s).
- `go test -count=1 -timeout 180s ./internal/app -run 'Mascot|Geometry|B3'` →
  `ok` (1.151s).
- `go vet ./tui` → exit 0; `gofmt -l tui/header.go tui/header_test.go` → empty.
- Real PTY startup validation (guideline 5): built `/tmp/goa-mascot-bin`
  (`go build ./cmd/goa`), created isolated HOME via
  `python3 scripts/repro/setup_env.py --root /tmp/goa-mascot-pty`, forked binary
  in a real PTY (140x40, `TERM=xterm-256color`) twice — dark (`COLORFGBG=15;0`,
  OSC 11 reply `rgb:1e/1e/1e`) and light (`COLORFGBG=0;15`, OSC 11 reply
  `rgb:ff/ff/ff`). Both exited cleanly on `/quit` (`exited_cleanly=True`,
  6849 bytes captured). Replaying captured PTY bytes into `tui.TermEmulator`
  showed all 9 canonical mascot plain rows on screen (`9/9` for dark and light),
  `38;5;196` red lens absent, 103 of 342 mascot-region cells carrying default
  background (`BG=""`) so the terminal's dark/light background shows through
  (remaining `48;5;0` cells match original art's pupil/outline cells exactly),
  mascot left of logo, and no solid black background rectangle. `ps` confirmed
  zero leftover `goa` processes.

**Resolution.** Restored `goaMascot` in `tui/header.go` to the exact evaluated
string value from `11f9bb34~1:tui/header.go` (1893 bytes, 9 newline-terminated
rows, original `\x1b[38;5;80` palette and `\u2584`/`\u2580` art, ending `\n`),
extracted programmatically via Go AST constant evaluation so there was zero
manual transcription drift. Left `internal/webui/assets/goa-icon.png`,
`tui/logo.ansi`, and `Header.Render` layout logic untouched. Added golden
fixture `tui/testdata/header_mascot.ansi` holding those exact 1893 bytes and
`TestHeader_TUIMascotMatchesCanonicalArt` guarding it in CI.

Tests:
- `tui/header_test.go` (`TestHeader_TUIMascotMatchesCanonicalArt` — new).
- Verified unchanged green: `tui/header_test.go`
  (`TestHeader_MascotSurvivesLogoBand`, `TestHeader_Wide_ShowsLogoAndMascot`,
  `TestHeader_Wide_MascotAndLogoSideBySide`,
  `TestHeader_Wide_ShowsMascotLogoThenVersionBelow`), mascot/geometry tests in
  `internal/app` matched by `-run 'Mascot|Geometry|B3'`.
