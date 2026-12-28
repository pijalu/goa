//go:build darwin || linux

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

// Real-process attach lifecycle: the compiled `goa attach` binary runs under
// a genuine pseudo-terminal against an in-process `goa server` (the same ws
// plane a real server serves), driving the exact paths the user reported —
// exit crash/stuck on detach (issue 4), the caret/geometry at the first
// frame (issue 7), several simultaneous attach terminals (issue 6), and
// "detach must not stop the server" (issue 8's client-facing half).

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/pijalu/goa/internal/webui"
)

// attachE2EBinary builds the real goa binary once per test run (the go build
// cache makes the second caller pay a stat, not a compile).
var (
	attachE2EBinaryOnce sync.Once
	attachE2EBinaryPath string
	attachE2EBinaryErr  error
)

func attachE2EBinary(t *testing.T) string {
	t.Helper()
	attachE2EBinaryOnce.Do(func() {
		dir, err := os.MkdirTemp("", "goa-attach-e2e-bin")
		if err != nil {
			attachE2EBinaryErr = err
			return
		}
		path := filepath.Join(dir, "goa")
		cmd := exec.Command("go", "build", "-o", path, "../../cmd/goa")
		if out, err := cmd.CombinedOutput(); err != nil {
			attachE2EBinaryErr = fmt.Errorf("go build: %v\n%s", err, out)
			return
		}
		attachE2EBinaryPath = path
	})
	if attachE2EBinaryErr != nil {
		t.Fatalf("build goa binary: %v", attachE2EBinaryErr)
	}
	return attachE2EBinaryPath
}

// attachE2EServer starts the in-process session server an attach client
// talks to, with an engine that echoes input back onto the screen.
func attachE2EServer(t *testing.T) (*httptest.Server, *webui.VirtualTerminal) {
	t.Helper()
	vt := webui.NewVirtualTerminal(100, 30)
	srv := webui.NewServer(vt, 100, 30, webui.ServerOptions{
		SessionID: func() string { return "e2e-sess" },
	})
	vt.Start(func(s string) {
		vt.WriteString("echo:" + strings.ReplaceAll(s, "\n", "") + "\r\n")
	}, func() {})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = srv.Close()
	})
	return ts, vt
}

// attachPTYProcess is one `goa attach` process under a pty, with its output
// accumulating on a goroutine.
type attachPTYProcess struct {
	cmd     *exec.Cmd
	ptmx    *os.File
	outMu   sync.Mutex
	out     strings.Builder
	exited  chan error
	closeMu sync.Mutex
	closed  bool
}

