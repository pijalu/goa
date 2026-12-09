// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

// Package sshtest provides an in-process SSH server for tests. It authenticates
// with a password and serves a "session" channel that accepts a pty-req and runs
// a real /bin/sh, which is what lets a test assert session reuse on a connection
// counter rather than on a remote host.
//
// It is test support, not a product surface: no production package imports it.
package sshtest

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/pijalu/goa/internal/sshsession"
)

// Server is a running in-process SSH server.
type Server struct {
	// Banner is written to the channel before the shell starts, standing in for
	// an interactive login gate. Set it before the first connection.
	Banner string

	addr     string
	password string
	conns    atomic.Int32

	liveMu sync.Mutex
	live   map[net.Conn]struct{}

	listener net.Listener
	signer   ssh.Signer
	wg       sync.WaitGroup
}

// Start launches a server that accepts the given password on a loopback port.
func Start(password string) (*Server, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("sshtest: generate host key: %w", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, fmt.Errorf("sshtest: host signer: %w", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("sshtest: listen: %w", err)
	}
	srv := &Server{
		addr:     listener.Addr().String(),
		password: password,
		listener: listener,
		signer:   signer,
		live:     map[net.Conn]struct{}{},
	}
	srv.wg.Add(1)
	go srv.serve()
	return srv, nil
}

// Addr is the host:port the server listens on.
func (s *Server) Addr() string { return s.addr }

// Connections is the number of SSH connections accepted so far — the reuse proof.
func (s *Server) Connections() int { return int(s.conns.Load()) }

// Spec builds an insecure-policy host spec pointing at the server. The caller
// supplies the password through spec.PasswordEnv.
func (s *Server) Spec(id string) sshsession.HostSpec {
	return sshsession.HostSpec{
		ID:            id,
		Host:          "127.0.0.1",
		Port:          portOf(s.addr),
		User:          "tester",
		HostKeyPolicy: sshsession.HostKeyInsecure,
		DialTimeout:   5 * time.Second,
	}
}

// Close stops the listener, closes live connections and waits for handlers.
func (s *Server) Close() {
	_ = s.listener.Close()
	s.liveMu.Lock()
	for conn := range s.live {
		_ = conn.Close()
	}
	s.liveMu.Unlock()
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

// portOf extracts the port from a host:port string.
func portOf(addr string) int {
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	var port int
	_, _ = fmt.Sscanf(portStr, "%d", &port)
	return port
}

// serve accepts connections until the listener closes.
func (s *Server) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.conns.Add(1)
		s.track(conn, true)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer s.track(conn, false)
			s.handleConn(conn)
		}()
	}
}

// track adds or removes a connection from the live set.
func (s *Server) track(conn net.Conn, add bool) {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	if add {
		s.live[conn] = struct{}{}
		return
	}
	delete(s.live, conn)
	_ = conn.Close()
}

// handleConn performs the handshake and serves channels.
func (s *Server) handleConn(conn net.Conn) {
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == s.password {
				return nil, nil
			}
			return nil, fmt.Errorf("sshtest: bad password")
		},
	}
	cfg.AddHostKey(s.signer)
	serverConn, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		_ = conn.Close()
		return
	}
	defer serverConn.Close()
	go ssh.DiscardRequests(reqs)
	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			_ = newChan.Reject(ssh.UnknownChannelType, "only session")
			continue
		}
		ch, chReqs, err := newChan.Accept()
		if err != nil {
			continue
		}
		go s.serveSession(ch, chReqs)
	}
}

// serveSession answers pty-req/shell and runs /bin/sh on the channel.
func (s *Server) serveSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	for req := range reqs {
		switch req.Type {
		case "pty-req", "env", "window-change":
			_ = req.Reply(true, nil)
		case "shell":
			_ = req.Reply(true, nil)
			go s.runShell(ch)
		default:
			_ = req.Reply(false, nil)
		}
	}
}

// runShell writes the banner, then hands the channel to a real shell.
func (s *Server) runShell(ch ssh.Channel) {
	defer ch.Close()
	if s.Banner != "" {
		_, _ = ch.Write([]byte(s.Banner))
	}
	cmd := exec.Command("/bin/sh")
	cmd.Stdin = ch
	cmd.Stdout = ch
	cmd.Stderr = ch
	_ = cmd.Run()
}
