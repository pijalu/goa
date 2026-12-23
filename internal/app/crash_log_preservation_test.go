// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSetupCrashLog_AppendsPriorStack verifies a second goa instance starting
// in the same project never truncates an earlier instance's crash stack.
// Non-parallel: mutates process stderr tee and package-level crash log globals.
func TestSetupCrashLog_AppendsPriorStack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".goa", "crash.log")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	const prior = "PRIOR PANIC STACK goroutine 1719 SIGSEGV\n"
	if err := os.WriteFile(path, []byte(prior), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOA_CRASH_LOG", path)

	prevFile := crashLogFile
	prevCleanup := crashTeeCleanup
	t.Cleanup(func() {
		// Restore exact prior pointers without touching crashTeeOnce (this test
		// never calls flushStderrTee, so crashTeeOnce is never consumed).
		crashLogFile = prevFile
		crashTeeCleanup = prevCleanup
	})

	cleanup := setupCrashLog(dir)
	log.Print("SECOND_INSTANCE_LOG_LINE")
	cleanup()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read crash log: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, prior) {
		t.Errorf("crash log lost prior panic stack (O_TRUNC clobber):\n%s", content)
	}
	if !strings.Contains(content, "SECOND_INSTANCE_LOG_LINE") {
		t.Errorf("crash log missing second instance's new log lines:\n%s", content)
	}
}