func startAttachPTY(t *testing.T, binary, serverURL string, cols, rows int) *attachPTYProcess {
	t.Helper()
	home := t.TempDir()
	cmd := exec.Command(binary, "attach", "--server", serverURL, "--session", "e2e-sess", "--plane", "cells")
	cmd.Env = append(os.Environ(),
		"GOA_HOME="+home,
		"TERM=xterm-256color",
	)
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		t.Fatalf("pty start attach: %v", err)
	}
	p := &attachPTYProcess{cmd: cmd, ptmx: ptmx, exited: make(chan error, 1)}
	go func() {
		buf := make([]byte, 65536)
		for {
			n, err := ptmx.Read(buf)
			if n > 0 {
				p.outMu.Lock()
				p.out.Write(buf[:n])
				p.outMu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() { p.exited <- cmd.Wait() }()
	return p
}

func (p *attachPTYProcess) output() string {
	p.outMu.Lock()
	defer p.outMu.Unlock()
	return p.out.String()
}

func (p *attachPTYProcess) send(t *testing.T, s string) {
	t.Helper()
	if _, err := p.ptmx.Write([]byte(s)); err != nil {
		t.Fatalf("pty write: %v", err)
	}
}

// waitExit reaps the process, asserting it exited within the window.
func (p *attachPTYProcess) waitExit(t *testing.T, within time.Duration) int {
	t.Helper()
	select {
	case <-p.exited:
		// Reaped by the goroutine.
	case <-time.After(within):
		t.Fatalf("attach process did not exit within %s — the issue-4 exit hang", within)
	}
	p.closeMu.Lock()
	defer p.closeMu.Unlock()
	p.closed = true
	_ = p.ptmx.Close()
	return p.cmd.ProcessState.ExitCode()
}

func (p *attachPTYProcess) cleanup(t *testing.T) {
	t.Helper()
	p.closeMu.Lock()
	if p.closed {
		p.closeMu.Unlock()
		return
	}
	p.closeMu.Unlock()
	_ = p.cmd.Process.Kill()
	<-p.exited
	p.closeMu.Lock()
	p.closed = true
	_ = p.ptmx.Close()
	p.closeMu.Unlock()
}

// waitForOutput polls the pty's accumulated bytes until want shows up.
func (p *attachPTYProcess) waitForOutput(t *testing.T, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(p.output(), want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("attach output never showed %q; tail: %.400s", want, p.output())
}

// TestAttachPTYDetachExitsPromptlyAndKeepsServer is the issue 4+7+8
// lifecycle: attach renders the session under a real terminal, the first
// paint hides the caret, detach (Ctrl+]) exits 0 within seconds with the
// terminal restored — and the server it was driving is untouched.
func TestAttachPTYDetachExitsPromptlyAndKeepsServer(t *testing.T) {
	binary := attachE2EBinary(t)
	ts, vt := attachE2EServer(t)
	vt.WriteString("ATTACH-E2E-READY\r\n")

	p := startAttachPTY(t, binary, ts.URL, 100, 30)
	defer p.cleanup(t)

	p.waitForOutput(t, "ATTACH-E2E-READY", 10*time.Second)

	// Issue 7, first paint: the caret is hidden before the screen is drawn,
	// so no terminal caret floats over a server-owned screen.
	if out := p.output(); !strings.Contains(out, "\x1b[?25l") {
		t.Fatalf("first paint must hide the caret (ESC[?25l); got %.200s", out)
	}
	// The handshake geometry: the session grid must be at the pty's size —
	// announced in the URL, applied before the attach frame was composed.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cols, rows := vt.Size(); cols == 100 && rows == 30 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if cols, rows := vt.Size(); cols != 100 || rows != 30 {
		t.Fatalf("session grid = %dx%d after attach, want the pty's 100x30 (issue 7)", cols, rows)
	}

	// Keystrokes drive the session; the echo repaints both ways. A real
	// pty is raw mode, so the engine sees one Input per byte — send single
	// characters and wait for their per-character echo.
	p.send(t, "h")
	p.waitForOutput(t, "echo:h", 5*time.Second)

	// Detach: Ctrl+] must end the client promptly with exit 0 (issue 4).
	p.send(t, "\x1d")
	code := p.waitExit(t, 4*time.Second)
	if code != 0 {
		t.Fatalf("detach exit code = %d, want 0", code)
	}
	// The terminal was restored for the shell: caret shown again.
	if out := p.output(); !strings.Contains(out, "\x1b[?25h") {
		t.Fatalf("detach must restore the caret (ESC[?25h); tail: %.300s", out[len(out)-min(300, len(out)):])
	}

	// Issue 8, client-facing half: the session the client was driving is
	// untouched — health answers, and a fresh attach still sees the same
	// screen with its echo intact.
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatalf("health after detach: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health after detach = %d, want 200 — detach must not stop the server", resp.StatusCode)
	}
	if !strings.Contains(vt.Grid().Text(), "echo:h") {
		t.Fatal("session content must survive the client's detach")
	}

	p2 := startAttachPTY(t, binary, ts.URL, 100, 30)
	defer p2.cleanup(t)
	p2.waitForOutput(t, "echo:h", 10*time.Second)
	p2.send(t, "\x1d")
	if code := p2.waitExit(t, 4*time.Second); code != 0 {
		t.Fatalf("re-attach detach exit code = %d, want 0", code)
	}
}

// TestAttachPTYTwoSimultaneousClients is issue 6 with real processes: two
// attach terminals on one session both render the shared screen and both may
// drive it; detaching one leaves the other working.
func TestAttachPTYTwoSimultaneousClients(t *testing.T) {
	binary := attachE2EBinary(t)
	ts, vt := attachE2EServer(t)
	// Prime the screen before either client attaches so both must render
	// the shared grid on their first frame (the harness prints no banner).
	vt.WriteString("ATTACH-E2E-MARK\r\n")

	a := startAttachPTY(t, binary, ts.URL, 90, 26)
	defer a.cleanup(t)
	b := startAttachPTY(t, binary, ts.URL, 90, 26)
	defer b.cleanup(t)

	a.waitForOutput(t, "ATTACH-E2E-MARK", 10*time.Second)
	b.waitForOutput(t, "ATTACH-E2E-MARK", 10*time.Second)

	// Either terminal drives; the echo lands on BOTH screens. Raw-mode pty
	// dispatches one Input per byte, so send single characters.
	a.send(t, "a")
	b.waitForOutput(t, "echo:a", 5*time.Second)
	a.waitForOutput(t, "echo:a", 5*time.Second)

	// Detach a; b keeps working (the session outlives any single client).
	a.send(t, "\x1d")
	if code := a.waitExit(t, 4*time.Second); code != 0 {
		t.Fatalf("first client detach exit = %d, want 0", code)
	}
	b.send(t, "b")
	b.waitForOutput(t, "echo:b", 5*time.Second)
	b.send(t, "\x1d")
	if code := b.waitExit(t, 4*time.Second); code != 0 {
		t.Fatalf("second client detach exit = %d, want 0", code)
	}
}
