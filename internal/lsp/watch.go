// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package lsp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Watched-file support (workspace/didChangeWatchedFiles).
//
// A language server registers file watchers to learn about files that are NOT
// under the client's didOpen/didChange overlay: generated code (protoc,
// stringer, codegen scripts), files rewritten by a shell command, anything
// another process touched. Goa acknowledged those registrations but never sent
// a notification, so a server that had already analyzed a package kept
// reporting phantom errors ("undefined: <generated symbol>") that no compiler
// reproduced, while `go build`/`go test` compiled the same tree fine (B58).
//
// Two halves live here: sending the notification, and an honest freshness
// check so a stale set is never presented as current.

const (
	// didChangeWatchedFilesMethod is the LSP notification carrying on-disk
	// file changes to a server that registered a watcher.
	didChangeWatchedFilesMethod = "workspace/didChangeWatchedFiles"
	// fileChangeChanged is LSP FileChangeType.Changed. Goa only reports
	// content changes: a delete/create pair is delivered as two changed
	// events, which every server treats as "re-read this file".
	fileChangeChanged = 2
	// staleScanDepth bounds how far below the analyzed file's directory the
	// freshness scan looks. Two levels cover a package plus its generated
	// sub-packages (the protoc layout: pkg/foo + pkg/foo/foov1/*.pb.go)
	// without walking the whole module.
	staleScanDepth = 2
	// staleScanFileLimit caps files visited by one freshness scan so a huge
	// tree cannot turn a tool call into a filesystem walk.
	staleScanFileLimit = 20000
)

// watchedFileChange is one entry of a didChangeWatchedFiles notification.
type watchedFileChange struct {
	URI  string `json:"uri"`
	Type int    `json:"type"`
}

type didChangeWatchedFilesParams struct {
	Changes []watchedFileChange `json:"changes"`
}

// watcherRegistration is one acknowledged dynamic file-watcher registration.
type watcherRegistration struct {
	ID    string
	Globs []string
}

// watchGlobCache memoises compiled globs: a scan matches every candidate file
// against every registered glob, so compilation must not happen per file.
var watchGlobCache sync.Map // glob string → *regexp.Regexp

