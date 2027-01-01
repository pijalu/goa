//go:build darwin || linux

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
)

type attachTermProbe struct {
	mu    sync.Mutex
	keys  []string
	out   strings.Builder
	nfy   chan struct{}
	done  chan struct{}
	close sync.Once
}

func newAttachTermProbe(master *os.File) *attachTermProbe {
	p := &attachTermProbe{nfy: make(chan struct{}, 64), done: make(chan struct{})}
	go func() {
		defer close(p.done)
		buf := make([]byte, 8192)
		for {
			n, err := master.Read(buf)
			if n > 0 {
				p.mu.Lock()
				p.out.Write(buf[:n])
				p.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	return p
}

func (p *attachTermProbe) input(s string) {
	p.mu.Lock()
	p.keys = append(p.keys, s)
	p.mu.Unlock()
	select {
	case p.nfy <- struct{}{}:
	default:
	}
}

func (p *attachTermProbe) snapshot() (string, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.out.String(), append([]string(nil), p.keys...)
}

func (p *attachTermProbe) waitForOut(t *testing.T, pred func(string) bool, what string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		s := p.out.String()
		p.mu.Unlock()
		if pred(s) {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	out, _ := p.snapshot()
	t.Fatalf("timed out waiting for %s; captured tail %q", what, out[max(0, len(out)-500):])
	return ""
}

func (p *attachTermProbe) waitForKeys(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, keys := p.snapshot()
		if len(keys) >= n {
			return keys
		}
		select {
		case <-p.nfy:
		case <-time.After(20 * time.Millisecond):
		}
	}
	_, keys := p.snapshot()
	t.Fatalf("timed out waiting for %d key events; got %q", n, keys)
	return nil
}

func (p *attachTermProbe) stopAndJoin(master *os.File) {
	p.close.Do(func() { _ = master.Close() })
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
	}
}

// runProcessTerminalOnPTY runs fn with os.Stdin/os.Stdout pointed at a fresh PTY
// slave and returns the master plus a live byte capture of terminal output.
func runProcessTerminalOnPTY(t *testing.T, makeTerm func() *ProcessTerminal, fn func(pt *ProcessTerminal, master *os.File, probe *attachTermProbe)) {
	t.Helper()
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}
	if err := pty.Setsize(master, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		t.Fatalf("pty.Setsize: %v", err)
	}
	origStdin, origStdout := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = slave, slave
	probe := newAttachTermProbe(master)
	defer func() {
		os.Stdin, os.Stdout = origStdin, origStdout
		probe.stopAndJoin(master)
		_ = slave.Close()
	}()

	pt := makeTerm()
	pt.Start(probe.input, func() {})
	defer pt.Stop()

	fn(pt, master, probe)
}

// TestProcessTerminalAttachModeAvoidsKittyAndModifyOtherKeys pins the clean
// attach keyboard mode: raw mode + bracketed paste only, never Kitty push and
// never modifyOtherKeys (neither immediately nor from the 150ms fallback
// timer), no Kitty pop on Stop, and standard VT key bytes / assembled pastes.
func TestProcessTerminalAttachModeAvoidsKittyAndModifyOtherKeys(t *testing.T) {
	runProcessTerminalOnPTY(t, NewProcessTerminalAttach, func(pt *ProcessTerminal, master *os.File, probe *attachTermProbe) {
		// Wait past the 150ms modifyOtherKeys fallback window before sending
		// the marker byte, so a scheduled fallback cannot fire late and slip
		// in after our assertions.
		probe.waitForOut(t, func(s string) bool { return strings.Contains(s, "\x1b[?2004h") }, "bracketed paste enable")
		time.Sleep(220 * time.Millisecond)
		writePTYBytes(t, master, "m")
		probe.waitForKeys(t, 1)
		out, _ := probe.snapshot()
		assertNoAttachKeyboardProtocols(t, out)
		driveAttachStandardEvents(t, master, probe)
		assertAttachTerminalStopRestoresModes(t, pt, probe)
	})
}

func writePTYBytes(t *testing.T, master *os.File, s string) {
	t.Helper()
	if _, err := master.Write([]byte(s)); err != nil {
		t.Fatalf("pty write %q: %v", s, err)
	}
}

func assertNoAttachKeyboardProtocols(t *testing.T, out string) {
	t.Helper()
	for _, bad := range []string{"\x1b[>7u", "\x1b[>4;2m", "\x1b[?u", "\x1b[>4;"} {
		if strings.Contains(out, bad) {
			t.Fatalf("attach mode emitted keyboard protocol sequence %q: %q", bad, out)
		}
	}
	if !strings.Contains(out, "\x1b[?2004h") {
		t.Fatalf("attach mode did not enable bracketed paste: %q", out)
	}
}

func driveAttachStandardEvents(t *testing.T, master *os.File, probe *attachTermProbe) {
	t.Helper()
	// Standard keys, control byte, UTF-8 rune, and bracketed paste (written in
	// fragments so assembly across reads is exercised too). The 0x03 arriving
	// as a byte rather than SIGINT also proves raw mode cleared ISIG.
	for _, chunk := range []string{"a\r", "\x7f", "\x1b[", "A\x03", "é", "\x1b[200~line one\n", "line two\x1b[201~"} {
		writePTYBytes(t, master, chunk)
	}
	want := []string{"m", "a", "\r", "\x7f", "\x1b[A", "\x03", "é", "line one\nline two"}
	if keys := probe.waitForKeys(t, len(want)); !reflect.DeepEqual(keys, want) {
		t.Fatalf("attach mode events = %q, want %q", keys, want)
	}
}

func assertAttachTerminalStopRestoresModes(t *testing.T, pt *ProcessTerminal, probe *attachTermProbe) {
	t.Helper()
	outBeforeStop, _ := probe.snapshot()
	pt.Stop()
	// The probe's reader goroutine drains the PTY master asynchronously; an
	// immediate snapshot can race the final restore writes on a loaded runner
	// (seen in CI). Wait for the last emitted sequence before slicing.
	outAfter := probe.waitForOut(t, func(s string) bool {
		return strings.Contains(s, "\x1b[?2004l") && strings.Contains(s, "\x1b[?25h") && strings.Contains(s, "\x1b[?7h")
	}, "attach Stop restore sequences (2004l, 25h, 7h)")
	stopBytes := outAfter[len(outBeforeStop):]
	for _, bad := range []string{"\x1b[<u", "\x1b[>4;", "\x1b[>7u"} {
		if strings.Contains(stopBytes, bad) {
			t.Errorf("attach mode Stop emitted %q: %q", bad, stopBytes)
		}
	}
	for _, wantSeq := range []string{"\x1b[?2004l", "\x1b[?25h", "\x1b[?7h"} {
		if !strings.Contains(stopBytes, wantSeq) {
			t.Errorf("attach mode Stop missing %q: %q", wantSeq, stopBytes)
		}
	}
}

// TestProcessTerminalDefaultModeKeepsKittyNegotiation guards the local TUI
// default: plain NewProcessTerminal still queries/pushes Kitty and still falls
// back to modifyOtherKeys when the terminal does not answer the Kitty query.
func TestProcessTerminalDefaultModeKeepsKittyNegotiation(t *testing.T) {
	runProcessTerminalOnPTY(t, NewProcessTerminal, func(pt *ProcessTerminal, master *os.File, probe *attachTermProbe) {
		probe.waitForOut(t, func(s string) bool {
			return strings.Contains(s, "\x1b[>7u") && strings.Contains(s, "\x1b[?2004h")
		}, "default Kitty push and bracketed paste")
		probe.waitForOut(t, func(s string) bool {
			return strings.Contains(s, "\x1b[>4;2m")
		}, "default modifyOtherKeys fallback after 150ms")

		outBeforeStop, _ := probe.snapshot()
		pt.Stop()
		// Same reader-lag race as the attach assertions: wait for the pop
		// sequences Stop emits before slicing the capture.
		outAfter := probe.waitForOut(t, func(s string) bool {
			return strings.Contains(s, "\x1b[<u") && strings.Contains(s, "\x1b[>4;0m")
		}, "default Stop pop sequences (<u, >4;0m)")
		stopBytes := outAfter[len(outBeforeStop):]
		if !strings.Contains(stopBytes, "\x1b[<u") || !strings.Contains(stopBytes, "\x1b[>4;0m") {
			t.Fatalf("default Stop must pop Kitty and reset modifyOtherKeys after enabling them; got %q", stopBytes)
		}
	})
}
