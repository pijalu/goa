// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf16"
)

// TestSSEFetchStreamUTF8SplitAndSeqAuthority drives real fetch-based SSE transport
// through byte-chunk boundaries that split multi-byte UTF-8 characters, JSON tokens,
// and SSE event separators, verifying:
//   - TextDecoder streaming carry + parseSSEChunk deliver intact envelopes,
//   - Envelope.seq (not SSE "id:") governs lastSeq and reconnect Last-Event-ID,
//   - SSE retry: field governs reconnect delay,
//   - SSE /events fetch never carries client token header or URL param.
func TestSSEFetchStreamUTF8SplitAndSeqAuthority(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)

	sid := "sess_live_1"
	ha := chatHelloAckEnv(sid, "ep_sse", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "driver", false, false, 0)
	ha["data"].(map[string]any)["client_id"] = chatTestCID

	snap := chatSnapshotEnv(sid, "ep_sse", 0, []any{}, map[string]any{
		"theme": map[string]any{"mode": "dark", "vars": map[string]any{}},
	})
	ev1 := map[string]any{
		"v": 1, "t": "chat.events", "epoch": "ep_sse", "seq": 1,
		"ops": []any{map[string]any{"op": "message.upsert", "data": map[string]any{
			"item": map[string]any{"id": "sse_m1", "kind": "assistant", "markdown": "Launch 🚀 ready"},
		}}},
	}
	ev2 := map[string]any{
		"v": 1, "t": "chat.events", "epoch": "ep_sse", "seq": 2,
		"ops": []any{map[string]any{
			"op": "message.append",
			"data": map[string]any{
				"item_id": "sse_m1", "from": len(utf16.Encode([]rune("Launch 🚀 ready"))), "text": " 🚀",
			},
		}},
	}
	ev3 := map[string]any{
		"v": 1, "t": "chat.events", "epoch": "ep_sse", "seq": 3,
		"ops": []any{map[string]any{"op": "notice", "data": map[string]any{
			"level": "info", "text": "多行✓ SSE", "sticky": false,
		}}},
	}

	// Build raw SSE byte stream with CRLF, LF, comments, id: fields, and multi-line data.
	// Multi-line JSON for ev3 is split across two data: lines that reassemble to valid JSON.
	ev3Raw, err := chatJSONMarshalCompact(ev3)
	if err != nil {
		t.Fatal(err)
	}
	splitAt := strings.Index(ev3Raw, `"ops"`)
	if splitAt < 0 {
		t.Fatalf("expected ops key in ev3 json: %s", ev3Raw)
	}
	lineA := ev3Raw[:splitAt]
	lineB := ev3Raw[splitAt:]

	var sb strings.Builder
	sb.WriteString(": keep-alive comment ignored\r\n\r\n")
	sb.WriteString("id: 111\r\n")
	sb.WriteString(sseDataFrame(t, ha))
	sb.WriteString("id: 222\r\n")
	sb.WriteString(sseDataFrame(t, snap))
	sb.WriteString("id: 888888\r\n")
	sb.WriteString(sseDataFrame(t, ev1))
	sb.WriteString(sseDataFrame(t, ev2))
	sb.WriteString("retry: 5000\n")
	sb.WriteString("id: 999999\n")
	sb.WriteString("data: " + lineA + "\n")
	sb.WriteString("data: " + lineB + "\r\n")
	sb.WriteString("\n")
	sb.WriteString("data: {this is not valid json}\n\n")
	fullSSE := sb.String()

	// Cut byte stream at awkward boundaries, including inside the UTF-8 emoji bytes.
	fullBytes := []byte(fullSSE)
	// Find first byte of the first emoji in fullBytes.
	emojiIdx := -1
	for i := 0; i+3 < len(fullBytes); i++ {
		if fullBytes[i] == 0xF0 && fullBytes[i+1] == 0x9F && fullBytes[i+2] == 0x9A && fullBytes[i+3] == 0x80 {
			emojiIdx = i
			break
		}
	}
	if emojiIdx < 0 {
		t.Fatal("emoji bytes not found in SSE byte stream")
	}
	cuts := []int{1, 5, 17, 64, 150, emojiIdx + 1, emojiIdx + 3, emojiIdx + 4, emojiIdx + 19, len(fullBytes) / 2, len(fullBytes) - 7, len(fullBytes)}
	slices := sseByteSlices(fullBytes, cuts)

	// Encode chunks as JS Uint8Array array literal.
	lit := jsUint8ArrayChunksLiteral(slices)

	h.run(`
window.__sseChunkList = ` + lit + `;
window.__openSSECount = 0;
window.__liveSSE = null;
window.__fetchHandler = function (url, opts) {
  window.__openSSECount++;
  if (window.__openSSECount === 1) {
    return window.__makeFetchResponse({
      status: 200, headers: { "Content-Type": "text/event-stream; charset=utf-8" },
      byteChunks: window.__sseChunkList
    });
  }
  // Subsequent reconnect streams stay open so no timer loop runs.
  window.__liveSSE = window.__makePushableSSE();
  return window.__liveSSE.response;
};
window.GoaChat.boot({ transport: "sse" });
`)

	chatEnsureTestJS(h)
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, st = G.getState();
  if (st.lastSeq !== 3) return { ok: false, msg: "Envelope.seq must drive lastSeq to 3 (not SSE id 999999), got " + st.lastSeq };
  if (st.sessionId !== "sess_live_1" || st.epoch !== "ep_sse" || !st.snapshotLoaded) {
    return { ok: false, msg: "hello_ack/snapshot from split SSE bytes not applied cleanly" };
  }
  var item = st.itemsByID.get("sse_m1");
  var expectedMD = "Launch 🚀 ready 🚀";
  if (!item || item.markdown !== expectedMD || item.markdown.indexOf("\uFFFD") !== -1) {
   return { ok: false, msg: "UTF-8 text split across byte chunks and append must reconstruct exact text, markdown=" + JSON.stringify(item && item.markdown) };
  }
  var toastFound = false;
  var toasts = st.toasts || [];
  for (var i = 0; i < toasts.length; i++) {
    if (toasts[i].text === "多行✓ SSE") toastFound = true;
  }
  if (!toastFound) return { ok: false, msg: "multi-line data: event with UTF-8 CJK chars must parse and apply notice toast; toasts=" + JSON.stringify(toasts) };

  // Stream ended -> SSE retry:5000 controls reconnect delay (5000ms).
  if (window.__openSSECount !== 1) return { ok: false, msg: "expected exactly 1 SSE fetch before reconnect timer" };
  window.__advance(4999);
  if (window.__openSSECount !== 1) return { ok: false, msg: "reconnect must NOT fire before SSE retry:5000 delay (4999ms), count=" + window.__openSSECount };
  window.__advance(1);
  if (window.__openSSECount !== 2) return { ok: false, msg: "reconnect must fire at SSE retry:5000 delay (5000ms), count=" + window.__openSSECount };

  // Second SSE fetch Last-Event-ID must reflect Envelope.seq (3), not last SSE id: (999999).
  var calls = window.__fetchCalls;
  if (calls.length !== 2) return { ok: false, msg: "expected 2 fetch calls total, got " + calls.length };
  for (var c = 0; c < calls.length; c++) {
    var fc = calls[c];
    var hdrs = fc.opts.headers || {};
    if (hdrs["X-Goa-Client-Token"] || hdrs["x-goa-client-token"]) {
      return { ok: false, msg: "SSE /events fetch must never include X-Goa-Client-Token" };
    }
    var u = String(fc.url);
    if (u.indexOf("token=") !== -1 || u.indexOf("0123456789abcdef") !== -1) {
      return { ok: false, msg: "SSE /events URL must never carry client token: " + u };
    }
  }
  var lastId = calls[1].opts.headers["Last-Event-ID"];
  if (String(lastId) !== "3") {
    return { ok: false, msg: "reconnect Last-Event-ID must equal Envelope.seq 3 (not SSE id 999999), got " + lastId };
  }
  // Cleanup live transport.
  G._controller.closeTransport();
  return { ok: true };
`)
}

func chatJSONMarshalCompact(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func sseByteSlices(fullBytes []byte, cuts []int) [][]byte {
	var slices [][]byte
	prev := 0
	for _, c := range cuts {
		if c <= prev || c > len(fullBytes) {
			continue
		}
		slices = append(slices, fullBytes[prev:c])
		prev = c
	}
	if prev < len(fullBytes) {
		slices = append(slices, fullBytes[prev:])
	}
	return slices
}

func jsUint8ArrayChunksLiteral(slices [][]byte) string {
	var lit strings.Builder
	lit.WriteString("[")
	for i, s := range slices {
		if i > 0 {
			lit.WriteString(",")
		}
		lit.WriteString("new Uint8Array([")
		for j, b := range s {
			if j > 0 {
				lit.WriteString(",")
			}
			fmt.Fprintf(&lit, "%d", b)
		}
		lit.WriteString("])")
	}
	lit.WriteString("]")
	return lit.String()
}
