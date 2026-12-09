// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

// Package background renders a live status panel for background tasks
// managed by the bg_exec tool. The panel is an EXECUTION panel: it shows only
// tasks that are still running and disappears once the last one exits, so a
// stopped process can never linger in the view. It polls a snapshot function
// on every render so the view stays current without the manager needing to know
// about TUI details.
//
// Layout contract: every emitted line is exactly the requested width and closes
// its own border, rows keep a total order (oldest start first) regardless of the
// snapshot's order, and a command too long for its row scrolls after the proc
// name instead of being clipped away. The fixed metadata (pid, status) always
// stays visible, and the panel reports itself as tui.Animating only while some
// VISIBLE command is actually scrolling.
//
// Interaction contract: the panel can be driven from the keyboard without
// taking focus (tui.TaskListNav). A selection moves through the running tasks
// and the three-row window follows it, so tasks past the third are reachable;
// the panel also collapses to its title and border, leaving only the count.
// Everything it counts is a RUNNING task: with none, both states render nothing,
// so neither an empty nor a collapsed box can linger.
package background

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/tui"
)

// The panel is chrome that animates on its own clock (scrolling commands), so
// it must satisfy tui.Animating or the render loop never ticks it. It is driven
// by the key layer without owning focus, which is what tui.TaskListNav is for.
var (
	_ tui.Animating   = (*Panel)(nil)
	_ tui.TaskListNav = (*Panel)(nil)
)

// Task is a UI-side snapshot of a background task.
type Task struct {
	ID      string
	Command string
	Status  string
	PID     int
	// StartTime orders the visible rows. A snapshot provider must not have to
	// return a stable order (the manager's map walk does not), so the panel
	// sorts by start time and falls back to ID; rows then keep their position
	// for as long as the task lives instead of jumping every frame.
	StartTime time.Time
}

// statusRunning is the only task status the panel displays: the box exists for
// live execution, so completed, errored and killed tasks are filtered out in
// Render instead of being shown as dead rows.
const statusRunning = "running"

const (
	// marqueeInterval is how long one column of an over-long command stays put
	// before the text scrolls one column left.
	marqueeInterval = 150 * time.Millisecond
	// marqueeGap separates the end of a scrolling command from its restart, so
	// the join is visible instead of reading as one continuous word.
	marqueeGap = "   "
	// maxShownRows is the height of the row window. The selection moves inside
	// it; it scrolls only when the selection leaves it.
	maxShownRows = 3
	// Field colors make the three kinds of task data readable at a glance. The
	// selection uses a real background instead of reverse video, which would
	// erase these foreground colors and make the row's background depend on the
	// user's terminal theme.
	taskIDColor            = "#7dd3fc"
	taskPIDColor           = "#d29922"
	taskRunningColor       = "#3fb950"
	taskSelectedBackground = "#2a3241"
	// navHint names the navigation keys next to the overflow notice.
	navHint = "shift+↑↓"
)

// Snapshot returns the current set of background tasks. It is called on the
// TUI commandLoop during Render, so it must be fast and non-blocking.
type Snapshot func() []Task

// Panel renders a compact live status panel for background tasks.
type Panel struct {
	mu sync.Mutex
	// snapshot and clock are replaced by SetSnapshot/SetClock, and lastWidth is
	// recorded by Render: Animating runs on the render loop and needs both the
	// task list and the width Render last used.
	snapshot  Snapshot
	clock     func() time.Time
	epoch     time.Time
	lastWidth int
	// collapsed hides the rows and leaves only the count; cursor is the index
	// of the selected task in the RUNNING list (the only list the panel shows).
	// Both are written from the key layer and read while rendering.
	collapsed bool
	cursor    int
}

// padToWidth pads a string with spaces so its visible width equals width.
func padToWidth(s string, width int) string {
	w := ansi.Width(s)
	if w < width {
		return s + strings.Repeat(" ", width-w)
	}
	return s
}

// NewPanel creates a panel bound to the given snapshot function.
func NewPanel(snapshot Snapshot) *Panel {
	return &Panel{snapshot: snapshot, clock: time.Now, epoch: time.Now()}
}

// SetClock replaces the panel's time source and restarts the scroll phase at
// zero. Tests use it to drive the marquee deterministically; production never
// calls it.
func (p *Panel) SetClock(clock func() time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clock = clock
	p.epoch = clock()
}

