# No WebUI menu shortcut to set collapse state of all cards, tool calls, or thinking blocks

**Observed.** WebUI only offers a single expand/collapse-all icon button
(`#gchat-disclosure-toggle`). There is no top-bar dropdown menu letting the user
select the collapsed/expanded state of all cards, tool calls only, or thinking
blocks only.

**Expected.** A menu option on top of the WebUI opens a dropdown where the user
can choose the state (expanded/collapsed) for all cards, for tool calls, and for
thinking blocks — applying to both existing cards and future cards without a
full stream rebuild.

**Review.** `disclosureState` (`chat-ui.js`) maps disclosure keys (`<id>:tool`,
`<id>:reasoning`, `<id>:activity`) to `{open, streaming}`; `disclosuresExpanded`
is a single global boolean-or-null default used by `disclosureOpenFor` and
`fillToolItemContent`. `setDisclosuresExpanded` flips that one global flag and
updates disclosures globally; there is no per-kind default or per-kind bulk
setter, and no dropdown UI exposing per-kind state. Additionally `#gchat-topbar`
must never contain `<select>` elements (`#gchat-topbar` forbids `<select>` by
contract and tests), and Goal 2 had placed `#gchat-disclosure-toggle` directly in
the topbar icon group.

**Fix plan.**
- Add `#gchat-display-menu-btn` (`type="button"`, inline SVG icon,
  `aria-haspopup="true"`, `aria-expanded="false"`,
  `aria-controls="gchat-display-menu"`) to the right-hand `.gchat-topbar-group`
  icon group of `#gchat-topbar` in place of the inline disclosure icon so the
  topbar icon count and narrow-screen layout are unchanged.
- Mount `#gchat-display-menu` under `.gchat-main` outside `#gchat-topbar` (so its
  `<select>` controls never enter `#gchat-topbar`), styled with CSS classes only.
  Toggle on trigger click; close on Escape (returning focus to the trigger and
  never cancelling an active turn) and on outside `pointerdown` (without
  stealing focus); `pointerdown` inside the menu leaves it open. Opening one of
  the cog/display dropdowns closes the other; Tools/Diagnostics buttons close
  both.
- Populate the menu with: an All-cards row holding `#gchat-disclosure-toggle`
  (same ID, `expand`/`collapse` SVG icon, stateful `aria-label`/`title` and
  `setDisclosuresExpanded` click behavior); explicit `Expand all` and
  `Collapse all` buttons; `#gchat-tool-state-select` (`Expanded`/`Collapsed`
  values `expanded`/`collapsed`); and `#gchat-thinking-state-select` with the
  same options.
- Track nullable per-scope defaults `toolDefaultOpen` and
  `thinkingDefaultOpen` consulted by `disclosureOpenFor` and
  `fillToolItemContent` when no explicit `disclosureState[key]` entry exists.
  Explicit per-item entries win; scope defaults win over the global
  `disclosuresExpanded` flag for new items; scope defaults also suppress the
  streaming-settle auto-collapse when explicitly set.
- Add `setDisclosureScopeOpen(scope, open)` for `"all" | "tool" | "thinking"`
  (exported on `G.ui` alongside `setDisclosuresExpanded`): `"all"` delegates to
  `setDisclosuresExpanded(open)` (which also sets both scope defaults and syncs
  both selects); `"tool"`/`"thinking"` bulk-update matching `disclosureState`
  keys (`:tool` vs `:reasoning`/`:activity`) and flip matching
  `details.gchat-tool` / `details.gchat-thinking` nodes in `#gchat-stream` via
  `det.open = open` without rebuilding `<li>` items, and sync select values.
- Keep `disclosureState` and scope selects synced on manual toggles: per-`<details>`
  `toggle` listeners plus `<summary>` `click` handlers that `preventDefault()`
  and apply a single explicit `det.open = !det.open` flip (identical behavior in
  real browsers and the goja DOM stub, avoiding double-toggles), plus
  `captureDisclosures` before keyed card rebuilds and select sync after
  `reconcileStream`. Selects read `"expanded"` when all matching cards are open,
  `"collapsed"` when all are closed, and the scope default on mixed state.
- Update `TestConfigCogMenuLivesInTitleBarAndRunsConfig` which pinned
  `#gchat-disclosure-toggle` inside `#gchat-topbar` to assert its new home inside
  `#gchat-display-menu` outside `#gchat-topbar` (rule 3 contract-pin update).

**Tests.**
- New `internal/webui/chat_client_display_menu_test.go`:
  `TestTopMenuSetsToolAndThinkingCollapseIndependently`,
  `TestManualDisclosureToggleSyncsStateAndScopeSelects`.
- Updated `internal/webui/chat_client_config_cog_menu_test.go`
  (`TestConfigCogMenuLivesInTitleBarAndRunsConfig` disclosure-toggle location
  assertion).

**Validation.**
- RED before fix: `go test -count=1 -timeout 60s ./internal/webui -run
  'TestTopMenuSetsToolAndThinkingCollapseIndependently|TestManualDisclosureToggleSyncsStateAndScopeSelects'`
  failed with `#gchat-display-menu-btn must live in #gchat-topbar` and `summary
  click must toggle details closed`.
- GREEN after fix: targeted disclosure/titlebar/reasoning/config tests passed;
  `go test -count=1 -timeout 180s ./internal/webui` → `ok` (9.089s).
- Real headless Chromium: `W5_CHATPLANE_ROOT=/tmp/goa-e2e-disclosure go test -tags
  e2e -count=1 -timeout 280s ./e2e/chatplane -run
  'TestWebUIFix4ReasoningVisibilityAndDisclosureMemory'` → `ok` (16.442s; TestMain
  cleanup assertions passed, `final_ps_leaked_processes=0`, `ps` sweep clean).

**Resolution.** Implemented the Display options dropdown in
`internal/webui/assets/chat-ui.js` (`buildDisplayMenu`, `buildScopeSelectRow`,
`setDisplayMenuOpen`, `handleDisplayMenuOutsidePointer`,
`setDisclosureScopeOpen`, `disclosureOpenFor` with scope defaults, in-place
bulk updates, and manual-toggle select/`disclosureState` sync) and pure CSS
styling in `internal/webui/assets/chat.css` (`.gchat-display-menu`,
`.gchat-display-all-row`, `.gchat-display-actions`), and documented it in
`docs/WEBUI.md`. `#gchat-disclosure-toggle` keeps its ID, icon, aria-label and
`setDisclosuresExpanded` click behavior inside `#gchat-display-menu`; `#gchat-topbar`
still contains no `<select>`.

Tests: `internal/webui/chat_client_display_menu_test.go`
(`TestTopMenuSetsToolAndThinkingCollapseIndependently`,
`TestManualDisclosureToggleSyncsStateAndScopeSelects`); updated
`internal/webui/chat_client_config_cog_menu_test.go`
(`TestConfigCogMenuLivesInTitleBarAndRunsConfig`); existing
`TestCollapseExpandAllPreservesIndividualAndStreamingState`,
`TestGhostIconButtonsCarryHoverTitles`, `TestTitlebarIconControlsUseInlineSVGAndAccessibleNames`,
and `TestWebUIFix4ReasoningVisibilityAndDisclosureMemory` remain green.
