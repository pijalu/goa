// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package sshsession

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestExpandHome covers the tilde handling a configured path relies on.
func TestExpandHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home directory: %v", err)
	}
	tests := map[string]string{
		"":            "",
		"~":           home,
		"~/keys/foo":  filepath.Join(home, "keys", "foo"),
		"/abs/key":    "/abs/key",
		"relative/ke": "relative/ke",
		"~/odd~name":  filepath.Join(home, "odd~name"),
	}
	for in, want := range tests {
		got, err := ExpandHome(in)
		if err != nil {
			t.Fatalf("ExpandHome(%q): %v", in, err)
		}
		if got != want {
			t.Errorf("ExpandHome(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestKnownHostsPath pins the default file and the configured override.
func TestKnownHostsPath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home directory: %v", err)
	}
	got, err := knownHostsPath(HostSpec{})
	if err != nil {
		t.Fatalf("default path: %v", err)
	}
	if want := filepath.Join(home, ".ssh", "known_hosts"); got != want {
		t.Errorf("default known_hosts = %q, want %q", got, want)
	}
	got, err = knownHostsPath(HostSpec{KnownHosts: "~/custom_kh"})
	if err != nil {
		t.Fatalf("override path: %v", err)
	}
	if want := filepath.Join(home, "custom_kh"); got != want {
		t.Errorf("override known_hosts = %q, want %q", got, want)
	}
}

// TestHostKeyCallbackPolicies pins the three policies, including that strict
// reports a missing file instead of silently trusting.
func TestHostKeyCallbackPolicies(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent_known_hosts")
	if _, err := hostKeyCallback(HostSpec{HostKeyPolicy: HostKeyStrict, KnownHosts: missing}); err == nil {
		t.Fatal("strict accepted a missing known_hosts file")
	}
	cb, err := hostKeyCallback(HostSpec{HostKeyPolicy: HostKeyInsecure})
	if err != nil || cb == nil {
		t.Fatalf("insecure callback = %v, %v", cb, err)
	}
	if err := cb("h", nil, nil); err != nil {
		t.Errorf("insecure callback rejected: %v", err)
	}
	if cb, err := hostKeyCallback(HostSpec{HostKeyPolicy: HostKeyAcceptNew, KnownHosts: missing}); err != nil || cb == nil {
		t.Fatalf("accept-new callback = %v, %v", cb, err)
	}
}

// TestIsUnknownHost distinguishes "never seen" from "key changed": only the
// former may be recorded by accept-new.
func TestIsUnknownHost(t *testing.T) {
	if isUnknownHost(errors.New("plain error")) {
		t.Error("a plain error was treated as an unknown host")
	}
}

// TestPasswordFromCommand covers the keychain-lookup path, and pins that a
// failure names the mechanism without echoing anything secret.
func TestPasswordFromCommand(t *testing.T) {
	spec := HostSpec{PasswordCommand: `printf 'from-keychain\n'`}
	got, err := spec.password()
	if err != nil || got != "from-keychain" {
		t.Fatalf("password() = %q, %v", got, err)
	}
	failing := HostSpec{PasswordCommand: "exit 3"}
	_, err = failing.password()
	if !errors.Is(err, ErrNoSecret) {
		t.Fatalf("failing password_command = %v, want ErrNoSecret", err)
	}
	if !strings.Contains(err.Error(), "password_command") {
		t.Errorf("error does not name the mechanism: %v", err)
	}
	if got, err := (HostSpec{}).password(); err != nil || got != "" {
		t.Errorf("host without a password = %q, %v", got, err)
	}
}

// TestAuthMethodsFailures pins the configuration errors a broken host reports.
func TestAuthMethodsFailures(t *testing.T) {
	// Agent auth is a valid method whenever SSH_AUTH_SOCK resolves, so it must be
	// disabled explicitly for the "nothing configured" case.
	off := false
	noAgent := HostSpec{AgentAuth: &off}
	if _, err := authMethods(noAgent, ""); err == nil {
		t.Fatal("no authentication configured was accepted")
	}
	if _, err := authMethods(HostSpec{KeyFile: filepath.Join(t.TempDir(), "absent")}, ""); err == nil {
		t.Fatal("a missing key file was accepted")
	}
	badKey := filepath.Join(t.TempDir(), "bad_key")
	if err := os.WriteFile(badKey, []byte("not a key"), 0o600); err != nil {
		t.Fatalf("write bad key: %v", err)
	}
	if _, err := authMethods(HostSpec{KeyFile: badKey}, ""); err == nil {
		t.Fatal("an unparsable key file was accepted")
	}
	set, err := authMethods(noAgent, "pw")
	if err != nil || len(set.methods) != 1 {
		t.Fatalf("password auth = %+v, %v", set, err)
	}
	set.close()
}

// TestAgentAuthDisabled pins that agent_auth: false really removes the agent,
// even when SSH_AUTH_SOCK points somewhere.
func TestAgentAuthDisabled(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", filepath.Join(t.TempDir(), "no-socket"))
	off := false
	if got, closer := agentAuth(HostSpec{AgentAuth: &off}); got != nil || closer != nil {
		t.Fatalf("disabled agent auth returned %v", got)
	}
	// An unreachable socket is skipped rather than failing the connect.
	if got, closer := agentAuth(HostSpec{}); got != nil || closer != nil {
		t.Fatalf("unreachable agent socket returned %v", got)
	}
}

// TestDefaultDialRejectsUnconfiguredHost keeps a misconfiguration from reaching
// the network at all.
func TestDefaultDialRejectsUnconfiguredHost(t *testing.T) {
	off := false
	_, err := DefaultDial(context.Background(), HostSpec{Host: "127.0.0.1", Port: 1, AgentAuth: &off}, NewRedactor())
	if err == nil || !strings.Contains(err.Error(), "no authentication configured") {
		t.Fatalf("err = %v, want a configuration error", err)
	}
}

// TestDialSSHConnectionRefused covers the transport error path with a port that
// cannot be listening.
func TestDialSSHConnectionRefused(t *testing.T) {
	spec := HostSpec{Host: "127.0.0.1", Port: 1, HostKeyPolicy: HostKeyInsecure, DialTimeout: 500 * time.Millisecond}
	_, err := dialSSH(context.Background(), spec.withDefaults(), nil)
	if err == nil {
		t.Fatal("dial to a closed port succeeded")
	}
	if !strings.Contains(err.Error(), "connect") {
		t.Errorf("error = %v, want a connect failure", err)
	}
}

// TestWriteStringOnClosedSession pins the guard that keeps a late command from
// writing into a torn-down session.
func TestWriteStringOnClosedSession(t *testing.T) {
	sess := &Session{closed: true, notify: make(chan struct{}, 1)}
	if err := sess.writeString("x"); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("write to a closed session = %v, want ErrSessionClosed", err)
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("Close on a closed session = %v", err)
	}
}

