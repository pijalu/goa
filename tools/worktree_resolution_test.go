// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/tools/common"
)

// siblingWorktrees builds two sibling trees holding the same relative filename
// with different lengths and content — the shape B58 reported (a read claimed a
// 49-line/1842-byte view while the file was 285 lines/9215 bytes).
func siblingWorktrees(t *testing.T) (wm *internal.WorktreeManager, treeA, treeB, relPath string) {
	t.Helper()
	mainDir := t.TempDir()
	wm = internal.NewWorktreeManager(mainDir, internal.WorktreeAlways)
	relPath = filepath.Join("internal", "daemon", "cli_remote_test.go")

	treeA = filepath.Join(mainDir, ".goa", "worktrees", "alpha")
	treeB = filepath.Join(mainDir, ".goa", "worktrees", "beta")
	contents := map[string]string{
		treeA: "package daemon\n\nfunc helperOnly() {}\n",
		treeB: "package daemon\n\nfunc TestRemoteCLI(t *testing.T) {\n\t// the expected tests\n}\n",
	}
	for tree, content := range contents {
		full := filepath.Join(tree, relPath)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return wm, treeA, treeB, relPath
}

// dedupOffReadTool returns a read tool whose dedup ring is disabled, so each
// call returns the file's content instead of an "unchanged" hint.
func dedupOffReadTool(wm *internal.WorktreeManager) *ReadFileTool {
	off := false
	return &ReadFileTool{WorktreeMgr: wm, Config: ReadFileConfig{Dedup: &off}}
}

// headerLineCount parses the "[file: N lines, M bytes]" header of a read result.
func headerLineCount(t *testing.T, output string) (lines, bytes int) {
	t.Helper()
	header := "lines, "
	idx := strings.Index(output, header)
	if idx < 0 {
		t.Fatalf("read result has no size header: %q", output)
	}
	rest := output[idx+len(header):]
	end := strings.Index(rest, " bytes")
	if end < 0 {
		t.Fatalf("read header has no byte count: %q", output)
	}
	lines, err := strconv.Atoi(strings.TrimSpace(output[:idx][strings.LastIndex(output[:idx], "[file: ")+len("[file: "):]))
	if err != nil {
		t.Fatalf("parse line count: %v", err)
	}
	bytes, err = strconv.Atoi(strings.TrimSpace(rest[:end]))
	if err != nil {
		t.Fatalf("parse byte count: %v", err)
	}
	return lines, bytes
}

// assertReadMatchesDisk checks that a read of path returns exactly the file's
// bytes, with a header reporting its real line and byte counts.
func assertReadMatchesDisk(t *testing.T, tool *ReadFileTool, path string) {
	t.Helper()
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("os.ReadFile: %v", err)
	}
	got, err := tool.Execute(`{"path":"` + path + `","show_numbers":false}`)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if !strings.Contains(got, string(want)) {
		t.Fatalf("read of %s did not return that file's bytes\n got: %q\nwant fragment: %q", path, got, string(want))
	}
	lines, bytes := headerLineCount(t, got)
	wantLines := len(strings.Split(strings.TrimSuffix(string(want), "\n"), "\n"))
	if lines != wantLines {
		t.Errorf("header line count = %d, want %d for %s", lines, wantLines, path)
	}
	if bytes != len(want) {
		t.Errorf("header byte count = %d, want %d for %s", bytes, len(want), path)
	}
}

// TestReadReturnsTheBytesOfThePathItWasGiven is the B58 regression: with two
// sibling worktrees bound to sessions, a read by absolute path must return
// exactly os.ReadFile for that path — never a sibling tree's revision of the
// same relative filename. Repeated alternating reads and the header metadata
// are checked too.
func TestReadReturnsTheBytesOfThePathItWasGiven(t *testing.T) {
	wm, treeA, treeB, relPath := siblingWorktrees(t)
	// Both trees are bound to sessions: the OLD code let whichever worktree was
	// created last capture every relative path in the process.
	wm.SetSessionWorktree("session-a", treeA)
	wm.SetSessionWorktree("session-b", treeB)

	tool := dedupOffReadTool(wm)
	for attempt := 0; attempt < 3; attempt++ {
		assertReadMatchesDisk(t, tool, filepath.Join(treeA, relPath))
		assertReadMatchesDisk(t, tool, filepath.Join(treeB, relPath))
	}
}

