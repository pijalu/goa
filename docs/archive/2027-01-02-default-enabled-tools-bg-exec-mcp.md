# Tools must be enabled by default: bg_exec, mcp

**Date:** 2027-01-02
**Area:** `config/configs/default.yaml`, `internal/app/doctor_home_defaults.go`

## Observed

`bg_exec` and `mcp` were not enabled by default; they required manual
enabling before use. Even after the shipped defaults flipped to ON
(`mcp` in 3237ee5f, `bg_exec` in 89c53b69), installs whose home
config.yaml still stated `tools.enabled.*: false` pins kept the tools
OFF: a home statement freezes the shipped value forever, so the new
defaults never flowed.

## Root cause

Two layers:

1. The shipped defaults were OFF (`tools.enabled.bg_exec: false`; `mcp`
   shipped ON since 3237ee5f but installs predating the flip stayed OFF).
2. Legacy home pins: configs saved before the delta-save fix
   (2026-11-07-config-save-delta-mcp-default) materialized every
   then-current value as an explicit home pin, including
   `tools.enabled.mcp: false` and `tools.enabled.bg_exec: false`. With a
   pin present, the cascade resolves home over shipped, so the ON default
   never took effect.

## Fix

1. Defaults ON: `config/configs/default.yaml` now ships
   `tools.enabled.bg_exec: true` and `tools.enabled.mcp: true`
   (89c53b69; `mcp` already ON).
2. Doctor repair path for legacy pins: `goa doctor` gained a
   home-config-vs-shipped-defaults check
   (`internal/app/doctor_home_defaults.go`,
   `collectHomeDefaultEntries`). It walks the home config.yaml
   key-by-key against the embedded default configuration and lists
   **every** key the home layer states — not only tool switches — with
   its home value next to the shipped default. Rows that differ from the
   shipped default are underlined (TTY-aware), because a home config may
   be a deliberate general override; the user confirms each removal
   interactively (default answer N, EOF stops), and accepted keys are
   deleted via `DeleteHomeField` so future defaults flow again.
3. On this machine the doctor run detected the `tools.enabled.mcp: false`
   and `tools.enabled.bg_exec: false` pins in `~/.goa/config.yaml`; the
   user confirmed removing exactly those two, and a fresh-directory
   `goa config get` then reported `tools.enabled.mcp = true` and
   `tools.enabled.bg_exec = true`.

## Fix plan and validation

- Test approach: table/unit tests around
  `collectHomeDefaultEntries` (stated keys only; differences flagged;
  home-only keys reported as `<unset>`; empty/missing home config yields
  no entries; sequences compared whole), the underline-styled table
  (`TestHomeDefaultEntriesTableUnderlinesDifferingRows`), and the
  console flow (`TestRunDoctorConsoleRemovesAcceptedHomeStatement`,
  `TestRunDoctorConsoleDeclinedHomeStatementKept`,
  `TestRunDoctorConsoleHomeStatementEOFStops`).
- Validation steps: `go vet ./...`, `staticcheck`,
  `gocognit -over 15`, `gocyclo -over 12`, and
  `go test -count=1 -race ./...` all green; rebuilt binary run as
  `goa doctor` in a scratch directory showed the real
  `~/.goa/config.yaml` diff read-only (user-confirmed removals applied);
  fresh-directory `goa config get tools.enabled.mcp` /
  `tools.enabled.bg_exec` reported `true`/`true`.

Closed: defaults ship ON and the doctor repair path removes legacy pins
with explicit per-key confirmation.
