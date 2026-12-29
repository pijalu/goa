// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Issue 5: `goa attach` without --server must target the address `goa
// server` binds by default — not refuse the invocation.
func TestParseAttachArgsDefaultsToLocalServer(t *testing.T) {
	t.Parallel()
	opts, err := parseAttachArgs(nil)
	if err != nil {
		t.Fatalf("parse empty args: %v", err)
	}
	if opts.Server != "127.0.0.1:8080" {
		t.Fatalf("default --server = %q, want 127.0.0.1:8080 (the goa server default)", opts.Server)
	}
	if opts.Plane != "cells" {
		t.Fatalf("default --plane = %q, want cells", opts.Plane)
	}

	opts, err = parseAttachArgs([]string{"--server", "example.invalid:99", "--plane", "blocks"})
	if err != nil {
		t.Fatalf("parse args: %v", err)
	}
	if opts.Server != "example.invalid:99" || opts.Plane != "blocks" {
		t.Fatalf("explicit flags lost: %+v", opts)
	}

	if _, err := parseAttachArgs([]string{"--no-such-flag"}); err == nil {
		t.Fatal("unknown flag must be an error")
	}
}

// serverStateTestPath redirects the state file into a per-test directory and
// restores the global afterwards.
func serverStateTestPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "server", "state.json")
	prev := serverStatePath
	serverStatePath = func() string { return path }
	t.Cleanup(func() { serverStatePath = prev })
	return path
}

// sleepingChild starts a real process that stays alive until stopped, so the
// stop CLI's SIGTERM-and-wait behaviour is exercised against a genuine pid.
func sleepingChild(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("/bin/sleep", "120")
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start /bin/sleep: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})
	return cmd
}

func TestServerStateAddRemoveRoundtrip(t *testing.T) {
	t.Parallel()
	path := serverStateTestPath(t)

	recs, err := serverStateLoad(path)
	if err != nil || len(recs) != 0 {
		t.Fatalf("missing file must load empty: %v %v", recs, err)
	}
	// The registry prunes dead pids on every write (it is a registry of LIVE
	// servers), so real processes are what a roundtrip needs.
	first := sleepingChild(t)
	second := sleepingChild(t)
	mustServerStateAdd(t, path, serverStateRecord{PID: first.Process.Pid, Addr: "127.0.0.1:8080", StartedAtMS: 1}, "add")
	// Re-adding a pid replaces its record instead of duplicating it (a
	// restart before the old record was cleared).
	mustServerStateAdd(t, path, serverStateRecord{PID: first.Process.Pid, Addr: "127.0.0.1:8080", StartedAtMS: 2}, "re-add")
	mustServerStateAdd(t, path, serverStateRecord{PID: second.Process.Pid, Addr: "127.0.0.1:8081", StartedAtMS: 3}, "add second")
	recs, err = serverStateLoad(path)
	if err != nil || len(recs) != 2 {
		t.Fatalf("load after adds: %v %v", recs, err)
	}
	mustServerStateRemove(t, path, first.Process.Pid, "remove")
	recs, _ = serverStateLoad(path)
	if len(recs) != 1 || recs[0].PID != second.Process.Pid {
		t.Fatalf("after remove: %+v", recs)
	}
	mustServerStateRemove(t, path, second.Process.Pid, "remove last")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("empty registry must delete the file, stat err = %v", err)
	}
}

