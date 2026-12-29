<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: WebUI chat — model summary/picker, TUI-parity status block, sessions, icons, title (2026-02-02)

Closed 2026-02-02. Eight items (W1–W8) were logged in `bugs.md`, fixed with
client tests (goja harness) plus server tests, and verified in the browser
against a rebuilt binary with a headless Chromium session
(`/tmp/goa-webui-review/01..06*.png`). `bugs.md` again carries only the
reporting guidelines and an empty `# To fix`.

## W1 model summary button + model/params picker
- Sidebar model/thinking selects replaced by one summary button:
  `(provider) model • level • [quota]` over the usage line; click opens the
  picker modal — provider header, "Models" + search, rows with Vision badge /
  ctx size / active check, "Effort" discrete slider (green→blue gradient,
  white thumb) bound to `thinking.set`.
- Catalogue updates re-render the open picker; search filters by label /
  model id / provider; row click sends `model.select` with provider.

## W2 usage stats in the chat UI
- Server `StatusView`/`StatusPatch`/Snapshot/RotationSeed carry the TUI footer
  stats: speed_tok_per_sec, tool_calls, cache_hit_avg/last/seen,
  micro_compacts, cost_usd/show_cost; `chat_tap` seeds them; the sidebar
  renders the TUI usage line (`↑/↓ tok, tok/s, CH:avg▸last, TC:n, ctx,
  c:m-n, $cost`) with webui styling.

## W3 persona TUI parity
- Persona select lists mode-registry majors with TUI labels
  (Coder/Planner/Reviewer/Coding Posture…), no visible label, defaults to the
  live session major; autonomy select uses raw TUI levels
  (yolo/solo/confirm/review); `mode.set` accepts registry majors.

## W4 sessions list scrollable
- The scroll chain broke in Chrome: `<details>` children render through an
  anonymous `::details-content` slot that is not a flex container. The slot is
  now styled as a flex container so the inner scroll container shrinks inside
  the clipped details box (verified live: scrollHeight 331 > clientHeight 167).

## W5 session rows show first message + hover details
- Rows render the trimmed first user message (never the timestamp stem) with
  ellipsis; hover title carries name, longer preview, date, events/tokens,
  models. Pinned by `chat_client_session_row_test.go`.

## W6 icon-first ghost buttons
- Shared inline-SVG icon set extended (plus, x, branch, copy, trash, pencil,
  refresh, chevrons, expand/collapse, link, dots); `.gchat-icon-btn` restyled
  as open-webui ghost (transparent, muted fg, subtle hover) with accent/danger
  variants. All payload-free text buttons converted to icon buttons with
  `title` hover text; semantic actions keep words (Resume, Undo, Retry prompt,
  Queue after turn, Load full output, Reconnect stream).

## W7 title "goa" + gopher icon
- `chat.html` `<title>goa</title>`, gopher favicon `goa-icon.png` (generated,
  128px, embedded + allowlisted, hashed into ChatAssetV); sidebar header
  wordmark "goa" with the gopher logo.

## W8 quota inline in summary line
- Quota plugin segments render inline at the end of the model summary line
  through the shared ANSI→tone parser; the standalone status area no longer
  duplicates them (quota-only updates hide it).

## Commits
- 6b8b86ad docs: log 8 webui issues
- dc2df8c8 feat(webui): status payload carries TUI usage stats and persona fields
- 72e44c38 webui/chat: model summary button with picker, TUI-parity persona/usage lines
- d44af346 webui/chat: title goa + gopher icon (favicon, sidebar wordmark)
- 9f27d6f4 webui/chat: icon-first ghost buttons with hover text
- 96867b3a webui/chat: TUI modeline row, sessions scroll fix, patch-diff split

## Validation
- `go vet ./...`, `staticcheck ./internal/webui/...`,
  `gocognit -over 15 .`, `gocyclo -over 12 .` (only the pre-existing
  `pushPluginSegments` 13 warning remains, noted),
  `go test -count=1 -race -timeout 300s ./internal/webui ./internal/app` — all
  green. Browser-verified headless with screenshots in /tmp/goa-webui-review;
  validation server (pids on :18477) killed with `kill -9` + ps-verified,
  `agent-browser close --all` run.
