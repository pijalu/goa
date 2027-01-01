// SPDX-License-Identifier: GPL-3.0-or-later

package tools

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/tuirender"
)

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)

func stripStyle(s string) string {
	return ansiRe.ReplaceAllString(s, "")
}

func TestVerifyRenderer_ShowsResolvedCommandNoTimeout(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module test\n\ngo 1.21\n")

	r := NewVerifyRenderer()
	r.SetProjectDir(dir)

	// Auto-detected go + extra args → "go test -race ./pkg". The timeout is
	// NOT part of the header (it clipped long commands at the terminal edge);
	// the widget renders it on the elapsed line via CallTimeout.
	got := stripStyle(r.RenderCall(map[string]any{
		"args":            []any{"-race", "./internal/app/..."},
		"timeout_seconds": 30,
	}, tuirender.RenderContext{}))
	if !strings.Contains(got, "go test -race ./internal/app/...") {
		t.Errorf("missing resolved command in %q", got)
	}
	if strings.Contains(got, "timeout") {
		t.Errorf("timeout must not be in the call header (shown on elapsed line); got %q", got)
	}
}

func TestVerifyRenderer_ExplicitCommand(t *testing.T) {
	r := NewVerifyRenderer()
	got := stripStyle(r.RenderCall(map[string]any{
		"command":         "go test ./...",
		"timeout_seconds": 15,
	}, tuirender.RenderContext{}))
	if !strings.Contains(got, "go test ./...") {
		t.Errorf("missing explicit command in %q", got)
	}
}

// TestVerifyRenderer_CallTimeout pins the timeout the widget shows on the
// elapsed line: explicit timeout_seconds wins, otherwise the tool's own
// default (DefaultVerifyTimeoutS, the same one timeoutForVerify applies).
func TestVerifyRenderer_CallTimeout(t *testing.T) {
	r := NewVerifyRenderer()
	if got := r.CallTimeout(map[string]any{"timeout_seconds": 15}); got != 15 {
		t.Errorf("CallTimeout(explicit) = %d, want 15", got)
	}
	if got := r.CallTimeout(map[string]any{}); got != DefaultVerifyTimeoutS {
		t.Errorf("CallTimeout(omitted) = %d, want default %d", got, DefaultVerifyTimeoutS)
	}
	var _ tuirender.CallTimer = r // interface conformance
}

func TestVerifyRenderer_RenderCall_WidthBudget(t *testing.T) {
	r := NewVerifyRenderer()
	got := strings.TrimPrefix(stripStyle(r.RenderCall(map[string]any{
		"command": "go test " + strings.Repeat("a", 200),
	}, tuirender.RenderContext{Width: 40})), "$ ")
	if w := len(got); w > 40 {
		t.Errorf("command width %d exceeds budget 40: %q", w, got)
	}
}
