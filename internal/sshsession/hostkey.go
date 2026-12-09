// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package sshsession

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// hostKeyCallback builds the verification policy for a host. Verification is
// never silently skipped: strict is the default and reports a missing or
// mismatched key, accept-new records an unknown key once but still rejects a
// changed one, and insecure must be configured explicitly.
func hostKeyCallback(spec HostSpec) (ssh.HostKeyCallback, error) {
	switch spec.HostKeyPolicy {
	case HostKeyInsecure:
		return ssh.InsecureIgnoreHostKey(), nil
	case HostKeyAcceptNew:
		return acceptNewCallback(spec)
	default:
		path, err := knownHostsPath(spec)
		if err != nil {
			return nil, err
		}
		cb, err := knownhosts.New(path)
		if err != nil {
			return nil, fmt.Errorf("ssh_bash: known_hosts %s unusable (set host_key_policy: accept-new to trust the first key): %w", path, err)
		}
		return cb, nil
	}
}

// acceptNewCallback trusts an unknown host key once, persists it, and still
// rejects a key that CHANGED — the difference between first contact and a
// man-in-the-middle.
func acceptNewCallback(spec HostSpec) (ssh.HostKeyCallback, error) {
	path, err := knownHostsPath(spec)
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		mu.Lock()
		defer mu.Unlock()
		// Re-read per verification: the file grows as hosts are trusted, and a
		// stale callback would re-trust a key that was later pinned differently.
		if cb, err := knownhosts.New(path); err == nil {
			if err := cb(hostname, remote, key); err == nil {
				return nil
			} else if !isUnknownHost(err) {
				return err
			}
		}
		return appendKnownHost(path, hostname, key)
	}, nil
}

// isUnknownHost reports whether a knownhosts error means "no key recorded for
// this host" as opposed to "a different key is recorded".
func isUnknownHost(err error) bool {
	var keyErr *knownhosts.KeyError
	if !errors.As(err, &keyErr) {
		return false
	}
	return len(keyErr.Want) == 0
}

// appendKnownHost records a key for the host, creating the file 0600 when it
// does not exist yet.
func appendKnownHost(path, hostname string, key ssh.PublicKey) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("ssh_bash: create %s: %w", dir, err)
		}
	}
	line := knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("ssh_bash: record host key in %s: %w", path, err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		return fmt.Errorf("ssh_bash: record host key in %s: %w", path, err)
	}
	return nil
}

// knownHostsPath resolves the known_hosts file to verify against.
func knownHostsPath(spec HostSpec) (string, error) {
	if spec.KnownHosts != "" {
		return ExpandHome(spec.KnownHosts)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("ssh_bash: locate home directory: %w", err)
	}
	return filepath.Join(home, ".ssh", "known_hosts"), nil
}

// ExpandHome resolves a leading ~ or ~/ in a configured path.
func ExpandHome(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("ssh_bash: locate home directory: %w", err)
	}
	if path == "~" {
		return home, nil
	}
	return filepath.Join(home, path[2:]), nil
}
