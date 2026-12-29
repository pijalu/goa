<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: TUI flash messages hidden behind open selector overlays

Closed 2026-12-25. Moved from `bugs.md`.

## Bug — TUI flash messages hidden behind open selector overlays

- Observed (real PTY TUI, `batch3` scenarios `b3_workflow_editor_move_remove_and_add_stage` and `b3_member_role_validation_and_policy_ui_options` and probe `probe_b3_flash.py` on fixed `vtscreen.py` emulator): while a selector overlay stays open (`Stage 1 — lead:` after `Move up`, `Gated review:` / ConfirmMulti triggers page, `Member role:`), `ctx.Flash` messages (`Cannot move stage further in that direction`, `Cannot move stage — breaks loop_back_to`, `Cannot remove stage`, `gated review requires at least one trigger`, `Invalid team config: ...`) never appeared on screen (`grid`) or anywhere in the PTY byte stream (`recent`) for 3–15s, even though refusals correctly kept the selector open and wrote nothing to disk. WebUI passed all these flash checks because it renders `chat` blocks.
- Expected: flash messages appear immediately on visible terminal screen rows while an overlay is open, remain in chat conversation history (`filmstripChatContainsFlash`, WebUI blocks), never clobber the active `statusMsg` spinner, and trigger a render request.

## Root cause

- `App.showFlash` (`internal/app/events_control.go`) only called `chat.AddFlashMessage("⚡ " + f.Text)` and no `RequestRender()` of its own (event-bus flashes got `RequestRender` indirectly via `commandLoop`'s `applyCommand`, but direct `showFlash` calls outside `Apply` did not — and on an idle app with a static open selector a missing render mark can leave the frame undrawn).
- `AddFlashMessage` appends/updates a row at the bottom of `ChatViewport`. `placeOverlays` (`tui/compositor_scene.go`, `overlayCanvasRect`) clamps overlays to `transcriptRows` and positions tall overlays at `y = transcriptRows - h` — covering the exact bottom rows of `ChatViewport` where the flash lives. Overlays are composited onto the canvas before terminal paint, so flash cells were overwritten by overlay rows and never reached terminal bytes at all (`grid` and `recent` both missed it).

## Fix

- New `tui.FlashLine` (`tui/flash_line.go`): a pinned bottom-chrome banner component (an `engine.AddChild` child after `chat`, so it lives in `bottomChromeHeight` below `transcriptEnd` where `placeOverlays`/`overlayCanvasRect` never place overlays).
  - Renders 0 rows while idle (`nil`), 1 width-bounded row (`" " + truncateToWidth(...)`, padded to width, ANSI stripped and CR/LF flattened to spaces so it can never corrupt row painting) while a flash is active for `flashLineTTL` (5s), then auto-clears via a generation-guarded `time.AfterFunc` timer and calls `RequestRender()`.
  - Mutex-guarded state (`Show`, `Clear`, `SetTUI`, `Render` all safe from any goroutine; timers never mutate after `mu` release except atomic `RequestRender`). `now` and `ttl` test seams.
  - Independent of `spinnerLocation` and `sessionEnded` and never touches `statusMsg` (active spinner survives flashes).
- Wired in `assembleEngine` (`internal/app/tui.go`, after `statusBar` and before `goalBubble`) and mirrored in `newUIScenarioOn` (`internal/app/ui_scenario_test.go`), field `subs.flashLine` in `subsystems.go`.
- `App.showFlash` keeps `chat.AddFlashMessage(text)` (preserves chat history / `filmstripChatContainsFlash` / WebUI blocks), also calls `flashLine.Show(text)` and `tuiEngine.RequestRender()`. `App.flash` (`internal/app/shortcuts.go`) delegates to `showFlash`.

## Tests and validation

- `tui/flash_line_test.go`: `TestFlashLine_IdleExpiryAndRenderRequest` (idle zero rows, `renderDirty` set on `Show`, replacement & reset TTL, clock-seam expiry, real 15ms timer expiry clearing line and requesting render) and `TestFlashLine_VisibleOnTerminalWithTallOverlayAndRestoresChrome` (real `TUI` on `fakeTerminal`, tall `Selector` overlay open, emulator screen shows flash above chrome while `search>` remains visible, `Clear` removes flash cleanly and footer label stays intact). Both pass with `-race` in ~20–60ms.
- `internal/app/flash_visibility_test.go` `TestShowFlashReachesTerminalWhileSelectorOverlayOpen`: confirmed RED on unfixed code (flash absent from terminal bytes and visible frame while tall `Stage 1 — lead:` selector covered bottom transcript rows). Passes GREEN with `-race` post-fix, also asserting chat history entry `"⚡ ..."` and `statusMsg.Text()` unchanged.
- Live PTY verification: `probe_b3_flash.py` after rebuild showed `grid_has_flash=True recent_has_flash=True ov=True grid_has_title=True` from 0.25s through 3.00s with `Stage 1 — lead:` still open.
- Full `batch3` after rebuild: **247 PASS / 0 FAIL on TUI** (`b3fix1`, including `move_up_boundary_flash`, `move_down_loop_break_flash`, `remove_lead_loop_refusal`, `empty_triggers_refused_flash`, `role_worker_invalid_flash`, `maxiter_neg5_flash`) and **247 PASS / 0 FAIL on WebUI** (`b3fix1w`).
