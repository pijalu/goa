//go:build !windows

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"os"

	"golang.org/x/term"
)

// platformSizeProbes lists the Unix size sources. TIOCGWINSZ answers on any fd
// attached to the terminal, so stdin (the historical source) is tried first and
// stdout/stderr cover the case where stdin is redirected.
func platformSizeProbes() []sizeProbe {
	return []sizeProbe{
		{"stdin-tiocgwinsz", func() (int, int, error) { return term.GetSize(int(os.Stdin.Fd())) }},
		{"stdout-tiocgwinsz", func() (int, int, error) { return term.GetSize(int(os.Stdout.Fd())) }},
		{"stderr-tiocgwinsz", func() (int, int, error) { return term.GetSize(int(os.Stderr.Fd())) }},
	}
}
