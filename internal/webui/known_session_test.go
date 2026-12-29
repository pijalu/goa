// SPDX-License-Identifier: GPL-3.0-or-later

package webui

import (
	"net/http"
	"testing"
)

// TestKnownSessionAcceptsRetiredWithoutWatcherTick pins spec §9.8 step 2b and
// §11: KnownSession must accept the live session ID and recently retired IDs
// immediately on session change, without waiting for the 1s watcher tick.
func TestKnownSessionAcceptsRetiredWithoutWatcherTick(t *testing.T) {
	sess := &mutableSession{id: "s1"}
	srv, ts := rotationServer(t, sess)

	if !srv.KnownSession("s1") {
		t.Fatal("live session s1 not known")
	}
	// Rotate without calling broadcastRotation/observeSession manually.
	sess.set("s2")

	if !srv.KnownSession("s2") {
		t.Fatal("rotated live session s2 not known")
	}
	if !srv.KnownSession("s1") {
		t.Fatal("retired session s1 not known immediately after rotation (watcher tick must not be required)")
	}
	if srv.KnownSession("never-seen") {
		t.Fatal("unknown session ID must not be known")
	}
	if !srv.KnownSession("") {
		t.Fatal("empty session ID must be accepted as current")
	}

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/s/s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /s/s1 after rotation status = %d, want 200", resp.StatusCode)
	}
}
