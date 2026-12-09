// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package background

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/tui"
)

func TestPanel_Render_NoTasks_ReturnsNil(t *testing.T) {
	p := NewPanel(func() []Task { return nil })
	lines := p.Render(80)
	if lines != nil {
		t.Fatalf("expected nil, got %d lines", len(lines))
	}
}

func TestPanel_Render_SingleTask(t *testing.T) {
	p := NewPanel(func() []Task {
		return []Task{{ID: "p1", Command: "npm run dev", Status: "running", PID: 1234}}
	})
	lines := p.Render(80)
	if len(lines) == 0 {
		t.Fatal("expected lines")
	}
	visible := ansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(visible, "Background (1)") {
		t.Errorf("expected title, got:\n%s", visible)
	}
	if !strings.Contains(visible, "p1") || !strings.Contains(visible, "npm run dev") {
		t.Errorf("expected task info, got:\n%s", visible)
	}
}

// TestPanel_ReportedRowKeepsFieldColorsAndStopsBackgroundAtTheFrame reproduces
// the reported proc-9 row. Selection must not erase the field colors, and its
// background must cover the content columns and their padding while leaving the
// two side borders unpainted, so the box frame stays one continuous line.
func TestPanel_ReportedRowKeepsFieldColorsAndStopsBackgroundAtTheFrame(t *testing.T) {
	const width = 80
	panel := NewPanel(func() []Task {
		return []Task{{ID: "proc-9", Command: "make e2e", Status: statusRunning, PID: 50824}}
	})
	lines := panel.Render(width)
	if len(lines) != 3 {
		t.Fatalf("line count = %d, want 3", len(lines))
	}
	topPrefix := ansi.BoxTopLeft + ansi.BoxHorizontal + " Background (1) "
	wantTop := topPrefix + ansi.RepeatHorizontal(width-ansi.Width(topPrefix)-1) + ansi.BoxTopRight
	if got := ansi.Strip(lines[0]); got != wantTop {
		t.Errorf("top border is not continuous:\n got %q\nwant %q", got, wantTop)
	}

	row := lines[1]
	visible := ansi.Strip(row)
	if ansi.Width(row) != width || !strings.HasSuffix(visible, ansi.BoxVertical) {
		t.Fatalf("row is not a closed %d-column box row: %q", width, visible)
	}

	emu := tui.NewTermEmulator(1, width)
	emu.Process(row)
	const selectedBG = "48;2;42;50;65" // #2a3241
	// Layout contract: the frame columns are NOT part of the highlighted content,
	// so a reader always sees an unbroken border column; everything between them
	// is painted, including the padding, so the selection cannot end mid-row.
	for col, bg := range emu.VisibleBg(0) {
		wantBG := selectedBG
		if col == 0 || col == width-1 {
			wantBG = ""
		}
		if bg != wantBG {
			t.Errorf("column %d background = %q, want %q", col, bg, wantBG)
		}
		if emu.Cell(0, col).Flags&tui.AttrInverse != 0 {
			t.Errorf("column %d uses reverse video instead of the selection background", col)
		}
	}
	if got := emu.Cell(0, 0).Text; got != ansi.BoxVertical {
		t.Errorf("first cell = %q, want opening border", got)
	}
	if got := emu.Cell(0, width-1).Text; got != ansi.BoxVertical {
		t.Errorf("last cell = %q, want closing border", got)
	}
	assertRowTextColor(t, emu, "proc-9", "38;2;125;211;252")   // light blue
	assertRowTextColor(t, emu, "make e2e", "")                 // command stays distinct
	assertRowTextColor(t, emu, "pid 50824", "38;2;210;153;34") // orange
	assertRowTextColor(t, emu, "running", "38;2;63;185;80")    // green
}

