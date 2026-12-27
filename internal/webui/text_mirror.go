// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strings"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/tui"
)

// TextMirror returns the plain-text mirror of the current screen served by
// /s/<id>/text (curl, screen readers, and the native chat <noscript> link).
//
// While a VirtualTerminal serves only blocks-plane clients (no cells client
// consuming terminal scrollback), the compositor paints only the bottom band
// window — overlay window plus chrome band — into CellGrid, and publishes
// header art and transcript through ObserveScene as Scene blocks. Reading
// CellGrid alone then drops the entire header and conversation. When blocks
// are driving the band, compose the observed blocks above the band rows from
// CellGrid; in full-grid mode (cells plane or an attached cells client) or
// before any scene observation, return CellGrid.Text() verbatim.
func (v *VirtualTerminal) TextMirror() string {
	deferBlocks := v.DeferPreviewBlocks()
	v.blocksMu.Lock()
	blocks := v.observed.Blocks
	bandRows := v.observed.Chrome + v.observed.BandExtra
	v.blocksMu.Unlock()

	if !deferBlocks || len(blocks) == 0 {
		return v.Grid().Text()
	}
	return composeBlocksMirrorText(blocks, bandRows, v.Grid().Text())
}

func composeBlocksMirrorText(blocks []tui.SceneBlock, bandRows int, gridText string) string {
	parts := make([]string, 0, len(blocks)+1)
	for _, b := range blocks {
		if s := blockMirrorText(b); s != "" {
			parts = append(parts, s)
		}
	}
	if band := bandMirrorText(gridText, bandRows); band != "" {
		parts = append(parts, band)
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "\n\n") + "\n"
}

func blockMirrorText(b tui.SceneBlock) string {
	if len(b.Lines) > 0 {
		lines := make([]string, 0, len(b.Lines))
		for _, ln := range b.Lines {
			lines = append(lines, strings.TrimRight(ansi.Strip(ln), " "))
		}
		return strings.Join(trimBlankEdgeLines(lines), "\n")
	}
	return strings.TrimRight(ansi.Strip(b.Text), "\n")
}

func bandMirrorText(gridText string, bandRows int) string {
	if gridText == "" {
		return ""
	}
	lines := strings.Split(gridText, "\n")
	if bandRows > 0 && bandRows < len(lines) {
		lines = lines[len(lines)-bandRows:]
	}
	for i, ln := range lines {
		lines[i] = strings.TrimRight(ln, " ")
	}
	return strings.Join(trimBlankEdgeLines(lines), "\n")
}

func trimBlankEdgeLines(lines []string) []string {
	start, end := 0, len(lines)
	for start < end && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	return lines[start:end]
}
