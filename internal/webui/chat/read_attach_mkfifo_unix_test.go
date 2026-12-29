//go:build unix

// SPDX-License-Identifier: GPL-3.0-or-later

package chat

import (
	"syscall"
	"testing"
)

func mkfifoOrFatal(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
}
