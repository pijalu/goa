// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

//go:build !windows

package tui

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

// TestDrainInputNonBlockingPreservesFdFlags verifies drainInputNonBlocking
// restores the exact prior fd flags, including O_NONBLOCK set by Go's runtime
// poller on a pipe-backed stdin (forcing blocking via SetNonblock(fd, false)
// leaves a parked reader stuck in kernel read stealing post-exit input).
func TestDrainInputNonBlockingPreservesFdFlags(t *testing.T) {
	cases := []struct {
		name string
		fn   func(*testing.T)
	}{
		{name: "originally nonblocking pipe stays nonblocking", fn: testDrainNonblockingPipeFlagsPreserved},
		{name: "originally blocking pipe stays blocking", fn: testDrainBlockingPipeFlagsPreserved},
	}
	for _, tc := range cases {
		t.Run(tc.name, tc.fn)
	}
}

func testDrainNonblockingPipeFlagsPreserved(t *testing.T) { assertDrainPreservesFdFlags(t, true) }
func testDrainBlockingPipeFlagsPreserved(t *testing.T)    { assertDrainPreservesFdFlags(t, false) }

func assertDrainPreservesFdFlags(t *testing.T, nonblock bool) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()
	fd := int(r.Fd())
	origFlags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		t.Fatalf("F_GETFL: %v", err)
	}
	want := origFlags &^ unix.O_NONBLOCK
	if nonblock {
		want = origFlags | unix.O_NONBLOCK
	}
	setDrainTestFdFlags(t, fd, want)

	drainInputNonBlocking(fd, 200, 10)

	after, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		t.Fatalf("F_GETFL after: %v", err)
	}
	if after != want {
		t.Fatalf("fd flags after drainInputNonBlocking = %#x, want %#x", after, want)
	}
}

func setDrainTestFdFlags(t *testing.T, fd, flags int) {
	t.Helper()
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags); err != nil {
		t.Fatalf("F_SETFL setup: %v", err)
	}
}
