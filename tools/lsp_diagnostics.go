// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/pijalu/goa/internal/lsp"
)

const (
	// lspPollInterval is how often we re-check for published diagnostics.
	lspPollInterval = 50 * time.Millisecond
	// lspPollTimeout bounds the total wait so a slow gopls never stalls a
	// file tool. Diagnostics typically arrive within a few hundred ms; a cold
	// package load can take longer, so we give it up to this long before
	// returning whatever is (or isn't) available.
	lspPollTimeout = 1 * time.Second
)

// lspDiagnosticReport is what a file tool appends to its output: the published
// diagnostics plus whether they still describe the tree on disk.
//
// Stale means a source file the server analyzed for this one changed on disk
// AFTER the diagnostics were published — the generated-code case (protoc ran,
// the server has not re-read it). Presenting those as current errors is what
// made an agent distrust its own tools (B58): the report names the changed
// files instead of asserting a compile failure nobody can reproduce.
type lspDiagnosticReport struct {
	Items   []lsp.Diagnostic
	Stale   bool
	Changed []string
}

// lspFreshness is implemented by managers that can tell whether a publication
// predates an on-disk change. Optional so lightweight tool fakes keep working.
type lspFreshness interface {
	DiagnosticFreshness(ctx context.Context, path string) (bool, []string)
}

// lspWatcher is implemented by managers that can deliver
// workspace/didChangeWatchedFiles to a server that registered a watcher.
type lspWatcher interface {
	NotifyWatchedFiles(ctx context.Context, paths ...string) int
}

// The production manager must satisfy both optional capabilities; a compile
// error here beats a silent loss of staleness detection at runtime.
var (
	_ lspFreshness = (*lsp.Manager)(nil)
	_ lspWatcher   = (*lsp.Manager)(nil)
)

// collectLSPDiagnosticReport polls for diagnostics, then declares them stale
// when the tree changed under the server and tells the server about the
// change so its next report is authoritative.
func collectLSPDiagnosticReport(ctx context.Context, mgr LSPDocumentManager, resolvedPath string) lspDiagnosticReport {
	diags := collectLSPDiagnostics(ctx, mgr, resolvedPath)
	if len(diags) == 0 {
		return lspDiagnosticReport{}
	}
	freshness, ok := mgr.(lspFreshness)
	if !ok {
		return lspDiagnosticReport{Items: diags}
	}
	stale, changed := freshness.DiagnosticFreshness(ctx, resolvedPath)
	if !stale {
		return lspDiagnosticReport{Items: diags}
	}
	// Feed the change back so the server re-analyzes; the diagnostics returned
	// here predate it and are labelled as unverified.
	if watcher, ok := mgr.(lspWatcher); ok {
		watcher.NotifyWatchedFiles(ctx, changed...)
	}
	return lspDiagnosticReport{Items: diags, Stale: true, Changed: changed}
}

// formatLSPDiagnosticReport renders a report, marking unverified diagnostics
// instead of presenting them as current errors.
func formatLSPDiagnosticReport(path string, report lspDiagnosticReport, serverID string) string {
	block := formatLSPDiagnostics(path, report.Items, serverID)
	if block == "" || !report.Stale {
		return block
	}
	if serverID == "" {
		serverID = "lsp"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\nDiagnostics (%s) — UNVERIFIED: %s changed on disk after the server last checked %s.\n",
		serverID, changedFileList(report.Changed), filepath.Base(path))
	b.WriteString("Treat the entries below as possibly stale; `go build` / `go test` is authoritative.\n")
	b.WriteString(block)
	return b.String()
}

// changedFileList names at most three changed files, so the note stays short
// but actionable.
func changedFileList(paths []string) string {
	const maxNamed = 3
	names := make([]string, 0, maxNamed)
	for _, p := range paths {
		if len(names) == maxNamed {
			break
		}
		names = append(names, filepath.Base(p))
	}
	if len(names) == 0 {
		return "a dependency"
	}
	if len(paths) > len(names) {
		return fmt.Sprintf("%s and %d more", strings.Join(names, ", "), len(paths)-len(names))
	}
	return strings.Join(names, ", ")
}

// collectLSPDiagnostics polls the manager for diagnostics for resolvedPath
// until they appear or the timeout elapses, returning whatever is available.
// It replaces the previous fixed 150ms sleep, which raced gopls's asynchronous
// publishDiagnostics on cold package loads (L1). The ctx is honoured
// so a cancelled turn stops the wait early.
func collectLSPDiagnostics(ctx context.Context, mgr LSPDocumentManager, resolvedPath string) []lsp.Diagnostic {
	if mgr == nil {
		return nil
	}
	// Fast path: diagnostics already present (e.g. gopls was warm).
	if diags := mgr.DiagnosticsFor(ctx, resolvedPath); len(diags) > 0 {
		return diags
	}
	deadline := time.NewTimer(lspPollTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(lspPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return mgr.DiagnosticsFor(ctx, resolvedPath)
		case <-deadline.C:
			return mgr.DiagnosticsFor(ctx, resolvedPath)
		case <-ticker.C:
			if diags := mgr.DiagnosticsFor(ctx, resolvedPath); len(diags) > 0 {
				return diags
			}
		}
	}
}

// formatLSPDiagnostics renders diagnostics as a compact, model-readable block
// appended to tool output. Returns "" when there is nothing to report. The
// block is labeled with the actual source server (gopls, pyright, …) so the
// model knows which analyzer produced the hints (Issue LSP — the
// label used to be hardcoded "gopls" for every language).
func formatLSPDiagnostics(path string, diags []lsp.Diagnostic, serverID string) string {
	if len(diags) == 0 {
		return ""
	}
	if serverID == "" {
		serverID = "lsp"
	}
	name := filepath.Base(path)
	var b strings.Builder
	fmt.Fprintf(&b, "\nDiagnostics (%s):\n", serverID)
	for _, d := range diags {
		fmt.Fprintf(&b, "  %s:%d:%d: %s: %s\n", name, d.Range.Start.Line+1, d.Range.Start.Character+1, lspSeverityName(d.Severity), d.Message)
	}
	return b.String()
}

// lspSeverityName maps an LSP severity integer to a short label.
func lspSeverityName(sev int) string {
	switch sev {
	case 1:
		return "error"
	case 2:
		return "warning"
	case 3:
		return "info"
	case 4:
		return "hint"
	default:
		return fmt.Sprintf("sev%d", sev)
	}
}
