// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package common

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/perms"
)

// IsProtectedPath checks if the given path is in a protected directory.
// Delegates to the perms package so the policy definition lives in one place.
func IsProtectedPath(path string) bool {
	return perms.IsProtectedPath(path)
}

// ResolveToolPath resolves a user-provided path to an absolute path.
//
// It never consults an ambient "active worktree": a tool with no session
// binding resolves exactly the path its caller named. The previous behaviour
// (prepend whatever worktree some session had created) could return a sibling
// checkout's bytes for a relative path — an unannounced file substitution
// (B58). Worktree-scoped callers use ResolveToolPathIn with the tree they own.
//
// A leading "~" (optionally followed by a path separator) is expanded to the
// current user's home directory before resolution, so tools accept paths like
// "~/dev/project/file.go" the same way a shell would.
// Path protection (.goa/.git and project-root containment) is intentionally
// NOT enforced here; it is the responsibility of the autonomy/policy layer
// (e.g. SoloGuard for SOLO mode). This lets YOLO mode access any path and
// confirm/review modes ask approval through the normal confirmation flow.
func ResolveToolPath(wm *internal.WorktreeManager, userPath string) (string, error) {
	return resolveAbsolute(ExpandHome(userPath))
}

// ResolveToolPathIn resolves userPath inside an explicitly named worktree. Use
// it when the caller owns the tree (a session bound to a worktree); it is the
// only way a relative path may be redirected.
func ResolveToolPathIn(wm *internal.WorktreeManager, worktreePath, userPath string) (string, error) {
	if wm != nil {
		return resolveAbsolute(wm.ResolvePath(worktreePath, ExpandHome(userPath)))
	}
	return resolveAbsolute(ExpandHome(userPath))
}

// resolveAbsolute makes path absolute so downstream checks compare like paths.
func resolveAbsolute(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve path %q: %w", path, err)
	}
	return abs, nil
}

// fuzzySkipDirs are directories FuzzyFindFile must never descend into.
var fuzzySkipDirs = map[string]bool{
	".git": true,
	".goa": true,
}

// FuzzyFindFile searches for the closest matching file in projectDir.
// Returns the matching path and a confidence score (0.0-1.0).
// Uses substring match, prefix match, and Levenshtein distance.
func FuzzyFindFile(projectDir, target string) (string, float64) {
	targetLower := strings.ToLower(filepath.Base(target))

	var best string
	bestScore := 0.0

	filepath.WalkDir(projectDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if fuzzySkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		// Skip dotfiles (hidden) but allow descending into non-skipped dirs.
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		baseLower := strings.ToLower(d.Name())

		if baseLower == targetLower {
			best = path
			bestScore = 1.0
			return filepath.SkipAll
		}

		score := scoreFile(targetLower, baseLower)
		if score > bestScore {
			bestScore = score
			best = path
		}
		return nil
	})

	return best, bestScore
}

// ExpandHome replaces a leading "~" (alone or followed by a path separator)
// with the current user's home directory. A "~" in any other position, or a
// "~user" prefix (other-user homes), is left untouched. If the home directory
// cannot be determined the input is returned unchanged.
func ExpandHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~"+string(filepath.Separator)) && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}

func scoreFile(targetLower, baseLower string) float64 {
	score := baseMatchScore(targetLower, baseLower)
	if score >= 0.9 {
		return score
	}
	sim := levenshteinSimilarity(targetLower, baseLower)
	if sim > score {
		return sim
	}
	return score
}

func baseMatchScore(targetLower, baseLower string) float64 {
	switch {
	case strings.HasPrefix(baseLower, targetLower):
		return 0.8
	case strings.HasPrefix(targetLower, baseLower):
		return 0.7
	case strings.Contains(baseLower, targetLower):
		return 0.5
	default:
		return 0.0
	}
}

func levenshteinSimilarity(a, b string) float64 {
	maxLen := len(a)
	if len(b) > maxLen {
		maxLen = len(b)
	}
	if maxLen == 0 {
		return 0.0
	}
	dist := LevenshteinDistance(a, b)
	return 1.0 - float64(dist)/float64(maxLen)
}

// LevenshteinDistance returns the edit distance between two strings.
func LevenshteinDistance(a, b string) int {
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}
	// Use single-row optimization
	prev := make([]int, len(b)+1)
	curr := make([]int, len(b)+1)
	for j := 0; j <= len(b); j++ {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		curr[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			curr[j] = min(curr[j-1]+1, min(prev[j]+1, prev[j-1]+cost))
		}
		prev, curr = curr, prev
	}
	return prev[len(b)]
}

// LazySyncFromMain copies a file from the main tree to the worktree if it
// exists in the main tree but not in the worktree. This enables reading files
// that haven't been modified in the worktree yet.
func LazySyncFromMain(wm *internal.WorktreeManager, worktreePath, resolvedPath string) error {
	if wm == nil || worktreePath == "" {
		return nil
	}

	// Check if file exists in worktree
	if _, err := os.Stat(resolvedPath); err == nil {
		return nil // already exists
	}

	// Use filepath.Rel to get relative path from worktree root
	relPath, err := filepath.Rel(worktreePath, resolvedPath)
	if err != nil {
		return fmt.Errorf("lazy sync: get relative path: %w", err)
	}
	// The source lives in the MAIN project tree (the worktree is a checkout of
	// it), so the matching path is projectDir/<relPath> — not WorktreeDir(),
	// which is merely the container directory the worktrees live in.
	mainPath := filepath.Join(wm.ProjectDir(), relPath)

	// Check if file exists in main tree
	if _, err := os.Stat(mainPath); err != nil {
		return nil // doesn't exist in main tree either
	}

	// Copy from main to worktree
	data, err := os.ReadFile(mainPath)
	if err != nil {
		return fmt.Errorf("lazy sync from main: %w", err)
	}

	// Ensure parent directory exists in worktree
	if err := os.MkdirAll(filepath.Dir(resolvedPath), 0755); err != nil {
		return fmt.Errorf("create worktree parent dir: %w", err)
	}

	return os.WriteFile(resolvedPath, data, 0644)
}
