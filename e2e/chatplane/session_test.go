//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later

package chatplane

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSteeringFollowupQueueAfterTurnAndCancel(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, serverSpec{label: "steer", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, "", "")

	t.Run("steering_strip_remove_sendnow_and_followup_queue_after_turn", func(t *testing.T) {
		runSteeringStripRemoveAndFollowup(t, p)
	})

	t.Run("escape_from_focused_composer_cancels_and_stop_button", func(t *testing.T) {
		runEscapeCancelsTurnAndStopButton(t)
	})
}

func runSteeringStripRemoveAndFollowup(t *testing.T, p *page) {
	t.Helper()
	startSlowTurn(t, p)
	queueSteeringItemAndRemove(t, p)
	assertFollowupQueuedWhileBusy(t, p)
	sendPendingSteeringNow(t, p)
	waitSteeringAndFollowupComplete(t, p)
}

func startSlowTurn(t *testing.T, p *page) {
	t.Helper()
	if err := p.typeInto("#gchat-input", "W5-SLOW begin long response"); err != nil {
		t.Fatal(err)
	}
	p.pressEnter()
	if err := p.waitFor("slow turn busy", 10*time.Second,
		`GoaChat.getState().status && GoaChat.getState().status.busy === true && !document.getElementById('gchat-stop').hidden`); err != nil {
		t.Fatalf("turn never became busy: %v", err)
	}
}

func assertObsoleteBusyModeSelectAbsent(t *testing.T, p *page) {
	t.Helper()
	if p.evalBool(`!!document.getElementById('gchat-busy-mode')`) {
		t.Fatal("obsolete #gchat-busy-mode select must stay removed from composer")
	}
}

func queueSteeringItemAndRemove(t *testing.T, p *page) {
	t.Helper()
	// Submitting while busy steers by default (mode auto); then Remove via strip button.
	assertObsoleteBusyModeSelectAbsent(t, p)
	p.typeInto("#gchat-input", "STEER-DROP-ME temporary")
	p.click("#gchat-send")
	if err := p.waitFor("steering strip shows item", 8*time.Second,
		`GoaChat.getState().steering.length === 1 && !document.getElementById('gchat-steering-strip').hidden`); err != nil {
		t.Fatalf("steering strip did not show queued item: %v\n%s", err, p.diag())
	}
	if err := clickExpr(p, `document.querySelector('#gchat-steering-strip button[aria-label="Remove item"]')`); err != nil {
		t.Fatal(err)
	}
	if err := p.waitFor("steering item removed", 8*time.Second,
		`GoaChat.getState().steering.length === 0 && document.getElementById('gchat-steering-strip').hidden`); err != nil {
		t.Fatalf("steering remove failed: %v", err)
	}
	if v := p.evalStringOrEmpty(`document.getElementById('gchat-input').value`); strings.Contains(v, "STEER-DROP-ME") {
		t.Fatalf("return_to_composer=false Remove leaked text to composer: %q", v)
	}
}

func queueAfterTurnButtonExpr() string {
	return `(function(){
  var bs = document.querySelectorAll('li.gchat-opt-failed .gchat-opt-actions button');
  for (var i = 0; i < bs.length; i++) {
    if ((bs[i].textContent || '').trim() === 'Queue after turn') return bs[i];
  }
  return null;
})()`
}

func assertFollowupQueuedWhileBusy(t *testing.T, p *page) {
	t.Helper()
	// Queue-after-turn path on a real turn_busy failure: an image prompt cannot
	// steer into a running turn, so it fails with turn_busy and renders the
	// "Queue after turn" action, which submits mode=queue.
	pngPath, _ := writeTestPNG(t, t.TempDir())
	stageReadyImageChip(t, p, pngPath)
	if err := p.typeInto("#gchat-input", "FOLLOWUP-MARK queued after turn"); err != nil {
		t.Fatal(err)
	}
	p.click("#gchat-send")
	if err := p.waitFor("turn_busy prompt renders Queue after turn action", 8*time.Second,
		`!!`+queueAfterTurnButtonExpr()); err != nil {
		t.Fatalf("Queue after turn retry action missing after turn_busy: %v\n%s", err, p.diag())
	}
	btnExpr := `(function(){ var b = ` + queueAfterTurnButtonExpr() + `; if (b && b.scrollIntoView) b.scrollIntoView({ block: 'center' }); return b; })()`
	if err := clickExpr(p, btnExpr); err != nil {
		t.Fatalf("click Queue after turn: %v", err)
	}
	if err := p.waitFor("followup strip shows queued item and optimistic pruned", 8*time.Second,
		`GoaChat.getState().followups.length === 1 && !document.getElementById('gchat-followups-strip').hidden && GoaChat.getState().optimisticItems.length === 0 && document.querySelectorAll('li.gchat-opt').length === 0`); err != nil {
		t.Fatalf("followup queue strip missing item or optimistic not pruned: %v\n%s", err, p.diag())
	}
	// Followup must not have produced its reply yet while original turn still streams.
	time.Sleep(300 * time.Millisecond)
	if hasAssistantMarkdown(p, "FOLLOWUP-REPLY-OK") {
		t.Fatal("follow-up executed before current turn finished (queue-after-turn violated)")
	}
}

