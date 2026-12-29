<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

# Keyboard Shortcuts

Goa provides keyboard shortcuts for navigation, editing, and application actions.
The table below shows the default keybindings. Customize them in your theme config.

---

## Navigation

| Key | Action |
|-----|--------|
| `↑` / `Ctrl+P` | Move cursor up / browse history up |
| `↓` / `Ctrl+N` | Move cursor down / browse history down |
| `←` / `Ctrl+B` | Move cursor left |
| `→` / `Ctrl+F` | Move cursor right |
| `Alt+←` / `Alt+B` | Move cursor by word left |
| `Alt+→` / `Alt+F` | Move cursor by word right |
| `Ctrl+A` / `Home` | Move to start of line |
| `Ctrl+E` / `End` | Move to end of line |
| `PgUp` | Scroll chat viewport up by one page |
| `PgDn` | Scroll chat viewport down by one page |

## Editing

| Key | Action |
|-----|--------|
| `Enter` | Send message / submit input |
| `Alt+Enter` / `Ctrl+Enter` | Insert a newline |
| `Tab` | Accept completion / path completion |
| `Ctrl+W` / `Alt+Backspace` | Delete word backwards |
| `Alt+D` | Delete word forwards |
| `Ctrl+U` | Delete to start of line |
| `Ctrl+K` | Delete to end of line |
| `Ctrl+Y` | Paste most-recently deleted text (yank) |
| `Alt+Y` | Cycle through deleted text after pasting |
| `Ctrl+Z` | Undo |
| `Ctrl+V` / `Cmd+V` / `Ctrl+Shift+V` | Paste from the system clipboard: files copied in a file manager, then an image, then text |

These chords read the OS clipboard directly, store whatever they find in the
durable image store (`~/.cache/goa/images`, `~/Library/Caches/goa/images` on
macOS) and insert the stored path into the input line, where the submit path
turns it into an attachment — the same store the web UI's `/upload` uses.

`Cmd+V` is bound (as `super+v`, next to `Ctrl+V`) because a terminal can only
paste for you when the clipboard holds *text*: with an image-only clipboard — a
screenshot — macOS disables the terminal's own Paste menu item, the chord falls
through to goa, and a terminal speaking the Kitty keyboard protocol reports it
as a key event. Binding that event is what makes `Cmd+V` paste a screenshot; a
terminal that never forwards the chord still pastes images with `Ctrl+V`.

## Application

| Key | Action |
|-----|--------|
| `Tab` | Next multi-agent tab (yields to a visible completion popup) |
| `Shift+Tab` | Previous multi-agent tab |
| `Alt+]` / `Alt+[` | Next / previous multi-agent tab (aliases) |
| `Alt+1`…`Alt+9` | Jump to multi-agent tab N |
| `Alt+T` | Cycle thinking/reasoning level |
| `Alt+M` | Cycle major mode (coder → planner → reviewer) |
| `Alt+O` | Open the interactive mode selector |
| `Ctrl+Shift+M` | Cycle autonomy level (yolo → solo → confirm → review) |
| `Ctrl+L` | Open the model selector |
| `Ctrl+P` | Show the assembled system prompt |
| `Ctrl+X` | Open the steering-target picker for an active multi-agent / orchestration run (`all`, live agent targets; arrows + `Enter` or number, `Esc` cancels) |
| `Ctrl+T` | Toggle thinking block visibility |
| `Shift+←` | Collapse / expand all tool output, the goal bubble, and the background task panel |
| `Shift+↓` / `Shift+↑` | Select the next / previous background task |
| `Ctrl+Shift+Z` | Delete the last chat message |
| `Ctrl+C` | Cancel input request / quit when empty |
| `Esc` | Stop active models (main turn, orchestration run, sub-agents) and cancel completion / close overlay |
| `/` | Slash commands |
| `!` | Run a bash command |

## Modals & Overlays

