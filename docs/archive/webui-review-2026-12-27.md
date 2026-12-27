<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: WebUI review pass 2026-12-27 (items 1–14)

Closed 2026-12-27. The review was logged in `bugs.md` by `5d885977` against the
live WebUI (build `16bb4da4`) and every item is now implemented, tested and
removed from `bugs.md`, which carries the reporting guidelines only.

Five items have their own detailed archive records (they were closed first);
this record is the pass-level index and carries the remaining nine in full.

| # | Item | Root cause | Fix commits | Detail record |
|---|------|------------|-------------|---------------|
| 1 | Thinking card prints its title twice | kind label repeated the disclosure summary | `47b719f1` | this file |
| 2 | Composer slash commands sent to the model | already fixed in `16bb4da4`; e2e gap | `b2e2bd23` | `bugs.20261227-composer-slash-never-reaches-model.md` |
| 3 | Reasoning / block content escapes its card | `.gchat-pre` had no wrap/overflow rule | `47b719f1` | this file |
| 4 | Console and Terminal show the same thing | blocks plane materialized the whole grid | `eeddc7ae` | `webui-console-terminal-planes.2026-12-27.md` |
| 5 | Console / Terminal show no active cursor | cursor re-hidden on every `EnsureRenderLoop` | `eeddc7ae` | `webui-console-terminal-planes.2026-12-27.md` |
| 6 | Surface links open new browser tabs | in-UI surface navigation existed | `d1b23a7a` | this file |
| 7 | Terminal cannot scroll | lazily started legacy plane got only the attach frame | `eeddc7ae` | `webui-console-terminal-planes.2026-12-27.md` |
| 8 | Surface choice must be a start parameter | `ResolveUI` honoured `?ui=` per request | `d1b23a7a` | this file |
| 9 | Model dropdown lists only the current model | `model.changed` omitted `available_models` | `fccb424b` | this file |
| 10 | Steer target "main" is a useless dropdown | hard-coded `main` target rendered as a `<select>` | `a092e308` | `bugs.20261227-steer-target-text.md` |
| 11 | Title bar uses text where icons fit | text buttons instead of inline SVG | `6e152f35` | `bugs.20261227-titlebar-icon-controls.md` |
| 12 | Session list shows the system id instead of a preview | row labelled with the file stem | `a5d2186b` | `bugs.20261227-session-preview-rows.md` |
| 13 | `goa server` must default to the chat UI | fallback was `blocks` | `8d2cfffb` | this file |
| 14 | Theme defaults to "Server" and offers it in the select | `server` was a theme value and the boot fallback | `8d2cfffb` | this file |

---

## 1. Thinking card prints its title twice

- **Observed:** a standalone thinking card printed "Thinking" as the card header
  and again as the disclosure summary.
- **Root cause:** `kindLabelFor` mapped `thinking` to "Thinking" and
  `renderItemHead` printed it as `.gchat-msg-kind-label`, duplicating the
  disclosure summary `renderThinkingRegion` already renders.
- **Fix (`47b719f1`):** the kind label is skipped for `kind === "thinking"` (the
  streaming pill stays) and the head element is omitted when it would be empty,
  so the disclosure summary is the sole title. Assistant-attached reasoning was
  never affected.
- **Verification:** `internal/webui/chat_thinking_card_test.go` (settled card has
  exactly one "Thinking" and no `.gchat-msg-kind-label`; streaming card prints
  one "Thinking…" and keeps the pill; other kinds keep their label) plus the
  reasoning e2e in `e2e/chatplane/webui_fixes_test.go`.

## 3. Reasoning / block content escapes its card

- **Observed:** long unbroken reasoning lines rendered past the card's right
  border and past the conversation column.
- **Root cause:** the activity branch emits `<pre class="gchat-pre">` and
  `chat.css` styled `.gchat-pre` for padding/colour only, so the user-agent
  `white-space: pre` applied with no wrap and no overflow guard.
- **Fix (`47b719f1`):** `.gchat-pre` gets `white-space: pre-wrap;
  overflow-wrap: anywhere; word-break: break-word; max-width: 100%`, the
  reasoning container gets `min-width: 0; max-width: 100%`. Markdown code blocks
  keep their explicit wrap toggle.
- **Verification:** the static CSS assertions in
  `internal/webui/chat_thinking_card_test.go` and the e2e case that streams a
  600-char unbroken token and asserts `pre.scrollWidth <= pre.clientWidth` and
  the card edge inside the conversation column (it fails without the fix:
  scrollWidth 30511 vs clientWidth 880).

## 6. Surface links open new browser tabs

- **Observed:** Console/Terminal links (header strip, composer, pager/PTY modals)
  carried `target="_blank"` and announced "(opens in a new tab)".
- **Root cause:** the shared `surfaceLink` helper set target/rel and the
  accessible suffix, and the modal links reused it.
- **Fix (`d1b23a7a`):** resolved by item 8 — all in-UI surface navigation is
  gone, so no chat-shell anchor opens a new tab. External targets (Markdown
  links, citations) keep their hardened `target="_blank"` +
  `rel="noopener noreferrer"`.
- **Verification:** the DOM-level no-nav / no-`target="_blank"` assertions in
  `internal/webui/surface_start_test.go` and the e2e surface tests in
  `e2e/chatplane/webui_fixes_surface_test.go`.

## 8. Surface choice must be a start parameter

- **Observed:** `?ui=chat|blocks|cells` switched the rendered surface at runtime;
  the chat header carried a Chat/Console/Terminal strip and the legacy pages a
  "← Back to Chat" link.
- **Root cause:** `ResolveUI` inspected the `ui` query per request even though
  the rendering plane is server-wide.