func assertRowTextColor(t *testing.T, emu *tui.TermEmulator, text, wantFG string) {
	t.Helper()
	visible := emu.Visible(0)
	byteStart := strings.Index(visible, text)
	if byteStart < 0 {
		t.Fatalf("row does not contain %q: %q", text, visible)
	}
	start := ansi.Width(visible[:byteStart])
	for col := start; col < start+ansi.Width(text); col++ {
		if got := emu.Cell(0, col).FG; got != wantFG {
			t.Errorf("%q column %d foreground = %q, want %q", text, col, got, wantFG)
		}
	}
}

func TestPanel_Render_MultipleTasks_CollapsesOverflow(t *testing.T) {
	p := NewPanel(func() []Task {
		return []Task{
			{ID: "p1", Command: "a", Status: "running"},
			{ID: "p2", Command: "b", Status: "running"},
			{ID: "p3", Command: "c", Status: "running"},
			{ID: "p4", Command: "d", Status: "running"},
		}
	})
	lines := p.Render(80)
	visible := ansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(visible, "and 1 more") {
		t.Errorf("expected overflow message, got:\n%s", visible)
	}
}

func TestPanel_Render_RespectsWidth(t *testing.T) {
	p := NewPanel(func() []Task {
		return []Task{{ID: "p1", Command: strings.Repeat("x", 100), Status: "running", PID: 1}}
	})
	lines := p.Render(30)
	for i, line := range lines {
		if ansi.Width(line) != 30 {
			t.Errorf("line %d width = %d, want 30: %q", i, ansi.Width(line), line)
		}
	}
}

func TestPanel_SetSnapshot(t *testing.T) {
	p := NewPanel(func() []Task { return nil })
	p.SetSnapshot(func() []Task {
		return []Task{{ID: "p1", Command: "true", Status: "completed"}}
	})
	if lines := p.Render(80); lines != nil {
		t.Fatal("completed task should not remain visible")
	}
}

func TestPanel_HidesExitedTasksButKeepsRunningTasks(t *testing.T) {
	p := NewPanel(func() []Task {
		return []Task{
			{ID: "done", Command: "exit 0", Status: "completed"},
			{ID: "stopped", Command: "sleep 30", Status: "killed"},
			{ID: "live", Command: "sleep 30", Status: "running"},
		}
	})
	visible := ansi.Strip(strings.Join(p.Render(80), "\n"))
	if strings.Contains(visible, "done") || strings.Contains(visible, "stopped") {
		t.Fatalf("exited tasks rendered: %s", visible)
	}
	if !strings.Contains(visible, "live") {
		t.Fatalf("running task missing: %s", visible)
	}
}

func TestPanel_LongTaskLineKeepsClosedBorders(t *testing.T) {
	command := "python3 -m http.server 18080 --bind 127.0.0.1 --directory dist/site"
	panel := NewPanel(func() []Task {
		return []Task{{ID: "proc-1", Command: command, Status: "running", PID: 3314}}
	})
	const width = 109
	lines := panel.Render(width)
	if len(lines) != 3 {
		t.Fatalf("line count = %d, want 3", len(lines))
	}
	wantCorners := [][2]string{{"┌", "┐"}, {"│", "│"}, {"└", "┘"}}
	for i, line := range lines {
		visible := ansi.Strip(line)
		if got := ansi.Width(line); got != width {
			t.Errorf("line %d width = %d, want %d: %q", i, got, width, visible)
		}
		if !strings.HasPrefix(visible, wantCorners[i][0]) || !strings.HasSuffix(visible, wantCorners[i][1]) {
			t.Errorf("line %d borders = %q, want %q...%q", i, visible, wantCorners[i][0], wantCorners[i][1])
		}
	}
}

