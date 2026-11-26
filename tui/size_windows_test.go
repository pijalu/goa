//go:build windows

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// TestPlatformSizeProbes_ScreenBufferFirst pins the ordering invariant: the
// Windows sources must start with the CONOUT$ screen buffer, because the stdin
// handle cannot answer GetConsoleScreenBufferInfo. Reordering stdin back to the
// front reintroduces the "TUI stuck at 80x24, never follows the window" bug.
func TestPlatformSizeProbes_ScreenBufferFirst(t *testing.T) {
	probes := platformSizeProbes()
	if len(probes) == 0 {
		t.Fatal("platformSizeProbes() is empty")
	}
	if !strings.Contains(probes[0].name, "conout") {
		t.Fatalf("first probe is %q, want the CONOUT$ screen-buffer source", probes[0].name)
	}
}

// TestProcessTerminalSize_MatchesConsoleWindow is the live regression test for
// the reported symptom: on a machine with a console, Size() must report the
// console's visible window, not the 80x24 default. Skipped where no console is
// reachable (CI, detached sessions).
func TestProcessTerminalSize_MatchesConsoleWindow(t *testing.T) {
	h, err := consoleOutputHandle()
	if err != nil {
		t.Skipf("no console screen buffer available: %v", err)
	}
	var info windows.ConsoleScreenBufferInfo
	if err := windows.GetConsoleScreenBufferInfo(h, &info); err != nil {
		t.Skipf("GetConsoleScreenBufferInfo failed: %v", err)
	}
	wantW := int(info.Window.Right - info.Window.Left + 1)
	wantH := int(info.Window.Bottom - info.Window.Top + 1)
	if wantW < minPlausibleWidth || wantH < minPlausibleHeight {
		t.Skipf("console window implausible: %dx%d", wantW, wantH)
	}

	term := &ProcessTerminal{}
	gotW, gotH := term.Size()
	if gotW != wantW || gotH != wantH {
		t.Fatalf("ProcessTerminal.Size() = %dx%d, want the console window %dx%d", gotW, gotH, wantW, wantH)
	}
	if watcherW, watcherH := consoleSize(); watcherW != wantW || watcherH != wantH {
		t.Fatalf("consoleSize() = %dx%d, want %dx%d (the resize watcher compares these against the layout size)",
			watcherW, watcherH, wantW, wantH)
	}
	// The window size must not be confused with the screen buffer's scrollback
	// capacity (thousands of rows), which is what dwSize reports.
	if wantH > 500 {
		t.Fatalf("probe returned the buffer height %d instead of the window height", wantH)
	}
}

// TestConsoleScreenBufferSize_RejectsInputHandle documents the Win32 constraint
// the whole ordering exists for: an input handle cannot report a size.
func TestConsoleScreenBufferSize_RejectsInputHandle(t *testing.T) {
	hin, err := windows.CreateFile(mustUTF16("CONIN$"),
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Skipf("CONIN$ unavailable: %v", err)
	}
	defer windows.CloseHandle(hin)

	var info windows.ConsoleScreenBufferInfo
	if err := windows.GetConsoleScreenBufferInfo(hin, &info); err == nil {
		t.Skip("this console answered an input handle; the stdin probe is harmless here")
	}
	// Confirms the failure mode the probes are ordered around.
	t.Logf("CONIN$ cannot report size, as expected: %v", err)
}

func mustUTF16(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		panic(err)
	}
	return p
}
