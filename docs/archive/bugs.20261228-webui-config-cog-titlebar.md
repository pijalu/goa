# Show reasoning and theme ("System") clutter the status area; no `/config` cog menu in the title bar

**Observed.** The `Show reasoning` checkbox and Theme dropdown (showing `System`)
sat loose in a bottom sidebar block (`g2`, `.gchat-sidebar-controls-section`)
alongside plugin segments, read-only badge, disclosure icon, tools button and
diagnostics button. There was no top-bar cog menu offering `/config`, Show
reasoning and Theme, and the tools/diagnostics icon buttons lived in the sidebar
instead of the title bar (`#gchat-topbar`).

**Expected.** A cog (gear) icon sits in the main title bar (`#gchat-topbar`).
Opening it shows a dropdown menu containing `/config` (runs `/config` and opens
its config selector modal), `Show reasoning` toggle, and Theme
(`System`/`Light`/`Dark`). Tools and diagnostics icons belong on the title bar;
sidebar keeps sessions only, non-quota plugin segments move into
`#gchat-status-bar`, and `#gchat-readonly-badge` moves into `#gchat-topbar`.

**Review.** `buildTopbar` (`internal/webui/assets/chat-ui.js`) built `g2`
(`.gchat-sidebar-controls-section`) with plugin segments, `roBadge`,
`reasonWrap`/`reasonChk`, `disclosureBtn`, `themeSel`, `toolsBtn`, `diagBtn` and
appended `g2` to `#gchat-sidebar` (`sb.appendChild(g2)`). `#gchat-topbar` never
held tools, diagnostics or config controls, which broke the title-bar icon
contract (`TestTitlebarIconControlsUseInlineSVGAndAccessibleNames` still asserted
SVGs inside `#gchat-sidebar` while e2e `titlebarIconIds` named them topbar
controls). `/config` on the server (`ConfigCommand.Run` → `newConfigMenu(ctx).showRoot()`)
opens a broker `selector` interaction that `chat-modal.js` already renders as a
`<dialog>` modal; `command.run` (`internal/webui/chat/actions.go:245`, body
`CommandRequest{command, args}` routed by `chatActions.runCommandOnLoop` in
`internal/app/chat_actions_config.go`) executes it for the originating client
without clearing composer input. Also found on `TestWebUIFixLongMarkdownAndMobileLayout`
(e2e): its mobile `waitFor` still asserted `#gchat-topbar select` count `>= 3`,
pinning the retired topbar-select layout that had already been replaced by
`#gchat-status-bar` (unit test `TestTitlebarIconControlsUseInlineSVGAndAccessibleNames`
already forbade any `<select>` in `#gchat-topbar`).

**Fix plan.**
- Add a `settings` gear path to `ICON_PATHS`. Build `#gchat-topbar` with sidebar
  toggle and wordmark on the left, `#gchat-readonly-badge` (`span`) and a
  `.gchat-topbar-spacer`, and a right-aligned `.gchat-topbar-group.gchat-topbar-actions`
  containing `#gchat-tools-btn`, `#gchat-diagnostics-btn`,
  `#gchat-disclosure-toggle` (kept in the topbar icon group for the later display
  dropdown goal — no display menu built here) and `#gchat-config-btn`
  (`iconBtn("settings", "gchat-icon-btn gchat-config-btn", "Settings")` with
  `aria-haspopup="true"`, `aria-expanded="false"`, `aria-controls="gchat-config-menu"`).
- Mount `#gchat-config-menu` via `buildConfigMenu` appended to `.gchat-main`
  (outside `#gchat-topbar` so no `<select>` is inside topbar), positioned by CSS
  classes only. Toggle via `hidden` and `aria-expanded`; Escape closes and
  focuses cog (handled in `handleGlobalKeydown` before composer_prompt and
  turn.cancel Escape branches, guarded by `!modalOpen`); outside `pointerdown`
  closes without stealing focus via the existing single `init` document
  `pointerdown` listener. No per-render global listener binding.
- Populate menu with `#gchat-config-open-cmd` (label `/config` + hint
  `Configuration`, closes menu once via `setConfigMenuOpen(false, false)` and
  calls `getCtx().sendAction("command.run", { command: "/config", args: "" }, null)`
  directly — never `submitComposer`, preserving draft and prompt history),
  `Show reasoning` label+checkbox, and Theme label + `#gchat-theme-select`
  (`hidden` stays `false`). Also close cog menu when opening Tools/Diagnostics.
