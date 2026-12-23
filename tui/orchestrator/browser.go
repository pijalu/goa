// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

// Package orchestrator renders the orchestrator browser: a two-pane overlay for
// browsing all orchestration runs and inspecting their details.
package orchestrator

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/tui"
)

// Browser is a two-pane overlay: left pane lists runs, right pane shows details
// of the selected run. It implements tui.Component and tui.Focusable.
//
// Geometry contract: Render(width) always returns lines whose display width is
// exactly width (for width >= 4), forming a single closed box:
//
//	┌────...────┬────...────┐   <- "│" columns: 0, L+1, width-1
//	│ header    │ details   │
//	├───────────┼───────────┤
//	│ body      │ body      │
//	│ loaded... │           │   <- footer inside the box
//	└───────────┴───────────┘
//
// Left content cells have width L, right content cells width R, with
// L + R + 3 == width so every pane divider lines up with ┬/┼/┴.
type Browser struct {
	mu       sync.Mutex
	runs     []orchestrator.RunSummary
	selected int
	focused  bool
	onClose  func()
	loadedAt time.Time
}

// NewBrowser returns a browser that loads runs from rootDir. The onClose
// callback is invoked when the user presses Escape or 'q'.
func NewBrowser(rootDir string, onClose func()) *Browser {
	b := &Browser{onClose: onClose}
	b.reload(rootDir)
	return b
}

// SetCloseFunc updates the close callback.
func (b *Browser) SetCloseFunc(fn func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.onClose = fn
}

func (b *Browser) reload(rootDir string) {
	runs, _ := orchestrator.ListRuns(rootDir)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.runs = runs
	b.loadedAt = time.Now()
	if b.selected >= len(b.runs) {
		b.selected = len(b.runs) - 1
	}
	if b.selected < 0 {
		b.selected = 0
	}
}

