# Background task panel: navigation, collapse, active-only counter

**Status:** fixed (2026-02-14), verified by unit tests, Filmstrip screen
validation and the full gate.

**Resolution.** `Panel` now keeps a `collapsed` flag and a `cursor` over the
RUNNING task list, exposed through the new optional capability
`tui.TaskListNav` (`SelectNext`/`SelectPrevious`/`ToggleCollapsed`, each
returning whether it claimed the key). The engine routes `shift+down`,
`shift+up` and `alt+c` (plus the macOS `ç` Option-char alias) to the first child
that claims them, so navigation needs no focus and an idle panel leaves those
keys with their previous meaning. Rendering shows a three-row window that
follows the selection, reports the hidden rows above and below, marks the
selected row with reverse video (zero-width, applied to stripped text so a
status colour reset cannot cancel it halfway), and collapses to a closed
two-line box. The title, the overflow notice and the collapsed box all name the
keys that drive them; the title sheds the label and the hint before it ever
loses the count. The count — and therefore the box — is derived from running
tasks only, so nothing lingers as `Background (0)` in either state, and
`Animating()` is gated on VISIBLE rows so a collapsed panel or an off-window
command cannot keep the live ticker alive.

Files: `tui/background/panel.go`, `tui/component.go`, `tui/tui_keys.go`,
`tui/keybindings.go`, `core/commands/hotkeys.go`, `docs/HOTKEYS.md`,
`docs/TOOLS.md`.

Tests: `tui/background/panel_test.go`
(`TestPanel_CollapsedShowsOnlyTheCount`, `..._CollapseIsReversible`,
`..._NoActiveTasksHidesTheBoxInBothStates`,
`..._NavigationScrollsTheWindowToTheSelection`,
`..._SelectionClampsWhenATaskExits`, `..._AnimatingOnlyForVisibleRows`),
`tui/nav_test.go` (routing + fall-through), and
`internal/app/background_panel_screen_test.go` (Filmstrip screen validation
against a real `background.Manager`: count + rows, window following the
selection, count-only collapse, and the box leaving the screen in both states).
Every new assertion was shown to fail with the old render/routing.

## Background task panel: no navigation, no collapse, counter must be active-only

**Observed:** the `Background (N)` panel is display-only (`Panel.HandleInput` is
an empty method and nothing in the key layer reaches it). With several running
`bg_exec` tasks the box always shows the first three rows (`maxShown = 3`) plus
"… and N more", and there is no way to look at the rows past the third — the top
of the list is all a user ever sees, and every overflowed command also keeps
scrolling (marquee) at once, which makes the box noisy. The box also cannot be
collapsed, so it always occupies 2+N terminal rows while a long-running process
is up, even when the user only cares that something is running.

**Expected:**
- A hotkey navigates the list up/down: the selection moves within the running
  tasks, the 3-row window follows it, and the selected row is visibly marked.
  Navigation must not require focus (the editor keeps typing) and must fall
  through silently when no task is running.
- A hotkey collapses and un-collapses the panel. Collapsed shows only the count
  (a closed box with no rows); expanded restores the row window.
- The counter, and with it the whole box, counts ACTIVE (running) tasks only:
  when the last task exits the panel disappears — including while collapsed, so
  a collapsed panel can never linger as "Background (0)".

**Test approach:**
- `tui/background`: collapsed render is a closed two-line box at any width with
  the count in the title and no task rows; navigation moves the selection, the
  window follows, exactly one row is reverse-video marked, the selection clamps
  when a task exits; nav/toggle return false (nothing claimed) with no running
  task; `Animating` is false while collapsed and only true for visible overflow;
  the panel renders nil with zero running tasks in both states.
- `tui`: the key layer routes `shift+down`/`shift+up`/`alt+c` to a child
  implementing the navigation capability, and does not swallow those keys when
  no child claims them.
- Filmstrip screen validation in `internal/app` (real component tree, real
  background manager, ANSI-free `AgentFrame`): running tasks show the box; the
  navigation key brings the 4th row into view; the toggle leaves only the count;
  the last task exiting removes the box in BOTH states.
