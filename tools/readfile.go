// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pijalu/goa/docs"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
	"github.com/pijalu/goa/internal/ansi"
)

// ReadFileTool reads file contents with line range support, binary detection,
// and truncation. It resolves paths through the WorktreeManager.
type ReadFileTool struct {
	WorktreeMgr *internal.WorktreeManager
	Config      ReadFileConfig
	// LSPManager, when set, is notified (touchFile) after a successful file
	// read so the language server has the file open and its diagnostics stay
	// fresh — matching OpenCode's read→lsp.touchFile link. Errors are ignored:
	// a read must never fail because LSP is unavailable.
	LSPManager LSPDocumentManager
	// dedup is the E1.3 read-dedup ring (ENHANCE.md): sha256 hashes of rendered
	// read results, so a byte-identical repeat read returns a short hint
	// instead of re-sending the full content into an append-only context.
	// Lazily initialised on first use; safe for concurrent reads.
	dedup     *readDedupStore
	dedupOnce sync.Once
}

// Schema returns the tool schema for read.
func (t *ReadFileTool) Schema() agentic.ToolSchema {
	return agentic.ToolSchema{
		Name:        "read",
		Description: "Read a file.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "file path",
				},
				"start_line": map[string]any{
					"type":        "integer",
					"description": "first line",
				},
				"end_line": map[string]any{
					"type":        "integer",
					"description": "last line",
				},
				"max_lines": map[string]any{
					"type":        "integer",
					"description": "max lines (default: 500, max: 4096)",
				},
				"max_bytes": map[string]any{
					"type":        "integer",
					"description": "max bytes (default: 50000)",
				},
				"show_numbers": map[string]any{
					"type":        "boolean",
					"description": "show line numbers (default: true)",
				},
				"include_image": map[string]any{
					"type":        "boolean",
					"description": "attach image",
				},
			},
			"required": []string{"path"},
		},
	}
}

// readFileParams holds the parsed input for ReadFileTool.
type readFileParams struct {
	Path         string `json:"path"`
	StartLine    int    `json:"start_line"`
	EndLine      int    `json:"end_line"`
	MaxLines     int    `json:"max_lines"`
	MaxBytes     int    `json:"max_bytes"`
	ShowNumbers  *bool  `json:"show_numbers"`
	IncludeImage bool   `json:"include_image"`
}

// showNumbers returns the effective show_numbers value.
func (p readFileParams) showNumbers() bool {
	if p.ShowNumbers == nil {
		return true
	}
	return *p.ShowNumbers
}

// Execute reads the file at the given path. Paths with the goa:// scheme are
// resolved against Goa's embedded documentation instead of the filesystem.
func (t *ReadFileTool) Execute(input string) (string, error) {
	result, err := t.ExecuteWithResult(input)
	return result.Output, err
}

// ExecuteWithResult returns ordinary read output, or an image attachment when
// include_image explicitly requests one. Attachment paths are encoded later by
// the active provider's existing image pipeline.
func (t *ReadFileTool) ExecuteWithResult(input string) (agentic.ToolResult, error) {
	p, err := t.parseParams(input)
	if err != nil {
		return agentic.ToolResult{}, err
	}

	if docName, ok := parseGoaDocPath(p.Path); ok {
		data, err := docs.Get(docName)
		if err != nil {
			return agentic.ToolResult{}, &internal.ToolError{
				Tool: "read", Type: "read_error",
				Detail:   fmt.Sprintf("Error reading %s: documentation not found: %s", p.Path, docName),
				HintText: "Use a goa://DOCNAME URL from <goa_documentation> (for configuration help use read on goa://CONFIGURATION).",
			}
		}
		docPath := goaDocDisplayPath(docName)
		return agentic.ToolResult{Output: t.renderFile(docPath, []byte(data), p)}, nil
	}

	resolvedPath, err := ResolveToolPath(t.WorktreeMgr, p.Path)
	if err != nil {
		return agentic.ToolResult{}, t.readFileError(p.Path, err)
	}

	if err := t.syncWorktree(resolvedPath); err != nil {
		return agentic.ToolResult{}, t.worktreeSyncError(err)
	}

	// If the path is a directory, return a listing instead of an error.
	if fi, statErr := os.Stat(resolvedPath); statErr == nil && fi.IsDir() {
		output, err := t.readDir(resolvedPath)
		return agentic.ToolResult{Output: output}, err
	}

	targetPath, data, err := t.readFile(resolvedPath, p.Path)
	if err != nil {
		return agentic.ToolResult{}, err
	}
	if p.IncludeImage {
		mime := schema.SniffImageMime(data)
		if mime == "" {
			return agentic.ToolResult{}, &internal.ToolError{
				Tool: "read", Type: "invalid_image",
				Detail:   "The file content is not a supported PNG, JPEG, GIF, or WebP image.",
				HintText: "Set include_image to false to read a text file, or provide a supported image.",
			}
		}
		return agentic.ToolResult{
			Output: fmt.Sprintf("Image content\nMIME type: %s\nSize: %d bytes", mime, len(data)),
			Images: []string{targetPath},
		}, nil
	}

	// touchFile: keep the language server's view of this file fresh on read
	// (OpenCode read→lsp.touchFile). Best-effort: never fail the read on LSP.
	t.touchLSP(targetPath, data)

	rendered := t.renderFile(targetPath, data, p)
	if targetPath != resolvedPath {
		return agentic.ToolResult{Output: fmt.Sprintf("Note: file not found, used closest match: %s\n%s", targetPath, rendered)}, nil
	}
	return agentic.ToolResult{Output: t.maybeDedup(targetPath, rendered, p)}, nil
}