// TestPanel_BoxClosedAndAlignedAtEveryWidth pins the box invariant that made
// the panel look broken: every rendered line must be exactly `width` columns
// wide and end on its own border glyph, for any command shape. A short box (an
// unpadded line) and an over-wide one (an untruncated title) both break the
// vertical borders of the lines below it, so both are covered here.
func TestPanel_BoxClosedAndAlignedAtEveryWidth(t *testing.T) {
	commands := []string{
		"yes",
		"npm run dev",
		"python3 -m http.server 18080 --bind 127.0.0.1 --directory dist/site",
		"日本語のコマンド --flag 値",
		"echo 你好世界 🚀🚀🚀 with a long tail that has to be truncated",
	}
	for _, command := range commands {
		for width := 10; width <= 160; width++ {
			panel := NewPanel(func() []Task {
				return []Task{{ID: "proc-1", Command: command, Status: "running", PID: 3314}}
			})
			lines := panel.Render(width)
			if len(lines) != 3 {
				t.Fatalf("width %d, command %q: line count = %d, want 3", width, command, len(lines))
			}
			assertClosedPanelBox(t, lines, width)
		}
	}
}

// TestPanel_OverflowLineKeepsClosedBorders covers the collapsed "+N more" row,
// which is built from a different string than the task rows.
func TestPanel_OverflowLineKeepsClosedBorders(t *testing.T) {
	tasks := []Task{
		{ID: "p1", Command: "sleep 1", Status: "running"},
		{ID: "p2", Command: "sleep 2", Status: "running"},
		{ID: "p3", Command: "sleep 3", Status: "running"},
		{ID: "p4", Command: "sleep 4", Status: "running"},
	}
	for width := 10; width <= 60; width++ {
		panel := NewPanel(func() []Task { return tasks })
		lines := panel.Render(width)
		if len(lines) != 6 {
			t.Fatalf("width %d: line count = %d, want 6 (top + 3 rows + more + bottom)", width, len(lines))
		}
		assertClosedPanelBox(t, lines, width)
	}
}

// TestPanel_TruncatedStatusClosesSGR guards the colour leak: truncation can cut
// the line after the status colour was opened but before its Reset, which would
// tint the border and run into the following rows. Every emitted line must end
// in the default SGR state.
func TestPanel_TruncatedStatusClosesSGR(t *testing.T) {
	// Printable prefix of 20 columns puts the cut inside the 7-column status
	// for middle widths, so the Reset would be the sequence that gets dropped.
	panel := NewPanel(func() []Task {
		return []Task{{ID: "proc-1", Command: strings.Repeat("x", 20), Status: "running"}}
	})
	for width := 10; width <= 45; width++ {
		for i, line := range panel.Render(width) {
			if state, ok := ansi.SGRStateAt(line, len(line)); !ok || state != "" {
				t.Errorf("width %d: line %d leaves SGR open (state %q, ok %v): %q",
					width, i, state, ok, ansi.Strip(line))
			}
		}
	}
}

// TestPanel_RowOrderIsStableAcrossFrames pins the fix for the "list is moving
// all the time" symptom: the snapshot provider is a map walk in production, so
// it may hand back a different order on every render. The panel must order rows
// itself (oldest start first, ID as tie-break) or the box reshuffles per frame.
func TestPanel_RowOrderIsStableAcrossFrames(t *testing.T) {
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	tasks := []Task{
		{ID: "proc-1", Command: "sleep 1", Status: "running", StartTime: base},
		{ID: "proc-2", Command: "sleep 2", Status: "running", StartTime: base.Add(time.Second)},
		{ID: "proc-3", Command: "sleep 3", Status: "running", StartTime: base.Add(2 * time.Second)},
	}
	// Every call rotates the slice, mimicking map iteration order.
	rotations := 0
	panel := NewPanel(func() []Task {
		rotations++
		shift := rotations % len(tasks)
		out := make([]Task, 0, len(tasks))
		out = append(out, tasks[shift:]...)
		out = append(out, tasks[:shift]...)
		return out
	})

	first := ansi.Strip(strings.Join(panel.Render(80), "\n"))
	for i := 0; i < 6; i++ {
		if got := ansi.Strip(strings.Join(panel.Render(80), "\n")); got != first {
			t.Fatalf("frame %d differs from the first frame:\n%s\n---\n%s", i, first, got)
		}
	}
	if strings.Index(first, "proc-1") > strings.Index(first, "proc-2") ||
		strings.Index(first, "proc-2") > strings.Index(first, "proc-3") {
		t.Fatalf("rows not in start order:\n%s", first)
	}
}

