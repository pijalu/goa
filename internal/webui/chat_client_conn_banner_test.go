// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

// TestConnBannerReconnectLifecycle is issue 11 end to end through the real
// transport paths: a live socket drops -> the slim banner shows
// "Reconnecting… attempt N" with a Retry button while the reconnect loop
// runs; when the transport finally reaches live again the banner is gone.
func TestConnBannerReconnectLifecycle(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatEnsureTestJS(h)

	// 1. Live: open the transport (bootDriver booted with autoConnect:false)
	// and ack the hello on the boot socket.
	h.run(`window.GoaChat._controller.openTransport(); window.__openWS(0);`)
	chatRecv(h, chatHelloAckEnv("sT", "epT", "tokT", "driver", false, false, 0))
	assertChatExprs(t, h, map[string]any{
		`window.GoaChat.getState().connStatus`:                  "live",
		`window.GoaChat.getState().reconnectAttempts`:           0,
		`document.getElementById('gchat-conn-banner') === null`: true,
	})

	// 2. Drop: close handler schedules a reconnect -> banner with attempt 1.
	h.run(`window.__failWS(0);`)
	assertChatExprs(t, h, map[string]any{
		`window.GoaChat.getState().connStatus`:                                  "reconnecting",
		`window.GoaChat.getState().reconnectAttempts`:                           1,
		`document.getElementById('gchat-conn-banner') !== null`:                 true,
		`(document.getElementById('gchat-conn-banner') || {textContent:''}).textContent`: "Reconnecting… attempt 1Retry",
	})

	// 3. Retry button wires to reconnectTransport: clicking resets the
	// attempt counter and opens a fresh socket; failing that one starts the
	// count again at 1.
	h.run(`
var rb = document.getElementById('gchat-conn-retry');
if (!rb) throw new Error("missing #gchat-conn-retry");
rb.click();
`)
	assertChatExprs(t, h, map[string]any{
		`window.GoaChat.getState().reconnectAttempts`: 0,
		`window.__sockets.length`:                     2,
	})
	h.run(`window.__advance(5000); window.__failWS(1);`)
	assertChatExprs(t, h, map[string]any{
		`window.GoaChat.getState().reconnectAttempts`:                                    1,
		`(document.getElementById('gchat-conn-banner') || {textContent:''}).textContent`: "Reconnecting… attempt 1Retry",
	})

	// 4. Recovery: the next socket goes live -> banner removed, count reset.
	h.run(`window.__advance(5000); window.__openWS(2);`)
	chatRecv(h, chatHelloAckEnv("sT", "epT", "tokT", "driver", false, false, 0))
	assertChatExprs(t, h, map[string]any{
		`window.GoaChat.getState().connStatus`:                  "live",
		`window.GoaChat.getState().reconnectAttempts`:           0,
		`document.getElementById('gchat-conn-banner') === null`: true,
	})
}

// TestConnBannerClosedToneAndPersistentPrecedence pins the closed half: with
// the transport closed and no specific banner, the generic error-toned
// "Connection lost" + Retry shows; a specific persistent banner (session
// ended, auth, viewer limit) takes precedence over it; "live" hides it all.
func TestConnBannerClosedToneAndPersistentPrecedence(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatEnsureTestJS(h)

	// Closed by clean server close (code 1000): stopReconnect + closed.
	h.run(`
window.GoaChat._controller.openTransport();
window.__openWS(0);
`)
	chatRecv(h, chatHelloAckEnv("sT", "epT", "tokT", "driver", false, false, 0))
	h.run(`window.__closeWS(1000, "server shutdown", 0);`)
	assertChatExprs(t, h, map[string]any{
		`window.GoaChat.getState().connStatus`:                                           "closed",
		`(document.getElementById('gchat-conn-banner') || {textContent:''}).textContent`: "Connection lostRetry",
		`(document.getElementById('gchat-conn-banner') || {dataset:{}}).dataset.tone`:    "error",
	})

	// A specific persistent banner takes precedence: the generic banner is
	// dropped from the notices area on the next render.
	h.run(`
var notices = document.getElementById('gchat-notices');
var pb = document.createElement('div');
pb.setAttribute('id', 'gchat-persistent-banner');
notices.appendChild(pb);
window.GoaChat._controller.ctx.requestRender();
`)
	assertChatExprs(t, h, map[string]any{
		`document.getElementById('gchat-conn-banner') === null`:       true,
		`document.getElementById('gchat-persistent-banner') !== null`: true,
	})

	// Remove the persistent banner, then retry through the real client path
	// (reconnectTransport clears stopReconnect) and go live: nothing lingers.
	h.run(`
var pb2 = document.getElementById('gchat-persistent-banner');
pb2.parentNode.removeChild(pb2);
window.GoaChat._controller.reconnectTransport();
window.__openWS(1);
`)
	chatRecv(h, chatHelloAckEnv("sT", "epT", "tokT", "driver", false, false, 0))
	assertChatExprs(t, h, map[string]any{
		`window.GoaChat.getState().connStatus`:                  "live",
		`document.getElementById('gchat-conn-banner') === null`: true,
	})
}