// maybeDedup implements the E1.3 read-dedup guard: when enabled and this exact
// rendered result was already returned this session, return a short hint
// instead of the content. Otherwise record the content hash and return it.
// The check runs AFTER rendering so the hash covers the exact bytes the model
// would receive (line numbers, truncation), keeping different ranges and
// changed files distinct. Never applied to directory listings, binary results,
// or goa:// docs (those paths return before this point).
func (t *ReadFileTool) maybeDedup(path, rendered string, p readFileParams) string {
	if !FileToolDedupEnabled(t.Config) {
		return rendered
	}
	t.dedupOnce.Do(func() { t.dedup = &readDedupStore{} })
	if t.dedup.seenOrAdd(hashRenderedRead(rendered)) {
		return dedupHint(path, len(splitLines(string(rendered))), len(rendered))
	}
	return rendered
}

// touchLSP notifies the LSP manager that a file was read, opening/updating the
// document on its server. Best-effort: errors are swallowed so a read never
// fails because the language server is unavailable. The manager's DidChange
// NEVER blocks the read on a server start — servers spawn asynchronously and
// the touch is dropped (self-healed by the next touch) while one is starting
// (Read stuck: two parallel reads of Python files parked ~55s on a
// synchronous cold pyright/npx spawn).
func (t *ReadFileTool) touchLSP(path string, data []byte) {
	if t.LSPManager == nil {
		return
	}
	// DidChange opens the document when it is not open yet (manager handles
	// first-open), so a single call covers both fresh and already-open files.
	_ = t.LSPManager.DidChange(context.Background(), path, string(data))
}

// parseParams parses and validates the tool input.
func (t *ReadFileTool) parseParams(input string) (readFileParams, error) {
	var p readFileParams
	if err := json.Unmarshal([]byte(input), &p); err != nil {
		return p, &internal.ToolError{
			Tool: "read", Type: "invalid_input",
			Detail:   fmt.Sprintf("Cannot parse parameters: %v", err),
			HintText: "Ensure your input is valid JSON with the required fields.",
		}
	}
	if p.Path == "" {
		return p, &internal.ToolError{
			Tool: "read", Type: "missing_path",
			Detail: "No path provided", HintText: "Provide a file path in the 'path' field.",
		}
	}
	p.Path = NormalizeFileToolPath(p.Path)
	if p.StartLine == 0 {
		p.StartLine = 1
	}
	if p.MaxLines == 0 {
		p.MaxLines = 500
	}
	if p.MaxLines > maxReadFileLines {
		p.MaxLines = maxReadFileLines
	}
	if p.MaxBytes == 0 {
		p.MaxBytes = defaultReadMaxBytes
	}
	return p, nil
}

// readFile reads the resolved file, falling back to a fuzzy match when the
// file does not exist and fuzzy matching is enabled. It returns the actual
// path read and the file contents.
func (t *ReadFileTool) readFile(resolvedPath, originalPath string) (string, []byte, error) {
	targetPath, data, err := ReadFileWithFuzzyFallback(t.Config, resolvedPath, originalPath)
	if err != nil {
		return "", nil, t.readFileError(originalPath, err)
	}
	return targetPath, data, nil
}

// readDir lists the contents of a directory for the agent instead of
// returning a "is a directory" error. The listing shows one entry per
// line with a trailing / for subdirectories.
func (t *ReadFileTool) readDir(path string) (string, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return "", t.readFileError(path, err)
	}

	displayPath := shortenPath(path)
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "read directory %s\n", displayPath)
	fmt.Fprintf(&buf, "[directory: %d entries]\n", len(entries))

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			buf.WriteString(name + "/\n")
		} else {
			buf.WriteString(name + "\n")
		}
	}

	return strings.TrimRight(buf.String(), "\n"), nil
}

