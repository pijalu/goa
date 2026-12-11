// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package internal

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// WorktreeManager manages git worktrees for sandboxed agent operations.
// It wraps the `git worktree` CLI with Create, Apply, Discard, and path
// resolution methods.
type WorktreeManager struct {
	mainDir string
	mode    WorktreeMode
	// mu guards sessionWorktrees: tools resolve paths from several goroutines.
	mu sync.RWMutex
	// sessionWorktrees binds an active worktree to the SESSION that owns it.
	// The previous single activeWorktree field was process-global, so one
	// session's worktree captured every other session's relative paths — a read
	// could silently return a sibling checkout's bytes (B58). Resolution now
	// happens only against a tree the caller names.
	sessionWorktrees map[string]string
}

// NewWorktreeManager creates a new WorktreeManager for the given main tree directory.
func NewWorktreeManager(mainDir string, mode WorktreeMode) *WorktreeManager {
	return &WorktreeManager{
		mainDir:          mainDir,
		mode:             mode,
		sessionWorktrees: make(map[string]string),
	}
}

// ProjectDir returns the main project directory managed by this worktree manager.
func (w *WorktreeManager) ProjectDir() string {
	return w.mainDir
}

// WorktreeDir returns the directory where worktrees are created.
func (w *WorktreeManager) WorktreeDir() string {
	return filepath.Join(w.mainDir, ".goa", "worktrees")
}

// Create creates a new git worktree at .goa/worktrees/<name>.
// Returns the path to the worktree root.
func (w *WorktreeManager) Create(name string) (string, error) {
	worktreePath := filepath.Join(w.WorktreeDir(), name)

	// Check if worktree already exists
	if _, err := os.Stat(worktreePath); err == nil {
		return "", fmt.Errorf("worktree %q already exists at %s", name, worktreePath)
	}

	// Ensure parent directory exists
	if err := os.MkdirAll(w.WorktreeDir(), 0755); err != nil {
		return "", fmt.Errorf("create worktree dir: %w", err)
	}

	// git worktree add <path> -b goa-<name>
	branch := "goa-" + name
	cmd := exec.Command("git", "worktree", "add", "-b", branch, worktreePath)
	cmd.Dir = w.mainDir
	if output, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("git worktree add: %w\nOutput: %s", err, string(output))
	}

	return worktreePath, nil
}

// Apply syncs changes from the worktree back to the main tree using a diff.
func (w *WorktreeManager) Apply(worktreePath string) error {
	// git -C <worktree> diff HEAD | git -C <main> apply
	diffCmd := exec.Command("git", "-C", worktreePath, "diff", "HEAD")
	diffOutput, err := diffCmd.Output()
	if err != nil {
		return fmt.Errorf("generate diff from worktree: %w", err)
	}

	if len(diffOutput) == 0 {
		// No changes to apply
		return nil
	}

	applyCmd := exec.Command("git", "-C", w.mainDir, "apply")
	applyCmd.Stdin = strings.NewReader(string(diffOutput))
	if output, err := applyCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("apply worktree diff: %w\nOutput: %s", err, string(output))
	}

	return nil
}

// Discard removes the worktree from the filesystem and git.
func (w *WorktreeManager) Discard(worktreePath string) error {
	cmd := exec.Command("git", "worktree", "remove", "--force", worktreePath)
	cmd.Dir = w.mainDir
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git worktree remove: %w\nOutput: %s", err, string(output))
	}

	return nil
}

// ShouldUseWorktree determines whether a worktree should be used based on
// the configured mode and the isMultiAgent flag.
func (w *WorktreeManager) ShouldUseWorktree(isMultiAgent bool) bool {
	switch w.mode {
	case WorktreeAlways:
		return true
	case WorktreeMultiAgent:
		return isMultiAgent
	default:
		return false
	}
}

// ResolvePath translates a user-provided path to the appropriate worktree
// path when a worktree is active. If the worktree is not active, returns
// the original path unchanged.
func (w *WorktreeManager) ResolvePath(worktreePath, userPath string) string {
	if worktreePath == "" {
		return userPath
	}

	// If the path is relative, prepend the worktree path
	if !filepath.IsAbs(userPath) {
		return filepath.Join(worktreePath, userPath)
	}

	return userPath
}

// List returns all active worktrees managed by Goa.
func (w *WorktreeManager) List() ([]string, error) {
	worktreeDir := w.WorktreeDir()
	entries, err := os.ReadDir(worktreeDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

// Cleanup removes all Goa-managed worktrees.
func (w *WorktreeManager) Cleanup() error {
	worktrees, err := w.List()
	if err != nil {
		return err
	}
	for _, name := range worktrees {
		path := filepath.Join(w.WorktreeDir(), name)
		if err := w.Discard(path); err != nil {
			return fmt.Errorf("cleanup worktree %q: %w", name, err)
		}
	}
	return nil
}

// SetSessionWorktree binds path as the active worktree of sessionID; an empty
// path clears the binding. This replaces the process-global CurrentWorktree:
// a single mutable field let one session capture every other session's
// relative paths (B58).
func (w *WorktreeManager) SetSessionWorktree(sessionID, path string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if path == "" {
		delete(w.sessionWorktrees, sessionID)
		return
	}
	w.sessionWorktrees[sessionID] = path
}

// SessionWorktree returns the worktree bound to sessionID, or "" when the
// session has none or its worktree no longer exists on disk.
func (w *WorktreeManager) SessionWorktree(sessionID string) string {
	if w == nil {
		return ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	path := w.sessionWorktrees[sessionID]
	if path == "" {
		return ""
	}
	if _, err := os.Stat(path); err != nil {
		delete(w.sessionWorktrees, sessionID)
		return ""
	}
	return path
}

// ClearSessionWorktree forgets the worktree bound to sessionID.
func (w *WorktreeManager) ClearSessionWorktree(sessionID string) {
	w.SetSessionWorktree(sessionID, "")
}

// SessionWorktreeIDs returns the session ids with a worktree binding. It exists
// so callers (and tests) can observe bindings without touching manager state.
func (w *WorktreeManager) SessionWorktreeIDs() []string {
	if w == nil {
		return nil
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	ids := make([]string, 0, len(w.sessionWorktrees))
	for id := range w.sessionWorktrees {
		ids = append(ids, id)
	}
	return ids
}

// WorktreeRootFor reports which managed worktree contains path, or "" when the
// path is not inside one. The answer is derived from the path itself, never
// from ambient state, so lazy sync copies the matching file even while several
// worktrees are active.
func (w *WorktreeManager) WorktreeRootFor(path string) string {
	if w == nil || path == "" {
		return ""
	}
	dir := w.WorktreeDir()
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	segments := strings.Split(rel, string(filepath.Separator))
	if len(segments) < 2 {
		return "" // the worktrees container itself, not a worktree
	}
	return filepath.Join(dir, segments[0])
}

// Ensure reader interface compliance
var _ io.Reader = (*strings.Reader)(nil)
