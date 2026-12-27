# Bug and feature Tracking

## Guideline
1. Create a detailed fix plan for each bug - the plan must contain test approach and validation steps - execute the plan and validate the fix when all elements are in place.
2. Any issues found must be fixed and the fix plan must be updated accordingly.
3. Issues found during testing must be fixed and the fix plan must be updated accordingly.
4. Each bug should be moved to docs/archive when tested and closed as the associated plan.
5. Use interactive shell/filmstrip to validate the output of the tool - you must verify the actual terminal output.
6. Check code quality with each tool run separately (do not chain them with `;` or `&&`):
- `go vet ./...`
- `staticcheck ./...`
- `gocognit -over 15 .`
- `gocyclo -over 12 .`
- `go test -count=1 -race -cover ./...`
Fix any issues.
7. Name files, tests, and helpers after the behavior or property they verify — never after milestone/wave/micro-goal codes (e.g. `M13`, `m13`, `M1.3`, `W2`). Examples: `crash_log_preservation_test.go` and `TestProcessTerminalStopConcurrentIdempotent`, not `*_m13_test.go` or `Test...M13`.
! For cognitive and cyclomatic complexity, Pre-existing warnings are acceptable only if they are unrelated to the change and explicitly noted !

At the end of the session - the bug list should be empty, change committed and this file should only contain the guidelines for bug reporting.
If new items are added, restart the process.

Use goals to execute the fix plan - focus on micro tasks goals with new contextto lower context usage - use todos for micro tasks that should share context

Commit at the end of each fix with a clear and descriptive commit message

## Report format
Describe the bug or feature request under `# To fix` below. Keep one section
per item with a short title, the observed behavior, and the expected behavior.

# To fix

Review pass 2026-12-27 against the live WebUI (build at `16bb4da4`). Each item has
the observed behaviour, the expected behaviour, the review finding with
file:line evidence, the fix plan, the test approach and the validation step.

---

## 1. Thinking card prints its title twice

**Observed.** A standalone thinking card shows "Thinking" as the card header (with
a `streaming` pill) and then "Thinking" again as the disclosure summary inside it.

**Expected.** One title per card — the disclosure summary is the only
"Thinking" / "Thinking…" label.

**Review.** `kindLabelFor` maps `thinking` to "Thinking"
(`internal/webui/assets/chat-ui.js:3755-3760`) and `renderItemHead` prints it as
`.gchat-msg-kind-label` (`chat-ui.js:3777`), while `renderThinkingRegion` already
renders the disclosure summary (`chat-ui.js:3413`). Assistant-attached reasoning
does not print the kind label, so only standalone thinking items are affected.

**Fix plan.** Skip the kind label for `kind === "thinking"` in `renderItemHead`
(keep the streaming pill); the disclosure summary stays the sole title.

**Tests.** Goja DOM test: a settled thinking item yields exactly one "Thinking"
text in the card and no `.gchat-msg-kind-label`; a streaming item yields one
"Thinking…". E2E: reasoning screenshots show a single title.

**Validation.** `go test -count=1 -race -timeout 150s ./internal/webui/...` plus the
reasoning e2e test and screenshot review.

---

## 2. Composer slash commands sent to the model

**Observed.** Typing `/session` (or any `/…`) in the chat composer submitted a
prompt to the model instead of running a goa command.

**Expected.** A trimmed line starting with `/` and carrying no pending image
attachment runs as a command (`command.run`), matching the TUI.

**Review.** Already fixed in commit `16bb4da4`
(`isSlashCommandLine`/`submitSlashCommand`, `chat-ui.js:2388-2410`, unit test
`internal/webui/chat_composer_slash_test.go`). The report predates that build.
Gap: no headless-browser test proves a slash line never reaches the model.

**Fix plan.** No product change; add e2e coverage.

**Tests.** E2E: type `/session` in the live composer, assert the mock LLM received
no completion request containing the slash text, and that a plain follow-up prompt
is still submitted as a prompt.

**Validation.** `go test -count=1 -tags=e2e -timeout 300s ./e2e/chatplane`.

---

## 3. Reasoning / block content escapes its card

**Observed.** Long unbroken reasoning lines render past the right border of the
card and past the conversation column.