// globToRegexp translates an LSP file-watcher glob into a regular expression.
// `**` crosses directory separators, `*` and `?` do not, and `{a,b}` is an
// alternation — the subset gopls, pyright and tsserver actually register.
func globToRegexp(glob string) *regexp.Regexp {
	if cached, ok := watchGlobCache.Load(glob); ok {
		re, _ := cached.(*regexp.Regexp)
		return re
	}
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(glob); i++ {
		switch glob[i] {
		case '*':
			i = writeGlobStar(&b, glob, i)
		case '?':
			b.WriteString("[^/]")
		case '{':
			i = writeGlobAlternation(&b, glob, i)
		default:
			b.WriteString(regexp.QuoteMeta(string(glob[i])))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		re = nil
	}
	watchGlobCache.Store(glob, re)
	return re
}

// writeGlobStar writes the regexp for a `*` or `**` run starting at index i and
// returns the index of its last byte.
func writeGlobStar(b *strings.Builder, glob string, i int) int {
	if i+1 >= len(glob) || glob[i+1] != '*' {
		b.WriteString("[^/]*")
		return i
	}
	i++
	if i+1 < len(glob) && glob[i+1] == '/' {
		// "**/" also matches zero directories.
		b.WriteString("(?:[^/]+/)*")
		return i + 1
	}
	b.WriteString(".*")
	return i
}

// writeGlobAlternation writes the regexp for a `{a,b}` group starting at index i
// and returns the index of its closing brace (or of the literal `{` when the
// group is unterminated).
func writeGlobAlternation(b *strings.Builder, glob string, i int) int {
	end := strings.IndexByte(glob[i:], '}')
	if end < 0 {
		b.WriteString(regexp.QuoteMeta("{"))
		return i
	}
	alternatives := strings.Split(glob[i+1:i+end], ",")
	b.WriteString("(?:")
	for j, alt := range alternatives {
		if j > 0 {
			b.WriteString("|")
		}
		b.WriteString(regexp.QuoteMeta(alt))
	}
	b.WriteString(")")
	return i + end
}

// watchGlobMatches reports whether a server's glob matches path. The pattern is
// tried against the absolute path and the workspace-relative path: servers
// register workspace-relative patterns ("**/*.go"), and a bare basename is not
// a fallback — `*.go` must not match a file several directories deep.
func watchGlobMatches(glob, path, root string) bool {
	re := globToRegexp(glob)
	if re == nil {
		return false
	}
	if re.MatchString(filepath.ToSlash(path)) {
		return true
	}
	if root == "" {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return re.MatchString(filepath.ToSlash(rel))
}

// parseWatcherGlobs extracts glob patterns from a didChangeWatchedFiles
// registration's registerOptions. Both the string and the RelativePattern
// (baseUri + pattern) shapes are accepted; anything unrecognised is ignored.
func parseWatcherGlobs(raw any) []string {
	if raw == nil {
		return nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var opts struct {
		Watchers []struct {
			GlobPattern json.RawMessage `json:"globPattern"`
		} `json:"watchers"`
	}
	if err := json.Unmarshal(data, &opts); err != nil {
		return nil
	}
	globs := make([]string, 0, len(opts.Watchers))
	for _, w := range opts.Watchers {
		if len(w.GlobPattern) == 0 {
			continue
		}
		var simple string
		if err := json.Unmarshal(w.GlobPattern, &simple); err == nil {
			if simple != "" {
				globs = append(globs, simple)
			}
			continue
		}
		var relative struct {
			Pattern string `json:"pattern"`
		}
		if err := json.Unmarshal(w.GlobPattern, &relative); err == nil && relative.Pattern != "" {
			globs = append(globs, relative.Pattern)
		}
	}
	return globs
}

// recordWatcher stores a file-watcher registration so notifications can be
// addressed to the servers that asked for them.
func (c *serverClient) recordWatcher(id string, globs []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.watchers = append(c.watchers, watcherRegistration{ID: id, Globs: globs})
}

// dropWatcher forgets a file-watcher registration.
func (c *serverClient) dropWatcher(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	kept := c.watchers[:0]
	for _, w := range c.watchers {
		if w.ID != id {
			kept = append(kept, w)
		}
	}
	c.watchers = kept
}

// watchedChanges returns the didChangeWatchedFiles entries this client should
// receive for paths: one Changed entry per path matched by a registered glob.
// Paths no registration covers are omitted — a server that did not ask for a
// file must not be spammed with it.
func (c *serverClient) watchedChanges(paths []string) []watchedFileChange {
	c.mu.Lock()
	registrations := append([]watcherRegistration(nil), c.watchers...)
	root := c.root
	c.mu.Unlock()
	if len(registrations) == 0 {
		return nil
	}
	var changes []watchedFileChange
	for _, path := range paths {
		for _, reg := range registrations {
			matched := false
			for _, glob := range reg.Globs {
				if watchGlobMatches(glob, path, root) {
					matched = true
					break
				}
			}
			if matched {
				changes = append(changes, watchedFileChange{URI: uriFor(path), Type: fileChangeChanged})
				break
			}
		}
	}
	return changes
}

// DidChangeWatchedFiles sends workspace/didChangeWatchedFiles.
func (c *Client) DidChangeWatchedFiles(params didChangeWatchedFilesParams) error {
	return c.notify(didChangeWatchedFilesMethod, params)
}

// runningClients returns a snapshot of the running clients.
func (m *Manager) runningClients() []*serverClient {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*serverClient, 0, len(m.clients))
	for _, c := range m.clients {
		out = append(out, c)
	}
	return out
}

// NotifyWatchedFiles tells every server with a matching watcher registration
// that these files changed on disk. It returns the number of servers notified,
// so a caller can tell "the server knows" from "nobody was listening".
//
// This is the channel for changes the structured tools did not make: a
// didChange only reaches documents the server holds open, and generated files
// are typically never opened.
func (m *Manager) NotifyWatchedFiles(ctx context.Context, paths ...string) int {
	if m == nil || !m.Started() || len(paths) == 0 || ctx.Err() != nil {
		return 0
	}
	notified := 0
	for _, c := range m.runningClients() {
		changes := c.watchedChanges(paths)
		if len(changes) == 0 {
			continue
		}
		if err := c.server.Client().DidChangeWatchedFiles(didChangeWatchedFilesParams{Changes: changes}); err != nil {
			continue
		}
		notified++
	}
	return notified
}

// DiagnosticFreshness reports whether the diagnostics published for path
// predate an on-disk change to the sources the server analyzes for it, and
// which files changed. A published set that no later disk state contradicts is
// fresh; an unpublished document has nothing to distrust and is also fresh.
//
// Scope: the file's own directory subtree, staleScanDepth levels deep, limited
// to the extensions the owning server handles. A truncated scan reports fresh —
// staleness is only claimed with evidence.
func (m *Manager) DiagnosticFreshness(ctx context.Context, path string) (bool, []string) {
	if m == nil {
		return false, nil
	}
	snapshot := m.diags.Snapshot(uriFor(path))
	if !snapshot.Published || snapshot.At.IsZero() {
		return false, nil
	}
	client := m.clientFor(path)
	if client == nil {
		return false, nil
	}
	extensions := client.spec.Extensions
	changed, _ := scanChangedFiles(filepath.Dir(path), path, snapshot.At, extensions)
	return len(changed) > 0, changed
}

// staleScan is one bounded walk for sources modified after a publication.
type staleScan struct {
	exclude    string
	since      time.Time
	exts       map[string]bool
	changed    []string
	visited    int
	incomplete bool
}

// scanChangedFiles returns files under dir (bounded depth, matching
// extensions, excluding skip) modified after since. The bool reports whether
// the walk hit staleScanFileLimit and is therefore incomplete.
func scanChangedFiles(dir, exclude string, since time.Time, extensions []string) ([]string, bool) {
	scan := &staleScan{exclude: exclude, since: since, exts: extensionSet(extensions)}
	scan.walk(dir, 0)
	sort.Strings(scan.changed)
	return scan.changed, scan.incomplete
}

// extensionSet lower-cases the extensions a server handles.
func extensionSet(extensions []string) map[string]bool {
	set := make(map[string]bool, len(extensions))
	for _, ext := range extensions {
		set[strings.ToLower(ext)] = true
	}
	return set
}

// walk visits dir down to staleScanDepth, stopping as soon as the file budget
// is spent. It returns false when the walk was cut short.
func (s *staleScan) walk(dir string, depth int) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return true
	}
	for _, entry := range entries {
		if !s.visit(dir, entry, depth) {
			return false
		}
	}
	return true
}