// TestPanel_ExitedRowDoesNotReorderLiveRows: a task leaving the panel must not
// renumber or reorder the rows that stay.
func TestPanel_ExitedRowDoesNotReorderLiveRows(t *testing.T) {
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	live := []Task{
		{ID: "proc-2", Command: "sleep 2", Status: "running", StartTime: base.Add(time.Second)},
		{ID: "proc-3", Command: "sleep 3", Status: "running", StartTime: base.Add(2 * time.Second)},
	}
	withExited := append([]Task{{ID: "proc-1", Command: "sleep 1", Status: "completed", StartTime: base}}, live...)
	exitedPanel := NewPanel(func() []Task { return withExited })
	livePanel := NewPanel(func() []Task { return live })

	exitedView := ansi.Strip(strings.Join(exitedPanel.Render(80), "\n"))
	liveView := ansi.Strip(strings.Join(livePanel.Render(80), "\n"))
	if strings.Contains(exitedView, "proc-1") {
		t.Fatalf("completed task rendered: %s", exitedView)
	}
	if strings.Index(exitedView, "proc-2") > strings.Index(exitedView, "proc-3") {
		t.Fatalf("live rows reordered:\n%s", exitedView)
	}
	if strings.Count(liveView, "│") != strings.Count(exitedView, "│") {
		t.Fatalf("row count changed with the exited task:\nw/ exited:\n%s\nlive only:\n%s", exitedView, liveView)
	}
}

// fakeClock is a manually advanced time source for the marquee.
type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

// TestPanel_LongCommandScrollsInsteadOfClipping: a command that does not fit is
// not lost behind a static ellipsis — it scrolls one column per tick after the
// fixed proc-name prefix, while pid and status stay pinned and readable.
func TestPanel_LongCommandScrollsInsteadOfClipping(t *testing.T) {
	command := "gh run watch 47860366804 --exit-status --interval 10 && gh run watch 47860366956 --exit-status --interval 10"
	panel := NewPanel(func() []Task {
		return []Task{{ID: "proc-3", Command: command, Status: "running", PID: 57289}}
	})
	clock := &fakeClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	panel.SetClock(clock.Now)

	first := ansi.Strip(panel.Render(80)[1])
	if !strings.Contains(first, "proc-3 ") || !strings.Contains(first, "— running") {
		t.Fatalf("row lost its proc name or status: %q", first)
	}
	if !strings.HasPrefix(first, "│ proc-3 ") {
		t.Fatalf("command must start after the proc name: %q", first)
	}
	if !strings.Contains(first, "gh run watch 47860366804") {
		t.Fatalf("row should show the head of the command first: %q", first)
	}

	// One tick shifts the window by exactly one column.
	clock.Advance(marqueeInterval)
	second := ansi.Strip(panel.Render(80)[1])
	if strings.Index(second, "gh run watch") == strings.Index(first, "gh run watch") {
		t.Fatalf("window did not advance:\nfirst:  %q\nsecond: %q", first, second)
	}
	if !strings.HasPrefix(second, "│ proc-3 ") || !strings.Contains(second, "— running") {
		t.Fatalf("scrolled row lost prefix/status: %q", second)
	}

	// Over a full cycle every phase stays a closed, aligned box and the row text
	// only ever changes inside the command region.
	for i := 0; i < 60; i++ {
		lines := panel.Render(80)
		assertClosedPanelBox(t, lines, 80)
		row := ansi.Strip(lines[1])
		if !strings.HasPrefix(row, "│ proc-3 ") || !strings.Contains(row, "— running") || !strings.HasSuffix(row, "│") {
			t.Fatalf("phase %d row malformed: %q", i, row)
		}
		clock.Advance(marqueeInterval)
	}
}

