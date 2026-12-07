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
// command is actually scrolling.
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
// it must satisfy tui.Animating or the render loop never ticks it.
var _ tui.Animating = (*Panel)(nil)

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
// panel takes no vertical space. Exited tasks (completed, error, killed) are
// dropped here, which is what makes the box disappear the moment execution
// ends.
func (p *Panel) Render(width int) []string {
	if width < 10 {
		width = 10
	}
	p.mu.Lock()
	snapshot := p.snapshot
	p.mu.Unlock()
	if snapshot == nil {
		return nil
	}
	p.mu.Lock()
	p.lastWidth = width
	p.mu.Unlock()
	tasks := snapshot()
	active := make([]Task, 0, len(tasks))
	for _, task := range tasks {
		if task.Status == statusRunning {
			active = append(active, task)
		}
	}
	if len(active) == 0 {
		return nil
	}
	sortTasks(active)
	return p.render(width, active)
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
func (p *Panel) render(width int, tasks []Task) []string {
	title := "Background (" + strconv.Itoa(len(tasks)) + ")"
	lines := []string{renderTitleLine(width, title)}

	maxShown := 3
	shown := tasks
	if len(tasks) > maxShown {
		shown = tasks[:maxShown]
	}
	for _, t := range shown {
		lines = append(lines, p.renderTaskLine(width, t))
	}
	if len(tasks) > maxShown {
		more := ansi.BoxVertical + " … and " + strconv.Itoa(len(tasks)-maxShown) + " more"
		more = ansi.Truncate(more, width-1)
		lines = append(lines, padToWidth(more, width-1)+ansi.BoxVertical)
	}
	lines = append(lines, ansi.BoxBottomLeft+ansi.RepeatHorizontal(width-2)+ansi.BoxBottomRight)
	return lines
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
	return padToWidth(line, width-1) + ansi.BoxTopRight
}

// renderTaskLine builds one task row: a fixed prefix (border + proc name), a
// command region that scrolls when it does not fit, and a fixed tail (pid +
// status) that always stays readable. Metadata is what tells a reader whether the
// process is alive, so it must not be clipped away; keeping it pinned and
// moving the command also keeps the row's shape constant frame to frame, so the
// box never appears to shift.
func (p *Panel) renderTaskLine(width int, t Task) string {
	left, tail := taskRowParts(t)
	room := commandRoom(width, left, tail)
	command := t.Command
	if room <= 0 {
		// Even the prefix and metadata do not fit: clip the whole row so the
		// border still closes.
		line := ansi.CloseSGR(ansi.Truncate(left+command+tail, width-1))
		return padToWidth(line, width-1) + ansi.BoxVertical
	}
	if ansi.Width(command) > room {
		command = marqueeWindow(command, room, p.phase())
	}
	line := ansi.CloseSGR(left + command + tail)
	return padToWidth(line, width-1) + ansi.BoxVertical
}

// taskRowParts splits a row into the parts with fixed position: the prefix up to
// the command (border, proc name) and the metadata tail (pid, status). Keeping
// this in one place means the marquee window and the animation check agree on
// exactly how many columns the command can use.
func taskRowParts(t Task) (left, tail string) {
	left = ansi.BoxVertical + " " + t.ID + " "
	if t.PID > 0 {
		tail = fmt.Sprintf(" (pid %d)", t.PID)
	}
	if t.Status != "" {
		status := t.Status
		if status == statusRunning {
			status = ansi.Fg("#58a6ff") + status + ansi.Reset
		}
		tail += " — " + status
	}
	return left, tail
}

// commandRoom is the visible width available to the command. width-1 reserves
// the closing border column.
func commandRoom(width int, left, tail string) int {
	return width - 1 - ansi.Width(left) - ansi.Width(tail)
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
// some visible command is too long for its row and is therefore scrolling.
func (p *Panel) Animating() bool {
	p.mu.Lock()
	snapshot, width := p.snapshot, p.lastWidth
	p.mu.Unlock()
	if snapshot == nil || width < 10 {
		return false
	}
	for _, t := range snapshot() {
		if t.Status != statusRunning {
			continue
		}
		left, tail := taskRowParts(t)
		room := commandRoom(width, left, tail)
		if room > 0 && ansi.Width(t.Command) > room {
			return true
		}
	}
	return false
}

// HandleInput is a no-op (the panel is display-only).
func (p *Panel) HandleInput(string) {}

// Invalidate is a no-op (state is pull-based).
func (p *Panel) Invalidate() {}
