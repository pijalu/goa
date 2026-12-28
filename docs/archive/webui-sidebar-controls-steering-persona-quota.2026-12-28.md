<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: WebUI sidebar layout, composer steering/persona, quota ANSI (2026-12-28)

Closed 2026-12-28. All four items were reproduced against the live WebUI with a
headless browser (screenshots + DOM geometry), logged in `bugs.md`, fixed, and
verified against a rebuilt server. `bugs.md` again carries the reporting
guidelines only.

| # | Item | Root cause | Fix commits | Detail |
|---|------|------------|-------------|--------|
| 1 | Sidebar controls render on top of the session list | sessions `<details>` flex-shrunk below its content height without clipping children; controls panel appended below sessions | `405a4970` + `e0c1a43d` (after `41a05ef7` logging) | this file §1 |
| 2 | Steering "When busy" dropdown still present in the composer | `gchat-busy-mode` select whose visible value reads "Steer (default)" | `f7f8b44d` | this file §2 |
| 3 | Persona control not identifiable | mode select had only an aria-label, showed bare "normal" | `f7f8b44d` | this file §3 |
| 4 | Quota status prints raw ANSI escapes | sidebar status area set segment `textContent` verbatim | `26f362dd` | this file §4 |

---

## 1. Sidebar controls render on top of the session list

- **Observed:** model/thinking/autonomy selects drew over session rows; clicks
  on lower rows were intercepted by the controls panel (`section#gchat-sidebar-controls`
  covering the rows at the click point).
- **Root cause:** the sidebar is a flex column; the sessions `<details>` is a
  shrinkable item with `min-height: 0`. When controls and status filled the
  column, the details shrank below its content height while its inner scroll
  container kept a larger fixed `max-height` and the details did not clip, so
  rows overflowed visibly under the sections around them.
- **Fix:** the controls panel is inserted directly under the sidebar header
  (model select on top, as requested), the sessions details fills the remaining
  space (`flex: 1 1 auto`, usable `min-height`) and clips its children
  (`overflow: hidden`), and the scroll container is a shrinkable flex item, so
  the list scrolls inside its own box at every viewport height.
- **Verification:** `TestSidebarSessionsCSSClipsShrunkDetails` (static CSS),
  `TestSidebarSessionsRowsStayInsideDetailsBox` (live DOM: controls above,
  status below, content inside the details box, no row crossing the boundary),
  plus a headless-browser re-check with screenshots.

## 2. Steering "When busy" dropdown still present

- **Observed:** the composer toolbar showed a select reading "Steer (default)".
- **Root cause:** the `gchat-busy-mode` "When busy" select (auto/steer/queue).
- **Fix:** the select is removed; submitting while busy always steers (the
  previous default, `mode: "auto"`). Queuing a message for after the current
  turn stays available through the existing "Queue after turn" retry action on
  `turn_busy` delivery failures.
- **Verification:** `TestComposerOmitsObsoleteCommandButton` asserts the
  element is absent; the read-only control sweep in `chat_client_ui_test.go`
  no longer lists it.

## 3. Persona control not identifiable

- **Observed:** the persona (mode) select in the composer toolbar showed only
  the raw mode value ("normal") with no visible label.
- **Fix:** the select sits in a visible labeled group (`.gchat-persona` with a
  "Persona" label bound via `for`); the `mode.set` action and read-only
  disabling are unchanged.
- **Verification:** `TestComposerOmitsObsoleteCommandButton` asserts the group,
  the visible label text, and toolbar containment; browser screenshot.

## 4. Quota status prints raw ANSI escapes

- **Observed:** the sidebar plugin status area printed e.g.
  `[ [38;2;63;185;80m11% [0m]`.
- **Root cause:** the provider-quota plugin wraps each window percentage in
  SGR RGB sequences (via `goa.segmentColor`) for the terminal footer; the app
  projects the same rendered strings to the WebUI, whose status renderer set
  them as raw `textContent`.
- **Fix:** a shared parser (`quotaStatusFragment` in `chat-ui.js`, exposed on
  `GoaChat.ui`) turns SGR RGB spans into `.gchat-quota-value` elements with a
  semantic `data-quota-tone` (ok/warn/critical), strips other control
  sequences, and passes plain text through. The model-details dialog delegates
  to the same parser instead of its private copy, so the sidebar and the
  dialog render quota identically.
- **Verification:** `TestPluginSegmentsQuotaANSIRendersReadableColors` (escapes
  stripped, tones mapped, mixed segments join, empty update clears) and
  `TestModelDetailsDialogQuotaUsesSharedANSIParser`; browser screenshot shows
  `[ 6% | 12% ]` with colored percentages.

## Validation

- `go vet ./...` — PASS
- `staticcheck ./internal/webui/...` — PASS
- `gocognit -over 15 .` — PASS
- `gocyclo -over 12 .` — one pre-existing warning (`pushPluginSegments`, 13,
  introduced by `e7dfe593`, unrelated to this change and noted per guideline)
- `go test -count=1 -race ./internal/webui ./internal/app` — PASS

## User-facing behavior

The sidebar reads top-down: header (New/Branches), model + thinking + autonomy
controls, session list filling the rest of the column with its own scroll, and
the status section at the bottom. The composer toolbar is
attach/file/Persona/send/stop; steering while busy is the implicit default and
failed busy sends offer "Queue after turn". Quota renders as readable colored
percentages both in the sidebar status area and in the model-details dialog.
