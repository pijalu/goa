// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExcerptRunesWithin(t *testing.T) {
	cases := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{name: "short", in: "abc", max: 5, want: "abc"},
		{name: "exact", in: "abcde", max: 5, want: "abcde"},
		{name: "one rune", in: "abcdef", max: 1, want: "…"},
		{name: "unicode", in: "🦆🦆🦆🦆", max: 2, want: "🦆…"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := excerptRunesWithin(tc.in, tc.max); got != tc.want {
				t.Errorf("excerptRunesWithin(%q, %d) = %q, want %q", tc.in, tc.max, got, tc.want)
			}
		})
	}
}

func TestBuildHandoffReferenceLongPathKeepsFullPathWithoutExcerpt(t *testing.T) {
	longPath := "/tmp/" + strings.Repeat("p", 240) + "/handover-0123456789abcdef.md"
	ref := buildHandoffReference(longPath, "full handover text excerpt candidate")
	if !strings.HasPrefix(ref, "Full handover (") || !strings.HasSuffix(ref, "\n"+longPath) {
		t.Fatalf("reference must keep full path unbroken, got %q", ref)
	}
	if strings.Contains(ref, "Excerpt:") {
		t.Errorf("reference must omit excerpt when path leaves insufficient budget, got %q", ref)
	}
}

func TestFileHandoffStoreErrorPaths(t *testing.T) {
	var nilStore *FileHandoffStore
	if _, err := nilStore.SaveHandoff("x"); err == nil {
		t.Error("nil FileHandoffStore must return error, not panic")
	}
	if _, err := NewFileHandoffStore("").SaveHandoff("x"); err == nil {
		t.Error("empty store dir must return error")
	}
	regFile := filepath.Join(t.TempDir(), "regular-file")
	if err := os.WriteFile(regFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileHandoffStore(regFile).SaveHandoff("x"); err == nil {
		t.Error("store dir that is a regular file must fail MkdirAll with error")
	}
	if err := writeHandoffFileAtomic(filepath.Join(t.TempDir(), "missing", "f.md"), []byte("x")); err == nil {
		t.Error("writeHandoffFileAtomic into missing dir must fail CreateTemp")
	}

	dir := t.TempDir()
	nonEmptyDir := filepath.Join(dir, "occupied.md")
	if err := os.Mkdir(nonEmptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nonEmptyDir, "child"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Rename over a non-empty directory fails on POSIX, exercising rename cleanup.
	if err := writeHandoffFileAtomic(nonEmptyDir, []byte("z")); err == nil {
		t.Error("writeHandoffFileAtomic rename onto non-empty dir must fail")
	}
	leftover, _ := filepath.Glob(filepath.Join(dir, ".handover-*.tmp"))
	if len(leftover) != 0 {
		t.Errorf("temp handover files must be cleaned up on failure, found %v", leftover)
	}
}
