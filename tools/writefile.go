// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/lsp"
)

// WriteFileTool creates or overwrites a file with the given content.
//
// IMPORTANT: write MUST NOT use fuzzy filename matching. Fuzzy path
// resolution can redirect writes to the wrong file, causing irreversible
// data loss. Unlike edit/read which handle existing files, write's
// destructive nature requires exact path fidelity.
// (LSP diagnostics formatting/collection lives in tools/lsp_diagnostics.go.)

// LSPDiagnostic is the subset of an LSP diagnostic surfaced to tool output.
// Severity follows LSP: 1=Error, 2=Warning, 3=Info, 4=Hint. Line/Col are 0-indexed.
// LSPDocumentManager is the subset of the LSP manager used by file tools.
type LSPDocumentManager interface {
	OpenDocument(ctx context.Context, path, text string) error
	DidChange(ctx context.Context, path, text string) error
	// DiagnosticsFor returns the latest diagnostics published for path, or nil.
	DiagnosticsFor(ctx context.Context, path string) []lsp.Diagnostic
	// ServerIDFor returns the id of the server handling path (e.g. "gopls",
	// "pyright"), or "" when the file type has no server. Used to label the
	// diagnostics block with its actual source.
	ServerIDFor(path string) string
}

// boundedDiagnosticWaiter is implemented by the production manager. Keeping
// this optional preserves compatibility with lightweight tool fakes.
type boundedDiagnosticWaiter interface {
	WaitDiagnostics(context.Context, string) lsp.DiagnosticSnapshot
}

type WriteFileTool struct {
	WorktreeMgr  *internal.WorktreeManager
	ProjectDir   string
	BackupStager *BackupStager
	// FileChangeNotifier, when set, is called after every successful file
	// write with the resolved (absolute) path. Tools like SmartSearch use
	// this to trigger background index updates.
	FileChangeNotifier func(path string)
	// LSPManager, when set, is notified of the new document and diagnostics
	// are queried after a short delay.
	LSPManager LSPDocumentManager
}

// Schema returns the tool schema for write.
func (t *WriteFileTool) Schema() agentic.ToolSchema {
	return agentic.ToolSchema{
		Name:        "write",
		Description: "Write a file.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "file path",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "complete file content; overwrites the file (nothing is merged or appended)",
				},
			},
			"required": []string{"path", "content"},
		},
	}
}

// writeFileParams holds the parsed input for WriteFileTool.
type writeFileParams struct {
	Path       string `json:"path"`
	Content    string `json:"content"`
	CreateDirs *bool  `json:"create_dirs"`
}

// Execute writes content to a file.
func (t *WriteFileTool) Execute(input string) (string, error) {
	p, err := parseWriteFileParams(input)
	if err != nil {
		return "", err
	}

	resolvedPath, originalPath, err := ResolveFileToolPath(t.WorktreeMgr, p.Path)
	if err != nil {
		return "", &internal.ToolError{
			Tool: "write", Type: "protected_path",
			Detail:   fmt.Sprintf("Cannot write to %q", p.Path),
			HintText: "Choose a path outside .goa/ and .git/ directories.",
		}
	}

	// Use Content verbatim. JSON unmarshalling already resolved every escape
	// sequence the model intended: a real newline arrived as JSON "\n", a
	// literal backslash+n (e.g. a Go/Python source escape such as "\n", a regex
	// \n, a printf "%s\n") arrived as JSON "\\n". Re-interpreting escapes here
	// would silently corrupt written code — e.g. `fmt.Println("hi\n")` would be
	// turned into a broken multi-line string literal.
	content := p.Content
	if err := t.ensureParentDirs(resolvedPath, p.CreateDirs); err != nil {
		return "", err
	}

	t.stageIfExists(resolvedPath)

	// Verified write (Issue 3): write, then read the file back and compare. A
	// write tool that reports success while the bytes never landed hands the
	// model a file that does not exist as described, so a read-back mismatch
	// fails the call instead of returning a preview.
	if err := WriteFileVerified(resolvedPath, []byte(content), 0644); err != nil {
		if verifyFailed(err) {
			return "", writeVerifyFailedError("write", resolvedPath, len(content), err)
		}
		return "", formatWriteError(originalPath, err)
	}

	if t.FileChangeNotifier != nil {
		t.FileChangeNotifier(resolvedPath)
	}
	diagBlock := t.lspDiagnostics(context.Background(), resolvedPath, content, true)

	preview := buildWritePreview(originalPath, resolvedPathNote(resolvedPath, originalPath), content)
	if diagBlock != "" {
		preview += diagBlock
	}
	return preview, nil
}

