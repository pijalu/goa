// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"os"
	"strings"
	"testing"
)

func newStopTestTerminal(t *testing.T, kittyPushed, mokEnabled bool) *ProcessTerminal {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		_ = r.Close()
		_ = w.Close()
	})
	return &ProcessTerminal{
		fd:          int(r.Fd()),
		stdinBuffer: NewStdinBuffer(),
		running:     true,
		done:        make(chan struct{}),
		kittyPushed: kittyPushed,
		mokEnabled:  mokEnabled,
	}
}

// Stop pops the Kitty keyboard stack only when this terminal instance pushed
// onto it, and resets modifyOtherKeys only when it enabled it — so attaching or
// exiting never pops a parent shell/editor terminal emulator's own modes.
func TestProcessTerminalStopOnlyPopsKittyWhenPushed(t *testing.T) {
	cases := []struct {
		name        string
		kittyPushed bool
		mokEnabled  bool
		wantKitty   bool
		wantMOK     bool
	}{
		{name: "nothing enabled", kittyPushed: false, mokEnabled: false, wantKitty: false, wantMOK: false},
		{name: "only modifyOtherKeys enabled", kittyPushed: false, mokEnabled: true, wantKitty: false, wantMOK: true},
		{name: "kitty pushed and modifyOtherKeys enabled", kittyPushed: true, mokEnabled: true, wantKitty: true, wantMOK: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pt := newStopTestTerminal(t, tc.kittyPushed, tc.mokEnabled)
			out := captureStdoutDuring(t, func() {
				pt.Stop()
				pt.Stop() // idempotent: a second Stop never re-emits either sequence
			})
			if got := strings.Count(out, "\x1b[<u"); (got == 1) != tc.wantKitty || got > 1 {
				t.Errorf("Kitty pop \\x1b[<u count = %d, want present=%v (at most 1); out=%q", got, tc.wantKitty, out)
			}
			if got := strings.Count(out, "\x1b[>4;0m"); (got == 1) != tc.wantMOK || got > 1 {
				t.Errorf("modifyOtherKeys reset \\x1b[>4;0m count = %d, want present=%v (at most 1); out=%q", got, tc.wantMOK, out)
			}
			if !strings.Contains(out, "\x1b[?25h") || !strings.Contains(out, "\x1b[?7h") {
				t.Errorf("Stop must still restore caret and auto-wrap; out=%q", out)
			}
		})
	}
}
