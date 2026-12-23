// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

//go:build darwin

package tui

import (
	"bytes"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// ptyOutputCapture collects raw master-side PTY bytes safely across goroutines.
type ptyOutputCapture struct {
	mu  sync.Mutex
	buf bytes.Buffer
	nfy chan struct{}
}

func (c *ptyOutputCapture) append(p []byte) {
	c.mu.Lock()
	c.buf.Write(p)
	c.mu.Unlock()
	select {
	case c.nfy <- struct{}{}:
	default:
	}
}

func (c *ptyOutputCapture) snapshot() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

func (c *ptyOutputCapture) waitFor(t *testing.T, pred func(s string) bool, what string) string {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		s := c.snapshot()
		if pred(s) {
			return s
		}
		select {
		case <-c.nfy:
		case <-timer.C:
			t.Fatalf("timed out waiting for %s (tail %q)", what, lastNBytes(s, 300))
		}
	}
}

func lastNBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// keyRecordingProcessTerminal records raw input strings emitted by ProcessTerminal's
// read loop (protocol responses consumed internally never appear here).
type keyRecordingProcessTerminal struct {
	*ProcessTerminal
	mu   sync.Mutex
	keys []string
	nfy  chan struct{}
}

func (m *keyRecordingProcessTerminal) Start(onInput func(string), onResize func()) {
	m.ProcessTerminal.Start(func(data string) {
		m.mu.Lock()
		m.keys = append(m.keys, data)
		m.mu.Unlock()
		select {
		case m.nfy <- struct{}{}:
		default:
		}
		onInput(data)
	}, onResize)
}

func (m *keyRecordingProcessTerminal) hasKey(k string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, got := range m.keys {
		if got == k {
			return true
		}
	}
	return false
}

// TestCleanShellAfterTUIExitRealPTY exercises real ProcessTerminal + TUI
// lifecycle on a real PTY (Kitty query/push, Kitty Esc press + release), then a
// clean Stop() and a real interactive /bin/sh session on the SAME PTY, proving:
//   - Kitty pop \x1b[<u is emitted exactly once on normal exit;
//   - termios cooked mode (ECHO + ICANON) is restored;
//   - shell echo of `echo SHELL_CLEAN_CHECK` produces clean output with no
//     ;1:3u CSI-u release fragments;
//   - TermEmulator replay of the raw PTY byte stream shows the clean shell line.
func TestCleanShellAfterTUIExitRealPTY(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}
	t.Cleanup(func() { _ = master.Close(); _ = slave.Close() })
	if err := pty.Setsize(master, &pty.Winsize{Rows: 45, Cols: 153}); err != nil {
		t.Fatalf("pty.Setsize: %v", err)
	}

	capBuf := ptyCleanStartCapture(t, master)
	h := ptyCleanStartTUI(t, slave)
	ptyCleanDriveEsc(t, master, h)

	beforeStop := len(capBuf.snapshot())
	h.stop() // clean TUI.Stop → ProcessTerminal.Stop (once) + restore stdio
	stopBytes := capBuf.snapshot()[beforeStop:]
	if got := bytes.Count([]byte(stopBytes), []byte("\x1b[<u")); got != 1 {
		t.Errorf("Kitty pop \\x1b[<u count on clean exit = %d, want 1 (bytes %q)", got, stopBytes)
	}
	assertCookedTermiosRestored(t, slave)
	ptyCleanRunShellEcho(t, slave, capBuf)
}

type ptyCleanHarness struct {
	engine  *TUI
	pt      *ProcessTerminal
	recTerm *keyRecordingProcessTerminal
	escapes *atomic.Int32
	stop    func()
}

func ptyCleanStartCapture(t *testing.T, master *os.File) *ptyOutputCapture {
	t.Helper()
	capBuf := &ptyOutputCapture{nfy: make(chan struct{}, 64)}
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		ptyCleanPumpMaster(master, capBuf)
	}()
	t.Cleanup(func() {
		_ = master.Close()
		ptyCleanAwaitReader(readerDone)
	})
	return capBuf
}

func ptyCleanPumpMaster(master *os.File, capBuf *ptyOutputCapture) {
	b := make([]byte, 4096)
	for {
		n, rerr := master.Read(b)
		if n > 0 {
			capBuf.append(b[:n])
		}
		if rerr != nil {
			return
		}
	}
}

func ptyCleanAwaitReader(readerDone <-chan struct{}) {
	select {
	case <-readerDone:
	case <-time.After(time.Second):
	}
}

func ptyCleanStartTUI(t *testing.T, slave *os.File) *ptyCleanHarness {
	t.Helper()
	origStdin, origStdout := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = slave, slave
	restoreStd := func() { os.Stdin, os.Stdout = origStdin, origStdout }

	pt := NewProcessTerminal()
	recTerm := &keyRecordingProcessTerminal{ProcessTerminal: pt, nfy: make(chan struct{}, 64)}
	engine := NewTUI(recTerm)
	ed := NewEditor()
	ed.SetTUI(engine)
	engine.AddChild(ed)
	engine.SetFocus(ed)
	escapes := &atomic.Int32{}
	ed.OnEscape = func() { escapes.Add(1) }
	if err := engine.Start(); err != nil {
		restoreStd()
		t.Fatalf("engine.Start: %v", err)
	}
	stopOnce := sync.Once{}
	h := &ptyCleanHarness{engine: engine, pt: pt, recTerm: recTerm, escapes: escapes}
	h.stop = func() {
		stopOnce.Do(func() {
			engine.Stop()
			restoreStd()
		})
	}
	t.Cleanup(h.stop)
	return h
}