func sendPendingSteeringNow(t *testing.T, p *page) {
	t.Helper()
	// Add steering item via busy composer and Send now -> delivers steering into live run.
	p.typeInto("#gchat-input", "STEER-MARK steer the live run")
	p.click("#gchat-send")
	if err := p.waitFor("second steering item queued", 8*time.Second,
		`GoaChat.getState().steering.length === 1`); err != nil {
		t.Fatal(err)
	}
	if err := clickExpr(p, `document.querySelector('#gchat-steering-strip button[aria-label="Send steering now"]')`); err != nil {
		t.Fatal(err)
	}
}

func waitSteeringAndFollowupComplete(t *testing.T, p *page) {
	t.Helper()
	// Both STEER-REPLY-OK and FOLLOWUP-REPLY-OK (drained after turn) appear, queues drain, idle.
	bothDone := `(function(){
 var st = GoaChat.getState();
 if (!st || st.status.busy || st.steering.length !== 0 || st.followups.length !== 0) return false;
 var hasSteer = false, hasFollow = false;
 for (var i = 0; i < st.items.length; i++) {
   var it = st.items[i];
   if (!it || it.kind !== 'assistant') continue;
   var m = it.markdown || '';
   if (m.indexOf('STEER-REPLY-OK') >= 0) hasSteer = true;
   if (m.indexOf('FOLLOWUP-REPLY-OK') >= 0) hasFollow = true;
 }
 return hasSteer && hasFollow && document.getElementById('gchat-stop').hidden;
})()`
	if err := p.waitFor("steering + follow-up-after-turn completion", 40*time.Second, bothDone); err != nil {
		detail := p.evalStringOrEmpty(`JSON.stringify((function(){var s=GoaChat.getState();return {busy:s.status.busy,steer:s.steering,follow:s.followups,stopHidden:document.getElementById('gchat-stop').hidden,lastSeq:s.lastSeq};})())`)
		t.Fatalf("steering/followup flow did not converge: %v\nstate=%s\n%s", err, detail, p.diag())
	}
	// Convergence: no stuck optimistic bubbles and each queued/drained prompt rendered once.
	if !p.evalBool(`GoaChat.getState().optimisticItems.length === 0 && document.querySelectorAll('#gchat-stream li.gchat-opt').length === 0`) {
		t.Fatalf("leftover optimistic bubbles after steering/follow-up convergence: %s", p.diag())
	}
	if !p.evalBool(`(function(){
  var n = 0;
  var items = GoaChat.getState().items || [];
  for (var i = 0; i < items.length; i++) {
    var it = items[i];
    if (it && it.kind === 'user' && (it.markdown || '').indexOf('FOLLOWUP-MARK queued after turn') !== -1) n++;
  }
  return n === 1;
})()`) {
		t.Fatalf("follow-up prompt must appear as exactly one canonical user item: %s", p.diag())
	}
}