- Retire `g2` completely; create `#gchat-plugin-segments` inside `buildStatusBar`
  (`#gchat-status-bar`) keeping `renderPluginSegments` quota filtering; keep all
  `topbarRefs` fields (`theme`, `showReasoning`, `disclosures`, `roBadge`,
  `tools`, `toolsCount`, `pluginSegments`, `spinnerFrame`, `spinnerText`,
  `configBtn`, `configMenu`) non-null after init and `statusPill` removed.
- Update stale layout tests (`chat_client_titlebar_icons_test.go`,
  `chat_client_sidebar_sessions_overflow_test.go`), update `e2e/chatplane`
  helpers to open/close the cog menu with real mouse before interacting with
  `#gchat-show-reasoning` and `#gchat-theme-select` (re-opening after reload),
  include `gchat-config-btn` in `titlebarIconIds`, and update the stale mobile
  `#gchat-topbar select >= 3` predicate to the current contract.

**Tests.**
- New `internal/webui/chat_client_config_cog_menu_test.go`:
  `TestConfigCogMenuLivesInTitleBarAndRunsConfig`,
  `TestConfigCogMenuDismissalAndFocusHandling`,
  `TestSidebarIsSessionsOnlyAndSegmentsInStatusBar` (all verified RED before
  implementation and GREEN after).
- Updated `chat_client_titlebar_icons_test.go` (`titlebarIconControlsJS` adds
  `gchat-config-btn`; `TestTitlebarIconControlsUseInlineSVGAndAccessibleNames`
  asserts tools/diag/cog inside `#gchat-topbar` and no sidebar controls section)
  and `chat_client_sidebar_sessions_overflow_test.go`
  (`TestSidebarSessionsRowsStayInsideDetailsBox` asserts sessions-only sidebar).
- New real-browser `e2e/chatplane/config_cog_menu_test.go`:
  `TestWebUIConfigCogMenuRunsConfigWithoutClearingDraft` plus shared helpers
  (`openConfigCogMenu`, `closeConfigCogMenu`, `setThemeSelectViaCogMenu`,
  `setSelectValueRaw`). Updated `e2e/chatplane/webui_fixes_test.go`
  (`setSelectValue` routes theme select through cog menu; `assertReasoningDisclosureMemory`
  and `assertReasoningKeyboardAndReload` open cog menu with real mouse before
  clicking/focusing `#gchat-show-reasoning`, close after, re-open after reload;
  `titlebarIconIds` includes `gchat-config-btn`). Updated
  `e2e/chatplane/webui_fixes_surface_test.go` mobile predicate (pins obsolete
  `<select>`s-in-topbar contract; per Global Contract 6 topbar holds no selects).

**Validation.**
- `go test -count=1 -timeout 60s ./internal/webui -run 'TestConfigCogMenu|TestSidebarIsSessionsOnly|TestTitlebarIconControls|TestSidebarSessionsRowsStayInsideDetailsBox'`
  → failed before fix (all 5 FAIL: cog missing, sidebar controls section present);
  all pass after.
- `go test -count=1 -timeout 180s ./internal/webui` → `ok` (8.605s before commit).
  `go vet ./...` and
  `go vet -tags e2e ./e2e/chatplane` → exit 0. `staticcheck ./...` → 0 warnings.
  `gocognit -over 15 .` → 0 code warnings; `gocyclo -over 12 .` → only the seven
  pre-existing baseline entries (new test flow split into helpers so no function
  exceeds 12).