// Render implements tui.Component.
func (b *Browser) Render(width int) []string {
	if width <= 0 {
		return nil
	}
	if width < 4 {
		return []string{strings.Repeat(" ", width)}
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	lw, rw := browserPaneWidths(width)
	bodyH := b.renderBodyHeight(width)
	leftLines := b.renderLeftPane(bodyH)
	rightLines := b.renderRightPane(bodyH)

	leftBar := ansi.RepeatHorizontal(lw)
	rightBar := ansi.RepeatHorizontal(rw)

	lines := make([]string, 0, bodyH+5)
	lines = append(lines, ansi.BoxTopLeft+leftBar+ansi.BoxJunctionDown+rightBar+ansi.BoxTopRight)
	lines = append(lines, paneRow(
		" "+ansi.Bold+"Orchestrator Runs"+ansi.BoldReset,
		" "+ansi.Bold+"Run details"+ansi.BoldReset,
		lw, rw,
	))
	lines = append(lines, ansi.BoxJunctionRight+leftBar+ansi.BoxCross+rightBar+ansi.BoxJunctionLeft)
	for i := 0; i < bodyH; i++ {
		var left, right string
		if i < len(leftLines) {
			left = leftLines[i]
		}
		if i < len(rightLines) {
			right = rightLines[i]
		}
		lines = append(lines, paneRow(left, right, lw, rw))
	}
	lines = append(lines, b.footerRow(width))
	lines = append(lines, ansi.BoxBottomLeft+leftBar+ansi.BoxJunctionUp+rightBar+ansi.BoxBottomRight)
	return lines
}

// browserPaneWidths splits the inner cells (width minus 3 verticals) between
// the left and right panes at roughly 2:3, keeping the left pane wide enough
// for " no runs" (8 columns) on terminals of width 20 and up.
func browserPaneWidths(width int) (int, int) {
	inner := width - 3
	if inner <= 1 {
		return inner, 0
	}
	lw := inner * 2 / 5
	minL := 1
	if inner >= 17 {
		minL = 8
	} else if inner >= 9 {
		minL = 4
	}
	if lw < minL {
		lw = minL
	}
	if lw > inner-1 {
		lw = inner - 1
	}
	return lw, inner - lw
}

func (b *Browser) renderBodyHeight(width int) int {
	// Conservative: header + border + footer + a few rows; callers clip to terminal.
	if width > 40 {
		return 12
	}
	return 8
}

// paneRow joins pre-padded left and right cells between aligned vertical bars.
func paneRow(left, right string, lw, rw int) string {
	return ansi.BoxVertical + padCell(left, lw) + ansi.BoxVertical + padCell(right, rw) + ansi.BoxVertical
}

// padCell flattens line breaks, truncates ANSI/grapheme-safely, resets any open
// SGR style before the trailing spaces, and pads to exactly n display columns.
// Never slices bytes of an ANSI escape sequence or multi-byte rune.
func padCell(s string, n int) string {
	if n <= 0 {
		return ""
	}
	t := ansi.Truncate(sanitizeBrowserText(s), n)
	w := ansi.Width(t)
	if w > n {
		t = ansi.Truncate(ansi.Strip(t), n)
		w = ansi.Width(t)
	}
	if strings.Contains(t, "\x1b") {
		t += ansi.Reset
	}
	if w < n {
		t += strings.Repeat(" ", n-w)
	}
	return t
}

func sanitizeBrowserText(s string) string {
	if !strings.ContainsAny(s, "\r\n\t") {
		return s
	}
	return strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(s)
}

// renderLeftPane returns up to height raw left-pane content cells (no border
// glyphs); Render pads/truncates each to exact lw via paneRow.
func (b *Browser) renderLeftPane(height int) []string {
	if len(b.runs) == 0 {
		return []string{" no runs"}
	}
	maxRows := height
	if maxRows < 1 {
		maxRows = 1
	}
	start := b.leftWindowStart(maxRows)
	out := make([]string, 0, maxRows)
	for i := start; i < len(b.runs) && len(out) < maxRows; i++ {
		r := b.runs[i]
		status := statusLabel(r.Finished)
		prefix := "   "
		if i == b.selected {
			prefix = " " + ansi.Fg(colPrimary) + "▶" + ansi.Reset + " "
		}
		// paneRow enforces the exact cell width lw (ANSI/grapheme-safe).
		label := sanitizeBrowserText(r.NameOrID())
		line := prefix + label + " " + ansi.Fg(colDim) + status + ansi.Reset
		out = append(out, line)
	}
	return out
}

func (b *Browser) leftWindowStart(maxRows int) int {
	start := 0
	if b.selected >= maxRows {
		start = b.selected - maxRows + 1
	}
	if start > len(b.runs)-maxRows {
		start = len(b.runs) - maxRows
	}
	if start < 0 {
		start = 0
	}
	return start
}

// renderRightPane returns up to height raw right-pane content cells (no border
// glyphs); Render pads/truncates each to exact rw via paneRow.
func (b *Browser) renderRightPane(height int) []string {
	if len(b.runs) == 0 {
		return []string{" no runs", " No runs found."}
	}
	r := b.runs[b.selected]
	name := sanitizeBrowserText(r.NameOrID())
	lines := []string{
		" " + ansi.Bold + name + ansi.BoldReset,
		" topology: " + string(r.Topology),
		" status:   " + statusLabel(r.Finished),
		fmt.Sprintf(" agents:   %d", r.AgentCount),
		" updated:  " + r.UpdatedAt.Format("2006-01-02 15:04"),
		" objective: " + sanitizeBrowserText(r.Objective),
	}
	hints := []string{
		"",
		" " + ansi.Faint + "resume: /orchestrate:resume:id=" + name + ansi.Reset,
		" " + ansi.Faint + "delete: /orchestrate:delete:id=" + name + ansi.Reset,
		" " + ansi.Faint + "↑↓ select · q/esc close" + ansi.Reset,
	}
	if len(lines)+len(hints) <= height {
		lines = append(lines, hints...)
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	return lines
}

func (b *Browser) footerRow(width int) string {
	inner := width - 2
	left := fmt.Sprintf(" loaded %s · %d run(s)", b.loadedAt.Format("15:04:05"), len(b.runs))
	right := "↑↓ select · q/esc close "
	text := left
	if wLeft, wRight := ansi.Width(left), ansi.Width(right); wLeft+wRight+2 <= inner {
		text = left + strings.Repeat(" ", inner-wLeft-wRight) + right
	}
	return ansi.BoxVertical + padCell(text, inner) + ansi.BoxVertical
}

func statusLabel(finished bool) string {
	if finished {
		return "finished"
	}
	return "running"
}

// HandleInput processes navigation keys.
func (b *Browser) HandleInput(data string) {
	switch {
	case data == tui.KeyEscape, data == tui.KeyCtrlC, data == "q":
		b.mu.Lock()
		fn := b.onClose
		b.mu.Unlock()
		if fn != nil {
			fn()
		}
	case data == tui.KeyUp:
		b.mu.Lock()
		if b.selected > 0 {
			b.selected--
		}
		b.mu.Unlock()
	case data == tui.KeyDown:
		b.mu.Lock()
		if b.selected < len(b.runs)-1 {
			b.selected++
		}
		b.mu.Unlock()
	}
}

// SetFocused implements tui.Focusable.
func (b *Browser) SetFocused(focused bool) { b.focused = focused }

// Focused implements tui.Focusable.
func (b *Browser) Focused() bool { return b.focused }

// Invalidate is a no-op (state is pull-based).
func (b *Browser) Invalidate() {}
