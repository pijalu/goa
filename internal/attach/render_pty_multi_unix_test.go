//go:build darwin || linux

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package attach

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/pijalu/goa/internal/webui"
	"github.com/pijalu/goa/tui"
)

// realPTYSession is one attached `goa attach` client writing into a real PTY
// whose master is decoded by a real TermEmulator with scrollback retention.
type realPTYSession struct {
	master   *os.File
	slave    *os.File
	term     *e2eTerminal
	emu      *tui.TermEmulator
	mu       sync.Mutex
	raw      string
	cancel   context.CancelFunc
	done     chan error
	label    string
	stopOnce sync.Once
}

func startRealPTYAttach(t *testing.T, serverURL, session string, cols, rows int, label string) *realPTYSession {
	t.Helper()
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatalf("open PTY: %v", err)
	}
	if err := pty.Setsize(master, &pty.Winsize{Rows: uint16(rows), Cols: uint16(cols)}); err != nil {
		master.Close()
		slave.Close()
		t.Fatalf("set PTY size: %v", err)
	}
	emu := tui.NewTermEmulator(rows, cols)
	emu.SetScrollbackStorage(true)
	term := newE2ETerminal(slave, cols, rows)
	s := &realPTYSession{master: master, slave: slave, term: term, emu: emu, label: label}

	go func() {
		buf := make([]byte, 8192)
		for {
			n, err := master.Read(buf)
			if n > 0 {
				s.mu.Lock()
				s.emu.Process(string(buf[:n]))
				s.raw += string(buf[:n])
				s.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.done = make(chan error, 1)
	go func() {
		s.done <- Run(ctx, Options{
			Server:         serverURL,
			Session:        session,
			Plane:          "cells",
			ReconnectDelay: 20 * time.Millisecond,
		}, term)
	}()

	t.Cleanup(func() { s.stop(t) })
	return s
}

// stop cancels the attach client, joins Run once and closes the PTY ends.
// Safe to call explicitly and again from t.Cleanup (idempotent).
func (s *realPTYSession) stop(t *testing.T) {
	t.Helper()
	s.stopOnce.Do(func() {
		s.cancel()
		select {
		case err := <-s.done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("%s Run returned %v on cancel", s.label, err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s attach client did not exit after cancel", s.label)
		}
		_ = s.master.Close()
		_ = s.slave.Close()
	})
}

func (s *realPTYSession) resizePTY(t *testing.T, cols, rows int) {
	t.Helper()
	if err := pty.Setsize(s.master, &pty.Winsize{Rows: uint16(rows), Cols: uint16(cols)}); err != nil {
		t.Fatalf("resize PTY: %v", err)
	}
	s.mu.Lock()
	s.emu.Resize(cols, rows)
	s.mu.Unlock()
	s.term.setSize(cols, rows)
	s.term.fireResize()
}

func settlePTYClients(t *testing.T, grid *webui.CellGrid, phase string, sessions ...*realPTYSession) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	matches := 0
	for time.Now().Before(deadline) {
		if allPTYAgree(grid, sessions...) {
			matches++
			if matches >= 3 {
				return
			}
		} else {
			matches = 0
		}
		time.Sleep(15 * time.Millisecond)
	}
	for _, s := range sessions {
		s.mu.Lock()
		ok := e2eScreensAgree(s.emu, grid)
		dump := ""
		if !ok {
			dump = e2eDump(s.emu, grid) + "\nRAW TAIL: " + tailOf(s.raw, 2500)
		}
		s.mu.Unlock()
		if !ok {
			t.Errorf("phase %q: %s screen/scrollback differs from server grid:\n%s", phase, s.label, dump)
		}
	}
	t.Fatalf("phase %q did not converge (see per-session diff above)", phase)
}

func allPTYAgree(grid *webui.CellGrid, sessions ...*realPTYSession) bool {
	for _, s := range sessions {
		s.mu.Lock()
		ok := e2eScreensAgree(s.emu, grid)
		s.mu.Unlock()
		if !ok {
			return false
		}
	}
	return true
}

// TestAttachPTYMultiClientBurstParity runs real `goa attach` clients over real
// PTYs attached to one real server session while the server streams styled,
// scrolling and wiping bursts, with new clients attaching mid-burst.
func TestAttachPTYMultiClientBurstParity(t *testing.T) {
	const cols, rows = 40, 8
	vt := webui.NewVirtualTerminal(cols, rows)
	srv := webui.NewServer(vt, cols, rows, webui.ServerOptions{
		Plane:     webui.PlaneCells,
		SessionID: func() string { return "sess-pty-multi" },
	})
	ts := httptest.NewServer(srv.Handler())
	// Registered before any client cleanups so LIFO cancels and joins every
	// attach client BEFORE closing the HTTP server (no reconnect noise).
	t.Cleanup(func() {
		_ = srv.Close()
		ts.Close()
	})

	a := startRealPTYAttach(t, ts.URL, "sess-pty-multi", cols, rows, "client-A")
	settlePTYClients(t, vt.Grid(), "initial attach A", a)

	// Phase 1: burst scrolling styled output while B attaches mid-burst.
	runServerBurst(vt, 50, "burst1") // warm burst
	burstStop := make(chan struct{})
	burstDone := make(chan struct{})
	go func() {
		defer close(burstDone)
		i := 0
		for {
			select {
			case <-burstStop:
				return
			default:
			}
			i++
			vt.WriteString(fmt.Sprintf("\x1b[%d;1H\x1b[32mlive-burst-%04d\x1b[0m %s\n", rows, i, tuiCursorPad(i)))
			time.Sleep(2 * time.Millisecond)
		}
	}()

	b := startRealPTYAttach(t, ts.URL, "sess-pty-multi", cols, rows, "client-B")
	waitForPTYProgress(t, "B receives snapshot mid-burst and A keeps receiving frames", a, b)
	close(burstStop)
	<-burstDone
	settlePTYClients(t, vt.Grid(), "A and B after burst 1", a, b)

	// Second burst wave with short-lived clients joining and leaving mid-stream:
	// existing long-lived clients A and B must remain exact throughout.
	burstStop2 := make(chan struct{})
	burstDone2 := make(chan struct{})
	go func() {
		defer close(burstDone2)
		i := 0
		for {
			select {
			case <-burstStop2:
				return
			default:
			}
			i++
			vt.WriteString(fmt.Sprintf("\x1b[%d;1H\x1b[35mwave2-%04d\x1b[0m\n", rows, i))
			time.Sleep(time.Millisecond)
		}
	}()
	for k := 0; k < 3; k++ {
		detacher := startRealPTYAttach(t, ts.URL, "sess-pty-multi", cols, rows, fmt.Sprintf("transient-%d", k))
		waitForPTYProgress(t, "transient client painted during burst", detacher)
		detacher.stop(t)
	}
	close(burstStop2)
	<-burstDone2
	settlePTYClients(t, vt.Grid(), "long-lived A and B after mid-burst join/leave wave", a, b)

	// Phase 2: leave unshipped deltas + transcript replacePending on the grid,
	// then attach C at the same geometry and verify A/B are not disturbed and
	// all three converge identically.
	vt.Grid().Process("\x1b[3J")
	vt.Grid().Process("\x1b[1;1Hunshipped-alpha\r\nunshipped-beta")
	vt.Grid().Process(fmt.Sprintf("\x1b[%d;1Hpush-unshipped-1\npush-unshipped-2\n", rows))
	c := startRealPTYAttach(t, ts.URL, "sess-pty-multi", cols, rows, "client-C")
	vt.WriteString("\x1b[1;1Hpost-C-header\r\nvisible-tail")
	settlePTYClients(t, vt.Grid(), "C attached over unshipped replacePending", a, b, c)

	// Phase 3: transcript wipe (3J) bursts and resizes down/up on all clients.
	vt.WriteString("\x1b[3J\x1b[2J\x1b[H\x1b[1;1H\x1b[1mre-emitted header\x1b[0m\r\nrow-two\r\nrow-three")
	for i := 0; i < 20; i++ {
		vt.WriteString(fmt.Sprintf("reemit-line-%02d\n", i))
	}
	settlePTYClients(t, vt.Grid(), "3J transcript replacement burst", a, b, c)

	for _, s := range []*realPTYSession{a, b, c} {
		s.resizePTY(t, 30, 6)
	}
	vt.WriteString("\x1b[6;1Hresized-30x6 line A\nline B\nline C\n")
	settlePTYClients(t, vt.Grid(), "resize down all to 30x6", a, b, c)

	for _, s := range []*realPTYSession{a, b, c} {
		s.resizePTY(t, cols, rows)
	}
	vt.WriteString("\x1b[8;1Hback-40x8\nmore-a\nmore-b\n")
	settlePTYClients(t, vt.Grid(), "resize up all to 40x8", a, b, c)
}

func tuiCursorPad(i int) string {
	return fmt.Sprintf("pad-%d", i%17)
}

func runServerBurst(vt *webui.VirtualTerminal, n int, tag string) {
	for i := 0; i < n; i++ {
		vt.WriteString(fmt.Sprintf("\x1b[8;1H%s-%03d\r\n", tag, i))
	}
}

func waitForPTYProgress(t *testing.T, what string, sessions ...*realPTYSession) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ok := true
		for _, s := range sessions {
			s.mu.Lock()
			n := len(s.raw)
			s.mu.Unlock()
			if n < 200 {
				ok = false
			}
		}
		if ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
