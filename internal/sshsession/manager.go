// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package sshsession

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

// DialFunc establishes one session. Manager uses DefaultDial in production and
// tests substitute their own.
type DialFunc func(ctx context.Context, spec HostSpec, prior Redactor) (*Session, error)

// Manager owns every live session. It is created once per goa process and
// closed on shutdown, which is what bounds session lifetime to the process: no
// state is written to disk, so a restart always starts from a fresh connect.
type Manager struct {
	mu       sync.Mutex
	specs    map[string]HostSpec
	sessions map[string]*Session
	dial     DialFunc
}

// NewManager builds a manager for the given hosts.
func NewManager(specs []HostSpec) *Manager {
	m := &Manager{
		specs:    make(map[string]HostSpec, len(specs)),
		sessions: make(map[string]*Session, len(specs)),
		dial:     DefaultDial,
	}
	for _, spec := range specs {
		spec = spec.withDefaults()
		m.specs[spec.ID] = spec
	}
	return m
}

// SetSpecs replaces the configured hosts (config reload). Live sessions for
// hosts that disappeared are closed; the rest are kept, so a reload does not
// force a reconnect.
func (m *Manager) SetSpecs(specs []HostSpec) {
	next := make(map[string]HostSpec, len(specs))
	for _, spec := range specs {
		spec = spec.withDefaults()
		next[spec.ID] = spec
	}
	m.mu.Lock()
	m.specs = next
	stale := make([]*Session, 0, len(m.sessions))
	for id, sess := range m.sessions {
		if _, ok := next[id]; !ok {
			stale = append(stale, sess)
			delete(m.sessions, id)
		}
	}
	m.mu.Unlock()
	for _, sess := range stale {
		_ = sess.Close()
	}
}

// SetDial replaces the dialer (tests only).
func (m *Manager) SetDial(dial DialFunc) {
	m.mu.Lock()
	m.dial = dial
	m.mu.Unlock()
}

// Hosts lists the configured hosts in stable order, with defaults applied so a
// caller sees the effective port, terminal and policies rather than the raw
// config.
func (m *Manager) Hosts() []HostSpec {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]HostSpec, 0, len(m.specs))
	for _, spec := range m.specs {
		out = append(out, spec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Connect establishes the session for a host (if absent) and returns its state.
// It exists so a caller can pay the login cost — and run the init recipe —
// before the first real command.
func (m *Manager) Connect(ctx context.Context, hostID string, init []InitStep) (Stats, error) {
	sess, _, err := m.acquire(ctx, hostID, init)
	if err != nil {
		return Stats{}, err
	}
	return sess.Stats(), nil
}

// Run executes a command on the host's session, connecting first when none
// exists. A command that fails mid-exchange closes the session instead of
// reusing a stream that is no longer synchronized: the next call reconnects.
func (m *Manager) Run(ctx context.Context, hostID, command, workdir string, timeout time.Duration, init []InitStep) (Result, error) {
	sess, connected, err := m.acquire(ctx, hostID, init)
	if err != nil {
		return Result{}, err
	}
	sess.execMu.Lock()
	res, runErr := sess.run(ctx, command, workdir, timeout)
	sess.execMu.Unlock()
	if runErr != nil {
		m.drop(hostID, sess)
		return Result{}, runErr
	}
	res.Connected = connected
	res.Reused = !connected
	return res, nil
}

// Close ends one host's session, reporting whether one was live.
func (m *Manager) Close(hostID string) bool {
	m.mu.Lock()
	sess, ok := m.sessions[hostID]
	if ok {
		delete(m.sessions, hostID)
	}
	m.mu.Unlock()
	if ok {
		_ = sess.Close()
	}
	return ok
}

// CloseAll tears every session down. Called on goa shutdown.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	sessions := make([]*Session, 0, len(m.sessions))
	for _, sess := range m.sessions {
		sessions = append(sessions, sess)
	}
	m.sessions = make(map[string]*Session, len(m.specs))
	m.mu.Unlock()
	for _, sess := range sessions {
		_ = sess.Close()
	}
}

// Redact masks the host's secret in text. A caller renders a command header or a
// diagnostic through it so the session's password cannot leak into a transcript
// even when the command itself contains it.
func (m *Manager) Redact(hostID, text string) string {
	m.mu.Lock()
	sess := m.sessions[hostID]
	m.mu.Unlock()
	if sess == nil {
		return text
	}
	return sess.Redact(text)
}

// Live returns the stats of every live session in stable host order.
func (m *Manager) Live() []Stats {
	m.mu.Lock()
	sessions := make([]*Session, 0, len(m.sessions))
	for _, sess := range m.sessions {
		sessions = append(sessions, sess)
	}
	m.mu.Unlock()
	out := make([]Stats, 0, len(sessions))
	for _, sess := range sessions {
		if sess.Closed() {
			continue
		}
		out = append(out, sess.Stats())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].HostID < out[j].HostID })
	return out
}

// acquire returns the host's session, creating it when missing. The bool
// reports whether THIS call created it.
func (m *Manager) acquire(ctx context.Context, hostID string, init []InitStep) (*Session, bool, error) {
	m.mu.Lock()
	if sess := m.sessions[hostID]; sess != nil && !sess.Closed() {
		m.mu.Unlock()
		return sess, false, nil
	}
	spec, ok := m.specs[hostID]
	dial := m.dial
	m.mu.Unlock()
	if !ok {
		return nil, false, fmt.Errorf("%w: %q", ErrHostNotFound, hostID)
	}
	if len(init) > 0 {
		spec.Init = init
	}
	sess, err := dial(ctx, spec, NewRedactor())
	if err != nil {
		return nil, false, err
	}
	m.mu.Lock()
	if existing := m.sessions[hostID]; existing != nil && !existing.Closed() {
		// Another caller connected while this one was dialing: keep the live
		// session and discard the duplicate rather than leaking it.
		m.mu.Unlock()
		_ = sess.Close()
		return existing, false, nil
	}
	m.sessions[hostID] = sess
	m.mu.Unlock()
	return sess, true, nil
}

// drop closes a session that can no longer be trusted, if it is still current.
func (m *Manager) drop(hostID string, sess *Session) {
	m.mu.Lock()
	current := m.sessions[hostID]
	if current == sess {
		delete(m.sessions, hostID)
	}
	m.mu.Unlock()
	if current == sess {
		_ = sess.Close()
	}
}
