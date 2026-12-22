// SPDX-License-Identifier: GPL-3.0-or-later

package webui

import (
	"strings"
	"testing"
)

func TestCellGridDoesNotRenderAPCCursorMarkerOrKittyGraphics(t *testing.T) {
	g := NewCellGrid(80, 6)
	g.Process("row0\r\nsearch> \x1b_pi:c\x07\r\nrow2 \x1b_Ga=T,f=32;QUJD\x1b\\ end")

	if got := strings.TrimSpace(g.Text()); strings.Contains(got, "_pi:c") || strings.Contains(got, "QUJD") {
		t.Fatalf("WebUI cell grid rendered control-string payload as text:\n%s", got)
	}
	rows := strings.Split(g.Text(), "\n")
	if len(rows) < 3 || !strings.Contains(rows[1], "search>") {
		t.Fatalf("expected 'search>' on row 1, got rows=%q", rows)
	}
	if strings.Contains(rows[2], "QUJD") || !strings.Contains(rows[2], "row2") || !strings.Contains(rows[2], "end") {
		t.Fatalf("row2 expected text lost around Kitty APC: %q", rows[2])
	}
}
