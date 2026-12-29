# Config menu action rows render bogus delete (trash) and Add controls that dismiss or ignore the menu

**Observed.** In real headless Chromium, opening `/config` (via the title-bar
cog menu) showed the `Settings:` selector dialog with a red trash `Delete …`
icon on every row (`Mode`, `Active model`, `Bash`, `Goals`, `Theme`, … — 24
buttons on the root page, confirmed by browser DOM probe). Clicking a trash
button on an action row (or pressing `-`/`Delete` on it in TUI) emitted
`__delete__<key>` with `closes=true` on the non-sticky selector: the dialog
closed and `configMenu.showSubMenu("__delete__<key>")` had no handler, so the
menu silently vanished without opening any setting. Pages without an add
handler (`Settings:` root, value pickers) also rendered an `Add item` button
(below the option list) and a `+` keyboard action that emitted `__add__` (which
no handler accepts, again dismissing the selector without action); TUI
`/config` root also showed `+ add / - delete` in its hint line. Members and MCP
server lists (whose callbacks expect real member/server names, not
`__delete__<name>`) and Model manager (`Edit …`/`Remove …` action rows) likewise
had bogus `can_delete` trash icons.

**Expected.** Non-deletable action/value rows in config menus never render
delete trash icons, never count toward delete hints, and ignore `-`/Delete for
deletion (consumed without emitting or closing). Pages with no add handler
never render an `Add item` button, never show `+ add` hint and never emit
`__add__` from `+`. Pages with real delete or add behavior keep working: Teams
list still deletes real teams via confirmation and adds teams; Members and MCP
server lists still add via their explicit `__add__` rows and `+` hotkey; Model
manager still adds via its `Add model…` row / `+` hotkey and removes via its
explicit `Remove …` rows.

**Review.** `tui.CanDeleteItem` defaults to `!item.NonDeletable &&
!isSelectorSentinel(item.Value)` and `tui.KeymapHasAdd` defaulted to
`!km.ReorderMode` — defaults designed for `/model` and `/provider` pickers
whose callbacks handle `__delete__`/`__add__`. `SelectorItem.NonDeletable` doc
explicitly says "Use for action rows, sentinel rows, and built-in entries", and
`config_orchestrator.go` follows that convention, but `configMenu.selectPage`
(`core/commands/config.go`) left `NonDeletable` false on all ~40 navigation and
value-picker pages and passed no keymap (`SelectOption` with zero keymap).
`modelManagerItems` (`core/commands/config_tail.go`) also omitted
`NonDeletable: true` on its `Edit …`/`Remove …` action rows while its callback
handled `__edit__`/`__remove__` rather than `__delete__`. Consequently
`optionItemsFromSelectorItems` (`internal/app/chat_serialize.go`) sent
`can_delete: true` for every row and `buildSelectorInteractionView`
(`internal/app/chat_presenter.go`) sent `can_add: true`. `chat-modal.js`
rendered trash buttons on `opt.can_delete` and an `Add item` button on
`entry.can_add`. On non-sticky selectors `ClosesOnSelectorEmit` returns `true`
for every emit, so any delete/add produced a closing `StatusAnswered` outcome
with value `__delete__<key>` / `__add__`, delivered to the callback with
`ok=true` into unhandled `showSubMenu` keys or generic member/MCP edit openers.

**Fix plan (final, updated during implementation per guidelines 2–3).**
- Add `DisableAdd bool` to `tui.SelectorKeymap` (zero value unchanged).
  `KeymapHasAdd` returns `!km.ReorderMode && !km.DisableAdd`.
  `Selector.handleHotkey` case `'+'` consumes `+` without emitting when
  `DisableAdd` (non-ReorderMode). `Selector.renderHint` omits `+ add` when
  `DisableAdd` and shows `- delete` only if deletable items exist; keep
  zero-keymap hint bytes identical. Explicit `__add__` option rows stay
  selectable via normal `select` resolution (which never consults
  `KeymapHasAdd`), and broker `tuiSelectorPolicy.ResolveEmit("add")` already
  refuses when `view.CanAdd` is false.