// phase is the current marquee position in columns: it advances one column per
// marqueeInterval and wraps naturally in marqueeWindow.
func (p *Panel) phase() int {
	p.mu.Lock()
	clock, epoch := p.clock, p.epoch
	p.mu.Unlock()
	if clock == nil {
		return 0
	}
	elapsed := clock().Sub(epoch)
	if elapsed < 0 {
		return 0
	}
	return int(elapsed / marqueeInterval)
}

// SetSnapshot replaces the snapshot function. Safe for concurrent use.
func (p *Panel) SetSnapshot(snapshot Snapshot) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.snapshot = snapshot
}

// Render implements tui.Component. Returns nil when no task is running so the
// panel takes no vertical space — in BOTH states: the counter is a count of
// active tasks, so neither an empty box nor a collapsed "Background (0)" can
// linger after the last process exits. Exited tasks (completed, error, killed)
// are dropped here, which is what makes the box disappear the moment execution
// ends.
func (p *Panel) Render(width int) []string {
	if width < 10 {
		width = 10
	}
	p.mu.Lock()
	snapshot := p.snapshot
	p.lastWidth = width
	p.mu.Unlock()
	active := activeSnapshots(snapshot)
	if len(active) == 0 {
		return nil
	}
	p.mu.Lock()
	p.clampCursorLocked(len(active))
	collapsed, cursor := p.collapsed, p.cursor
	p.mu.Unlock()
	return p.render(width, active, cursor, collapsed)
}

// activeSnapshots resolves the snapshot function into the tasks the panel is
// allowed to show — running only — in the panel's total order. Navigation and
// rendering both go through it, so the list the keys walk is exactly the list
// the box draws.
func activeSnapshots(snapshot Snapshot) []Task {
	if snapshot == nil {
		return nil
	}
	tasks := snapshot()
	active := make([]Task, 0, len(tasks))
	for _, task := range tasks {
		if task.Status == statusRunning {
			active = append(active, task)
		}
	}
	sortTasks(active)
	return active
}

// sortTasks puts rows in a total, provider-independent order: oldest start
// first, ID as the tie-break. Without it the row order is whatever the snapshot
// returned, which for a map-backed registry changes on every render.
func sortTasks(tasks []Task) {
	sort.SliceStable(tasks, func(i, j int) bool {
		if !tasks[i].StartTime.Equal(tasks[j].StartTime) {
			return tasks[i].StartTime.Before(tasks[j].StartTime)
		}
		return tasks[i].ID < tasks[j].ID
	})
}

// render draws the box around the given (already filtered) running tasks.
// Collapsed, only the title and the closing border are emitted: the count is
// the whole message.
func (p *Panel) render(width int, tasks []Task, cursor int, collapsed bool) []string {
	title := titleFor(titleBudget(width), len(tasks), collapsed)
	lines := []string{renderTitleLine(width, title)}
	if collapsed {
		return append(lines, ansi.BoxBottomLeft+ansi.RepeatHorizontal(width-2)+ansi.BoxBottomRight)
	}
	start, end := windowFor(len(tasks), cursor, maxShownRows)
	above, below := start, len(tasks)-end
	if above > 0 {
		// The navigation hint rides the lowest notice line, so a list paged to
		// its end still tells the reader how to move back up.
		hint := ""
		if below == 0 {
			hint = navHint
		}
		lines = append(lines, noticeLine(width, "… and "+strconv.Itoa(above)+" above", hint))
	}
	for i := start; i < end; i++ {
		lines = append(lines, p.renderTaskLine(width, tasks[i], i == cursor))
	}
	if below > 0 {
		lines = append(lines, noticeLine(width, "… and "+strconv.Itoa(below)+" more", navHint))
	}
	lines = append(lines, ansi.BoxBottomLeft+ansi.RepeatHorizontal(width-2)+ansi.BoxBottomRight)
	return lines
}

// titleBudget is the number of columns renderTitleLine leaves for the title:
// width minus both corners, the "─ " lead-in and the trailing space.
func titleBudget(width int) int {
	return width - 2 - ansi.Width(ansi.BoxHorizontal+" ") - ansi.Width(" ")
}

// titleFor picks the longest title that fits the budget. The count is the whole
// message of a collapsed box, so it survives to the narrowest width by shedding
// the label; a narrow terminal loses adjectives, never the number.
func titleFor(budget, n int, collapsed bool) string {
	count := "Background (" + strconv.Itoa(n) + ")"
	candidates := []string{count, "(" + strconv.Itoa(n) + ")"}
	if !collapsed {
		// An expanded box already shows its rows; the bare number only has to
		// survive when even "Background (N)" does not fit.
		candidates = candidates[:1]
	}
	for _, candidate := range candidates {
		if ansi.Width(candidate) <= budget {
			return candidate
		}
	}
	return strconv.Itoa(n)
}

