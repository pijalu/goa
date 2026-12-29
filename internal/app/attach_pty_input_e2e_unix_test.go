//go:build darwin || linux

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/webui"
	"github.com/pijalu/goa/tui"
)

// attachEditorServer runs a real TUI engine with a focused Editor behind the
// WebSocket server so `goa attach` keystrokes exercise the exact server-side
// decodeKeyForRouting / handleKey / Editor.HandleInput path a local TTY uses.
type attachEditorServer struct {
	ts     *httptest.Server
	vt     *webui.VirtualTerminal
	engine *tui.TUI
	ed     *tui.Editor

	mu        sync.Mutex
	submitted []string
}

func newAttachEditorServer(t *testing.T) *attachEditorServer {
	t.Helper()
	vt := webui.NewVirtualTerminal(100, 30)
	srv := webui.NewServer(vt, 100, 30, webui.ServerOptions{
		SessionID: func() string { return "e2e-sess" },
	})
	engine := tui.NewTUI(vt)
	if err := engine.Start(); err != nil {
		t.Fatalf("start server tui engine: %v", err)
	}
	ed := tui.NewEditor()
	ed.SetTUI(engine)
	engine.AddChild(ed)
	engine.SetFocus(ed)

	s := &attachEditorServer{vt: vt, engine: engine, ed: ed}
	ed.SetOnSubmit(func(text string) {
		s.mu.Lock()
		s.submitted = append(s.submitted, text)
		s.mu.Unlock()
	})
	engine.RunLoops() // production loop pumps: input dispatch + frame painting to vt
	ts := httptest.NewServer(srv.Handler())
	s.ts = ts
	t.Cleanup(func() {
		ts.Close()
		_ = srv.Close()
		engine.Stop()
	})
	return s
}

func (s *attachEditorServer) submissions() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.submitted...)
}

func attachPTYWaitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (s *attachEditorServer) waitForEditorText(t *testing.T, want string) {
	t.Helper()
	attachPTYWaitFor(t, "editor text "+want, 5*time.Second, func() bool {
		return s.editorText() == want
	})
}

// editorText reads the editor buffer on the TUI commandLoop (the loop owns
// Editor state once RunLoops is active; raw Editor.Text from another
// goroutine would race insertRune).
func (s *attachEditorServer) editorText() string {
	var got string
	s.engine.ApplySync(func() { got = s.ed.Text() })
	return got
}

// attachPTYRenderedText replays everything written to the attach PTY so far
// into a terminal emulator and returns the visible rows as plain text.
func attachPTYRenderedText(p *attachPTYProcess, cols, rows int) string {
	emu := tui.NewTermEmulator(rows, cols)
	emu.Process(p.output())
	var b strings.Builder
	for r := 0; r < rows; r++ {
		for _, cell := range emu.Cells(r) {
			b.WriteString(cell.Text)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// assertAttachUsesStandardTerminalMode checks the compiled `goa attach`
// process put its real PTY into raw mode + bracketed paste WITHOUT Kitty push
// or modifyOtherKeys (not even after the 150ms fallback window).
func assertAttachUsesStandardTerminalMode(t *testing.T, p *attachPTYProcess) {
	t.Helper()
	p.waitForOutput(t, "\x1b[?2004h", 10*time.Second)
	// Wait past the 150ms modifyOtherKeys fallback timer before asserting.
	time.Sleep(250 * time.Millisecond)
	out := p.output()
	for _, bad := range []string{"\x1b[>7u", "\x1b[>4;2m", "\x1b[?u"} {
		if strings.Contains(out, bad) {
			t.Fatalf("goa attach emitted %q on its local terminal; attach must use standard VT input mode", bad)
		}
	}
}

// TestAttachPTYBurstBackspacePasteReachEditor drives the compiled `goa attach`
// binary in a real PTY against a real server-side TUI Editor: fast >120-char
// bursts, Backspace corrections, short and multi-line pastes, and Enter submit
// all arrive exactly as they would on a local terminal.
func TestAttachPTYBurstBackspacePasteReachEditor(t *testing.T) {
	binary := attachE2EBinary(t)
	s := newAttachEditorServer(t)

	p := startAttachPTY(t, binary, s.ts.URL, 100, 30)
	defer p.cleanup(t)
	assertAttachUsesStandardTerminalMode(t, p)

	// 1. Fast burst of >120 characters in back-to-back chunks.
	burst := strings.Repeat("abcdefghij0123456789", 8) // 160 chars
	for i := 0; i < len(burst); i += 20 {
		end := i + 20
		if end > len(burst) {
			end = len(burst)
		}
		p.send(t, burst[i:end])
	}
	s.waitForEditorText(t, burst)

	// 2. Backspace corrections: delete last 3 chars, type a correction.
	p.send(t, "\x7f\x7f\x7f")
	p.send(t, "XYZ")
	wantAfterBS := burst[:len(burst)-3] + "XYZ"
	s.waitForEditorText(t, wantAfterBS)

	// 3. Short paste and multi-line paste, each assembled by StdinBuffer into
	// one non-escape event so the server editor treats them as paste.
	p.send(t, "\x1b[200~hi\x1b[201~")
	s.waitForEditorText(t, wantAfterBS+"hi")

	paste2 := "alpha beta\ngamma delta"
	p.send(t, "\x1b[200~"+paste2+"\x1b[201~")
	wantAfterPaste := wantAfterBS + "hi" + paste2
	s.waitForEditorText(t, wantAfterPaste)

	// Editor content also renders back on the attach client's actual terminal
	// screen (replay the PTY byte stream through a terminal emulator — raw ANSI
	// positioning sequences sit between cells on the wire).
	attachPTYWaitFor(t, "echoed paste on attach screen", 5*time.Second, func() bool {
		screen := attachPTYRenderedText(p, 100, 30)
		return strings.Contains(screen, "gamma delta") && strings.Contains(screen, "alpha beta")
	})

	// 4. Enter submits the exact text on the server session.
	p.send(t, "\r")
	attachPTYWaitFor(t, "submitted prompt on server", 5*time.Second, func() bool {
		sub := s.submissions()
		return len(sub) == 1 && sub[0] == wantAfterPaste
	})

	// Session still alive and detach still clean via Ctrl+].
	p.send(t, "\x1d")
	if code := p.waitExit(t, 4*time.Second); code != 0 {
		t.Fatalf("detach exit code = %d, want 0", code)
	}
	resp, err := http.Get(s.ts.URL + "/healthz")
	if err != nil {
		t.Fatalf("healthz after detach: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200", resp.StatusCode)
	}
}
