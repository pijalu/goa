// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package sshsession

import (
	"regexp"
	"strings"
	"testing"
)

// TestExpandSend pins the template contract a skill's recipe relies on: the
// password placeholder is substituted at send time, so the secret never appears
// in configuration, and escapes become real control bytes.
func TestExpandSend(t *testing.T) {
	tests := []struct {
		name     string
		send     string
		password string
		want     string
	}{
		{name: "password", send: "${password}", password: "hunter2", want: "hunter2"},
		{name: "with newline", send: "${password}\\n", password: "hunter2", want: "hunter2\n"},
		{name: "escapes", send: "a\\tb\\rc\\\\n", want: "a\tb\rc\\n"},
		{name: "unknown placeholder kept", send: "${nope}", want: "${nope}"},
		{name: "empty password leaves marker", send: "x${password}", want: "x"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := expandSend(tc.send, tc.password, "bob", "example", 22)
			if got != tc.want {
				t.Fatalf("expandSend(%q) = %q, want %q", tc.send, got, tc.want)
			}
		})
	}
	if got, want := expandSend("${user}@${host}:${port}", "", "bob", "example", 2222), "bob@example:2222"; got != want {
		t.Fatalf("connection placeholders = %q, want %q", got, want)
	}
}

// TestRedactor pins that a secret never survives redaction, and that an empty
// secret is ignored instead of blanking the text.
func TestRedactor(t *testing.T) {
	red := NewRedactor("", "s3cr3t")
	if got := red.Redact("before s3cr3t after"); strings.Contains(got, "s3cr3t") {
		t.Fatalf("secret survived: %q", got)
	}
	if got := red.Redact("plain text"); got != "plain text" {
		t.Fatalf("plain text changed: %q", got)
	}
	if got := NewRedactor().Redact("anything"); got != "anything" {
		t.Fatalf("empty redactor changed text: %q", got)
	}
	if got := red.Add("other").Redact("other s3cr3t"); got != "*** ***" {
		t.Fatalf("chained redactor = %q, want both secrets masked", got)
	}
}

// TestCommandPayload_MarkersAreNotSelfMatching is the anti-confusion guarantee:
// the printf statements the payload sends never contain the resolved marker, so
// a pty that echoes the typed line cannot be mistaken for the command's answer.
func TestCommandPayload_MarkersAreNotSelfMatching(t *testing.T) {
	const nonce = "abc123"
	payload := commandPayload(nonce, "echo hi", "/tmp")
	if strings.Contains(payload, "@@GOA_B_"+nonce+"@@") {
		t.Fatalf("payload contains its own begin marker verbatim:\n%s", payload)
	}
	if strings.Contains(payload, "@@GOA_E_"+nonce+"@@ rc=") {
		t.Fatalf("payload contains its own end marker verbatim:\n%s", payload)
	}
	// And the resolved markers DO appear once the shell has interpreted it.
	begin := regexp.MustCompile(`printf '@@GOA_B_%s@@\\n' abc123`)
	if !begin.MatchString(payload) {
		t.Fatalf("begin marker statement missing:\n%s", payload)
	}
}

// TestCommandPayload_WorkdirUsesSubshell keeps a requested workdir from leaking
// into later commands on the same long-lived shell.
func TestCommandPayload_WorkdirUsesSubshell(t *testing.T) {
	payload := commandPayload("n1", "pwd", "/tmp/x")
	if !strings.Contains(payload, "(\ncd -- '/tmp/x' || exit 1\npwd\n)\n") {
		t.Fatalf("workdir is not confined to a subshell:\n%s", payload)
	}
	plain := commandPayload("n2", "pwd", "")
	if strings.Contains(plain, "cd --") {
		t.Fatalf("no workdir requested but a cd was emitted:\n%s", plain)
	}
}

// TestShellQuote pins single-quote escaping for paths with spaces and quotes.
func TestShellQuote(t *testing.T) {
	tests := map[string]string{
		"/tmp":  `'/tmp'`,
		"/a b":  `'/a b'`,
		"/it's": `'/it'\''s'`,
		"":      `''`,
	}
	for in, want := range tests {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestFoldCRLF and parseExitCode cover the pty line-ending and status parsing.
func TestFoldCRLFAndExitCode(t *testing.T) {
	if got := foldCRLF("a\r\nb\r\n"); got != "a\nb\n" {
		t.Errorf("foldCRLF = %q", got)
	}
	if got := parseExitCode([]string{"7"}); got != 7 {
		t.Errorf("parseExitCode = %d, want 7", got)
	}
	if got := parseExitCode([]string{"x"}); got != -1 {
		t.Errorf("parseExitCode(bad) = %d, want -1", got)
	}
	if got := parseExitCode(nil); got != -1 {
		t.Errorf("parseExitCode(nil) = %d, want -1", got)
	}
}

// TestHostSpecDefaults pins the zero-value handling the tool relies on.
func TestHostSpecDefaults(t *testing.T) {
	spec := HostSpec{Host: "h"}.withDefaults()
	if spec.Port != DefaultPort || spec.Term != DefaultTerm || spec.HostKeyPolicy != HostKeyStrict {
		t.Fatalf("defaults = %+v", spec)
	}
	if spec.DialTimeout != DefaultDialTimeout {
		t.Fatalf("dial timeout = %v", spec.DialTimeout)
	}
	if got := spec.addr(); got != "h:22" {
		t.Fatalf("addr = %q", got)
	}
	if got := spec.authUser(); got == "" {
		t.Fatal("authUser must never be empty")
	}
}

// TestPasswordErrors_NeverLeakTheSecret: a missing env var is reported by NAME,
// never by value, so a failure cannot put a secret in the transcript.
func TestPasswordErrors_NeverLeakTheSecret(t *testing.T) {
	spec := HostSpec{Host: "h", PasswordEnv: "GOA_DEFINITELY_UNSET_VAR"}
	_, err := spec.password()
	if err == nil {
		t.Fatal("missing password env var was accepted")
	}
	if !strings.Contains(err.Error(), "GOA_DEFINITELY_UNSET_VAR") {
		t.Fatalf("error does not name the variable: %v", err)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error leaked a secret: %v", err)
	}
}
