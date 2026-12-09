// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package sshsession_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/pijalu/goa/internal/sshsession"
	"github.com/pijalu/goa/internal/sshsession/sshtest"
)

const (
	testPassword = "s3cr3t-pass"
	// redactedToken mirrors the package's placeholder; the test asserts the
	// secret is GONE, which is the part that matters here.
	redactedToken = "***"
)

// newTestServer starts a loopback SSH server accepting testPassword.
func newTestServer(t *testing.T) *sshtest.Server {
	t.Helper()
	srv, err := sshtest.Start(testPassword)
	if err != nil {
		t.Fatalf("start ssh test server: %v", err)
	}
	t.Cleanup(srv.Close)
	return srv
}

// newTestManager wires a manager to the in-process server.
func newTestManager(t *testing.T, srv *sshtest.Server) *sshsession.Manager {
	t.Helper()
	t.Setenv("GOA_TEST_SSH_PASSWORD", testPassword)
	spec := srv.Spec("box")
	spec.PasswordEnv = "GOA_TEST_SSH_PASSWORD"
	mgr := sshsession.NewManager([]sshsession.HostSpec{spec})
	t.Cleanup(mgr.CloseAll)
	return mgr
}

// TestManager_ReusesOneConnection is the core contract: several commands ride a
// single SSH connection and pay the login cost once.
func TestManager_ReusesOneConnection(t *testing.T) {
	srv := newTestServer(t)
	mgr := newTestManager(t, srv)
	ctx := context.Background()

	first, err := mgr.Run(ctx, "box", "echo one", "", 5*time.Second, nil)
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	if !first.Connected || first.Reused {
		t.Errorf("first run flags = connected:%v reused:%v, want connected", first.Connected, first.Reused)
	}
	for _, cmd := range []string{"echo two", "echo three"} {
		res, err := mgr.Run(ctx, "box", cmd, "", 5*time.Second, nil)
		if err != nil {
			t.Fatalf("%s: %v", cmd, err)
		}
		if !res.Reused || res.Connected {
			t.Errorf("%s flags = connected:%v reused:%v, want reused", cmd, res.Connected, res.Reused)
		}
	}
	if got := srv.Connections(); got != 1 {
		t.Fatalf("connections = %d, want 1 (session must be reused)", got)
	}
	if live := mgr.Live(); len(live) != 1 || live[0].Runs != 3 {
		t.Fatalf("live sessions = %+v, want 1 session with 3 runs", live)
	}
}

