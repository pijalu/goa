// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package lsp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// registerWatcher drives the client/registerCapability handler the way a
// server does at startup, so the test exercises the real parsing path.
func registerWatcher(t *testing.T, client *Client, method string, globs ...string) {
	t.Helper()
	watchers := make([]map[string]any, 0, len(globs))
	for _, glob := range globs {
		watchers = append(watchers, map[string]any{"globPattern": glob})
	}
	params := map[string]any{
		"registrations": []map[string]any{{
			"id":              "watch-1",
			"method":          method,
			"registerOptions": map[string]any{"watchers": watchers},
		}},
	}
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal registration: %v", err)
	}
	client.dispatch(&rpcMessage{JSONRPC: "2.0", ID: 1, Method: "client/registerCapability", Params: raw})
}

// watcherTestManager builds a started manager whose single client runs the real
// registration handlers against an in-memory wire sink.
func watcherTestManager(t *testing.T) (*Manager, *syncBuffer) {
	t.Helper()
	sink := &syncBuffer{}
	mgr := startedManager(t, t.TempDir(), &fakeServerRecorder{}, sink, testSpecs)
	client := newLoopbackClient(sink)
	running := &serverClient{
		server:        &Server{client: client},
		spec:          &testSpecs[0],
		root:          mgr.rootDir,
		versions:      make(map[string]int),
		sent:          make(map[string]string),
		registrations: make(map[string]string),
		resultIDs:     make(map[string]string),
	}
	mgr.registerClientHandlers(client, running)
	mgr.clients["gopls|"+mgr.rootDir] = running
	registerWatcher(t, client, didChangeWatchedFilesMethod, "**/*.go")
	return mgr, sink
}

func TestWatchGlobMatches(t *testing.T) {
	root := "/work/repo"
	for _, tc := range []struct {
		name string
		glob string
		path string
		want bool
	}{
		{name: "double star crosses dirs", glob: "**/*.go", path: "/work/repo/internal/daemon/gotdv1/stats.pb.go", want: true},
		{name: "extension mismatch", glob: "**/*.go", path: "/work/repo/README.md", want: false},
		{name: "single star does not cross", glob: "*.go", path: "/work/repo/internal/x.go", want: false},
		{name: "single star base match", glob: "*.go", path: "/work/repo/x.go", want: true},
		{name: "brace alternation go", glob: "**/*.{go,mod}", path: "/work/repo/go.mod", want: true},
		{name: "brace alternation miss", glob: "**/*.{go,mod}", path: "/work/repo/go.sum", want: false},
		{name: "question mark", glob: "**/x?.go", path: "/work/repo/x1.go", want: true},
		{name: "root relative pattern", glob: "internal/**/*.go", path: "/work/repo/internal/a/b.go", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := watchGlobMatches(tc.glob, tc.path, root); got != tc.want {
				t.Errorf("watchGlobMatches(%q, %q) = %v, want %v", tc.glob, tc.path, got, tc.want)
			}
		})
	}
}

func TestParseWatcherGlobs_Shapes(t *testing.T) {
	globs := parseWatcherGlobs(map[string]any{
		"watchers": []any{
			map[string]any{"globPattern": "**/*.go"},
			map[string]any{"globPattern": map[string]any{"baseUri": "file:///work/repo", "pattern": "**/*.mod"}},
			map[string]any{},
		},
	})
	if len(globs) != 2 || globs[0] != "**/*.go" || globs[1] != "**/*.mod" {
		t.Fatalf("globs = %#v, want the string and RelativePattern shapes", globs)
	}
	if got := parseWatcherGlobs(nil); got != nil {
		t.Errorf("nil options must yield no globs, got %#v", got)
	}
}

// TestNotifyWatchedFiles_PrefersRegisteredWatchers pins B58's missing half: a
// server that registered a watcher must be TOLD about a changed file it does
// not hold open, while a server with no registration is left alone.
func TestNotifyWatchedFiles_PrefersRegisteredWatchers(t *testing.T) {
	mgr, sink := watcherTestManager(t)
	ctx := context.Background()

	generated := filepath.Join(mgr.rootDir, "internal", "daemon", "gotdv1", "stats.pb.go")
	if notified := mgr.NotifyWatchedFiles(ctx, generated); notified != 1 {
		t.Fatalf("notified = %d, want 1", notified)
	}
	wire := sink.String()
	if !strings.Contains(wire, didChangeWatchedFilesMethod) {
		t.Fatalf("no %s notification on the wire: %q", didChangeWatchedFilesMethod, wire)
	}
	if !strings.Contains(wire, "stats.pb.go") {
		t.Errorf("notification does not name the changed file: %q", wire)
	}

	// A file the registration does not cover must not be reported.
	before := len(sink.String())
	if notified := mgr.NotifyWatchedFiles(ctx, filepath.Join(mgr.rootDir, "README.md")); notified != 0 {
		t.Errorf("notified = %d for an unmatched file, want 0", notified)
	}
	if len(sink.String()) != before {
		t.Error("an unmatched file was announced to the server anyway")
	}
}

