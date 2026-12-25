<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: /team:remove confirmation message lost after slash command

Closed 2026-12-25. Moved from `bugs.md`.

## Bug — /team:remove confirmation message lost after slash command

- Observed: running `/team:remove:<name>` for a non-active team opens `Remove team <name>?`. Cancelling keeps the team. Confirming (`Remove <name>`) deletes the team from home `config.yaml`, but `Team removed: <name>` never appears in chat on TUI or WebUI.
- Expected: after confirming removal, `Team removed: <name>` appears in live chat (and nothing is written to the already-discarded per-command `OutputBuffer`).
- Root cause: selector callbacks execute after `Command.Run` returned and its per-command `OutputBuffer` was echoed/discarded. `teamRemove` (`core/commands/team.go:347`) passes `fromSelector` (false for `/team:remove:<name>`) as `async` to `writeTeamText`, so the callback calls `writeStr` -> `ctx.Writef` into the dead `OutputBuffer` (or stdout) instead of the live event bus. Other async callbacks in `team.go` pass `async=true`.
- Fix (commit `f09ff4f3`): pass `true` unconditionally to `writeTeamText` inside `teamRemove`'s `SelectOption` callback so live sessions deliver via `ctx.InterAgent` on `EventBus.Chat` (and headless tests with nil `EventBus` still fall back to `OutputBuffer` via `writeTeamText`).
- Tests:
  - `core/commands/team_remove_async_feedback_test.go`: invokes `teamRemove` with `fromSelector=false`, `EventBus` wired and an `OutputBuffer` reset after `Run` returns, then fires the confirm callback. Asserts team deleted, `OutputBuffer` untouched, and `"Team removed: alpha"` delivered on `bus.Chat`; cancel path asserts team kept and no removal event. Confirm test confirmed RED on unfixed code. (Helper complexity kept within budget via `setupTeamRemoveSelectorCapture` / `drainChatBusText` extraction.)
- Live validation: `batch3` scenario `b3_team_remove_guard_and_confirm` passed all checks including `team_removed_msg` (`Team removed: tmp-remove-team` in live chat), `team_removed_from_home_yaml`, and `remove_confirm_selector_closed` on both real PTY TUI and headless WebUI (`b3p2` run, 0 failures for that scenario on both).
