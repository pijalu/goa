// SPDX-License-Identifier: GPL-3.0-or-later

package webui

import "testing"

// TestObserveSessionPreSessionMaterializationIsNotRotation covers `goa server`
// startup order: webui.NewServer runs before RunChatContext starts sessionStore,
// so lastSession begins "". The first transition "" -> <initial session id> is
// initial session materialization (no tab holds an empty session URL), never a
// session rotation — broadcasting CtrlSessionRotated there cancels pending broker
// interactions and resets chat epochs/seq spuriously.
func TestObserveSessionPreSessionMaterializationIsNotRotation(t *testing.T) {
	sess := &mutableSession{id: ""}
	vt := NewVirtualTerminal(40, 10)
	srv := NewServer(vt, 40, 10, ServerOptions{
		Addr:      "127.0.0.1:0",
		SessionID: sess.get,
		Logger:    discardLogger(),
	})
	t.Cleanup(func() { _ = srv.Close() })

	sess.set("sess-boot")
	if srv.broadcastRotation() {
		t.Fatal("initial session materialization (\"\" -> sess-boot) must not broadcast CtrlSessionRotated")
	}
	srv.sessionMu.Lock()
	ls := srv.lastSession
	srv.sessionMu.Unlock()
	if ls != "sess-boot" {
		t.Fatalf("lastSession = %q, want adopted initial session id %q", ls, "sess-boot")
	}

	// A real session change from the established session still broadcasts.
	sess.set("sess-next")
	if !srv.broadcastRotation() {
		t.Fatal("rotation from established session sess-boot -> sess-next must broadcast")
	}

	// Transient empty sessionStore.SessionID() must never broadcast Session == "".
	sess.set("")
	if srv.broadcastRotation() {
		t.Fatal("transient empty SessionID must not broadcast rotation to empty session id")
	}
}
