//go:build windows

// SPDX-License-Identifier: GPL-3.0-or-later

package chat

import (
	"os"
	"testing"
)

// mkfifoOrFatal creates the fixture's "pipe" entry without syscall.Mkfifo
// (absent on Windows). The fixture only probes that path through
// file-preview's workspace boundary, which rejects paths outside the
// workspace with path_outside_workspace before inspecting file type — the
// same way the plain directory "adir" in the fixture returns 403.
func mkfifoOrFatal(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("fifo-placeholder\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}
