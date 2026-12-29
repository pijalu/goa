// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package attach

import "testing"

func TestIsLocalDetachInput(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{name: "Ctrl+]", in: DetachKey, want: true},
		{name: "Ctrl+C raw", in: "\x03", want: true},
		{name: "Ctrl+C CSI-u", in: "\x1b[99;5u", want: true},
		{name: "Ctrl+C modifyOtherKeys", in: "\x1b[27;5;99~", want: true},
		{name: "Ctrl+C embedded middle", in: "abc\x03def", want: true},
		{name: "Ctrl+C with arrow after", in: "\x03\x1b[A", want: true},
		{name: "plain letter", in: "c", want: false},
		{name: "Enter", in: "\r", want: false},
		{name: "Backspace", in: "\x7f", want: false},
		{name: "Up arrow", in: "\x1b[A", want: false},
		{name: "Ctrl+D goes to session", in: "\x04", want: false},
		{name: "Ctrl+A goes to session", in: "\x01", want: false},
		{name: "unmodified CSI-u c", in: "\x1b[99;1u", want: false},
		{name: "unmodified modifyOtherKeys c", in: "\x1b[27;1;99~", want: false},
		{name: "shifted C not Ctrl+C", in: "\x1b[67;5u", want: false},
		{name: "literal chord name text", in: "ctrl+c", want: false},
		{name: "empty", in: "", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isLocalDetachInput(tc.in); got != tc.want {
				t.Fatalf("isLocalDetachInput(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

// handleLocalInput / finish path on a bare Client also drops queued offline
// input on local detach and closes done.
func TestHandleLocalInputCtrlCDropsQueuedInput(t *testing.T) {
	c := &Client{done: make(chan struct{})}
	c.sendInput("queued-while-offline")
	c.handleLocalInput("\x03")
	if !c.isDone() || !c.detached.Load() {
		t.Fatal("handleLocalInput Ctrl+C did not mark client finished and detached")
	}
	if c.pendingCountForTest() != 0 {
		t.Fatal("handleLocalInput Ctrl+C left pendingInput uncleared")
	}
	c.handleLocalInput("after-detach")
	if c.pendingCountForTest() != 0 {
		t.Fatal("input after Ctrl+C detach was queued")
	}
}