// lspDiagnostics notifies the LSP server of a document change (open or edit)
// and returns a formatted diagnostics block for the tool result. Every file
// type is forwarded — the manager itself selects the right server per file
// and no-ops unsupported extensions (Issue LSP: LSP must cover ALL
// supported files, not just .go). The notification never blocks the tool on a
// server start (manager spawns asynchronously); diagnostics appear once the
// server is up and has processed the document. The open flag selects DidOpen
// (write) vs DidChange (edit).
func (t *WriteFileTool) lspDiagnostics(ctx context.Context, resolvedPath, content string, open bool) string {
	if t.LSPManager == nil {
		return ""
	}
	if t.LSPManager.ServerIDFor(resolvedPath) == "" {
		return "" // no language server handles this file type
	}
	if open {
		_ = t.LSPManager.OpenDocument(ctx, resolvedPath, content)
	} else {
		_ = t.LSPManager.DidChange(ctx, resolvedPath, content)
	}
	var report lspDiagnosticReport
	if waiter, ok := t.LSPManager.(boundedDiagnosticWaiter); ok {
		waitCtx, cancel := context.WithTimeout(ctx, lspPollTimeout)
		snap := waiter.WaitDiagnostics(waitCtx, resolvedPath)
		cancel()
		report.Items = snap.Diagnostics
	} else {
		// Compatibility path for test/custom managers without lifecycle state.
		report.Items = collectLSPDiagnostics(ctx, t.LSPManager, resolvedPath)
	}
	// A publication can still predate an on-disk change to a file the server
	// does not hold open (generated code, a shell rewrite): label it instead of
	// reporting it as a current error.
	if freshness, ok := t.LSPManager.(lspFreshness); ok && len(report.Items) > 0 {
		if stale, changed := freshness.DiagnosticFreshness(ctx, resolvedPath); stale {
			report.Stale, report.Changed = true, changed
			if watcher, ok := t.LSPManager.(lspWatcher); ok {
				watcher.NotifyWatchedFiles(ctx, changed...)
			}
		}
	}
	return formatLSPDiagnosticReport(resolvedPath, report, t.LSPManager.ServerIDFor(resolvedPath))
}

func parseWriteFileParams(input string) (writeFileParams, error) {
	var p writeFileParams
	if err := json.Unmarshal([]byte(input), &p); err != nil {
		return writeFileParams{}, &internal.ToolError{
			Tool: "write", Type: "invalid_input",
			Detail:   fmt.Sprintf("Cannot parse parameters: %v", err),
			HintText: "Ensure your input is valid JSON with the required fields.",
		}
	}
	if p.Path == "" {
		return writeFileParams{}, &internal.ToolError{
			Tool: "write", Type: "missing_path",
			Detail: "No path provided", HintText: "Provide a file path in the 'path' field.",
		}
	}
	if p.CreateDirs == nil {
		p.CreateDirs = boolPtr(true)
	}
	return p, nil
}

func boolPtr(b bool) *bool {
	return &b
}

func (t *WriteFileTool) ensureParentDirs(resolvedPath string, createDirs *bool) error {
	if createDirs == nil || !*createDirs {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(resolvedPath), 0755); err != nil {
		return &internal.ToolError{
			Tool: "write", Type: "mkdir_failed",
			Detail:   fmt.Sprintf("Cannot create parent directories: %v", err),
			HintText: "Set create_dirs=false if you want to manually create the directory.",
		}
	}
	return nil
}

func (t *WriteFileTool) stageIfExists(resolvedPath string) {
	if _, err := os.Stat(resolvedPath); err == nil && t.BackupStager != nil {
		t.BackupStager.StageBeforeEdit(resolvedPath, t.ProjectDir)
	}
}

func formatWriteError(path string, err error) error {
	if os.IsPermission(err) {
		return &internal.ToolError{
			Tool: "write", Type: "permission_denied",
			Detail:   fmt.Sprintf("Permission denied: %s", path),
			HintText: "Check file permissions or use a different path.",
		}
	}
	return &internal.ToolError{
		Tool: "write", Type: "write_error",
		Detail:   fmt.Sprintf("Error writing %s: %v", path, err),
		HintText: "Ensure the path is valid and writable.",
	}
}

// buildWritePreview renders the write tool's result: the requested path in the
// (renderer-parsed) header line, then the byte/line stats with the resolved-path
// note when the file was written somewhere other than the requested path, then a
// short fenced content preview. The note belongs on the stats line because the
// renderer parses the header to recover the path.
func buildWritePreview(path, note, content string) string {
	lines := strings.Split(content, "\n")
	lineCount := len(lines)
	preview := fmt.Sprintf("[write: %s]\n✓ Written — %d bytes, %d lines%s\n", path, len(content), lineCount, note)
	previewLines := 10
	if len(lines) < previewLines {
		previewLines = len(lines)
	}
	if previewLines == 0 {
		return preview
	}
	preview += "```\n"
	for i := 0; i < previewLines; i++ {
		preview += lines[i] + "\n"
	}
	preview += "```\n"
	if len(lines) > previewLines {
		preview += fmt.Sprintf("… %d more lines (%s to expand)\n", len(lines)-previewLines, KeyExpandLabel)
	}
	return preview
}

// IsRetryable returns false.
func (t *WriteFileTool) IsRetryable(err error) bool { return false }

// Access returns WritePath for the file being written.
func (t *WriteFileTool) Access(input string) ToolAccess {
	var p writeFileParams
	if err := json.Unmarshal([]byte(input), &p); err != nil {
		return ToolAccess{}
	}
	return ToolAccess{WritePaths: []string{p.Path}}
}

// MutatesState reports that a successful write changes file state. The loop
// guardrails treat it as a state mutation that resets the no-progress repeat
// horizon (so write→test→write cycles never trip the loop detector).
func (t *WriteFileTool) MutatesState() bool { return true }

//go:embed writefile.short.md writefile.long.md
var writefileDocs embed.FS

func (t *WriteFileTool) ShortDoc() string { return readDoc(writefileDocs, "writefile.short.md") }
func (t *WriteFileTool) LongDoc() string  { return readDoc(writefileDocs, "writefile.long.md") }

func (t *WriteFileTool) Examples() []string {
	return []string{
		`{"path": "src/main.go", "content": "package main\n\nfunc main() {\n\tprintln(\"hello\")\n}"}`,
		`{"path": "docs/notes.md", "content": "# Notes", "create_dirs": true}`,
	}
}