// TestPanel_ShortCommandDoesNotScroll: only over-long commands animate; a row
// that fits is byte-identical on every frame.
func TestPanel_ShortCommandDoesNotScroll(t *testing.T) {
	panel := NewPanel(func() []Task {
		return []Task{{ID: "proc-1", Command: "npm run dev", Status: "running", PID: 3314}}
	})
	clock := &fakeClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	panel.SetClock(clock.Now)

	first := ansi.Strip(strings.Join(panel.Render(100), "\n"))
	for i := 0; i < 10; i++ {
		clock.Advance(marqueeInterval)
		if got := ansi.Strip(strings.Join(panel.Render(100), "\n")); got != first {
			t.Fatalf("short row changed at phase %d:\n%s\n---\n%s", i, first, got)
		}
	}
}

// TestPanel_AnimatingOnlyWhileACommandOverflows keeps the render loop's 100ms
// ticker hopping only when it has something to animate; otherwise an idle panel
// would repaint forever.
func TestPanel_AnimatingOnlyWhileACommandOverflows(t *testing.T) {
	fits := NewPanel(func() []Task {
		return []Task{{ID: "p1", Command: "npm run dev", Status: "running", PID: 1}}
	})
	fits.Render(100)
	if fits.Animating() {
		t.Fatal("panel animating although every command fits")
	}

	overflows := NewPanel(func() []Task {
		return []Task{{ID: "p1", Command: strings.Repeat("x", 200), Status: "running", PID: 1}}
	})
	overflows.Render(100)
	if !overflows.Animating() {
		t.Fatal("panel must animate while a command is scrolling")
	}

	exited := NewPanel(func() []Task {
		return []Task{{ID: "p1", Command: strings.Repeat("x", 200), Status: "completed", PID: 1}}
	})
	exited.Render(100)
	if exited.Animating() {
		t.Fatal("exited tasks must not keep the ticker running")
	}
}

// tasks builds n running tasks with ordered start times, so row order is
// deterministic without the caller repeating the boilerplate.
func tasks(n int) []Task {
	out := make([]Task, n)
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := range out {
		out[i] = Task{
			ID:        "proc-" + strconv.Itoa(i+1),
			Command:   "sleep " + strconv.Itoa(100+i),
			Status:    statusRunning,
			PID:       1000 + i,
			StartTime: base.Add(time.Duration(i) * time.Second),
		}
	}
	return out
}

// TestPanel_CollapsedShowsOnlyTheCount: collapsing leaves a closed two-line box
// whose title still carries the active count, with no shortcut hint or task rows,
// at every width.
func TestPanel_CollapsedShowsOnlyTheCount(t *testing.T) {
	panel := NewPanel(func() []Task { return tasks(4) })
	if !panel.ToggleCollapsed() || !panel.Collapsed() {
		t.Fatal("toggle must collapse while tasks are running")
	}
	for width := 10; width <= 160; width++ {
		assertCollapsedBox(t, panel.Render(width), width)
	}
}

// assertCollapsedBox pins the collapsed layout at one width: a closed two-line
// box that never shows a row and never loses the count.
func assertCollapsedBox(t *testing.T, lines []string, width int) {
	t.Helper()
	if len(lines) != 2 {
		t.Fatalf("width %d: collapsed box has %d lines, want 2 (title + border)", width, len(lines))
	}
	assertLinesAreWidth(t, lines, width)
	visible := ansi.Strip(strings.Join(lines, "\n"))
	// The count is the entire message of a collapsed box: it must survive every
	// width, even when the label has to go.
	if !strings.Contains(visible, "(4)") {
		t.Errorf("width %d: collapsed title lost the count: %q", width, visible)
	}
	if width >= 24 && !strings.Contains(visible, "Background (4)") {
		t.Errorf("width %d: collapsed title lost its label: %q", width, visible)
	}
	if strings.Contains(visible, "alt+c") {
		t.Errorf("width %d: collapsed title contains the unavailable shortcut hint: %q", width, visible)
	}
	if strings.Contains(visible, "proc-") || strings.Contains(visible, "sleep") {
		t.Errorf("width %d: collapsed box still shows rows: %q", width, visible)
	}
}

