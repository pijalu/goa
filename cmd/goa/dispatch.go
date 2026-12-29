// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package main

import (
	"io"

	"github.com/pijalu/goa/internal/app"
)

// dispatchEarlyCLI routes non-interactive CLI subcommands before app.Main
// starts crash logging or TUI/provider subsystems. Returns handled=false when
// args belong to the normal application bootstrap.
func dispatchEarlyCLI(args []string, stdout, stderr io.Writer) (handled bool, code int) {
	return app.DispatchEarlyCLI(args, stdout, stderr)
}