// shortenPath replaces the home directory prefix with ~ for display.
func shortenPath(path string) string {
	home, ok := internal.GoaHome()
	if !ok {
		return path
	}
	if strings.HasPrefix(path, home) {
		return "~" + path[len(home):]
	}
	return path
}

// renderFile formats file contents for the agent, applying binary detection,
// line-range clamping, and byte truncation. It always reports file metadata
// so the LLM can tell a successful read from a failure, even when truncated.
func (t *ReadFileTool) renderFile(path string, data []byte, p readFileParams) string {
	if isBinary(data) {
		return formatBinaryResult(path, len(data))
	}

	content := string(data)
	totalBytes := len(data)
	lines := splitLines(content)
	totalLines := len(lines)
	if totalLines == 0 {
		return t.formatOutput(path, nil, 0, 0, totalBytes, p.MaxLines, p.MaxBytes, p.showNumbers(), false, "")
	}

	startLine, endLine := clampLineRange(p.StartLine, p.EndLine, totalLines, p.MaxLines)
	selected := lines[startLine-1 : endLine]
	lineTruncated := false
	if len(selected) > p.MaxLines {
		selected = selected[:p.MaxLines]
		lineTruncated = true
	}

	// Apply byte limit to the selected content lines (excluding header/footer).
	renderedContent := renderReadLines(selected, startLine, p.showNumbers())
	byteTruncated := false
	if len(renderedContent) > p.MaxBytes {
		trunc := TruncateHead(renderedContent, p.MaxLines, p.MaxBytes)
		selected = splitLines(trunc.Content)
		byteTruncated = true
	}

	truncated := lineTruncated || byteTruncated
	reason := ""
	if lineTruncated {
		reason = "lines"
	} else if byteTruncated {
		reason = "bytes"
	}
	return t.formatOutput(path, selected, startLine, totalLines, totalBytes, p.MaxLines, p.MaxBytes, p.showNumbers(), truncated, reason)
}

// renderReadLines renders the selected content lines, optionally with line
// numbers, without the header or footer. File content is untrusted: lines are
// cleaned so raw ESC bytes never execute in the terminal when the read result
// renders (or echoed by the model).
func renderReadLines(selected []string, startLine int, showNumbers bool) string {
	var buf bytes.Buffer
	for i, line := range selected {
		line = ansi.Clean(line)
		if showNumbers {
			fmt.Fprintf(&buf, "%6d  %s\n", startLine+i, line)
		} else {
			buf.WriteString(line)
			buf.WriteByte('\n')
		}
	}
	return buf.String()
}

func (t *ReadFileTool) syncWorktree(resolvedPath string) error {
	if t.WorktreeMgr == nil {
		return nil
	}
	// The worktree is derived from the path being read, not from ambient state:
	// several sessions can hold worktrees at once, and a read must sync against
	// the tree it actually landed in (B58).
	worktreePath := t.WorktreeMgr.WorktreeRootFor(resolvedPath)
	if worktreePath == "" {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() { errCh <- LazySyncFromMain(t.WorktreeMgr, worktreePath, resolvedPath) }()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		return fmt.Errorf("worktree sync timed out")
	}
}

func (t *ReadFileTool) worktreeSyncError(err error) *internal.ToolError {
	return &internal.ToolError{
		Tool: "read", Type: "worktree_sync",
		Detail:   fmt.Sprintf("Worktree sync failed: %v", err),
		HintText: "Check worktree state or retry without worktree isolation.",
	}
}

func (t *ReadFileTool) readFileError(path string, err error) *internal.ToolError {
	if os.IsNotExist(err) {
		return &internal.ToolError{
			Tool: "read", Type: "file_not_found",
			Detail:   fmt.Sprintf("File not found: %s", path),
			HintText: "Check the file path and try again. Use search to find the correct path.",
		}
	}
	if os.IsPermission(err) {
		return &internal.ToolError{
			Tool: "read", Type: "permission_denied",
			Detail:   fmt.Sprintf("Permission denied: %s", path),
			HintText: "Check file permissions or run as a different user.",
		}
	}
	return &internal.ToolError{
		Tool: "read", Type: "read_error",
		Detail:   fmt.Sprintf("Error reading %s: %v", path, err),
		HintText: "Ensure the file is accessible and try again.",
	}
}

// maxReadFileLines is the hard upper bound for max_lines to prevent
// enormous tool outputs from stalling the agent.
const maxReadFileLines = 4096