- `configMenu.selectPageWith(title, items, current, km, nonDeletable, cb)`
  preserves `pageGen`/`navSeq` guard, optionally copies items with
  `NonDeletable: true`, and routes through `SelectOptionKeyed` ONLY when
  `km.DisableAdd` is true (so pages with default keymap continue through plain
  `SelectOption` — critical so hosts/tests that override `SelectOptionFunc` on
  an already-wired context are never bypassed).
  - Default `selectPage` (root, value pickers, navigation pages, and confirm
    pages like `Remove team …?`) uses `DisableAdd: true` + `NonDeletable: true`.
  - Teams list (`openTeams`) calls `selectPageWith` with `SelectorKeymap{}` and
    `nonDeletable=false` for team rows, marking `"active"` and `"__add__"` rows
    `NonDeletable: true` so only real teams are deletable and `+`/`-` hotkeys
    still work (team delete still opens `confirmRemoveTeam`).
  - Members list (`openTeamMembers` page in `config_teams.go`) and MCP server
    list (`mcpWizard.serverList` in `mcp_wizard.go`) call `selectPageWith` with
    `SelectorKeymap{}` and `nonDeletable=true` (rows not deletable via
    `__delete__`, `+` add still handled by their `__add__` cases).
- Mark `modelManagerItems` rows `NonDeletable: true` (`config_tail.go`); keep
  `settingModels` on plain `SelectOption` so `+` add and explicit `Edit`/`Remove`
  rows work unchanged.
- Update `TestTeamConfigMenuDeleteHotkey_Filmstrip`'s fake selector bridge in
  `internal/app/team_filmstrip_test.go` to stub `SelectOptionKeyedFunc` alongside
  `SelectOptionFunc` via a shared `pushSel` closure (same bridge pattern as
  `core/goa_command_tool.go`), because `SelectOptionKeyed` takes precedence over
  `SelectOptionFunc` when both callbacks are non-nil on a wired context; all
  filmstrip assertions unchanged.

**Tests.**
- `tui/selector_disable_add_test.go` (new):
  `TestSelectorDisableAddConsumesPlusWithoutEmittingOrFiltering`,
  `TestSelectorDisableAddHintOmitsAddAndKeepsDeleteOnlyForDeletableItems`,
  `TestSelectorDisableAddStillAllowsDeleteOnDeletableRow`,
  `TestSelectorDefaultKeymapKeepsAddHotkeyAndHint`.
- `core/commands/config_nondeletable_pages_test.go` (new):
  `TestConfigMenuRootSuppressesBogusDeleteAndAddControls`,
  `TestConfigMenuTeamsListKeepsRealTeamDeleteAndAddOnlyForTeams`,
  `TestModelManagerRowsSuppressDeleteWhileAllowingAdd` (drives real
  `tui.Selector` instances with captured items/keymaps, verifies no emit and no
  close on `+`/Delete for non-deletable pages, and verifies team `-`/Delete hotkey
  emits `__delete__alpha` into the real `confirmRemoveTeam` selector).
- `internal/app/chat_selector_disable_add_test.go` (new):
  `TestSelectorViewWithDisableAddSuppressesBogusAddAndDeleteActions` (verifies
  wire `InteractionView.CanAdd=false`, `OptionItem.CanDelete=false`, broker
  policy refusal of `add`/`delete`, and normal `select` of explicit `__add__` row).
- `internal/app/team_filmstrip_test.go` (`TestTeamConfigMenuDeleteHotkey_Filmstrip`
  — fake selector bridge updated for `SelectOptionKeyedFunc`; assertions unchanged).
- `e2e/chatplane/config_cog_menu_test.go`
  (`TestWebUIConfigCogMenuRunsConfigWithoutClearingDraft` — extended to assert
  zero `button[aria-label^="Delete "]` and no `button[aria-label="Add item"]` in
  the `/config` Settings dialog).

**Validation.**
- Before fix (all failed behaviorally, confirming RED):
  - `go test -count=1 -timeout 90s ./tui -run 'DisableAdd|DefaultKeymapKeepsAddHotkeyAndHint'`
    → FAIL: `DisableAdd '+' emitted "__add__", want no emit` and
    `DisableAdd hint still contains '+ add'`.
  - `go test -count=1 -timeout 90s ./core/commands -run 'TestConfigMenuRootSuppressesBogusDeleteAndAddControls|TestConfigMenuTeamsListKeepsRealTeamDeleteAndAddOnlyForTeams|TestModelManagerRowsSuppressDeleteWhileAllowingAdd'`
    → 3 FAIL (`Settings root must disable add hotkey`, `Teams list action rows
    active/__add__ must be non-deletable`, `Model manager row "__add__" must not
    offer __delete__ action`).
  - `go test -count=1 -timeout 90s ./internal/app -run TestSelectorViewWithDisableAddSuppressesBogusAddAndDeleteActions`
    → FAIL: `DisableAdd keymap must produce CanAdd=false in InteractionView`.
  - Real Chromium: `W5_CHATPLANE_ROOT=/tmp/goa-e2e-webui-chrome go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run 'TestWebUIConfigCogMenuRunsConfigWithoutClearingDraft'`
    → FAIL: `unexpected Delete buttons on /config root: 24`.
