// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"testing"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/stretchr/testify/require"
)

// TestChatTapMirrorsExternalSteeringQueueChanges verifies that steering queue
// mutations performed outside chatActions (agent loop consuming sq between
// rounds or at turn-end FlushEntries, or SteerNow PrependTagged) are mirrored to
// the projector state so client steering strips never keep ghost items.
func TestChatTapMirrorsExternalSteeringQueueChanges(t *testing.T) {
	dir := t.TempDir()
	subs := testSubsystems()
	subs.projectDir = dir
	am, store, _ := newChatTestAgentManager(t, dir)
	sq := core.NewSteeringQueue()
	am.SetSteeringQueue(sq)
	subs.agentMgr = am
	subs.sessionStore = store
	store.StartSessionWithID("tap-steer-s1")
	subs.registry = core.NewCommandRegistry()

	app := &App{subs: subs}
	proj := chat.NewProjector(newChatFixedClock())
	tap := newChatTap(app, chatSyncRunner{}, proj, newChatFixedClock())
	t.Cleanup(tap.close)
	app.chatTap = tap
	seedNoTicker(t, tap)
	require.Empty(t, proj.Snapshot().Steering)

	// External append into sq (no chatActions.emitSteeringChanged call): flush
	// via normal chat_tap tick/flush must mirror new steering into projector.
	sq.AppendTagged("EXT-STEER-ONE", map[string]string{"source": "web_chat"})
	tap.flushOnLoop()
	snap := proj.Snapshot()
	require.Len(t, snap.Steering, 1, "flushOnLoop must mirror externally appended steering")
	require.Equal(t, "EXT-STEER-ONE", snap.Steering[0].Text)

	// Agent loop drains sq directly via FlushEntries (turn end / between rounds):
	// no chatActions action is invoked, yet projector steering must clear.
	entries := am.SteeringQueue().FlushEntries()
	require.Len(t, entries, 1)
	tap.afterAgentBatch([]event.AgentEvent{{}})
	require.Empty(t, proj.Snapshot().Steering,
		"after agent drains sq, steering.changed mirror must clear projector steering")
}
