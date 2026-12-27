//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later

package chatplane

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestLargeToolOutputPaging(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, serverSpec{label: "bigtool", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, "", "")

	sendPromptAndWaitText(t, p, "W5-BIGTOOL generate big output", "BIGTOOL-AFTER-OK", 40*time.Second)

	var toolInfo struct {
		ID          string `json:"id"`
		Output      string `json:"output"`
		OutputTrunc bool   `json:"output_truncated"`
		TotalBytes  int    `json:"output_total_bytes"`
	}
	if err := p.evalInto(`(function(){
  var st = GoaChat.getState();
  for (var i = 0; i < st.items.length; i++) {
    var it = st.items[i];
    if (it && it.kind === 'tool' && it.tool && it.tool.name === 'bash' && (it.tool.output || '').length > 100) {
      return { id: String(it.id), output: it.tool.output || '', output_truncated: !!it.tool.output_truncated, output_total_bytes: it.tool.output_total_bytes || 0 };
    }
  }
  return null;
})()`, &toolInfo); err != nil || toolInfo.ID == "" {
		t.Fatalf("tool item not found in state: err=%v info=%+v", err, toolInfo)
	}
	t.Logf("tool item id=%s inline=%d total=%d truncated=%v", toolInfo.ID, len(toolInfo.Output), toolInfo.TotalBytes, toolInfo.OutputTrunc)
	if !toolInfo.OutputTrunc || len(toolInfo.Output) == 0 || len(toolInfo.Output) > 32768 {
		t.Fatalf("inline tool output not capped with output_truncated: len=%d trunc=%v", len(toolInfo.Output), toolInfo.OutputTrunc)
	}
	if toolInfo.TotalBytes <= 32768 {
		t.Fatalf("output_total_bytes=%d, want > 32 KiB", toolInfo.TotalBytes)
	}

	// Load full output from the real UI button (pages via GET /chat/items/<id>/output).
	if err := p.waitFor("Load full output button present", 5*time.Second,
		`document.querySelector('.gchat-load-output') && !document.querySelector('.gchat-load-output').disabled`); err != nil {
		t.Fatalf("Load full output button missing: %v", err)
	}
	if err := clickExpr(p, `document.querySelector('.gchat-load-output')`); err != nil {
		t.Fatal(err)
	}
	expr := `(function(){
  var pre = document.querySelector('.gchat-tool .gchat-tool-output');
  if (!pre || document.querySelector('.gchat-load-output')) return false;
  return (pre.textContent || '').length === ` + itoa(toolInfo.TotalBytes) + `;
})()`
	if err := p.waitFor("client multi-page full output loaded", 20*time.Second, expr); err != nil {
		t.Fatalf("client did not load full tool output: %v", err)
	}
	loadedDOM := p.evalStringOrEmpty(`document.querySelector('.gchat-tool .gchat-tool-output').textContent || ''`)
	if len(loadedDOM) != toolInfo.TotalBytes {
		t.Fatalf("loaded DOM byte length = %d, want total_bytes=%d", len(loadedDOM), toolInfo.TotalBytes)
	}
	if !strings.HasPrefix(loadedDOM, toolInfo.Output) {
		t.Fatal("initial inline output is not an exact prefix of loaded full output")
	}
	if !strings.Contains(loadedDOM, "TAIL-MARKER-W5-BIGTOOL") {
		t.Fatal("full loaded output missing tail marker TAIL-MARKER-W5-BIGTOOL")
	}

	// Count client paging requests issued during click -> load: >1 when total > 64 KiB.
	gets := p.evalStringOrEmpty(`(function(){
  var f = __w5.fetches, urls = [];
  for (var i = 0; i < f.length; i++) {
    if (f[i].method === 'GET' && f[i].url.indexOf('/chat/items/') >= 0 && f[i].url.indexOf('/output') >= 0) urls.push(f[i].url);
  }
  return urls.join('\n');
})()`)
	wantClientPages := (toolInfo.TotalBytes + 65535) / 65536
	if got := countNonEmptyLines(gets); got < wantClientPages {
		t.Fatalf("client issued %d /output GETs, expected >= %d for total_bytes=%d", got, wantClientPages, toolInfo.TotalBytes)
	}
	t.Logf("client fetched %d /output pages for %d bytes", countNonEmptyLines(gets), toolInfo.TotalBytes)

	// Independent HTTP sequential paging with small limit: exact byte concatenation,
	// valid UTF-8, monotonic offsets, epoch consistency.
	pagedBytes, pages := pageAllToolOutputHTTP(t, srv, toolInfo.ID, 4096)
	if len(pagedBytes) != toolInfo.TotalBytes || string(pagedBytes) != loadedDOM {
		t.Fatalf("HTTP paged concat len=%d != total=%d or mismatch vs DOM=%v", len(pagedBytes), toolInfo.TotalBytes, string(pagedBytes) != loadedDOM)
	}
	t.Logf("direct HTTP /output paged %d pages (limit=4096), total=%d bytes exact match", pages, len(pagedBytes))

	// limit=1 edge property on ASCII content: NextOffset strictly advances from offset 0.
	r1 := getOutputPage(t, srv, toolInfo.ID, 0, 1)
	if r1.NextOffset <= r1.Offset || r1.Text == "" {
		t.Fatalf("limit=1 produced non-advancing chunk: %+v", r1)
	}
}