func runEscapeCancelsTurnAndStopButton(t *testing.T) {
	t.Helper()
	// Fresh server/session so subtest 1's W5-SLOW/STEER/FOLLOWUP markers in user
	// history cannot shadow W5-CANCEL in mockllm rule matching.
	srv2 := newTestServer(t, serverSpec{label: "cancel", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv2, "", "")
	p.bringToFront()
	assertEscapeCancelsBusyTurn(t, p)
	assertStopButtonCancelsTurn(t, p)
	assertRestoreTokensUnique(t, p)
}

func assertEscapeCancelsBusyTurn(t *testing.T, p *page) {
	t.Helper()
	p.click("#gchat-input")
	p.insertText("W5-CANCEL turn one for escape")
	p.pressEnter()
	if err := p.waitFor("cancel turn 1 streaming", 10*time.Second,
		`GoaChat.getState().status.busy === true && (document.querySelector('#gchat-stream').textContent || '').length > 120`); err != nil {
		t.Fatal(err)
	}
	p.click("#gchat-input")
	if !p.evalBool(`document.activeElement && document.activeElement.id === 'gchat-input'`) {
		t.Fatal("composer not focused before Escape")
	}
	start := time.Now()
	p.pressEscape()
	if err := p.waitFor("Escape cancels running turn", 15*time.Second,
		`GoaChat.getState().status.busy === false && !GoaChat.getState().status.stopping && document.getElementById('gchat-stop').hidden`); err != nil {
		t.Fatalf("Escape did not cancel turn: %v\n%s", err, p.diag())
	}
	cancelDur := time.Since(start)
	t.Logf("Escape cancelled turn in %s", cancelDur)
	if hasAssistantMarkdown(p, "CANCEL-END-SENTINEL") {
		t.Fatal("turn ran to completion sentinel instead of cancelling")
	}
	if !p.evalBool(`__w5.sent.some(function(s){ return s.kind === 'turn.cancel'; })`) {
		t.Fatal("Escape on busy composer did not send turn.cancel action")
	}
	assertNoDeltasAfterCancel(t, p)
	assertIdleEscapeSendsNoCancel(t, p)
}

func assertNoDeltasAfterCancel(t *testing.T, p *page) {
	t.Helper()
	// No further assistant deltas after cancel settles.
	scriptLen1 := p.evalStringOrEmpty(`(function(){ var st=GoaChat.getState(), s=''; for (var i=0;i<st.items.length;i++) if (st.items[i].kind==='assistant') s=st.items[i].markdown||''; return s; })()`)
	time.Sleep(500 * time.Millisecond)
	scriptLen2 := p.evalStringOrEmpty(`(function(){ var st=GoaChat.getState(), s=''; for (var i=0;i<st.items.length;i++) if (st.items[i].kind==='assistant') s=st.items[i].markdown||''; return s; })()`)
	if scriptLen1 != scriptLen2 {
		t.Fatalf("assistant markdown kept changing after cancel completed (%d -> %d bytes)", len(scriptLen1), len(scriptLen2))
	}
}

func assertIdleEscapeSendsNoCancel(t *testing.T, p *page) {
	t.Helper()
	// Idle Escape on focused composer must NOT send turn.cancel.
	cancelSentBefore := countSentKind(p, "turn.cancel")
	p.click("#gchat-input")
	p.pressEscape()
	time.Sleep(200 * time.Millisecond)
	if after := countSentKind(p, "turn.cancel"); after != cancelSentBefore {
		t.Fatalf("idle Escape sent turn.cancel (%d -> %d)", cancelSentBefore, after)
	}
}

func assertStopButtonCancelsTurn(t *testing.T, p *page) {
	t.Helper()
	// Stop button path also cancels a busy turn (clear restored composer text first).
	_, _ = p.eval(`(function(){ var el = document.getElementById('gchat-input'); el.value = ''; el.dispatchEvent(new Event('input', {bubbles: true})); return true; })()`)
	p.click("#gchat-input")
	p.insertText("W5-CANCEL turn two for stop button")
	p.pressEnter()
	if err := p.waitFor("cancel turn 2 busy", 10*time.Second, `GoaChat.getState().status.busy === true && !document.getElementById('gchat-stop').hidden`); err != nil {
		t.Fatalf("turn 2 never became busy: %v\n%s", err, p.diag())
	}
	p.click("#gchat-stop")
	if err := p.waitFor("Stop button cancels turn 2", 15*time.Second, `GoaChat.getState().status.busy === false && document.getElementById('gchat-stop').hidden`); err != nil {
		t.Fatalf("Stop button did not cancel turn 2: %v", err)
	}
}

func assertRestoreTokensUnique(t *testing.T, p *page) {
	t.Helper()
	// Restore tokens dedup array never contains duplicates.
	if !p.evalBool(`(function(){ var a = GoaChat.getState().appliedRestoreTokens || []; return new Set(a).size === a.length; })()`) {
		t.Fatal("appliedRestoreTokens contains duplicate tokens")
	}
}

func countSentKind(p *page, kind string) int {
	n, _ := p.eval(`(function(){ var s = __w5.sent || [], n = 0; for (var i=0;i<s.length;i++) if (s[i].kind === ` + jsonString(kind) + `) n++; return n; })()`)
	f, _ := n.(float64)
	return int(f)
}

func TestSlashAndAtCompletionWithEmojiUTF16(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, serverSpec{label: "complete", extraArgs: []string{"--server-ui", "chat"}})
	sid := serverSessionID(srv)
	cw := openChatConn(t, srv, wsDialOpts{})
	tok := cw.hello.ClientToken

	t.Run("http_complete_utf16_spans_and_surrogate_guard", func(t *testing.T) {
		runHTTPCompleteUTF16Spans(t, srv, sid, tok)
	})

	t.Run("browser_popup_utf16_accept_and_ctrl_period", func(t *testing.T) {
		runBrowserPopupUTF16Accept(t, srv, sid)
	})
}

func runHTTPCompleteUTF16Spans(t *testing.T, srv *chatServer, sid, tok string) {
	t.Helper()
	assertAtCompleteUTF16Span(t, srv, sid, tok)
	assertSlashCompleteModel(t, srv, sid, tok)
}

func assertAtCompleteUTF16Span(t *testing.T, srv *chatServer, sid, tok string) {
	t.Helper()
	res := postComplete(t, srv, sid, map[string]any{
		"text": "🙂🙂 @alp", "cursor_utf16": 9, "client_seq": 1,
	}, tok)
	if res.Status != 200 {
		t.Fatalf("complete status=%d body=%s", res.Status, res.Body)
	}
	var cr struct {
		Items []struct {
			Value   string `json:"value"`
			Display string `json:"display"`
		} `json:"items"`
		ReplaceFrom int    `json:"replace_from"`
		ReplaceTo   int    `json:"replace_to"`
		Trigger     string `json:"trigger"`
	}
	if err := json.Unmarshal(res.Body, &cr); err != nil {
		t.Fatal(err)
	}
	if cr.Trigger != "at" || cr.ReplaceFrom != 5 || cr.ReplaceTo != 9 {
		t.Fatalf("UTF-16 replace span wrong for emoji prefix: trigger=%q replace_from=%d replace_to=%d (want at/5/9)",
			cr.Trigger, cr.ReplaceFrom, cr.ReplaceTo)
	}
	foundAlpha := false
	for _, it := range cr.Items {
		if strings.Contains(it.Value, "alpha.txt") || strings.Contains(it.Display, "alpha.txt") {
			foundAlpha = true
		}
	}
	if !foundAlpha {
		t.Fatalf("alpha.txt not found in @ completion items: %+v", cr.Items)
	}

	// Surrogate-pair-splitting cursor is refused 400 invalid_cursor.
	bad := postComplete(t, srv, sid, map[string]any{
		"text": "🙂 @alp", "cursor_utf16": 1, "client_seq": 2,
	}, tok)
	if bad.Status != 400 || bad.errorCode() != "invalid_cursor" {
		t.Fatalf("surrogate-splitting cursor not rejected: status=%d code=%q body=%s", bad.Status, bad.errorCode(), bad.Body)
	}
}

