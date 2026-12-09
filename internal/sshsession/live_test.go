// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

//go:build integration

package sshsession_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/sshsession"
)

// segfaultRecipe is the login gate of segfault.net in recipe form: two ENTER
// acknowledgements, then a mandatory 60 s countdown before the container's shell
// starts reading. It is the regression target for the whole feature — a host
// whose login is expensive AND interactive.
func segfaultRecipe() []sshsession.InitStep {
	return []sshsession.InitStep{
		{Expect: `Press ENTER to continue\.\.\.`, Send: `\n`, Timeout: 30 * time.Second},
		{Expect: `Press ENTER to continue\.\.\.`, Send: `\n`, Timeout: 30 * time.Second, Optional: true},
		{Expect: `Continuing in \d+ sec`, Timeout: 30 * time.Second, Optional: true},
		{Expect: `Continuing in 1 sec`, Timeout: 100 * time.Second},
	}
}

// TestLiveSegfaultReuse proves the feature against the real host: one expensive
// interactive login, then several commands on the same session.
//
//	GOA_SF_PASSWORD=<password> go test -tags integration -run TestLiveSegfault ./internal/sshsession/ -v
func TestLiveSegfaultReuse(t *testing.T) {
	password := os.Getenv("GOA_SF_PASSWORD")
	if password == "" {
		t.Skip("GOA_SF_PASSWORD not set")
	}
	t.Setenv("GOA_SF_PASSWORD", password)
	spec := segfaultSpec(t)
	mgr := sshsession.NewManager([]sshsession.HostSpec{spec})
	defer mgr.CloseAll()
	ctx := context.Background()

	connectElapsed := loginPhase(t, mgr, ctx)
	reuseElapsed := reusePhase(t, mgr, ctx)

	if live := mgr.Live(); len(live) != 1 || live[0].Runs != 3 {
		t.Fatalf("live = %+v, want one session with 3 commands", live)
	}
	// The reused commands must be far cheaper than the logged-in one; anything
	// near the gate cost would mean the session was dropped and re-established.
	if reuseElapsed > connectElapsed/2 {
		t.Errorf("reused command took %s vs connect %s: reuse is not effective", reuseElapsed, connectElapsed)
	}
}

// segfaultSpec is the host configuration the live test drives.
func segfaultSpec(t *testing.T) sshsession.HostSpec {
	t.Helper()
	return sshsession.HostSpec{
		ID:            "segfault",
		Host:          "segfault.net",
		User:          "root",
		PasswordEnv:   "GOA_SF_PASSWORD",
		HostKeyPolicy: sshsession.HostKeyAcceptNew,
		KnownHosts:    filepath.Join(t.TempDir(), "known_hosts"),
		Init:          segfaultRecipe(),
		DialTimeout:   20 * time.Second,
	}
}

// loginPhase pays the gate once and returns what the connect cost.
func loginPhase(t *testing.T, mgr *sshsession.Manager, ctx context.Context) time.Duration {
	t.Helper()
	start := time.Now()
	first, err := mgr.Run(ctx, "segfault", "id; uname -sr", "", 30*time.Second, nil)
	if err != nil {
		t.Fatalf("first run (connect + gate): %v", err)
	}
	elapsed := time.Since(start)
	t.Logf("connect + first command: %s", elapsed.Round(time.Millisecond))
	if !strings.Contains(first.Output, "uid=") {
		t.Fatalf("first output has no uid: %q", first.Output)
	}
	if !first.Connected {
		t.Error("first call must report a new connection")
	}
	return elapsed
}

// reusePhase proves two further commands ride the same shell, returning the
// time one of them took.
func reusePhase(t *testing.T, mgr *sshsession.Manager, ctx context.Context) time.Duration {
	t.Helper()
	start := time.Now()
	second, err := mgr.Run(ctx, "segfault", "echo reuse-ok; pwd", "", 30*time.Second, nil)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	elapsed := time.Since(start)
	t.Logf("reused command: %s", elapsed.Round(time.Millisecond))
	if !second.Reused {
		t.Error("second call must reuse the session")
	}
	if !strings.Contains(second.Output, "reuse-ok") {
		t.Fatalf("second output = %q", second.Output)
	}
	third, err := mgr.Run(ctx, "segfault", "printf 'count=%s\\n' 3", "", 30*time.Second, nil)
	if err != nil {
		t.Fatalf("third run: %v", err)
	}
	if !strings.Contains(third.Output, "count=3") {
		t.Fatalf("third output = %q", third.Output)
	}
	return elapsed
}