// visit handles one directory entry, recursing for directories that are within
// the depth budget and not excluded.
func (s *staleScan) visit(dir string, entry os.DirEntry, depth int) bool {
	full := filepath.Join(dir, entry.Name())
	if entry.IsDir() {
		if depth >= staleScanDepth || skipScanDir(entry.Name()) {
			return true
		}
		return s.walk(full, depth+1)
	}
	return s.visitFile(entry, full)
}

// visitFile records full when it is a relevant source file modified after the
// publication. It returns false once the file budget is spent.
func (s *staleScan) visitFile(entry os.DirEntry, full string) bool {
	s.visited++
	if s.visited > staleScanFileLimit {
		s.incomplete = true
		return false
	}
	if full == s.exclude {
		return true
	}
	if len(s.exts) > 0 && !s.exts[strings.ToLower(filepath.Ext(entry.Name()))] {
		return true
	}
	info, err := entry.Info()
	if err != nil || !info.ModTime().After(s.since) {
		return true
	}
	s.changed = append(s.changed, full)
	return true
}

// skipScanDir lists directories the freshness scan never descends into.
func skipScanDir(name string) bool {
	switch name {
	case ".git", ".goa", "node_modules", "vendor", "target", "__pycache__", ".venv":
		return true
	}
	return false
}
