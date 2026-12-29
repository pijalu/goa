// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

// TestSpinnerOpMirrorsAndAnimates is issue 12 end to end in the client: the
// spinner.changed op seeds state.spinner, the topbar status line animates the
// server's frames on the shared clock at the server's interval, and the
// animation stops (and clears) the moment the op says inactive.
func TestSpinnerOpMirrorsAndAnimates(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatEnsureTestJS(h)

	// The topbar spinner frame node exists from boot.
	assertChatExprs(t, h, map[string]any{
		`document.getElementById('gchat-status-spinner') !== null`: true,
	})

	// Activate: server frames, 100ms interval.
	chatRecv(h, map[string]any{
		"v": 1, "t": "chat.events", "epoch": "epoch_1", "seq": 1,
		"ops": []any{map[string]any{
			"op": "spinner.changed",
			"data": map[string]any{
				"active": true, "interval": 100,
				"frames": []string{"◜", "◠", "◝"},
			},
		}},
	})
	assertChatExprs(t, h, map[string]any{
		`window.GoaChat.getState().spinner.active`:   true,
		`window.GoaChat.getState().spinner.interval`: 100,
		`(document.getElementById('gchat-status-spinner')||{textContent:''}).textContent`: "◜",
	})

	// Ticks advance exactly per the server interval — frame 1, then frame 2.
	h.run(`window.__advance(100);`)
	assertChatExprs(t, h, map[string]any{
		`(document.getElementById('gchat-status-spinner')||{textContent:''}).textContent`: "◠",
	})
	h.run(`window.__advance(100);`)
	assertChatExprs(t, h, map[string]any{
		`(document.getElementById('gchat-status-spinner')||{textContent:''}).textContent`: "◝",
	})

	// The cycle wraps without inventing frames.
	h.run(`window.__advance(100);`)
	assertChatExprs(t, h, map[string]any{
		`(document.getElementById('gchat-status-spinner')||{textContent:''}).textContent`: "◜",
	})

	// Deactivate: frame cleared, clock stopped (time passing changes nothing).
	chatRecv(h, map[string]any{
		"v": 1, "t": "chat.events", "epoch": "epoch_1", "seq": 2,
		"ops": []any{map[string]any{
			"op":    "spinner.changed",
			"data":  map[string]any{"active": false, "interval": 100, "frames": []string{"◜"}},
		}},
	})
	h.run(`window.__advance(500);`)
	assertChatExprs(t, h, map[string]any{
		`window.GoaChat.getState().spinner.active`: false,
		`(document.getElementById('gchat-status-spinner')||{textContent:''}).textContent`: "",
	})
}

// TestSpinnerSnapshotSeedsState pins that the snapshot carries the spinner
// mirror to fresh clients and the first render shows the active frame.
func TestSpinnerSnapshotSeedsState(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatEnsureTestJS(h)

	chatRecv(h, map[string]any{
		"v": 1, "t": "chat.snapshot", "epoch": "epoch_1", "seq": 0,
		"data": map[string]any{
			"session_id": "sT", "epoch": "epoch_1", "seq": 0,
			"items": []any{}, "status": map[string]any{}, "model": map[string]any{}, "theme": map[string]any{},
			"spinner": map[string]any{"active": true, "interval": 120, "frames": []string{"a", "b"}},
		},
	})
	h.run(`window.__advance(120);`)
	assertChatExprs(t, h, map[string]any{
		`window.GoaChat.getState().spinner !== null`:                                      true,
		`window.GoaChat.getState().spinner.frames.join('|')`:                              "a|b",
		`(document.getElementById('gchat-status-spinner')||{textContent:''}).textContent`: "b",
	})
}
