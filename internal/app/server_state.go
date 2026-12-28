// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

// The server state file is how `goa server stop` finds its server: `goa
// server` records its pid and listen address at startup and removes its
// record on the way out, and stop reads the file and signals the pid. The
// record is deliberately plain and local — the file lives in ~/.goa, so only
// the user who started the server (or anyone already able to write their
// home) can stop it.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pijalu/goa/internal"
)

// serverStatePath resolves the state file's location. A variable so tests can
// point it at a temporary directory.
var serverStatePath = func() string {
	return filepath.Join(internal.GoaHomeDir(), "server", "state.json")
}

// serverStateRecord is one running (or recently stopped) goa server.
type serverStateRecord struct {
	PID         int    `json:"pid"`
	Addr        string `json:"addr"`
	StartedAtMS int64  `json:"started_at_ms"`
	// Supervisor marks a `goa server --server-projects-root` front end.
	Supervisor bool `json:"supervisor,omitempty"`
}

// serverStateLoad reads the recorded servers. A missing file is not an error
// (nothing has ever started); a corrupt file reports as an error so stop does
// not silently signal a pid from a truncated line.
func serverStateLoad(path string) ([]serverStateRecord, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var recs []serverStateRecord
	if err := json.Unmarshal(data, &recs); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return recs, nil
}

// serverStateSave writes the records atomically (tmp + rename), so a stop
// racing a start can never observe a half-written file.
func serverStateSave(path string, recs []serverStateRecord) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(recs, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// serverStateAdd records a server (replacing any previous record with the
// same pid: a restart before the old record was cleared must not duplicate).
func serverStateAdd(path string, rec serverStateRecord) error {
	recs, err := serverStateLoad(path)
	if err != nil {
		recs = nil // a corrupt file must not block a fresh server from starting
	}
	kept := recs[:0]
	for _, r := range recs {
		if r.PID != rec.PID {
			kept = append(kept, r)
		}
	}
	// Prune records whose process is already gone: the file stays a registry
	// of LIVE servers, so stop's "which one?" question never offers ghosts.
	// A dead record being ADDED is refused the same way — recording a server
	// that is not running (or a pid that already exited) must not put a
	// ghost in the file.
	live := kept[:0]
	for _, r := range kept {
		if serverProcessAlive(r.PID) {
			live = append(live, r)
		}
	}
	if !serverProcessAlive(rec.PID) {
		return serverStateSave(path, live)
	}
	return serverStateSave(path, append(live, rec))
}

// serverStateRemove drops the record for pid. Removing the last record
// deletes the file, so an idle machine carries no state.
func serverStateRemove(path string, pid int) error {
	recs, err := serverStateLoad(path)
	if err != nil {
		return err
	}
	kept := make([]serverStateRecord, 0, len(recs))
	for _, r := range recs {
		if r.PID != pid {
			kept = append(kept, r)
		}
	}
	if len(kept) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return serverStateSave(path, kept)
}

// serverProcessAlive reports whether a pid belongs to a LIVE process. A
// mere signal-0 success is not enough on macOS: SIGTERM'd children linger as
// zombies until reaped, and zombies are exactly what `goa server stop` just
// told to die — reporting them as "still running" would hang the CLI for
// its whole wait window. The zombie state is read from ps; a ps failure
// falls back to signal-0 semantics.
func serverProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	if err := proc.Signal(syscall.Signal(0)); err != nil {
		return false // ESRCH: no such process at all
	}
	return !processIsZombie(pid)
}

// serverStateRegister records this process's server; call right after the
// listener is bound (the record's addr is only useful once it answers).
func serverStateRegister(addr string, supervisor bool) {
	path := serverStatePath()
	rec := serverStateRecord{PID: os.Getpid(), Addr: addr, StartedAtMS: time.Now().UnixMilli(), Supervisor: supervisor}
	if err := serverStateAdd(path, rec); err != nil {
		// The registry is a convenience for `goa server stop`; a failure to
		// record must not stop a working server. Say why on stderr.
		fmt.Fprintf(os.Stderr, "goa server: could not record state (%s): %v\n", path, err)
		return
	}
}

// processIsZombie reports whether the pid is a defunct child (terminated,
// not yet reaped). Best-effort: an unreadable process table counts as "not
// a zombie".
func processIsZombie(pid int) bool {
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}

// serverStateUnregister drops this process's record; called on the way out.
func serverStateUnregister() {
	_ = serverStateRemove(serverStatePath(), os.Getpid())
}
