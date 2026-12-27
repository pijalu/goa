// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package supervisor

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// A WS/SSE chat or console connection makes no new HTTP requests while idle, so
// LastUse() ages past IdleTimeout even while a client is attached. Clients()
// reads cached health.Clients unless Refresh runs — reaping on stale cached
// Clients() == 0 kills a session with a live attached viewer/driver.
func TestReapOnceRefreshesStaleClientCountBeforeReaping(t *testing.T) {
	now := time.Now()
	liveClients := 2
	fc := &fakeChild{
		session: "chat-sess",
		path:    "/p-chat",
		clients: 0, // cached at spawn before browser attached
		lastUse: now.Add(-time.Hour),
	}
	fc.refresh = func() { fc.clients = liveClients }

	sup, _ := newTestSupervisor(t, func(o *Options) {
		o.IdleTimeout = time.Minute
		o.now = func() time.Time { return now }
	})
	sup.mu.Lock()
	sup.children[keyOf(fc.Path())] = fc
	sup.mu.Unlock()

	sup.reapOnce()

	if fc.stops() != 0 {
		t.Fatalf("idle child with %d attached clients was reaped (stops=%d, lastUse=%v)", liveClients, fc.stops(), fc.lastUse)
	}
	sup.mu.Lock()
	_, present := sup.children[keyOf(fc.Path())]
	sup.mu.Unlock()
	if !present {
		t.Fatal("attached child removed from supervisor registry")
	}
}

func TestReapOnceStillReapsUnattachedIdleChildAfterRefresh(t *testing.T) {
	now := time.Now()
	lastUse := now.Add(-time.Hour)
	var refreshCalls atomic.Int32
	fc := &fakeChild{
		session: "empty-sess",
		path:    "/p-empty",
		clients: 0,
		lastUse: lastUse,
	}
	fc.refresh = func() { refreshCalls.Add(1) }

	recent := &fakeChild{
		session: "recent-sess",
		path:    "/p-recent",
		clients: 0,
		lastUse: now.Add(-time.Second),
	}
	recentCalled := false
	recent.refresh = func() { recentCalled = true }

	sup, _ := newTestSupervisor(t, func(o *Options) {
		o.IdleTimeout = time.Minute
		o.now = func() time.Time { return now }
	})
	sup.mu.Lock()
	sup.children[keyOf(fc.Path())] = fc
	sup.children[keyOf(recent.Path())] = recent
	sup.mu.Unlock()

	sup.reapOnce()

	if fc.stops() != 1 {
		t.Fatalf("unattached idle child should be reaped once, stops=%d", fc.stops())
	}
	if refreshCalls.Load() != 1 {
		t.Fatalf("expected 1 refresh on idle candidate, got %d", refreshCalls.Load())
	}
	if fc.lastUse != lastUse {
		t.Fatal("reaper refresh touched LastUse clock")
	}
	if recent.stops() != 0 || recentCalled {
		t.Fatalf("non-idle child touched by reaper: stops=%d refreshed=%v", recent.stops(), recentCalled)
	}
}

// Real processChild over a live unix-socket healthz server: cached Clients() is
// 0 until Refresh, and Refresh updates Clients() without Touch()ing LastUse.
func TestProcessChildRefreshUpdatesClientsWithoutTouchingLastUse(t *testing.T) {
	sockDir, err := os.MkdirTemp("", "gsock-reap-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockDir)
	sock := filepath.Join(sockDir, "h.sock")

	var live atomic.Int32
	live.Store(3)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"ok":true,"session":"s1","clients":%d}`+"\n", live.Load())
	})}
	defer srv.Close()
	go func() { _ = srv.Serve(ln) }()

	lastUse := time.Now().Add(-time.Hour)
	c := &processChild{
		sock:     sock,
		dir:      "/proj",
		lastUse:  lastUse,
		health:   Health{Session: "s1", Clients: 0},
		deadline: 2 * time.Second,
		client: &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sock)
			},
		}},
	}
	if c.Clients() != 0 {
		t.Fatalf("expected cached Clients()=0 before refresh, got %d", c.Clients())
	}
	if !c.Refresh(context.Background()) {
		t.Fatal("Refresh failed against live healthz socket")
	}
	if c.Clients() != 3 {
		t.Fatalf("Clients() after Refresh = %d, want 3", c.Clients())
	}
	if c.LastUse() != lastUse {
		t.Fatal("Refresh must not Touch LastUse")
	}
}
