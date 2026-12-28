# TUI attach view renders incorrectly

## Observed

`goa attach` could render full-width TUI rows one cell short. The attach renderer wrote the row, then emitted `EL`; with terminal pending-wrap active, the erase removed the final painted cell.

## Root cause and fix

`internal/attach/render.go` now measures each row's display width with `ansi.Width` and emits tail erase only when the row underfills the terminal. The fix and original regression coverage were introduced in commit `3c9a0e63` after the attach filmstrip exposed footer separators and status rows losing their last column.

## Validation

- `internal/app/webui_attach_filmstrip_test.go`: drives real TUI component frames through the attach renderer and terminal emulator, comparing wire-side screen against server grid after each state.
- `internal/attach/render_pty_unix_test.go`: `TestScreenFullWidthRowOnPTY` sends the renderer's actual VT bytes through an OS PTY and compares resulting emulator cells against the server grid.
- `internal/attach/render_test.go`: `TestScreenFullWidthRowKeepsLastCell` pins the no-erase behavior.
- `internal/attach/client_test.go`: exercises client attach, server frame rendering, input echo, resize, and detach.
- `go test -count=1 -timeout 120s ./tui/...` passed.
- Targeted attach and filmstrip tests passed on 2026-12-28.

## Status

Closed. The renderer fix predates this tracker entry; additional direct emulator-cell regression coverage is committed with this archive.
