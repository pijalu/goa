// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	_ "embed"
	"strings"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/embeddoc"
)

//go:embed logo.ansi
var logoANSI string

// Header displays app information and keybinding hints at the top of the TUI.
// Header: logo + mascot + info, with responsive fallbacks.
type Header struct {
	appName string
	version string
	hints   string

	// Dynamic info rendered alongside the mascot
	skills    []string
	tools     []string
	modelName string
}

// NewHeader creates a Header component.
func NewHeader(appName, version string) *Header {
	h := &Header{
		appName: appName,
		version: version,
	}
	h.buildHints()
	return h
}

// SetSkills sets the list of loaded skill names.
func (h *Header) SetSkills(skills []string) { h.skills = skills }

// SetTools sets the list of registered tool names.
func (h *Header) SetTools(tools []string) { h.tools = tools }

// SetModel sets the active model name.
func (h *Header) SetModel(model string) { h.modelName = model }

func (h *Header) buildHints() {
	h.hints = "ctrl+c/d exit  |  / commands  |  tab complete  |  ↑↓ history"
}

// Render renders the header with mascot+logo on top and version/info below.
// The splash screen layout is:
//
//	<Mascot> <Logo>     (Band A — side by side when width allows)
//	<version details>   (Band B — full-width info lines below)
//
// Responsive fallbacks:
//   - Wide:   mascot + logo side by side, info below
//   - Medium: logo only (mascot hidden), info below
//   - Narrow: info only
func (h *Header) Render(width int) []string {
	if width <= 0 {
		return nil
	}
	infoLines := h.buildInfoLines()
	logoLines := h.logoLines()
	mascotLines := strings.Split(goaMascot, "\n")

	// Band A: mascot + logo side by side (or logo only, or empty)
	bandA := h.renderMascotLogoBand(mascotLines, logoLines, width)

	// Band B: info lines below, each full-width
	bandB := h.padLines(infoLines, width)

	return append(bandA, bandB...)
}

// renderMascotLogoBand renders the top band with mascot + logo side by side.
// Returns only the mascot+logo rows (no info). Falls back to logo only or
// empty when the terminal is too narrow.
func (h *Header) renderMascotLogoBand(mascotLines, logoLines []string, width int) []string {
	logoW := maxLineWidth(logoLines)
	mascotW := maxLineWidth(mascotLines)

	const gap = 2

	switch {
	case mascotW+gap+logoW <= width:
		// Wide enough: mascot and logo side by side
		return h.renderSideBySide(mascotLines, logoLines, mascotW, width, gap)
	case logoW <= width:
		// Medium: logo only (mascot hidden)
		var lines []string
		for _, line := range logoLines {
			lines = append(lines, padToWidth(line, width))
		}
		return lines
	default:
		// Too narrow for any art
		return nil
	}
}

// padLines truncates each info line to width and pads it to the full width.
// A header row wider than the terminal wraps and breaks the splash geometry,
// so the width contract is enforced here: every returned row is exactly width
// columns wide.
func (h *Header) padLines(lines []string, width int) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = padToWidth(clampLine(line, width), width)
	}
	return out
}

// clampLine truncates a styled line to width columns, re-appending a reset when
// truncation dropped the line's own trailing reset — otherwise the style (dim
// info text) bleeds into the right padding and the following row.
func clampLine(line string, width int) string {
	if ansi.Width(line) <= width {
		return line
	}
	return ansi.Truncate(line, width) + ansi.Reset
}

func (h *Header) logoLines() []string {
	if logoANSI == "" {
		return nil
	}
	// The asset is committed with LF, but a Windows checkout with
	// core.autocrlf=true embeds CRLF bytes: a carriage return inside a rendered
	// row returns the cursor to column 1, so the row's right padding overwrote
	// the mascot art (Windows ASCII-art corruption). Normalize before splitting.
	logo := embeddoc.NormalizeEOL(logoANSI)
	return strings.Split(strings.TrimSuffix(logo, "\n"), "\n")
}