| Key | Action |
|-----|--------|
| `↑` / `↓` | Navigate items in a selector |
| `Enter` | Confirm selection |
| `+` | With an empty filter: open add (`__add__`) in template pickers, `/config → Orchestrator → Templates`, and global `Orchestrator roles:` (add-role wizard), and open the known-role dropdown in template draft `Template roles (<id>):` lists. With non-empty filter text, types `+` into the filter. (In `ReorderMode` lists, emits `__moveup__` instead.) |
| `-` or `Delete` | Delete/remove highlighted item (`__delete__<value>`): in template lists asks `Delete template <id>?` for user templates; in `Orchestrator roles:` asks `Remove role <name>?`; in template draft `Template roles (<id>):` lists removes the role immediately from the in-memory draft (highlighting neighbor and clearing `entry_role` if it pointed there). Printable `-` requires an empty filter; the `Delete` key also works with non-empty filter text. Ignored (consumed) on non-deletable rows. In `ReorderMode` lists, `-` emits `__movedown__` instead |
| `e` | With an empty filter, on a highlighted `Editable` row: emit `__edit__<value>` and open edit (`Edit role <name>:` on global roles, `Role <name>:` on template draft roles). With non-empty filter text, or when the highlighted row is not `Editable`, `e` types into the filter instead |
| `Esc` | Dismiss modal / close overlay / stop running models |
| `Tab` | Next field or option |
| `Shift+Tab` | Previous field or option |

In **non-deletable** selector rows (`SelectorItem.NonDeletable` — action rows such as `+ New template`, `Default template`, `+ Add role`, `Continue`/`Done`, `Legacy roles / active model`, built-in non-overridden `default`, template detail rows, and all `/orchestrate:manage` rows), `-` and `Delete` are consumed without emitting anything or closing the selector, and the `- delete` segment is hidden from the footer hint whenever no item is deletable. A non-deletable row can still be the `+` target (emits `__add__` with empty filter regardless of highlight). Printable `+`/`-`/`e` are handled only when `searchText == ""` (empty filter), so typing a letter or `+`/`-` while filtering searches instead of triggering actions; the `Delete` key is not gated on `searchText`, while `Backspace` only deletes filter characters and never deletes rows. Removing a role from a template draft `Template roles (<id>):` list changes only the in-memory draft — nothing is written to disk until `Save template` on the draft hub.

### `Esc` — hard stop for running models (including orchestration)

`Esc` stops running model activity and cancels in-flight work (`App.handleEscape`):

- Cancels any pending main-input request, active slash command, and the active main agent turn (`CancelTurn`), stops goal auto-drive (`goalDriver.Stop()`), foreground orchestrators (`foregroundOrch.Cancel()` cancels both the run context and any armed pipeline stage context), and any active `/orchestrate` runtime (`rt.Cancel()`). Cancels background `bg_exec` / `ssh_bash` processes too.
- **Works even with the completion popup open**: outside history-search mode, `Esc` closes the completion popup **and** still fires `OnEscape`, so running orchestrator and specialist models are stopped rather than leaving only the popup closed. (In history-search mode `Esc` exits search only.)
- Reaches all topologies (`hub`, `fanout`, `pipeline`) and foreground child model streams spawned by the `agent` tool (they inherit the tool execution context). The hub loop waits on delegations via `WaitForDelegationsContext(ctx)`, so cancelling cannot leave the hub stuck on a non-responding specialist.
- When an orchestration or foreground run is being stopped, chat flashes `⏹ orchestration stop requested (Esc)`. Cancelled turns and runs report `cancelled` (`■ <role> cancelled`, run finish status `cancelled` with `ok: false, cancelled: true`) — **not** `crashed` — and cancelled delegations are not recorded as `DELEGATION FAILED` or resumed by the coordinator. Foreground runs are cancellable mid-stage too (`stageCancel`).
- Overlay-specific keys: in `/orchestrate:browser` (run browser box), `↑` / `↓` select a run and `q`, `Esc`, or `Ctrl+C` closes the box. To steer (rather than stop), press `Ctrl+x` and type a message or submit non-slash text to the active steering target.

## Review Pager

When the interactive review pager is open (`/review`):

