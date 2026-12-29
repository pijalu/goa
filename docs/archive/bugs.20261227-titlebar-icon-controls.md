# Title bar uses text where icons fit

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

**Resolution.** `internal/webui/assets/chat-ui.js` grew a local inline-SVG icon
factory — `ICON_PATHS` (menu / tools / diagnostics path data), `svgIcon(name)`
(`createElementNS` on the SVG namespace, `aria-hidden`, `viewBox="0 0 24 24"`,
one `<path class="gchat-icon-path">` per stroke) and `iconBtn(iconName, className,
label)`, which builds a native `<button type="button">` with an `aria-label` and a
matching `title` tooltip. `buildTopbar` now renders `#gchat-sidebar-toggle`,
`#gchat-tools-btn` and `#gchat-diagnostics-btn` through `iconBtn`, so no title-bar
control carries a bare text label. The Tools control keeps the authoritative
enabled count as a numeric badge (`#gchat-tools-btn .gchat-tool-count`,
`aria-hidden`, `String(n)` from `toolsEnabledCount`) and `updateToolsButton`
spells the number out in the tooltip (`Configure tools — N enabled`); the
accessible name stays `Configure tools`. `chat.css` gained `.gchat-icon` /
`.gchat-icon-path` (16px box, `stroke: currentColor`) and a pill badge for
`.gchat-tool-count`; the now-dead `.gchat-tools-label` rule was removed. No
inline `style`/event attribute and no remote asset, so the strict nonce CSP is
unchanged.

Tests: `internal/webui/chat_client_titlebar_icons_test.go`
(`TestTitlebarIconControlsUseInlineSVGAndAccessibleNames`,
`TestTitlebarIconControlsCarryEnabledCountBadge`,
`TestTitlebarIconsAreLocalInlineSvg`); the Tools-button assertions in
`chat_client_tools_ui_test.go` moved from the text summary to the numeric badge
plus tooltip; the hostile-payload element checks in `csp_dom_safety_test.go` are
scoped to the modal root / stream subtree that received the payload (the title
bar legitimately carries its own icon `<svg>` nodes); the e2e topbar count
assertions in `e2e/chatplane/webui_fixes_test.go`
(`topbarToolsCountExpr`) and `e2e/chatplane/webui_fixes_multitab_test.go` check the
numeric badge and the tooltip. `docs/WEBUI.md` §8.4 documents the icon-first
header controls.