// buildInfoLines assembles the right-column info text.
func (h *Header) buildInfoLines() []string {
	var lines []string
	logo := h.appName + " coding agent"
	if h.version != "" {
		logo += " v" + h.version
	}
	lines = append(lines, dimText(" "+logo))
	if h.hints != "" {
		lines = append(lines, dimText(" "+h.hints))
	}
	if len(h.skills) > 0 {
		lines = append(lines, dimText("   skills: "+strings.Join(h.skills, ", ")))
	}
	if len(h.tools) > 0 {
		lines = append(lines, dimText("   tools: "+strings.Join(h.tools, ", ")))
	}
	if h.modelName != "" {
		lines = append(lines, dimText("   model: "+h.modelName))
	}
	return lines
}

// maxLineWidth returns the longest visible width among lines.
func maxLineWidth(lines []string) int {
	w := 0
	for _, line := range lines {
		if lw := ansi.Width(line); lw > w {
			w = lw
		}
	}
	return w
}

// renderSideBySide places rightLines to the right of leftLines.
func (h *Header) renderSideBySide(leftLines, rightLines []string, leftW, width, gap int) []string {
	maxRows := max(len(leftLines), len(rightLines))
	var lines []string
	for i := 0; i < maxRows; i++ {
		left := ""
		if i < len(leftLines) {
			left = padToWidth(leftLines[i], leftW)
		} else {
			left = strings.Repeat(" ", leftW)
		}
		right := ""
		if i < len(rightLines) {
			right = rightLines[i]
		}
		lines = append(lines, padToWidth(left+strings.Repeat(" ", gap)+right, width))
	}
	return lines
}

// HandleInput is a no-op.
func (h *Header) HandleInput(data string) {}

// Invalidate is a no-op.
func (h *Header) Invalidate() {}

// goaMascot is the startup ANSI art (Goa mascot with embedded colors).
// Single string with ANSI SGR sequences — printed directly.
var goaMascot = "\x1b[49m \x1b[38;5;0;49m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;0;49m▄\x1b[49m                        \x1b[38;5;0;49m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;0;49m▄\x1b[49m   \x1b[m\n" +
	"\x1b[49m \x1b[39;48;5;0m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;0;49m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[39;48;5;0m▄\x1b[49m   \x1b[m\n" +
	"\x1b[49m \x1b[38;5;0;48;5;0m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;232;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;0;48;5;0m▄\x1b[49m    \x1b[m\n" +
	"\x1b[38;5;0;48;5;0m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;196;48;5;232m▄\x1b[38;5;196;48;5;196m▄\x1b[38;5;196;48;5;196m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;0;48;5;0m▄\x1b[49m   \x1b[m\n" +
	"\x1b[38;5;0;48;5;0m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;232;48;5;232m▄\x1b[38;5;0;48;5;232m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;0;48;5;0m▄\x1b[49m   \x1b[m\n" +
	"\x1b[38;5;0;48;5;0m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;0;48;5;0m▄\x1b[49m   \x1b[m\n" +
	"\x1b[39;48;5;0m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[39;48;5;0m▄\x1b[49m   \x1b[m\n" +
	"\x1b[49m \x1b[39;48;5;0m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;15;48;5;0m▄\x1b[38;5;15;48;5;15m▄\x1b[38;5;15;48;5;15m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;15;48;5;15m▄\x1b[38;5;15;48;5;15m▄\x1b[38;5;15;48;5;0m▄\x1b[38;5;0;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[39;48;5;80m▄\x1b[39;48;5;80m▄\x1b[39;48;5;0m▄\x1b[49m     \x1b[m\n" +
	"\x1b[49m  \x1b[39;48;5;0m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;0m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;80;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[39;48;5;80m▄\x1b[39;48;5;0m▄\x1b[49m        \x1b[m\n" +
	"\x1b[49m    \x1b[39;48;5;0m▄\x1b[39;48;5;0m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[38;5;0;48;5;80m▄\x1b[39;48;5;0m▄\x1b[39;48;5;0m▄\x1b[49m            \x1b[m"

// MascotFirstRow returns the plain-text (ANSI-stripped) first row of the
// startup mascot art. Geometry tests assert "the screen was not scrolled"
// against it instead of hardcoding the art, so the splash can be redrawn
// without touching every assertion.
func MascotFirstRow() string {
	lines := strings.Split(goaMascot, "\n")
	return strings.TrimRight(ansi.Strip(lines[0]), " ")
}
