// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package sshsession

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// Errors returned by the package. None of them embeds a secret.
var (
	// ErrTimeout reports a command or an init step that outlived its budget. A
	// timeout poisons the session: the remote shell may still be executing, so
	// the session is closed instead of being reused out of sync.
	ErrTimeout = errors.New("sshsession: timed out")
	// ErrHostNotFound reports an unknown host_id.
	ErrHostNotFound = errors.New("sshsession: host not configured")
	// ErrSessionClosed reports a write to a session that is already gone.
	ErrSessionClosed = errors.New("sshsession: session closed")
)

// Result is one command's outcome on a reused session.
type Result struct {
	// Output is everything the command wrote, with CRLF folded to LF and any
	// configured secret redacted.
	Output string
	// ExitCode is the remote command's status.
	ExitCode int
	// Duration is the round trip on the live session, not a login cost.
	Duration time.Duration
	// Reused reports that this call ran on an existing session.
	Reused bool
	// Connected reports that this call paid for the connection (and its init
	// recipe) because no session existed.
	Connected bool
}

// Session is one authenticated SSH connection with one interactive shell on a
// pty. All commands run on that shell; there is deliberately no per-command
// channel, which is what makes reuse meaningful for hosts whose login is
// expensive or gated.
type Session struct {
	spec     HostSpec
	client   *ssh.Client
	shell    *ssh.Session
	stdin    io.WriteCloser
	closers  []io.Closer
	password string
	redactor Redactor
	notify   chan struct{}

	// execMu serializes command exchanges: one shell cannot interleave two
	// commands, or their markers would cross. It is separate from mu so a running
	// command never blocks a status read or a write to the buffer.
	execMu sync.Mutex
	// mu guards the session state and the output buffer.
	mu      sync.Mutex
	buf     []byte
	readErr error
	nonce   uint64
	closed  bool
	created time.Time
	lastUse time.Time
	runs    int
}

