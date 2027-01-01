// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"sync"

	"github.com/pijalu/goa/internal/ansi"
)

const (
	summarizeStreamTitle          = "Summary stream"
	summarizeStreamPlaceholder    = "Waiting for summary…"
	summarizeStreamDefaultMaxBody = 8
)

// SummarizeStreamPanel is a bounded, non-interactive pinned bottom-chrome panel
// showing the live accumulated text of a running summarize/compaction pass.
//
// It sits below the HeightAllocated ChatViewport so it stays pinned above the
// input/status bar while streaming. Inactive panels (the initial state and
// after Clear) render ZERO rows so idle chrome is unchanged. While active, it
// renders a rounded box with a bounded tail window of the wrapped text and an
// optional bottom stats section, always keeping total chrome small enough on
// short terminals that the conversation viewport is never squeezed to zero.
//
// Untrusted model text and stats strings are sanitized through ansi.Clean,
// stripped of carriage returns, and tab-expanded before wrapping so model
// output can never inject terminal escapes, overwrite lines, or break column
// alignment.
//
// All methods are safe for concurrent use: updates may arrive from event
// handlers while the render loop calls SetViewportHeight and Render.
type SummarizeStreamPanel struct {
	mu            sync.Mutex
	active        bool
	text          string
	statsLine     string
	showStatsLine bool
	viewportH     int
}

var _ Component = (*SummarizeStreamPanel)(nil)

// NewSummarizeStreamPanel builds an inactive panel with stats-line display
// enabled by default (stats render only once a non-empty stats line is set).
func NewSummarizeStreamPanel() *SummarizeStreamPanel {
	return &SummarizeStreamPanel{showStatsLine: true}
}

// SetText sets the full accumulated summary snapshot and activates the panel.
// Passing "" activates the panel with its dim placeholder line (stream started,
// no tokens yet). Subsequent calls replace the snapshot rather than appending.
func (p *SummarizeStreamPanel) SetText(summary string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.text = summary
	p.active = true
}

// SetStatsLine updates the bottom stats text without changing activation state.
// The stats section is rendered only while active, showStatsLine is true, and
// the stats line is non-empty.
func (p *SummarizeStreamPanel) SetStatsLine(line string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.statsLine = line
}

// SetShowStatsLine toggles the optional bottom stats section. It does not
// activate or deactivate the panel.
func (p *SummarizeStreamPanel) SetShowStatsLine(show bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.showStatsLine = show
}

// SetState sets both the summary snapshot and stats line in one step and
// activates the panel (equivalent to SetText followed by SetStatsLine).
func (p *SummarizeStreamPanel) SetState(text, statsLine string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.text = text
	p.statsLine = statsLine
	p.active = true
}

// SetViewportHeight records the terminal viewport height used to bound panel
// height. Non-positive values clear the viewport constraint (default budget).
func (p *SummarizeStreamPanel) SetViewportHeight(h int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if h < 0 {
		h = 0
	}
	p.viewportH = h
}

// Clear hides the panel and resets accumulated text and stats. Configuration
// (showStatsLine and viewportH) is preserved so a mounted panel can be reused
// across successive compaction passes without re-applying settings.
func (p *SummarizeStreamPanel) Clear() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.active = false
	p.text = ""
	p.statsLine = ""
}

// IsActive reports whether the panel currently renders rows.
func (p *SummarizeStreamPanel) IsActive() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.active
}

// HandleInput is a no-op: the panel is display-only and never takes focus.
func (p *SummarizeStreamPanel) HandleInput(string) {}

// Invalidate is a no-op: Render computes lines from current state without
// caching styled output.
func (p *SummarizeStreamPanel) Invalidate() {}

// Render draws the panel at exactly width visible columns per row, or returns
// nil (zero rows) while inactive or when width <= 0.
func (p *SummarizeStreamPanel) Render(width int) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.active || width <= 0 {
		return nil
	}

	bd := newSummarizeBorderStyle()
	hasStats := p.showStatsLine && p.statsLine != ""
	innerW := max(width-4, 1)
	maxBody := p.maxBodyLines(hasStats)
	body := summarizeStreamBody(p.text, innerW, maxBody)

	title := summarizeStreamTitle
	if !body.placeholder && body.hidden > 0 {
		title = fmt.Sprintf("%s (+%d earlier lines)", summarizeStreamTitle, body.hidden)
	}

	rows := make([]string, 0, len(body.lines)+4)
	rows = append(rows, summarizeTopBorder(title, width, bd))
	for _, line := range body.lines {
		rows = append(rows, summarizeCell(line, width, bd, body.placeholder))
	}
	if hasStats {
		rows = append(rows, summarizeJunction(width, bd))
		rows = append(rows, summarizeCell(summarizeStatsText(p.statsLine, innerW), width, bd, false))
	}
	rows = append(rows, summarizeBottom(width, bd))

	for i, row := range rows {
		rows[i] = fitExactRow(row, width)
	}
	return rows
}

