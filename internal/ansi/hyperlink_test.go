// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package ansi

import "testing"

func TestLeavesHyperlinkOpen(t *testing.T) {
	st := Esc + "]8;;" + "https://goa.dev" + Esc + "\\"
	closeST := Esc + "]8;;" + Esc + "\\"
	openBEL := Esc + "]8;;" + "https://goa.dev" + "\x07"
	closeBEL := Esc + "]8;;" + "\x07"

	cases := []struct {
		name string
		in   string
		want bool
	}{
		{"no escape at all", "plain text", false},
		{"other OSC ignored", Esc + "]0;title\x07text", false},
		{"open with ST terminator", st + "goa", true},
		{"open with BEL terminator", openBEL + "goa", true},
		{"closed pair with ST", st + "goa" + closeST + "plain", false},
		{"closed pair with BEL", openBEL + "goa" + closeBEL + "plain", false},
		{"truncated after reopen", st + "a" + closeST + "b" + st + "c", true},
		{"closed then sgr reset only", st + "goa" + closeST + Reset, false},
		{"unterminated OSC never applied", Esc + "]8;;https://goa.dev", false},
		{"empty target closes", Esc + "]8;id=1;" + Esc + "\\", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := LeavesHyperlinkOpen(tc.in); got != tc.want {
				t.Fatalf("LeavesHyperlinkOpen(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}
