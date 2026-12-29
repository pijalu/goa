// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package attach

import (
	"context"
	"strings"
	"testing"
	"time"
)

// pasteCapableFakeTerm is a fakeTerminal that also exposes a paste sink like
// ProcessTerminal's SetPasteHandler, so Run's optional paste routing can be
// driven in tests. pasteText falls back to onInput when Run did not register
// a paste handler (terminals that deliver pastes inline).
type pasteCapableFakeTerm struct {
	*fakeTerminal
	onPaste func(string)
}

func (t *pasteCapableFakeTerm) SetPasteHandler(fn func(string)) {
	t.mu.Lock()
	t.onPaste = fn
	t.mu.Unlock()
}

func (t *pasteCapableFakeTerm) pasteText(s string) {
	t.mu.Lock()
	cb := t.onPaste
	if cb == nil {
		cb = t.onInput
	}
	t.mu.Unlock()
	if cb != nil {
		cb(s)
	}
}

func assertCleanRunExit(t *testing.T, done <-chan error, within time.Duration) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v, want nil (clean local detach)", err)
		}
	case <-time.After(within):
		t.Fatalf("Run did not return within %s of detach chord", within)
	}
}

func assertScreenRestoredInOutput(t *testing.T, out string) {
	t.Helper()
	// Screen.Stop emits regionReset (\x1b[r), sgrReset (\x1b[0m), showCursor
	// (\x1b[?25h) and autoWrapOn (\x1b[?7h) on exit, in that order.
	tail := out[max(0, len(out)-2000):]
	idx := strings.LastIndex(tail, regionReset)
	if idx < 0 {
		t.Fatalf("screen teardown regionReset %q missing near end of terminal output", regionReset)
	}
	endTail := tail[idx:]
	for _, seq := range []string{sgrReset, showCursor, autoWrapOn} {
		if !strings.Contains(endTail, seq) {
			t.Fatalf("screen teardown after regionReset missing %q: tail=%q", seq, endTail)
		}
	}
}

// Ctrl+C in all its local encodings (raw 0x03 byte, Kitty CSI-u, modifyOtherKeys
// 27;5;99~, and 0x03 bundled with neighboring bytes) detaches the local attach
// client cleanly: Run returns nil (exit 0), socket closes, screen and terminal
// restore, and NOT ONE byte of the chord or its surrounding chunk reaches the
// server session.
func TestAttachInputCtrlCDetachesLocallyWithoutSendingToServer(t *testing.T) {
	cases := []struct {
		name  string
		chord string
	}{
		{name: "raw 0x03 byte", chord: "\x03"},
		{name: "Kitty CSI-u", chord: "\x1b[99;5u"},
		{name: "modifyOtherKeys", chord: "\x1b[27;5;99~"},
		{name: "bundled with neighbors", chord: "ab\x03cd"},
		{name: "leading neighbor bytes", chord: "xy\x03"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, ts := newInputRecordingServer(t)
			term := &fakeTerminal{}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- Run(ctx, Options{Server: ts.URL, Session: "sess-1", Plane: "cells", ReconnectDelay: time.Millisecond}, term)
			}()

			waitFor(t, "attach frame on local terminal", func() bool { return len(term.drawn()) > 0 })
			// A normal key first proves the live input path reaches the server.
			term.typeKeys("k")
			got := rec.waitForInputs(t, 1)
			if got[0] != "k" {
				t.Fatalf("baseline key not forwarded verbatim: %q", got)
			}

			term.typeKeys(tc.chord)
			assertCleanRunExit(t, done, 3*time.Second)
			time.Sleep(80 * time.Millisecond) // let any leaked trailing write arrive

			got = rec.received()
			if len(got) != 1 || got[0] != "k" {
				t.Fatalf("server received unexpected input around Ctrl+C detach: %q (want only [k])", got)
			}
			if !term.wasStopped() {
				t.Fatal("term.Stop() did not run on Ctrl+C detach")
			}
			assertScreenRestoredInOutput(t, term.drawn())
			if rec.conns.Load() != 1 {
				t.Fatalf("client reconnected after detach: %d connections", rec.conns.Load())
			}
		})
	}
}

// DetachKey (Ctrl+], 0x1d) keeps detaching locally with full screen + terminal
// restoration and never forwards the chord to the session.
func TestAttachInputDetachKeyStillDetaches(t *testing.T) {
	rec, ts := newInputRecordingServer(t)
	term := &fakeTerminal{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{Server: ts.URL, Session: "sess-1", Plane: "cells", ReconnectDelay: time.Millisecond}, term)
	}()

	waitFor(t, "attach frame on local terminal", func() bool { return len(term.drawn()) > 0 })
	term.typeKeys("z")
	rec.waitForInputs(t, 1)
	term.typeKeys(DetachKey)
	assertCleanRunExit(t, done, 3*time.Second)
	time.Sleep(50 * time.Millisecond)

	if got := rec.received(); len(got) != 1 || got[0] != "z" {
		t.Fatalf("server received input for DetachKey: %q", got)
	}
	if !term.wasStopped() {
		t.Fatal("term.Stop() did not run on Ctrl+] detach")
	}
	assertScreenRestoredInOutput(t, term.drawn())
}

// Paste payloads arrive via a paste-aware terminal's paste handler so a
// literal 0x03 inside pasted text is forwarded to the session rather than
// detaching the local client.
func TestAttachInputPasteWithLiteralCtrlCIsForwardedNotDetach(t *testing.T) {
	rec, ts := newInputRecordingServer(t)
	term := &pasteCapableFakeTerm{fakeTerminal: &fakeTerminal{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{Server: ts.URL, Session: "sess-1", Plane: "cells", ReconnectDelay: time.Millisecond}, term)
	}()

	waitFor(t, "attach frame on local terminal", func() bool { return len(term.drawn()) > 0 })
	pasted := "line1\x03line2\nline3"
	term.pasteText(pasted)
	got := rec.waitForInputs(t, 1)
	if got[0] != pasted {
		t.Fatalf("paste with literal 0x03 was not forwarded intact: %q, want %q", got, pasted)
	}
	select {
	case err := <-done:
		t.Fatalf("literal 0x03 inside paste detached client (err=%v)", err)
	case <-time.After(120 * time.Millisecond):
	}
	// A real keyboard Ctrl+C afterwards still detaches locally.
	term.typeKeys("\x03")
	assertCleanRunExit(t, done, 3*time.Second)
}
