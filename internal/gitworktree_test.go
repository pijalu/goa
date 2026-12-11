// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package internal

import (
	"os"
	"path/filepath"
	"testing"
)

// TestWorktreeManagerShouldUseWorktree verifies all mode combinations.
func TestWorktreeManagerShouldUseWorktree(t *testing.T) {
	tests := []struct {
		mode         WorktreeMode
		isMultiAgent bool
		want         bool
	}{
		{WorktreeAlways, false, true},
		{WorktreeAlways, true, true},
		{WorktreeMultiAgent, false, false},
		{WorktreeMultiAgent, true, true},
		{"", false, false},
		{"", true, false},
	}
	for _, tt := range tests {
		wm := NewWorktreeManager("/tmp", tt.mode)
		got := wm.ShouldUseWorktree(tt.isMultiAgent)
		if got != tt.want {
			t.Errorf("ShouldUseWorktree(%v, %v) = %v, want %v", tt.mode, tt.isMultiAgent, got, tt.want)
		}
	}
}

// TestWorktreeManagerResolvePath verifies path resolution with and without worktree.
func TestWorktreeManagerResolvePath(t *testing.T) {
	wm := NewWorktreeManager("/main", WorktreeAlways)

	// Without worktree: path unchanged
	got := wm.ResolvePath("", "src/main.go")
	if got != "src/main.go" {
		t.Errorf("ResolvePath('', 'src/main.go') = %q, want %q", got, "src/main.go")
	}

	// With worktree: relative path resolved
	got = wm.ResolvePath("/main/.goa/worktrees/session1", "src/main.go")
	if got != "/main/.goa/worktrees/session1/src/main.go" {
		t.Errorf("ResolvePath with worktree = %q, want %q", got, "/main/.goa/worktrees/session1/src/main.go")
	}

	// Absolute path: unchanged even with worktree
	got = wm.ResolvePath("/main/.goa/worktrees/session1", "/absolute/path.go")
	if got != "/absolute/path.go" {
		t.Errorf("Absolute path should pass through: %q", got)
	}
}

// TestWorktreeManagerWorktreeDir verifies worktree directory path.
func TestWorktreeManagerWorktreeDir(t *testing.T) {
	wm := NewWorktreeManager("/project", WorktreeAlways)
	expected := "/project/.goa/worktrees"
	if wm.WorktreeDir() != expected {
		t.Errorf("WorktreeDir = %q, want %q", wm.WorktreeDir(), expected)
	}
}

// TestWorktreeManagerSessionWorktree verifies per-session worktree binding.
// The process-global CurrentWorktree accessor is gone (B58): a single mutable
// field let one session capture every other session's relative paths.
func TestWorktreeManagerSessionWorktree(t *testing.T) {
	wm := NewWorktreeManager("/tmp", WorktreeAlways)

	if got := wm.SessionWorktree("session-a"); got != "" {
		t.Errorf("SessionWorktree should be empty initially, got %q", got)
	}
	if ids := wm.SessionWorktreeIDs(); len(ids) != 0 {
		t.Errorf("no session should be bound, got %v", ids)
	}

	treeA := t.TempDir()
	treeB := t.TempDir()
	wm.SetSessionWorktree("session-a", treeA)
	wm.SetSessionWorktree("session-b", treeB)

	if got := wm.SessionWorktree("session-a"); got != treeA {
		t.Errorf("session-a worktree = %q, want %q", got, treeA)
	}
	if got := wm.SessionWorktree("session-b"); got != treeB {
		t.Errorf("session-b worktree = %q, want %q", got, treeB)
	}
	if got := wm.SessionWorktree("session-c"); got != "" {
		t.Errorf("an unbound session must resolve to nothing, got %q", got)
	}

	wm.ClearSessionWorktree("session-a")
	if got := wm.SessionWorktree("session-a"); got != "" {
		t.Errorf("cleared binding still resolves to %q", got)
	}
	if got := wm.SessionWorktree("session-b"); got != treeB {
		t.Errorf("clearing one session disturbed another: %q", got)
	}
}

// TestWorktreeManagerSessionWorktreeGone reports a binding whose directory was
// removed instead of resolving into it.
func TestWorktreeManagerSessionWorktreeGone(t *testing.T) {
	wm := NewWorktreeManager(t.TempDir(), WorktreeAlways)
	gone := filepath.Join(t.TempDir(), "deleted-worktree")
	wm.SetSessionWorktree("s", gone)
	if got := wm.SessionWorktree("s"); got != "" {
		t.Errorf("a deleted worktree must not resolve, got %q", got)
	}
	if ids := wm.SessionWorktreeIDs(); len(ids) != 0 {
		t.Errorf("the stale binding must be dropped, got %v", ids)
	}
}

// TestWorktreeManagerWorktreeRootFor derives the owning worktree from the path,
// so lazy sync needs no ambient "current" worktree.
func TestWorktreeManagerWorktreeRootFor(t *testing.T) {
	mainDir := t.TempDir()
	wm := NewWorktreeManager(mainDir, WorktreeAlways)
	worktrees := wm.WorktreeDir()

	inside := filepath.Join(worktrees, "alpha", "internal", "x.go")
	if got := wm.WorktreeRootFor(inside); got != filepath.Join(worktrees, "alpha") {
		t.Errorf("WorktreeRootFor(%q) = %q, want the alpha worktree", inside, got)
	}
	for _, outside := range []string{
		filepath.Join(mainDir, "internal", "x.go"),
		worktrees,
		filepath.Join(worktrees, "alpha"),
		"",
	} {
		if got := wm.WorktreeRootFor(outside); got != "" {
			t.Errorf("WorktreeRootFor(%q) = %q, want no worktree", outside, got)
		}
	}
}

// TestWorktreeManagerList verifies listing with no worktrees.
func TestWorktreeManagerList(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "goa-worktree-test-*")
	if err != nil {
		t.Fatalf("mkdir temp: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	wm := NewWorktreeManager(tmpDir, WorktreeAlways)

	// No worktrees should return empty list
	trees, err := wm.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(trees) != 0 {
		t.Errorf("Expected 0 worktrees, got %d", len(trees))
	}
}

// TestWorktreeManagerCleanup verifies cleanup with no worktrees doesn't error.
func TestWorktreeManagerCleanup(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "goa-worktree-cleanup-*")
	if err != nil {
		t.Fatalf("mkdir temp: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	wm := NewWorktreeManager(tmpDir, WorktreeAlways)

	if err := wm.Cleanup(); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
}