// DefaultDial dials a host, authenticates, starts the shell and runs the init
// recipe. Manager uses it unless a test installs its own dialer.
func DefaultDial(ctx context.Context, spec HostSpec, prior Redactor) (*Session, error) {
	spec = spec.withDefaults()
	password, err := spec.password()
	if err != nil {
		return nil, err
	}
	auth, err := authMethods(spec, password)
	if err != nil {
		return nil, err
	}
	cb, err := hostKeyCallback(spec)
	if err != nil {
		return nil, err
	}
	clientCfg := &ssh.ClientConfig{
		User:            spec.authUser(),
		Auth:            auth.methods,
		HostKeyCallback: cb,
		Timeout:         spec.DialTimeout,
	}
	client, err := dialSSH(ctx, spec, clientCfg)
	if err != nil {
		auth.close()
		return nil, err
	}
	s := &Session{
		spec:     spec,
		client:   client,
		closers:  auth.closers,
		password: password,
		redactor: prior.Add(password),
		notify:   make(chan struct{}, 1),
		created:  time.Now(),
		lastUse:  time.Now(),
	}
	if err := s.startShell(); err != nil {
		s.Close()
		return nil, err
	}
	if err := s.runInit(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// authSet carries the auth methods plus any closer they own (the ssh-agent
// socket connection), so a failed handshake cannot leak it.
type authSet struct {
	methods []ssh.AuthMethod
	closers []io.Closer
}

func (a authSet) close() {
	for _, c := range a.closers {
		_ = c.Close()
	}
}

// authMethods assembles key, agent and password auth in preference order.
func authMethods(spec HostSpec, password string) (authSet, error) {
	var set authSet
	if spec.KeyFile != "" {
		path, err := ExpandHome(spec.KeyFile)
		if err != nil {
			return authSet{}, err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return authSet{}, fmt.Errorf("ssh_bash: read key_file %s: %w", path, err)
		}
		signer, err := ssh.ParsePrivateKey(data)
		if err != nil {
			return authSet{}, fmt.Errorf("ssh_bash: parse key_file %s: %w", path, err)
		}
		set.methods = append(set.methods, ssh.PublicKeys(signer))
	}
	agentMethods, agentCloser := agentAuth(spec)
	set.methods = append(set.methods, agentMethods...)
	if agentCloser != nil {
		set.closers = append(set.closers, agentCloser)
	}
	if password != "" {
		set.methods = append(set.methods, ssh.Password(password))
	}
	if len(set.methods) == 0 {
		set.close()
		return authSet{}, errors.New("ssh_bash: no authentication configured for this host (key_file, password_env/password_command, or ssh-agent)")
	}
	return set, nil
}

// agentAuth exposes the local ssh-agent, if one is reachable and not disabled.
func agentAuth(spec HostSpec) ([]ssh.AuthMethod, io.Closer) {
	if spec.AgentAuth != nil && !*spec.AgentAuth {
		return nil, nil
	}
	sock := os.Getenv("SSH_AUTH_SOCK")
	if sock == "" {
		return nil, nil
	}
	conn, err := net.Dial("unix", sock)
	if err != nil {
		return nil, nil
	}
	client := agent.NewClient(conn)
	return []ssh.AuthMethod{ssh.PublicKeysCallback(client.Signers)}, conn
}

// dialSSH opens the TCP connection and performs the SSH handshake.
func dialSSH(ctx context.Context, spec HostSpec, cfg *ssh.ClientConfig) (*ssh.Client, error) {
	dialer := net.Dialer{Timeout: spec.DialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", spec.addr())
	if err != nil {
		return nil, fmt.Errorf("ssh_bash: connect %s: %w", spec.addr(), err)
	}
	clientConn, chans, reqs, err := ssh.NewClientConn(conn, spec.addr(), cfg)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ssh_bash: SSH handshake with %s: %w", spec.addr(), err)
	}
	return ssh.NewClient(clientConn, chans, reqs), nil
}

// startShell opens the session channel, requests a pty and starts the shell.
// ECHO is disabled so the bytes we write are not mirrored back into the stream
// the command parser reads.
func (s *Session) startShell() error {
	shell, err := s.client.NewSession()
	if err != nil {
		return fmt.Errorf("ssh_bash: open session channel: %w", err)
	}
	if err := shell.RequestPty(s.spec.Term, DefaultCols, DefaultRows, ssh.TerminalModes{ssh.ECHO: 0}); err != nil {
		_ = shell.Close()
		return fmt.Errorf("ssh_bash: request pty: %w", err)
	}
	stdin, err := shell.StdinPipe()
	if err != nil {
		_ = shell.Close()
		return fmt.Errorf("ssh_bash: open stdin: %w", err)
	}
	stdout, err := shell.StdoutPipe()
	if err != nil {
		_ = shell.Close()
		return fmt.Errorf("ssh_bash: open stdout: %w", err)
	}
	if err := shell.Shell(); err != nil {
		_ = shell.Close()
		return fmt.Errorf("ssh_bash: start remote shell: %w", err)
	}
	s.mu.Lock()
	s.shell = shell
	s.stdin = stdin
	s.mu.Unlock()
	go s.pump(stdout)
	return nil
}

// pump is the session's single reader: everything the remote end writes lands
// in buf, and every waiter is woken when new bytes arrive.
func (s *Session) pump(r io.Reader) {
	chunk := make([]byte, 8192)
	for {
		n, err := r.Read(chunk)
		if n > 0 {
			s.mu.Lock()
			s.buf = append(s.buf, chunk[:n]...)
			s.mu.Unlock()
			s.wake()
		}
		if err != nil {
			s.mu.Lock()
			if s.readErr == nil {
				s.readErr = err
			}
			s.mu.Unlock()
			s.wake()
			return
		}
	}
}

// wake signals one waiter without blocking the reader.
func (s *Session) wake() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

// runInit applies the login recipe. It runs once per connection, inside the
// connect, so no command ever collides with a login prompt.
func (s *Session) runInit(ctx context.Context) error {
	for i, step := range s.spec.Init {
		if err := s.applyInitStep(ctx, i, step); err != nil {
			return err
		}
	}
	return nil
}

// applyInitStep waits for one step's Expect and writes its Send.
func (s *Session) applyInitStep(ctx context.Context, idx int, step InitStep) error {
	timeout := step.Timeout
	if timeout <= 0 {
		timeout = DefaultInitTimeout
	}
	if step.Expect != "" {
		pat, err := regexp.Compile(step.Expect)
		if err != nil {
			return fmt.Errorf("ssh_bash: init step %d: invalid expect regex: %w", idx+1, err)
		}
		if _, err := s.consume(ctx, pat, timeout); err != nil && !step.Optional {
			return fmt.Errorf("ssh_bash: init step %d waiting for %q: %w", idx+1, step.Expect, err)
		}
	}
	if step.Send == "" {
		return nil
	}
	send := expandSend(step.Send, s.password, s.spec.authUser(), s.spec.Host, s.spec.Port)
	if err := s.writeString(send); err != nil {
		return fmt.Errorf("ssh_bash: init step %d send: %w", idx+1, err)
	}
	return nil
}

// writeString writes raw bytes to the remote shell.
func (s *Session) writeString(text string) error {
	s.mu.Lock()
	stdin, closed := s.stdin, s.closed
	s.mu.Unlock()
	if closed || stdin == nil {
		return ErrSessionClosed
	}
	if _, err := io.WriteString(stdin, text); err != nil {
		return err
	}
	return nil
}

// matchResult is one pattern hit in the session stream.
type matchResult struct {
	// before is the stream content preceding the match.
	before string
	// groups holds the pattern's capture groups.
	groups []string
}

// consume waits for pat, returning the text before it. The matched bytes are
// discarded so the next read starts after the marker. Filenames and output that
// merely look like a marker cannot confuse it: the pattern carries this
// session's nonce and the printf that emits it never contains the resolved
// marker contiguously.
func (s *Session) consume(ctx context.Context, pat *regexp.Regexp, timeout time.Duration) (matchResult, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		s.mu.Lock()
		if loc := pat.FindSubmatchIndex(s.buf); loc != nil {
			res := s.takeLocked(loc)
			s.mu.Unlock()
			return res, nil
		}
		err := s.readErr
		s.mu.Unlock()
		if err != nil {
			return matchResult{}, fmt.Errorf("remote shell closed: %w", err)
		}
		select {
		case <-ctx.Done():
			return matchResult{}, ctx.Err()
		case <-timer.C:
			return matchResult{}, ErrTimeout
		case <-s.notify:
		}
	}
}

// takeLocked slices out the match, its captures and the preceding text.
func (s *Session) takeLocked(loc []int) matchResult {
	res := matchResult{before: string(s.buf[:loc[0]])}
	for i := 2; i+1 < len(loc); i += 2 {
		if loc[i] < 0 {
			res.groups = append(res.groups, "")
			continue
		}
		res.groups = append(res.groups, string(s.buf[loc[i]:loc[i+1]]))
	}
	s.buf = append([]byte(nil), s.buf[loc[1]:]...)
	return res
}

// drain discards pending output (prompt decorations) before a command.
func (s *Session) drain() {
	s.mu.Lock()
	s.buf = nil
	s.mu.Unlock()
}

// Run executes one command on the live shell. The caller must hold s.mu only
// through Manager, which serializes exchanges per session.
func (s *Session) run(ctx context.Context, command, workdir string, timeout time.Duration) (Result, error) {
	if timeout <= 0 {
		timeout = DefaultRunTimeout
	}
	nonce := s.nextNonce()
	beginPat := regexp.MustCompile(`@@GOA_B_` + nonce + `@@`)
	endPat := regexp.MustCompile(`@@GOA_E_` + nonce + `@@ rc=(\d+)`)
	start := time.Now()
	s.drain()
	if err := s.writeString(commandPayload(nonce, command, workdir)); err != nil {
		return Result{}, err
	}
	if _, err := s.consume(ctx, beginPat, timeout); err != nil {
		return Result{}, err
	}
	end, err := s.consume(ctx, endPat, timeout)
	if err != nil {
		return Result{}, err
	}
	s.runs++
	s.lastUse = time.Now()
	return Result{
		Output:   s.redactor.Redact(foldCRLF(end.before)),
		ExitCode: parseExitCode(end.groups),
		Duration: time.Since(start),
	}, nil
}

// nextNonce returns a per-session unique marker token.
func (s *Session) nextNonce() string {
	s.mu.Lock()
	s.nonce++
	n := s.nonce
	s.mu.Unlock()
	return fmt.Sprintf("%d%07x", n, rand.Int63()&0xfffffff)
}

// commandPayload frames a command so its output and exit status can be
// attributed exactly. The BEGIN/END printf statements never contain the
// resolved marker contiguously, so even a shell that echoes the typed line
// cannot produce a false match.
//
// A requested workdir wraps the command in a subshell: the session is a single
// long-lived shell, so a bare `cd` would leak into every later command.
func commandPayload(nonce, command, workdir string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "printf '@@GOA_B_%%s@@\\n' %s\n", nonce)
	body := command
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	if workdir != "" {
		b.WriteString("(\n")
		fmt.Fprintf(&b, "cd -- %s || exit 1\n", shellQuote(workdir))
		b.WriteString(body)
		b.WriteString(")\n")
	} else {
		b.WriteString(body)
	}
	fmt.Fprintf(&b, "printf '@@GOA_E_%%s@@ rc=%%d\\n' %s $?\n", nonce)
	return b.String()
}