type outputChunkJSON struct {
	ItemID     string `json:"item_id"`
	Epoch      string `json:"epoch"`
	Offset     int    `json:"offset"`
	TotalBytes int    `json:"total_bytes"`
	Text       string `json:"text"`
	NextOffset int    `json:"next_offset"`
	EOF        bool   `json:"eof"`
}

func getOutputPage(t *testing.T, srv *chatServer, itemID string, offset, limit int) outputChunkJSON {
	t.Helper()
	p := "/chat/items/" + url.PathEscape(itemID) + "/output?offset=" + itoa(offset) + "&limit=" + itoa(limit)
	res, err := doHTTPRequest(srv.baseURL, http.MethodGet, p, nil, http.Header{
		"Origin": []string{srv.baseURL},
	}, nil, 10*time.Second)
	if err != nil || res.Status != 200 {
		t.Fatalf("GET %s status=%d err=%v body=%s", p, res.Status, err, res.Body)
	}
	var ch outputChunkJSON
	if err := json.Unmarshal(res.Body, &ch); err != nil {
		t.Fatalf("decode output chunk: %v body=%s", err, res.Body)
	}
	if !utf8.ValidString(ch.Text) {
		t.Fatalf("chunk text at offset %d is not valid UTF-8", offset)
	}
	if ch.ItemID != itemID {
		t.Fatalf("chunk item_id=%q want %q", ch.ItemID, itemID)
	}
	return ch
}

func pageAllToolOutputHTTP(t *testing.T, srv *chatServer, itemID string, limit int) ([]byte, int) {
	t.Helper()
	var buf bytes.Buffer
	offset := 0
	pages := 0
	epoch := ""
	for pages < 500 {
		ch := getOutputPage(t, srv, itemID, offset, limit)
		if epoch == "" {
			epoch = ch.Epoch
			if epoch == "" {
				t.Fatal("empty epoch in ToolOutputChunk")
			}
		} else if ch.Epoch != epoch {
			t.Fatalf("epoch changed across pages: %q -> %q", epoch, ch.Epoch)
		}
		if ch.Offset != offset {
			t.Fatalf("ASCII page offset mismatch: got Offset=%d want %d", ch.Offset, offset)
		}
		buf.WriteString(ch.Text)
		pages++
		if ch.EOF {
			if ch.NextOffset != ch.TotalBytes {
				t.Fatalf("EOF next_offset=%d != total_bytes=%d", ch.NextOffset, ch.TotalBytes)
			}
			break
		}
		if ch.NextOffset <= offset {
			t.Fatalf("non-EOF page did not advance offset: %d -> %d", offset, ch.NextOffset)
		}
		offset = ch.NextOffset
	}
	return buf.Bytes(), pages
}