// assertLinesAreWidth enforces the layout contract on every emitted line.
func assertLinesAreWidth(t *testing.T, lines []string, width int) {
	t.Helper()
	for i, line := range lines {
		if got := ansi.Width(line); got != width {
			t.Errorf("line %d = %d columns, want %d: %q", i, got, width, ansi.Strip(line))
		}
	}
}

// assertClosedPanelBox checks every row's width and its position-appropriate
// border pair. Keeping this oracle in one helper lets the width/phase loops
// exercise many cases without hiding failures inside high-complexity tests.
func assertClosedPanelBox(t *testing.T, lines []string, width int) {
	t.Helper()
	if len(lines) < 2 {
		t.Fatalf("box has %d lines, want at least 2", len(lines))
	}
	for i, line := range lines {
		visible := ansi.Strip(line)
		if got := ansi.Width(line); got != width {
			t.Errorf("line %d = %d columns, want %d: %q", i, got, width, visible)
		}
		left, right := ansi.BoxVertical, ansi.BoxVertical
		if i == 0 {
			left, right = ansi.BoxTopLeft, ansi.BoxTopRight
		} else if i == len(lines)-1 {
			left, right = ansi.BoxBottomLeft, ansi.BoxBottomRight
		}
		if !strings.HasPrefix(visible, left) || !strings.HasSuffix(visible, right) {
			t.Errorf("line %d borders = %q, want %q...%q", i, visible, left, right)
		}
	}
}

// TestPanel_CollapseIsReversible: the same key restores the rows.
func TestPanel_CollapseIsReversible(t *testing.T) {
	panel := NewPanel(func() []Task { return tasks(2) })
	expanded := len(panel.Render(80))
	if !panel.ToggleCollapsed() {
		t.Fatal("toggle must be claimed while tasks run")
	}
	if lines := panel.Render(80); len(lines) != 2 {
		t.Fatalf("collapsed lines = %d, want 2", len(lines))
	}
	if !panel.ToggleCollapsed() {
		t.Fatal("second toggle must be claimed")
	}
	if got := len(panel.Render(80)); got != expanded {
		t.Fatalf("expanded lines = %d, want the original %d", got, expanded)
	}
}

// TestPanel_NoActiveTasksHidesTheBoxInBothStates: the counter counts ACTIVE
// tasks only, so with nothing running the panel renders nothing — a collapsed
// box must not linger as "Background (0)".
func TestPanel_NoActiveTasksHidesTheBoxInBothStates(t *testing.T) {
	live := []Task{{ID: "proc-1", Command: "sleep 9", Status: statusRunning, PID: 7}}
	panel := NewPanel(func() []Task { return live })
	if panel.Render(80) == nil {
		t.Fatal("running task must render")
	}
	if !panel.ToggleCollapsed() {
		t.Fatal("toggle must be claimed while the task runs")
	}
	// The task exits while the panel is collapsed.
	live[0].Status = "completed"
	if lines := panel.Render(80); lines != nil {
		t.Fatalf("collapsed panel must vanish with no active task, got %v", ansi.Strip(strings.Join(lines, "\n")))
	}
	// ...and the keys must not be claimed any more, so they fall through.
	if panel.SelectNext() || panel.SelectPrevious() || panel.ToggleCollapsed() {
		t.Fatal("keys must not be claimed with no active task")
	}
	// Expanding again must not resurrect the box either.
	if lines := panel.Render(80); lines != nil {
		t.Fatalf("expanded panel must also be nil with no active task, got %v", ansi.Strip(strings.Join(lines, "\n")))
	}
}

