// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// preservedCopyLine matches one preserved path / intended target pair in the
// error detail the model receives.
var preservedCopyLine = regexp.MustCompile(`(?m)^  ("(?:[^"\\]|\\.)*") \(copy to ("(?:[^"\\]|\\.)*")\)$`)

// TestOverwriteRefusalPreservesGeneratedImage pins the recovery contract: a
// file_exists failure still returns that error, but the paid bytes are kept in
// a temp location named in the error (and the copy action in the hint).
func TestOverwriteRefusalPreservesGeneratedImage(t *testing.T) {
	for _, mode := range []string{"ask", "never"} {
		t.Run(mode, func(t *testing.T) { assertOverwriteRefusalPreserved(t, mode) })
	}
}

func assertOverwriteRefusalPreserved(t *testing.T, mode string) {
	t.Helper()
	host := newFakeHost(t)
	dir := t.TempDir()
	existing := filepath.Join(dir, "keep.png")
	if err := os.WriteFile(existing, []byte("original"), 0o600); err != nil {
		t.Fatalf("creating fixture: %v", err)
	}
	tool := newTestTool(t, host, dir, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
		ig.Overwrite = mode
	})

	result := run(t, tool, map[string]any{"prompt": "fox", "path": "keep.png"})
	if got := toolType(t, result); got != "file_exists" {
		t.Fatalf("type = %q, want file_exists", got)
	}
	kept, targets := preservedCopies(t, result.Error)
	if len(kept) != 1 || len(targets) != 1 {
		t.Fatalf("preserved copies = %v, targets = %v, want one of each", kept, targets)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(kept[0])) })
	if targets[0] != existing {
		t.Errorf("intended target = %q, want %q", targets[0], existing)
	}
	assertFileBytes(t, kept[0], mustDecodePNG(t), "preserved image")
	assertFileBytes(t, existing, []byte("original"), "existing target")
	assertPreservedHint(t, result.Error, kept[0])
}

// assertFileBytes checks one file's exact content, naming the failure clearly.
func assertFileBytes(t *testing.T, path string, want []byte, what string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s missing at %q: %v", what, path, err)
	}
	if string(data) != string(want) {
		t.Errorf("%s at %q does not match the expected bytes", what, path)
	}
}

// assertPreservedHint keeps the model-facing hint actionable: it names the
// preserved temp path and tells the model to copy it into place.
func assertPreservedHint(t *testing.T, err error, kept string) {
	t.Helper()
	var toolErr *internal.ToolError
	if !errors.As(err, &toolErr) {
		t.Fatalf("error %v is not a *internal.ToolError", err)
	}
	hint := toolErr.HintText
	if !strings.Contains(hint, "copy") || !strings.Contains(hint, strconv.Quote(kept)) {
		t.Errorf("hint %q does not tell the model how to copy the preserved image", hint)
	}
}

// TestMultiImageCollisionPreservesWholeBatch pins that a collision on one
// destination neither writes the others partially nor loses any generated
// image: every file is preserved and mapped to its intended path.
func TestMultiImageCollisionPreservesWholeBatch(t *testing.T) {
	host := newFakeHost(t)
	dir := t.TempDir()
	outDir := filepath.Join(dir, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("creating out dir: %v", err)
	}
	existing := filepath.Join(outDir, "fox-2.png")
	if err := os.WriteFile(existing, []byte("original"), 0o600); err != nil {
		t.Fatalf("creating fixture: %v", err)
	}
	tool := newTestTool(t, host, dir, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
		ig.MaxOutputs = 2
		ig.Overwrite = "never"
	})

	result := run(t, tool, map[string]any{"prompt": "two foxes", "n": 2, "path": "out/fox.png"})
	if got := toolType(t, result); got != "file_exists" {
		t.Fatalf("type = %q, want file_exists", got)
	}
	first := filepath.Join(outDir, "fox-1.png")
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatalf("partial write left %q behind: err=%v", first, err)
	}
	kept, targets := preservedCopies(t, result.Error)
	if len(kept) != 2 || len(targets) != 2 {
		t.Fatalf("preserved copies = %v, targets = %v, want two of each", kept, targets)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(kept[0])) })
	wantTargets := []string{first, existing}
	wantNames := []string{"fox-1.png", "fox-2.png"}
	for i := range kept {
		if targets[i] != wantTargets[i] {
			t.Errorf("targets[%d] = %q, want %q", i, targets[i], wantTargets[i])
		}
		if filepath.Base(kept[i]) != wantNames[i] {
			t.Errorf("preserved[%d] base = %q, want %q", i, filepath.Base(kept[i]), wantNames[i])
		}
		assertFileBytes(t, kept[i], mustDecodePNG(t), "preserved image")
	}
}