func TestAskUserQuestionCrossTabResolution(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, serverSpec{label: "ask-x", extraArgs: []string{"--server-ui", "chat"}})
	p1 := openLiveChatPage(t, srv, "", "")
	p2 := openLiveChatPage(t, srv, "", "")

	cid1 := p1.evalStringOrEmpty(`GoaChat.getState().clientId`)
	cid2 := p2.evalStringOrEmpty(`GoaChat.getState().clientId`)
	if cid1 == "" || cid2 == "" || cid1 == cid2 {
		t.Fatalf("tabs must have distinct clientIds: %q vs %q", cid1, cid2)
	}
	if !p1.evalBool(`GoaChat.getState().role === 'driver' && !GoaChat.effectiveReadOnly()`) ||
		!p2.evalBool(`GoaChat.getState().role === 'driver' && !GoaChat.effectiveReadOnly()`) {
		t.Fatalf("both tabs expected driver role: p1=%s p2=%s", p1.diag(), p2.diag())
	}

	p1.bringToFront()
	if err := p1.typeInto("#gchat-input", "W5-ASK choose a color"); err != nil {
		t.Fatal(err)
	}
	if err := p1.pressEnter(); err != nil {
		t.Fatal(err)
	}

	clarifyOpen := `GoaChat.getState().pendingInteractions.size === 1 && !!document.querySelector('dialog[open] .gchat-clarify-options')`
	for i, pg := range []*page{p1, p2} {
		if err := pg.waitFor("clarify modal open on tab", 20*time.Second, clarifyOpen); err != nil {
			t.Fatalf("tab %d did not show clarify modal: %v", i+1, err)
		}
	}

	rid1 := firstPendingRequestID(p1)
	rid2 := firstPendingRequestID(p2)
	if rid1 == "" || rid1 != rid2 {
		t.Fatalf("request_id mismatch across tabs: %q vs %q", rid1, rid2)
	}
	if k := p1.evalStringOrEmpty(`(Array.from(GoaChat.getState().pendingInteractions.values())[0] || {}).kind`); k != "clarify" {
		t.Fatalf("expected kind=clarify, got %q", k)
	}

	// Tab 2 answers "Blue" via real radio click + Submit answer button.
	p2.bringToFront()
	if err := clickExpr(p2, `document.querySelector('dialog[open] input[type="radio"][data-clarify-index="2"]')`); err != nil {
		t.Fatalf("click Blue radio: %v", err)
	}
	if !p2.evalBool(`document.querySelector('dialog[open] input[type="radio"][data-clarify-index="2"]').checked`) {
		t.Fatal("Blue radio not checked after click")
	}
	if err := p2.clickButton("dialog[open]", "Submit answer"); err != nil {
		t.Fatalf("click Submit answer: %v", err)
	}

	closedBoth := `!document.querySelector('dialog[open] .gchat-clarify-options') && GoaChat.getState().pendingInteractions.size === 0`
	for i, pg := range []*page{p1, p2} {
		if err := pg.waitFor("clarify modal closed after cross-tab answer", 12*time.Second, closedBoth); err != nil {
			t.Fatalf("tab %d modal did not close: %v\ndiag=%s", i+1, err, pg.diag())
		}
	}

	// P1 received interaction.resolved with answered_by == Tab 2's clientId.
	v, err := p1.eval(`(function(){
  var want = ` + jsonString(rid1) + `;
  var arr = (window.__w5 && __w5.recv) || [];
  for (var i = 0; i < arr.length; i++) {
    var m = arr[i];
    if (m && m.t === 'chat.events' && Array.isArray(m.ops)) {
      for (var j = 0; j < m.ops.length; j++) {
        var o = m.ops[j];
        if (o && o.op === 'interaction.resolved' && o.data && o.data.request_id === want) {
          return JSON.stringify(o.data);
        }
      }
    }
  }
  return '';
})()`)
	if err != nil {
		t.Fatal(err)
	}
	rawRes, _ := v.(string)
	if rawRes == "" {
		t.Fatal("P1 never received interaction.resolved")
	}
	var resolved struct {
		RequestID  string `json:"request_id"`
		AnsweredBy string `json:"answered_by"`
	}
	if err := json.Unmarshal([]byte(rawRes), &resolved); err != nil {
		t.Fatal(err)
	}
	if resolved.AnsweredBy != cid2 {
		t.Fatalf("answered_by=%q, want Tab 2 clientId %q", resolved.AnsweredBy, cid2)
	}

	// P1 sent zero interaction.respond actions (once-only by Tab 2).
	p1RespondSent := p1.evalStringOrEmpty(`(function(){
  var s = __w5.sent || [], n = 0;
  for (var i = 0; i < s.length; i++) if (s[i].kind === 'interaction.respond') n++;
  return String(n);
})()`)
	if p1RespondSent != "0" {
		t.Fatalf("P1 unexpectedly sent interaction.respond count=%s", p1RespondSent)
	}

	// Real ask_user_question Go tool unblocked with "Blue" and follow-up LLM reply arrived.
	for _, pg := range []*page{p1, p2} {
		waitAssistantText(t, pg, "ASK-TOOL-ANSWERED-OK", 20*time.Second)
	}
	toolOutHasBlue := p1.evalBool(`(function(){
  var st = GoaChat.getState();
  for (var i = 0; i < st.items.length; i++) {
    var it = st.items[i];
    if (it && it.kind === 'tool' && it.tool && (it.tool.output || '').indexOf('Blue') >= 0) return true;
  }
  return false;
})()`)
	if !toolOutHasBlue {
		t.Fatal("ask_user_question tool result does not contain chosen answer 'Blue'")
	}
}