**Expected.** Reasoning pre content wraps (or scrolls) inside the card; the
conversation column never overflows horizontally.

**Review.** The activity branch of `renderThinkingRegion` emits
`<pre class="gchat-pre">` (`chat-ui.js:3450`). `chat.css` styles `.gchat-pre` only
for padding/colour (`internal/webui/assets/chat.css:897`), so the user-agent
`white-space: pre` applies with no wrap and no overflow guard. `.gchat-pre-wrap`
exists (`chat.css:816`) but is never applied.

**Fix plan.** Give `.gchat-pre` `white-space: pre-wrap; overflow-wrap: anywhere;
word-break: break-word; max-width: 100%`, and `min-width: 0` on the reasoning
container. Leave Markdown code blocks on their existing wrap toggle.

**Tests.** Static CSS test asserting the `.gchat-pre` rule wraps; e2e: a reasoning
item containing a 600-char unbroken token must satisfy
`pre.scrollWidth <= pre.clientWidth` and the card's right edge stays inside the
conversation column.

**Validation.** Unit + e2e + screenshot review.

---

## 4. Console and Terminal show the same thing

**Observed.** Live probe (`--server-ui chat`, one prompt sent): the Console page
(`?ui=blocks`) renders `#blocks` with 7 blocks **and** `#rows` with the same 53-row
TUI screen (mascot banner); the Terminal page (`?ui=cells`) renders the identical
53-row grid and nothing else. Both surfaces look like the same terminal mirror.

**Expected.** Console = conversation as HTML flow (`#blocks`) with only a bottom
chrome band in `#grid`. Terminal = the live cell grid with scrollback.

**Review.** In the blocks plane `#grid` still holds the whole screen (53 rows
including the mascot) instead of the chrome band: the band restriction in
`internal/webui/assets/app.js:314-346` only applies once band/overlay chrome
arrives, and with `--server-ui chat` the legacy plane is fed by the lazily started
TUI render loop (`internal/webui/server.go:481`, `internal/app/app_chat.go:245`)
which paints the full screen regardless of plane.

**Fix plan.** In the blocks plane, clip `#grid` to the chrome band (bottom rows) so
Console never shows transcript/mascot cells; keep the full grid in the cells plane.

**Tests.** E2E: blocks page `#rows` count equals the chrome band height (no mascot
cells); cells page `#rows` equals the screen row count.

**Validation.** E2E + screenshots of both surfaces.

---

## 5. Console / Terminal show no active cursor

**Observed.** Probe: cells page `#caret.hidden === true` with an empty style (no
caret); blocks page caret visible at `left: 8px; top: 32px`.

**Expected.** Both surfaces show the active cursor at the engine cursor cell.

**Review.** `placeCaret` hides the caret when the frame carries no cursor or the
cursor sits outside the band window (`app.js:309-346`). The lazily-started legacy
plane only receives the attach frame (`server.go:638 term.AttachFrame`), which
carries no cursor, so the caret never appears.

**Fix plan.** Diagnose the `cur` emission for lazily started legacy planes; ensure
the attach frame and subsequent ticks carry the cursor and that `placeCaret` maps
it in the cells plane.

**Tests.** E2E: after opening Console and Terminal, `#caret` is not hidden in both
and its style carries `left`/`top`; it follows the input line.

**Validation.** E2E.

---

## 6. Surface links open new browser tabs

**Observed.** Console/Terminal links (header strip, composer, pager/PTY modals)
carry `target="_blank" rel="noopener noreferrer"` and announce
"(opens in a new tab)".

**Expected.** In-place navigation; no new window.

**Review.** `surfaceLink` sets target/rel and the accessible suffix
(`chat-ui.js:739-743`); the modal links reuse it (`chat-modal.js:1369,1390`).

**Fix plan.** Resolved by item 8 — the in-UI surface navigation is removed, so no
surface link opens a new tab. Any remaining same-session link must be a plain
anchor.

**Tests.** E2E/static: no anchor in the chat shell carries `target="_blank"`.

**Validation.** E2E.

---

## 7. Terminal cannot scroll

**Observed.** Probe (cells page): `#screen` scrollHeight == clientHeight (876),
`#scrollback` has 0 children, setting `scrollTop = 200` leaves it at 0.