func assertSlashCompleteModel(t *testing.T, srv *chatServer, sid, tok string) {
	t.Helper()
	// Slash completion direct.
	slash := postComplete(t, srv, sid, map[string]any{
		"text": "/model", "cursor_utf16": 6, "client_seq": 3,
	}, tok)
	if slash.Status != 200 {
		t.Fatalf("slash complete status=%d body=%s", slash.Status, slash.Body)
	}
	var sr struct {
		Items []struct {
			Value string `json:"value"`
		} `json:"items"`
		Trigger string `json:"trigger"`
	}
	_ = json.Unmarshal(slash.Body, &sr)
	hasModelCmd := false
	for _, it := range sr.Items {
		if strings.Contains(it.Value, "model") {
			hasModelCmd = true
		}
	}
	if sr.Trigger != "slash" || !hasModelCmd {
		t.Fatalf("slash completion for /model wrong: trigger=%q items=%+v", sr.Trigger, sr.Items)
	}
}

func runBrowserPopupUTF16Accept(t *testing.T, srv *chatServer, sid string) {
	t.Helper()
	p := openLiveChatPage(t, srv, sid, "")
	p.bringToFront()

	// Type emoji prefix via IME-style insertText then real final 'p' key.
	p.click("#gchat-input")
	p.insertText("🙂🙂 @al")
	p.pressKey("p", "KeyP", 80, "p", 0)
	if err := p.waitFor("input value has emoji @alp", 3*time.Second, `document.getElementById('gchat-input').value === '🙂🙂 @alp'`); err != nil {
		t.Fatal(err)
	}
	if err := p.waitFor("@file completion popup open", 8*time.Second,
		`!document.getElementById('gchat-complete-popup').hidden && (document.getElementById('gchat-complete-list').textContent || '').indexOf('alpha.txt') >= 0`); err != nil {
		t.Fatalf("@file popup did not list alpha.txt: %v\n%s", err, p.diag())
	}
	p.pressEnter()
	if err := p.waitFor("@file completion accepted", 5*time.Second, `(function(){
 var i = document.getElementById('gchat-input');
 return i.value.indexOf('@alpha.txt') >= 0 && i.value.indexOf('🙂🙂 ') === 0 && i.selectionStart === i.value.length;
})()`); err != nil {
		t.Fatalf("Enter did not accept @file completion cleanly: val=%q sel=%v", p.evalStringOrEmpty(`document.getElementById('gchat-input').value`), mustEval(p, `document.getElementById('gchat-input').selectionStart`))
	}

	// Slash completion: real '/' key opens popup, filter, ArrowUp/ArrowDown nav, Enter accept.
	p.eval(`(function(){ var i=document.getElementById('gchat-input'); i.value=''; i.dispatchEvent(new Event('input',{bubbles:true})); i.focus(); return true; })()`)
	p.pressEscape()
	p.pressKey("/", "Slash", 191, "/", 0)
	p.insertText("model")
	if err := p.waitFor("slash popup lists /model", 8*time.Second,
		`!document.getElementById('gchat-complete-popup').hidden && (document.getElementById('gchat-complete-list').textContent || '').indexOf('model') >= 0`); err != nil {
		t.Fatal(err)
	}
	p.pressKey("ArrowDown", "ArrowDown", 40, "", 0)
	p.pressKey("ArrowUp", "ArrowUp", 38, "", 0)
	p.pressKey("ArrowUp", "ArrowUp", 38, "", 0)
	p.pressKey("ArrowDown", "ArrowDown", 40, "", 0)
	p.pressEnter()
	if err := p.waitFor("slash command inserted", 5*time.Second,
		`document.getElementById('gchat-input').value.length > 1 && document.getElementById('gchat-input').value.charAt(0) === '/'`); err != nil {
		t.Fatalf("slash completion accept failed: %q", p.evalStringOrEmpty(`document.getElementById('gchat-input').value`))
	}

	// Ctrl+. manual completion re-opens popup.
	p.eval(`(function(){ var i=document.getElementById('gchat-input'); i.value='🙂 @alp'; i.selectionStart=i.selectionEnd=i.value.length; i.focus(); i.dispatchEvent(new Event('input',{bubbles:true})); return true; })()`)
	p.pressEscape()
	p.pressKey(".", "Period", 190, "", 2)
	if err := p.waitFor("Ctrl+. manual completion popup", 8*time.Second,
		`!document.getElementById('gchat-complete-popup').hidden && document.getElementById('gchat-complete-list').children.length > 0`); err != nil {
		t.Fatalf("Ctrl+. did not open manual completion: %v", err)
	}
}

func postComplete(t *testing.T, srv *chatServer, sid string, body map[string]any, token string) chatHTTPResult {
	t.Helper()
	raw, _ := json.Marshal(body)
	h := http.Header{"Content-Type": []string{"application/json"}, "Origin": []string{srv.baseURL}}
	if token != "" {
		h.Set("X-Goa-Client-Token", token)
	}
	res, err := doHTTPRequest(srv.baseURL, http.MethodPost, "/chat/complete?s="+url.QueryEscape(sid), raw, h, nil, 10*time.Second)
	if err != nil {
		t.Fatalf("POST /chat/complete error: %v", err)
	}
	return res
}

func mustEval(p *page, expr string) any {
	v, _ := p.eval(expr)
	return v
}

