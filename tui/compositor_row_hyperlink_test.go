// SPDX-License-Identifier: GPL-3.0-or-later

package tui

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/ansi"
)

// TestWriteRowTextClosesDanglingHyperlink is the regression test for the
// hyperlink leak at the right margin: an OSC-8 link target is terminal state,
// not an SGR attribute, so an SGR reset does NOT close it. A row truncated
// inside a link therefore left every following row painted as a link until the
// next row happened to emit its own closing sequence.
func TestWriteRowTextClosesDanglingHyperlink(t *testing.T) {
	open := ansi.Esc + "]8;;https://goa.dev" + ansi.Esc + "\\"
	cases := []struct {
		name  string
		row   string
		width int
	}{
		{"truncated inside the link text", open + "a-very-long-linked-label", 8},
		{"link opens past the margin", strings.Repeat("x", 10) + open + "link text", 6},
		{"link closed after the margin", open + "goa" + ansi.Esc + "]8;;" + ansi.Esc + "\\plain", 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf strings.Builder
			writeRowText(&buf, tc.row, tc.width)
			out := buf.String()
			if ansi.LeavesHyperlinkOpen(out) {
				t.Fatalf("writeRowText(%q, %d) = %q leaves the hyperlink open", tc.row, tc.width, out)
			}
		})
	}
}

// TestCompositor_TruncatedLinkDoesNotTintNextRow proves the leak at the frame
// level: a canvas row whose hyperlink is cut off at the margin must not make
// the next row's cells carry the link target.
func TestCompositor_TruncatedLinkDoesNotTintNextRow(t *testing.T) {
	const (
		width  = 20
		height = 4
	)
	open := ansi.Esc + "]8;;https://goa.dev" + ansi.Esc + "\\"
	rows := []string{open + "linked-label-too-long", "next row text", "third row", "fourth row"}

	term := &fakeTerminal{w: width, h: height}
	comp := NewCompositor(term)
	scene := &Scene{TerminalW: width, TerminalH: height, Layers: []Layer{{
		Name: "chat", Kind: LayerBase, Rect: Rect{X: 0, Y: 0, W: width, H: len(rows)}, Content: rows,
	}}}
	comp.Render(scene)

	emu := NewTermEmulator(height, width)
	emu.Process(strings.Join(term.Writes(), ""))
	for _, c := range emu.Cells(1) {
		if c.Link != "" {
			t.Fatalf("row 1 cell %q inherited link %q from the truncated row above", c.Text, c.Link)
			return
		}
	}
}