func TestSelectorAndConfirmBridging(t *testing.T) {
	t.Parallel()
	t.Run("autonomy_selector_select_and_escape_cancel", func(t *testing.T) {
		srv := newTestServer(t, serverSpec{label: "sel-bridge", extraArgs: []string{"--server-ui", "chat"}})
		p := openLiveChatPage(t, srv, "", "")
		cid := p.evalStringOrEmpty(`GoaChat.getState().clientId`)

		if err := runSlashViaAction(p, "/autonomy"); err != nil {
			t.Fatal(err)
		}
		if err := p.waitFor("autonomy selector modal", 10*time.Second,
			`!!document.querySelector('dialog[open] .gchat-option-main[data-option-value="solo"]')`); err != nil {
			t.Fatalf("selector modal not shown: %v\ndiag=%s", err, p.diag())
		}
		rid := firstPendingRequestID(p)
		if k := firstPendingKind(p); k != "selector" {
			t.Fatalf("expected selector kind, got %q", k)
		}
		if err := clickExpr(p, `document.querySelector('dialog[open] .gchat-option-main[data-option-value="solo"]')`); err != nil {
			t.Fatal(err)
		}
		if err := p.waitFor("selector closed after select", 8*time.Second,
			`!document.querySelector('dialog[open] .gchat-option-main[data-option-value="solo"]') && GoaChat.getState().pendingInteractions.size === 0`); err != nil {
			t.Fatal(err)
		}
		resRaw := lastResolvedOpRaw(p, rid)
		var res struct {
			Value      string `json:"value"`
			AnsweredBy string `json:"answered_by"`
		}
		if resRaw == "" || json.Unmarshal([]byte(resRaw), &res) != nil {
			t.Fatalf("no interaction.resolved found for selector rid=%s raw=%q", rid, resRaw)
		}
		if res.Value != "solo" || res.AnsweredBy != cid {
			t.Fatalf("selector resolved payload value=%q answered_by=%q (want solo / %s)", res.Value, res.AnsweredBy, cid)
		}

		// Reopen and dismiss via real Escape -> cancel resolution.
		if err := runSlashViaAction(p, "/autonomy"); err != nil {
			t.Fatal(err)
		}
		if err := p.waitFor("autonomy selector modal 2", 10*time.Second,
			`!!document.querySelector('dialog[open] .gchat-option-main[data-option-value="solo"]')`); err != nil {
			t.Fatal(err)
		}
		p.bringToFront()
		p.pressEscape()
		if err := p.waitFor("selector closed by Escape", 8*time.Second,
			`GoaChat.getState().pendingInteractions.size === 0 && !document.querySelector('dialog[open] .gchat-option-main')`); err != nil {
			t.Fatalf("Escape did not close selector via broker cancel: %v\n%s", err, p.diag())
		}
	})

	t.Run("project_skills_confirm_cross_tab_once_with_disk_side_effect", func(t *testing.T) {
		srv := newTestServer(t, serverSpec{
			label:           "confirm-trust",
			extraArgs:       []string{"--server-ui", "chat"},
			skillsFixture:   true,
			skipTrustPreset: true,
			trustJSON: map[string]any{
				"decisions": map[string]any{}, "default": "prompt", "project_trust_prompted": false,
			},
		})
		pA := openLiveChatPage(t, srv, "", "")
		pB := openLiveChatPage(t, srv, "", "")

		confirmSel := `document.querySelector('dialog[open] button[data-option-id="trust"]')`
		for i, pg := range []*page{pA, pB} {
			if err := pg.waitFor("confirm modal open on tab", 15*time.Second, confirmSel); err != nil {
				t.Fatalf("tab %d confirm modal missing: %v\ndiag=%s", i+1, err, pg.diag())
			}
		}
		if k := firstPendingKind(pA); k != "confirm" {
			t.Fatalf("expected kind=confirm, got %q", k)
		}
		rid := firstPendingRequestID(pA)

		// Tab B clicks Trust all project skills (value "trust" via data-option-id="trust").
		pB.bringToFront()
		if err := clickExpr(pB, `document.querySelector('dialog[open] button[data-option-id="trust"]')`); err != nil {
			t.Fatal(err)
		}
		for i, pg := range []*page{pA, pB} {
			if err := pg.waitFor("confirm closed after Tab B choice", 8*time.Second,
				`!document.querySelector('dialog[open] button[data-option-id="trust"]') && GoaChat.getState().pendingInteractions.size === 0`); err != nil {
				t.Fatalf("tab %d confirm did not close: %v", i+1, err)
			}
		}

		// Exactly one interaction.resolved on P_A for this request.
		resCount := pA.evalStringOrEmpty(`(function(){
  var want = ` + jsonString(rid) + `, n = 0, arr = __w5.recv || [];
  for (var i = 0; i < arr.length; i++) {
    var m = arr[i];
    if (m && m.t === 'chat.events' && Array.isArray(m.ops)) {
      for (var j = 0; j < m.ops.length; j++) {
        var o = m.ops[j];
        if (o && o.op === 'interaction.resolved' && o.data && o.data.request_id === want) n++;
      }
    }
  }
  return String(n);
})()`)
		if resCount != "1" {
			t.Fatalf("expected exactly one interaction.resolved, got %s", resCount)
		}

		// Host callback side effect on disk: trust.json project_trust_prompted=true.
		trustPath := filepath.Join(srv.homeDir, ".goa", "trust.json")
		var tj map[string]any
		deadline := time.Now().Add(5 * time.Second)
		for {
			b, err := os.ReadFile(trustPath)
			if err == nil && json.Unmarshal(b, &tj) == nil && tj["project_trust_prompted"] == true {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("trust.json project_trust_prompted not set to true after confirm choice (err=%v): %s", err, string(b))
			}
			time.Sleep(50 * time.Millisecond)
		}
	})

	t.Run("command_run_refuses_quit_and_setup", func(t *testing.T) {
		srv := newTestServer(t, serverSpec{label: "cmd-refuse", extraArgs: []string{"--server-ui", "chat"}})
		cw := openChatConn(t, srv, wsDialOpts{})
		for _, cmd := range []string{"/quit", "/exit", "/setup"} {
			ack, err := cw.sendAndWaitAck("command.run", map[string]any{"command": cmd}, 5*time.Second)
			if err != nil {
				t.Fatalf("command.run %s err: %v", cmd, err)
			}
			if ack.OK || ack.Code != "invalid_command" {
				t.Fatalf("command.run %s not refused: %+v", cmd, ack)
			}
		}
		if srv.healthJSON() == nil {
			t.Fatal("server died after refused /quit")
		}
	})
}

