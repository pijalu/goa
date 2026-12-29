// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// stopCountingTerminal wraps a fake terminal and counts Stop invocations.
type stopCountingTerminal struct {
	*fakeTerminal
	stops atomic.Int32
}

func (m *stopCountingTerminal) Stop() { m.stops.Add(1) }

// captureStdoutDuring redirects os.Stdout to a pipe while fn runs, returning what
// was written. Callers must be non-parallel (process-global fd swap).
func captureStdoutDuring(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	orig := os.Stdout
	os.Stdout = w
	defer func() {
		os.Stdout = orig
		_ = r.Close()
		_ = w.Close()
	}()

	done := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	fn()
	_ = w.Close()
	os.Stdout = orig
	select {
	case out := <-done:
		return out
	case <-time.After(2 * time.Second):
		t.Fatal("timed out reading captured stdout")
		return ""
	}
}

func newRunningProcessTerminalForStopTest(t *testing.T, restores *atomic.Int32) *ProcessTerminal {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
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
		restore:     func() { restores.Add(1) },
		kittyPushed: true, // Stop pops Kitty once when this instance pushed it
		mokEnabled:  true, // and resets modifyOtherKeys once when it enabled it
	}
}

func runConcurrentTerminalStops(n int, stop func()) {
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			<-start
			stop()
		}()
	}
	close(start)
	wg.Wait()
}

func assertStopDoneChannelClosed(t *testing.T, ch <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatalf("%s: channel not closed", label)
	}
}

func assertProcessTerminalStoppedOnce(t *testing.T, out string, restores *atomic.Int32) {
	t.Helper()
	if got := strings.Count(out, "\x1b[<u"); got != 1 {
		t.Errorf("Kitty pop \\x1b[<u emitted %d times, want exactly 1 (output %q)", got, out)
	}
	if got := restores.Load(); got != 1 {
		t.Errorf("termios restore called %d times, want exactly 1", got)
	}
	if got := strings.Count(out, "\x1b[>4;0m"); got != 1 {
		t.Errorf("modifyOtherKeys reset \\x1b[>4;0m emitted %d times, want exactly 1 (output %q)", got, out)
	}
	if !strings.Contains(out, "\x1b[?25h") {
		t.Errorf("cursor-show \\x1b[?25h missing in stop output %q", out)
	}
}

func TestProcessTerminalStopSequentialIdempotent(t *testing.T) {
	var restores atomic.Int32
	pt := newRunningProcessTerminalForStopTest(t, &restores)

	out := captureStdoutDuring(t, func() {
		pt.Stop()
		pt.Stop()
		pt.Stop()
	})

	assertProcessTerminalStoppedOnce(t, out, &restores)
	assertStopDoneChannelClosed(t, pt.done, "ProcessTerminal.done")
}

func TestProcessTerminalStopConcurrentIdempotent(t *testing.T) {
	var restores atomic.Int32
	pt := newRunningProcessTerminalForStopTest(t, &restores)

	out := captureStdoutDuring(t, func() {
		runConcurrentTerminalStops(8, pt.Stop)
		// A sequential late Stop (e.g. main-goroutine deferred stop after
		// emergency restore already ran) must also be a no-op.
		pt.Stop()
	})

	assertProcessTerminalStoppedOnce(t, out, &restores)
	assertStopDoneChannelClosed(t, pt.done, "ProcessTerminal.done")
}

func TestProcessTerminalStopNeverStarted(t *testing.T) {
	pt := &ProcessTerminal{}
	out := captureStdoutDuring(t, func() {
		pt.Stop()
		pt.Stop()
	})
	if strings.Count(out, "\x1b[<u") != 0 {
		t.Errorf("never-started terminal should not pop Kitty stack: %q", out)
	}
}

func TestTUIStopConcurrentIdempotent(t *testing.T) {
	term := &stopCountingTerminal{fakeTerminal: &fakeTerminal{w: 80, h: 24}}
	tuiEngine := NewTUI(term)
	if err := tuiEngine.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	runConcurrentTerminalStops(8, tuiEngine.Stop)
	tuiEngine.Stop()

	assertStopDoneChannelClosed(t, tuiEngine.Stopped(), "TUI.Stopped")
	if got := term.stops.Load(); got != 1 {
		t.Errorf("terminal.Stop called %d times, want exactly 1", got)
	}
}
