// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

// Package sshsession owns reusable SSH shell sessions for the ssh_bash tool.
//
// A session is ONE authenticated SSH connection carrying ONE interactive shell
// on a pty. Every command written to it reuses that shell, so the login cost —
// and any interactive gate the remote host imposes — is paid once per session
// instead of once per command. Sessions live in memory for the lifetime of the
// goa process: nothing is persisted, and Manager.CloseAll tears everything down
// on shutdown.
//
// Secrets: a password resolved from the environment or a command is held by the
// Session struct alone. It is never part of a result, an error, a rendered
// widget or a log line, and every output string passes through the session's
// redactor before it is returned.
package sshsession

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Defaults applied when a HostSpec leaves a field zero.
const (
	// DefaultPort is the SSH port.
	DefaultPort = 22
	// DefaultTerm is the TERM requested for the remote pty.
	DefaultTerm = "xterm-256color"
	// DefaultDialTimeout bounds the TCP+handshake phase.
	DefaultDialTimeout = 15 * time.Second
	// DefaultInitTimeout bounds one init step's expect wait.
	DefaultInitTimeout = 30 * time.Second
	// DefaultRunTimeout bounds one command's execution.
	DefaultRunTimeout = 60 * time.Second
	// DefaultCols and DefaultRows size the pty. A wide pty keeps the remote
	// shell from wrapping long lines mid-output.
	DefaultCols = 512
	DefaultRows = 64
	// redactedToken replaces a secret occurrence in returned text.
	redactedToken = "***"
)

// Host key policies understood by HostSpec.HostKeyPolicy.
const (
	// HostKeyStrict requires the host key to be present and matching in the
	// known_hosts file (OpenSSH's StrictHostKeyChecking=yes).
	HostKeyStrict = "strict"
	// HostKeyAcceptNew trusts an unknown key once and records it, while still
	// rejecting a CHANGED key (StrictHostKeyChecking=accept-new).
	HostKeyAcceptNew = "accept-new"
	// HostKeyInsecure disables verification entirely. It exists for throwaway
	// hosts and is never a default.
	HostKeyInsecure = "insecure"
)

// InitStep is one expect/send pair of a login recipe. A recipe lets a skill
// describe how a host must be driven before it yields a usable shell: wait for
// a prompt, send a keypress or a command, repeat.
//
// Expect is a regular expression matched against the raw session output. Send
// is written verbatim after placeholder expansion (${password}, ${user},
// ${host}, ${port}) and escape decoding (\n, \r, \t, \\). An empty Send is
// allowed: a step can be pure output-draining.
type InitStep struct {
	Expect  string        `yaml:"expect"`
	Send    string        `yaml:"send"`
	Timeout time.Duration `yaml:"timeout"`
	// Optional makes a missing Expect non-fatal: the recipe continues with
	// whatever output is pending. Without it a step that never matches fails
	// the connect, which is what catches a stale recipe.
	Optional bool `yaml:"optional"`
}

// HostSpec is one configured SSH target.
type HostSpec struct {
	ID   string
	Host string
	Port int
	User string
	// KeyFile is a private key path. Empty means "no key auth".
	KeyFile string
	// PasswordEnv names the environment variable holding the password. The
	// value is read at connect time and never echoed.
	PasswordEnv string
	// PasswordCommand is a shell command that prints the password on stdout
	// (e.g. a keychain lookup). Ignored when PasswordEnv is set.
	PasswordCommand string
	// KnownHosts overrides the known_hosts path.
	KnownHosts string
	// HostKeyPolicy is one of HostKeyStrict (default), HostKeyAcceptNew,
	// HostKeyInsecure.
	HostKeyPolicy string
	// Init is the login recipe executed once, right after the shell starts.
	Init []InitStep
	// Term overrides DefaultTerm.
	Term string
	// DialTimeout overrides DefaultDialTimeout.
	DialTimeout time.Duration
	// AgentAuth enables ssh-agent authentication (SSH_AUTH_SOCK). Nil means
	// enabled.
	AgentAuth *bool
}