- Revert-check: each new test fails against the old render/routing.

## Fix plan (steps executed in order, one commit at the end)

**Key choice.** `shift+up` / `shift+down` navigate; `alt+c` collapses and
un-collapses. Shift+arrows are sent by every terminal as `CSI 1;2A/B` (no
Option-key translation layer, no macOS `ESC b` surprise) and are bound by
nothing today — the editor uses plain arrows / `ctrl+p`/`ctrl+n`. `alt+c`
carries the existing Option-char alias (`ç`) so it works on a default macOS
keyboard. All three keys fall through untouched when the panel has no running
task to offer, so future bindings and plain typing keep working.

**S1 — panel state machine** (`tui/background/panel.go`). Add `collapsed bool`
and `cursor int` under the existing mutex, plus
`SelectNext()/SelectPrevious()/ToggleCollapsed() bool` (true = claimed) and
read-only `Collapsed()`. The counter and the cursor are always derived from the
RENDERED set (running only); zero running tasks → the methods return false and
`Render` returns nil in both states, so a collapsed panel can never linger as
`Background (0)`.

**S2 — panel render**. Factor the visible window (`window(tasks, cursor, shown)`):
`shown = 3` when expanded, the cursor pins the window (it scrolls only when the
selection leaves it), an `… and N more` line below and an `… N above` line above
report what the window hides. The selected row's content is wrapped in
`ansi.Reverse … ansi.Reset` (zero-width, outside the padding) so the mark cannot
change a line's column count; every line still ends in default SGR and is
exactly `width`. Collapsed renders the title line plus the bottom border only.
`Animating()` reports true only for a VISIBLE, non-collapsed row whose command
overflows, so a collapsed or off-window row cannot keep the live ticker alive.

**S3 — capability, not a dependency** (`tui/component.go`). New optional
interface `TaskListNav { Component; SelectNext() bool; SelectPrevious() bool;
ToggleCollapsed() bool }`. The engine never imports `tui/background`; it asks
any child that opts in. Documented as driven from the commandLoop (key
routing), same single-owner rule as `HandleInput`.

**S4 — routing** (`tui/tui_keys.go`). `handleTaskListNav(key)` runs before the
app-shortcut table: it normalizes the Option-char alias, walks `t.children`,
and returns true only when a child actually claimed the key. No claim → the key
keeps its old meaning.

**S5 — discoverability** (`tui/keybindings.go`, `core/commands/hotkeys.go`,
`docs/HOTKEYS.md`, `docs/TUI.md`). Register
`app.background.next|prev|toggle` with their defaults so `/hotkeys` lists them,
and document the collapsed/expanded states.

**S6 — unit tests** (`tui/background/panel_test.go`, `tui/nav_test.go`). Panel:
collapsed box shape at widths 10…160, window follows selection, single
reverse-video row, cursor clamp on exit, false when nothing runs, `Animating`
gated by visibility, nil with zero tasks in both states. Engine: a fake
`TaskListNav` child receives the keys, and the same keys reach the focused
editor when no child implements the interface.

**S7 — screen validation** (`internal/app/background_panel_screen_test.go`).
New `uiScenario` with a real `background.Manager` and real `sleep` tasks, driven
through `engine.SendKey`: (a) frame shows `Background (3)` and the three rows;
(b) `shift+down` twice brings the fourth task's row into the frame and it was
absent before; (c) `alt+c` leaves a frame whose background box is exactly two
lines with the count and none of the commands; (d) `alt+c` again restores the
rows; (e) after stopping every task the box disappears while collapsed and
while expanded. Assertions read ANSI-free `AgentFrame`/`VisibleText` text only
(no escape bytes), per the tui-test skill.

**S8 — gate + close.** `go build ./...`, `go vet ./...`,
`go test -count=1 -race -timeout 120s ./tui/... ./internal/app ./internal/background`,
`gocognit -over 15`, `gocyclo -over 12`, then the full gate
`go test -count=1 -timeout 30s ./...`. Then move this section to
`docs/archive/2026-…-background-panel-nav.md` and commit.
