// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package filefind

import (
	"os/exec"
	"runtime"
	"testing"
)

// posixStub gates every test that installs an fd stand-in: the stubs are
// "#!/bin/sh" scripts, and os/exec cannot execute a shebang script on Windows
// (there is no kernel interpreter for one), so the stub would silently produce
// no output and the test would assert nothing meaningful.
//
// The fd rescue path itself is still covered on Windows by the fallback tests
// (fd unavailable → os.ReadDir), and the normalization/decoding contracts are
// platform-independent.
func posixStub(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fd stub is a POSIX shell script; os/exec cannot run it on Windows")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh available for fd stub")
	}
}
