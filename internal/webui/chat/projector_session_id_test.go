// SPDX-License-Identifier: GPL-3.0-or-later

package chat

import "testing"

func TestProjectorSetSessionIDMirror(t *testing.T) {
	p := NewProjector(nil)
	if got := p.LiveSessionID(); got != "" {
		t.Fatalf("initial LiveSessionID = %q, want empty", got)
	}
	p.SetSessionID("sess-initial-123")
	if got := p.LiveSessionID(); got != "sess-initial-123" {
		t.Fatalf("LiveSessionID after SetSessionID = %q, want sess-initial-123", got)
	}
	snap := p.Snapshot()
	if snap.SessionID != "sess-initial-123" {
		t.Fatalf("snapshot SessionID = %q, want sess-initial-123", snap.SessionID)
	}
	p.mu.Lock()
	seq := p.seq
	p.mu.Unlock()
	if seq != 0 {
		t.Fatalf("SetSessionID must be a silent mirror update (seq=0), got seq=%d", seq)
	}
}
