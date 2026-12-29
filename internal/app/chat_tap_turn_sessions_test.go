// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"testing"

	"github.com/pijalu/goa/internal/webui/chat"
)

// TestChatTapTurnFinishedRefreshesSessionsCatalog guards the sidebar catalog
// after a normal prompt turn: previously requestSessionsRefresh was only wired
// to slash commands / session.new / session.load / delete, so a brand-new
// session's first turn never refreshed sessionsCache or emitted sessions.changed.
func TestChatTapTurnFinishedRefreshesSessionsCatalog(t *testing.T) {
	ca := &chatActions{
		sessionsReqCh: make(chan struct{}, 4),
	}
	ca.workerStarted.Store(true)
	tap := &chatTap{
		app:      &App{chatActions: ca},
		turnBusy: true,
	}

	// Mid-turn flush (turnFinished=false) must not trigger a refresh.
	tap.finishFlushCommon(chat.StatusView{}, chat.ModelView{}, nil, "normal", "manual", nil, false, true)
	if n := len(ca.sessionsReqCh); n != 0 {
		t.Fatalf("mid-turn flush enqueued %d session refreshes, want 0", n)
	}

	// Turn completion must enqueue exactly one coalesced session refresh.
	tap.finishFlushCommon(chat.StatusView{}, chat.ModelView{}, nil, "normal", "manual", nil, true, false)
	if n := len(ca.sessionsReqCh); n != 1 {
		t.Fatalf("turn finish enqueued %d session refreshes, want 1", n)
	}
}
