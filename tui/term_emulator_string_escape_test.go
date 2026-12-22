// SPDX-License-Identifier: GPL-3.0-or-later

package tui

import (
	"strings"
	"testing"
)

func TestTermEmulatorSkipsAPCDCSAndControlStrings(t *testing.T) {
	e := NewTermEmulator(4, 80)
	e.Process("before" +
		"\x1b_pi:c\x07" + // CURSOR_MARKER APC terminated by BEL
		"\x1b_Ga=T,f=32,m=1;QUJDRA==\x1b\\" + // Kitty graphics APC terminated by ST
		"\x1bP0;1|DCS payload text\x1b\\" + // DCS
		"\x1bX sos text\x1b\\" + // SOS
		"\x1b^ pm text\x07" + // PM
		"after")
	got := strings.TrimSpace(e.Visible(0))
	if got != "beforeafter" {
		t.Fatalf("control string payload leaked into row 0: %q", got)
	}
}

func TestTermEmulatorSkipsChunkedControlStringsAcrossWrites(t *testing.T) {
	cases := []struct {
		name   string
		chunks []string
		want   string
	}{
		{"apc_split_inside_payload", []string{"\x1b_pi", ":c\x07", "OK"}, "OK"},
		{"split_after_esc_byte", []string{"A\x1b", "_pi:c\x07", "B"}, "AB"},
		{"apc_st_split_across_writes", []string{"\x1b_Ga=T;AAA", "\x1b", "\\", "OK"}, "OK"},
		{"chunked_csi_does_not_leak_params", []string{"X\x1b[3", "1mY", "\x1b[0", "mZ"}, "XYZ"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := NewTermEmulator(4, 80)
			for _, chunk := range tc.chunks {
				e.Process(chunk)
			}
			got := strings.TrimSpace(e.Visible(0))
			if got != tc.want {
				t.Fatalf("got row %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTermEmulatorSkipsNonStringESCSequences(t *testing.T) {
	e := NewTermEmulator(4, 80)
	e.Process("A\x1b7\x1b8\x1b(B\x1b)0OK")
	got := strings.TrimSpace(e.Visible(0))
	if got != "AOK" {
		t.Fatalf("ESC sequence bytes leaked into screen: %q", got)
	}
}

func TestTermEmulatorOSCUsesEarliestTerminator(t *testing.T) {
	e := NewTermEmulator(4, 80)
	e.Process("\x1b]0;window title\x1b\\AFTER\a")
	got := strings.TrimSpace(e.Visible(0))
	if got != "AFTER" {
		t.Fatalf("OSC with ST before BEL printed wrong text: %q, want AFTER", got)
	}
}

func TestTermEmulatorDropsOversizedControlStringAcrossChunks(t *testing.T) {
	e := NewTermEmulator(4, 80)
	huge := "\x1b_G" + strings.Repeat("A", maxEscBuffer+16) // unterminated oversized APC
	e.Process(huge)
	if !e.dropCtrlStr {
		t.Fatal("expected dropCtrlStr set for oversized unterminated APC")
	}
	e.Process(strings.Repeat("B", 5000)) // continuation chunk without terminator
	if strings.TrimSpace(e.Visible(0)) != "" {
		t.Fatalf("oversized APC continuation leaked onto screen: %q", strings.TrimSpace(e.Visible(0)))
	}
	e.Process("still dropping\x1b\\AFTER")
	got := strings.TrimSpace(e.Visible(0))
	if got != "AFTER" {
		t.Fatalf("emulator did not resume after dropped APC terminator: %q", got)
	}

	// Reset clears parser buffering state.
	e.Process("\x1b_unterminated")
	e.Reset()
	if e.escBuf != "" || e.dropCtrlStr {
		t.Fatalf("reset left parser buffer state: escBuf=%q drop=%v", e.escBuf, e.dropCtrlStr)
	}
}

func TestSkipNonStringEscapeEdges(t *testing.T) {
	if got := skipNonStringEscape("\x1b\n"); got != 1 {
		t.Fatalf("ESC before newline must consume only ESC byte, got %d", got)
	}
	if got := skipNonStringEscape("\x1b("); got != 0 {
		t.Fatalf("incomplete ESC ( sequence must return 0, got %d", got)
	}
	if got := skipNonStringEscape("\x1b(" + string(rune(1))); got != 0 {
		t.Fatalf("ESC ( followed by control byte must return 0, got %d", got)
	}
}