// TestPanel_NavigationScrollsTheWindowToTheSelection: rows past the third are
// reachable — the window follows the selection and reports what it hides.
func TestPanel_NavigationScrollsTheWindowToTheSelection(t *testing.T) {
	panel := NewPanel(func() []Task { return tasks(5) })
	first := ansi.Strip(strings.Join(panel.Render(80), "\n"))
	if !strings.Contains(first, "proc-1") || strings.Contains(first, "proc-4") {
		t.Fatalf("initial window must show the first rows only: %q", first)
	}
	if !strings.Contains(first, "and 2 more") {
		t.Fatalf("initial window must report the hidden rows: %q", first)
	}
	if !strings.Contains(first, navHint) {
		t.Fatalf("overflow notice must name the navigation key: %q", first)
	}

	for i := 0; i < 3; i++ {
		if !panel.SelectNext() {
			t.Fatal("next must be claimed while tasks run")
		}
	}
	frame := panel.Render(80)
	visible := ansi.Strip(strings.Join(frame, "\n"))
	if !strings.Contains(visible, "proc-4") {
		t.Fatalf("selection did not scroll the window to proc-4: %q", visible)
	}
	if strings.Contains(visible, "proc-1") {
		t.Fatalf("window should have scrolled past proc-1: %q", visible)
	}
	if !strings.Contains(visible, "and 1 above") {
		t.Fatalf("window must report the rows hidden above: %q", visible)
	}
	assertSingleMarkedRow(t, frame)
	assertLinesAreWidth(t, frame, 80)
}

// assertSingleMarkedRow pins that the selection background is applied to
// exactly one row: two marks would mean the cursor state leaked, none would
// mean the reader cannot tell which task is selected.
func assertSingleMarkedRow(t *testing.T, frame []string) {
	t.Helper()
	marked := 0
	for _, line := range frame {
		if strings.Contains(line, ansi.Bg(taskSelectedBackground)) {
			marked++
		}
	}
	if marked != 1 {
		t.Fatalf("marked rows = %d, want exactly 1", marked)
	}
}

// TestPanel_SelectionClampsWhenATaskExits: the cursor follows the list down when
// the selected task is the one that exits.
func TestPanel_SelectionClampsWhenATaskExits(t *testing.T) {
	live := tasks(3)
	panel := NewPanel(func() []Task { return live })
	panel.SelectNext()
	panel.SelectNext()
	// The selected (third) task exits; the list shrinks under the cursor.
	live = live[:2]
	if !panel.ToggleCollapsed() { // force a state read: no panic, still claimable
		t.Fatal("toggle must be claimed with two running tasks")
	}
	if !panel.ToggleCollapsed() {
		t.Fatal("toggle back must be claimed")
	}
	if !panel.SelectNext() {
		t.Fatal("next must still be claimed")
	}
	visible := ansi.Strip(strings.Join(panel.Render(80), "\n"))
	if !strings.Contains(visible, "proc-2") {
		t.Fatalf("selection must clamp inside the remaining tasks: %q", visible)
	}
}

// TestPanel_AnimatingOnlyForVisibleRows: a collapsed panel or an overflow row
// outside the window must not keep the live ticker running.
func TestPanel_AnimatingOnlyForVisibleRows(t *testing.T) {
	long := strings.Repeat("x", 200)
	live := []Task{
		{ID: "proc-1", Command: "short", Status: statusRunning, PID: 1},
		{ID: "proc-2", Command: "short", Status: statusRunning, PID: 2},
		{ID: "proc-3", Command: "short", Status: statusRunning, PID: 3},
		{ID: "proc-4", Command: long, Status: statusRunning, PID: 4},
	}
	panel := NewPanel(func() []Task { return live })
	panel.Render(80)
	if panel.Animating() {
		t.Fatal("the overflowing row is outside the window: nothing to animate")
	}
	for i := 0; i < 3; i++ {
		panel.SelectNext()
	}
	panel.Render(80)
	if !panel.Animating() {
		t.Fatal("the overflowing row is now visible: it must animate")
	}
	if !panel.ToggleCollapsed() {
		t.Fatal("toggle must be claimed")
	}
	panel.Render(80)
	if panel.Animating() {
		t.Fatal("a collapsed panel must not animate")
	}
}
