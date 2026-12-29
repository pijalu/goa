// SPDX-License-Identifier: GPL-3.0-or-later

package chat

import (
	"net/http"
	"testing"
)

// TestSetKnownSessionSharesLiveAndRetiredGate verifies that chat's WS/SSE
// handshake gate uses the host-provided KnownSession predicate (live + retired
// IDs) rather than rejecting a reconnecting pre-rotation tab with 404.
func TestSetKnownSessionSharesLiveAndRetiredGate(t *testing.T) {
	env := newChatTestEnv(t, func(o *Options) {
		o.KnownSession = func(sid string) bool { return sid == "sess-1" }
	})
	s := env.s
	ts := startChatHTTPServer(t, s)

	conn, resp, err := dialChatWS(t, ts, "s=sess-retired", nil)
	if err == nil {
		conn.Close()
		t.Fatal("initial live-only KnownSession unexpectedly accepted retired session ID")
	}
	if resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("initial retired session status = %v, want 404 (err=%v)", statusOf(resp), err)
	}

	// Host (webui.Server) wires its live+retired predicate after construction.
	s.SetKnownSession(func(sid string) bool {
		return sid == "" || sid == "sess-1" || sid == "sess-retired"
	})

	conn, resp, err = dialChatWS(t, ts, "s=sess-retired", nil)
	if err != nil {
		t.Fatalf("retired session attach failed after SetKnownSession: %v (status=%v)", err, statusOf(resp))
	}
	conn.Close()

	// Unknown sessions remain refused with 404.
	conn, resp, err = dialChatWS(t, ts, "s=never-seen", nil)
	if err == nil {
		conn.Close()
		t.Fatal("unknown session ID unexpectedly accepted")
	}
	if resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown session status = %v, want 404 (err=%v)", statusOf(resp), err)
	}
}

func statusOf(r *http.Response) int {
	if r == nil {
		return 0
	}
	return r.StatusCode
}
