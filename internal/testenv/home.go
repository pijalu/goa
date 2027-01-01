// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

// Package testenv pins the process-wide goa home for tests.
//
// internal.GoaHome resolves the home directory from GOA_HOME, then from
// os.UserHomeDir() — and os.UserHomeDir() reads $HOME on Unix but %USERPROFILE%
// on Windows, ignoring $HOME entirely. A test that only sets HOME therefore ran
// against the developer's REAL ~/.goa on Windows: it read their config, and —
// far worse — wrote it. The config suite did exactly that and overwrote a real
// ~/.goa/config.yaml with a test fixture, which is the failure this package
// exists to make impossible.
//
// Home sets both variables, so the test's intent ($HOME is the goa home) holds
// on every platform.
package testenv

import (
	"testing"

	"github.com/pijalu/goa/internal"
)

// Home points the goa home (config, cache, logs, auth store, sessions) at dir
// for the duration of the test. Both HOME (what tests and their assertions
// assume) and GOA_HOME (what internal.GoaHome resolves) are set, and both are
// restored by t.Cleanup. Any --home override recorded earlier is cleared so the
// environment is what decides.
func Home(t *testing.T, dir string) {
	t.Helper()
	internal.SetGoaHome("")
	t.Setenv("HOME", dir)
	t.Setenv("GOA_HOME", dir)
	t.Cleanup(func() { internal.SetGoaHome("") })
}
