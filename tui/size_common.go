// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"errors"
	"fmt"
)

// Minimum dimensions a terminal must report for the size to be believed. Below
// these a layout cannot be produced, and a 0x0/1x1 read is almost always a
// failed API call rather than a real window.
const (
	minPlausibleWidth  = 10
	minPlausibleHeight = 3
)

// errNoSizeSource means the platform offered no size probe at all.
var errNoSizeSource = errors.New("no terminal size source available")

// sizeProbe reads the terminal's dimensions from one candidate source. Sources
// are ordered by preference: the first plausible result wins, and a failing
// source is skipped instead of aborting the lookup.
//
// The ordering matters per platform. On Windows only a *screen buffer* handle
// answers GetConsoleScreenBufferInfo; the stdin handle fails with "the handle is
// invalid" (verified on Windows 11), so a screen-buffer source must come first
// or every size read degrades to the 80x24 default and the TUI never follows
// the window.
type sizeProbe struct {
	name string
	fn   func() (int, int, error)
}

// sizeProbes is the platform's ordered source list. It is a variable so tests
// can script sources (e.g. "stdin fails, screen buffer answers") on any OS.
var sizeProbes = platformSizeProbes

// platformSize returns the terminal size from the first source that yields a
// plausible result, or the joined errors of every source that failed.
func platformSize() (int, int, error) {
	probes := sizeProbes()
	var errs []error
	for _, p := range probes {
		w, h, err := p.fn()
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p.name, err))
			continue
		}
		if w < minPlausibleWidth || h < minPlausibleHeight {
			errs = append(errs, fmt.Errorf("%s: implausible size %dx%d", p.name, w, h))
			continue
		}
		return w, h, nil
	}
	if len(errs) == 0 {
		return 0, 0, errNoSizeSource
	}
	return 0, 0, errors.Join(errs...)
}