// TestManagerHostsAndRedact pins the inspection surface and that redaction
// reaches a live session's secret.
func TestManagerHostsAndRedact(t *testing.T) {
	mgr := NewManager([]HostSpec{{ID: "b", Host: "hb"}, {ID: "a", Host: "ha"}})
	hosts := mgr.Hosts()
	if len(hosts) != 2 || hosts[0].ID != "a" || hosts[1].ID != "b" {
		t.Fatalf("hosts = %+v, want stable order a,b", hosts)
	}
	// Hosts must expose the effective configuration, not the raw one: a host
	// configured without a port renders as :22, never :0.
	if hosts[0].Port != DefaultPort || hosts[0].Term != DefaultTerm || hosts[0].HostKeyPolicy != HostKeyStrict {
		t.Fatalf("hosts[0] = %+v, want defaults applied", hosts[0])
	}
	mgr.SetSpecs([]HostSpec{{ID: "c", Host: "hc"}})
	if got := mgr.Hosts(); len(got) != 1 || got[0].Port != DefaultPort {
		t.Fatalf("hosts after SetSpecs = %+v, want one host with port %d", got, DefaultPort)
	}
	if got := mgr.Redact("a", "no session"); got != "no session" {
		t.Fatalf("Redact without a session = %q", got)
	}
	sess := &Session{redactor: NewRedactor("top-secret")}
	mgr.mu.Lock()
	mgr.sessions["a"] = sess
	mgr.mu.Unlock()
	if got := mgr.Redact("a", "value top-secret here"); strings.Contains(got, "top-secret") {
		t.Fatalf("manager redaction failed: %q", got)
	}
	if got := sess.Redact("top-secret"); got != redactedToken {
		t.Fatalf("session redaction = %q", got)
	}
}

// TestSetDial is the test seam: installing a dialer must be what acquire uses.
func TestSetDial(t *testing.T) {
	mgr := NewManager([]HostSpec{{ID: "box", Host: "h"}})
	called := 0
	mgr.SetDial(func(context.Context, HostSpec, Redactor) (*Session, error) {
		called++
		return nil, errors.New("dial refused")
	})
	if _, err := mgr.Connect(context.Background(), "box", nil); err == nil {
		t.Fatal("connect succeeded with a refusing dialer")
	}
	if called != 1 {
		t.Fatalf("dialer called %d times, want 1", called)
	}
}

// TestTakeLockedMissingGroup keeps an unmatched optional group from panicking
// the parser.
func TestTakeLockedMissingGroup(t *testing.T) {
	sess := &Session{buf: []byte("prefix value")}
	pat := regexp.MustCompile(`(\d+)?( value)`)
	res := sess.takeLocked(pat.FindSubmatchIndex(sess.buf))
	if res.before != "prefix" {
		t.Errorf("before = %q, want %q", res.before, "prefix")
	}
	if len(res.groups) != 2 || res.groups[0] != "" || res.groups[1] != " value" {
		t.Errorf("groups = %#v, want an empty first capture", res.groups)
	}
}