// mustServerStateAdd adds rec to the registry at path or fails the test with label.
func mustServerStateAdd(t *testing.T, path string, rec serverStateRecord, label string) {
	t.Helper()
	if err := serverStateAdd(path, rec); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

// mustServerStateRemove removes pid from the registry at path or fails the test
// with label.
func mustServerStateRemove(t *testing.T, path string, pid int, label string) {
	t.Helper()
	if err := serverStateRemove(path, pid); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

// A dead pid is never stored: the registry is a registry of live servers,
// so stop's "which one?" question never offers ghosts.
func TestServerStateAddPrunesDeadPids(t *testing.T) {
	path := serverStateTestPath(t)
	if err := serverStateAdd(path, serverStateRecord{PID: 999999999, Addr: "127.0.0.1:8446"}); err != nil {
		t.Fatalf("add dead pid: %v", err)
	}
	recs, _ := serverStateLoad(path)
	if len(recs) != 0 {
		t.Fatalf("dead pid must be pruned on add, got %+v", recs)
	}
}

func TestRunServerStopStopsTheRecordedServer(t *testing.T) {
	path := serverStateTestPath(t)
	child := sleepingChild(t)
	if err := serverStateAdd(path, serverStateRecord{PID: child.Process.Pid, Addr: "127.0.0.1:8442", StartedAtMS: time.Now().UnixMilli()}); err != nil {
		t.Fatalf("record: %v", err)
	}

	var stdout, stderr bytes.Buffer
	if code := runServerStop(nil, &stdout, &stderr); code != 0 {
		t.Fatalf("stop exit code = %d, stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "stopped") {
		t.Fatalf("output must report the stop, got %q", stdout.String())
	}
	// The process must actually be gone, and the record with it.
	if serverProcessAlive(child.Process.Pid) {
		t.Fatal("recorded pid is still alive after stop")
	}
	if recs, _ := serverStateLoad(path); len(recs) != 0 {
		t.Fatalf("record not removed after stop: %+v", recs)
	}
}

func TestRunServerStopSelectsByAddrAmongSeveral(t *testing.T) {
	path := serverStateTestPath(t)
	first := sleepingChild(t)
	second := sleepingChild(t)
	mustServerStateAdd(t, path, serverStateRecord{PID: first.Process.Pid, Addr: "127.0.0.1:8443"}, "record first")
	mustServerStateAdd(t, path, serverStateRecord{PID: second.Process.Pid, Addr: "127.0.0.1:8444"}, "record second")

	assertStopWithoutServerListsAll(t, first.Process.Pid, second.Process.Pid)
	assertStopSelectsOnlyNamedServer(t, path, first.Process.Pid, second.Process.Pid)
}

// assertStopWithoutServerListsAll verifies that `goa server stop` without
// --server among several recorded servers refuses with a listing and kills none.
func assertStopWithoutServerListsAll(t *testing.T, firstPID, secondPID int) {
	t.Helper()
	// No --server among several: refuse with a listing instead of guessing.
	var stdout, stderr bytes.Buffer
	if code := runServerStop(nil, &stdout, &stderr); code != 1 {
		t.Fatalf("stop without --server among several = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "8443") || !strings.Contains(stderr.String(), "8444") {
		t.Fatalf("listing must name both servers, got %q", stderr.String())
	}
	if serverProcessAlive(firstPID) == false || serverProcessAlive(secondPID) == false {
		t.Fatal("the listing path must not kill anything")
	}
}

// assertStopSelectsOnlyNamedServer verifies that --server 127.0.0.1:8444 stops
// only secondPID, leaving firstPID alive and as the sole remaining record.
func assertStopSelectsOnlyNamedServer(t *testing.T, path string, firstPID, secondPID int) {
	t.Helper()
	// --server picks one.
	var stdout, stderr bytes.Buffer
	if code := runServerStop([]string{"--server", "127.0.0.1:8444"}, &stdout, &stderr); code != 0 {
		t.Fatalf("stop --server 8444 = %d, stderr: %s", code, stderr.String())
	}
	if serverProcessAlive(secondPID) {
		t.Fatal("selected server must be stopped")
	}
	if !serverProcessAlive(firstPID) {
		t.Fatal("the other server must be untouched")
	}
	recs, _ := serverStateLoad(path)
	if len(recs) != 1 || recs[0].PID != firstPID {
		t.Fatalf("remaining records: %+v", recs)
	}
}

func TestRunServerStopRefusesWithoutARecord(t *testing.T) {
	serverStateTestPath(t) // empty registry
	var stdout, stderr bytes.Buffer
	if code := runServerStop(nil, &stdout, &stderr); code != 1 {
		t.Fatalf("stop with no state = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "no recorded goa server") {
		t.Fatalf("message must explain the empty registry, got %q", stderr.String())
	}
}

func TestRunServerStopClearsAStaleRecord(t *testing.T) {
	path := serverStateTestPath(t)
	// The file is written directly, the way a SIGKILLed server leaves it:
	// serverStateAdd now refuses dead pids, so a stale record can only come
	// from a server that died after registering without unregistering.
	if err := serverStateSave(path, []serverStateRecord{{PID: 999999999, Addr: "127.0.0.1:8445", StartedAtMS: time.Now().UnixMilli()}}); err != nil {
		t.Fatalf("plant stale record: %v", err)
	}
	var stdout, stderr bytes.Buffer
	if code := runServerStop(nil, &stdout, &stderr); code != 0 {
		t.Fatalf("stop of a stale record = %d, stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "not running") {
		t.Fatalf("stale stop must report the pid is gone, got %q", stdout.String())
	}
	if recs, _ := serverStateLoad(path); len(recs) != 0 {
		t.Fatalf("stale record must be removed: %+v", recs)
	}
}
