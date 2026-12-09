// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

//go:build integration

package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/sshsession"
)

// TestLiveSegfaultTool drives the ssh_bash TOOL against the real host, so the
// whole path is exercised: schema input, session reuse, login recipe, rendering
// and secret redaction. A password gate plus a 60 s provisioning countdown makes
// segfault.net the worst case for "pay the connect cost once".
//
//	GOA_SF_PASSWORD=<password> go test -tags integration -run TestLiveSegfaultTool ./tools/ -v
func TestLiveSegfaultTool(t *testing.T) {
	password := liveSegfaultPassword(t)
	spec := liveSegfaultSpec(t)
	mgr := sshsession.NewManager([]sshsession.HostSpec{spec})
	defer mgr.CloseAll()
	tool := &SSHBashTool{Manager: mgr}
	ctx := context.Background()

	connectElapsed, first := liveRunTool(t, ctx, tool, `{"host_id":"segfault","command":"id -u; uname -sr; echo live-ok","timeout":180}`)
	t.Logf("connect + first command: %s", connectElapsed.Round(time.Millisecond))
	for _, want := range []string{"0", "live-ok"} {
		if !strings.Contains(first, want) {
			t.Fatalf("first tool output missing %q: %s", want, first)
		}
	}
	if !strings.Contains(first, "new connection") {
		t.Errorf("first call should report a new connection: %s", first)
	}
	liveAssertNoSecret(t, first, password)

	reuseElapsed, second := liveRunTool(t, ctx, tool, `{"host_id":"segfault","command":"pwd; echo reuse-ok","timeout":60}`)
	t.Logf("reused command: %s", reuseElapsed.Round(time.Millisecond))
	if !strings.Contains(second, "reuse-ok") || !strings.Contains(second, "reused") {
		t.Fatalf("second tool output should ride the session: %s", second)
	}
	liveAssertNoSecret(t, second, password)
	if reuseElapsed > connectElapsed/2 {
		t.Errorf("reused command took %s vs connect %s: reuse is not effective", reuseElapsed, connectElapsed)
	}

	liveAssertSessions(t, tool)
}

// liveRunTool executes one tool call and returns what it cost plus its output.
func liveRunTool(t *testing.T, ctx context.Context, tool *SSHBashTool, input string) (time.Duration, string) {
	t.Helper()
	start := time.Now()
	out, err := tool.ExecuteContext(ctx, input)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("tool %s: %v", input, err)
	}
	return elapsed, out
}

// liveAssertNoSecret fails if the password ever reaches the model.
func liveAssertNoSecret(t *testing.T, out, password string) {
	t.Helper()
	if strings.Contains(out, password) {
		t.Fatalf("password leaked into tool output: %s", out)
	}
}

// liveAssertSessions checks the sessions action reports the live connection.
func liveAssertSessions(t *testing.T, tool *SSHBashTool) {
	t.Helper()
	out, err := tool.ExecuteContext(context.Background(), `{"action":"sessions"}`)
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	if !strings.Contains(out, "segfault") || !strings.Contains(out, "live") {
		t.Errorf("sessions output should list the live host: %s", out)
	}
	t.Logf("sessions:\n%s", out)
}

// liveSegfaultPassword reads the gate password from the environment.
func liveSegfaultPassword(t *testing.T) string {
	t.Helper()
	password := os.Getenv("GOA_SF_PASSWORD")
	if password == "" {
		t.Skip("GOA_SF_PASSWORD not set")
	}
	return password
}

// liveSegfaultSpec is the host configuration the live test drives.
func liveSegfaultSpec(t *testing.T) sshsession.HostSpec {
	t.Helper()
	return sshsession.HostSpec{
		ID:            "segfault",
		Host:          "segfault.net",
		User:          "root",
		PasswordEnv:   "GOA_SF_PASSWORD",
		HostKeyPolicy: sshsession.HostKeyAcceptNew,
		KnownHosts:    filepath.Join(t.TempDir(), "known_hosts"),
		Init: []sshsession.InitStep{
			{Expect: `Press ENTER to continue\.\.\.`, Send: `\n`, Timeout: 30 * time.Second},
			{Expect: `Press ENTER to continue\.\.\.`, Send: `\n`, Timeout: 30 * time.Second, Optional: true},
			{Expect: `Continuing in \d+ sec`, Timeout: 30 * time.Second, Optional: true},
			{Expect: `Continuing in 1 sec`, Timeout: 100 * time.Second},
		},
		DialTimeout: 20 * time.Second,
	}
}