func TestImageUploadD9OpaqueIDsAndSniffing(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, serverSpec{label: "img-d9", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, "", "")

	pngPath, pngBytes := writeTestPNG(t, srv.dir)
	refURL := uploadPNGUntilReady(t, p, pngPath)
	assertCommittedAttachmentRef(t, p, refURL, pngBytes)
	assertNoPathLeakIntoItems(t, p, srv)
	assertAttachmentHTTPRoundTrip(t, srv, refURL, pngBytes)
	assertPendingAttachmentsCleared(t, p)
	assertNonImageUploadRejected(t, srv, p)
	assertBogusAttachmentIDsRejected(t, srv, p)
}

func stageReadyImageChip(t *testing.T, p *page, pngPath string) {
	t.Helper()
	if err := p.setFileInput("#gchat-file-input", pngPath); err != nil {
		t.Fatalf("DOM.setFileInputFiles failed: %v", err)
	}
	readyCond := `(function(){
  var pa = GoaChat.getState().pendingAttachments || [];
  for (var i = 0; i < pa.length; i++) if (pa[i] && pa[i].status === 'ready' && pa[i].ref && /^[0-9a-f]{32}$/.test(pa[i].ref.attachment_id || '')) return true;
  return false;
})()`
	if err := p.waitFor("image attachment uploaded and chip ready", 20*time.Second, readyCond); err != nil {
		t.Fatalf("image upload did not reach ready state: %v\n%s", err, p.diag())
	}
}

func uploadPNGUntilReady(t *testing.T, p *page, pngPath string) string {
	t.Helper()
	stageReadyImageChip(t, p, pngPath)
	refURL := p.evalStringOrEmpty(`(function(){
 var pa = GoaChat.getState().pendingAttachments || [];
 for (var i=0;i<pa.length;i++) if (pa[i] && pa[i].status === 'ready') return pa[i].ref.url || '';
 return '';
})()`)
	if !strings.HasPrefix(refURL, "/chat/attachments/") {
		t.Fatalf("upload ref url = %q", refURL)
	}
	if !p.evalBool(`(function(){ var c = document.querySelector('#gchat-attachments [data-local-id]'); return !!c; })()`) {
		t.Fatal("attachment chip DOM not rendered in #gchat-attachments")
	}

	// Submit prompt with attachment via real composer Send button.
	if err := p.typeInto("#gchat-input", "W5-IMG look at uploaded image"); err != nil {
		t.Fatal(err)
	}
	p.click("#gchat-send")
	waitAssistantText(t, p, "IMG-REPLY-OK", 25*time.Second)
	return refURL
}

func assertCommittedAttachmentRef(t *testing.T, p *page, refURL string, pngBytes []byte) {
	t.Helper()
	// Inspect committed user item attachment ref on wire: opaque 32-hex ID, no fs path.
	var attInfo struct {
		ID   string `json:"attachment_id"`
		URL  string `json:"url"`
		MIME string `json:"mime"`
		Size int64  `json:"size_bytes"`
	}
	if err := p.evalInto(`(function(){
 var st = GoaChat.getState();
 for (var i = 0; i < st.items.length; i++) {
   var it = st.items[i];
   if (it && Array.isArray(it.attachments) && it.attachments.length > 0) {
     return { attachment_id: it.attachments[0].attachment_id, url: it.attachments[0].url, mime: it.attachments[0].mime, size_bytes: it.attachments[0].size_bytes };
   }
 }
 return null;
})()`, &attInfo); err != nil || attInfo.ID == "" {
		t.Fatalf("committed user item has no attachment ref: err=%v %+v", err, attInfo)
	}
	if attInfo.MIME != "image/png" || attInfo.URL != refURL || attInfo.Size != int64(len(pngBytes)) {
		t.Fatalf("attachment ref mismatch: %+v (want url %s mime image/png size %d)", attInfo, refURL, len(pngBytes))
	}
}

func assertNoPathLeakIntoItems(t *testing.T, p *page, srv *chatServer) {
	t.Helper()
	noPathLeak := p.evalBool(`(function(){
 var s = JSON.stringify(GoaChat.getState().items);
 return s.indexOf(` + jsonString(srv.dir) + `) < 0 && s.indexOf(` + jsonString(srv.homeDir) + `) < 0 && s.indexOf("/tmp/gw5") < 0;
 })()`)
	if !noPathLeak {
		t.Fatal("server filesystem path leaked into client items wire state (D9 violation)")
	}
}

func assertAttachmentHTTPRoundTrip(t *testing.T, srv *chatServer, refURL string, pngBytes []byte) {
	t.Helper()
	// Fetch attachment back over HTTP and verify PNG bytes round-trip.
	imgRes, err := doHTTPRequest(srv.baseURL, http.MethodGet, refURL, nil, http.Header{"Origin": []string{srv.baseURL}}, nil, 10*time.Second)
	if err != nil || imgRes.Status != 200 {
		t.Fatalf("GET attachment url failed: status=%d err=%v", imgRes.Status, err)
	}
	if !strings.HasPrefix(imgRes.Header.Get("Content-Type"), "image/png") {
		t.Fatalf("attachment Content-Type = %q, want image/png", imgRes.Header.Get("Content-Type"))
	}
	if !bytes.Equal(imgRes.Body, pngBytes) {
		t.Fatalf("attachment bytes mismatch: got %d bytes want %d", len(imgRes.Body), len(pngBytes))
	}
}