// TestPreserveImagesWritesPrivateCopies covers the temp-copy primitive: one
// file per image, original basenames, private permissions, and exact bytes.
func TestPreserveImagesWritesPrivateCopies(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	targets := []saveResult{{Path: "/proj/a.png"}, {Path: "/proj/nested/b.jpg"}}
	assets := []schema.ImageAsset{{Data: []byte("one")}, {Data: []byte("two")}}

	kept, err := preserveImages(targets, assets)
	if err != nil {
		t.Fatalf("preserveImages: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(kept[0])) })
	if len(kept) != 2 {
		t.Fatalf("kept = %v, want 2 paths", kept)
	}
	assertUnderRoot(t, kept[0], root)
	assertPerm(t, filepath.Dir(kept[0]), 0o700, "temp dir")
	for i, want := range []string{"one", "two"} {
		assertPrivateCopy(t, kept[i], filepath.Base(targets[i].Path), []byte(want))
	}
}

func assertUnderRoot(t *testing.T, path, root string) {
	t.Helper()
	rel, err := filepath.Rel(root, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		t.Fatalf("path %q is not under test TMPDIR %q", path, root)
	}
}

func assertPerm(t *testing.T, path string, want os.FileMode, what string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s %q: %v", what, path, err)
	}
	if info.Mode().Perm() != want {
		t.Errorf("%s %q perm = %o, want %o", what, path, info.Mode().Perm(), want)
	}
}

func assertPrivateCopy(t *testing.T, path, wantBase string, want []byte) {
	t.Helper()
	if filepath.Base(path) != wantBase {
		t.Errorf("preserved base = %q, want %q", filepath.Base(path), wantBase)
	}
	assertPerm(t, path, 0o600, "preserved file")
	assertFileBytes(t, path, want, "preserved file")
}

// TestPreserveImagesRejectsCountMismatch covers the defensive length check and
// that refuseOverwrite still returns the original file_exists error when
// preservation itself fails.
func TestPreserveImagesRejectsCountMismatch(t *testing.T) {
	if kept, err := preserveImages([]saveResult{{Path: "/proj/a.png"}}, nil); err == nil || kept != nil {
		t.Fatalf("preserveImages = (%v, %v), want (nil, error)", kept, err)
	}
	collision := &internal.ToolError{Tool: ToolImageGen, Type: "file_exists", Detail: "exists", HintText: "pass a different path"}
	got := refuseOverwrite(collision, []saveResult{{Path: "/proj/a.png"}}, nil)
	if got.Type != "file_exists" {
		t.Errorf("Type = %q, want file_exists", got.Type)
	}
	if !strings.Contains(got.Detail, "could not be kept") || got.HintText != collision.HintText {
		t.Errorf("error = %q / hint = %q, want preservation failure attached without losing the original error", got.Detail, got.HintText)
	}
}

// TestPreserveImagesCleansUpOnWriteFailure pins that a partial temp batch is
// removed when one copy cannot be written, so the original error stays the
// only outcome and no unnamed files linger.
func TestPreserveImagesCleansUpOnWriteFailure(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	targets := []saveResult{{Path: "/proj/a.png"}, {Path: "."}}
	assets := []schema.ImageAsset{{Data: []byte("one")}, {Data: []byte("two")}}

	kept, err := preserveImages(targets, assets)
	if err == nil || kept != nil {
		t.Fatalf("preserveImages = (%v, %v), want (nil, error)", kept, err)
	}
	entries, readErr := os.ReadDir(root)
	if readErr != nil {
		t.Fatalf("reading temp root: %v", readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("temp dir was not cleaned up: %v", entries)
	}
}

// preservedCopies extracts the (temp copy, intended target) pairs from the
// rendered error the model receives.
func preservedCopies(t *testing.T, err error) ([]string, []string) {
	t.Helper()
	if err == nil {
		t.Fatal("call succeeded, want a file_exists error")
	}
	matches := preservedCopyLine.FindAllStringSubmatch(err.Error(), -1)
	if len(matches) == 0 {
		t.Fatalf("error %q does not name a preserved temp location", err.Error())
	}
	kept := make([]string, 0, len(matches))
	targets := make([]string, 0, len(matches))
	for _, m := range matches {
		kept = append(kept, unquotePath(t, m[1]))
		targets = append(targets, unquotePath(t, m[2]))
	}
	return kept, targets
}

// unquotePath decodes one Go-quoted path from the error detail.
func unquotePath(t *testing.T, quoted string) string {
	t.Helper()
	path, err := strconv.Unquote(quoted)
	if err != nil {
		t.Fatalf("unquoting %s: %v", quoted, err)
	}
	return path
}