// TestRun_CapturesOutputExitCodeAndWorkdir pins the marker framing: output,
// status and workdir are attributed to the right command, and the workdir does
// not leak into the next one on the reused shell.
func TestRun_CapturesOutputExitCodeAndWorkdir(t *testing.T) {
	srv := newTestServer(t)
	mgr := newTestManager(t, srv)
	ctx := context.Background()
	dir := t.TempDir()

	res, err := mgr.Run(ctx, "box", "printf 'a\\nb\\n'; (exit 3)", dir, 5*time.Second, nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(res.Output, "a\nb") {
		t.Errorf("output = %q, want the two lines", res.Output)
	}
	if res.ExitCode != 3 {
		t.Errorf("exit code = %d, want 3", res.ExitCode)
	}

	pwd, err := mgr.Run(ctx, "box", "pwd", dir, 5*time.Second, nil)
	if err != nil {
		t.Fatalf("pwd: %v", err)
	}
	if strings.TrimSpace(pwd.Output) != dir {
		t.Errorf("pwd = %q, want %q", strings.TrimSpace(pwd.Output), dir)
	}
	home, err := mgr.Run(ctx, "box", "pwd", "", 5*time.Second, nil)
	if err != nil {
		t.Fatalf("pwd home: %v", err)
	}
	if strings.TrimSpace(home.Output) == dir {
		t.Errorf("workdir leaked into the following command: %q", home.Output)
	}
}

// TestRun_RedactsPassword keeps the secret out of everything the model can see.
func TestRun_RedactsPassword(t *testing.T) {
	srv := newTestServer(t)
	mgr := newTestManager(t, srv)

	res, err := mgr.Run(context.Background(), "box", "echo "+testPassword, "", 5*time.Second, nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if strings.Contains(res.Output, testPassword) {
		t.Fatalf("output leaked the password: %q", res.Output)
	}
	if !strings.Contains(res.Output, redactedToken) {
		t.Errorf("output = %q, want the redaction token", res.Output)
	}
}

// TestInitRecipe_DrivesLoginGate proves the recipe runs once at connect and that
// its Send lands in the remote shell (which is what a real gate needs).
func TestInitRecipe_DrivesLoginGate(t *testing.T) {
	srv := newTestServer(t)
	srv.Banner = "Press ENTER to continue...\n"
	mgr := newTestManager(t, srv)
	init := []sshsession.InitStep{
		{Expect: `Press ENTER`, Send: "echo INIT_OK\n"},
		{Expect: `INIT_OK`},
	}
	ctx := context.Background()

	stats, err := mgr.Connect(ctx, "box", init)
	if err != nil {
		t.Fatalf("connect with recipe: %v", err)
	}
	if stats.Runs != 0 {
		t.Errorf("runs before a command = %d, want 0", stats.Runs)
	}
	res, err := mgr.Run(ctx, "box", "echo after", "", 5*time.Second, nil)
	if err != nil {
		t.Fatalf("run after recipe: %v", err)
	}
	if !res.Reused {
		t.Error("run after an explicit connect must reuse the session")
	}
	if !strings.Contains(res.Output, "after") {
		t.Errorf("output = %q, want the command output", res.Output)
	}
	if got := srv.Connections(); got != 1 {
		t.Errorf("connections = %d, want 1", got)
	}
}

// TestInitRecipe_StaleStepFailsAndOptionalTolerates pins both halves of the
// recipe contract: a stale required step fails the connect instead of silently
// yielding a session nobody validated, an optional one is skipped.
func TestInitRecipe_StaleStepFailsAndOptionalTolerates(t *testing.T) {
	srv := newTestServer(t)
	mgr := newTestManager(t, srv)
	ctx := context.Background()

	stale := []sshsession.InitStep{{Expect: `NEVER_APPEARS`, Timeout: 150 * time.Millisecond}}
	if _, err := mgr.Connect(ctx, "box", stale); !errors.Is(err, sshsession.ErrTimeout) {
		t.Fatalf("connect with stale required step = %v, want ErrTimeout", err)
	}
	tolerated := []sshsession.InitStep{{Expect: `NEVER_APPEARS`, Timeout: 150 * time.Millisecond, Optional: true}}
	if _, err := mgr.Connect(ctx, "box", tolerated); err != nil {
		t.Fatalf("connect with optional stale step: %v", err)
	}
}

// TestRun_TimeoutDropsSession: a timeout leaves the stream unsynchronized, so the
// session must be closed and the NEXT call must reconnect instead of returning
// the late output as its own.
func TestRun_TimeoutDropsSession(t *testing.T) {
	srv := newTestServer(t)
	mgr := newTestManager(t, srv)
	ctx := context.Background()

	if _, err := mgr.Run(ctx, "box", "echo warm", "", 5*time.Second, nil); err != nil {
		t.Fatalf("warmup: %v", err)
	}
	_, err := mgr.Run(ctx, "box", "sleep 5", "", 150*time.Millisecond, nil)
	if !errors.Is(err, sshsession.ErrTimeout) {
		t.Fatalf("slow command = %v, want ErrTimeout", err)
	}
	if live := mgr.Live(); len(live) != 0 {
		t.Fatalf("live sessions after a timeout = %+v, want none", live)
	}
	res, err := mgr.Run(ctx, "box", "echo fresh", "", 5*time.Second, nil)
	if err != nil {
		t.Fatalf("run after timeout: %v", err)
	}
	if !res.Connected {
		t.Error("the call after a dropped session must report a new connection")
	}
	if got := srv.Connections(); got != 2 {
		t.Errorf("connections = %d, want 2", got)
	}
}

// TestManager_CloseAndCloseAll pins the shutdown path: closing ends the
// connection, and the next call dials again.
func TestManager_CloseAndCloseAll(t *testing.T) {
	srv := newTestServer(t)
	mgr := newTestManager(t, srv)
	ctx := context.Background()

	if _, err := mgr.Run(ctx, "box", "echo one", "", 5*time.Second, nil); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !mgr.Close("box") {
		t.Fatal("Close reported no session")
	}
	if mgr.Close("box") {
		t.Error("second Close reported a session")
	}
	if _, err := mgr.Run(ctx, "box", "echo two", "", 5*time.Second, nil); err != nil {
		t.Fatalf("run after close: %v", err)
	}
	mgr.CloseAll()
	if live := mgr.Live(); len(live) != 0 {
		t.Fatalf("live sessions after CloseAll = %+v, want none", live)
	}
	if got := srv.Connections(); got != 2 {
		t.Errorf("connections = %d, want 2", got)
	}
}

// TestManager_UnknownHost reports a configured-host miss without dialing.
func TestManager_UnknownHost(t *testing.T) {
	mgr := sshsession.NewManager(nil)
	if _, err := mgr.Run(context.Background(), "nope", "true", "", time.Second, nil); !errors.Is(err, sshsession.ErrHostNotFound) {
		t.Fatalf("err = %v, want ErrHostNotFound", err)
	}
}

// TestSetSpecs_ClosesVanishedHosts: a config reload closes the sessions of hosts
// that disappeared, so a removed host cannot keep a connection alive.
func TestSetSpecs_ClosesVanishedHosts(t *testing.T) {
	srv := newTestServer(t)
	mgr := newTestManager(t, srv)
	ctx := context.Background()
	if _, err := mgr.Run(ctx, "box", "echo one", "", 5*time.Second, nil); err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(mgr.Live()) != 1 {
		t.Fatalf("expected one live session before the reload")
	}
	mgr.SetSpecs(nil)
	if live := mgr.Live(); len(live) != 0 {
		t.Fatalf("live sessions after removing the host = %+v, want none", live)
	}
}

// TestHostKeyPolicies pins strict rejection and accept-new recording: the tool
// must never silently trust a key it was not told to trust.
func TestHostKeyPolicies(t *testing.T) {
	srv := newTestServer(t)
	t.Setenv("GOA_TEST_SSH_PASSWORD", testPassword)
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")

	strict := srv.Spec("strict")
	strict.PasswordEnv = "GOA_TEST_SSH_PASSWORD"
	strict.KnownHosts = knownHosts
	strict.HostKeyPolicy = sshsession.HostKeyStrict
	if _, err := sshsession.NewManager([]sshsession.HostSpec{strict}).Connect(context.Background(), "strict", nil); err == nil {
		t.Fatal("strict policy accepted an unknown host key")
	}

	accept := srv.Spec("accept")
	accept.PasswordEnv = "GOA_TEST_SSH_PASSWORD"
	accept.KnownHosts = knownHosts
	accept.HostKeyPolicy = sshsession.HostKeyAcceptNew
	mgr := sshsession.NewManager([]sshsession.HostSpec{accept})
	if _, err := mgr.Connect(context.Background(), "accept", nil); err != nil {
		t.Fatalf("accept-new refused the first contact: %v", err)
	}
	mgr.CloseAll()
	if _, err := mgr.Connect(context.Background(), "accept", nil); err != nil {
		t.Fatalf("accept-new refused the recorded key: %v", err)
	}
	mgr.CloseAll()
	written, err := os.ReadFile(knownHosts)
	if err != nil {
		t.Fatalf("read known_hosts: %v", err)
	}
	if len(written) == 0 {
		t.Fatal("accept-new did not record the host key")
	}
	// A changed key must still be refused, not re-recorded. Pin a key the server
	// does not hold on the SAME host:port (a different port would be a different
	// host and correctly unknown).
	changedFile := filepath.Join(t.TempDir(), "changed_known_hosts")
	writePinnedKey(t, changedFile, srv.Addr())
	changed := accept
	changed.KnownHosts = changedFile
	if _, err := sshsession.NewManager([]sshsession.HostSpec{changed}).Connect(context.Background(), "accept", nil); err == nil {
		t.Fatal("accept-new accepted a changed host key")
	}
}

// writePinnedKey records an unrelated public key for addr, the state a host-key
// change leaves behind.
func writePinnedKey(t *testing.T, path, addr string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate pinned key: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("wrap pinned key: %v", err)
	}
	line := knownhosts.Line([]string{knownhosts.Normalize(addr)}, sshPub)
	if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
		t.Fatalf("write pinned known_hosts: %v", err)
	}
}
