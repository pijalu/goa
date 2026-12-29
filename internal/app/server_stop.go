// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

// `goa server stop` — the sanctioned way to stop a `goa server` whose
// console is not at hand (issue 8). Detaching an attach client never stops
// the server; stopping it is this command's job: read the pid the server
// recorded at startup (~/.goa/server/state.json), SIGTERM it, wait for the
// process to actually go away, report.

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"
)

// serverStopUsage documents the `goa server stop` subcommand.
const serverStopUsage = `goa server stop — stop a running goa server

Usage:
    goa server stop [--server ADDR]

Reads the pid the server recorded in ~/.goa/server/state.json and sends it
SIGTERM, waiting until the process is gone. Detaching an attach client does
NOT stop the server — this command (or the server's own console) does.

Options:
    --server ADDR   stop the server listening on this host:port (default:
                    the only recorded server; with several running, ADDR
                    picks one and stopping without it lists them)
`

// runServerStopCLI answers `goa server stop ...` before any session is
// built. It reports whether the invocation was a server stop.
func runServerStopCLI(argv []string) bool {
	if len(argv) < 2 || argv[0] != "server" || argv[1] != "stop" {
		return false
	}
	code := runServerStop(argv[2:], os.Stdout, os.Stderr)
	if code != 0 {
		exitAfterFlush(code)
	}
	return true
}

// runServerStop does the work and returns a process exit code, taking the
// output writers so the outcome is testable without os.Exit.
func runServerStop(argv []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("server stop", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	addr := fs.String("server", "", "host:port of the server to stop")
	if err := fs.Parse(argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, serverStopUsage)
			return 0
		}
		fmt.Fprintf(stderr, "goa server stop: %v\n\n%s", err, serverStopUsage)
		return 2
	}

	recs, err := serverStateLoad(serverStatePath())
	if err != nil {
		fmt.Fprintf(stderr, "goa server stop: reading %s: %v\n", serverStatePath(), err)
		return 1
	}
	if len(recs) == 0 {
		fmt.Fprintf(stderr, "goa server stop: no recorded goa server (%s not found or empty)\n", serverStatePath())
		return 1
	}

	target, code := pickServerRecord(recs, *addr, stderr)
	if target == nil {
		return code
	}
	return stopServerRecord(*target, stdout, stderr)
}

// pickServerRecord chooses which recorded server to stop: an explicit
// --server addr is matched against the records, a single record is used as-is,
// and several records without a choice produce a listing (exit 1).
func pickServerRecord(recs []serverStateRecord, addr string, stderr io.Writer) (*serverStateRecord, int) {
	if addr == "" {
		if len(recs) == 1 {
			return &recs[0], 0
		}
		fmt.Fprintln(stderr, "goa server stop: several goa servers are recorded; pass --server ADDR to pick one:")
		for _, r := range recs {
			fmt.Fprintf(stderr, "    pid %d  %s  (started %s)\n", r.PID, r.Addr, time.UnixMilli(r.StartedAtMS).Format("2006-01-02 15:04"))
		}
		return nil, 1
	}
	want := normalizeServerAddr(addr)
	for i := range recs {
		if normalizeServerAddr(recs[i].Addr) == want {
			return &recs[i], 0
		}
	}
	fmt.Fprintf(stderr, "goa server stop: no recorded goa server at %s\n", addr)
	return nil, 1
}

// stopServerRecord SIGTERMs the recorded pid and waits for the process to
// exit, so "stopped" means stopped — not "told to stop".
func stopServerRecord(rec serverStateRecord, stdout, stderr io.Writer) int {
	proc, err := os.FindProcess(rec.PID)
	if err != nil {
		fmt.Fprintf(stdout, "goa server at %s (pid %d) is not running; removing stale record\n", rec.Addr, rec.PID)
		_ = serverStateRemove(serverStatePath(), rec.PID)
		return 0
	}
	if proc.Signal(syscall.Signal(0)) != nil {
		fmt.Fprintf(stdout, "goa server at %s (pid %d) is not running; removing stale record\n", rec.Addr, rec.PID)
		_ = serverStateRemove(serverStatePath(), rec.PID)
		return 0
	}
	if err := proc.Signal(syscall.SIGTERM); err != nil {
		fmt.Fprintf(stderr, "goa server stop: signalling pid %d: %v\n", rec.PID, err)
		return 1
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		// serverProcessAlive, not a bare signal-0: a SIGTERM'd child lingers
		// as an unreaped zombie on some kernels, and "told to die" must read
		// as "stopped", not as a ten-second stall.
		if !serverProcessAlive(rec.PID) {
			fmt.Fprintf(stdout, "goa server at %s (pid %d) stopped\n", rec.Addr, rec.PID)
			_ = serverStateRemove(serverStatePath(), rec.PID)
			return 0
		}
		time.Sleep(50 * time.Millisecond)
	}
	fmt.Fprintf(stderr, "goa server stop: pid %d still running 10s after SIGTERM — check its console or `kill %d`\n", rec.PID, rec.PID)
	return 1
}

// normalizeServerAddr reduces a recorded or requested address to host:port,
// so `--server 127.0.0.1:8080` matches a record stored from the server's
// http://127.0.0.1:8080 URL and vice versa.
func normalizeServerAddr(addr string) string {
	addr = strings.TrimPrefix(strings.TrimPrefix(addr, "https://"), "http://")
	addr = strings.TrimSuffix(addr, "/")
	return addr
}
