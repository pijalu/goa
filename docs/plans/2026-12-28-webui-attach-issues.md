# WebUI + attach issues — analysis & execution plan (2026-12-28)

12 user-reported issues. Per-issue analysis, root cause where known, fix plan,
and goal mapping. Execute as ordered micro-goals G1..G8 (G1 = this spec).

## Issue 1 — Chat model picker rework (chat modal, img goa-image-1969027407)

Current (`internal/webui/assets/chat-modal.js` `openModelPicker` ~1847):
- Title: `(provider) · (model)` once at open; never follows selection.
- Provider repeated: title "openrouter · openrouter/free" + provider section
  header `gchat-picker-provider` again.
- Rows show label only; provider not visible in list.
- Row click sends `model.select` immediately; effort slider `change` sends
  `thinking.set` immediately — no staging.
- Ticks: `gchat-picker-tick` labels sit ON the gradient slider (unreadable,
  white thumb covers current).
- Footer: text "Close" button only.

Plan (G2):
1. Remove provider section header; title = "provider · label" and updates to
   the PENDING selection while browsing (title element updated on row
   highlight/hover/click-select).
2. Rows: `label` + muted `provider` + badges (ctx, vision, reasoning).
3. Staged selection: row click sets `rec.pickerModel = {model, provider,
   label}` + updates title + active-row check locally; NO `model.select`.
   Effort slider change stages `rec.pickerLevel`; NO `thinking.set`.
4. Footer: cancel (✕ icon button) + confirm (✓ icon primary). Confirm sends
   `model.select` (if model changed) then `thinking.set` (if level changed),
   closes. Cancel/✕ closes, discards staged changes.
5. Level labels written UNDER the slider (ticks row below track), muted fg,
   active tick highlighted; value readout in section head stays.
6. Tests: extend `internal/webui/chat_client_model_select_test.go` /
   `chat_client_model_details_test.go`: no model.select on row click; confirm
   sends model.select once; cancel sends nothing; title follows pending
   selection; provider visible per row.

## Issue 2 — Mascot: Go gopher head, terminator variant (img 1344629270)

Current: `tui/header.go goaMascot` = custom ANSI gopher art ("random gopher").
WebUI: `internal/webui/assets/goa-icon.png` favicon/sidebar logo.

Plan (G3):
1. Replace `goaMascot` with gopher-head ANSI art (focus on head), terminator-
   funny: sunglasses bar + red glowing eye accent, official-gopher proportions
   (blue #6ca9cd-ish / palette 80 used today), rounded ears, two teeth.
2. Regenerate `goa-icon.png` via generate_image: gopher head, sunglasses,
   one red eye, flat sticker style, transparent bg.
3. Update `tui/header_test.go` expectations if line count changes (keep same
   band layout contract: wide = mascot+logo, medium = logo only).
4. Verify: go test ./tui ./internal/webui.

## Issues 3 + 9 — Single chat status line; "goa" title in main panel

Current: sidebar bottom stack (`chat-ui.js buildSidebar` ~745-830):
`gchat-model-summary` (model line + `gchat-usage-line`), persona select,
autonomy select, branch/mode chip; sidebar holds the brand/title so it hides
when sidebar closed (img 60034653).

Plan (G4):
1. New composer status bar (single line, bottom of chat main panel, above
   input footer border): `[persona select] │ [autonomy select] │ model
   provider · label · level │ usage % (mini bar) │ branch`. All current
   sidebar info moves here; usage bar = inline meter fed by the same state
   fields the usage line uses today.
2. Remove the sidebar bottom controls block (`gchat-sidebar-controls`
   summary/persona/autonomy); sidebar keeps sessions only.
3. Brand: move "goa" wordmark/title into the main-panel topbar
   (`buildTopbar`) so it is always visible regardless of sidebar state;
   sidebar keeps session nav.
4. Keep ids `gchat-mode-select` / `gchat-autonomy-select` (mode.set actions
   unchanged) but relocate DOM; update model-summary click → picker still
   opens from status bar model segment.
5. Tests: update `chat_client_composer_controls_test.go`,
   `chat_client_model_summary_test.go`, sidebar tests; add status-line test
   (usage bar %, persona/autonomy selects present, title in topbar).

## Issues 4-8 — `goa attach` cluster + `goa server stop`

Code: `internal/app/attach.go` (CLI), `internal/attach/{client,session,
render}.go` (client), `internal/webui` server side (ws handler), pty test
harness in `internal/attach/render_pty_unix_test.go`.

Plan (G5):
1. (4) Exit crash/stuck: reproduce with pty harness — attach, Ctrl+C, assert
   process exits 0 within timeout, terminal restored (raw mode off). Fix root
   cause in `Run`/`finish` teardown (writeLoop drain, conn close, terminal
   restore ordering). Also guard render-after-close panics.
2. (5) Default server: `--server` optional → default `127.0.0.1:8080` (the
   `goa server` default, bootstrap.go:461). Update usage text.
3. (6) Multiple simultaneous attaches: server ws plane handler must accept N
   concurrent clients per session (broadcast frames, input serialized);
   remove/allow single-client gate if present; test two clients both receive
   frames.
4. (7) Cursor at start: on attach, before first frame, client must hide the
   local cursor and place it at home; first frame applies server cursor
   exactly. Audit `render.go` init + `sendResize` ordering (resize before
   handshake so server knows true size).
5. (8) Detach ≠ stop: detach (Ctrl+] / signal) only disconnects the client;
   server session keeps running. Audit server disconnect path for anything
   that tears down the session/server. Add `goa server stop [--server
   ADDR]`: server start writes state file `~/.goa/server/state.json` (pid,
   addr); stop reads it (or `--server` addr → matching file), SIGTERM, waits,
   reports. Auth-adjacent: local-only, pid-file guarded.