// defaultReadMaxBytes is the default byte cap for a single read result.
// DEFAULT_MAX_BYTES ensures read results fit comfortably in the
// agent context window.
const defaultReadMaxBytes = 50 * 1024

func (t *ReadFileTool) formatOutput(path string, selected []string, startLine, totalLines, totalBytes, maxLines, maxBytes int, showNumbers, truncated bool, truncReason string) string {
	var buf bytes.Buffer
	endLine := startLine + len(selected) - 1
	if endLine < startLine {
		endLine = startLine
	}
	displayPath := shortenPath(path)
	fmt.Fprintf(&buf, "read file %s:%d:%d\n", displayPath, startLine, endLine)
	fmt.Fprintf(&buf, "[file: %d lines, %d bytes]\n", totalLines, totalBytes)
	if truncated {
		switch truncReason {
		case "lines":
			fmt.Fprintf(&buf, "[read size is limited to %d lines; use max_lines or a range for more]\n", maxLines)
		case "bytes":
			fmt.Fprintf(&buf, "[read size is limited to %d bytes; use max_bytes or a range for more]\n", maxBytes)
		default:
			fmt.Fprintln(&buf, "[read result truncated; use a range for more]")
		}
	}
	buf.WriteString(renderReadLines(selected, startLine, showNumbers))
	remaining := totalLines - (startLine + len(selected) - 1)
	if remaining < 0 {
		remaining = 0
	}
	if truncated {
		fmt.Fprintf(&buf, "(end — %d lines shown, %d remaining; output truncated)\n", len(selected), remaining)
	} else if remaining > 0 {
		fmt.Fprintf(&buf, "(end — %d lines shown, %d remaining)\n", len(selected), remaining)
	} else {
		fmt.Fprintf(&buf, "(end — %d lines shown)\n", len(selected))
	}
	return buf.String()
}

// splitLines splits text into lines, removing the trailing empty line if present.
func splitLines(text string) []string {
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// clampLineRange adjusts start/end lines to valid ranges.
//
// The returned start is always a usable 1-based line index, even for an empty
// document (totalLines == 0 → 1,0). Every caller slices lines[start-1:end], so
// a 0 start turns into lines[-1:end] and panics with "slice bounds out of
// range [-1:]" (B59: a webfetch response that converted to no text).
func clampLineRange(startLine, endLine, totalLines, maxLines int) (int, int) {
	if startLine < 1 {
		startLine = 1
	}
	if endLine <= 0 || endLine > totalLines {
		endLine = totalLines
	}
	if startLine > endLine {
		startLine = endLine
	}
	if startLine < 1 {
		startLine = 1
	}
	return startLine, endLine
}

// IsRetryable returns false — file read errors are deterministic.
func (t *ReadFileTool) IsRetryable(err error) bool {
	return false
}

// Access returns ReadPath for the file being read.
func (t *ReadFileTool) Access(input string) ToolAccess {
	var p readFileParams
	if err := json.Unmarshal([]byte(input), &p); err != nil {
		return ToolAccess{}
	}
	return ToolAccess{ReadPaths: []string{p.Path}}
}

// ShortDoc returns the short description.
//
//go:embed readfile.short.md readfile.long.md
var readfileDocs embed.FS

func (t *ReadFileTool) ShortDoc() string { return readDoc(readfileDocs, "readfile.short.md") }
func (t *ReadFileTool) LongDoc() string  { return readDoc(readfileDocs, "readfile.long.md") }
func (t *ReadFileTool) Examples() []string {
	return []string{
		`{"path": "src/main.go"}`,
		`{"path": "src/auth.go", "start_line": 10, "end_line": 30}`,
		`{"path": "README.md", "max_lines": 50}`,
		`{"path": "goa://docs/SKILLS.md"}`,
	}
}

// parseGoaDocPath extracts a documentation name from a goa:// URL.
// It delegates to the docs package so URL parsing is centralized.
func parseGoaDocPath(path string) (string, bool) {
	return docs.ParseGoaURL(path)
}

// goaDocDisplayPath returns a canonical display path for an embedded doc.
func goaDocDisplayPath(name string) string {
	return "goa://docs/" + name + ".md"
}

// isBinary checks if data contains null bytes (simple binary detection).
func isBinary(data []byte) bool {
	checkLen := 8192
	if len(data) < checkLen {
		checkLen = len(data)
	}
	return bytes.IndexByte(data[:checkLen], 0) >= 0
}

// formatBinaryResult returns a message for binary files.
func formatBinaryResult(path string, size int) string {
	return fmt.Sprintf("[binary file: %s, %d bytes — not readable as text]", filepath.Base(path), size)
}