// withDefaults returns the spec with zero fields filled in.
func (s HostSpec) withDefaults() HostSpec {
	if s.Port == 0 {
		s.Port = DefaultPort
	}
	if s.Term == "" {
		s.Term = DefaultTerm
	}
	if s.DialTimeout <= 0 {
		s.DialTimeout = DefaultDialTimeout
	}
	if s.HostKeyPolicy == "" {
		s.HostKeyPolicy = HostKeyStrict
	}
	return s
}

// authUser is the login name, defaulting to the local user the way OpenSSH
// does.
func (s HostSpec) authUser() string {
	if s.User != "" {
		return s.User
	}
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return "root"
}

// addr is the host:port dial target.
func (s HostSpec) addr() string {
	return fmt.Sprintf("%s:%d", s.Host, s.Port)
}

// ErrNoSecret reports a password that was configured but not obtainable.
// It never contains the secret itself.
var ErrNoSecret = errors.New("sshsession: password unavailable")

// password resolves the configured password. The returned string is the only
// copy the caller may hold and must never be formatted into an error.
func (s HostSpec) password() (string, error) {
	if s.PasswordEnv != "" {
		v, ok := os.LookupEnv(s.PasswordEnv)
		if !ok {
			return "", fmt.Errorf("%w: environment variable %s is not set", ErrNoSecret, s.PasswordEnv)
		}
		return strings.TrimRight(v, "\r\n"), nil
	}
	if s.PasswordCommand != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "sh", "-c", s.PasswordCommand).Output()
		if err != nil {
			// The command's stderr may hold the secret's source, but never the
			// secret itself; report only the failure.
			return "", fmt.Errorf("%w: password_command failed: %v", ErrNoSecret, err)
		}
		return strings.TrimRight(string(out), "\r\n"), nil
	}
	return "", nil
}

// Redactor removes secrets from text before it leaves the package.
type Redactor struct {
	secrets []string
}

// NewRedactor builds a redactor for the given secrets. Empty secrets are
// ignored so a host without a password does not redact every position of the
// string.
func NewRedactor(secrets ...string) Redactor {
	kept := make([]string, 0, len(secrets))
	for _, s := range secrets {
		if s != "" {
			kept = append(kept, s)
		}
	}
	return Redactor{secrets: kept}
}

// Redact replaces every secret occurrence with "***".
func (r Redactor) Redact(text string) string {
	if len(r.secrets) == 0 || text == "" {
		return text
	}
	for _, s := range r.secrets {
		text = strings.ReplaceAll(text, s, redactedToken)
	}
	return text
}

// Add returns a redactor that also strips the given secret.
func (r Redactor) Add(secret string) Redactor {
	if secret == "" {
		return r
	}
	next := make([]string, 0, len(r.secrets)+1)
	next = append(next, r.secrets...)
	next = append(next, secret)
	return Redactor{secrets: next}
}

var placeholderPattern = regexp.MustCompile(`\$\{(password|user|host|port)\}`)

// expandSend resolves a step's Send template. The password is substituted from
// the caller-provided value so it never has to appear in configuration.
func expandSend(send, password, user, host string, port int) string {
	out := placeholderPattern.ReplaceAllStringFunc(send, func(m string) string {
		switch strings.TrimSuffix(strings.TrimPrefix(m, "${"), "}") {
		case "password":
			return password
		case "user":
			return user
		case "host":
			return host
		case "port":
			return fmt.Sprintf("%d", port)
		}
		return m
	})
	return decodeEscapes(out)
}

// decodeEscapes turns the two-character escape sequences a YAML/config recipe
// carries into the bytes a terminal expects.
func decodeEscapes(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	replacer := strings.NewReplacer(`\n`, "\n", `\r`, "\r", `\t`, "\t", `\\`, `\`)
	return replacer.Replace(s)
}