- **Fix (`d1b23a7a`):** the surface is resolved once at server construction from
  `--server-ui` / `--server-cells` / `GOA_SERVER_UI` / `server.ui` and stored;
  `?ui=` and `from=chat` are ignored, the root redirect no longer forwards `ui=`,
  and the header strip, composer Console link, pager/PTY modal surface links,
  legacy "Back to Chat" anchor and the `surface*` helpers are deleted.
- **Verification:** `internal/webui/surface_start_test.go` (start matrix, DOM
  no-nav assertions, modal links, asset tokens) and the e2e suites started with
  `--server-ui blocks` / `--server-ui cells` (`e2e/chatplane/plane_test.go`,
  `webui_fixes_surface_test.go`).

## 9. Model dropdown lists only the current model

- **Observed:** the Model select contained only the active model while the merged
  config had 14 configured models.
- **Root cause:** the server's `model.changed` op carried only
  `{model, thinking_levels}`; the client replaces its list from
  `available_models` on that op, so a plain attach cleared it and the top-bar
  fell back to the single current model.
- **Fix (`fccb424b`):** `modelChangedOpData` attaches the full
  `available_models` catalogue to every `model.changed` (mirror seed, mirror
  diff, config-driven emit) and the tap tracks `lastAvailableModels` so a
  catalogue-only change also fires; the projector applies the field when present
  and preserves the list when absent; the client reducer applies it and
  `setSelectOptions` includes labels in its signature so a renamed label
  re-renders.
- **Verification:** `internal/app/chat_tap_model_mirror_test.go` (payload carries
  the configured list; catalogue diff fires),
  `internal/webui/chat/projector_ops_test.go`, the goja tests
  `internal/webui/chat_client_model_select_test.go` and the headless-browser e2e
  `e2e/chatplane/webui_model_select_test.go` (two-model fixture: switch in the
  browser, assert the `model.select` action and the select value).

## 13. `goa server` must default to the chat UI

- **Observed:** `resolveServerDefaultUI` fell back to `blocks` and the
  `--server-ui` help said "blocks (default)".
- **Fix (`8d2cfffb`):** the fallback is `chat`; `blocks` and `cells` stay opt-in
  through `--server-ui`, `--server-cells`, `GOA_SERVER_UI` or `server.ui`. CLI
  help, `docs/WEBUI.md`, `docs/CLI.md`, `configs/default.yaml`,
  `config/field_catalog.go` and the tests that assumed the old default were
  updated.
- **Verification:** `internal/app/chat_lifecycle_test.go` (default resolution
  matrix), `internal/app/server_ui_test.go` (flag conflicts),
  `config/config_server_test.go`, and the e2e suites that now start a plain
  server and expect the chat shell (`e2e/chatplane/plane_test.go`).

## 14. Theme defaults to "Server" and offers it in the select

- **Observed:** the Theme select offered Server/System/Light/Dark and defaulted
  to "server".
- **Root cause:** `THEME_VALUES`/`THEME_LABELS` included `server`,
  `validThemePref` accepted it and `getThemePref` fell back to it.
- **Fix (`8d2cfffb`):** the options are System/Light/Dark only; `validThemePref`
  rejects `server`; `getThemePref` defaults to `system` and rewrites a stored
  `server` (or any unknown value) to `system`; the inline head bootstrap in
  `chat.html` resolves `system` through `prefers-color-scheme`; the server
  palette is never applied at runtime (`applyThemeVars`/`buildThemeCSS`
  removed), so the `html[data-theme]` palettes in `chat.css` own the colours for
  all three preferences, and a `theme.changed` payload can no longer override the
  local choice.
- **Verification:** `internal/webui/chat_client_theme_test.go` (exactly three
  options, System default, media-query following, legacy `server` migration,
  persisted light/dark), `internal/webui/chat_client_static_test.go` and the e2e
  computed-colour assertions under the default theme
  (`e2e/chatplane/webui_fixes_test.go`).

---

## Gate results at closure

Observed on the final tree:

- `go vet ./...` — clean (exit 0).
- `staticcheck ./...` — clean (exit 0). The eleven findings carried by the
  WebUI chat code (two unused `core` session test helpers, five `nil`
  `context.Context` arguments in `internal/webui/chat/actions_test.go`, two
  unused test-double fields, the unused `buildInteractionResolvedOp` and an
  `S1017` prefix check) were removed; the nil-context assertions now pass a
  named `nilCtx` so the fail-closed behaviour they prove is unchanged.
- `go test -count=1 -race -cover -timeout 240s ./...` — every package passes.
- `go test -count=1 -tags=e2e -timeout 300s ./e2e/chatplane` — passes (200 s),
  with no leaked browser, mock-LLM or `goa server` process and no port left
  bound.
- `gocognit -over 15 .` / `gocyclo -over 12 .` — no finding in any file this
  batch touched, and the repo-wide count is *below* the baseline recorded when
  the batch started (`16bb4da4`: 98 cognitive / 94 cyclomatic; now 92 / 89, with
  no new findings). The remaining findings are the pre-existing test-function
  complexity baseline in unrelated packages (`e2e/chatplane`, `tui`, `core`,
  `config`, `app`, `commands`, `orchestrator`, `webui` phase-3 tests); both tools
  therefore still exit 1, exactly as they did before this batch, and CI runs them
  with `|| true` (see `bugs.md` guideline 6 for the baseline exemption).
- `docs/WEBUI.md` and `docs/CLI.md` match the delivered behaviour: `--server-ui`
  defaults to `chat`, the Theme select has no Server option and defaults to
  System, there is no in-UI surface navigation or new-tab surface link, the Model
  select lists every configured model, sidebar rows show the conversation
  preview with a detailed hover tooltip, and both console and terminal planes
  show the live cursor with a scrollable terminal.