- After fix (all green):
  - `go test -count=1 -timeout 240s ./tui ./core/commands ./internal/webui` → all `ok`.
  - `go test -count=1 -timeout 240s ./internal/app` → `ok ... 22.714s` (includes
    `TestTeamConfigMenuDeleteHotkey_Filmstrip` — real selector `-` hotkey delete
    and confirmation removal still work end to end).
  - `go test -count=1 -timeout 120s ./core/commands` (after test helper split
    for gocyclo) → `ok ... 6.965s`.
  - Real Chromium:
    `W5_CHATPLANE_ROOT=/tmp/goa-e2e-webui-chrome go test -tags e2e -count=1 -v -timeout 280s ./e2e/chatplane -run 'TestWebUIConfigCogMenuRunsConfigWithoutClearingDraft'`
    → PASS (6.12s), `ok github.com/pijalu/goa/e2e/chatplane 12.397s`,
    `browser_cleanup_ok=true`, `mock_stopped_ok=true`, `final_ps_leaked_processes=0`.
    Inspected new `/tmp/goa-e2e-webui-chrome/chatplane/screenshots/config-cog-command-dialog.png`:
    all `/config` Settings rows render cleanly with no red trash icons and no
    stray Add button.
  - Quality gates (each run as its own command, no chaining):
    `go vet ./...` exit 0; `GOOS=linux GOARCH=amd64 go vet ./...` exit 0;
    `GOOS=windows GOARCH=amd64 go vet ./...` exit 0;
    `go vet -tags e2e ./e2e/chatplane` exit 0; `staticcheck ./...` 0 warnings;
    `gocognit -over 15 .` 0 code warnings; `gocyclo -over 12 .` only the seven
    pre-existing baseline entries; `gofmt -l` on all touched files empty.

**Resolution.** Taught selector hotkeys an opt-in add suppression
(`SelectorKeymap.DisableAdd`) and applied the `SelectorItem.NonDeletable` action-row
convention across `configMenu` pages at their common helpers (`selectPage` /
`selectPageWith`), Teams/Members/MCP list call sites, and `modelManagerItems`.
Non-add config pages now send `can_add=false` (and `DisableAdd` `+` consumption
in TUI) and non-deletable config action rows send `can_delete=false`, so WebUI
`chat-modal.js` never renders bogus trash or Add buttons and TUI never emits
bogus `__add__`/`__delete__` on those rows or shows their hints. Genuine add and
delete workflows (Teams delete confirmation, Teams/Members/MCP `+` add, Model
manager add/remove) remain intact and verified by unit, filmstrip and headless
Chromium tests. No protocol or `chat-modal.js` changes were needed.

Tests:
- `tui/selector_disable_add_test.go` (`TestSelectorDisableAddConsumesPlusWithoutEmittingOrFiltering` — new, `TestSelectorDisableAddHintOmitsAddAndKeepsDeleteOnlyForDeletableItems` — new, `TestSelectorDisableAddStillAllowsDeleteOnDeletableRow` — new, `TestSelectorDefaultKeymapKeepsAddHotkeyAndHint` — new).
- `core/commands/config_nondeletable_pages_test.go` (`TestConfigMenuRootSuppressesBogusDeleteAndAddControls` — new, `TestConfigMenuTeamsListKeepsRealTeamDeleteAndAddOnlyForTeams` — new, `TestModelManagerRowsSuppressDeleteWhileAllowingAdd` — new).
- `internal/app/chat_selector_disable_add_test.go` (`TestSelectorViewWithDisableAddSuppressesBogusAddAndDeleteActions` — new).
- `internal/app/team_filmstrip_test.go` (`TestTeamConfigMenuDeleteHotkey_Filmstrip` — selector bridge updated for `SelectOptionKeyedFunc`, assertions unchanged).
- `e2e/chatplane/config_cog_menu_test.go` (`TestWebUIConfigCogMenuRunsConfigWithoutClearingDraft` — added zero Delete/Add button assertions).
