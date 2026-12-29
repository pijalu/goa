//go:build darwin || linux

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

// Terminal.Start(onInput, onResize) contract promises onResize fires when the
// terminal size changes. Local TUI worked around this via TUI.listenResize,
// but `goa attach` is a plain Client and relies on ProcessTerminal invoking
// onResize on SIGWINCH so it can forward resize geometry to the server.
func TestProcessTerminalFiresOnResizeOnSIGWINCH(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}
	defer master.Close()
	defer slave.Close()
	if err := pty.Setsize(master, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		t.Fatalf("pty.Setsize initial: %v", err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestProcessTerminalResizeCallbackHelper")
	cmd.Env = append(os.Environ(), "GOA_RESIZE_CB_HELPER=1")
	cmd.Stdin = slave
	cmd.Stdout = slave
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatalf("stderr pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()

	lines := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()

	waitForHelperReady(t, lines)
	// Allow the resizeEvents SIGWINCH watcher goroutine to register signal.Notify.
	time.Sleep(100 * time.Millisecond)
	ptyResizes := map[[2]int]bool{}
	pid := cmd.Process.Pid

	triggerPTYResize(master, pid, 97, 31)
	collectResizeSignals(lines, 800*time.Millisecond, ptyResizes)

	triggerPTYResize(master, pid, 110, 36)
	collectResizeSignals(lines, 800*time.Millisecond, ptyResizes)

	if !ptyResizes[[2]int{97, 31}] || !ptyResizes[[2]int{110, 36}] {
		t.Fatalf("ProcessTerminal onResize did not report new PTY sizes (got %v, want 97x31 and 110x36)", ptyResizes)
	}
}

func triggerPTYResize(master *os.File, pid int, cols, rows int) {
	_ = pty.Setsize(master, &pty.Winsize{Rows: uint16(rows), Cols: uint16(cols)})
	_ = syscall.Kill(pid, syscall.SIGWINCH)
}

func waitForHelperReady(t *testing.T, lines <-chan string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatal("helper exited before signalling READY")
			}
			if l == "READY" {
				return
			}
		case <-deadline:
			t.Fatal("helper never became READY")
		}
	}
}

func collectResizeSignals(lines <-chan string, window time.Duration, out map[[2]int]bool) {
	timer := time.NewTimer(window)
	defer timer.Stop()
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				return
			}
			var c, r int
			n, _ := fmt.Sscanf(l, "RESIZE:%dx%d", &c, &r)
			if strings.HasPrefix(l, "RESIZE:") && n == 2 {
				out[[2]int{c, r}] = true
			}
		case <-timer.C:
			return
		}
	}
}

// TestProcessTerminalResizeCallbackHelper is the subprocess body for
// TestProcessTerminalFiresOnResizeOnSIGWINCH; skipped in normal runs.
func TestProcessTerminalResizeCallbackHelper(t *testing.T) {
	if os.Getenv("GOA_RESIZE_CB_HELPER") != "1" {
		t.Skip("helper process only")
	}
	pt := NewProcessTerminalAttach()
	resizes := make(chan string, 32)
	pt.Start(func(string) {}, func() {
		c, r := pt.Size()
		select {
		case resizes <- fmt.Sprintf("RESIZE:%dx%d", c, r):
		default:
		}
	})
	_, _ = os.Stderr.WriteString("READY\n")

	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case s := <-resizes:
			_, _ = os.Stderr.WriteString(s + "\n")
		case <-timer.C:
			pt.Stop()
			os.Exit(0)
		}
	}
}
