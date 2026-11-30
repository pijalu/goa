//go:build windows

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"os"
	"sync"

	"golang.org/x/sys/windows"
	"golang.org/x/term"
)

// consoleScreenBuffer is a cached handle to the console's active screen buffer.
//
// GetConsoleScreenBufferInfo only accepts a screen-buffer handle: the console
// *input* handle (what os.Stdin is in a normal console session) fails with "the
// handle is invalid". CONOUT$ is therefore the authoritative source, and the
// handle survives window resizes; it is dropped and reopened if the console goes
// away (new pseudoconsole, detached console).
var consoleScreenBuffer struct {
	mu     sync.Mutex
	handle windows.Handle
}

// platformSizeProbes lists the Windows size sources, most authoritative first:
//
//  1. CONOUT$ — always a screen buffer, works even when stdout is redirected.
//  2. stdout — a screen buffer in the ordinary case, one cheap syscall.
//  3. stdin — kept last for completeness; it fails on a real console, which is
//     exactly the bug this ordering exists to avoid.
func platformSizeProbes() []sizeProbe {
	return []sizeProbe{
		{"conout-screen-buffer", consoleScreenBufferSize},
		{"stdout-console", func() (int, int, error) { return term.GetSize(int(os.Stdout.Fd())) }},
		{"stdin-console", func() (int, int, error) { return term.GetSize(int(os.Stdin.Fd())) }},
	}
}

// consoleScreenBufferSize reports the visible console window size (not the
// screen buffer's scrollback capacity, which is typically thousands of rows).
func consoleScreenBufferSize() (int, int, error) {
	h, err := consoleOutputHandle()
	if err != nil {
		return 0, 0, err
	}
	var info windows.ConsoleScreenBufferInfo
	if err := windows.GetConsoleScreenBufferInfo(h, &info); err != nil {
		consoleScreenBuffer.mu.Lock()
		if consoleScreenBuffer.handle == h {
			_ = windows.CloseHandle(consoleScreenBuffer.handle)
			consoleScreenBuffer.handle = 0
		}
		consoleScreenBuffer.mu.Unlock()
		return 0, 0, err
	}
	return int(info.Window.Right-info.Window.Left+1), int(info.Window.Bottom-info.Window.Top+1), nil
}

// consoleOutputHandle returns the cached CONOUT$ handle, opening it on first
// use. Callers must not close it.
func consoleOutputHandle() (windows.Handle, error) {
	consoleScreenBuffer.mu.Lock()
	defer consoleScreenBuffer.mu.Unlock()
	if consoleScreenBuffer.handle != 0 {
		return consoleScreenBuffer.handle, nil
	}
	name, err := windows.UTF16PtrFromString("CONOUT$")
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(name,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return 0, err
	}
	consoleScreenBuffer.handle = h
	return h, nil
}
