// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/diag"
)

// TestBuildAgentLogger_RoutesDiagnosticsToLogFile pins bugs.md B4: with a
// configured log file the process-wide diagnostic sink IS that file, so no
// provider/TUI warning can reach stderr and paint over the terminal.
func TestBuildAgentLogger_RoutesDiagnosticsToLogFile(t *testing.T) {
	prev := diag.Writer()
	t.Cleanup(func() { diag.SetOutput(prev) })

	dir, err := os.MkdirTemp("", "goa-diag-sink")
	if err != nil {
		t.Fatal(err)
	}
	// The logger keeps the file open for the process lifetime (as it does in a
	// session), so Windows may refuse the removal — that is not a test failure.
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	cfg := &config.Config{}
	cfg.Logging.File = filepath.Join(dir, "agent.log")

	logger := buildAgentLogger(cfg, dir)
	if logger == nil {
		t.Fatal("buildAgentLogger returned nil for a configured log file")
	}

	diag.Logf("goa: warning: diagnostic sink proof %d", 4242)

	data, err := os.ReadFile(cfg.Logging.File)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if !strings.Contains(string(data), "diagnostic sink proof 4242") {
		t.Errorf("diagnostic did not reach the session log:\n%s", data)
	}
}
