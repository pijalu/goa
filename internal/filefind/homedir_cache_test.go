// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package filefind

import (
	"path/filepath"
	"testing"
)

func TestHomeDirAvoidsPerCallStatAndHonoursHomeChange(t *testing.T) {
	dir1 := t.TempDir()
	dir2 := t.TempDir()
	t.Setenv("HOME", dir1)
	if got, want := HomeDir(), filepath.ToSlash(dir1); got != want {
		t.Fatalf("HomeDir() = %q, want %q", got, want)
	}
	allocs := testing.AllocsPerRun(100, func() {
		_ = HomeDir()
	})
	if allocs > 0 {
		t.Errorf("HomeDir() allocated %.2f objects per call on steady HOME, want 0 (cached per HOME value)", allocs)
	}
	t.Setenv("HOME", dir2)
	if got, want := HomeDir(), filepath.ToSlash(dir2); got != want {
		t.Fatalf("HomeDir() after HOME change = %q, want %q", got, want)
	}
}