func TestDraftReloadAndSensitiveNonPersistence(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, serverSpec{label: "drafts", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, "", "")

	t.Run("non_sensitive_prompt_draft_survives_reload_and_clears_on_resolve", func(t *testing.T) {
		rid := openCustomModelPrompt(t, p)
		draft := "DRAFT-SURVIVES-RELOAD-" + randHex16()[:8]

		if err := p.typeInto("#gchat-prompt-field", draft); err != nil {
			t.Fatal(err)
		}
		key := "goa.chat.draft." + rid
		if got := p.evalStringOrEmpty(`sessionStorage.getItem(` + jsonString(key) + `)`); got != draft {
			t.Fatalf("sessionStorage draft = %q, want %q", got, draft)
		}
		// Never persisted in localStorage or cookies.
		if !p.evalBool(`(function(){ for (var i=0;i<localStorage.length;i++){ if ((localStorage.getItem(localStorage.key(i))||'').indexOf(` + jsonString(draft) + `) >= 0) return false; } return document.cookie.indexOf(` + jsonString(draft) + `) < 0; })()`) {
			t.Fatal("non-sensitive draft leaked to localStorage or cookie")
		}

		// Reload: server still holds pending interaction, draft restored from sessionStorage.
		p.reload()
		waitChatLive(t, p, 25*time.Second)
		if err := p.waitFor("prompt modal reopened after reload", 10*time.Second,
			`!!document.querySelector('dialog[open] #gchat-prompt-field')`); err != nil {
			t.Fatalf("prompt did not reopen after reload: %v", err)
		}
		if got := p.evalStringOrEmpty(`document.querySelector('dialog[open] #gchat-prompt-field').value`); got != draft {
			t.Fatalf("reloaded prompt field value = %q, want restored draft %q", got, draft)
		}

		// Cancel via modal Cancel button -> server interaction.resolved -> draft deleted.
		if err := p.clickButton("dialog[open]", "Cancel"); err != nil {
			t.Fatalf("click Cancel: %v", err)
		}
		delExpr := `sessionStorage.getItem(` + jsonString(key) + `) === null && !document.querySelector('dialog[open] #gchat-prompt-field')`
		if err := p.waitFor("draft cleared on interaction.resolved", 8*time.Second, delExpr); err != nil {
			t.Fatalf("draft not cleared after cancel: val=%q diag=%s", p.evalStringOrEmpty(`sessionStorage.getItem(`+jsonString(key)+`)`), p.diag())
		}
	})

	t.Run("sensitive_prompt_never_persisted_across_reload", func(t *testing.T) {
		secretMarker := "SENS-SECRET-" + randHex16()[:10]
		reqID := "reqsens" + randHex16()[:10]
		// Deliver a protocol-shaped interaction.requested envelope into the live
		// client controller so the production modal opens in sensitive mode.
		deliverExpr := `(function(){
  var st = GoaChat.getState();
  var env = {
    v: 1, t: 'chat.events', epoch: st.epoch, seq: st.lastSeq + 1,
    ops: [{ op: 'interaction.requested', data: {
      interaction: {
        request_id: ` + jsonString(reqID) + `, version: 1, kind: 'prompt', title: 'Sensitive API key input',
        sensitive: true, allow_cancel: true, allow_free_text: false, scope: 'session'
      }
    }}]
  };
  GoaChat._controller.receiveEnvelope(env);
  return true;
})()`
		_, err := p.eval(deliverExpr)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.waitFor("sensitive prompt modal open", 5*time.Second,
			`!!document.querySelector('dialog[open] #gchat-prompt-field[data-sensitive="true"]')`); err != nil {
			t.Fatal(err)
		}
		if got := p.evalStringOrEmpty(`document.querySelector('dialog[open] #gchat-prompt-field').getAttribute('type')`); got != "password" {
			t.Fatalf("sensitive field type = %q, want password", got)
		}
		if err := p.click("#gchat-prompt-field"); err != nil {
			t.Fatal(err)
		}
		prefix := secretMarker[:12]
		if err := p.insertText(secretMarker); err != nil {
			t.Fatal(err)
		}
		// Real keystroke as well.
		p.pressKey("x", "KeyX", 88, "x", 0)
		val := p.evalStringOrEmpty(`document.querySelector('#gchat-prompt-field').value`)
		if !strings.HasPrefix(val, prefix) {
			t.Fatalf("sensitive typing did not land in field: %q", val)
		}

		leak := sensitiveStorageLeak(p, prefix, reqID)
		if leak != "" {
			t.Fatalf("sensitive draft persisted in browser storage/URL/cookie: %s", leak)
		}

		p.reload()
		waitChatLive(t, p, 25*time.Second)
		if leak := sensitiveStorageLeak(p, prefix, reqID); leak != "" {
			t.Fatalf("sensitive value present in storage after reload: %s", leak)
		}
		if p.evalBool(`!!document.querySelector('dialog[open] #gchat-prompt-field[data-sensitive="true"]')`) {
			t.Fatal("sensitive modal reappeared after reload despite never being server-persisted")
		}
	})
}

