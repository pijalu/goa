// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/lsp"
)

// staleFakeManager publishes an error and claims the tree changed under it,
// recording the watched-file notifications it receives.
type staleFakeManager struct {
	diags    []lsp.Diagnostic
	stale    bool
	changed  []string
	notified [][]string
}

func (f *staleFakeManager) OpenDocument(ctx context.Context, path, text string) error { return nil }
func (f *staleFakeManager) DidChange(ctx context.Context, path, text string) error    { return nil }
func (f *staleFakeManager) ServerIDFor(path string) string                            { return "gopls" }
func (f *staleFakeManager) DiagnosticsFor(ctx context.Context, path string) []lsp.Diagnostic {
	return f.diags
}
func (f *staleFakeManager) DiagnosticFreshness(ctx context.Context, path string) (bool, []string) {
	return f.stale, f.changed
}
func (f *staleFakeManager) NotifyWatchedFiles(ctx context.Context, paths ...string) int {
	f.notified = append(f.notified, append([]string(nil), paths...))
	return 1
}

func fakeStaleDiags() []lsp.Diagnostic {
	return []lsp.Diagnostic{{
		Severity: 1,
		Message:  "undefined: gotdv1.ServedRepositoryStatistics",
		Range:    lsp.Range{Start: lsp.Position{Line: 41, Character: 6}},
	}}
}

// TestFormatLSPDiagnosticReport_StaleIsLabelledNotAsserted is the B58 contract:
// diagnostics published before a generated file changed on disk must not be
// presented as current compile errors. They are labelled unverified, the
// changed file is named, and `go build`/`go test` is pointed to as
// authoritative.
func TestFormatLSPDiagnosticReport_StaleIsLabelledNotAsserted(t *testing.T) {
	report := lspDiagnosticReport{
		Items:   fakeStaleDiags(),
		Stale:   true,
		Changed: []string{"/work/repo/internal/daemon/gotdv1/stats.pb.go"},
	}
	out := formatLSPDiagnosticReport("/work/repo/internal/daemon/cli_remote_test.go", report, "gopls")

	if !strings.Contains(out, "UNVERIFIED") {
		t.Fatalf("stale diagnostics must be marked unverified, got %q", out)
	}
	if !strings.Contains(out, "stats.pb.go") {
		t.Errorf("the changed file must be named so the cause is visible: %q", out)
	}
	if !strings.Contains(out, "go build") || !strings.Contains(out, "go test") {
		t.Errorf("the note must point at the authoritative check: %q", out)
	}
	if !strings.Contains(out, "undefined: gotdv1.ServedRepositoryStatistics") {
		t.Errorf("the diagnostics themselves must still be shown: %q", out)
	}
}

// TestFormatLSPDiagnosticReport_FreshIsUnchanged keeps the existing format for
// the normal case: no label, no noise.
func TestFormatLSPDiagnosticReport_FreshIsUnchanged(t *testing.T) {
	report := lspDiagnosticReport{Items: fakeStaleDiags()}
	out := formatLSPDiagnosticReport("/work/repo/x.go", report, "gopls")
	if strings.Contains(out, "UNVERIFIED") {
		t.Errorf("fresh diagnostics must not be labelled: %q", out)
	}
	if want := formatLSPDiagnostics("/work/repo/x.go", report.Items, "gopls"); out != want {
		t.Errorf("fresh report = %q, want the plain block %q", out, want)
	}
}

// TestCollectLSPDiagnosticReport_NotifiesWatchers proves the change is also fed
// back to the server, so the next report is authoritative rather than repeating
// the phantom error.
func TestCollectLSPDiagnosticReport_NotifiesWatchers(t *testing.T) {
	mgr := &staleFakeManager{
		diags:   fakeStaleDiags(),
		stale:   true,
		changed: []string{"/work/repo/internal/daemon/gotdv1/stats.pb.go"},
	}
	report := collectLSPDiagnosticReport(context.Background(), mgr, "/work/repo/internal/daemon/x.go")
	if !report.Stale {
		t.Fatal("report must be marked stale")
	}
	if len(mgr.notified) != 1 || len(mgr.notified[0]) != 1 ||
		!strings.HasSuffix(mgr.notified[0][0], "stats.pb.go") {
		t.Fatalf("watched-file notification = %#v, want the changed generated file", mgr.notified)
	}
}

// TestCollectLSPDiagnosticReport_FreshSkipsNotify: a fresh set must not poke the
// server (no needless didChangeWatchedFiles traffic).
func TestCollectLSPDiagnosticReport_FreshSkipsNotify(t *testing.T) {
	mgr := &staleFakeManager{diags: fakeStaleDiags()}
	report := collectLSPDiagnosticReport(context.Background(), mgr, "/work/repo/x.go")
	if report.Stale {
		t.Error("a fresh publication must not be reported stale")
	}
	if len(mgr.notified) != 0 {
		t.Errorf("no notification expected, got %#v", mgr.notified)
	}
}

// TestFormatLSPDiagnosticReport_ManyChangedFiles keeps the note bounded.
func TestFormatLSPDiagnosticReport_ManyChangedFiles(t *testing.T) {
	report := lspDiagnosticReport{
		Items: fakeStaleDiags(),
		Stale: true,
		Changed: []string{
			"/w/a/one.go", "/w/a/two.go", "/w/a/three.go", "/w/a/four.go", "/w/a/five.go",
		},
	}
	out := formatLSPDiagnosticReport("/w/a/target.go", report, "gopls")
	if !strings.Contains(out, "and 2 more") {
		t.Errorf("note must stay bounded and say how many were omitted: %q", out)
	}
	if strings.Contains(out, "five.go") {
		t.Errorf("note named more than three files: %q", out)
	}
}