**Expected.** Terminal keeps scrollback rows that scrolled off the top and the
screen scrolls through history.

**Review.** `app.js:189-200` feeds `#scrollback` only for the cells plane, from
transcript rows shipped by the server. With the chat-default server the legacy
plane only receives the attach frame, so no rows arrive (`scrollbackCount: 0`).

**Fix plan.** Same root cause as 4/5: feed live frames (grid + transcript) to the
lazily started legacy plane; then verify scrollback accumulates and `#screen`
scrolls.

**Tests.** E2E: cells page after ≥2 prompts has `#scrollback` children > 0,
`scrollHeight > clientHeight`, and a `scrollTop` write sticks.

**Validation.** E2E.

---

## 8. Surface choice must be a start parameter

**Observed.** `?ui=chat|blocks|cells` switches surfaces at runtime; the chat header
carries a Chat/Console/Terminal nav strip; legacy pages show "← Back to Chat".

**Expected.** The surface is chosen at server start (`--server-ui chat|blocks|cells`
or `server.ui`); it is not switchable afterwards; no in-UI surface navigation.

**Review.** `ResolveUI(r.URL.Query().Get("ui"), …)` overrides the page UI per
request (`internal/webui/server.go:435`) even though the rendering plane is
server-wide (`server.go:494-496`). The nav strip lives at `chat-ui.js:762-782`
(plus `surfaceURL`/`surfaceLink` `chat-ui.js:699-745`), the back link at
`plane.go:80-86`, `page.go:45-52`, `server.go:498-509` and `index.html:16`.

**Fix plan.** Remove the runtime `ui=` override, the `from=chat` back link, the
header surface strip, the composer Console link and the modal surface links; keep
`--server-ui` / `server.ui` as the only selector. Update `docs/WEBUI.md` and the
surface-navigation tests.

**Tests.** HTTP: `?ui=blocks` on a chat server still serves the chat shell; legacy
pages carry no nav/back link; unit tests updated accordingly; e2e asserts no
`nav.gchat-surface-nav` and no `target="_blank"` anchors.

**Validation.** Unit + e2e + docs.

---

## 9. Model dropdown lists only the current model

**Observed.** The Model select contains only the active model, although the merged
config has 14 configured models (`goa config get models --json` → 14).

**Expected.** Every configured model is listed and selectable.

**Review.** Root cause: the server's `model.changed` op never carries
`available_models`. `seedNonItemMirrorsOnLoop` (`internal/app/chat_tap.go:241-243`)
and the diff in `buildMirrorOps` (`chat_tap.go:699-701`) send only
`{model, thinking_levels}`, while the client replaces the list from
`d.available_models` on that op (`internal/webui/assets/chat.js:1270`), clearing it
when the field is absent. The list is only filled by a rotation seed
(`chat_tap.go:321`), so a plain attach leaves it empty and the topbar falls back to
the current model (`chat-ui.js:923-930`). `availableModelsForApp`
(`internal/app/chat_serialize.go:215`) already returns all configured models.

**Fix plan.** Include `available_models` in the `model.changed` seed and in the
diff when the list changes; keep `applyOpModelChanged`
(`internal/webui/chat/projector_ops.go:326`) applying it.

**Tests.** App test: the `model.changed` payload carries the full configured list;
projector test: the op replaces `available_models`; goja test: model select options
equal the configured models; e2e: fixture with two models, switch in the browser
and assert the `model.select` action and the select value.

**Validation.** Unit + e2e.

---

## 10. Steer target "main" is a useless dropdown

**Observed.** The header renders a "Steering target" select whose only option is
`main`.

**Expected.** No dropdown for a single target — show the target as plain text;
render a select only when real orchestration targets exist.

**Review.** `SteerTargets` is hard-coded to `[{Name:"main"}]` in the empty seed
(`internal/app/chat_tap.go:290`) and the rotation seed (`chat_tap.go:329`); the
projector recomputes them from orchestration ops
(`internal/webui/chat/projector_ops.go:301`). The client always builds a select and
only disables it when there is one option (`chat-ui.js:836-843`, `962-963`).

**Fix plan.** Render the single target as text (no `<select>`); wire real
orchestration targets into the seed.

