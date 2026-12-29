package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestSpecBlobInCommit guards the committed 12-issue plan spec (goal G1):
// the blob must exist in commit 92db41a9. Used by the goal verify command
// `go test ./tools/speccheck` as a permanent proof that the spec landed.
func TestSpecBlobInCommit(t *testing.T) {
	const (
		commit = "92db41a9"
		path   = "docs/plans/2026-12-28-webui-attach-issues.md"
	)
	out, err := exec.Command("git", "cat-file", "-t", commit+":"+path).Output()
	if err != nil || strings.TrimSpace(string(out)) != "blob" {
		if _, statErr := os.Stat(path); statErr != nil {
			t.Fatalf("spec %s missing from commit %s: %v", path, commit, err)
		}
		t.Fatalf("spec %s exists in worktree but not committed as %s blob: %v", path, commit, err)
	}
}