// windowFor returns the half-open range of rows the panel shows for n tasks with
// the selection at cursor: the window holds the selection and only scrolls when
// it would otherwise leave it, so the list does not move under the reader.
func windowFor(n, cursor, shown int) (start, end int) {
	if n <= shown {
		return 0, n
	}
	start = cursor - shown + 1
	if start < 0 {
		start = 0
	}
	if start > n-shown {
		start = n - shown
	}
	return start, start + shown
}

// noticeLine renders an overflow notice with an optional hotkey hint. The hint
// is dropped when it does not fit: the notice is the information, the hint is
// only an affordance, so a narrow box must never lose the count for it.
func noticeLine(width int, text, hint string) string {
	body := text
	if hint != "" {
		withHint := text + " · " + hint
		if ansi.Width(ansi.BoxVertical+" "+withHint) < width {
			body = withHint
		}
	}
	line := ansi.Truncate(ansi.BoxVertical+" "+body, width-1)
	return padToWidth(line, width-1) + ansi.BoxVertical
}

// renderTitleLine builds the top border. The title is truncated to whatever
// room is left between the corners, so the border closes at the requested width
// even when the title does not fit (a narrow terminal must never produce a top
// line wider than the rest of the box).
func renderTitleLine(width int, title string) string {
	inner := width - 2
	const head, tail = ansi.BoxHorizontal + " ", " "
	budget := inner - ansi.Width(head) - ansi.Width(tail)
	if budget <= 0 {
		return ansi.BoxTopLeft + ansi.RepeatHorizontal(inner) + ansi.BoxTopRight
	}
	text := title
	if ansi.Width(text) > budget {
		if budget == 1 {
			text = ansi.Truncate(text, 1)
		} else {
			text = ansi.Truncate(text, budget-1) + "…"
		}
	}
	line := ansi.BoxTopLeft + head + ansi.Bold + text + ansi.BoldReset + tail
	fill := max(0, width-1-ansi.Width(line))
	return line + ansi.RepeatHorizontal(fill) + ansi.BoxTopRight
}

// renderTaskLine builds one task row: a fixed prefix (proc name), a command
// region that scrolls when it does not fit, and a fixed tail (pid + status) that
// always stays readable. Metadata is what tells a reader whether the
// process is alive, so it must not be clipped away; keeping it pinned and moving
// the command also keeps the row's shape constant frame to frame, so the
// box never appears to shift.
func (p *Panel) renderTaskLine(width int, t Task, selected bool) string {
	left, tail := taskRowParts(t)
	room := commandRoom(width, left, tail)
	command := t.Command
	var content string
	if room <= 0 {
		// Even the prefix and metadata do not fit: clip the whole row so the
		// border still closes.
		content = ansi.Truncate(left+command+tail, width-2)
	} else {
		if ansi.Width(command) > room {
			command = marqueeWindow(command, room, p.phase())
		}
		content = left + command + tail
	}
	// The selection background stops at the box frame: it covers the content
	// columns and their padding, never the two side borders, so the frame stays a
	// continuous line instead of reading as a coloured band broken at the edges.
	interior := padToWidth(content, width-2)
	return ansi.BoxVertical + styleRow(interior, selected) + ansi.BoxVertical
}

// styleRow closes the row's SGR state and marks the selected row with a subtle
// background. Field colors use FgReset rather than Reset, so they do not clear
// that background partway through the row. Styling after padding keeps the
// selection continuous across the content columns; the caller adds the border
// columns outside this styling, so they keep the box's own colour.
func styleRow(content string, selected bool) string {
	content = ansi.CloseSGR(content)
	if !selected {
		return content
	}
	return ansi.Bg(taskSelectedBackground) + content + ansi.Reset
}

// taskRowParts splits a row into the parts with fixed position: the prefix up to
// the command (proc name) and the metadata tail (pid, status). Keeping
// this in one place means the marquee window and the animation check agree on
// exactly how many columns the command can use. The border columns are NOT part
// of either part: the caller adds them around the styled content, so the
// selection background can stop at the frame.
func taskRowParts(t Task) (left, tail string) {
	left = " " + ansi.Fg(taskIDColor) + t.ID + ansi.FgReset + " "
	if t.PID > 0 {
		tail = fmt.Sprintf(" (%spid %d%s)", ansi.Fg(taskPIDColor), t.PID, ansi.FgReset)
	}
	if t.Status != "" {
		status := t.Status
		if status == statusRunning {
			status = ansi.Fg(taskRunningColor) + status + ansi.FgReset
		}
		tail += " — " + status
	}
	return left, tail
}