| Key | Action |
|-----|--------|
| `↑` / `k` | Scroll one line up |
| `↓` / `j` | Scroll one line down |
| `PgUp` | Scroll one page up |
| `PgDn` | Scroll one page down |
| `c` | Add a comment on the current line |
| `e` | Edit the comment on the current line |
| `d` | Delete the comment on the current line |
| `b` | Change the base commit |
| `s` | Submit the review to the agent |
| `x` | Export the review to a Markdown file |
| `q` / `Esc` | Close the pager |

> **Single-file review:** `/review:file:<path>` opens the same pager for one
> text file (no git required). It shares every key above except `b`
> (change base), and `Ctrl+C` also closes it.

> **Note:** Keybindings may vary by terminal emulator. Some keys (like
> `Ctrl+Enter`) require Kitty keyboard protocol support.
> Use `/hotkeys` inside Goa to see your active keybindings.

---

## Browser keys (`goa server`)

### Console pages (`blocks` and `cells`)

On the console pages (`data-plane="blocks"` and `data-plane="cells"`), the tables
above are the whole story: over the console page **the same bindings
apply**, because the page does not implement shortcuts of its own. A keypress
is reported to the server (`key`, `ctrl`, `alt`, `shift`), and the server's
encoder turns it into the byte sequence a terminal would have written — so
`Shift+←`, `Alt+1`, `Ctrl+L`, `PgUp`, `F5` and friends mean in the page exactly
what they mean in a terminal. Click the page first to give it focus.

What does differ, and is worth knowing:

| Difference | Why |
|------------|-----|
| `Cmd`/`Ctrl+Cmd` chords are left to the browser | Reload, devtools and tab switching stay available; the page never swallows them |
| `Alt` alone may be claimed by the browser menu on some platforms | Use `Esc` to dismiss an overlay if the browser eats `Alt` |
| Text inserted programmatically (`Input.insertText`, some IME/assistive paths) fires no `keydown` | Those keystrokes have no descriptor to encode; type or paste normally — paste goes through `/input` verbatim |
| No Kitty keyboard protocol | Chords are encoded in the legacy xterm form plus Kitty CSI-u where legacy has no parameter, which covers every binding Goa has |

Read-only servers (`--server-read-only`) accept every view and reject every
keystroke, so viewers can navigate and scroll but cannot drive the session.

### Native Chat keys (`?ui=chat` or `server.ui: chat`)

Native Chat (`data-plane="chat"`, loaded as `?ui=chat`, `--server-ui chat`, or
`server.ui: chat`) is a semantic chat page, not a terminal screen, so keys are
handled **in the browser by Native Chat** rather than encoded into terminal
bytes. There are **no `Cmd` / `metaKey` shortcuts**: every `Cmd` chord (and
`Ctrl+W`, `Ctrl+Q`, `Ctrl+R`, `Ctrl+L`, `Ctrl+T`, `F5`, `Ctrl+Shift+P`) is left
to the browser.