6. Verify: go test -count=1 -timeout 300s ./internal/attach ./internal/app
   (keeps prior goal's verify `./internal/app ./internal/webui/chat` green).

## Issue 10 — Dark-mode modals broken (img 2892983275)

Root cause found: `renderSelectorOptions` (`chat-modal.js` ~1043) builds
`btn(label, "gchat-option-main")` — `.gchat-option-main` has NO rule in
`chat.css` → UA default button (white bg/black text) in dark theme; and the
label is set twice (btn textContent + appended labelSpan) → "big-pickle
big-pickle" doubling.

Plan (G6):
1. Add `.gchat-option-main` themed styles (transparent bg, --gchat-fg,
   inherit row hover/active states).
2. Fix doubled label: create button with empty text, keep single labelSpan.
3. Add `color-scheme: dark light` per theme on :root (form controls,
   scrollbars, <search> inputs) + audit prompt/confirm/clarify modals for
   other unstyled classes (search input, progress, toggles).
4. Test: embedded-CSS asset test asserting `.gchat-option-main` themed rule
   exists + goja renderSelectorOptions label single-render test.

## Issue 11 — Visible reconnect state in webui

Current: `chat.js setConnStatus` → `onConnectionStatusChange` only announces
politely (screen reader); `reconnectAttempt` counted in closure
(chat.js:1726,2523) but not surfaced; `gchat-reconnect-retry` button exists
on some path.

Plan (G7):
1. Expose `state.connAttempt` on schedule_reconnect/attempt increments.
2. `chat-ui.js`: persistent slim banner at top of chat area when status is
   "reconnecting": "Reconnecting… attempt N" + spinner glyph + Retry button;
   hidden when "live"; error styling when "closed" (server unreachable) with
   Retry.
3. Test: goja — drive status changes, assert banner visibility, attempt
   count text, retry click calls reconnectTransport.

## Issue 12 — TUI spinner in webui

`internal/spinner` (`spinner.go`, `spinners.json`): Definition{Name, Interval,
Frames}. TUI drives it via `tui.SetSpinner`.

Plan (G8):
1. Server: projector/bridge op `spinner.set` {name, interval, frames, active}
   when the session's spinner/working state changes (source: same state the
   TUI filmstrip status uses).
2. Client: chat status line (G4) shows animated spinner frame (cycled with
   G._clock at interval) + status text while active; static/hidden when not.
3. Frames identical to TUI (single source: internal/spinner JSON marshalled
   server-side; client never hardcodes frames).
4. Test: projector emits op; goja cycles frames and hides when inactive.

## Goal queue

| # | Goal | Issues | Verify |
|---|------|--------|--------|
| G1 | This spec committed | — | git log --exit-code on this file |
| G2 | Model picker rework | 1 | go test ./internal/webui |
| G3 | Terminator gopher mascot | 2 | go test ./tui ./internal/webui |
| G4 | Status line + title move | 3,9 | go test ./internal/webui ./internal/webui/chat |
| G5 | Attach fixes + server stop | 4,5,6,7,8 | go test ./internal/attach ./internal/app |
| G6 | Dark-mode modal fixes | 10 | go test ./internal/webui |
| G7 | Reconnect banner | 11 | go test ./internal/webui |
| G8 | Spinner in webui | 12 | go test ./internal/webui ./internal/webui/chat |

Each goal: implement + tests + commit before complete. Commits reference
issue numbers.