// maxBodyLines returns the body-row budget: at most 8 by default, clamped to
// viewportH/3 so the panel occupies a bounded share of short terminals, with a
// floor of 1 body row and a guard leaving at least one row outside the panel.
func (p *SummarizeStreamPanel) maxBodyLines(hasStats bool) int {
	limit := summarizeStreamDefaultMaxBody
	if p.viewportH <= 0 {
		return limit
	}
	if b := p.viewportH / 3; b < limit {
		limit = b
	}
	limit = max(limit, 1)

	overhead := 2 // top and bottom borders
	if hasStats {
		overhead += 2 // junction and stats rows
	}
	if byTotal := p.viewportH - 1 - overhead; byTotal >= 1 && limit > byTotal {
		limit = byTotal
	}
	return limit
}

type summarizeBodyContent struct {
	lines       []string
	hidden      int
	placeholder bool
}

// summarizeStreamBody sanitizes raw model text and returns the tail window of
// its wrapped lines plus the count of earlier wrapped lines omitted.
func summarizeStreamBody(raw string, innerW, maxBody int) summarizeBodyContent {
	cleaned := strings.ReplaceAll(ansi.Clean(raw), "\r", "")
	if cleaned == "" {
		return summarizeBodyContent{lines: []string{summarizeStreamPlaceholder}, placeholder: true}
	}
	all := wrapSummarizeLines(cleaned, innerW)
	shown := max(1, min(len(all), maxBody))
	start := len(all) - shown
	lines := make([]string, shown)
	copy(lines, all[start:])
	return summarizeBodyContent{lines: lines, hidden: start}
}

// wrapSummarizeLines expands tabs per logical line (so tab stops restart at
// each line) and wraps each line to innerW visual columns.
func wrapSummarizeLines(cleaned string, innerW int) []string {
	var out []string
	for _, line := range strings.Split(cleaned, "\n") {
		expanded := ansi.ExpandTabs(line, ansi.TabWidth)
		out = append(out, ansi.Wrap(expanded, innerW)...)
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

// summarizeStatsText sanitizes the stats line into a single inner-width row.
func summarizeStatsText(raw string, innerW int) string {
	s := strings.ReplaceAll(ansi.Clean(raw), "\r", "")
	s = strings.ReplaceAll(s, "\n", " ")
	s = ansi.ExpandTabs(s, ansi.TabWidth)
	return truncateToWidth(s, innerW, "…")
}

// summarizeBorderStyle holds the resolved panel border foreground sequence and
// matching reset (both empty when the theme provides no usable border color).
type summarizeBorderStyle struct {
	fg    string
	reset string
}

func newSummarizeBorderStyle() summarizeBorderStyle {
	st := summarizeBorderStyle{}
	hex := ""
	if TheTheme != nil {
		hex = TheTheme.ColorHex("goa_panel_border")
		if hex == "" {
			hex = TheTheme.ColorHex("border_default")
		}
	}
	if hex != "" {
		st.fg = ansi.Fg(hex)
		st.reset = ansi.Reset
	}
	return st
}

func (s summarizeBorderStyle) wrap(content string) string {
	if s.fg == "" {
		return content
	}
	return s.fg + content + s.reset
}

// summarizeTopBorder renders "╭─ <title> ─…╮" padded to width columns.
func summarizeTopBorder(title string, width int, st summarizeBorderStyle) string {
	t := fitSummarizeTitle(title, max(width-6, 0))
	fill := width - 5 - ansi.Width(t)
	line := ansi.BoxRoundedTopLeft + ansi.BoxHorizontal + " " + t + " " + ansi.RepeatHorizontal(fill) + ansi.BoxRoundedTopRight
	return st.wrap(line)
}

// fitSummarizeTitle fits title into maxW columns. When windowed ("base (+K
// earlier lines)"), the earlier-lines suffix is preserved whole and the static
// base label is shortened first so narrow terminals still show the hidden count.
func fitSummarizeTitle(title string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if ansi.Width(title) <= maxW {
		return title
	}
	if idx := strings.LastIndex(title, " ("); idx > 0 {
		base, suffix := title[:idx], title[idx:]
		if ansi.Width(suffix)+1 < maxW {
			return truncateToWidth(base, maxW-ansi.Width(suffix), "…") + suffix
		}
	}
	return truncateToWidth(title, maxW, "…")
}

// summarizeCell renders one "│ <content> │" body row; dim applies Faint to the
// inner cell (used for the pre-token placeholder).
func summarizeCell(content string, width int, st summarizeBorderStyle, dim bool) string {
	innerW := max(width-4, 1)
	cell := " " + padToWidth(ansi.Truncate(content, innerW), innerW) + " "
	if dim {
		cell = ansi.Faint + cell + ansi.Reset
	}
	bar := st.wrap(ansi.BoxVertical)
	return bar + cell + bar
}

func summarizeJunction(width int, st summarizeBorderStyle) string {
	return st.wrap(ansi.BoxJunctionRight + ansi.RepeatHorizontal(width-2) + ansi.BoxJunctionLeft)
}

func summarizeBottom(width int, st summarizeBorderStyle) string {
	return st.wrap(ansi.BoxRoundedBottomLeft + ansi.RepeatHorizontal(width-2) + ansi.BoxRoundedBottomRight)
}

// fitExactRow truncates or pads line to exactly width visible columns. This
// keeps every rendered row at exact canvas width, including tiny widths where
// borders or truncated titles would otherwise under- or over-shoot.
func fitExactRow(line string, width int) string {
	if width <= 0 {
		return ""
	}
	if ansi.Width(line) > width {
		line = ansi.Truncate(line, width)
	}
	return padToWidth(line, width)
}