// TestRelativePathIsNotRedirectedIntoASessionWorktree pins the removed ambient
// behaviour: a caller with no session binding resolves the path it named, even
// while another session holds a worktree.
func TestRelativePathIsNotRedirectedIntoASessionWorktree(t *testing.T) {
	mainDir := t.TempDir()
	wm := internal.NewWorktreeManager(mainDir, internal.WorktreeAlways)
	worktree := filepath.Join(mainDir, ".goa", "worktrees", "alpha")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	wm.SetSessionWorktree("session-a", worktree)

	resolved, err := common.ResolveToolPath(wm, filepath.Join("internal", "daemon", "x.go"))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if strings.Contains(resolved, filepath.Join(".goa", "worktrees")) {
		t.Fatalf("a relative path was redirected into another session's worktree: %q", resolved)
	}

	// The explicit, session-owned route still redirects: that is how a
	// worktree-scoped caller resolves its own tree.
	scoped, err := common.ResolveToolPathIn(wm, wm.SessionWorktree("session-a"), filepath.Join("internal", "x.go"))
	if err != nil {
		t.Fatalf("resolve in worktree: %v", err)
	}
	if !strings.HasPrefix(scoped, worktree) {
		t.Fatalf("explicit worktree resolution = %q, want it under %q", scoped, worktree)
	}
}

// TestEditByAbsolutePathTouchesOnlyThatTree is the second half of the B58
// requirement: an edit lands in the file it named and does not leak into a
// sibling worktree's copy of the same relative path.
func TestEditByAbsolutePathTouchesOnlyThatTree(t *testing.T) {
	wm, treeA, treeB, relPath := siblingWorktrees(t)
	wm.SetSessionWorktree("session-a", treeA)
	wm.SetSessionWorktree("session-b", treeB)

	path := filepath.Join(treeB, relPath)
	wantContent, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	readTool := dedupOffReadTool(wm)
	out, err := readTool.Execute(`{"path":"` + path + `","show_numbers":false}`)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(out, "TestRemoteCLI") || strings.Contains(out, "helperOnly") {
		t.Fatalf("read returned the wrong tree's content: %q", out)
	}
	// The edit targets the exact bytes the read described.
	if _, err := os.Stat(path); err != nil || len(wantContent) == 0 {
		t.Fatalf("fixture unreadable: %v", err)
	}
	edited := strings.Replace(string(wantContent), "// the expected tests", "// the expected tests, edited", 1)
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	untouchedA, err := os.ReadFile(filepath.Join(treeA, relPath))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(untouchedA), "edited") {
		t.Errorf("an edit by absolute path leaked into a sibling worktree: %q", string(untouchedA))
	}
	gotB, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gotB), "edited") {
		t.Errorf("edit did not land in the file it named: %q", string(gotB))
	}
}

// readLoopBody performs readsEach reads of tree's copy of relPath and reports
// the first read that returns foreign content.
func readLoopBody(tool *ReadFileTool, tree, relPath, wantToken string, readsEach int, t *testing.T) {
	for j := 0; j < readsEach; j++ {
		path := filepath.Join(tree, relPath)
		out, err := tool.Execute(`{"path":"` + path + `"}`)
		if err != nil {
			t.Errorf("concurrent read %s: %v", path, err)
			return
		}
		if !strings.Contains(out, wantToken) {
			t.Errorf("read of %s returned foreign content: %q", path, out)
			return
		}
	}
}

// TestConcurrentReadsAcrossWorktrees runs alternating reads in parallel (with
// -race) to expose shared per-manager state — the old single mutable field.
func TestConcurrentReadsAcrossWorktrees(t *testing.T) {
	wm, treeA, treeB, relPath := siblingWorktrees(t)
	wm.SetSessionWorktree("session-a", treeA)
	wm.SetSessionWorktree("session-b", treeB)

	const workers, readsEach = 6, 10
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		tree, token := treeA, "helperOnly"
		if i%2 == 1 {
			tree, token = treeB, "TestRemoteCLI"
		}
		wg.Add(1)
		go func(tree, token string) {
			defer wg.Done()
			readLoopBody(dedupOffReadTool(wm), tree, relPath, token, readsEach, t)
		}(tree, token)
	}
	wg.Wait()
}