func sensitiveStorageLeak(p *page, secretPrefix, reqID string) string {
	return p.evalStringOrEmpty(`(function(){
  function scan(s, name) {
    for (var i = 0; i < s.length; i++) {
      var k = s.key(i), v = s.getItem(k) || '';
      if (k.indexOf(` + jsonString(secretPrefix) + `) >= 0 || v.indexOf(` + jsonString(secretPrefix) + `) >= 0 ||
          k.indexOf(` + jsonString(reqID) + `) >= 0 || v.indexOf(` + jsonString(reqID) + `) >= 0) return name + ':' + k;
    }
    return '';
  }
  var a = scan(localStorage, 'local'); if (a) return a;
  var b = scan(sessionStorage, 'session'); if (b) return b;
  if (document.cookie.indexOf(` + jsonString(secretPrefix) + `) >= 0) return 'cookie';
  if (location.href.indexOf(` + jsonString(secretPrefix) + `) >= 0) return 'url';
  return '';
})()`)
}

func openCustomModelPrompt(t *testing.T, p *page) string {
	t.Helper()
	if err := runSlashViaAction(p, "/model"); err != nil {
		t.Fatalf("/model command: %v", err)
	}
	// /model -> __custom__ calls promptCustomModel, which (when provider models
	// are listed) opens a second selector containing its own __custom__ free-type
	// row; selecting that row calls ShowInput. Walk through up to 3 selector
	// levels until the text prompt modal is open.
	customSel := `document.querySelector('dialog[open] .gchat-option-main[data-option-value="__custom__"]')`
	deadline := time.Now().Add(12 * time.Second)
	clicked := 0
	for time.Now().Before(deadline) {
		if p.evalBool(`!!document.querySelector('dialog[open] #gchat-prompt-field')`) {
			rid := firstPendingRequestID(p)
			if rid == "" || firstPendingKind(p) != "prompt" {
				t.Fatalf("expected prompt kind with request_id, kind=%q rid=%q", firstPendingKind(p), rid)
			}
			return rid
		}
		if p.evalBool(`!!` + customSel) && clicked < 3 {
			if err := clickExpr(p, customSel); err == nil {
				clicked++
			}
			time.Sleep(200 * time.Millisecond)
			continue
		}
		if clicked == 0 {
			time.Sleep(100 * time.Millisecond)
		} else {
			time.Sleep(150 * time.Millisecond)
		}
	}
	if err := p.waitFor("custom model text prompt modal", 3*time.Second,
		`!!document.querySelector('dialog[open] #gchat-prompt-field')`); err != nil {
		t.Fatalf("ShowInput prompt modal did not open: %v\n%s", err, p.diag())
	}
	rid := firstPendingRequestID(p)
	if rid == "" || firstPendingKind(p) != "prompt" {
		t.Fatalf("expected prompt kind with request_id, kind=%q rid=%q", firstPendingKind(p), rid)
	}
	return rid
}

