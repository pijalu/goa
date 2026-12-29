//go:build darwin || linux

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"os"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
)

// SetPasteHandler routes bracketed paste payloads to the paste sink as one
// string (with literal 0x03 bytes preserved and 200~/201~ wrappers stripped),
// while ordinary keys continue to onInput.
func TestProcessTerminalPasteHandlerReceivesPasteBodySeparateFromKeys(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}
	origStdin, origStdout := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = slave, slave
	defer func() {
		os.Stdin, os.Stdout = origStdin, origStdout
		_ = master.Close()
		_ = slave.Close()
	}()

	var mu sync.Mutex
	var pastes, keys []string
	nfy := make(chan struct{}, 16)
	pt := NewProcessTerminalAttach()
	pt.SetPasteHandler(func(s string) {
		mu.Lock()
		pastes = append(pastes, s)
		mu.Unlock()
		nfy <- struct{}{}
	})
	defer pt.Stop()
	pt.Start(func(s string) {
		mu.Lock()
		keys = append(keys, s)
		mu.Unlock()
		nfy <- struct{}{}
	}, func() {})
	go drainPTYMaster(master)

	if _, err := master.Write([]byte("\x1b[200~first\x03second\nthird\x1b[201~")); err != nil {
		t.Fatalf("write paste: %v", err)
	}
	if _, err := master.Write([]byte("a")); err != nil {
		t.Fatalf("write key: %v", err)
	}

	count := func() (int, int) {
		mu.Lock()
		defer mu.Unlock()
		return len(pastes), len(keys)
	}
	waitForOnePasteOneKey(t, nfy, count)
	mu.Lock()
	defer mu.Unlock()
	if len(pastes) != 1 || pastes[0] != "first\x03second\nthird" {
		t.Fatalf("paste handler got %q, want one assembled paste %q", pastes, "first\x03second\nthird")
	}
	if len(keys) != 1 || keys[0] != "a" {
		t.Fatalf("key handler got %q, want [a] (paste must not leak into keys)", keys)
	}
}

func drainPTYMaster(master *os.File) {
	buf := make([]byte, 4096)
	for {
		if _, err := master.Read(buf); err != nil {
			return
		}
	}
}

func waitForOnePasteOneKey(t *testing.T, nfy <-chan struct{}, count func() (int, int)) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		np, nk := count()
		if np == 1 && nk == 1 {
			return
		}
		select {
		case <-nfy:
		case <-time.After(10 * time.Millisecond):
		}
	}
}