**Tests.** Goja: single-target state renders no select but shows the target text;
multi-target state renders the select. App test: orchestration targets reach the
seed.

**Validation.** Unit + e2e screenshot.

---

## 11. Title bar uses text where icons fit

**Observed.** Top bar shows "Tools 6 enabled", "Diagnostics" and bare selects; the
`☰` sidebar toggle is the only icon.

**Expected.** Icon-first controls with accessible names/tooltips; text only where a
word is needed.

**Review.** `buildTopbar` (`chat-ui.js:751-914`) creates `btn("Diagnostics", …)`, a
Tools button with a text span and a text "Show reasoning" label.

**Fix plan.** Add local inline-SVG icon helpers (no remote assets, no inline style
or event attributes) for Tools, Diagnostics and the sidebar toggle; keep
`aria-label`/`title`; show the enabled count as a badge.

**Tests.** Static DOM test: icon buttons contain an `<svg>` child, keep an
accessible name and carry no bare text label; CSP gate stays green.

**Validation.** Unit + e2e CSP check + screenshot.

---

## 12. Session list shows the system id instead of a preview

**Observed.** Sidebar rows show `1798371…` (the session file stem) with the first
message as tiny muted meta.

**Expected.** The row shows the conversation preview; hover shows a longer preview
with details (context, turns, models, date).

**Review.** `renderSessionList` labels the row with `s.name`
(`chat-ui.js:1154-1156`) and prints `first_message` only as muted meta (`1162`).
`SessionEntryMeta` (`internal/webui/chat/model.go:222-230`) carries `first_message`,
`event_count`, `token_total`, `date_ms` but no model list.

**Fix plan.** Use a trimmed `first_message` as the row label (fallback to the name
when empty) and set `title` to multi-line details (name, preview, date, events,
tokens, models); add `models []string` to `SessionEntryMeta` and populate it in
`sessionsForApp`.

**Tests.** App test: session meta carries models; goja: the row label is the
preview and `title` carries the details; e2e: assert label text and title.

**Validation.** Unit + e2e.

---

## 13. `goa server` must default to the chat UI

**Observed.** `resolveServerDefaultUI` falls back to `"blocks"`
(`internal/app/webui_chat.go:208`); the `--server-ui` help says "blocks (default)"
(`internal/app/bootstrap.go:463`).

**Expected.** The default is `chat`; `blocks`/`cells` remain available through
`--server-ui` or `server.ui`.

**Review.** The fallback lives in `resolveServerDefaultUI`; CLI help and docs also
state the old default, and tests assume a blocks default (e.g. e2e
`TestDefaultBlocksAndPlaneOverrides`).

**Fix plan.** Default to `chat`, update CLI help, `docs/WEBUI.md`, `docs/CLI.md`
and the tests that assumed the blocks default.

**Tests.** Unit: default resolution. E2E: a plain server serves the chat shell; an
explicit `--server-ui blocks|cells` still serves the legacy pages.

**Validation.** Unit + e2e + docs grep.

---

## 14. Theme defaults to "Server" and offers it in the select

**Observed.** The Theme select offers Server/System/Light/Dark and defaults to
"server".

**Expected.** No "Server" option. Default is System: follow the OS
light/dark preference via `prefers-color-scheme`.

**Review.** `THEME_VALUES`/`THEME_LABELS` include `server` (`chat-ui.js:386-387`),
`validThemePref` accepts it (`chat-ui.js:262-264`) and `getThemePref` falls back to
`"server"` (`chat-ui.js:266-273`). The server palette (`st.theme.vars`) is applied
only while the preference is `server` (`applyThemeVars`, `chat-ui.js:299-308`).

**Fix plan.** Remove `server` from the allowed values, labels, select options and
boot fallback; migrate a stored `server` (or any invalid value) to `system`. Keep
the server palette payload only where it is still used (documented server palette
under a system/dark/light theme must not override the user's choice).

**Tests.** Goja theme tests updated: options are exactly System/Light/Dark; default
is System; stored `server` migrates to `system`; system follows the media query;
light/dark still persist. E2E: computed colors under the default System theme.

**Validation.** Unit + e2e + `docs/WEBUI.md` update.