func ptyCleanDriveEsc(t *testing.T, master *os.File, h *ptyCleanHarness) {
	t.Helper()
	// Answer Kitty query ESC[?u with flags 7 so Kitty protocol activates.
	if _, err := master.WriteString("\x1b[?7u"); err != nil {
		t.Fatalf("write Kitty reply: %v", err)
	}
	waitUntilPtyCondition(t, func() bool { return !h.pt.protoPending.Load() }, "Kitty negotiation response handled")
	h.engine.RenderNow()

	// Feed Kitty Esc press + release + sentinel "z" byte; readLoop is FIFO, so
	// seeing "z" guarantees both press and release already reached handleKey.
	if _, err := master.WriteString("\x1b[27u\x1b[27;1:3uz"); err != nil {
		t.Fatalf("write Kitty Esc bytes: %v", err)
	}
	waitUntilPtyCondition(t, func() bool { return h.recTerm.hasKey("z") }, "sentinel key after Kitty Esc press/release")
	if got := h.escapes.Load(); got != 1 {
		t.Fatalf("OnEscape count = %d after Kitty press+release, want exactly 1", got)
	}
}

func ptyCleanRunShellEcho(t *testing.T, slave *os.File, capBuf *ptyOutputCapture) {
	t.Helper()
	// Run `echo SHELL_CLEAN_CHECK` via real /bin/sh on the SAME restored PTY.
	// (In production goa exits after Stop so its read goroutine is gone with
	// the process; cross-process shell input echo is covered by real-PTY E2E.)
	shCmd := exec.Command("/bin/sh", "-c", "echo SHELL_CLEAN_CHECK; exit 0")
	shCmd.Stdin, shCmd.Stdout, shCmd.Stderr = slave, slave, slave
	shCmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "TERM=xterm-256color")
	if err := shCmd.Start(); err != nil {
		t.Fatalf("start /bin/sh: %v", err)
	}
	shDone := make(chan error, 1)
	go func() { shDone <- shCmd.Wait() }()
	t.Cleanup(func() { ptyCleanKillCmd(shCmd) })

	beforeShell := len(capBuf.snapshot())
	ptyCleanWaitShellExit(t, shCmd, shDone)

	all := capBuf.waitFor(t, func(s string) bool {
		return bytes.Contains([]byte(s[beforeShell:]), []byte("SHELL_CLEAN_CHECK"))
	}, "shell SHELL_CLEAN_CHECK output")
	shellOut := all[beforeShell:]
	if ptyCleanContainsAny(shellOut, ";1:3u", "27;1") {
		t.Fatalf("shell output leaked Kitty release fragments: %q", shellOut)
	}
	ptyCleanAssertScreen(t, all)
}

func ptyCleanKillCmd(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func ptyCleanWaitShellExit(t *testing.T, cmd *exec.Cmd, shDone <-chan error) {
	t.Helper()
	select {
	case werr := <-shDone:
		if werr != nil {
			t.Fatalf("/bin/sh exited with error: %v", werr)
		}
	case <-time.After(2 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("/bin/sh did not exit cleanly within 2s on restored PTY")
	}
}

func ptyCleanContainsAny(s string, needles ...string) bool {
	for _, n := range needles {
		if bytes.Contains([]byte(s), []byte(n)) {
			return true
		}
	}
	return false
}

func ptyCleanAssertScreen(t *testing.T, all string) {
	t.Helper()
	emu := NewTermEmulator(45, 153)
	emu.Process(all)
	foundClean := false
	for r := 0; r < 45; r++ {
		row := emu.Visible(r)
		if bytes.Contains([]byte(row), []byte("SHELL_CLEAN_CHECK")) {
			foundClean = true
		}
		if ptyCleanContainsAny(row, ";1:3u", "panic:") {
			t.Errorf("TermEmulator row %d contains leaked fragment/panic: %q", r, row)
		}
	}
	if !foundClean {
		t.Error("TermEmulator visible screen does not show clean SHELL_CLEAN_CHECK line")
	}
}

func assertCookedTermiosRestored(t *testing.T, f *os.File) {
	t.Helper()
	tio, err := unix.IoctlGetTermios(int(f.Fd()), unix.TIOCGETA)
	if err != nil {
		t.Fatalf("TIOCGETA: %v", err)
	}
	if tio.Lflag&syscall.ECHO == 0 || tio.Lflag&syscall.ICANON == 0 {
		t.Fatalf("termios not restored to cooked mode after Stop: lflag=%#x (ECHO and ICANON required)", tio.Lflag)
	}
}

func waitUntilPtyCondition(t *testing.T, cond func() bool, what string) {
	t.Helper()
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for !cond() {
		select {
		case <-timer.C:
			t.Fatalf("timed out waiting for %s", what)
		default:
			runtime.Gosched()
		}
	}
}
