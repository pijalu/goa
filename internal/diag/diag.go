// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

// Package diag is the process-wide sink for diagnostics that are not part of
// the conversation: provider catalog warnings, protocol notes, TUI recovery
// messages. Every such message previously went straight to os.Stderr, which
// paints over the screen while the TUI owns the terminal (bugs.md B4, export
// goa-export-20261231-174109).
//
// The app points the sink at the session log file (or discards it) as soon as
// the TUI takes ownership of the terminal; headless and CLI modes keep the
// default stderr sink so nothing is hidden from a plain command line.
package diag

import (
	"fmt"
	"io"
	"os"
	"sync"
)

var (
	mu        sync.RWMutex
	out       io.Writer = os.Stderr
	installed bool
)

// SetOutput routes every following diagnostic to w. A nil writer discards
// them. Safe from any goroutine and idempotent.
func SetOutput(w io.Writer) {
	if w == nil {
		w = io.Discard
	}
	mu.Lock()
	out = w
	installed = true
	mu.Unlock()
}

// SetOutputUnlessSet installs w only when no sink has been installed yet, so a
// session log file configured earlier always wins over a later discard. It
// reports whether it installed the writer.
func SetOutputUnlessSet(w io.Writer) bool {
	mu.Lock()
	defer mu.Unlock()
	if installed {
		return false
	}
	if w == nil {
		w = io.Discard
	}
	out = w
	installed = true
	return true
}

// Writer returns the current sink (os.Stderr until the app installs one).
func Writer() io.Writer {
	mu.RLock()
	w := out
	mu.RUnlock()
	return w
}

// Logf writes one diagnostic line, terminated by a newline. It never panics and
// never blocks on a removed sink.
func Logf(format string, args ...any) {
	w := Writer()
	if w == nil {
		return
	}
	fmt.Fprintf(w, format+"\n", args...)
}
