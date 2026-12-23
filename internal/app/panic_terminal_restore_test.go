// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHandleMainPanic(t *testing.T) {
	// Isolate from any global crash tee / file state left by other tests so
	// handleMainPanic's flushStderrTee/writeCrashLog are inert here.
	prevFile := crashLogFile
	prevCleanup := crashTeeCleanup
	crashLogFile = nil
	crashTeeCleanup = nil
	t.Cleanup(func() {
		crashLogFile = prevFile
		crashTeeCleanup = prevCleanup
	})
	t.Run("runs restore before exit with code 1", testMainPanicRestoreBeforeExit)
	t.Run("survives panicking restore and still exits", testMainPanicPanickingRestore)
	t.Run("bounds hung restore by timeout", testMainPanicHungRestoreTimeout)
	t.Run("nil restore still exits", testMainPanicNilRestore)
}

type restoreOrderRecorder struct {
	mu    sync.Mutex
	items []string
}

func (r *restoreOrderRecorder) add(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items = append(r.items, s)
}

func (r *restoreOrderRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.items...)
}

func testMainPanicRestoreBeforeExit(t *testing.T) {
	rec := &restoreOrderRecorder{}
	exitCalled := make(chan struct{})
	handleMainPanic("boom", func() { rec.add("restore") }, func(code int) {
		rec.add("exit")
		close(exitCalled)
	}, 200*time.Millisecond)
	select {
	case <-exitCalled:
	case <-time.After(time.Second):
		t.Fatal("exit not called")
	}
	got := rec.snapshot()
	if len(got) != 2 || got[0] != "restore" || got[1] != "exit" {
		t.Errorf("order = %v, want [restore exit] (restore must run before exit)", got)
	}
}

func testMainPanicPanickingRestore(t *testing.T) {
	exitCodes := make(chan int, 1)
	handleMainPanic("boom", func() { panic("restore exploded") }, func(code int) {
		exitCodes <- code
	}, 50*time.Millisecond)
	select {
	case code := <-exitCodes:
		if code != 1 {
			t.Errorf("exit code = %d, want 1", code)
		}
	case <-time.After(time.Second):
		t.Fatal("exit not called after restore panic")
	}
}

func testMainPanicHungRestoreTimeout(t *testing.T) {
	started := make(chan struct{})
	unblock := make(chan struct{})
	t.Cleanup(func() { close(unblock) })

	exitCodes := make(chan int, 1)
	t0 := time.Now()
	handleMainPanic("boom", func() {
		close(started)
		<-unblock
	}, func(code int) {
		exitCodes <- code
	}, 10*time.Millisecond)

	select {
	case code := <-exitCodes:
		if code != 1 {
			t.Errorf("exit code = %d, want 1", code)
		}
	case <-time.After(time.Second):
		t.Fatal("hung restore prevented exit beyond bounded timeout")
	}
	elapsed := time.Since(t0)
	select {
	case <-started:
	default:
		t.Error("restore goroutine never started")
	}
	if elapsed > 500*time.Millisecond {
		t.Errorf("handleMainPanic took %v on 10ms timeout, want well under 500ms", elapsed)
	}
}

func testMainPanicNilRestore(t *testing.T) {
	exitCodes := make(chan int, 1)
	handleMainPanic("boom", nil, func(code int) { exitCodes <- code }, 10*time.Millisecond)
	select {
	case code := <-exitCodes:
		if code != 1 {
			t.Errorf("exit code = %d, want 1", code)
		}
	case <-time.After(time.Second):
		t.Fatal("exit not called with nil restore")
	}
}

func TestHandleShutdownEmergencyRestoreEndToEnd(t *testing.T) {
	// Non-parallel: swaps package globals for crashLogFile, mainPanicExit,
	// crashTeeCleanup and emergency restore callback.
	f, err := os.Create(filepath.Join(t.TempDir(), "crash.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	prevFile := crashLogFile
	prevCleanup := crashTeeCleanup
	prevExit := mainPanicExit
	prevRestore := currentEmergencyRestore()
	t.Cleanup(func() {
		crashLogFile = prevFile
		crashTeeCleanup = prevCleanup
		mainPanicExit = prevExit
		registerEmergencyTerminalRestore(prevRestore)
	})

	crashLogFile = f
	crashTeeCleanup = nil // flushStderrTee is a no-op

	var mu sync.Mutex
	var order []string
	mainPanicExit = func(code int) {
		mu.Lock()
		order = append(order, "exit")
		mu.Unlock()
	}
	registerEmergencyTerminalRestore(func() {
		mu.Lock()
		order = append(order, "restore")
		mu.Unlock()
	})

	func() {
		defer handleShutdown()
		panic("boom-main-panic")
	}()

	mu.Lock()
	gotOrder := append([]string(nil), order...)
	mu.Unlock()
	if strings.Join(gotOrder, ",") != "restore,exit" {
		t.Errorf("handleShutdown order = %v, want [restore exit]", gotOrder)
	}

	data, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "boom-main-panic") {
		t.Errorf("crash log missing panic value after handleShutdown: %s", data)
	}
}