- Real headless Chromium (`W5_CHATPLANE_ROOT=/tmp/goa-e2e-webui-chrome`), all
  with `TestMain` `final_ps_leaked_processes=0` and `browser_cleanup_ok=true`:
  - `-run 'TestWebUIFix5ThemeControlComputedStylesAndPersistence'` (run together
    with Fix4): Fix5 PASSED (11.00s, including read-only subtest and dark/light
    persistence). Fix4 failed only at its pre-existing `Thinking…` summary label
    assertion (`active reasoning disclosure wrong: {"summary":"Think…",...}`) —
    pre-existing `dfccee57` label staleness logged in `bugs.md` and fixed in its
    own commit, where Fix4's cog-menu reasoning steps pass end to end (archived in
    that item's archive file).
  - `-run 'TestWebUIFix1ToolsPaletteSearchToggleAndReadOnly|TestWebUIFix1ToolsConvergeAcrossTabs'`
    → `ok github.com/pijalu/goa/e2e/chatplane 21.611s` (both PASS, tools SVGs in
    topbar, real keyboard/mouse palette open, read-only switches locked).
  - `-run 'TestWebUIFix6CSPAndConsoleCleanAcrossNewControls|TestWebUIModelSelectListsConfiguredModelsAndSwitches'`
    → `ok github.com/pijalu/goa/e2e/chatplane 23.959s` (both PASS; strict CSP and
    console clean across theme select via cog menu, tools palette, reasoning).
  - `-run 'TestWebUIConfigCogMenuRunsConfigWithoutClearingDraft|TestWebUIFixLongMarkdownAndMobileLayout'`
    → `ok github.com/pijalu/goa/e2e/chatplane 17.647s` (both PASS). Cog test
    proved real-mouse cog open with menu below topbar and inside viewport,
    `/config` item closing menu once without clearing typed composer draft,
    server `/config` opening `Settings:` selector `<dialog>` with `profile` and
    `model` options, Escape closing dialog with draft intact, and real-mouse
    outside click closing reopened menu. Mobile test proved 390px layout without
    horizontal overflow and Tools dialog opening from the topbar button.
  - Visually inspected `config-cog-menu-open.png`, `dark-chat.png`,
    `light-chat.png`, and `config-cog-command-dialog.png`: gear/tools/diagnostics
    icons sit in title bar right group, cog menu shows `/config` + `Configuration`,
    `Show reasoning` checkbox and `Theme System` select; sidebar holds only
    Sessions in both dark and light themes. Inspecting `config-cog-command-dialog.png`
    surfaced pre-existing red trash icons on `/config` action rows — logged as its
    own `bugs.md` item and fixed in a separate commit before goal completion.

**Resolution.** Moved the WebUI configuration chrome out of the sidebar into
the title bar and a cog dropdown, and retired the sidebar controls section.
`ICON_PATHS.settings` adds a two-path gear SVG. `buildTopbar` now appends
`#gchat-readonly-badge`, a `.gchat-topbar-spacer`, and
`.gchat-topbar-group.gchat-topbar-actions` holding `toolsBtn`, `diagBtn`,
`disclosureBtn` and `configBtn`. `buildConfigMenu` mounts `#gchat-config-menu`
under `.gchat-main` with `hidden` toggled by `setConfigMenuOpen`, containing
`#gchat-config-open-cmd` (dispatches `command.run` `/config` via `getCtx().sendAction`
after closing menu once), the Show reasoning label+checkbox and Theme select.
`isConfigMenuOpen` and `handleConfigMenuOutsidePointer` run inside existing
`handleGlobalKeydown` Escape priority and `init`'s single document `pointerdown`
listener (zero extra listeners per render). `buildStatusBar` creates
`#gchat-plugin-segments` inside `#gchat-status-bar` and stores it on
`topbarRefs.pluginSegments`. `chat.css` styles `.gchat-topbar-actions`,
`.gchat-config-menu` (+ `[hidden] { display: none; }` override), menu rows,
`.gchat-badge-readonly` badge appearance and `.gchat-status-bar .gchat-plugin-segments`.
`docs/WEBUI.md` updated for the cog menu, icon group, sessions-only sidebar and
relocated reasoning/theme controls.

Tests:
- `internal/webui/chat_client_config_cog_menu_test.go` (`TestConfigCogMenuLivesInTitleBarAndRunsConfig` — new, `TestConfigCogMenuDismissalAndFocusHandling` — new, `TestSidebarIsSessionsOnlyAndSegmentsInStatusBar` — new).
- `internal/webui/chat_client_titlebar_icons_test.go` (`titlebarIconControlsJS` / `TestTitlebarIconControlsUseInlineSVGAndAccessibleNames` — updated).
- `internal/webui/chat_client_sidebar_sessions_overflow_test.go` (`TestSidebarSessionsRowsStayInsideDetailsBox` — updated).
- `e2e/chatplane/config_cog_menu_test.go` (`TestWebUIConfigCogMenuRunsConfigWithoutClearingDraft` — new real-browser check).
- `e2e/chatplane/webui_fixes_test.go` (`setSelectValue`/`assertReasoningDisclosureMemory`/`assertReasoningKeyboardAndReload`/`titlebarIconIds` — updated helpers).
- `e2e/chatplane/webui_fixes_surface_test.go` (`TestWebUIFixLongMarkdownAndMobileLayout` mobile predicate — updated to pin no `<select>` in topbar).