// commandRoom is the visible width available to the command. width-2 reserves
// both border columns, which the row adds outside the content.
func commandRoom(width int, left, tail string) int {
	return width - 2 - ansi.Width(left) - ansi.Width(tail)
}

// marqueeWindow returns the `width`-column window of text visible at the given
// phase: the text scrolls one column left per tick and wraps after marqueeGap,
// so a command too long for its row stays readable in full over time instead of
// being lost to a static ellipsis. Cutting is grapheme-aware (ansi.Truncate), so
// a wide or combining character is never split.
func marqueeWindow(text string, width, phase int) string {
	if width <= 0 {
		return ""
	}
	cycle := text + marqueeGap
	total := ansi.Width(cycle)
	if total <= width {
		return text
	}
	// A byte prefix of exactly `offset` visible columns; slicing the original
	// keeps the remainder byte-aligned.
	head := ansi.Truncate(cycle, phase%total)
	window := ansi.Truncate(cycle[len(head):], width)
	if filled := ansi.Width(window); filled < width {
		window += ansi.Truncate(cycle, width-filled)
	}
	return window
}

// Animating implements tui.Animating: the panel needs periodic frames only while
// some VISIBLE command is too long for its row and is therefore scrolling. A
// collapsed box or a row scrolled out of the window must not keep the live
// ticker alive.
func (p *Panel) Animating() bool {
	p.mu.Lock()
	snapshot, width, collapsed, cursor := p.snapshot, p.lastWidth, p.collapsed, p.cursor
	p.mu.Unlock()
	if snapshot == nil || width < 10 || collapsed {
		return false
	}
	active := activeSnapshots(snapshot)
	if len(active) == 0 {
		return false
	}
	start, end := windowFor(len(active), cursor, maxShownRows)
	for _, t := range active[start:end] {
		left, tail := taskRowParts(t)
		if room := commandRoom(width, left, tail); room > 0 && ansi.Width(t.Command) > room {
			return true
		}
	}
	return false
}

// SelectNext moves the selection down one running task and reports whether the
// panel claimed the key. The selection stops at the edges instead of wrapping,
// and the key is still claimed there, so it never leaks into the editor.
func (p *Panel) SelectNext() bool { return p.moveSelection(1) }

// SelectPrevious moves the selection up one running task (see SelectNext).
func (p *Panel) SelectPrevious() bool { return p.moveSelection(-1) }

// moveSelection applies delta to the cursor, clamped to the running list.
func (p *Panel) moveSelection(delta int) bool {
	n := len(p.runningTasks())
	if n == 0 {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clampCursorLocked(n)
	if next := p.cursor + delta; next >= 0 && next < n {
		p.cursor = next
	}
	return true
}

// ToggleCollapsed flips between the row window and the count-only box. Nothing
// running means nothing to collapse, so the key falls through instead.
func (p *Panel) ToggleCollapsed() bool {
	if len(p.runningTasks()) == 0 {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.collapsed = !p.collapsed
	return true
}

// Collapsed reports the collapse state (read-only view for hosts and tests).
func (p *Panel) Collapsed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.collapsed
}

// clampCursorLocked keeps the cursor inside a list of n tasks. An exited task
// shrinks the list under the cursor, so the selection must follow it down.
func (p *Panel) clampCursorLocked(n int) {
	if n <= 0 {
		p.cursor = 0
		return
	}
	if p.cursor > n-1 {
		p.cursor = n - 1
	}
	if p.cursor < 0 {
		p.cursor = 0
	}
}

// runningTasks is the active set in panel order: the same list Render draws, so
// "is there anything to navigate" is answered by what the user can actually see.
func (p *Panel) runningTasks() []Task {
	p.mu.Lock()
	snapshot := p.snapshot
	p.mu.Unlock()
	return activeSnapshots(snapshot)
}

// HandleInput is a no-op: the panel never takes focus, so the key layer drives
// it through tui.TaskListNav instead of routed input.
func (p *Panel) HandleInput(string) {}

// Invalidate is a no-op (state is pull-based).
func (p *Panel) Invalidate() {}