func assertPendingAttachmentsCleared(t *testing.T, p *page) {
	t.Helper()
	if !p.evalBool(`(GoaChat.getState().pendingAttachments || []).length === 0`) {
		t.Fatal("pending attachment chips not cleared after submit")
	}
}

func assertNonImageUploadRejected(t *testing.T, srv *chatServer, p *page) {
	t.Helper()
	// Non-image upload refused 415 and counted as rejected.
	rejBefore, _ := metricValue(srv.metricsText(), "goa_webui_chat_attachments_total", `result="rejected"`)
	tok := p.evalStringOrEmpty(`GoaChat.getState().clientToken`)
	upStatus, upCode := uploadMultipartFile(t, srv, "not-an-image.txt", []byte("plain text, definitely not PNG"), tok)
	if upStatus != 415 {
		t.Fatalf("non-image upload status = %d (code=%q), want 415", upStatus, upCode)
	}
	rejAfter, _ := metricValue(srv.metricsText(), "goa_webui_chat_attachments_total", `result="rejected"`)
	if rejAfter < rejBefore+1 {
		t.Fatalf("attachments_total{result=rejected} did not increment (%v -> %v)", rejBefore, rejAfter)
	}
}

func assertBogusAttachmentIDsRejected(t *testing.T, srv *chatServer, p *page) {
	t.Helper()
	// Arbitrary paths / bogus IDs as attachment_ids never exfiltrate local files.
	cw := openChatConn(t, srv, wsDialOpts{})
	for _, badIDs := range [][]string{{"../../../../etc/passwd"}, {"0000000000000000000000000000dead"}} {
		ack, err := cw.sendAndWaitAck("prompt.submit", map[string]any{
			"text": "EXFIL-PATH-MARKER " + badIDs[0], "attachment_ids": badIDs, "expected_session_id": srvSession(srv),
		}, 8*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if ack.OK {
			t.Fatalf("prompt.submit accepted invalid attachment_ids %v", badIDs)
		}
	}
	time.Sleep(300 * time.Millisecond)
	p.bringToFront()
	if strings.Contains(p.evalStringOrEmpty(`JSON.stringify(GoaChat.getState().items)`), "root:x:") ||
		strings.Contains(p.evalStringOrEmpty(`JSON.stringify(GoaChat.getState().items)`), "EXFIL-PATH-MARKER") {
		t.Fatal("failed attachment_ids prompt leaked into committed stream items or exfiltrated /etc/passwd")
	}
}

func writeTestPNG(t *testing.T, dir string) (string, []byte) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 48, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 48; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 5), G: uint8(y * 7), B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "upload-test.png")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path, buf.Bytes()
}

