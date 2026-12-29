// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import "testing"

func TestSessionStoreSessionIDNilReceiver(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("(*SessionStore)(nil).SessionID() panicked: %v", r)
		}
	}()
	var s *SessionStore
	if got := s.SessionID(); got != "" {
		t.Fatalf("nil SessionStore SessionID = %q, want empty string", got)
	}
}
