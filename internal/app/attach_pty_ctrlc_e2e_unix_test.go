//go:build darwin || linux

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func assertAttachHealthOK(t *testing.T, baseURL string) {
	t.Helper()
	resp, err := http.Get(baseURL + "/healthz")
	if err != nil {
		t.Fatalf("healthz after detach: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200 (detach must not stop the server)", resp.StatusCode)
	}
}

// assertAttachChordExits0 sends chord to a running attach PTY and asserts the
// process exits 0 within 4s with screen and terminal modes restored and no
// Kitty stack pop.
func assertAttachChordExits0(t *testing.T, p *attachPTYProcess, chord string) {
	t.Helper()
	before := len(p.output())
	p.send(t, chord)
	if code := p.waitExit(t, 4*time.Second); code != 0 {
		t.Fatalf("exit code after detach chord = %d, want 0", code)
	}
	tail := p.output()[before:]
	for _, want := range []string{"\x1b[r", "\x1b[?25h", "\x1b[?7h"} {
		if !strings.Contains(tail, want) {
			t.Fatalf("detach chord exit output missing %q (DECSTBM/caret/auto-wrap restore); tail=%q", want, tail)
		}
	}
	if strings.Contains(tail, "\x1b[<u") {
		t.Fatalf("detach emitted Kitty pop \\x1b[<u although attach never pushed Kitty: %q", tail)
	}
}

// TestAttachPTYCtrlCDetachesLocallyWithoutStoppingSession drives the compiled
// `goa attach` in a real PTY against a real server TUI Editor holding unsent
// text: Ctrl+C (raw byte and CSI-u form) and Ctrl+] all exit 0 within 4s with
// caret/auto-wrap/DECSTBM restored, while the server stays healthy, the
// unsent editor draft is NOT cleared (Ctrl+C never reached the session), and
// the session accepts a fresh re-attach.
func TestAttachPTYCtrlCDetachesLocallyWithoutStoppingSession(t *testing.T) {
	binary := attachE2EBinary(t)
	s := newAttachEditorServer(t)
	const draft = "partial-unsent-draft"

	p1 := startAttachPTY(t, binary, s.ts.URL, 100, 30)
	defer p1.cleanup(t)
	p1.waitForOutput(t, "\x1b[?2004h", 10*time.Second)
	p1.send(t, draft)
	s.waitForEditorText(t, draft)

	assertAttachChordExits0(t, p1, "\x03")
	assertAttachHealthOK(t, s.ts.URL)
	if got := s.editorText(); got != draft {
		t.Fatalf("Ctrl+C reached server session and changed editor to %q, want untouched %q", got, draft)
	}
	if len(s.submissions()) != 0 {
		t.Fatalf("Ctrl+C submitted or cancelled session unexpectedly: %v", s.submissions())
	}

	// Re-attach: session screen still carries the draft; CSI-u Ctrl+C form
	// also detaches locally without touching it.
	p2 := startAttachPTY(t, binary, s.ts.URL, 100, 30)
	defer p2.cleanup(t)
	p2.waitForOutput(t, "\x1b[?2004h", 10*time.Second)
	attachPTYWaitFor(t, "draft visible on re-attached screen", 5*time.Second, func() bool {
		return strings.Contains(attachPTYRenderedText(p2, 100, 30), draft)
	})
	assertAttachChordExits0(t, p2, "\x1b[99;5u")
	assertAttachHealthOK(t, s.ts.URL)
	if got := s.editorText(); got != draft {
		t.Fatalf("CSI-u Ctrl+C changed server editor to %q, want %q", got, draft)
	}

	// Third attach proves session is still fully interactive, then Ctrl+]
	// detaches cleanly too.
	p3 := startAttachPTY(t, binary, s.ts.URL, 100, 30)
	defer p3.cleanup(t)
	p3.waitForOutput(t, "\x1b[?2004h", 10*time.Second)
	p3.send(t, "+ok")
	s.waitForEditorText(t, draft+"+ok")
	assertAttachChordExits0(t, p3, "\x1d")
	assertAttachHealthOK(t, s.ts.URL)
}