| Key | Context | Action |
|-----|---------|--------|
| `Enter` | Composer (no Shift) | Send prompt (or slash command typed in composer) |
| `Shift+Enter` | Composer | Insert newline |
| `Alt+ArrowUp` / `Alt+ArrowDown` | Composer focused | Recall older / newer prompt from prompt-history ring (current draft stashed; plain arrows never intercepted) |
| `/` | Page, focus **not** in input/textarea/select/contenteditable | Focus `#gchat-input`, insert `/` at caret, open slash completion |
| `@` | Composer | Open `@file` completion popover |
| `Ctrl+.` (primary) or `Ctrl+Space` | Composer focused | Trigger manual completion immediately (bypass debounce) |
| `ArrowUp` / `ArrowDown` | Completion popup open | Move highlighted item (wraps around) |
| `Enter` or `Tab` | Completion popup open | Insert highlighted candidate using server UTF-16 spans (`replace_from`/`replace_to`); directory/prefix items keep popup open |
| `Escape` | Completion popup open | Close completion popup only (never cancels the agent turn) |
| `Ctrl+Shift+O` | Page (no modal/popup conflict) | New session (shared `session.new` flow; local confirm warning if busy) |
| `Ctrl+\` | Page | Toggle sidebar collapsed (`localStorage` key `goa.chat.sidebarCollapsed`; narrow viewports toggle drawer/backdrop) |
| `Alt+K` | Page | Open command palette (`Run command…`) — inserts chosen command into composer for review, never auto-executes |
| `?` | Page, focus not in an editable field | Open keyboard-shortcuts help dialog (Esc or Close dismisses) |
| `Alt+C` | Page | Copy last assistant message Markdown via `navigator.clipboard.writeText` (failure shows toast `"Clipboard unavailable — select text to copy"`) |
| `Alt+Shift+C` | Page | Copy last code block via `navigator.clipboard.writeText` |
| `Alt+D` | Page | Toggle explicit `light`/`dark` theme preference (persisted as `goa.chat.theme`) |
| `Escape` | Composer focused, turn busy, not already stopping, no modal/popup open, not read-only | Send `turn.cancel` `{reason:"user_stop"}` (stops generation; composer receives restore token) |
| `Escape` | `composer_prompt` active, no modal open | Cancel that prompt interaction (`interaction.respond` `action:"cancel"`, never `turn.cancel`) |
| `Escape` | `<dialog>` modal open | Close top modal via `requestClose` when its `allowCancel` contract allows (view-only `ui.modal`s remember dismissal by `modal_id` in `sessionStorage`; programmatic close never records dismissal) |
| `Tab` / `Shift+Tab` | `<dialog>` modal open | Cycle focus inside the modal (focus trap; returns focus to opener/composer on close) |
| `Ctrl+Enter` | Prompt modal | Submit prompt modal |
| `ArrowUp` / `ArrowDown` | Selector / clarify / command palette modal | Roving focus / highlight movement |
| `1`–`6` | Clarify modal (focus not in custom-answer `<input>`) | Select option 1–6 (selects radio, never auto-submits — press `Enter` or **Submit answer**) |
| `+` / `-` | Selector modal (filter input not focused, toolbar supports it) | Run keyed selector add / remove action; use `e` Edit button for editable rows |
| `Escape` (on narrow drawer / menu) | Drawer or `role="menu"` open | Close drawer or menu |

Other Native Chat notes:

- **IME composition:** while composing (`ev.isComposing` or `keyCode 229`), all
  global shortcuts are ignored so CJK/IME candidates are never hijacked.
- **Plugin hotkeys:** never bound to bare keystrokes; rendered as explicit
  buttons (in palette under `Plugin hotkeys`) that send `plugin.hotkey`.
- **Read-only and viewers:** `effectiveReadOnly()` (`serverReadOnly`,
  `connReadOnly`, `role !== "driver"`, or session read-only status) blocks
  mutating shortcuts and prompts, disables the composer, and shows the reason
  banner (`Server is read-only` or `Viewer mode — a driver tab is controlling
  this session`). Copy, Wrap, sidebar collapse, theme, history preview and
  navigation shortcuts still work.

See [WEBUI.md](WEBUI.md#8-native-chat-goa-chat) for the full transport and
security model, and the Native Chat parity matrix.

## Attach keys (`goa attach`)

An attached terminal uses standard VT input (raw mode and bracketed paste,
without Kitty or modifyOtherKeys re-encoding), so its keys decode on the
session just like a local TTY's keys — the session's bindings are the tables
above, unchanged. The client keeps two chords for itself, both local detach
keys:

| Key | Action |
|-----|--------|
| `Ctrl+C` | Detach: exit `goa attach` locally (exit code 0), restore the terminal (cursor visible, auto-wrap and scroll region reset), and leave the session and server running |
| `Ctrl+]` (byte `0x1d`) | Detach: same as `Ctrl+C` — exits `goa attach` locally while the session and server keep running |

Stopping the session or server is an explicit separate action: type `/quit`
inside the session (attach reports the server's goodbye and exits), run
`goa server stop` from a shell, or press Ctrl+C on the server's own console.
Ctrl+] was chosen alongside Ctrl+C because `0x1d` is not bound anywhere in
the session's keymap. Reconnect after a network drop is automatic.
