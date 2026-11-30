// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"errors"
	"strings"
	"testing"
)

func stubProbes(t *testing.T, probes ...sizeProbe) {
	t.Helper()
	saved := sizeProbes
	sizeProbes = func() []sizeProbe { return probes }
	t.Cleanup(func() { sizeProbes = saved })
}

// TestPlatformSize_SkipsFailingSource is the Windows console case: the stdin
// handle cannot answer GetConsoleScreenBufferInfo ("the handle is invalid") and
// a screen-buffer source must be used instead. The old code asked stdin only, so
// every size read degraded to 80x24 and the TUI never followed the window.
func TestPlatformSize_SkipsFailingSource(t *testing.T) {
	stubProbes(t,
		sizeProbe{"stdin-console", func() (int, int, error) {
			return 0, 0, errors.New("the handle is invalid")
		}},
		sizeProbe{"conout-screen-buffer", func() (int, int, error) { return 120, 30, nil }},
	)
	w, h, err := platformSize()
	if err != nil {
		t.Fatalf("platformSize() error = %v, want the second source to answer", err)
	}
	if w != 120 || h != 30 {
		t.Fatalf("platformSize() = %dx%d, want 120x30", w, h)
	}
}

// TestPlatformSize_SkipsImplausibleSource: a degenerate read (0x0 from a failed
// API or a mid-resize window) must not be accepted — the next source answers.
func TestPlatformSize_SkipsImplausibleSource(t *testing.T) {
	stubProbes(t,
		sizeProbe{"degenerate", func() (int, int, error) { return 0, 0, nil }},
		sizeProbe{"tiny", func() (int, int, error) { return 5, 2, nil }},
		sizeProbe{"good", func() (int, int, error) { return 100, 40, nil }},
	)
	w, h, err := platformSize()
	if err != nil {
		t.Fatalf("platformSize() error = %v", err)
	}
	if w != 100 || h != 40 {
		t.Fatalf("platformSize() = %dx%d, want 100x40", w, h)
	}
}

// TestPlatformSize_ReportsEveryFailure keeps the diagnostic value: the returned
// error must name each source and its reason instead of one generic message.
func TestPlatformSize_ReportsEveryFailure(t *testing.T) {
	stubProbes(t,
		sizeProbe{"first", func() (int, int, error) { return 0, 0, errors.New("boom-a") }},
		sizeProbe{"second", func() (int, int, error) { return 0, 0, errors.New("boom-b") }},
	)
	_, _, err := platformSize()
	if err == nil {
		t.Fatal("platformSize() error = nil, want failure")
	}
	for _, want := range []string{"first", "boom-a", "second", "boom-b"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

// TestPlatformSize_NoSources covers the (impossible in production, possible in a
// mis-built binary) empty source list.
func TestPlatformSize_NoSources(t *testing.T) {
	stubProbes(t)
	if _, _, err := platformSize(); !errors.Is(err, errNoSizeSource) {
		t.Fatalf("platformSize() error = %v, want errNoSizeSource", err)
	}
}

// TestPlatformSizeProbes_NonEmpty guards that every platform wires at least one
// source: an empty list would silently pin the UI to 80x24.
func TestPlatformSizeProbes_NonEmpty(t *testing.T) {
	probes := platformSizeProbes()
	if len(probes) == 0 {
		t.Fatal("platformSizeProbes() is empty")
	}
	for _, p := range probes {
		if p.name == "" || p.fn == nil {
			t.Errorf("malformed probe %+v", p)
		}
	}
}

// TestProcessTerminalSize_UsesPlatformProbes pins that Terminal.Size — the size
// every layout decision reads — goes through the platform probes rather than a
// hardcoded fd (the fd was stdin, which cannot report a size on Windows).
func TestProcessTerminalSize_UsesPlatformProbes(t *testing.T) {
	stubProbes(t,
		sizeProbe{"stub", func() (int, int, error) { return 77, 33, nil }},
	)
	term := &ProcessTerminal{}
	w, h := term.Size()
	if w != 77 || h != 33 {
		t.Fatalf("ProcessTerminal.Size() = %dx%d, want 77x33", w, h)
	}
}

// TestConsoleSize_UsesPlatformProbes mirrors the above for the resize-watcher
// path: it must see the same numbers as the layout, otherwise the watcher never
// observes a change and no repaint is ever requested.
func TestConsoleSize_UsesPlatformProbes(t *testing.T) {
	stubProbes(t,
		sizeProbe{"stub", func() (int, int, error) { return 91, 27, nil }},
	)
	if w, h := consoleSize(); w != 91 || h != 27 {
		t.Fatalf("consoleSize() = %dx%d, want 91x27", w, h)
	}
	if w, h := consoleSizeFunc(); w != 91 || h != 27 {
		t.Fatalf("consoleSizeFunc() = %dx%d, want 91x27", w, h)
	}
}

// TestConsoleSize_FallsBackTo80x24 keeps the documented degradation when every
// source fails.
func TestConsoleSize_FallsBackTo80x24(t *testing.T) {
	stubProbes(t,
		sizeProbe{"fails", func() (int, int, error) { return 0, 0, errors.New("nope") }},
	)
	if w, h := consoleSize(); w != 80 || h != 24 {
		t.Fatalf("consoleSize() = %dx%d, want 80x24", w, h)
	}
}
