// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenCrashLogAppendAndRotation(t *testing.T) {
	t.Run("default limit is 16 MiB", testCrashLogDefaultLimit)
	t.Run("appends without rotating small log", testOpenCrashLogAppendSmall)
	t.Run("does not rotate at exact limit", testOpenCrashLogExactLimit)
	t.Run("rotates above limit to .1 and replaces stale .1", testOpenCrashLogRotates)
}

func testCrashLogDefaultLimit(t *testing.T) {
	if defaultCrashLogMaxBytes != 16<<20 {
		t.Errorf("defaultCrashLogMaxBytes = %d, want %d (16 MiB)", defaultCrashLogMaxBytes, 16<<20)
	}
}

func testOpenCrashLogAppendSmall(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".goa", "crash.log")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	prior := []byte("PRIOR PANIC STACK\n")
	if err := os.WriteFile(path, prior, 0o644); err != nil {
		t.Fatal(err)
	}

	f, err := openCrashLog(path, 1024)
	if err != nil {
		t.Fatalf("openCrashLog: %v", err)
	}
	_, _ = f.WriteString("NEW LINE\n")
	_ = f.Close()

	got, _ := os.ReadFile(path)
	if string(got) != "PRIOR PANIC STACK\nNEW LINE\n" {
		t.Errorf("appended content = %q", got)
	}
	if _, err := os.Stat(path + ".1"); !os.IsNotExist(err) {
		t.Errorf("small log should not rotate: stat .1 err = %v", err)
	}
}

func testOpenCrashLogExactLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "crash.log")
	exact := bytes.Repeat([]byte("x"), 100)
	if err := os.WriteFile(path, exact, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := openCrashLog(path, 100)
	if err != nil {
		t.Fatalf("openCrashLog: %v", err)
	}
	_ = f.Close()
	if _, err := os.Stat(path + ".1"); !os.IsNotExist(err) {
		t.Errorf("size == maxBytes must not rotate (exceeds means strict >), stat .1 err = %v", err)
	}
}

func testOpenCrashLogRotates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "crash.log")
	oldBody := strings.Repeat("A", 101)
	if err := os.WriteFile(path, []byte(oldBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".1", []byte("STALE ROTATED LOG"), 0o644); err != nil {
		t.Fatal(err)
	}

	f, err := openCrashLog(path, 100)
	if err != nil {
		t.Fatalf("openCrashLog: %v", err)
	}
	_, _ = f.WriteString("FRESH AFTER ROTATION\n")
	_ = f.Close()

	rotated, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatalf("read rotated .1: %v", err)
	}
	if string(rotated) != oldBody {
		t.Errorf("rotated .1 content mismatch (stale .1 not replaced?): len=%d", len(rotated))
	}
	fresh, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fresh log: %v", err)
	}
	if string(fresh) != "FRESH AFTER ROTATION\n" {
		t.Errorf("fresh log after rotation = %q, want only new writes", fresh)
	}
}