func uploadMultipartFile(t *testing.T, srv *chatServer, filename string, content []byte, token string) (int, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(content)
	_ = mw.Close()
	h := http.Header{"Content-Type": []string{mw.FormDataContentType()}, "Origin": []string{srv.baseURL}}
	if token != "" {
		h.Set("X-Goa-Client-Token", token)
	}
	res, err := doHTTPRequest(srv.baseURL, http.MethodPost, "/chat/attachments?s="+url.QueryEscape(serverSessionID(srv)), body.Bytes(), h, nil, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return res.Status, res.errorCode()
}

func TestSessionPreviewNewLoadEpochRotation(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, serverSpec{label: "sess-rot", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, "", "")

	// Session 1 content.
	sendPromptAndWaitText(t, p, "W5-SESS-ONE-MARK alpha transcript", "DEFAULT-MOCK-OK", 20*time.Second)
	sid1 := p.evalStringOrEmpty(`GoaChat.getState().sessionId`)
	epoch1 := p.evalStringOrEmpty(`GoaChat.getState().epoch`)
	cid1 := p.evalStringOrEmpty(`GoaChat.getState().clientId`)
	tok1 := p.evalStringOrEmpty(`GoaChat.getState().clientToken`)
	name1 := sessionCatalogName(t, p, sid1)

	rotateToFreshSession(t, p, sid1, epoch1)

	// Session 2 content.
	sendPromptAndWaitText(t, p, "W5-SESS-TWO-MARK beta transcript", "DEFAULT-MOCK-OK", 20*time.Second)
	sid2 := p.evalStringOrEmpty(`GoaChat.getState().sessionId`)
	epoch2 := p.evalStringOrEmpty(`GoaChat.getState().epoch`)

	assertSessionRowPreviewAndTooltip(t, p, name1)
	openSessionPreviewDrawer(t, p, name1)
	assertPreviewLeavesLiveSession(t, p, sid2, epoch2)
	assertPreviewFetchContract(t, p, name1)
	assertPreviewRejectsBadNames(t, srv, sid2)

	// Seed a session draft to prove clear_session_drafts on session.rotated.
	_, _ = p.eval(`(function(){ sessionStorage.setItem('goa.chat.draft.loadclear01', 'must-clear-on-rotate'); return true; })()`)

	resumeSessionFromPreview(t, p)
	assertResumeRotatedEpoch(t, p, sid2, epoch2)
	assertSameConnectionSurvivesRotation(t, p, tok1, cid1)
}

// sessionCatalogName waits until the sidebar catalog lists the live session and
// returns its catalog name (the session file stem).
func sessionCatalogName(t *testing.T, p *page, sid string) string {
	t.Helper()
	if err := p.waitFor("session present in sidebar catalog", 15*time.Second, `(function(){
  var arr = GoaChat.getState().sessions || [];
  for (var i = 0; i < arr.length; i++) if (arr[i] && (arr[i].active || arr[i].name === `+jsonString(sid)+`)) return true;
  return false;
})()`); err != nil {
		t.Fatalf("session catalog did not list the live session: %v", err)
	}
	name := p.evalStringOrEmpty(`(function(){
  var arr = GoaChat.getState().sessions || [];
  for (var i = 0; i < arr.length; i++) if (arr[i] && (arr[i].active || arr[i].name === ` + jsonString(sid) + `)) return arr[i].name;
  return '';
})()`)
	if name == "" {
		t.Fatal("could not resolve the session catalog name")
	}
	return name
}

// rotateToFreshSession clicks New Session, accepts a busy confirmation when it
// opens, and waits for a clean rotation to a new session and epoch.
func rotateToFreshSession(t *testing.T, p *page, sid1, epoch1 string) {
	t.Helper()
	p.click("#gchat-new-session-btn")
	time.Sleep(250 * time.Millisecond)
	if p.evalBool(`!!document.querySelector('dialog[open]')`) {
		_ = p.clickButton("dialog[open]", "Confirm")
	}
	if err := p.waitFor("session rotated to new session 2", 20*time.Second, `(function(){
  var st = GoaChat.getState();
  return st.sessionId && st.sessionId !== `+jsonString(sid1)+` && st.epoch && st.epoch !== `+jsonString(epoch1)+` &&
    st.snapshotLoaded && st.connStatus === 'live' && JSON.stringify(st.items).indexOf('W5-SESS-ONE-MARK') < 0;
})()`); err != nil {
		t.Fatalf("session.new did not rotate session/epoch cleanly: %v\n%s", err, p.diag())
	}
	if gotPath := p.evalStringOrEmpty(`location.pathname`); gotPath != p.evalStringOrEmpty(`'/s/' + encodeURIComponent(GoaChat.getState().sessionId)`) {
		t.Fatalf("replace_url did not update pathname to new session: %q", gotPath)
	}
	if gotUI := p.evalStringOrEmpty(`new URLSearchParams(location.search).get('ui') || ""`); gotUI != "" {
		t.Fatalf("replace_url must not stamp a surface query: ui=%q", gotUI)
	}
}

// assertSessionRowPreviewAndTooltip proves the sidebar row reads as the
// conversation preview (not the session file stem) and carries the full details
// in its hover tooltip (bugs.md item 12).
func assertSessionRowPreviewAndTooltip(t *testing.T, p *page, name1 string) {
	t.Helper()
	if err := p.waitFor("session 1 row shows preview label + detail tooltip", 12*time.Second, `(function(){
  var bs = document.querySelectorAll('#gchat-session-list button.gchat-session-open');
  for (var i = 0; i < bs.length; i++) {
    if (bs[i].getAttribute('data-session-name') !== `+jsonString(name1)+`) continue;
    var label = String(bs[i].textContent || '');
    var title = String(bs[i].getAttribute('title') || '');
    return label.indexOf('W5-SESS-ONE-MARK') >= 0 && label.indexOf(`+jsonString(name1)+`) < 0 &&
      title.indexOf(`+jsonString(name1)+`) >= 0 && title.indexOf('W5-SESS-ONE-MARK') >= 0 &&
      title.indexOf('Date: ') >= 0 && title.indexOf('Events: ') >= 0 &&
      title.indexOf('Tokens: ') >= 0 && title.indexOf('Models: mock-chat') >= 0;
  }
  return false;
})()`); err != nil {
		t.Fatalf("session 1 row lacks preview label or detail tooltip: %v\nbuttons=%s", err,
			p.evalStringOrEmpty(`(function(){
  var bs = document.querySelectorAll('#gchat-session-list button.gchat-session-open'), out = [];
  for (var i = 0; i < bs.length; i++) out.push({ name: bs[i].getAttribute('data-session-name'), label: bs[i].textContent, title: bs[i].getAttribute('title') });
  return JSON.stringify(out);
})()`))
	}
}

// openSessionPreviewDrawer clicks the session row and waits for the read-only
// preview drawer to show that session's transcript.
func openSessionPreviewDrawer(t *testing.T, p *page, name1 string) {
	t.Helper()
	if err := clickExpr(p, `(function(){
  var bs = document.querySelectorAll('#gchat-session-list button.gchat-session-open');
  for (var i = 0; i < bs.length; i++) if (bs[i].getAttribute('data-session-name') === `+jsonString(name1)+`) return bs[i];
  return null;
})()`); err != nil {
		t.Fatal(err)
	}
	if err := p.waitFor("preview drawer shows session 1 items", 12*time.Second,
		`!document.getElementById('gchat-drawer').hidden && (document.getElementById('gchat-drawer-body').textContent || '').indexOf('W5-SESS-ONE-MARK') >= 0`); err != nil {
		t.Fatalf("session-preview drawer did not show session 1 content: %v\n%s", err, p.diag())
	}
}

// assertPreviewLeavesLiveSession proves the preview touched no live state:
// sessionId, epoch and the live items are untouched.
func assertPreviewLeavesLiveSession(t *testing.T, p *page, sid2, epoch2 string) {
	t.Helper()
	if !p.evalBool(`GoaChat.getState().sessionId === ` + jsonString(sid2) + ` && GoaChat.getState().epoch === ` + jsonString(epoch2)) {
		t.Fatal("session-preview mutated live sessionId or epoch")
	}
	if !hasAssistantMarkdown(p, "DEFAULT-MOCK-OK") || strings.Contains(p.evalStringOrEmpty(`JSON.stringify(GoaChat.getState().items)`), "W5-SESS-ONE-MARK") {
		t.Fatal("session-preview replaced live items with preview items")
	}
}

// assertPreviewFetchContract checks the recorded /chat/session-preview request
// carries the documented contract: POST, no client token, name + limit 50.
func assertPreviewFetchContract(t *testing.T, p *page, name1 string) {
	t.Helper()
	prevFetch := p.evalStringOrEmpty(`(function(){
  var fs = __w5.fetches || [];
  for (var i = fs.length - 1; i >= 0; i--) {
    if (fs[i].url.indexOf('/chat/session-preview') >= 0) {
      var b = {};
      try { b = JSON.parse(fs[i].body || '{}'); } catch (e) {}
      return JSON.stringify({ hasToken: fs[i].hasToken, method: fs[i].method, hasClientTokenField: ('client_token' in b), name: b.name, limit: b.limit });
    }
  }
  return '';
})()`)
	var pf struct {
		HasToken            bool   `json:"hasToken"`
		Method              string `json:"method"`
		HasClientTokenField bool   `json:"hasClientTokenField"`
		Name                string `json:"name"`
		Limit               int    `json:"limit"`
	}
	if prevFetch == "" || json.Unmarshal([]byte(prevFetch), &pf) != nil {
		t.Fatalf("no /chat/session-preview fetch recorded")
	}
	if pf.HasToken || pf.HasClientTokenField || pf.Method != "POST" || pf.Name != name1 || pf.Limit != 50 {
		t.Fatalf("session-preview request contract violated: %+v", pf)
	}
}

// assertPreviewRejectsBadNames proves traversal-shaped names get a uniform 404
// session_not_found over HTTP.
func assertPreviewRejectsBadNames(t *testing.T, srv *chatServer, sid2 string) {
	t.Helper()
	for _, bad := range []string{"..", "../alpha.txt", "a/b"} {
		raw, _ := json.Marshal(map[string]any{"name": bad, "limit": 50})
		res, err := doHTTPRequest(srv.baseURL, http.MethodPost, "/chat/session-preview?s="+url.QueryEscape(sid2), raw,
			http.Header{"Content-Type": []string{"application/json"}, "Origin": []string{srv.baseURL}}, nil, 5*time.Second)
		if err != nil || res.Status != 404 || res.errorCode() != "session_not_found" {
			t.Fatalf("session-preview invalid name %q status=%d code=%q (want 404 session_not_found)", bad, res.Status, res.errorCode())
		}
	}
}

// resumeSessionFromPreview clicks Resume in the preview drawer and accepts the
// local confirmation dialog.
func resumeSessionFromPreview(t *testing.T, p *page) {
	t.Helper()
	if err := clickExpr(p, `document.getElementById('gchat-preview-resume')`); err != nil {
		t.Fatal(err)
	}
	if err := p.waitFor("local Resume confirm dialog open", 5*time.Second, `!!document.querySelector('dialog[open]')`); err != nil {
		t.Fatal(err)
	}
	if err := p.clickButton("dialog[open]", "Resume into live session"); err != nil {
		t.Fatalf("click local confirm Resume: %v", err)
	}
}

// assertResumeRotatedEpoch waits for session.load to restore the previewed
// session under a rotated epoch.
func assertResumeRotatedEpoch(t *testing.T, p *page, sid2, epoch2 string) {
	t.Helper()
	if err := p.waitFor("session.load rotated epoch and restored session 1 items", 25*time.Second, `(function(){
  var st = GoaChat.getState();
  return st.sessionId && st.sessionId !== `+jsonString(sid2)+` && st.epoch && st.epoch !== `+jsonString(epoch2)+` &&
    st.snapshotLoaded && st.connStatus === 'live' &&
    JSON.stringify(st.items).indexOf('W5-SESS-ONE-MARK') >= 0;
})()`); err != nil {
		t.Fatalf("session.load did not restore session 1 with rotated epoch: %v\n%s", err, p.diag())
	}
}

// assertSameConnectionSurvivesRotation proves client_token and client_id survive
// a same-connection session.rotated, the draft is cleared and the pathname moves.
func assertSameConnectionSurvivesRotation(t *testing.T, p *page, tok1, cid1 string) {
	t.Helper()
	if gotTok := p.evalStringOrEmpty(`GoaChat.getState().clientToken`); gotTok != tok1 {
		t.Fatalf("client_token changed on same-conn session.rotated (%q -> %q)", tok1, gotTok)
	}
	if gotCID := p.evalStringOrEmpty(`GoaChat.getState().clientId`); gotCID != cid1 {
		t.Fatalf("clientId changed on session.rotated: %q -> %q", cid1, gotCID)
	}
	if v, _ := p.eval(`sessionStorage.getItem('goa.chat.draft.loadclear01')`); v != nil {
		t.Fatalf("sessionStorage draft not cleared on session.rotated: %v", v)
	}
	if gotPath := p.evalStringOrEmpty(`location.pathname`); gotPath != p.evalStringOrEmpty(`'/s/' + encodeURIComponent(GoaChat.getState().sessionId)`) {
		t.Fatalf("pathname not updated after session.load rotation: %q", gotPath)
	}
}

func srvSession(s *chatServer) string { return serverSessionID(s) }