// TestDiagnosticFreshness_DetectsGeneratedChange pins the second half: a
// publication older than an on-disk change in the analyzed package subtree is
// stale, and the changed file is reported so the label can name it.
func TestDiagnosticFreshness_DetectsGeneratedChange(t *testing.T) {
	dir := t.TempDir()
	pkg := filepath.Join(dir, "internal", "daemon")
	sub := filepath.Join(pkg, "gotdv1")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(pkg, "cli_remote.go")
	generated := filepath.Join(sub, "stats.pb.go")
	for _, p := range []string{target, generated} {
		if err := os.WriteFile(p, []byte("package daemon\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	sink := &syncBuffer{}
	mgr := startedManager(t, dir, &fakeServerRecorder{}, sink, testSpecs)
	client := newLoopbackClient(sink)
	running := &serverClient{
		server:        &Server{client: client},
		spec:          &testSpecs[0],
		root:          dir,
		versions:      make(map[string]int),
		sent:          make(map[string]string),
		registrations: make(map[string]string),
		resultIDs:     make(map[string]string),
	}
	mgr.registerClientHandlers(client, running)
	mgr.clients["gopls|"+dir] = running

	// No publication yet: nothing to distrust.
	if stale, _ := mgr.DiagnosticFreshness(context.Background(), target); stale {
		t.Fatal("an unpublished document cannot be stale")
	}

	// Publish an error, then rewrite the GENERATED file on disk (protoc).
	client.dispatch(&rpcMessage{
		JSONRPC: "2.0",
		Method:  "textDocument/publishDiagnostics",
		Params: mustJSON(t, PublishDiagnosticsParams{
			URI:         uriFor(target),
			Version:     1,
			Diagnostics: []Diagnostic{{Message: "undefined: gotdv1.ServedRepositoryStatistics", Severity: 1}},
		}),
	})
	if stale, _ := mgr.DiagnosticFreshness(context.Background(), target); stale {
		t.Fatal("a fresh publication must not be reported stale")
	}

	later := time.Now().Add(10 * time.Millisecond)
	if err := os.WriteFile(generated, []byte("package gotdv1\n\ntype ServedRepositoryStatistics struct{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(generated, later, later); err != nil {
		t.Fatal(err)
	}

	stale, changed := mgr.DiagnosticFreshness(context.Background(), target)
	if !stale {
		t.Fatal("a generated file changed after the publication: diagnostics are stale")
	}
	if len(changed) != 1 || filepath.Base(changed[0]) != "stats.pb.go" {
		t.Fatalf("changed = %#v, want the generated file", changed)
	}
	if strings.Contains(strings.Join(changed, ","), filepath.Base(target)) {
		t.Error("the analyzed file itself must not be reported as an external change")
	}
}

// TestDiagnosticFreshness_SkipsNoiseDirs proves the scan does not treat files
// in excluded directories as evidence of staleness.
func TestDiagnosticFreshness_SkipsNoiseDirs(t *testing.T) {
	dir := t.TempDir()
	pkg := filepath.Join(dir, "pkg")
	noise := filepath.Join(pkg, "node_modules", "dep")
	if err := os.MkdirAll(noise, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(pkg, "a.go")
	if err := os.WriteFile(target, []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sink := &syncBuffer{}
	mgr := startedManager(t, dir, &fakeServerRecorder{}, sink, testSpecs)
	client := newLoopbackClient(sink)
	running := &serverClient{
		server:        &Server{client: client},
		spec:          &testSpecs[0],
		root:          dir,
		versions:      make(map[string]int),
		sent:          make(map[string]string),
		registrations: make(map[string]string),
		resultIDs:     make(map[string]string),
	}
	mgr.clients["gopls|"+dir] = running
	client.dispatch(&rpcMessage{
		JSONRPC: "2.0",
		Method:  "textDocument/publishDiagnostics",
		Params: mustJSON(t, PublishDiagnosticsParams{
			URI:         uriFor(target),
			Version:     1,
			Diagnostics: []Diagnostic{{Message: "boom", Severity: 1}},
		}),
	})
	later := time.Now().Add(10 * time.Millisecond)
	noiseFile := filepath.Join(noise, "index.go")
	if err := os.WriteFile(noiseFile, []byte("package dep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(noiseFile, later, later); err != nil {
		t.Fatal(err)
	}
	if stale, changed := mgr.DiagnosticFreshness(context.Background(), target); stale {
		t.Errorf("files under an excluded directory must not mark diagnostics stale: %#v", changed)
	}
}

// TestScanChangedFiles_RespectsDepthAndLimit bounds the walk.
func TestScanChangedFiles_RespectsDepthAndLimit(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b", "c", "d")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	since := time.Now()
	past := since.Add(-time.Hour)
	near := filepath.Join(root, "a", "near.go")
	tooDeep := filepath.Join(root, "a", "b", "c", "d", "deep.go")
	for _, p := range []string{near, tooDeep} {
		if err := os.WriteFile(p, []byte("package a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}
	future := since.Add(time.Minute)
	if err := os.Chtimes(near, future, future); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tooDeep, future, future); err != nil {
		t.Fatal(err)
	}

	changed, incomplete := scanChangedFiles(filepath.Join(root, "a"), "", since, []string{".go"})
	if incomplete {
		t.Error("a small tree must not report a truncated scan")
	}
	if len(changed) != 1 || filepath.Base(changed[0]) != "near.go" {
		t.Fatalf("changed = %#v, want only the file within the scan depth", changed)
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}