// shellQuote single-quotes a path for the remote shell.
func shellQuote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

// foldCRLF normalizes a pty's CRLF line endings.
func foldCRLF(text string) string {
	return strings.ReplaceAll(text, "\r\n", "\n")
}

// parseExitCode pulls the status out of the END marker's capture group.
func parseExitCode(groups []string) int {
	if len(groups) == 0 {
		return -1
	}
	code, err := strconv.Atoi(strings.TrimSpace(groups[0]))
	if err != nil {
		return -1
	}
	return code
}

// Redact masks the session's secret in text.
func (s *Session) Redact(text string) string { return s.redactor.Redact(text) }

// Close tears the session down. It is idempotent.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	stdin, shell, client, closers := s.stdin, s.shell, s.client, s.closers
	s.stdin, s.shell, s.client, s.closers = nil, nil, nil, nil
	s.mu.Unlock()
	if stdin != nil {
		_ = stdin.Close()
	}
	if shell != nil {
		_ = shell.Close()
	}
	if client != nil {
		_ = client.Close()
	}
	for _, c := range closers {
		_ = c.Close()
	}
	return nil
}

// Closed reports whether the session has been torn down.
func (s *Session) Closed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// Stats is a point-in-time view of a session.
type Stats struct {
	HostID   string
	Host     string
	Since    time.Duration
	LastUsed time.Duration
	Runs     int
}

// Stats reports the session's counters for the tool's status action.
func (s *Session) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	return Stats{
		HostID:   s.spec.ID,
		Host:     s.spec.addr(),
		Since:    now.Sub(s.created),
		LastUsed: now.Sub(s.lastUse),
		Runs:     s.runs,
	}
}