func runSlashViaAction(p *page, cmd string) error {
	expr := `(function(){ return !!GoaChat.sendAction('command.run', { command: ` + jsonString(cmd) + `, args: '' }); })()`
	if !p.evalBool(expr) {
		return &testErr{msg: "GoaChat.sendAction command.run returned falsy for " + cmd}
	}
	return nil
}

type testErr struct{ msg string }

func (e *testErr) Error() string { return e.msg }

func firstPendingRequestID(p *page) string {
	return p.evalStringOrEmpty(`(function(){ var m = GoaChat.getState().pendingInteractions; var v = Array.from(m.values()); return v.length && v[0] ? (v[0].request_id || '') : ''; })()`)
}

func firstPendingKind(p *page) string {
	return p.evalStringOrEmpty(`(function(){ var m = GoaChat.getState().pendingInteractions; var v = Array.from(m.values()); return v.length && v[0] ? (v[0].kind || '') : ''; })()`)
}

func resolvedOpJS(rid string) string { return rid }

func lastResolvedOpRaw(p *page, rid string) string {
	v, err := p.eval(`(function(){
  var want = ` + jsonString(rid) + `, last = '';
  var arr = (window.__w5 && __w5.recv) || [];
  for (var i = 0; i < arr.length; i++) {
    var m = arr[i];
    if (m && m.t === 'chat.events' && Array.isArray(m.ops)) {
      for (var j = 0; j < m.ops.length; j++) {
        var o = m.ops[j];
        if (o && o.op === 'interaction.resolved' && o.data && o.data.request_id === want) last = JSON.stringify(o.data);
      }
    }
  }
  return last;
})()`)
	if err != nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

func itoa(n int) string { return strconv.Itoa(n) }

func countNonEmptyLines(s string) int {
	n := 0
	for _, ln := range strings.Split(s, "\n") {
		if strings.TrimSpace(ln) != "" {
			n++
		}
	}
	return n
}
